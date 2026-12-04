#!/usr/bin/env python3
"""Opens a preconfigured RDP or VNC session in rustguac.

rustguac has no connection list without HashiCorp Vault, and its quick-connect
URL cannot carry credentials. This tiny loopback-only helper reads the add-on's
options, creates the session over rustguac's API with the ingress admin key,
mints a single-use websocket ticket, and redirects the browser to the client
page. Credentials stay in this process; the browser never sees them, and
nothing here logs request bodies or credentials.

  GET /launch/info              -> hosts/ports only (no credentials)
  GET /launch/rdp?w=&h=         -> 302 to ../client/<id>?ticket=...
  GET /launch/vnc?w=&h=
"""
import json
import os
import sys
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, quote, urlparse

CFG = json.load(open(os.environ.get("LAUNCHER_CONFIG", "/run/rustguac/launcher.json")))
API = os.environ.get("RUSTGUAC_API", "http://127.0.0.1:8089")


def call(method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(API + path, data=data, method=method)
    req.add_header("Authorization", "Bearer " + CFG["key"])
    req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=20) as r:
        return json.loads(r.read() or b"{}")


def dim(q, name):
    try:
        v = int(q.get(name, [""])[0])
        return v if 200 <= v <= 8000 else None
    except ValueError:
        return None


def session_body(kind, q):
    c = CFG[kind]
    b = {"session_type": kind, "hostname": c["host"], "port": c["port"]}
    if c.get("username"):
        b["username"] = c["username"]
    if c.get("password"):
        b["password"] = c["password"]
    if kind == "rdp":
        # KRdp and most home RDP servers present a self-signed certificate.
        b["ignore_cert"] = True
    for name in ("width", "height"):
        v = dim(q, name[0])
        if v:
            b[name] = v
    return b


class H(BaseHTTPRequestHandler):
    server_version = "launcher"

    def log_message(self, fmt, *args):  # never log URLs or bodies
        pass

    def reply(self, code, text, ctype="text/plain; charset=utf-8", extra=None):
        data = text.encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        for k, v in (extra or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        u = urlparse(self.path)
        q = parse_qs(u.query)
        if u.path == "/launch/info":
            info = {k: {"host": CFG[k]["host"], "port": CFG[k]["port"],
                        "credentials": bool(CFG[k].get("password"))} for k in ("rdp", "vnc")}
            return self.reply(200, json.dumps(info), "application/json")
        kind = {"/launch/rdp": "rdp", "/launch/vnc": "vnc"}.get(u.path)
        if not kind:
            return self.reply(404, "not found\n")
        try:
            s = call("POST", "/api/sessions", session_body(kind, q))
            sid = s.get("session_id") or s.get("id")
            if not sid:
                raise ValueError("no session id in response")
            t = call("POST", "/api/ws-ticket").get("ticket")
            if not t:
                raise ValueError("no ticket")
        except urllib.error.HTTPError as e:
            detail = e.read().decode(errors="replace")[:300]
            print("[launcher] %s: rustguac refused (HTTP %d)" % (kind, e.code), file=sys.stderr, flush=True)
            return self.reply(502, "rustguac refused the session (HTTP %d): %s\n" % (e.code, detail))
        except Exception as e:  # noqa: BLE001
            print("[launcher] %s: %s" % (kind, type(e).__name__), file=sys.stderr, flush=True)
            return self.reply(502, "could not start the session: %s\n" % type(e).__name__)
        # Relative, so it survives the ingress prefix.
        self.reply(302, "", extra={"Location": "../client/%s?ticket=%s" % (quote(str(sid)), quote(t))})


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", 8090), H).serve_forever()
