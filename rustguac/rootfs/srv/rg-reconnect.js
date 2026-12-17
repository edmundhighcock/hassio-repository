/* Add-on script injected into rustguac's client page (nginx sub_filter).
 *
 * rustguac cannot re-attach a session: the first websocket takes the guacd
 * stream and, when the browser side drops, the session is completed and the
 * RDP login (a one-time broker credential) is spent. So "Reconnect" must go
 * through the add-on launcher, which fetches fresh credentials and creates a
 * new session. This script
 *   - sends Reconnect to ../launch/<kind> (kind from the &rg= parameter the
 *     launcher puts in the client URL; default rdp),
 *   - sends Close to the launcher page (../), not rustguac's Connections page,
 *   - after a drop, retries once automatically, with backoff, at most
 *     MAX_AUTO times in a row (a session that lasted STABLE_MS resets the count),
 *   - never retries after the user's own Disconnect, or for a share link.
 * All targets are relative to this page, so the ingress prefix is preserved.
 * Nothing here touches credentials. Markup is matched by id first, then text.
 */
(function () {
  "use strict";
  var MAX_AUTO = 3, DELAYS = [3, 10, 30], STABLE_MS = 120000, KEY = "rgAutoRetry", LAST = "rgLastLaunch", QUIET_MS = 60000, QUIET_DELAY = 60;
  if (!/\/client\/[^\/]+$/.test(location.pathname)) return; /* injected into every HTML page; act on the client page only */
  var qs = new URLSearchParams(location.search);
  if (qs.get("token") || qs.get("embedded") === "1") return; /* share viewers / embedded: leave upstream behaviour */
  var kind = qs.get("rg") === "vnc" ? "vnc" : "rdp";
  var born = Date.now(), userEnded = false, timer = null, tick = null, note = null;

  function store(v, key) { key = key || KEY; try { if (v === undefined) return sessionStorage.getItem(key); sessionStorage.setItem(key, v); } catch (e) {} return null; }
  function launcherUrl() { return new URL("../", location.href).href; }
  function relaunchUrl() {
    return new URL("../launch/" + kind + "?w=" + Math.max(800, window.innerWidth) +
      "&h=" + Math.max(600, window.innerHeight - 20), location.href).href;
  }
  /* Back-off: the launcher refuses with a "try again in a minute" page while a
   * connection is still being set up or closing. That page has no script, so
   * nothing retries from there; but a drop soon after a launch (this page was
   * itself launched less than QUIET_MS ago) waits QUIET_DELAY s, not 3 or 10. */
  function lastLaunch() { var v = parseInt(store(undefined, LAST), 10); return isNaN(v) ? 0 : v; }
  function go(url) { cancel(); store(String(Date.now()), LAST); location.replace(url); }
  function cancel() {
    if (timer) clearTimeout(timer);
    if (tick) clearInterval(tick);
    timer = tick = null;
    if (note && note.parentNode) note.parentNode.removeChild(note);
    note = null;
  }
  function overlay() { return document.getElementById("disconnected-overlay"); }
  function ended() {
    var o = overlay();
    if (!o) return false;
    return /(^|\s)visible(\s|$)/.test(o.className) || (o.offsetParent !== null && getComputedStyle(o).display !== "none");
  }
  function btnKind(el) {
    var b = el && el.closest ? el.closest("button") : null;
    if (!b) return null;
    var t = (b.textContent || "").replace(/\s+/g, " ").trim().toLowerCase();
    if (b.id === "btn-reconnect" || /^reconnect/.test(t)) return "reconnect";
    if (b.id === "btn-close-session" || (t === "close" && overlay() && overlay().contains(b))) return "close";
    if (b.id === "fs-disconnect") return "disconnect";
    return null;
  }
  document.addEventListener("click", function (e) {
    var k = btnKind(e.target);
    if (!k) return;
    if (k === "disconnect") { userEnded = true; return; }
    e.preventDefault(); e.stopImmediatePropagation();
    var b = e.target.closest("button");
    if (k === "reconnect") { b.disabled = true; b.textContent = "Reconnecting..."; go(relaunchUrl()); }
    else go(launcherUrl());
  }, true);

  function scheduleAuto() {
    if (timer || userEnded) return;
    var n = parseInt(store(), 10) || 0;
    if (Date.now() - born >= STABLE_MS) n = 0; /* it was a healthy session: fresh budget */
    if (n >= MAX_AUTO) { store(String(n)); return; } /* give up: the buttons still work */
    store(String(n + 1));
    var secs = DELAYS[Math.min(n, DELAYS.length - 1)], left;
    if (Date.now() - lastLaunch() < QUIET_MS) secs = Math.max(secs, QUIET_DELAY);
    left = secs;
    var o = overlay(), box = o && (document.getElementById("disconnected-box") || o);
    note = document.createElement("p");
    note.id = "rg-auto-note";
    note.style.cssText = "margin:.8em 0 0;font-size:.9em;opacity:.85";
    var msg = document.createElement("span");
    note.appendChild(msg);
    /* write into the span only: setting note.textContent would delete the Cancel link */
    function paint() { msg.textContent = "Reconnecting automatically in " + left + " s (attempt " + (n + 1) + " of " + MAX_AUTO + "). "; }
    paint();
    var a = document.createElement("a");
    a.href = "#"; a.textContent = "Cancel"; a.style.color = "inherit";
    a.addEventListener("click", function (e) { e.preventDefault(); cancel(); userEnded = true; });
    note.appendChild(a);
    if (box) box.appendChild(note);
    tick = setInterval(function () { left = Math.max(0, left - 1); paint(); }, 1000);
    timer = setTimeout(function () { go(relaunchUrl()); }, secs * 1000);
  }

  function check() { if (ended()) scheduleAuto(); }
  new MutationObserver(check).observe(document.documentElement, { subtree: true, childList: true, attributes: true, attributeFilter: ["class", "style"] });
  window.addEventListener("beforeunload", cancel);
  check();
})();
