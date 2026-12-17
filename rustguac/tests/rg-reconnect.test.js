// Behaviour test for rootfs/srv/rg-reconnect.js with a stub DOM (no browser).
// usage: node tests/rg-reconnect.test.js [ingress prefix]   -> prints JSON
const fs = require("fs"), vm = require("vm");
const src = fs.readFileSync(__dirname + "/../rootfs/srv/rg-reconnect.js", "utf8");
function run(path, search, opts) {
  opts = opts || {};
  const out = { replaced: [], timers: [], intervals: 0 };
  const store = Object.assign({}, opts.storage || {});
  const mkEl = (id, text) => ({ offsetParent: null, id, textContent: text || "", className: "", disabled: false, style: {}, children: [],
    closest(s) { return s === "button" ? this : null; }, contains() { return true; },
    appendChild(c) { this.children.push(c); c.parentNode = this; }, removeChild() {}, addEventListener() {}, setAttribute() {} });
  const overlay = mkEl("disconnected-overlay"), box = mkEl("disconnected-box"), rec = mkEl("btn-reconnect", "Reconnect"),
        close = mkEl("btn-close-session", "Close");
  overlay.className = opts.visible ? "visible" : "";
  let clickH = null, mo = null;
  const doc = { documentElement: {}, getElementById: (i) => ({ "disconnected-overlay": overlay, "disconnected-box": box })[i] || null,
    createElement: () => mkEl("", ""), addEventListener: (t, f, c) => { if (t === "click" && c) clickH = f; } };
  const ctx = { URL, URLSearchParams, Math, Date: opts.Date || Date, parseInt, getComputedStyle: () => ({ display: "block" }),
    document: doc, location: { pathname: path, search, href: "https://ha.example" + path + search, replace: (u) => out.replaced.push(u) },
    sessionStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; } },
    window: { innerWidth: 1280, innerHeight: 800, addEventListener() {} },
    MutationObserver: function (f) { mo = f; this.observe = () => {}; },
    setTimeout: (f, ms) => { out.timers.push(ms); out.fire = f; return 1; }, clearTimeout() {},
    setInterval: () => { out.intervals++; return 2; }, clearInterval() {} };
  vm.createContext(ctx); vm.runInContext(src, ctx);
  out.store = store; out.overlay = overlay;
  out.click = (btn) => { const ev = { target: btn, prevented: false, stopped: false, preventDefault() { this.prevented = true; }, stopImmediatePropagation() { this.stopped = true; } }; clickH && clickH(ev); return ev; };
  out.rec = rec; out.close = close; out.show = () => { overlay.className = "visible"; mo && mo(); };
  return out;
}
const P = process.argv[2] || "/api/hassio_ingress/tok_1";
const res = {};
// 1. not a client page: inert
let r = run(P + "/sessions.html", "", { visible: true }); res.inert = r.timers.length === 0 && !r.click(r.rec).prevented;
// 2. share link: inert
r = run(P + "/client/abc", "?token=x", { visible: true }); res.share = r.timers.length === 0;
// 3. Reconnect and Close targets under the ingress prefix
r = run(P + "/client/abc", "?ticket=wst_1&rg=vnc"); let ev = r.click(r.rec);
res.reconnect = [ev.prevented && ev.stopped, r.replaced[0]];
r = run(P + "/client/abc", "?ticket=wst_1"); ev = r.click(r.close);
res.close = [ev.prevented && ev.stopped, r.replaced[0]];
r = run(P + "/client/abc", "?ticket=wst_1"); r.click(r.rec); res.defaultKind = r.replaced[0];
// 4. drop -> auto retry with backoff, then cap
let st = {}; res.delays = [];
for (let i = 0; i < 4; i++) { r = run(P + "/client/abc", "?rg=rdp", { storage: st }); r.show(); res.delays.push(r.timers[0] === undefined ? null : r.timers[0]); st = r.store; }
res.autoTarget = (() => { r = run(P + "/client/abc", "?rg=rdp"); r.show(); r.fire(); return r.replaced[0]; })();
// 5. a long healthy session resets the budget
const real = Date; let now = real.now();
const D = function () { return new real(now); }; D.now = () => now;
r = run(P + "/client/abc", "?rg=rdp", { storage: { rgAutoRetry: "3" }, Date: D }); now += 200000; r.show(); res.stableReset = r.timers[0];
// 6. user Disconnect: no auto retry
r = run(P + "/client/abc", "?rg=rdp"); r.click({ id: "fs-disconnect", textContent: "Disconnect", closest() { return this; } }); r.show(); res.userDisconnect = r.timers.length;
// 7. a drop within a minute of the last launch (e.g. the launcher was busy) waits 60 s, not 3 s
r = run(P + "/client/abc", "?rg=rdp", { storage: { rgLastLaunch: String(Date.now() - 5000) } }); r.show(); res.quietBackoff = r.timers[0];
r = run(P + "/client/abc", "?rg=rdp", { storage: { rgLastLaunch: String(Date.now() - 600000) } }); r.show(); res.quietExpired = r.timers[0];
// 8. launching records the time, so the next drop backs off
r = run(P + "/client/abc", "?rg=rdp"); r.click(r.rec); res.recordsLaunch = /^\d{13}$/.test(r.store.rgLastLaunch || "");
console.log(JSON.stringify(res));
