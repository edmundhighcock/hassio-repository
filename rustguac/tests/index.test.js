// Behaviour test for the launcher page (rootfs/srv/index.html) with a stub DOM:
// after one click both buttons are inert, the label says Connecting, later clicks
// are ignored, and the relative hrefs are untouched. usage: node tests/index.test.js
const fs = require("fs"), vm = require("vm");
const html = fs.readFileSync(__dirname + "/../rootfs/srv/index.html", "utf8");
const script = /<script>([\s\S]*)<\/script>/.exec(html)[1];
const els = {}, handlers = {};
const mk = (id, text) => (els[id] = { id, className: "btn", textContent: text || "", attrs: {}, href: "",
  setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] === undefined ? null : this.attrs[k]; },
  removeAttribute(k) { delete this.attrs[k]; }, addEventListener(t, f) { handlers[id + ":" + t] = f; } });
["rdp", "vnc"].forEach((k) => { mk(k); mk(k + "-t", "host:1"); });
const win = { innerWidth: 1280, innerHeight: 800, addEventListener(t, f) { handlers["win:" + t] = f; } };
vm.runInContext(script, vm.createContext({ document: { getElementById: (i) => els[i] }, window: win, Math,
  fetch: () => ({ then() { return { then() { return { catch() {} }; } }; } }) }));
const click = (id, o) => { const e = Object.assign({ prevented: false, preventDefault() { this.prevented = true; } }, o || {}); handlers[id + ":click"](e); return e; };
const res = {};
res.hrefs = [els.rdp.href, els.vnc.href];
res.first = click("rdp").prevented;                       // proceeds (default navigation)
res.rdpBusy = els.rdp.className.includes("busy") && els.rdp.attrs["aria-disabled"] === "true";
res.vncBusy = els.vnc.className.includes("busy") && els.vnc.attrs["aria-disabled"] === "true";
res.label = els["rdp-t"].textContent;
res.otherLabelKept = els["vnc-t"].textContent;
res.second = click("rdp").prevented;                      // ignored
res.other = click("vnc").prevented;                       // ignored
res.hrefsAfter = [els.rdp.href, els.vnc.href];
handlers["win:pageshow"]({ persisted: true });
res.reset = els.rdp.className === "btn" && els["rdp-t"].textContent === "host:1";
res.modifierPassesThrough = click("vnc", { ctrlKey: true }).prevented === false && !els.vnc.className.includes("busy");
console.log(JSON.stringify(res));
