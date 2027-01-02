// Tests for the state of the hive page: which worktree is selected, which list is shown and when it
// is read. They run the last script of index.html in node:vm with a small fake document, a fake
// fetch and a fake clock. Nothing here starts wk, opens a socket or removes a worktree.
//
//   node --test internal/viz/page_state_test.mjs
//
// VIZ_PAGE names another copy of the page to test, for example one from an older commit.
import test from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import { readFileSync } from "node:fs";

const html = readFileSync(process.env.VIZ_PAGE || new URL("./index.html", import.meta.url), "utf8");
const script = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)].at(-1)[1];

// --- The fake document: only what the page uses. The parser is strict, so text that the page does
// not escape either throws or shows up as an extra element.

const ENTITIES = { amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'", "#13": "\r" };
const decode = s => s.replace(/&([^;\s]+);/g, (all, name) => {
  assert.ok(name in ENTITIES, "unknown entity " + all);
  return ENTITIES[name];
});
const VOID = new Set(["input", "br", "img"]);

class Text {
  constructor(text) { this.textContent = text; }
}

class Element {
  constructor(doc, tag) {
    Object.assign(this, { doc, tag, attrs: new Map(), childNodes: [], parent: null, listeners: {} });
    this.style = { setProperty() {} };
    this.dataset = new Proxy({}, {
      get: (_, k) => typeof k === "string" ? this.attrs.get("data-" + k) : undefined,
      set: (_, k, v) => { this.attrs.set("data-" + k, String(v)); return true; },
    });
  }
  get id() { return this.attrs.get("id") || ""; }
  get disabled() { return this.attrs.has("disabled"); }
  get children() { return this.childNodes.filter(n => n instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes.at(-1) || null; }
  get textContent() { return this.childNodes.map(n => n.textContent).join(""); }
  get connected() { return this === this.doc.root || !!this.parent?.connected; }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  appendChild(node) { node.parent = this; this.childNodes.push(node); return node; }
  remove() {
    this.parent.childNodes = this.parent.childNodes.filter(n => n !== this);
    this.parent = null;
  }
  set innerHTML(raw) {
    const source = raw.replace(/\r\n?/g, "\n"); // as in a browser
    for (const n of this.childNodes) n.parent = null;
    this.childNodes = [];
    let at = this, pos = 0;
    const token = /<\/([a-z0-9]+)>|<([a-zA-Z0-9]+)((?:\s+[\w:-]+(?:="[^"]*")?)*)\s*(\/?)>|([^<]+)/y;
    while (pos < source.length) {
      token.lastIndex = pos;
      const m = token.exec(source);
      assert.ok(m, "broken markup at: " + source.slice(pos, pos + 80));
      pos = token.lastIndex;
      if (m[5] !== undefined) at.appendChild(new Text(decode(m[5])));
      else if (m[1]) {
        assert.equal(m[1], at.tag, "closing tag");
        at = at.parent;
      } else {
        const el = new Element(this.doc, m[2]);
        for (const a of m[3].matchAll(/([\w:-]+)(?:="([^"]*)")?/g)) el.attrs.set(a[1], decode(a[2] || ""));
        at.appendChild(el);
        if (!m[4] && !VOID.has(m[2])) at = el;
      }
    }
    assert.ok(at === this, "every element is closed");
  }
  all() { return this.children.flatMap(c => [c, ...c.all()]); }
  matches(simple) {
    const m = /^([a-z0-9]*)(?:#([\w-]+))?((?:\.[\w-]+)*)(?:\[([\w-]+)="([^"]*)"\])?$/.exec(simple);
    assert.ok(m, "the fake document does not know the selector " + simple);
    const classes = (this.attrs.get("class") || "").split(/\s+/);
    return (!m[1] || this.tag === m[1]) && (!m[2] || this.id === m[2])
      && m[3].split(".").filter(Boolean).every(c => classes.includes(c))
      && (!m[4] || this.attrs.get(m[4]) === m[5]);
  }
  querySelectorAll(selector) {
    const chains = selector.split(",").map(s => s.trim().split(/\s+/));
    return this.all().filter(el => chains.some(chain => {
      if (!el.matches(chain.at(-1))) return false;
      let i = chain.length - 2;
      for (let up = el.parent; up && i >= 0; up = up.parent) if (up.matches(chain[i])) i--;
      return i < 0;
    }));
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  fire(type, event = {}) { for (const fn of this.listeners[type] || []) fn({ preventDefault() {}, ...event }); }
  click() {
    assert.ok(this.connected, "click on an element that is not on the page");
    if (!this.disabled) this.fire("click");
  }
  focus() {
    if (!this.connected || this.disabled) return;
    this.doc.focused = this;
    this.doc.focusCalls++;
  }
  getComputedTextLength() { return 10; }
}

function fakeDocument() {
  const doc = { focused: null, focusCalls: 0 };
  doc.root = new Element(doc, "body");
  doc.root.innerHTML = /<body>([\s\S]*?)<script>/.exec(html)[1];
  Object.assign(doc, {
    body: doc.root,
    documentElement: new Element(doc, "html"),
    getElementById: id => doc.root.all().find(el => el.id === id) || null,
    querySelector: s => doc.root.querySelector(s),
    querySelectorAll: s => doc.root.querySelectorAll(s),
    createElementNS: (_, tag) => new Element(doc, tag),
  });
  // As in a browser: the focus is on the body when its element leaves the page or is disabled.
  Object.defineProperty(doc, "activeElement", {
    get: () => doc.focused && doc.focused.connected && !doc.focused.disabled ? doc.focused : doc.root,
  });
  return doc;
}

// --- One open page, with the handles that a test needs.

// Elements are compared with ===, not assert.equal: its message would print the whole document.
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise(setImmediate); };

async function openPage() {
  const doc = fakeDocument();
  let now = Date.parse("2027-01-02T10:00:00Z");
  let timers = [];
  let lastTimer = 0;
  const addTimer = (fn, ms, every) => { timers.push({ id: ++lastTimer, fn, at: now + ms, every }); return lastTimer; };
  const dropTimer = id => { timers = timers.filter(t => t.id !== id); };
  const requests = [];
  const page = { doc, requests, asked: [], maxReads: 0, sayYes: true };
  const openRequests = url => requests.filter(r => r.open && r.url.startsWith(url));

  const context = vm.createContext({
    document: doc,
    Date: class extends Date {
      constructor(...args) { super(...(args.length ? args : [now])); }
      static now() { return now; }
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    applyMode() {},
    requestAnimationFrame: fn => { page.frame = fn; return 1; },
    setTimeout: (fn, ms) => addTimer(fn, ms, 0),
    clearTimeout: dropTimer,
    setInterval: (fn, ms) => addTimer(fn, ms, ms),
    clearInterval: dropTimer,
    confirm: text => { page.asked.push(text); return page.sayYes; },
    fetch: (url, options) => new Promise((resolve, reject) => {
      requests.push({ url, options, resolve, reject, open: true });
      page.maxReads = Math.max(page.maxReads, openRequests("gc.json").length);
    }),
  });

  Object.assign(page, {
    // wait moves the clock and runs each timer that is due.
    async wait(ms) {
      const end = now + ms;
      for (;;) {
        const next = timers.filter(t => t.at <= end).sort((a, b) => a.at - b.at)[0];
        if (!next) break;
        now = next.at;
        if (next.every) next.at += next.every; else dropTimer(next.id);
        next.fn();
        await settle();
      }
      now = end;
    },
    reads: () => requests.filter(r => r.url.startsWith("gc.json")).length,
    openReads: () => openRequests("gc.json"),
    removals: () => requests.filter(r => r.url === "remove"),
    // answer ends the oldest open request to url. A body that is not text is sent as JSON.
    async answer(url, status, body) {
      const [req] = openRequests(url);
      assert.ok(req, "no open request to " + url);
      req.open = false;
      const text = typeof body === "string" ? body : JSON.stringify(body);
      req.resolve({ ok: status >= 200 && status < 300, status, text: async () => text, json: async () => JSON.parse(text) });
      await settle();
    },
    async noAnswer(url = "gc.json") {
      const [req] = openRequests(url);
      assert.ok(req, "no open request to " + url);
      req.open = false;
      req.reject(new TypeError("Failed to fetch"));
      await settle();
    },
    good: (...list) => page.answer("gc.json", 200, report(...list)),
    // next waits for the next read and ends it with this list.
    async next(...list) { await page.wait(5000); await page.good(...list); },
    async nextFails(status, body) { await page.wait(5000); await page.answer("gc.json", status, body); },
    cells: () => doc.querySelectorAll(".cell"),
    names: () => page.cells().map(c => c.querySelectorAll("text")[0].textContent),
    cell: name => page.cells().find(c => c.querySelectorAll("text")[0].textContent === name),
    highlighted: () => doc.querySelectorAll(".cell.selected").map(c => c.querySelectorAll("text")[0].textContent),
    title: () => doc.querySelector("#detail h2").textContent,
    notice: () => doc.querySelector(".notice")?.textContent ?? "",
    footer: () => doc.getElementById("footer").textContent,
    hive: () => doc.getElementById("hive").textContent,
    button: id => doc.getElementById(id),
  });
  vm.runInContext(script, context);
  await settle();
  return page;
}

const tree = (branch, more) => ({
  path: "/trees/" + branch, branch, head: "abc1234", verdict: "removable", reasons: ["clean and idle"],
  dirty: 0, last_activity: "2027-01-01T10:00:00Z", delete_branch: false, ...more,
});
const report = (...list) => ({
  base: "main", generated: "2027-01-02T10:00:00Z", removable: list.length,
  worktrees: list.map(it => typeof it === "string" ? tree(it) : it),
});
const HOW = "How to read this"; // the title of the panel when no worktree is selected

async function openWith(...list) {
  const page = await openPage();
  await page.good(...list);
  return page;
}

// --- The selection

test("fault 1: the panel never changes to the worktree that takes the old position", async () => {
  const page = await openWith("aaa", "bbb", "ccc");
  page.cell("bbb").click();
  assert.equal(page.title(), "/trees/bbb");
  await page.next("bbb", "ccc");
  assert.equal(page.title(), "/trees/bbb");
  assert.deepEqual(page.highlighted(), ["bbb"]);
  page.button("remove").click();
  assert.match(page.asked[0], /^Remove \/trees\/bbb\?\n\nwk checks it again/);
  assert.deepEqual(page.removals().map(r => JSON.parse(r.options.body)), [{ path: "/trees/bbb" }]);
});

test("the selection follows its path when the list has another order", async () => {
  const page = await openWith("aaa", "bbb", "ccc");
  page.cell("aaa").click();
  await page.next("ccc", "bbb", "aaa");
  assert.equal(page.title(), "/trees/aaa");
  assert.deepEqual(page.highlighted(), ["aaa"]);
  assert.equal(page.notice(), "");
});

test("the panel closes with a notice when its path goes away, and stays closed when it comes back", async () => {
  const page = await openWith("aaa", "bbb", "ccc");
  page.cell("bbb").click();
  await page.next("aaa", "ccc");
  assert.equal(page.title(), HOW);
  assert.deepEqual(page.highlighted(), []);
  assert.ok(!page.button("remove"));
  assert.equal(page.notice(), "/trees/bbb is no longer listed.");

  await page.next("aaa", "ccc");
  assert.equal(page.notice(), "/trees/bbb is no longer listed.", "the notice stays while it is true");

  await page.next("aaa", "bbb", "ccc");
  assert.equal(page.title(), HOW);
  assert.deepEqual(page.highlighted(), []);
  assert.equal(page.notice(), "", "the notice is no longer true");
});

// --- Failed reads

test("fault 2: an HTTP 500 after a good read keeps the real list", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  await page.nextFails(500, "unexpected EOF");
  assert.deepEqual(page.names(), ["aaa", "bbb"]);
  assert.equal(page.title(), "/trees/bbb");
  assert.match(page.footer(), /HTTP 500: unexpected EOF/);
  const readAt = new Date("2027-01-02T10:00:00Z").toLocaleString();
  assert.ok(page.footer().endsWith(`This list was read at ${readAt}.`), page.footer());
  assert.equal(page.button("remove").disabled, true);
  page.button("remove").click();
  assert.equal(page.removals().length, 0);
});

test("two failures in a row, then a good read", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("aaa").click();
  await page.nextFails(500, "first");
  const readAt = page.footer().split("read at")[1];
  await page.wait(5000);
  await page.noAnswer();
  assert.deepEqual(page.names(), ["aaa", "bbb"]);
  assert.match(page.footer(), /Failed to fetch/);
  assert.ok(readAt, "the footer says when the list was read");
  assert.equal(page.footer().split("read at")[1], readAt, "the time is that of the good read");
  assert.equal(page.button("remove").disabled, true);

  await page.next("aaa", "ccc");
  assert.deepEqual(page.names(), ["aaa", "ccc"]);
  assert.equal(page.title(), "/trees/aaa");
  assert.equal(page.button("remove").disabled, false);
  assert.match(page.footer(), /^Read from wk gc --json.*Base main, updated/);
  assert.equal(page.reads(), 4);
});

test("an answer that is not a report counts as a failed read", async () => {
  const page = await openWith("aaa");
  for (const body of ["not json", "null", { base: "main" }, { base: "main", worktrees: [{ path: "/trees/x" }] }]) {
    await page.nextFails(200, body);
    assert.deepEqual(page.names(), ["aaa"]);
    assert.match(page.footer(), /gc\.json did not load/);
  }
  await page.next("aaa", "bbb");
  assert.deepEqual(page.names(), ["aaa", "bbb"]);
});

test("the first read fails with HTTP 500: the error, no sample and no claim about the worktrees", async () => {
  const page = await openPage();
  await page.answer("gc.json", 500, "not a git <repository>");
  assert.deepEqual(page.names(), []);
  assert.match(page.footer(), /HTTP 500: not a git <repository>/);
  assert.match(page.hive(), /HTTP 500: not a git <repository>/);
  assert.doesNotMatch(page.hive(), /No worktrees yet|Reading the worktrees/);
  assert.doesNotMatch(page.doc.getElementById("detail").textContent, /\b0 (kept|removable)/);

  await page.wait(5000);
  await page.noAnswer();
  assert.deepEqual(page.names(), [], "a server did answer this page before, so there is still no sample");

  await page.next("aaa");
  assert.deepEqual(page.names(), ["aaa"]);
  assert.doesNotMatch(page.hive(), /HTTP 500/);
});

test("the first read gets no answer: the sample, until a server answers", async () => {
  const page = await openPage();
  await page.noAnswer();
  assert.equal(page.names().length, 7);
  assert.match(page.footer(), /Failed to fetch.*Run wk viz to see your own worktrees/);
  page.cell("wk/29").click();
  assert.equal(page.button("remove").disabled, true);

  await page.next("aaa");
  assert.deepEqual(page.names(), ["aaa"]);
  assert.equal(page.title(), HOW);
  assert.equal(page.notice(), "", "a sample worktree was never listed");
});

test("the selection and the focus of the sample do not carry over to a real worktree with the same path", async () => {
  const path = ".claude/worktrees/wk-29";
  for (const part of ["cell", "back"]) {
    const page = await openPage();
    await page.noAnswer();
    page.cell("wk/29").click();
    assert.equal(page.title(), path);
    (part === "cell" ? page.cell("wk/29") : page.button("back")).focus();
    await page.next(tree("other/work", { path }), "aaa");
    assert.equal(page.title(), HOW);
    assert.deepEqual(page.highlighted(), []);
    assert.ok(!page.button("remove"));
    assert.ok(page.doc.activeElement === page.doc.body);
    assert.equal(page.notice(), "");

    page.cell("other/work").click();
    page.button("remove").click();
    assert.deepEqual(page.removals().map(r => JSON.parse(r.options.body)), [{ path }]);
  }
});

test("the sample goes away when the server answers with an error", async () => {
  const page = await openPage();
  await page.noAnswer();
  page.cell("wk/29").click();
  await page.nextFails(500, "broken");
  assert.deepEqual(page.names(), []);
  assert.equal(page.title(), HOW);
  assert.match(page.hive(), /HTTP 500: broken/);
});

test("a good read with no worktrees says so", async () => {
  const page = await openWith();
  assert.match(page.hive(), /No worktrees yet/);
  await page.nextFails(200, { base: "main", worktrees: null });
  assert.match(page.hive(), /No worktrees yet/);
  assert.match(page.footer(), /^Read from/);
});

// --- One read at a time

test("fault 3: a slow read never overlaps another, and the next starts 5 seconds after it ends", async () => {
  const page = await openPage();
  await page.wait(17000);
  assert.equal(page.reads(), 1);
  await page.good("aaa");
  await page.wait(4999);
  assert.equal(page.reads(), 1);
  await page.wait(1);
  assert.equal(page.reads(), 2);
  await page.wait(12000);
  await page.answer("gc.json", 500, "slow failure");
  await page.wait(4999);
  assert.equal(page.reads(), 2);
  await page.wait(1);
  assert.equal(page.reads(), 3);
  assert.equal(page.maxReads, 1);
});

// --- Removals

test("a removal that succeeds", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  page.button("remove").click();
  assert.equal(page.notice(), "Removing /trees/bbb...");
  const [{ options }] = page.removals();
  assert.equal(options.method, "POST");
  assert.equal(options.headers["X-Wk-Action"], "remove");

  await page.answer("remove", 200, "removed /trees/bbb\n");
  assert.equal(page.notice(), "removed /trees/bbb");
  assert.equal(page.title(), HOW);
  assert.deepEqual(page.names(), ["aaa"]);
  assert.equal(page.reads(), 2, "it reads again at once");
  await page.good("aaa");
  assert.equal(page.notice(), "removed /trees/bbb");
  await page.wait(5000);
  assert.equal(page.reads(), 3, "the read after the removal replaces the one that was planned");
  assert.equal(page.maxReads, 1);
});

test("a removal that the person does not confirm posts nothing", async () => {
  const page = await openWith("aaa");
  page.sayYes = false;
  page.cell("aaa").click();
  page.button("remove").click();
  assert.equal(page.asked.length, 1);
  assert.equal(page.removals().length, 0);
});

test("a second removal of the same path waits for the answer to the first", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  const firstButton = page.button("remove");
  firstButton.click();
  firstButton.fire("click");
  assert.equal(page.button("remove").disabled, true);
  await page.next("aaa", "bbb");
  page.cell("bbb").click();
  assert.equal(page.button("remove").disabled, true, "a new read and a new selection do not enable it");
  page.button("remove").click();
  assert.equal(page.asked.length, 1);
  assert.equal(page.removals().length, 1);

  page.cell("aaa").click();
  assert.equal(page.button("remove").disabled, false, "another path can still be removed");

  page.cell("bbb").click();
  await page.answer("remove", 409, "a process is working in it");
  assert.equal(page.button("remove").disabled, false);
  page.button("remove").click();
  assert.equal(page.removals().length, 2);
  await page.noAnswer("remove");
  assert.equal(page.button("remove").disabled, false);
});

test("a removal that is refused with 409 keeps the panel and gives the reason", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("aaa").click();
  page.button("remove").click();
  await page.answer("remove", 409, "a process is working in it");
  assert.equal(page.notice(), "Not removed: a process is working in it");
  assert.match(page.doc.querySelector(".notice").getAttribute("class"), /\bbad\b/);
  await page.good("aaa", "bbb");
  assert.equal(page.title(), "/trees/aaa");
  assert.deepEqual(page.names(), ["aaa", "bbb"]);
  assert.equal(page.notice(), "Not removed: a process is working in it");

  await page.next("bbb");
  assert.equal(page.notice(), "/trees/aaa is no longer listed.", "the refusal is old by now");
});

test("the notice of a removal that just finished is not replaced", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("aaa").click();
  page.button("remove").click();
  await page.answer("remove", 409, "it is already gone");
  await page.answer("gc.json", 500, "busy");
  await page.next("bbb");
  assert.equal(page.title(), HOW);
  assert.equal(page.notice(), "Not removed: it is already gone");
});

test("a removal that ends while a read is running: the old answer does not bring it back", async () => {
  for (const old of ["good", "failed"]) {
    const page = await openWith("aaa", "bbb");
    page.cell("bbb").click();
    await page.wait(5000);
    assert.equal(page.openReads().length, 1);
    page.button("remove").click();
    await page.answer("remove", 200, "removed /trees/bbb");
    assert.equal(page.openReads().length, 1, "the next read waits for the running one");
    assert.deepEqual(page.names(), ["aaa"]);

    if (old === "good") await page.good("aaa", "bbb"); else await page.answer("gc.json", 500, "gone while reading");
    assert.deepEqual(page.names(), ["aaa"]);
    assert.equal(page.reads(), 3, "it reads again at once");
    await page.good("aaa");
    assert.deepEqual(page.names(), ["aaa"]);
    assert.equal(page.notice(), "removed /trees/bbb");
    await page.wait(5000);
    assert.equal(page.reads(), 4);
    assert.equal(page.maxReads, 1);
  }
});

test("a read that ends during a removal does not hide that the removal is running", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  page.button("remove").click();
  await page.next("aaa");
  assert.equal(page.title(), HOW);
  assert.equal(page.notice(), "Removing /trees/bbb...");
  await page.answer("remove", 200, "");
  assert.equal(page.notice(), "Removed /trees/bbb.");
});

test("a removal that ends does not close the panel of another worktree", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  page.button("remove").click();
  page.cell("aaa").click();
  await page.answer("remove", 200, "removed /trees/bbb");
  await page.good("aaa");
  assert.equal(page.title(), "/trees/aaa");
  assert.deepEqual(page.highlighted(), ["aaa"]);
});

// --- Escaping

test("a path with < & and quotes is text everywhere, and it can be selected and removed", async () => {
  const path = `/trees/<img src="x" onerror='y'>&amp;&"'`;
  const odd = tree("", { path, reasons: [`<b>&"'`] });
  const page = await openWith("aaa", odd);
  page.cells()[1].click();
  await page.next(odd, "aaa");
  assert.equal(page.title(), path);
  assert.match(page.cells()[0].getAttribute("class"), /\bselected\b/);
  assert.equal(page.doc.querySelectorAll("img").length, 0);
  page.cells()[0].focus();
  await page.next("aaa", odd);
  assert.ok(page.doc.activeElement === page.cells()[1]);
  page.button("remove").click();
  assert.equal(JSON.parse(page.removals()[0].options.body).path, path);
  assert.equal(page.notice(), "Removing " + path + "...");
  await page.answer("remove", 409, "<i>no</i>");
  assert.equal(page.notice(), "Not removed: <i>no</i>");
  await page.good("aaa");
  await page.next("aaa", odd);
  page.cells()[1].click();
  await page.next("aaa");
  assert.equal(page.notice(), path + " is no longer listed.");
});

test("paths that differ only in a line end are two worktrees", async () => {
  for (const [first, second] of [["/trees/a\rb", "/trees/a\nb"], ["/trees/a\r\nb", "/trees/a\nb"]]) {
    const page = await openWith(tree("one", { path: first }), tree("two", { path: second }));
    for (const [name, path] of [["one", first], ["two", second]]) {
      page.cell(name).focus();
      page.cell(name).click();
      await page.next(tree("two", { path: second }), tree("one", { path: first }));
      assert.equal(page.title(), path);
      assert.deepEqual(page.highlighted(), [name]);
      assert.ok(page.doc.activeElement === page.cell(name));
      page.button("remove").click();
      assert.equal(JSON.parse(page.removals().at(-1).options.body).path, path);
      await page.answer("remove", 409, "no");
      await page.good(tree("one", { path: first }), tree("two", { path: second }));
    }
  }
});

// --- Focus

test("the focus stays on the cell of the same path", async () => {
  const page = await openWith("aaa", "bbb", "ccc");
  page.cell("bbb").focus();
  await page.next("ccc", "aaa", "bbb");
  assert.ok(page.doc.activeElement === page.cell("bbb"));
  await page.nextFails(500, "x");
  assert.ok(page.doc.activeElement === page.cell("bbb"));
  page.cell("bbb").fire("keydown", { key: "Enter" });
  assert.equal(page.title(), "/trees/bbb");
  assert.ok(page.doc.activeElement === page.cell("bbb"));
});

test("the focus stays on the same button of the panel", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  for (const id of ["remove", "back"]) {
    page.button(id).focus();
    await page.next("bbb", "aaa");
    assert.ok(page.doc.activeElement === page.button(id));
  }
});

test("the focus is not stolen", async () => {
  const page = await openWith("aaa", "bbb");
  page.cell("bbb").click();
  page.doc.focused = null;
  page.doc.focusCalls = 0;
  await page.next("aaa", "bbb");
  await page.nextFails(500, "x");
  await page.next("bbb", "aaa");
  assert.ok(page.doc.activeElement === page.doc.body, "nothing had the focus");

  page.button("remove").focus();
  page.doc.focusCalls = 0;
  await page.next("aaa");
  assert.ok(page.doc.activeElement === page.doc.body, "the button is gone, and no other part takes the focus");

  page.cell("aaa").focus();
  page.doc.focusCalls = 0;
  await page.next("bbb");
  assert.ok(page.doc.activeElement === page.doc.body, "the cell is gone, and its neighbor does not take the focus");
  assert.equal(page.doc.focusCalls, 0);
});

// --- The rest of the page

test("a worktree keeps its bee when the list changes", async () => {
  const page = await openWith("aaa", "bbb");
  const bees = [...page.doc.getElementById("swarm").children];
  assert.equal(bees.length, 2);
  await page.next("bbb", "ccc");
  const after = page.doc.getElementById("swarm").children;
  assert.equal(after.length, 2);
  assert.ok(after.includes(bees[1]) && !after.includes(bees[0]));
  page.frame(1000);
  assert.match(bees[1].lastChild.getAttribute("transform"), /^translate\(/);
});

test("the page still has each text that viz_test.go looks for", () => {
  const go = readFileSync(new URL("./viz_test.go", import.meta.url), "utf8");
  const texts = [...go.matchAll(/page\.Body\.String\(\), "([^"]+)"\)/g)].map(m => m[1]);
  assert.deepEqual(texts, ["wk hive"]);
  for (const text of texts) assert.ok(html.includes(text), text);
  const patterns = [...go.matchAll(/regexp\.MustCompile\(`([^`]+)`\)\.FindAllString\(page,/g)].map(m => m[1]);
  assert.equal(patterns.length, 1);
  for (const pattern of patterns) assert.match(html, new RegExp(pattern));
});
