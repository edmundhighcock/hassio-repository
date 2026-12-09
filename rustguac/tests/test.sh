#!/bin/bash
# Local test of the rustguac add-on image (amd64 build under plain docker).
#   rustguac/tests/test.sh
# A user-defined network 172.30.32.0/23 is created and a plain nginx container
# is given 172.30.32.2, so it stands in for the Supervisor's ingress gateway and
# the add-on's REAL nginx config (allow 172.30.32.2 only) is tested unmodified.
# The stand-in adds the /api/hassio_ingress/<token>/ prefix and X-Ingress-Path.
# A fake RFB (VNC) server proves guacd reaches a target through a launched session.
# Exit status is the number of failed checks.
set -u
cd "$(dirname "$0")/.."
IMG=rustguac-test
NET=rgtest
TOKEN=testtoken123_ABC
P=/api/hassio_ingress/$TOKEN
SECRET_RDP=TESTSECRET-rdp-9f3a
SECRET_VNC=TESTSECRET-vnc-7c1d
TMP=$(mktemp -d)
FAILS=0
cleanup() { docker rm -f rg-app rg-gw rg-rfb rg-direct rg-lt >/dev/null 2>&1; docker network rm $NET >/dev/null 2>&1; docker run --rm -v "$TMP:/t" alpine rm -rf /t/data /t/lt >/dev/null 2>&1; rm -rf "$TMP"; }
trap cleanup EXIT
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }
expect() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (want '$2', got '$3')"; fi; }
has()  { grep -q -- "$2" <<<"$3" && ok "$1" || bad "$1 (missing '$2')"; }
hasnt(){ grep -q -- "$2" <<<"$3" && bad "$1 (found '$2')" || ok "$1"; }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

docker build -q -t $IMG . >/dev/null || { echo "build failed"; exit 99; }

# Mac Option handling: both Keyboard.js variants exist, and run.sh installs the
# right one for mac_left_option_as_alt (default true).
kb_after() { # $1 = options JSON; prints the AltGr line of the installed Keyboard.js
    docker run --rm --entrypoint sh -e OPTIONS=/tmp/o.json $IMG -c \
        "printf '%s' '$1' > /tmp/o.json; timeout 5 /run.sh >/dev/null 2>&1; grep -F 'altIsTypableOnly && (this.keysym' /opt/rustguac/static/guac/Keyboard.js"
}
has "keyboard: default is left Option as Alt" 'altIsTypableOnly && (this.keysym === 0xFFEA)' "$(kb_after '{}')"
hasnt "keyboard: default no longer converts Alt_L" '0xFFE9 ||' "$(kb_after '{}')"
has "keyboard: false restores upstream" '(this.keysym === 0xFFE9 || this.keysym === 0xFFEA)' "$(kb_after '{"mac_left_option_as_alt":false}')"
docker network rm $NET >/dev/null 2>&1
docker network create --subnet 172.30.32.0/23 $NET >/dev/null || { echo "network create failed"; exit 99; }

mkdir -p "$TMP/data"
cat > "$TMP/data/options.json" <<JSON
{"rdp_host":"192.168.0.106","rdp_port":3389,"rdp_username":"edmund","rdp_password":"$SECRET_RDP",
 "vnc_host":"172.30.32.20","vnc_port":5900,"vnc_password":"$SECRET_VNC"}
JSON

# Fake RFB server: records that guacd connected and read its banner.
cat > "$TMP/rfb.py" <<'PY'
import socket
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("0.0.0.0", 5900)); s.listen(5)
while True:
    c, a = s.accept()
    c.sendall(b"RFB 003.008\n")
    got = c.recv(64)
    open("/out/rfb.log", "a").write("connected %r\n" % got[:12])
    c.close()
PY
mkdir -p "$TMP/out"
docker run -d --name rg-rfb --network $NET --ip 172.30.32.20 -v "$TMP/rfb.py:/rfb.py:ro" -v "$TMP/out:/out" python:3.12-alpine python /rfb.py >/dev/null

docker run -d --name rg-app --network $NET --ip 172.30.32.10 -v "$TMP/data:/data" $IMG >/dev/null
for i in $(seq 1 40); do docker logs rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
LOG=$(docker logs rg-app 2>&1)
has "add-on reports ready" "\[rustguac\] ready" "$LOG"

# Ingress stand-in at 172.30.32.2
cat > "$TMP/gw.conf" <<CONF
events {}
http {
  map \$http_upgrade \$cu { default upgrade; '' close; }
  server {
    listen 80;
    location $P/ {
      proxy_pass http://172.30.32.10:8099/;
      proxy_http_version 1.1;
      proxy_set_header X-Ingress-Path $P;
      proxy_set_header Upgrade \$http_upgrade;
      proxy_set_header Connection \$cu;
      proxy_set_header Host \$host;
      proxy_read_timeout 60s;
    }
  }
}
CONF
docker run -d --name rg-gw --network $NET --ip 172.30.32.2 -p 127.0.0.1:18199:80 -v "$TMP/gw.conf:/etc/nginx/nginx.conf:ro" nginx:alpine >/dev/null
sleep 2
U=http://127.0.0.1:18199$P

# A second client that is not the gateway must be refused by the add-on's nginx.
docker run -d --name rg-direct --network $NET --ip 172.30.32.30 alpine sleep 60 >/dev/null
expect "non-gateway client refused" 403 "$(docker exec rg-direct wget -S -q -O /dev/null http://172.30.32.10:8099/ 2>&1 | awk '/HTTP\//{print $2}' | head -1)"
expect "no host port published by the add-on" "" "$(docker port rg-app)"

# Launcher page under the prefix.
PAGE=$(curl -s $U/)
expect "launcher page 200" 200 "$(code $U/)"
has "launcher page has RDP button" 'launch/rdp' "$PAGE"
INFO=$(curl -s $U/launch/info)
has "launch/info lists the RDP host" '"host": "192.168.0.106"' "$INFO"
hasnt "launch/info carries no password" "TESTSECRET" "$INFO"

# rustguac UI rewriting.
CL=$(curl -s $U/client/x)
has "client page: ws path prefixed" "'$P/ws/'" "$CL"
has "client page: api path prefixed" "$P/api/" "$CL"
hasnt "client page: no bare ws path" "[^a-z_]'/ws/'" "$CL"
has "client page: guac scripts prefixed" "src=\"$P/guac/Client.js?v=" "$CL"
UNPREFIXED="(src|href)=\"/(guac|logo|ui\.|search|filters|rustguac|[a-z]+\.html)|fetch\(.(?!/api/hassio_ingress)/(api|auth)|['\"\`]/(ws|client)/"
for pg in client/x sessions.html index.html connections.html admin.html docs.html; do
  grep -qP "$UNPREFIXED" <<<"$(curl -s $U/$pg)" && bad "$pg: unprefixed absolute URL left: $(curl -s $U/$pg | grep -oP "$UNPREFIXED" | head -3 | tr '\n' ' ')" || ok "$pg: no unprefixed absolute URLs"
done
expect "static script via prefix" 200 "$(code $U/guac/Client.js)"
expect "css via prefix" 200 "$(code $U/rustguac.css)"
has "iframe focus snippet injected" "frameElement" "$CL"
has "reconnect script injected under the prefix" "<script src=\"$P/rg-reconnect.js\"></script></body>" "$CL"
RJS=$(curl -s -D /tmp/rg-h.$$ $U/rg-reconnect.js)
expect "reconnect script served via prefix" 200 "$(code $U/rg-reconnect.js)"
has "reconnect script is javascript" "launch/" "$RJS"
has "reconnect script: Close goes to the launcher page" 'new URL("../", location.href)' "$RJS"
has "reconnect script: Reconnect goes to the launcher" '"../launch/" + kind' "$RJS"
hasnt "reconnect script: no absolute root paths" "[\"']/\(connections\|api\)" "$RJS"
rm -f /tmp/rg-h.$$
# Behaviour under a stub DOM: targets under the ingress prefix, backoff, cap, user Disconnect.
if command -v node >/dev/null; then
  RB=$(node tests/rg-reconnect.test.js "$P")
  has "reconnect (stub DOM): Reconnect -> launcher kind under prefix" "ha.example$P/launch/vnc?w=" "$RB"
  has "reconnect (stub DOM): Close -> launcher page under prefix" "\"https://ha.example$P/\"\]" "$RB"
  has "reconnect (stub DOM): backoff then cap" '"delays":\[3000,10000,30000,null\]' "$RB"
  has "reconnect (stub DOM): healthy session resets the budget" '"stableReset":3000' "$RB"
  has "reconnect (stub DOM): user Disconnect and share links/other pages never auto-retry" '"inert":true,"share":true' "$RB"
  has "reconnect (stub DOM): no auto retry after Disconnect" '"userDisconnect":0' "$RB"
else echo "info: node not found, stub-DOM reconnect tests skipped"; fi
HDRS=$(curl -s -D - -o /dev/null $U/client/x)
hasnt "X-Frame-Options removed" "^x-frame-options" "$(tr 'A-Z' 'a-z' <<<"$HDRS")"
hasnt "frame-ancestors CSP removed" "frame-ancestors" "$HDRS"

# Authentication: no login, the key is injected server-side.
AUTH=$(curl -s $U/api/auth/status)
echo "$AUTH" | grep -qiE 'authenticated"? *: *true|admin' && ok "authenticated through ingress without login: $(echo "$AUTH" | head -c 120)" || bad "auth status not authenticated: $(echo "$AUTH" | head -c 200)"
expect "API call needs no browser credential" 200 "$(code $U/api/me)"

# A prefix that does not look like Supervisor's is ignored (no injection).
BAD=$(curl -s -H 'X-Ingress-Path: /x"><script>' $U/client/x)
hasnt "forged X-Ingress-Path cannot inject" "<script>alert" "$BAD"

# Launch VNC: session created, ticket redirect relative, websocket upgrades, guacd reaches target.
LOC=$(curl -s -D - -o /dev/null "$U/launch/vnc?w=1024&h=768" | tr -d '\r' | awk 'tolower($1)=="location:"{print $2}')
has "launch redirects relatively to client page" '^\.\./client/[0-9a-f-]\+?ticket=wst_' "$LOC"
has "launch redirect carries the session kind for reconnect" '&rg=vnc$' "$LOC"
SID=$(sed -E 's#^\.\./client/([^?]+)\?.*#\1#' <<<"$LOC"); TICKET=$(sed -E 's#.*ticket=([^&]*).*#\1#' <<<"$LOC")
expect "client page for the new session" 200 "$(code "$U/client/$SID?ticket=$TICKET")"
WS=$(python3 -I - "$U" "$SID" "$TICKET" <<'PY'
import socket, sys, base64, os, re
from urllib.parse import urlparse
u = urlparse(sys.argv[1]); sid, t = sys.argv[2], sys.argv[3]
s = socket.create_connection((u.hostname, u.port), 10)
req = ("GET %s/ws/%s?ticket=%s HTTP/1.1\r\nHost: %s:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
       "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: guacamole\r\n"
       "Origin: http://%s:%d\r\n\r\n") % (u.path, sid, t, u.hostname, u.port, base64.b64encode(os.urandom(16)).decode(), u.hostname, u.port)
s.sendall(req.encode())
s.settimeout(10)
data = b""
try:
    while b"\r\n\r\n" not in data:
        data += s.recv(4096)
    first = data.split(b"\r\n")[0].decode()
    print(first)
    s.settimeout(5)
    more = data.split(b"\r\n\r\n", 1)[1]
    try:
        more += s.recv(4096)
    except Exception:
        pass
    print("FRAME-BYTES", len(more))
except Exception as e:
    print("ERR", e)
PY
)
has "websocket handshake 101 through the prefix" "101" "$WS"
sleep 2
has "guacd connected to the VNC target" "connected" "$(cat "$TMP/out/rfb.log" 2>/dev/null)"

# Launch RDP to an unreachable target: must fail cleanly, not leak the password.
RC=$(code "$U/launch/rdp?w=1024&h=768"); echo "info: RDP launch status $RC (target 192.168.0.106 may be unreachable here)"

# Secrets never in logs or in responses.
sleep 1
ALL=$(docker logs rg-app 2>&1; curl -s $U/; curl -s $U/launch/info; curl -s $U/api/me; curl -s $U/sessions.html; curl -s $U/api/sessions)
hasnt "RDP password not in logs/responses" "$SECRET_RDP" "$ALL"
hasnt "VNC password not in logs/responses" "$SECRET_VNC" "$ALL"
KEY=$(docker exec rg-app cat /data/ingress_api_key)
hasnt "API key not in logs" "$KEY" "$(docker logs rg-app 2>&1)"
expect "key file mode" 600 "$(docker exec rg-app stat -c %a /data/ingress_api_key)"

# Options render into config; defaults hold when options are empty.
CFGTXT=$(docker exec rg-app cat /run/rustguac/config.toml)
has "VNC host pinned in allow-list" '"172.30.32.20/32"' "$CFGTXT"
has "RDP host pinned in allow-list" '"192.168.0.106/32"' "$CFGTXT"
has "session cap in config" "max_sessions = 2" "$CFGTXT"
hasnt "no credential in config.toml" "TESTSECRET" "$CFGTXT"

# Restart keeps the key (the DB admin survives, no re-provisioning).
docker restart rg-app >/dev/null
for i in $(seq 1 40); do docker logs --since 1s rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
sleep 3
expect "same key after restart" "$KEY" "$(docker exec rg-app cat /data/ingress_api_key)"
expect "still authenticated after restart" 200 "$(code $U/api/me)"

# Broker SSH key: generated once in /data/ssh (600, dir 700), the public key is
# printed on every start, the private key never.
PRIV_BODY=$(docker exec rg-app sed -n 2p /data/ssh/id_ed25519)
FP1=$(docker exec rg-app ssh-keygen -lf /data/ssh/id_ed25519)
expect "ssh private key mode" 600 "$(docker exec rg-app stat -c %a /data/ssh/id_ed25519)"
expect "ssh dir mode" 700 "$(docker exec rg-app stat -c %a /data/ssh)"
PUBLINE=$(docker logs rg-app 2>&1 | grep 'RDP BROKER PUBLIC KEY' | tail -1)
has "public key line printed, labelled" 'RDP BROKER PUBLIC KEY.*ssh-ed25519 AAAA' "$PUBLINE"
expect "public key line printed on each start (2 starts)" 2 "$(docker logs rg-app 2>&1 | grep -c 'RDP BROKER PUBLIC KEY')"
hasnt "private key not in logs" "$PRIV_BODY" "$(docker logs rg-app 2>&1)"
hasnt "private key header not in logs" "BEGIN OPENSSH PRIVATE KEY" "$(docker logs rg-app 2>&1)"
has "key generated only once" "generated a new broker SSH key" "$(docker logs rg-app 2>&1 | head -40)"
expect "key generated once (one 'generated' line over 2 starts)" 1 "$(docker logs rg-app 2>&1 | grep -c 'generated a new broker SSH key')"
has "broker enabled with pinned host key by default" "RDP broker enabled: edmundhighcock@192.168.0.106, host key pinned" "$(docker logs rg-app 2>&1)"
expect "known_hosts written from the default host key" "192.168.0.106 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIAbKDbBp3rhGW/SYq1XgxK+Jjp+f5sHZw8yk5P1rWvf" "$(docker exec rg-app cat /data/ssh/known_hosts)"
expect "same key pair after restart" "$FP1" "$(docker exec rg-app ssh-keygen -lf /data/ssh/id_ed25519)"
LJ=$(docker exec rg-app cat /run/rustguac/launcher.json)
hasnt "private key content not in launcher.json" "$PRIV_BODY" "$LJ"

# Defaults with an empty options file.
docker rm -f rg-app >/dev/null; echo '{}' > "$TMP/data/options.json"
docker run -d --name rg-app --network $NET --ip 172.30.32.10 -v "$TMP/data:/data" $IMG >/dev/null
for i in $(seq 1 40); do docker logs rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
has "defaults: RDP 192.168.0.106:3389, VNC 192.168.0.187:5900" "RDP target 192.168.0.106:3389, VNC target 192.168.0.187:5900" "$(docker logs rg-app 2>&1)"

# Empty host key disables the broker (and says why); malformed likewise; bool false too.
for hk in "" "ssh-ed25519 not*base64"; do
  docker rm -f rg-app >/dev/null; echo "{\"rdp_broker_host_key\":\"$hk\"}" > "$TMP/data/options.json"
  docker run -d --name rg-app --network $NET --ip 172.30.32.10 -v "$TMP/data:/data" $IMG >/dev/null
  for i in $(seq 1 40); do docker logs rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
  L=$(docker logs rg-app 2>&1)
  has "host key '$hk': broker disabled, reason logged" "RDP broker disabled: rdp_broker_host_key is empty or malformed" "$L"
  hasnt "host key '$hk': broker not enabled" "RDP broker enabled" "$L"
  expect "host key '$hk': launcher config has broker off" false "$(docker exec rg-app jq -r .broker.enabled /run/rustguac/launcher.json)"
  has "host key '$hk': public key still printed" "RDP BROKER PUBLIC KEY" "$L"
done
docker rm -f rg-app >/dev/null; echo '{"rdp_broker_enabled":false}' > "$TMP/data/options.json"
docker run -d --name rg-app --network $NET --ip 172.30.32.10 -v "$TMP/data:/data" $IMG >/dev/null
for i in $(seq 1 40); do docker logs rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
expect "rdp_broker_enabled=false honoured" false "$(docker exec rg-app jq -r .broker.enabled /run/rustguac/launcher.json)"

# --- Launcher vs a stub ssh and a mock rustguac API (no real broker needed) ---
GOODPW=GOODPW-Zq81xk3mT5vR7uYb2NcW4eHd
LT=$TMP/lt; mkdir -p "$LT"
cat > "$LT/ssh" <<'STUB'
#!/bin/sh
echo "$@" > /out/ssh.args
case "$(cat /out/mode)" in
  good)    echo '{"host":"192.168.0.106","port":3391,"username":"rdp-a1b2c3","password":"GOODPW-Zq81xk3mT5vR7uYb2NcW4eHd","connect_within_seconds":120,"expires":"2030-01-01T00:00:00+00:00"}' ;;
  err)     echo '{"error":"no desktop session"}'; exit 1 ;;
  garbage) echo 'GARBAGE-LINE-XYZ not json'; exit 0 ;;
  hang)    exec sleep 300 ;;
  badhost) echo '{"host":"10.9.9.9","port":3391,"username":"rdp-a1b2c3","password":"GOODPW-Zq81xk3mT5vR7uYb2NcW4eHd"}' ;;
  badport) echo '{"host":"192.168.0.106","port":3400,"username":"rdp-a1b2c3","password":"GOODPW-Zq81xk3mT5vR7uYb2NcW4eHd"}' ;;
esac
STUB
chmod +x "$LT/ssh"
cat > "$LT/mock.py" <<'PY'
import json
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/api/sessions":
            open("/out/bodies.jsonl", "a").write(body.decode() + "\n")
            out = {"session_id": "sid1"}
        else:
            out = {"ticket": "wst_t"}
        d = json.dumps(out).encode()
        self.send_response(200); self.send_header("Content-Length", str(len(d))); self.end_headers(); self.wfile.write(d)
HTTPServer(("127.0.0.1", 8089), H).serve_forever()
PY
mklauncher() {  # $1 = rdp stored password ("" for none)
  jq -n --arg pw "$1" '{key:"k", rdp:{host:"192.168.0.106",port:3389,username:"edmund",password:$pw},
    vnc:{host:"172.30.32.20",port:5900,password:""}, rdp_nets:["127.0.0.0/8","192.168.0.106/32"],
    broker:{enabled:true,user:"edmundhighcock",host:"192.168.0.106",key:"/data/ssh/id_ed25519",
            known_hosts:"/data/ssh/known_hosts",key_type:"ssh-ed25519"}}' > "$LT/l.json"
}
start_lt() {
docker rm -f rg-lt >/dev/null 2>&1
docker run -d --name rg-lt -v "$LT:/out" -v "$LT/ssh:/usr/local/bin/ssh:ro" -e BROKER_TIMEOUT=3 -e LAUNCHER_CONFIG=/out/l.json \
  -e RUSTGUAC_API=http://127.0.0.1:8089 --entrypoint sh $IMG -c \
  'python3 /out/mock.py & exec python3 /opt/launcher/launcher.py 2>>/out/launcher.log' >/dev/null
sleep 2
}
mklauncher ""; start_lt
LU=http://127.0.0.1:8090
lt() {  # mode -> sets HDR, PAGE, BODY (last session body), LLOG
  echo "$1" > "$LT/mode"; : > "$LT/bodies.jsonl"; : > "$LT/launcher.log"
  docker exec rg-lt sh -c ': > /out/bodies.jsonl'
  PAGE=$(docker exec rg-lt curl -s -D /tmp/h "$LU/launch/rdp?w=1024&h=768")
  HDR=$(docker exec rg-lt head -1 /tmp/h | tr -d '\r')
  LOCN=$(docker exec rg-lt sh -c "tr -d '\r' </tmp/h | awk 'tolower(\$1)==\"location:\"{print \$2}'")
  BODY=$(cat "$LT/bodies.jsonl"); LLOG=$(cat "$LT/launcher.log")
}
jqb() { jq -r "$1" <<<"$BODY"; }

lt good
has "(a) good broker: redirect" "302" "$HDR"
has "(a) redirects to client page" '^\.\./client/sid1?ticket=wst_t&rg=rdp$' "$LOCN"
expect "(a) session security nla" nla "$(jqb .security)"
expect "(a) session ignore_cert" true "$(jqb .ignore_cert)"
expect "(a) session enable_gfx" true "$(jqb .enable_gfx)"
expect "(a) session enable_h264" true "$(jqb .enable_h264)"
expect "(a) session username" rdp-a1b2c3 "$(jqb .username)"
expect "(a) session password is the issued one" "$GOODPW" "$(jqb .password)"
expect "(a) session port from broker" 3391 "$(jqb .port)"
expect "(a) session host" 192.168.0.106 "$(jqb .hostname)"
has "(a) log: broker ok, port" "broker ok, port 3391" "$LLOG"
hasnt "(a) password not in launcher log" "$GOODPW" "$LLOG"
hasnt "(a) password not in response" "$GOODPW" "$PAGE$HDR$LOCN"
ARGS=$(cat "$LT/ssh.args")
has "ssh: BatchMode" "BatchMode=yes" "$ARGS"
has "ssh: strict host key checking" "StrictHostKeyChecking=yes" "$ARGS"
has "ssh: pinned known_hosts" "UserKnownHostsFile=/data/ssh/known_hosts" "$ARGS"
has "ssh: user@host, no remote command" "edmundhighcock@192.168.0.106\$" "$ARGS"
hasnt "ssh: never accept-new / no checking" "accept-new\|StrictHostKeyChecking=no" "$ARGS"
ALLLOG="$LLOG"

for m in err:"broker failed: exit 1: no desktop session" garbage:"broker failed: bad response" badhost:"broker failed: host not allowed" badport:"broker failed: port out of range"; do
  mode=${m%%:*}; want=${m#*:}
  lt $mode
  has "($mode) fallback login page, no session created" 'type="password"' "$PAGE"
  expect "($mode) no session created" "" "$BODY"
  has "($mode) username prefilled" 'value="edmund"' "$PAGE"
  has "($mode) log reason" "$want" "$LLOG"
  hasnt "($mode) no password/garbage in log" "$GOODPW\|GARBAGE" "$LLOG"
  hasnt "($mode) no password/garbage on page" "$GOODPW\|GARBAGE" "$PAGE"
  ALLLOG="$ALLLOG$LLOG"
done
T0=$(date +%s); lt hang; T1=$(date +%s)
has "(d) hang: fallback login page" 'type="password"' "$PAGE"
has "(d) hang: log timed out" "broker failed: timed out" "$LLOG"
[ $((T1 - T0)) -le 8 ] && ok "(d) hang cut off by the timeout ($((T1 - T0)) s)" || bad "(d) hang took $((T1 - T0)) s"
expect "(d) hung ssh process was killed" 0 "$(docker exec rg-lt sh -c 'n=0; for c in /proc/[0-9]*/comm; do [ "$(cat $c 2>/dev/null)" = sleep ] && n=$((n+1)); done; echo $n')"
ALLLOG="$ALLLOG$LLOG"

# Fallback form: typed login creates a plain session (no security override), used once.
echo err > "$LT/mode"; : > "$LT/bodies.jsonl"; : > "$LT/launcher.log"
TYPEDPW=TYPED-pw-8d2f
RESP=$(docker exec rg-lt curl -s -D - -o /dev/null --data-urlencode username=edmund --data-urlencode "password=$TYPEDPW" -d w=1024 -d h=768 "$LU/launch/rdp")
BODY=$(cat "$LT/bodies.jsonl")
has "form POST redirects to the client" "302" "$RESP"
expect "form POST: username" edmund "$(jqb .username)"
expect "form POST: typed password sent to rustguac" "$TYPEDPW" "$(jqb .password)"
expect "form POST: configured rdp port" 3389 "$(jqb .port)"
expect "form POST: no NLA override" null "$(jqb '.security')"
expect "form POST: ignore_cert" true "$(jqb .ignore_cert)"
expect "form POST: width" 1024 "$(jqb .width)"
ALLLOG="$ALLLOG$(cat "$LT/launcher.log")"
expect "form POST without password rejected" 400 "$(docker exec rg-lt curl -s -o /dev/null -w '%{http_code}' -d username=x "$LU/launch/rdp")"
hasnt "typed password never in launcher log" "$TYPEDPW" "$(cat "$LT/launcher.log")"
hasnt "typed/issued passwords not left in any file in /out" "$GOODPW\|$TYPEDPW" "$(grep -rl "$GOODPW\|$TYPEDPW" "$LT" --exclude=bodies.jsonl --exclude=ssh 2>/dev/null)"
hasnt "(all cases) issued password never in launcher logs" "$GOODPW" "$ALLLOG"
hasnt "(all cases) issued password not in container logs" "$GOODPW" "$(docker logs rg-lt 2>&1)"

# Legacy: a stored rdp_password is still used when the broker fails (compatibility).
mklauncher "LEGACY-pw-1"; start_lt
lt err
has "legacy stored password: session created without the form" "302" "$HDR"
expect "legacy stored password used" LEGACY-pw-1 "$(jqb .password)"
docker rm -f rg-lt >/dev/null

# Memory (idle).
sleep 3
echo "info: idle memory: $(docker stats --no-stream --format '{{.MemUsage}}' rg-app)"
echo "info: per process RSS (kB): $(docker exec rg-app sh -c 'for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); r=$(awk "/VmRSS/{print \$2}" $p/status 2>/dev/null); [ -n "$r" ] && echo "$n=$r"; done' | tr '\n' ' ')"

echo "$FAILS failed"
exit $FAILS
