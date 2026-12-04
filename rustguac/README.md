# rustguac (browser remote desktop)

Home Assistant add-on. Read DOCS.md (identical) for usage.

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
(192.168.0.106, port 3389). KRdp's username and password are set in KDE:
System Settings > Remote Desktop. Put those in `rdp_username` / `rdp_password`.
If left empty, the remote end asks for them inside the session.
The server certificate is self-signed, so certificate errors are ignored for
RDP.

## Options

All are optional and have defaults.

| Option | Default | Notes |
|---|---|---|
| `rdp_host` | `192.168.0.106` | IPv4 literal recommended (see allow-list) |
| `rdp_port` | `3389` | |
| `rdp_username` | empty | |
| `rdp_password` | unset | shown masked in the form |
| `vnc_host` | `192.168.0.187` | |
| `vnc_port` | `5900` | |
| `vnc_password` | unset | |

Credentials are used only by a small server-side helper and by guacd. They are
not written to the config rustguac reads, not logged, and never sent to the
browser.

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

- At most **2 concurrent sessions** (`max_sessions`), which bounds memory.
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
appear in no log or response, and that the key survives a restart. A real RDP
session needs a reachable RDP server and was not part of it.

## Licences

rustguac and guacd: Apache-2.0. The iframe-focus snippet follows an idea in
alexbelgium's Guacamole add-on (MIT).
