# Changelog

## 0.2.4

- Fix: several quick clicks on RDP/VNC (or reloads) locked the owner out with
  "maximum concurrent sessions reached" for 1-2 minutes. Each launch asked the
  broker for a login (3 instances at most, an unused one lingers 60-120 s) and
  rustguac for a session (2 at most, an unattached one lingers 60 s), so three
  clicks in 4 s used both session slots, and the third failed with a raw error.
  - Launcher page: after a click both buttons go inert and read "Connecting...";
    further clicks are ignored (links stay relative, so the ingress prefix is
    unaffected; ctrl/middle click still opens a tab; Back restores the page).
  - Launcher (the real fix): launches are serialised. A launch first looks for
    a session it created for the same kind in the last 45 s that has no browser
    attached yet and redirects to that one with a fresh ticket (no new broker
    login, no new session). At capacity it deletes only its own never-used
    sessions (older than 15 s), never one with a browser attached and never one
    it did not create, and it decides this before asking the broker, so a
    refused launch no longer burns a broker instance.
  - Friendly page ("A connection is still being set up or closing, try again in
    a minute", with a Try again link, HTTP 503) instead of a raw 400/502, when
    rustguac is at capacity or the broker reports "too many instances".
  - `rg-reconnect.js`: a drop within a minute of the last launch now waits 60 s
    before the automatic retry (was 3 or 10 s), and the retry budget is unchanged.
    Auto-retry only runs on a client page, so it cannot loop on the new page.

## 0.2.3

- Fix: after the browser's websocket drops (typically on the Nabu Casa or
  ingress leg after 9-20 minutes) rustguac shows "Session Ended" with a dead
  Reconnect and a Close that lands on its unconfigured Connections page. rustguac
  1.15.3 cannot re-attach a session: the first websocket owns the guacd stream
  and its end completes the session, and the one-time RDP login is spent.
  An injected script (`rg-reconnect.js`, client page only) now sends Reconnect
  through the launcher (fresh broker credentials, new session, same kind, same
  window size logic) and Close to the launcher page, and retries automatically
  after a drop: after 3, 10 and 30 s, at most 3 times in a row, with a Cancel
  link. A session that ran 2 minutes resets the count. Explicit Disconnect and
  share links are never retried.
- The launcher's redirect to the client page now ends in `&rg=<rdp|vnc>`.

## 0.2.2

- New option `mac_left_option_as_alt` (default `true`). On a Mac, Guacamole
  sends both Option keys as AltGr, so the remote side never sees Alt and
  Option+Enter arrives as plain Enter. With the option on, left Option is sent
  as Alt and right Option stays AltGr for typing characters. `false` restores
  the upstream behaviour. Hard-refresh the panel after changing it.

## 0.2.1

- RDP sessions enable the graphics pipeline and H.264 (`enable_gfx`,
  `enable_h264`). KRdp refuses clients without GFX ("Client does not support
  graphics pipeline which is required").

## 0.2.0

- RDP uses one-time credentials from an SSH broker on the RDP host
  (`host-broker/`): the add-on generates an ed25519 key in /data/ssh, prints the
  public key in the log on every start, and pins the host key
  (`rdp_broker_host_key`). Sessions use NLA and ignore the self-signed cert.
- New optional options: `rdp_broker_enabled`, `rdp_broker_user`,
  `rdp_broker_host`, `rdp_broker_host_key`.
- Fallback when the broker is off, slow or failing: a small login form (username
  prefilled from `rdp_username`) whose credentials are used once and discarded.
  rustguac's browser client has no credential prompt of its own.
- Storing `rdp_password` is no longer recommended (still honoured if set).
- Allow-list: the RDP network list also covers `rdp_broker_host`.

## 0.1.0

- First release. Runs rustguac v1.15.3 (sol1/rustguac, prebuilt release
  binaries, sha256-pinned) with the guacd 1.6.1 that ships in the same release
  tarball, on debian:trixie-slim. aarch64 and amd64. Nothing is compiled on the
  host.
- Ingress only; nginx admits only 172.30.32.2. rustguac's root-absolute URLs are
  rewritten at the proxy to the ingress prefix, websocket included.
- Authentication: Home Assistant's own login. A generated admin API key in
  /data is injected by nginx; there is no separate rustguac login.
- Options for one RDP and one VNC target. Credentials are options only. A
  launcher page opens each in one click.
- At most two concurrent sessions (memory guard for the Pi).
