#!/usr/bin/env bash
# Automated test for krdp-broker. Run on the desktop host inside the live
# desktop session. Never prints passwords.
set -uo pipefail

HERE=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)
BROKER="$HERE/krdp-broker"
TMP=$(mktemp -d)
export KRDP_BROKER_STATE_DIR="$TMP/state"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
FAILS=0

pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1"; FAILS=$((FAILS+1)); }
check() { # desc rc
  if [ "$2" -eq 0 ]; then pass "$1"; else fail "$1"; fi
}

cleanup() {
  for u in $(systemctl --user list-units 'krdp-broker-*' --plain --no-legend --all 2>/dev/null | awk '{print $1}'); do
    systemctl --user stop "$u" >/dev/null 2>&1
  done
  rm -rf "$TMP"
}
trap cleanup EXIT

issue() {
  SSH_ORIGINAL_COMMAND=issue SSH_CLIENT="192.0.2.36 5555 22" \
  SSH_CONNECTION="192.0.2.36 5555 127.0.0.1 22" \
  KRDP_BROKER_CONNECT_WINDOW=45 KRDP_BROKER_IDLE_GRACE=20 KRDP_BROKER_NOTIFY=0 \
  "$BROKER" 2>/dev/null
}
jget() { python3 -I -c 'import json,sys; print(json.loads(sys.argv[1])[sys.argv[2]])' "$1" "$2"; }

# (a) issue
J=$(issue); rc=$?
python3 -I -c 'import json,sys; d=json.loads(sys.argv[1]); assert d["port"] and d["username"].startswith("rdp-") and len(d["password"])==24 and d["host"]=="127.0.0.1"' "$J" 2>/dev/null
check "(a) issue returns valid JSON (rc=$rc)" $(( rc | $? ))
PORT=$(jget "$J" port 2>/dev/null); USER_=$(jget "$J" username 2>/dev/null); PW=$(jget "$J" password 2>/dev/null)
T0=$SECONDS

# (b) xfreerdp
if command -v xfreerdp >/dev/null 2>&1; then
  xfreerdp /v:127.0.0.1:"$PORT" /u:"$USER_" /p:"$PW" /cert:ignore /auth-only >/dev/null 2>&1
  check "(b) correct credentials accepted" $?
  xfreerdp /v:127.0.0.1:"$PORT" /u:"$USER_" /p:"wrong${PW:0:8}" /cert:ignore /auth-only >/dev/null 2>&1
  [ $? -ne 0 ]; check "(b) wrong password rejected" $?
else
  echo "SKIP: (b) xfreerdp not installed"
fi

# (c) status / unknown
S=$(SSH_ORIGINAL_COMMAND=status KRDP_BROKER_NOTIFY=0 "$BROKER" 2>/dev/null)
python3 -I -c 'import json,sys; d=json.loads(sys.argv[1]); assert any(i["port"]==int(sys.argv[2]) for i in d["instances"])' "$S" "$PORT" 2>/dev/null
check "(c) status lists instance" $?
case "$S" in *"$PW"*|*password*) fail "(c) status leaks password";; *) pass "(c) status has no password";; esac
SSH_ORIGINAL_COMMAND="rm -rf /" "$BROKER" >/dev/null 2>&1; rc=$?
[ "$rc" -eq 2 ]; check "(c) unknown command exits 2 (rc=$rc)" $?

# (f) main KRdp untouched
systemctl --user is-active --quiet app-org.kde.krdpserver.service
check "(f) main KRdp service still active" $?

# (d) reaper after the 45 s window
echo "waiting for reaper (up to 90 s)..."
while [ $((SECONDS - T0)) -lt 90 ]; do
  systemctl --user is-active --quiet "krdp-broker-$PORT.service" || break
  sleep 3
done
systemctl --user is-active --quiet "krdp-broker-$PORT.service"; [ $? -ne 0 ]
check "(d) reaper stopped the unit" $?
[ -z "$(ss -Htln "( sport = :$PORT )")" ]; check "(d) port closed" $?
grep -q " issued .* $PORT $USER_\$" "$KRDP_BROKER_STATE_DIR/broker.log"; check "(d) log has issued" $?
grep -q " reaped .* $PORT $USER_\$" "$KRDP_BROKER_STATE_DIR/broker.log"; check "(d) log has reaped" $?
grep -qF -- "$PW" "$KRDP_BROKER_STATE_DIR/broker.log"; [ $? -ne 0 ]; check "(d) log has no password" $?

# (e) cap
ok=0
for i in 1 2 3; do J=$(issue) && python3 -I -c 'import json,sys; json.loads(sys.argv[1])["port"]' "$J" 2>/dev/null && ok=$((ok+1)); done
[ "$ok" -eq 3 ]; check "(e) three sessions issued" $?
J4=$(issue); rc4=$?
[ "$rc4" -ne 0 ] && case "$J4" in *'"error"'*) true;; *) false;; esac
check "(e) fourth refused (rc=$rc4)" $?
grep -q " refused " "$KRDP_BROKER_STATE_DIR/broker.log"; check "(e) refusal logged" $?
for u in $(systemctl --user list-units 'krdp-broker-*' --plain --no-legend --all | awk '{print $1}'); do
  systemctl --user stop "$u" >/dev/null 2>&1
done
sleep 1
[ -z "$(systemctl --user list-units 'krdp-broker-*' --plain --no-legend | head -n1)" ]; check "(e) cleanup" $?
systemctl --user is-active --quiet app-org.kde.krdpserver.service; check "(f) main KRdp still active at end" $?

echo "failures: $FAILS"
[ "$FAILS" -eq 0 ]
