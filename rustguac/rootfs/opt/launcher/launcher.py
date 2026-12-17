#!/usr/bin/env python3
"""Opens a preconfigured RDP or VNC session in rustguac.

rustguac has no connection list without HashiCorp Vault, and its quick-connect
URL cannot carry credentials. This tiny loopback-only helper reads the add-on's
options, creates the session over rustguac's API with the ingress admin key,
mints a single-use websocket ticket, and redirects the browser to the client
page. Credentials stay in this process; the browser never sees them, and
nothing here logs request bodies or credentials.

  GET /launch/info              -> hosts/ports only (no credentials)
  GET /launch/rdp?w=&h=         -> 302 to ../client/<id>?ticket=...&rg=rdp
                                   (or, with no broker and no stored password,
                                   a small login form that POSTs back here)
  POST /launch/rdp              -> form login for that fallback; used once
  GET /launch/vnc?w=&h=

Launches are serialised (one at a time). Repeated clicks, reloads or a stale
tab would otherwise each ask the broker for a login and rustguac for a session
(rustguac allows 2, the broker 3, and an unused one lingers 60-120 s), locking
the owner out. So a launch first looks for a session THIS process created for
the same kind in the last REUSE_WINDOW seconds that has no browser yet
(status "pending" in rustguac's session list) and redirects to it with a fresh
ticket. At capacity it deletes only such never-used sessions of its own (at
least ORPHAN_MIN_AGE seconds old); a session with a browser attached, or any
session it did not create, is never touched. If there is still no room, or
the broker is full, a friendly "try again in a minute" page (503) is returned.

RDP credentials come, in order, from: the one-time SSH broker (kept in memory
only, security mode NLA); the legacy rdp_password option if still set; else the
user types them into the login form. Nothing typed or issued is stored.
"""
import html
import ipaddress
import json
import os
import signal
import subprocess
import sys
import threading
import time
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


MAX_SESSIONS = int(os.environ.get("RG_MAX_SESSIONS", "2"))  # rustguac max_sessions in run.sh
REUSE_WINDOW = float(os.environ.get("REUSE_WINDOW", "45"))  # s; < rustguac's 60 s unattached expiry
ORPHAN_MIN_AGE = float(os.environ.get("ORPHAN_MIN_AGE", "15"))  # s; let a redirect finish loading
LAUNCH_LOCK = threading.Lock()
MINE = {}  # session id -> (kind, time.monotonic() at creation); sessions this process made


def log(msg):
    print("[launcher] " + msg, file=sys.stderr, flush=True)


BROKER_TIMEOUT = float(os.environ.get("BROKER_TIMEOUT", "15"))
BROKER_CONNECT_TIMEOUT = int(os.environ.get("BROKER_CONNECT_TIMEOUT", "8"))


def _net_allows(host):
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        return False
    if ip.is_loopback:
        return False
    for n in CFG.get("rdp_nets", []):
        try:
            if ip in ipaddress.ip_network(n, strict=False):
                return True
        except ValueError:
            pass
    return False


def broker_fetch():
    """Ask the SSH broker for one-time RDP credentials.

    Returns (creds, None) or (None, reason). reason carries no secrets: an exit
    code, a fixed phrase, or the broker's own short "error" field. The broker's
    stdout is never logged or returned.
    """
    b = CFG.get("broker") or {}
    if not b.get("enabled"):
        return None, "disabled"
    cmd = ["ssh", "-F", "/dev/null", "-T", "-i", b["key"],
           "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
           "-o", "UserKnownHostsFile=" + b["known_hosts"],
           "-o", "GlobalKnownHostsFile=/dev/null",
           "-o", "StrictHostKeyChecking=yes",
           "-o", "HostKeyAlgorithms=" + b["key_type"],
           "-o", "ConnectTimeout=%d" % BROKER_CONNECT_TIMEOUT,
           "-o", "LogLevel=ERROR",
           "%s@%s" % (b["user"], b["host"])]
    try:
        p = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                             stderr=subprocess.DEVNULL, start_new_session=True)
    except OSError as e:
        return None, "cannot run ssh (%s)" % type(e).__name__
    try:
        out, _ = p.communicate(timeout=BROKER_TIMEOUT)
    except subprocess.TimeoutExpired:
        try:
            os.killpg(p.pid, signal.SIGKILL)
        except OSError:
            pass
        p.communicate()
        return None, "timed out"
    try:
        doc = json.loads(out.decode("utf-8")) if 0 < len(out) <= 4096 else None
    except ValueError:
        doc = None
    if p.returncode != 0:
        reason = "exit %d" % p.returncode
        if isinstance(doc, dict) and isinstance(doc.get("error"), str):
            err = "".join(ch for ch in doc["error"][:100] if ch.isprintable())
            pw = doc.get("password")
            if isinstance(pw, str) and pw:
                err = err.replace(pw, "")
            reason += ": " + err
        return None, reason
    if not isinstance(doc, dict):
        return None, "bad response"
    host, port = doc.get("host"), doc.get("port")
    user, pw = doc.get("username"), doc.get("password")
    if not (isinstance(host, str) and host and
            (host in (b["host"], CFG["rdp"]["host"]) or _net_allows(host))):
        return None, "host not allowed"
    if not (isinstance(port, int) and not isinstance(port, bool) and 3390 <= port <= 3399):
        return None, "port out of range"
    for v in (user, pw):
        if not (isinstance(v, str) and 0 < len(v) <= 256 and all(ch.isprintable() for ch in v)):
            return None, "bad credentials field"
    return {"host": host, "port": port, "username": user, "password": pw}, None


def dim(q, name):
    try:
        v = int(q.get(name, [""])[0])
        return v if 200 <= v <= 8000 else None
    except ValueError:
        return None


def session_body(kind, q, creds=None):
    """creds: (username, password) typed at the login form, or a broker dict."""
    c = CFG[kind]
    b = {"session_type": kind, "hostname": c["host"], "port": c["port"]}
    if isinstance(creds, dict):  # one-time broker credentials: NLA only
        b.update(hostname=creds["host"], port=creds["port"], username=creds["username"],
                 password=creds["password"], security="nla")
    elif creds:
        b["username"], b["password"] = creds
    else:
        if c.get("username"):
            b["username"] = c["username"]
        if c.get("password"):
            b["password"] = c["password"]
    if kind == "rdp":
        # KRdp and most home RDP servers present a self-signed certificate.
        b["ignore_cert"] = True
        # KRdp refuses clients without the graphics pipeline, and sends H.264 only.
        b["enable_gfx"] = True
        b["enable_h264"] = True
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
                        "credentials": bool(CFG[k].get("password")) or (
                            k == "rdp" and bool((CFG.get("broker") or {}).get("enabled")))} for k in ("rdp", "vnc")}
            return self.reply(200, json.dumps(info), "application/json")
        kind = {"/launch/rdp": "rdp", "/launch/vnc": "vnc"}.get(u.path)
        if not kind:
            return self.reply(404, "not found\n")
        self.launch(kind, q, None)

    def login_form(self, q, why):
        c = CFG["rdp"]
        w, h = dim(q, "w"), dim(q, "h")
        hidden = "".join('<input type="hidden" name="%s" value="%d">' % (n, v)
                         for n, v in (("w", w), ("h", h)) if v)
        note = ("" if why == "disabled" else
                "<p>The one-time login was not available, so sign in with your desktop account.</p>")
        page = ('<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" '
                'content="width=device-width,initial-scale=1"><title>Remote Desktop login</title>'
                '<style>body{font-family:system-ui,sans-serif;margin:0;padding:2rem;background:#111827;color:#e5e7eb}'
                'input{display:block;margin:.4rem 0 1rem;padding:.5rem;width:18rem;border-radius:.3rem;'
                'border:1px solid #374151;background:#1f2937;color:#f9fafb}'
                'button{padding:.6rem 1.4rem}</style></head><body>'
                '<h1>Remote Desktop login</h1>%s'
                '<p>%s:%d. Typed here, used once, never stored.</p>'
                '<form method="post" action="rdp" autocomplete="off">%s'
                '<label>Username<input name="username" value="%s" autocomplete="off"></label>'
                '<label>Password<input name="password" type="password" autocomplete="off" autofocus></label>'
                '<button type="submit">Connect</button></form></body></html>') % (
                    note, html.escape(c["host"]), c["port"], hidden, html.escape(c.get("username", ""), quote=True))
        self.reply(200, page, "text/html; charset=utf-8")

    def do_POST(self):
        u = urlparse(self.path)
        if u.path != "/launch/rdp":
            return self.reply(404, "not found\n")
        try:
            n = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            n = -1
        if not 0 < n <= 4096:
            return self.reply(400, "bad request\n")
        form = parse_qs(self.rfile.read(n).decode("utf-8", "replace"))
        user = form.get("username", [""])[0]
        pw = form.get("password", [""])[0]
        if not user or not pw or len(user) > 256 or len(pw) > 256:
            return self.reply(400, "username and password are required\n")
        self.launch("rdp", form, (user, pw))

    def busy_page(self, kind, q, what):
        """Friendly capacity page. 503 + Retry-After. nginx injects rg-reconnect.js into every
        HTML page, but it acts only on /client/<id> pages, so nothing auto-retries
        from here: the user follows the link when ready."""
        w, h = dim(q, "w"), dim(q, "h")
        qs = ("?w=%d&h=%d" % (w, h)) if (w and h) else ""
        page = ('<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" '
                'content="width=device-width,initial-scale=1"><title>Remote Desktop: please wait</title>'
                '<style>body{font-family:system-ui,sans-serif;margin:0;padding:2rem;background:#111827;color:#e5e7eb}'
                'a.btn{display:inline-block;margin:.5rem 1rem .5rem 0;padding:.7rem 1.4rem;border-radius:.5rem;'
                'background:#1f2937;color:#f9fafb;text-decoration:none;border:1px solid #374151}'
                'a.btn:hover{background:#374151}</style></head><body>'
                '<h1>Still busy</h1>'
                '<p>A connection is still being set up or closing, try again in a minute.</p>'
                '<p><a class="btn" id="retry" href="%s%s">Try again</a>'
                '<a class="btn" href="../">Back</a></p></body></html>') % (kind, qs)
        log("%s: busy (%s)" % (kind, what))
        self.reply(503, page, "text/html; charset=utf-8", {"Retry-After": "30"})

    def redirect(self, kind, sid):
        t = call("POST", "/api/ws-ticket").get("ticket")  # single-use: always a fresh one
        if not t:
            raise ValueError("no ticket")
        # Relative, so it survives the ingress prefix.
        # &rg=<kind> tells the client-page script (srv/rg-reconnect.js) which
        # launcher endpoint to go back to; rustguac ignores unknown parameters.
        self.reply(302, "", extra={"Location": "../client/%s?ticket=%s&rg=%s" % (quote(str(sid)), quote(t), kind)})

    def launch(self, kind, q, form_creds):
        try:
            with LAUNCH_LOCK:  # one launch at a time; a queued click finds the first one's session
                self._launch(kind, q, form_creds)
        except urllib.error.HTTPError as e:
            detail = e.read().decode(errors="replace")[:300]
            log("%s: rustguac refused (HTTP %d)" % (kind, e.code))
            if e.code == 400 and "maximum concurrent sessions" in detail:
                return self.busy_page(kind, q, "rustguac at capacity")
            return self.reply(502, "rustguac refused the session (HTTP %d): %s\n" % (e.code, detail))
        except Exception as e:  # noqa: BLE001
            log("%s: %s" % (kind, type(e).__name__))
            return self.reply(502, "could not start the session: %s\n" % type(e).__name__)

    def _launch(self, kind, q, form_creds):
        try:
            sessions = list_sessions()
        except Exception as e:  # noqa: BLE001 - carry on; creating will report the real problem
            log("%s: cannot list sessions (%s)" % (kind, type(e).__name__))
            sessions = None
        if sessions is not None:
            live = {s.get("session_id") for s in sessions}
            for sid in [k for k in MINE if k not in live]:
                del MINE[sid]
            if form_creds is None:  # typed credentials always get their own session
                sid = reusable(kind, sessions)
                if sid:
                    log("%s: reusing pending session %s" % (kind, sid[:8]))
                    return self.redirect(kind, sid)
            if counted(sessions) >= MAX_SESSIONS:
                # Decide before asking the broker for a login: a refused launch
                # must not also use up a broker instance.
                free_orphans(sessions)
                if counted(list_sessions()) >= MAX_SESSIONS:
                    return self.busy_page(kind, q, "rustguac at capacity")
        creds = form_creds
        if kind == "rdp" and form_creds is None:
            creds, why = broker_fetch()
            if creds:
                log("rdp: broker ok, port %d" % creds["port"])
            else:
                if why != "disabled":
                    log("rdp: broker failed: " + why)
                if "too many instances" in why:
                    return self.busy_page(kind, q, "broker full")
                if not CFG["rdp"].get("password"):
                    return self.login_form(q, why)
        body = session_body(kind, q, creds)
        try:
            s = call("POST", "/api/sessions", body)
        except urllib.error.HTTPError as e:
            detail = e.read().decode(errors="replace")[:300]
            if not (e.code == 400 and "maximum concurrent sessions" in detail):
                raise
            # Raced with another session: free our own unused ones and try once more.
            log("%s: rustguac at capacity, freeing unused launcher sessions" % kind)
            if not free_orphans(list_sessions()):
                return self.busy_page(kind, q, "rustguac at capacity")
            s = call("POST", "/api/sessions", body)
        sid = s.get("session_id") or s.get("id")
        if not sid:
            raise ValueError("no session id in response")
        MINE[sid] = (kind, time.monotonic())
        self.redirect(kind, sid)


def list_sessions():
    r = call("GET", "/api/sessions?all=true")
    return r if isinstance(r, list) else []


def counted(sessions):
    """Sessions that count against rustguac's max_sessions (finished ones stay listed but do not)."""
    return sum(1 for s in sessions if s.get("status") != "completed")


def unused(s):
    """No browser has attached yet (rustguac status "pending")."""
    return s.get("status") == "pending" and not s.get("active_connections")


def reusable(kind, sessions):
    """Newest unused session of this kind that this process made recently."""
    now = time.monotonic()
    best = None
    for s in sessions:
        m = MINE.get(s.get("session_id"))
        if m and m[0] == kind and now - m[1] <= REUSE_WINDOW and unused(s):
            if best is None or m[1] > best[0]:
                best = (m[1], s["session_id"])
    return best[1] if best else None


def free_orphans(sessions):
    """Delete sessions this process made that never got a browser. Returns count."""
    now = time.monotonic()
    n = 0
    for s in sessions:
        sid = s.get("session_id")
        m = MINE.get(sid)
        if m and unused(s) and now - m[1] >= ORPHAN_MIN_AGE:
            try:
                call("DELETE", "/api/sessions/" + quote(str(sid), safe=""))
                MINE.pop(sid, None)
                n += 1
                log("deleted unused %s session %s" % (m[0], str(sid)[:8]))
            except Exception as e:  # noqa: BLE001
                log("could not delete session %s (%s)" % (str(sid)[:8], type(e).__name__))
    return n


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", 8090), H).serve_forever()
