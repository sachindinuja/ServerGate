package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/creack/pty"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/joho/godotenv"
)

var (
	devEmail       string
	devPassword    string
	allowedOrigins []string
)

type session struct{ Email string }

var sessions = map[string]session{}

func setCookie(w http.ResponseWriter, email string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "sid",
		Value:    email, // dev-only
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(8 * time.Hour),
	})
	sessions[email] = session{Email: email}
}

func getSession(r *http.Request) (session, bool) {
	c, err := r.Cookie("sid")
	if err != nil {
		return session{}, false
	}
	s, ok := sessions[c.Value]
	return s, ok
}

func main() {
	// Load env from .env if present
	_ = godotenv.Load(".env")

	devEmail = os.Getenv("DEV_EMAIL")
	devPassword = os.Getenv("DEV_PASSWORD")
	allowedOrigins = parseOrigins(os.Getenv("ALLOWED_ORIGINS"))
	if len(allowedOrigins) == 0 {
		// defaults for dev
		allowedOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}
	}
	if devEmail == "" || devPassword == "" {
		log.Fatal("set DEV_EMAIL and DEV_PASSWORD")
	}

	r := chi.NewRouter()

	// CORS (echo back only allowed origins)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			origin := strings.TrimRight(req.Header.Get("Origin"), "/")
			if isAllowedOrigin(origin, allowedOrigins) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			}
			if req.Method == http.MethodOptions {
				w.WriteHeader(http.StatusOK)
				return
			}
			next.ServeHTTP(w, req)
		})
	})

	// POST /api/login  (hard-coded credentials)
	r.Post("/api/login", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Email == devEmail && b.Password == devPassword {
			setCookie(w, b.Email)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
	})

	// GET /api/me
	r.Get("/api/me", func(w http.ResponseWriter, r *http.Request) {
		if s, ok := getSession(r); ok {
			_ = json.NewEncoder(w).Encode(s)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})

	// WebSocket upgrader with origin allowlist + logging
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			origin := strings.TrimRight(r.Header.Get("Origin"), "/")
			ok := isAllowedOrigin(origin, allowedOrigins)
			log.Printf("WS Origin: %s allowed=%v", origin, ok)
			return ok
		},
	}

	// WS /ws/term?user=ubuntu&host=172.28.124.22
	r.Get("/ws/term", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := getSession(r); !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		user := r.URL.Query().Get("user")
		host := r.URL.Query().Get("host")
		if user == "" || host == "" {
			http.Error(w, "user and host required", http.StatusBadRequest)
			return
		}

		// Upgrade first so we can send errors to the browser
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Printf("WS upgrade error: %v", err)
			return
		}
		defer conn.Close()

		if runtime.GOOS == "windows" {
			// WINDOWS PATH: no local PTY; use pipes + force remote TTY
			cmd := exec.Command("ssh", "-tt", "-o", "StrictHostKeyChecking=accept-new", user+"@"+host)

			stdin, err := cmd.StdinPipe()
			if err != nil {
				_ = conn.WriteMessage(websocket.TextMessage, []byte("stdin pipe error\n"))
				return
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				_ = conn.WriteMessage(websocket.TextMessage, []byte("stdout pipe error\n"))
				return
			}
			stderr, err := cmd.StderrPipe()
			if err != nil {
				_ = conn.WriteMessage(websocket.TextMessage, []byte("stderr pipe error\n"))
				return
			}

			if err := cmd.Start(); err != nil {
				log.Printf("ssh start error: %v", err)
				_ = conn.WriteMessage(websocket.TextMessage, []byte("failed to start ssh: "+err.Error()+"\n"))
				return
			}
			defer func() { _ = cmd.Process.Kill() }()

			// stdout/stderr -> WS
			go func() { _, _ = io.Copy(&wsWriter{conn}, stdout) }()
			go func() { _, _ = io.Copy(&wsWriter{conn}, stderr) }()

			// WS -> stdin
			for {
				mt, data, err := conn.ReadMessage()
				if err != nil {
					break
				}
				if mt == websocket.TextMessage && bytes.HasPrefix(data, []byte("__RESIZE__")) {
					continue
				}
				if _, werr := stdin.Write(data); werr != nil {
					break
				}
			}
			_ = stdin.Close()
			_ = cmd.Wait()
			return
		}

		// NON-WINDOWS PATH: use a real PTY
		cmd := exec.Command("ssh", "-o", "StrictHostKeyChecking=accept-new", user+"@"+host)
		ptmx, err := pty.Start(cmd)
		if err != nil {
			log.Printf("pty.Start error: %v", err)
			_ = conn.WriteMessage(websocket.TextMessage, []byte("failed to start ssh: "+err.Error()+"\n"))
			return
		}
		defer func() {
			_ = ptmx.Close()
			_ = cmd.Process.Kill()
		}()

		// PTY -> WS
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := ptmx.Read(buf)
				if n > 0 {
					_ = conn.WriteMessage(websocket.BinaryMessage, buf[:n])
				}
				if err != nil {
					break
				}
			}
		}()

		// WS -> PTY
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			if mt == websocket.TextMessage && bytes.HasPrefix(data, []byte("__RESIZE__")) {
				continue
			}
			_, _ = ptmx.Write(data)
		}
	})

	log.Println("listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", r))
}

// ---------- helpers ----------
type wsWriter struct{ c *websocket.Conn }

func (w *wsWriter) Write(p []byte) (int, error) {
	err := w.c.WriteMessage(websocket.BinaryMessage, p)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func parseOrigins(csv string) []string {
	var out []string
	for _, p := range strings.Split(csv, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if u, err := url.Parse(p); err == nil {
			u.Path = ""
			out = append(out, strings.TrimRight(u.String(), "/"))
		} else {
			out = append(out, strings.TrimRight(p, "/"))
		}
	}
	return out
}

func isAllowedOrigin(origin string, allowed []string) bool {
	if origin == "" {
		return false
	}
	origin = strings.TrimRight(origin, "/")
	for _, a := range allowed {
		if origin == a {
			return true
		}
	}
	return false
}
