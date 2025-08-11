import { useEffect, useRef, useState } from "react";
import { Terminal } from "xterm";
import "xterm/css/xterm.css";

const API = import.meta.env.VITE_BACKEND_URL || "http://localhost:8080";

export default function App() {
  const [me, setMe] = useState(null);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");

  const [user, setUser] = useState("user");
  const [host, setHost] = useState("192.168.82.26");

  const termContainerRef = useRef(null);
  const termRef = useRef(null);
  const wsRef = useRef(null);
  const [connecting, setConnecting] = useState(false);
  const [connected, setConnected] = useState(false);

  // try restore session
  useEffect(() => {
    fetch(`${API}/api/me`, { credentials: "include" })
      .then((r) => (r.ok ? r.json() : null))
      .then((data) => data && setMe(data))
      .catch(() => {});
  }, []);

  async function login(e) {
    e.preventDefault();
    const res = await fetch(`${API}/api/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify({ email, password }),
    });
    if (res.ok) setMe({ email });
    else alert("Invalid credentials");
  }

  function ensureTerminal() {
    if (!termRef.current) {
      termRef.current = new Terminal({ cursorBlink: true });
      termRef.current.open(termContainerRef.current);
      termRef.current.focus();
    }
  }

  function connect() {
    if (!user || !host) {
      alert("Enter user and host/IP");
      return;
    }
    ensureTerminal();
    setConnecting(true);

    // open WS to backend
    const url = new URL("/ws/term", API);
    url.protocol = url.protocol.replace("http", "ws");
    url.searchParams.set("user", user);
    url.searchParams.set("host", host);

    const ws = new WebSocket(url.toString());
    ws.binaryType = "arraybuffer";

    ws.onopen = () => {
      setConnecting(false);
      setConnected(true);
      termRef.current?.write("\r\n[connected]\r\n");
    };
    ws.onmessage = (e) => {
      if (e.data instanceof ArrayBuffer) {
        const data = new Uint8Array(e.data);
        termRef.current?.write(data);
      } else {
        termRef.current?.write(e.data);
      }
    };
    ws.onclose = () => {
      setConnected(false);
      termRef.current?.write("\r\n[disconnected]\r\n$ ");
    };
    ws.onerror = () => {
      setConnecting(false);
      alert("WebSocket error (check backend is running and CORS origin matches)");
    };

    termRef.current.onData((d) => {
      try {
        ws.send(d);
      } catch {}
    });

    wsRef.current = ws;
  }

  function disconnect() {
    try { wsRef.current?.close(); } catch {}
    setConnected(false);
  }

  if (!me) {
    return (
      <div className="container">
        <h2>Server Gate — Login</h2>
        <div className="card">
          <form onSubmit={login}>
            <div className="row" style={{ marginBottom: 8 }}>
              <input
                placeholder="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                style={{ flex: 1, minWidth: 220 }}
              />
            </div>
            <div className="row" style={{ marginBottom: 12 }}>
              <input
                type="password"
                placeholder="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                style={{ flex: 1, minWidth: 220 }}
              />
            </div>
            <div className="row">
              <button type="submit">Sign in</button>
            </div>
          </form>
          <p className="small" style={{ marginTop: 12 }}>
            Dev creds must match backend <code>DEV_EMAIL</code>/<code>DEV_PASSWORD</code>.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className="container">
      <h2>Server Gate — Terminal</h2>
      <div className="card" style={{ marginBottom: 12 }}>
        <div className="row" style={{ marginBottom: 8 }}>
          <input
            placeholder="user"
            value={user}
            onChange={(e) => setUser(e.target.value)}
          />
          <input
            placeholder="host/IP"
            value={host}
            onChange={(e) => setHost(e.target.value)}
            style={{ minWidth: 240 }}
          />
          <button onClick={connect} disabled={connecting || connected}>
            {connecting ? "Connecting..." : "Connect"}
          </button>
          <button onClick={disconnect} disabled={!connected}>
            Disconnect
          </button>
        </div>
        <div className="small">
          Example: user <code>ubuntu</code>, host <code>172.28.124.22</code>
        </div>
      </div>

      <div ref={termContainerRef} className="terminal" />
    </div>
  );
}
