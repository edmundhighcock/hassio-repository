# KRdp one-time credential broker

A small host-side helper for the desktop machine. A Home Assistant host runs
`ssh -i <key> youruser@desktop-host`; the key is restricted to run only
`krdp-broker`, which starts a temporary KRdp server (`krdpserver`) with a random
one-time username and password on a free port and prints them as one JSON line.
rustguac connects with those, so the desktop user's real password is never
stored on the Home Assistant host. The normal KRdp service (port 3389) is never
touched.

## Security model

- The SSH key can only issue sessions (`command=...,restrict,from="<ha-host-ip>"`);
  it gives no shell, forwarding or tty. `status` and `issue` are the only commands.
- Revoke by deleting the key's line from `~/.ssh/authorized_keys`.
- Each session has a random user `rdp-<6 hex>` and a 24-character password. The
  password exists only in the transient systemd user unit / process arguments
  for the session (briefly visible to the same user's `ps`), and in the JSON
  sent over SSH. It is never logged.
- Temporary instances are NLA-only: the RDP client must use NLA security.
- A reaper stops an instance never used within `CONNECT_WINDOW`, or idle for more
  than `IDLE_GRACE` after the last client left. `MAX_LIFETIME` is a hard cap.
- At most `MAX_INSTANCES` run at once; a notification is shown on each issue.
- Fallback: if the broker is unavailable, connect normally to KRdp on 3389 and
  type your password.

## Install

On the desktop host, as your normal user:

1. Generate a key on the Home Assistant host (`ssh-keygen -t ed25519`) and copy
   the `.pub` file across.
2. `./install-key.sh /path/to/key.pub 192.0.2.10` (the Home Assistant host's IP).
   It backs up `authorized_keys`, appends the restricted line and prints how to revoke.
3. Test from the Home Assistant host: `ssh -i <key> youruser@desktop-host issue`.

## JSON interface

- `issue` (or no command) prints one line:
  `{"host":"192.0.2.20","port":3390,"username":"rdp-a1b2c3","password":"...","connect_within_seconds":120,"expires":"2025-01-01T12:00:00+00:00"}`
- `status` prints `{"instances":[{"port":3390,"username":"rdp-a1b2c3","started":"..."}]}` (no passwords).
- Errors: `{"error":"..."}`; exit 1 for failures (e.g. `no desktop session`,
  `too many instances`), exit 2 for an unknown command.

## Configuration

Optional `${XDG_CONFIG_HOME:-$HOME/.config}/krdp-broker.conf` (shell `KEY=value`;
ignored unless owned by you and not group/world-writable). Environment
variables `KRDP_BROKER_<KEY>` override it.

| Key | Default |
| --- | --- |
| PORT_MIN / PORT_MAX | 3390 / 3399 |
| MAX_INSTANCES | 3 |
| CONNECT_WINDOW (s) | 120 |
| IDLE_GRACE (s) | 60 |
| MAX_LIFETIME (s) | 43200 |
| STATE_DIR | `${XDG_STATE_HOME:-$HOME/.local/state}/krdp-broker` |
| NOTIFY | 1 (`notify-send`) |

The log is `$STATE_DIR/broker.log` (time, event, client IP, port, username).

## Requirements

KDE Plasma 6.8+ with KRdp (`/usr/bin/krdpserver`) in a running desktop session,
a systemd user session, `openssl`, `ss` (iproute2), and an SSH server. Optional:
`notify-send`, `xfreerdp` (for `test-broker.sh`). Run `./test-broker.sh` on the
desktop host to self-test (takes about 2 minutes).
