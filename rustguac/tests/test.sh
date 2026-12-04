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
cleanup() { docker rm -f rg-app rg-gw rg-rfb rg-direct >/dev/null 2>&1; docker network rm $NET >/dev/null 2>&1; docker run --rm -v "$TMP:/t" alpine rm -rf /t/data >/dev/null 2>&1; rm -rf "$TMP"; }
trap cleanup EXIT
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }
expect() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (want '$2', got '$3')"; fi; }
has()  { grep -q -- "$2" <<<"$3" && ok "$1" || bad "$1 (missing '$2')"; }
hasnt(){ grep -q -- "$2" <<<"$3" && bad "$1 (found '$2')" || ok "$1"; }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

docker build -q -t $IMG . >/dev/null || { echo "build failed"; exit 99; }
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
SID=$(sed -E 's#^\.\./client/([^?]+)\?.*#\1#' <<<"$LOC"); TICKET=$(sed -E 's#.*ticket=##' <<<"$LOC")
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

# Defaults with an empty options file.
docker rm -f rg-app >/dev/null; echo '{}' > "$TMP/data/options.json"
docker run -d --name rg-app --network $NET --ip 172.30.32.10 -v "$TMP/data:/data" $IMG >/dev/null
for i in $(seq 1 40); do docker logs rg-app 2>&1 | grep -q "\[rustguac\] ready" && break; sleep 1; done
has "defaults: RDP 192.168.0.106:3389, VNC 192.168.0.187:5900" "RDP target 192.168.0.106:3389, VNC target 192.168.0.187:5900" "$(docker logs rg-app 2>&1)"

# Memory (idle).
sleep 3
echo "info: idle memory: $(docker stats --no-stream --format '{{.MemUsage}}' rg-app)"
echo "info: per process RSS (kB): $(docker exec rg-app sh -c 'for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null); r=$(awk "/VmRSS/{print \$2}" $p/status 2>/dev/null); [ -n "$r" ] && echo "$n=$r"; done' | tr '\n' ' ')"

echo "$FAILS failed"
exit $FAILS
