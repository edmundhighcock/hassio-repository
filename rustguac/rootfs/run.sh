#!/bin/bash
# Start order: config -> admin key -> guacd -> rustguac -> launcher -> nginx.
# Credentials from /data/options.json are copied only into /run/rustguac/launcher.json
# (0600, owned by the unprivileged user) and are never logged or put in argv.
set -euo pipefail

OPTIONS=${OPTIONS:-/data/options.json}
DATA=${DATA_DIR:-/data}
RUN=/run/rustguac
APP=/opt/rustguac
RG=rustguac
mkdir -p "$RUN" "$DATA/rustguac"
chmod 755 "$RUN"
chmod a+x "$DATA"   # the unprivileged user must traverse /data to reach its own subdirectory
chown "$RG:$RG" "$DATA/rustguac"
chmod 700 "$DATA/rustguac"
umask 077

opt() { jq -r --arg k "$1" --arg d "$2" '.[$k] // $d | tostring' "$OPTIONS" 2>/dev/null || echo "$2"; }
host_ok() { [[ "$1" =~ ^[A-Za-z0-9._:-]+$ ]]; }
port_ok() { [[ "$1" =~ ^[0-9]{1,5}$ ]] && [ "$1" -ge 1 ] && [ "$1" -le 65535 ]; }

RDP_HOST=$(opt rdp_host 192.168.0.106); RDP_PORT=$(opt rdp_port 3389)
VNC_HOST=$(opt vnc_host 192.168.0.187); VNC_PORT=$(opt vnc_port 5900)
host_ok "$RDP_HOST" || { echo "[rustguac] invalid rdp_host, using default"; RDP_HOST=192.168.0.106; }
host_ok "$VNC_HOST" || { echo "[rustguac] invalid vnc_host, using default"; VNC_HOST=192.168.0.187; }
port_ok "$RDP_PORT" || RDP_PORT=3389
port_ok "$VNC_PORT" || VNC_PORT=5900

# One-time RDP credentials from an SSH broker on the RDP host. Every option is
# optional; defaults here too, because Supervisor does not back-fill options
# that a user saved before they existed.
DEFAULT_BROKER_KEY="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIAbKDbBp3rhGW/SYq1XgxK+Jjp+f5sHZw8yk5P1rWvf"
optb() { jq -r --arg k "$1" --argjson d "$2" 'if (.[$k] | type) == "boolean" then .[$k] else $d end' "$OPTIONS" 2>/dev/null || echo "$2"; }
BROKER_ENABLED=$(optb rdp_broker_enabled true)
BROKER_USER=$(opt rdp_broker_user edmundhighcock)
BROKER_HOST=$(opt rdp_broker_host "$RDP_HOST")
BROKER_HOSTKEY=$(opt rdp_broker_host_key "$DEFAULT_BROKER_KEY")
[ "$BROKER_ENABLED" = true ] || BROKER_ENABLED=false
if [ "$BROKER_ENABLED" = true ]; then
    [[ "$BROKER_USER" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "[rustguac] invalid rdp_broker_user, using default"; BROKER_USER=edmundhighcock; }
    host_ok "$BROKER_HOST" || { echo "[rustguac] invalid rdp_broker_host, using rdp_host"; BROKER_HOST=$RDP_HOST; }
fi

# Mac keyboards: left Option as a real Alt (true, default) or both Options as
# AltGr (false, Guacamole's upstream behaviour). The browser may need a hard
# refresh after a change, since Keyboard.js is a static file.
if [ "$(optb mac_left_option_as_alt true)" = false ]; then
    install -m 644 "$APP/Keyboard.js.upstream" "$APP/static/guac/Keyboard.js"
    echo "[rustguac] Mac keyboards: both Option keys sent as AltGr (upstream)"
else
    install -m 644 "$APP/Keyboard.js.leftalt" "$APP/static/guac/Keyboard.js"
    echo "[rustguac] Mac keyboards: left Option sent as Alt, right Option as AltGr"
fi

# Allow-list: the configured host as /32 when it is an IPv4 literal, else the
# private ranges (a hostname cannot be pinned without resolving it).
# Prints a JSON list body: "127.0.0.0/8", "<host>/32"... for IPv4 literals.
nets() {
    local h out='"127.0.0.0/8"'
    for h in "$@"; do
        if [[ "$h" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            out="$out, \"$h/32\""
        else
            echo '"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"'; return
        fi
    done
    echo "$out"
}
if [ "$BROKER_ENABLED" = true ]; then RDP_NETS=$(nets "$RDP_HOST" "$BROKER_HOST"); else RDP_NETS=$(nets "$RDP_HOST"); fi

# --- rustguac config (hosts and limits only; no credentials) -----------------
cat > "$RUN/config.toml" <<TOML
listen_addr = "127.0.0.1:8089"
guacd_addr = "127.0.0.1:4822"
static_path = "$APP/static"
db_path = "$DATA/rustguac/rustguac.db"
session_pending_timeout_secs = 60
session_max_duration_secs = 28800
# Memory guard on a 4 GB Pi that is also the household gateway: at most two
# concurrent sessions, each one a guacd process (tens of MB).
max_sessions = 2
max_sessions_per_user = 2
trusted_proxies = ["127.0.0.0/8"]
rdp_allowed_networks = [$RDP_NETS]
vnc_allowed_networks = [$(nets "$VNC_HOST")]
ssh_allowed_networks = ["127.0.0.0/8"]
web_allowed_networks = ["127.0.0.0/8"]

[recording]
path = "$RUN/recordings"
enabled = false
TOML
mkdir -p "$RUN/recordings"
chown -R "$RG:$RG" "$RUN/recordings"
chown "$RG:$RG" "$RUN/config.toml"

as_rg() { setpriv --reuid=$RG --regid=$RG --clear-groups "$@"; }

# --- ingress API key: generated once, kept in /data, never printed ----------
KEYFILE=$DATA/ingress_api_key
if [ ! -s "$KEYFILE" ]; then
    out=$(as_rg "$APP/bin/rustguac" -c "$RUN/config.toml" add-admin --name ha-ingress 2>&1 || true)
    key=$(printf '%s\n' "$out" | awk '/^API Key:/{print $3}')
    if [ -z "$key" ]; then   # admin exists from an earlier install, key file lost
        out=$(as_rg "$APP/bin/rustguac" -c "$RUN/config.toml" rotate-key --name ha-ingress 2>&1 || true)
        key=$(printf '%s\n' "$out" | awk '/^API Key:/{print $3}')
    fi
    [ -n "$key" ] || { echo "[rustguac] ERROR: could not create the ingress API key"; exit 1; }
    printf '%s' "$key" > "$KEYFILE"
    echo "[rustguac] generated ingress API key (stored in /data, not shown)"
fi
KEY=$(cat "$KEYFILE")

# --- SSH key for the broker: generated once in /data, owned by the unprivileged
# user (the launcher runs ssh as it). Only the PUBLIC key is ever printed.
SSHDIR=$DATA/ssh
mkdir -p "$SSHDIR"; chown "$RG:$RG" "$SSHDIR"; chmod 700 "$SSHDIR"
SSHKEY=$SSHDIR/id_ed25519
if [ ! -s "$SSHKEY" ]; then
    rm -f "$SSHKEY" "$SSHKEY.pub"
    as_rg ssh-keygen -q -t ed25519 -N "" -C "rustguac-ha-addon" -f "$SSHKEY" >/dev/null 2>&1 \
        || { echo "[rustguac] ERROR: could not generate the broker SSH key"; exit 1; }
    echo "[rustguac] generated a new broker SSH key in /data/ssh"
fi
chown "$RG:$RG" "$SSHKEY"; chmod 600 "$SSHKEY"
PUBKEY=$(as_rg ssh-keygen -y -f "$SSHKEY" 2>/dev/null | awk '{print $1" "$2}') || PUBKEY=""
[ -n "$PUBKEY" ] || { echo "[rustguac] ERROR: broker SSH key is unreadable"; exit 1; }
echo "[rustguac] RDP BROKER PUBLIC KEY (install on the RDP host with host-broker/install-key.sh): $PUBKEY rustguac-ha-addon"

# Host-key pinning: known_hosts is written from the option and only ever
# consulted with StrictHostKeyChecking=yes.
BROKER_KEYTYPE=""
if [ "$BROKER_ENABLED" = true ]; then
    read -r hk_type hk_blob _ <<<"$BROKER_HOSTKEY"
    if [[ "$hk_type" =~ ^(ssh-ed25519|ecdsa-sha2-nistp(256|384|521)|ssh-rsa)$ && "$hk_blob" =~ ^AAAA[A-Za-z0-9+/]+=*$ ]]; then
        BROKER_KEYTYPE=$hk_type
        printf '%s %s %s\n' "$BROKER_HOST" "$hk_type" "$hk_blob" > "$SSHDIR/known_hosts"
        chown "$RG:$RG" "$SSHDIR/known_hosts"; chmod 600 "$SSHDIR/known_hosts"
    else
        echo "[rustguac] RDP broker disabled: rdp_broker_host_key is empty or malformed (fallback: you type the RDP login)"
        BROKER_ENABLED=false
    fi
fi
[ "$BROKER_ENABLED" = true ] && echo "[rustguac] RDP broker enabled: ${BROKER_USER}@${BROKER_HOST}, host key pinned (${BROKER_KEYTYPE})" \
    || echo "[rustguac] RDP broker not in use; RDP asks for the login"

# --- launcher config (credentials live only here and in the nginx include) --
jq -n \
  --arg key "$KEY" \
  --arg rh "$RDP_HOST" --argjson rp "$RDP_PORT" \
  --arg ru "$(opt rdp_username '')" --arg rpw "$(opt rdp_password '')" \
  --arg vh "$VNC_HOST" --argjson vp "$VNC_PORT" \
  --arg vpw "$(opt vnc_password '')" \
  --argjson benabled "$BROKER_ENABLED" --arg buser "$BROKER_USER" --arg bhost "$BROKER_HOST" \
  --arg bkey "$SSHKEY" --arg bkh "$SSHDIR/known_hosts" --arg bkt "$BROKER_KEYTYPE" \
  --argjson nets "[$RDP_NETS]" \
  '{key:$key, rdp:{host:$rh,port:$rp,username:$ru,password:$rpw}, vnc:{host:$vh,port:$vp,password:$vpw},
    rdp_nets:$nets, broker:{enabled:$benabled,user:$buser,host:$bhost,key:$bkey,known_hosts:$bkh,key_type:$bkt}}' \
  > "$RUN/launcher.json"
chown "$RG:$RG" "$RUN/launcher.json"

# nginx: the injected key header, and ingress-path rewriting. rustguac's UI
# uses root-absolute URLs ("/api/...", "/ws/...", "/x.html") and has no base
# path option, so the prefix Supervisor puts in X-Ingress-Path is spliced into
# every quoted absolute URL in the HTML/JS it serves.
printf 'proxy_set_header Authorization "Bearer %s";\n' "$KEY" > "$RUN/auth.conf"
emit() {   # from, to: pick a quote that does not occur in the argument
    local d='"'
    [[ "$1" == *'"'* ]] && d="'"
    printf 'sub_filter %s%s%s %s%s%s;\n' "$d" "$1" "$d" "$d" "$2" "$d"
}
{
    for q in '"' "'" '`'; do
        for p in /api/ /auth/ /ws/ /client/ /guac/ /themes/ \
                 /index.html /connections.html /docs.html /recordings.html /tokens.html \
                 /sessions.html /reports.html /admin.html /launch.html /client.html \
                 /rustguac.css /logo.svg /ui.js /search.js /filters.js; do
            emit "${q}${p}" "${q}\$rg_prefix${p}"
        done
    done
    # "window.location.href = '/';" jumps back to the ingress root (the launcher)
    emit "href = '/';" "href = '\$rg_prefix/';"
} > "$RUN/rewrite.conf"
chmod 644 "$RUN/rewrite.conf"; chmod 600 "$RUN/auth.conf"
cp /etc/nginx/rustguac.conf "$RUN/nginx.conf"
nginx -t -c "$RUN/nginx.conf" >/dev/null 2>&1 || { nginx -t -c "$RUN/nginx.conf"; exit 1; }

# --- processes ----------------------------------------------------------------
PIDS=()
cleanup() { kill "${PIDS[@]}" 2>/dev/null || true; wait 2>/dev/null || true; }
trap cleanup TERM INT

# guacd: loopback only, no TLS needed on the loopback hop. Single-threaded
# glibc arenas keep its resident size down.
MALLOC_ARENA_MAX=2 as_rg "$APP/sbin/guacd" -b 127.0.0.1 -l 4822 -L info -f &
PIDS+=($!)
sleep 0.5
kill -0 "${PIDS[0]}" 2>/dev/null || { echo "[rustguac] ERROR: guacd failed to start"; exit 1; }

MALLOC_ARENA_MAX=2 as_rg "$APP/bin/rustguac" --config "$RUN/config.toml" serve &
PIDS+=($!)

as_rg env LAUNCHER_CONFIG="$RUN/launcher.json" /opt/launcher/launcher.py &
PIDS+=($!)

for _ in $(seq 1 30); do
    curl -fs -o /dev/null http://127.0.0.1:8089/api/health && break
    sleep 1
done
curl -fs -o /dev/null http://127.0.0.1:8089/api/health || { echo "[rustguac] ERROR: rustguac did not come up"; exit 1; }

nginx -c "$RUN/nginx.conf" -g 'daemon off;' &
PIDS+=($!)
echo "[rustguac] ready: RDP target ${RDP_HOST}:${RDP_PORT}, VNC target ${VNC_HOST}:${VNC_PORT}"

# If any child exits, stop the rest and exit so the Supervisor restarts us.
set +e
wait -n "${PIDS[@]}"
status=$?
echo "[rustguac] a component exited (status $status); stopping"
cleanup
exit "${status:-1}"
