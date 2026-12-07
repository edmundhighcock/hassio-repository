#!/usr/bin/env bash
# install-key.sh <public-key-file> <ha-host-ip>
# Run as the desktop user (not root).
#
# WHAT THIS CHANGES (and nothing else):
#   * copies ~/.ssh/authorized_keys to ~/.ssh/authorized_keys.bak-<stamp> (mode 600)
#   * appends ONE line to ~/.ssh/authorized_keys:
#       command="<abs path of krdp-broker>",restrict,from="<ha-host-ip>" <key> krdp-broker
#     so that key can only run krdp-broker, and only from <ha-host-ip>.
# To revoke: delete that line from ~/.ssh/authorized_keys.
set -uo pipefail

if [ $# -ne 2 ]; then echo "usage: $0 <public-key-file> <ha-host-ip>" >&2; exit 2; fi
KEYFILE="$1"; IP="$2"
[ "$(id -u)" -ne 0 ] || { echo "run as your normal user, not root" >&2; exit 2; }

BROKER="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)/krdp-broker"
[ -x "$BROKER" ] || { echo "krdp-broker not found or not executable: $BROKER" >&2; exit 1; }
case "$BROKER" in *\"*|*\\*) echo "unsupported characters in path" >&2; exit 1;; esac

[ -f "$KEYFILE" ] || { echo "no such file: $KEYFILE" >&2; exit 2; }
if [ "$(grep -c . "$KEYFILE")" -ne 1 ]; then echo "key file must contain exactly one key line" >&2; exit 2; fi
KEY=$(grep . "$KEYFILE" | head -n1)
if ! printf '%s\n' "$KEY" | grep -Eq '^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)) [A-Za-z0-9+/=]+( [^"]*)?$'; then
  echo "not a single ssh-ed25519/ecdsa/rsa public key line" >&2; exit 2
fi
# keep only "type base64" (drop the comment; no options allowed)
KEY=$(printf '%s\n' "$KEY" | awk '{print $1" "$2}')

if ! printf '%s\n' "$IP" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$'; then
  echo "not an IPv4 address: $IP" >&2; exit 2
fi
for o in ${IP//./ }; do [ "$o" -le 255 ] || { echo "not an IPv4 address: $IP" >&2; exit 2; }; done

mkdir -p "$HOME/.ssh" && chmod 700 "$HOME/.ssh"
AK="$HOME/.ssh/authorized_keys"
B64=$(printf '%s\n' "$KEY" | awk '{print $2}')
if [ -f "$AK" ] && grep -qF -- "$B64" "$AK"; then
  echo "this key is already in $AK; refusing" >&2; exit 1
fi

if [ -f "$AK" ]; then
  BAK="$AK.bak-$(date +%Y%m%d-%H%M%S)"
  cp -p "$AK" "$BAK" && chmod 600 "$BAK" || { echo "backup failed" >&2; exit 1; }
  echo "backup: $BAK"
fi
LINE="command=\"$BROKER\",restrict,from=\"$IP\" $KEY krdp-broker"
touch "$AK" && chmod 600 "$AK"
# ensure the file ends in a newline before appending
if [ -s "$AK" ] && [ -n "$(tail -c1 "$AK")" ]; then echo >> "$AK"; fi
printf '%s\n' "$LINE" >> "$AK" || { echo "append failed" >&2; exit 1; }

echo "Added to $AK:"
echo "$LINE"
echo
echo "To revoke: delete that line (the one ending in 'krdp-broker') from $AK."
