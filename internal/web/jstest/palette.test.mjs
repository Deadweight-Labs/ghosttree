// REQ-840 AC-1: the command palette (static/ui-palette.js). Ctrl+K and "/" open it, a click or the
// first letter typed into the header field too; it is a combobox over a listbox that the keyboard
// runs completely (arrows, Enter, Escape, Tab); what is typed asks /ui/palette for the groups of
// rows; without a text the pages visited last stand on top. The page and the rows are what the Go
// templates render (fixtures, written by TestJSFixturesAreWhatTheTemplatesRender).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { loadPage, Event } from "./dom.mjs";

const fixture = (name) => readFileSync(new URL("./fixtures/" + name, import.meta.url), "utf8");
const SHELL = fixture("palette-shell.html") + `<textarea class="comp-in"></textarea><button id="other">x</button>`;
const ROWS = fixture("palette-rows.html");

const tick = () => new Promise((resolve) => setImmediate(resolve));

function page({ answer = () => ROWS, url = "http://localhost/ui/x/shell/issues", seed = {} } = {}) {
  const calls = [];
  const fetch = (u) => {
    calls.push(u);
    return Promise.resolve({ ok: true, text: () => Promise.resolve(answer(u)) });
  };
  const hooks = { fetch, setTimeout: (fn) => { fn(); return 1; }, clearTimeout: () => {} };
  const p = loadPage(SHELL, { url, scripts: [], hooks });
  p.document.title = "Issues · ghosttree";
  for (const [k, v] of Object.entries(seed)) p.window.localStorage.setItem(k, JSON.stringify(v));
  p.run("ui-palette.js");
  const root = p.document.getElementById("pal");
  const input = p.document.getElementById("pal-q");
  const header = p.document.getElementById("shell-search");
  const list = p.document.getElementById("pal-list");
  const options = () => [...list.querySelectorAll("li.pal-o")];
  const active = () => options().findIndex((li) => li.getAttribute("aria-selected") === "true");
  const type = async (text) => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    await tick();
  };
  return { ...p, calls, root, input, header, list, options, active, type };
}

test("the palette is closed until Ctrl+K, Cmd+K or / open it, and the field of the header keeps no drop-down", async () => {
  const p = page();
  assert.equal(p.root.hidden, true);
  assert.equal(p.header.hasAttribute("data-suggest"), false, "the header field hands its drop-down over to the palette");
  assert.equal(p.document.documentElement.dataset.palette, "1");

  const ev = p.key("k", { ctrlKey: true }, p.document.body);
  assert.equal(ev.defaultPrevented, true, "the browser's own Ctrl+K is not run");
  assert.equal(p.root.hidden, false);
  assert.equal(p.document.activeElement, p.input);
  await tick();
  p.key("Escape");
  assert.equal(p.root.hidden, true);

  p.key("K", { metaKey: true }, p.document.body);
  assert.equal(p.root.hidden, false, "Cmd+K is the same key on a Mac");
  p.key("k", { ctrlKey: true });
  assert.equal(p.root.hidden, true, "Ctrl+K again closes it");

  const slash = p.key("/", {}, p.document.body);
  assert.equal(slash.defaultPrevented, true);
  assert.equal(p.root.hidden, false, "/ opens it");
});

test("/ is typing in a field, and Ctrl+Shift+K, Ctrl+Alt+K and the editor's own Ctrl+K are not ours", () => {
  const p = page();
  const area = p.document.querySelector("textarea");
  const typed = p.key("/", {}, area);
  assert.equal(typed.defaultPrevented, false, "a slash in a text field is a slash");
  assert.equal(p.root.hidden, true);
  p.key("k", { ctrlKey: true, shiftKey: true }, p.document.body);
  p.key("k", { ctrlKey: true, altKey: true }, p.document.body);
  assert.equal(p.root.hidden, true);
  p.document.addEventListener("keydown", (e) => e.preventDefault(), true);
  p.key("k", { ctrlKey: true }, area);
  assert.equal(p.root.hidden, true, "the link key of a composer has already taken Ctrl+K");
});

test("a click on the header field and the first letter typed in it open the palette with that letter", async () => {
  const p = page();
  p.header.dispatchEvent(new Event("click", { bubbles: true }));
  assert.equal(p.root.hidden, false);
  p.key("Escape");
  assert.equal(p.root.hidden, true);
  assert.notEqual(p.document.activeElement, p.header, "the focus does not go back to the field, which would open it again");

  p.header.focus();
  p.header.value = "d";
  p.header.dispatchEvent(new Event("input", { bubbles: true }));
  assert.equal(p.root.hidden, false);
  assert.equal(p.input.value, "d");
  assert.equal(p.header.value, "", "the header field stays empty");
  await tick();
  assert.ok(new URL(p.calls.at(-1), "http://localhost").searchParams.get("q") === "d");
});

test("it is a combobox over a listbox and asks with the repository of the page", async () => {
  const p = page();
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  assert.equal(p.input.getAttribute("role"), "combobox");
  assert.equal(p.input.getAttribute("aria-controls"), "pal-list");
  assert.equal(p.list.getAttribute("role"), "listbox");
  assert.equal(p.root.querySelector('[role="dialog"]').getAttribute("aria-modal"), "true");
  const u = new URL(p.calls[0], "http://localhost");
  assert.equal(u.pathname, "/ui/palette");
  assert.equal(u.searchParams.get("project"), "github.com/x/shell");
  assert.equal(u.searchParams.get("q"), "");
  assert.equal(p.options().length, 5);
  assert.deepEqual(p.options().map((li) => li.getAttribute("role")), ["option", "option", "option", "option", "option"]);
  assert.equal(new Set(p.options().map((li) => li.id)).size, 5, "every row has its own id for aria-activedescendant");
  assert.equal(p.active(), 0, "the first row is the one in use");
  assert.equal(p.input.getAttribute("aria-activedescendant"), p.options()[0].id);
  assert.ok([...p.list.querySelectorAll('[role="group"]')].every((g) => g.getAttribute("aria-label") !== null || g.classList.contains("pal-all")));
});

test("arrows move through the rows and wrap, Enter follows the row in use, Escape closes", async () => {
  const p = page();
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  const down = p.key("ArrowDown");
  assert.equal(down.defaultPrevented, true, "the caret does not jump");
  assert.equal(p.active(), 1);
  assert.equal(p.input.getAttribute("aria-activedescendant"), p.options()[1].id);
  p.key("ArrowDown");
  p.key("ArrowDown");
  p.key("ArrowDown");
  assert.equal(p.active(), 4);
  p.key("ArrowDown");
  assert.equal(p.active(), 0, "after the last row comes the first");
  p.key("ArrowUp");
  assert.equal(p.active(), 4, "before the first row comes the last");

  p.key("ArrowUp");
  assert.equal(p.active(), 3);
  const link = p.options()[p.active()].querySelector("a");
  let followed = "";
  link.addEventListener("click", () => { followed = link.getAttribute("href"); });
  const enter = p.key("Enter");
  assert.equal(enter.defaultPrevented, true);
  assert.equal(followed, "/ui/x/shell/issues/new");

  p.key("Escape");
  assert.equal(p.root.hidden, true);
  assert.equal(p.document.body.classList.contains("pal-open"), false);
});

test("Tab keeps the focus inside the palette: the field and the close button", async () => {
  const p = page();
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  const x = p.root.querySelector("button[data-pal-close]");
  assert.ok(x, "there is a close button");
  p.key("Tab");
  assert.equal(p.document.activeElement, x);
  p.key("Tab", { shiftKey: true });
  assert.equal(p.document.activeElement, p.input);
  x.dispatchEvent(new Event("click", { bubbles: true }));
  assert.equal(p.root.hidden, true, "the close button closes it");
});

test("what is typed asks again with the text, and the answer replaces the rows", async () => {
  const p = page({ answer: (u) => (new URL(u, "http://localhost").searchParams.get("q") === "deploy" ? ROWS.split("</ul>")[0] + "</ul>" : ROWS) });
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  await p.type("deploy");
  assert.equal(new URL(p.calls.at(-1), "http://localhost").searchParams.get("q"), "deploy");
  assert.equal(p.options().length, 1);
  assert.equal(p.active(), 0);
});

test("Enter on a text without a row searches for it; a failed answer leaves no rows and no error", async () => {
  const p = page({ answer: () => "" });
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  await p.type("zzz");
  assert.equal(p.options().length, 0);
  p.key("Enter");
  assert.match(p.window.location.href, /\/ui\/search\?q=zzz$/);
  // A whole page (a redirect to the sign-in) is not a list of rows.
  const q = page({ answer: () => "<!doctype html><html><body>login</body></html>" });
  q.key("k", { ctrlKey: true }, q.document.body);
  await tick();
  assert.equal(q.options().length, 0);
});

test("without a text the pages visited last stand on top, and the page that is open does not list itself", async () => {
  const key = "gt-recent:" + "alice";
  const p = page({ seed: { [key]: [
    { href: "/ui/x/shell/issues", title: "Issues" },
    { href: "/ui/x/other", title: "other" },
    { href: "/ui/inbox", title: "Inbox" },
  ] } });
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  const labels = p.options().slice(0, 2).map((li) => li.querySelector(".pal-t").textContent);
  assert.deepEqual(labels, ["other", "Inbox"]);
  assert.equal(p.list.querySelector('[role="group"]').getAttribute("aria-label"), "Recent");
  // The titles are text, never markup.
  const evil = page({ seed: { [key]: [{ href: "/ui/x/a", title: '<img src=x onerror="boom()">' }] } });
  evil.key("k", { ctrlKey: true }, evil.document.body);
  await tick();
  assert.equal(evil.list.querySelector("img"), null);
  assert.equal(evil.options()[0].querySelector(".pal-t").textContent, '<img src=x onerror="boom()">');
  // With a text the recent pages are not on top.
  await p.type("is");
  assert.equal(p.list.querySelectorAll('[aria-label="Recent"]').length, 0);
});

test("a visit is remembered per person, newest first, without duplicates; search and palette pages are not", () => {
  const p = page();
  const stored = () => JSON.parse(p.window.localStorage.getItem("gt-recent:alice"));
  assert.deepEqual(stored(), [{ href: "/ui/x/shell/issues", title: "Issues" }]);
  const q = page({ url: "http://localhost/ui/search?q=a", seed: {} });
  assert.equal(q.window.localStorage.getItem("gt-recent:alice"), null);
});

test("only addresses of the interface are taken from the storage: no javascript:, //host or backslash", async () => {
  const key = "gt-recent:alice";
  const p = page({ seed: { [key]: [
    { href: "javascript:alert(1)", title: "js" },
    { href: "//evil.example/x", title: "proto" },
    { href: "/ui//evil.example", title: "double" },
    { href: "/ui/\\evil", title: "back" },
    { href: "/elsewhere", title: "outside" },
    { href: "/ui/x/ok", title: "fine" },
  ] } });
  p.key("k", { ctrlKey: true }, p.document.body);
  await tick();
  const titles = p.options().slice(0, 3).map((li) => li.querySelector(".pal-t").textContent);
  assert.equal(titles[0], "fine");
  assert.ok(!titles.some((t) => ["js", "proto", "double", "back", "outside"].includes(t)), "unsafe addresses are dropped: " + titles);
  const hrefs = p.options().map((li) => li.querySelector("a").getAttribute("href"));
  assert.ok(hrefs.every((h) => h.startsWith("/ui/") && !h.includes("//") && !h.includes("\\")), hrefs.join(" "));
});

test("signing out forgets what was visited", () => {
  const html = SHELL + `<form method="post" action="/ui/logout"><button>Sign out</button></form>`;
  const p = loadPage(html, { url: "http://localhost/ui/x/shell/issues", scripts: [], hooks: { fetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve("") }), setTimeout: (fn) => { fn(); return 1; }, clearTimeout: () => {} } });
  p.document.title = "Issues · ghosttree";
  p.run("ui-palette.js");
  assert.ok(p.window.localStorage.getItem("gt-recent:alice"));
  p.document.querySelector('form[action="/ui/logout"]').dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  assert.equal(p.window.localStorage.getItem("gt-recent:alice"), null);
});
