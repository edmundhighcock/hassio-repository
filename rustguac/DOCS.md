# rustguac (browser remote desktop)

Opens RDP (and VNC) sessions to LAN machines in the Home Assistant sidebar
("Remote Desktop"), so they are reachable wherever Home Assistant is, including
through Nabu Casa. It is [rustguac](https://github.com/sol1/rustguac) v1.15.3,
a Rust replacement for the Apache Guacamole Java webapp, plus the matching
`guacd` (Guacamole's C daemon, which speaks RDP and VNC) from the same
release. No Java.

## Using it

1. Fill in the options (below), save, restart the add-on.
2. Open **Remote Desktop** in the sidebar. Click **RDP** or **VNC**.
   The session opens in the panel at the size of the window.
3. The *Active sessions* and *rustguac console* links on the front page open
   rustguac's own pages, which need no separate login.

The remote desktop is KDE Plasma's **KRdp** on the Linux desktop `resilience`
(192.168.0.106). The server certificate is self-signed, so certificate errors
are ignored for RDP.

## RDP logins: the one-time broker

Do not store the desktop password in the add-on. Instead, when you click
**RDP** the add-on runs `ssh` to the RDP host. A forced command there
(`host-broker/krdp-broker`) starts a temporary KRdp server on port 3390-3399
with a random one-time username and password and prints them. The add-on uses
them straight away (NLA security), keeps them in memory only, and never logs or
writes them.

Setup:

1. Start the add-on. Its log shows one line starting
   `RDP BROKER PUBLIC KEY (...)` followed by the public key. The key pair is
   generated once in `/data/ssh` and the private key is never printed.
2. Save that public key to a file on the RDP host and run
   `host-broker/install-key.sh /path/to/key.pub <add-on host IP>` as the desktop
   user (see `host-broker/README.md`).
3. Open **Remote Desktop** and click **RDP**.

The key can only issue sessions (no shell, no forwarding). To revoke it, delete
its line from `~/.ssh/authorized_keys` on the RDP host.

The RDP host's SSH host key is pinned: `rdp_broker_host_key` (default is the
real key of `resilience`; it is public) is written to a known_hosts file and
checked strictly. If it is empty or malformed the broker is disabled and the
log says so. Set `rdp_broker_enabled: false` to turn the broker off.

**Fallback.** If the broker is disabled, times out (about 15 s), fails or
returns something invalid, RDP connects to `rdp_host:rdp_port` (normal KRdp,
3389) with no stored credentials. rustguac's browser client has no credential
prompt, so the add-on shows a small login page instead: username prefilled from
`rdp_username`, you type the password. It is used once to open the session and
then discarded. `rdp_password` is a legacy option: **do not set it**; if it is
still set it is used in the fallback instead of the login page.

**Dropped connections.** The browser's websocket can drop on its own every
10-20 minutes (Nabu Casa remote access). rustguac cannot resume a session, and
the one-time RDP login is spent, so the add-on retries by itself: 3, 10 and
30 s after a drop it asks the launcher for a fresh login and a new session
(at most three times in a row; the dialog has a Cancel link). **Reconnect** does
the same at once, and **Close** returns to the launcher page. Disconnect, which
you press yourself, is never retried.

**Repeated clicks.** After you click, both buttons show "Connecting..." and
ignore further clicks. Launches are also serialised in the add-on: a second
request (a reload, a double click, a stale tab) within 45 s of a launch of the
same kind whose session has no browser yet is sent to that same session, with a
fresh ticket, instead of using another broker login and session slot. If
rustguac is full, the add-on first deletes its own sessions that never got a
browser (older than 15 s); sessions with a browser attached are never touched.
If there is still no room, or the broker has 3 instances running, you get a page
saying a connection is still being set up or closing: wait a minute (unused
logins and sessions expire after 60-120 s) and press **Try again**.

## Options

All are optional and have defaults.

| Option | Default | Notes |
|---|---|---|
| `rdp_host` | `192.168.0.106` | IPv4 literal recommended (see allow-list) |
| `rdp_port` | `3389` | |
| `rdp_username` | empty | prefills the fallback login page |
| `rdp_password` | unset | legacy; do not set (see above) |
| `rdp_broker_enabled` | `true` | |
| `rdp_broker_user` | `edmundhighcock` | SSH user on the RDP host |
| `rdp_broker_host` | `rdp_host` | SSH host of the broker |
| `rdp_broker_host_key` | resilience's ed25519 key | pinned; empty disables broker |
| `vnc_host` | `192.168.0.187` | |
| `vnc_port` | `5900` | |
| `vnc_password` | unset | |
| `mac_left_option_as_alt` | `true` | Mac browsers: left Option sent as Alt, right Option as AltGr. `false` = both as AltGr (Guacamole's default). Hard-refresh the panel after changing. |

VNC credentials, and any typed or broker-issued RDP login, are used only by a
small server-side helper and by guacd. They are not written to the config
rustguac reads, not logged, and never sent to the browser.

## Authentication

Home Assistant's ingress already authenticated you, and the container accepts
connections only from the Supervisor's ingress gateway (172.30.32.2).
rustguac has no "trust the proxy" mode; its own options are OIDC and API keys.
On first start the add-on creates an admin API key named `ha-ingress`, stores
it in `/data/ingress_api_key` (mode 600), and nginx adds it as a bearer token to
every request it forwards. So there is **no rustguac login screen and no
password to remember**. The key is not displayed anywhere and never reaches
the browser. Anyone who can open the panel (admins only, `panel_admin: true`)
can use every connection. If the key file is lost the add-on rotates the key on
next start.

## Network and allow-list

No host port is published. rustguac and guacd listen on 127.0.0.1 inside the
container. rustguac's own allow-lists restrict targets to the configured RDP
and VNC hosts (as /32 when they are IPv4 literals, otherwise to the private
ranges) and localhost. SSH and web sessions are disabled by the allow-list.

## Limits

- At most **2 concurrent sessions** (`max_sessions`), which bounds memory
  (the broker allows 3 one-time logins; unused ones expire after 60-120 s).
  Idle, the add-on uses about 35 MiB (rustguac ~25 MB, guacd ~16 MB, the
  launcher ~21 MB, nginx ~12 MB RSS). A session adds a guacd process.
- Session recording is off.
- The add-on cannot set a Docker memory limit itself; Supervisor add-ons have
  no such option.

## How the ingress prefix is handled

rustguac's pages use root-absolute URLs (`/api/...`, `/ws/...`, `/x.html`) and
it has no base-path setting. nginx rewrites the quoted absolute URLs in the
HTML and JavaScript it serves, using the `X-Ingress-Path` header (accepted
only if it has the exact `/api/hassio_ingress/<token>` shape). The websocket
path is covered by the same rewrite. rustguac's own framing headers are
removed so Home Assistant can show it in the panel. If a rustguac update adds
new root-absolute pages or assets, they need adding to the list in `run.sh`;
`tests/test.sh` checks for unprefixed URLs in the main pages.

## Tests

`tests/test.sh` builds the amd64 image and runs it behind a stand-in ingress
gateway at 172.30.32.2 that adds the prefix. It checks the 403 for other
clients, the prefix rewrite, no-login access, the websocket handshake, that
guacd reaches a (fake) VNC target through a launched session, that credentials
appear in no log or response, that the key survives a restart, and that
parallel launches share one session, orphans are freed and the capacity page
appears (stub ssh and a stateful mock of rustguac's API). `tests/*.test.js` check
the launcher page and `rg-reconnect.js` under a stub DOM. A real RDP
session needs a reachable RDP server and was not part of it.

## Licences

rustguac and guacd: Apache-2.0. The iframe-focus snippet follows an idea in
alexbelgium's Guacamole add-on (MIT).
