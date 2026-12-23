// REQ-927: the copy buttons of a document page (static/ui-docs.js with the shared
// button of ui-parts.js). The page is what the template renders
// (fixtures/doc-page.html, written by TestDocPageOffersItselfForTheChat).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { loadPage, manualTimers, Event } from "./dom.mjs";

const html = readFileSync(new URL("./fixtures/doc-page.html", import.meta.url), "utf8");
const HEAD = "Document: Zebra report (r2, x/shell)\nhttps://ghost.example/ui/x/shell/docs/zebra-report\n" +
  'Add my answer to it as a new revision: ctx doc pull zebra-report, edit the text, ctx doc push zebra-report -m "…"\n';

function page() {
  const copied = [], clock = manualTimers();
  let selection = { rangeCount: 0, isCollapsed: true };
  const p = loadPage(html, {
    url: "https://ghost.example/ui/x/shell/docs/zebra-report",
    scripts: ["ui-parts.js", "ui-docs.js"],
    hooks: {
      ...clock, isSecureContext: true, getSelection: () => selection,
      navigator: { clipboard: { writeText: async (t) => { copied.push(t); } } },
    },
  });
  const article = p.document.querySelector(".dcdoc");
  const changed = () => p.document.dispatch(p.document.body, new Event("selectionchange", { bubbles: true }));
  return {
    ...p, copied, clock, article,
    head: p.document.querySelector(".gacts [data-doc-chat] button"),
    bar: p.document.querySelector(".dcquote"),
    // mark selects what the markup says, inside the document or elsewhere.
    mark(markup, inside = true, within = article) {
      const box = p.document.createElement("div");
      box.innerHTML = markup;
      const range = {
        startContainer: within, endContainer: within, commonAncestorContainer: within,
        cloneRange() { return this; }, intersectsNode: () => inside, cloneContents: () => box, toString: () => box.textContent,
      };
      selection = { rangeCount: 1, isCollapsed: false, getRangeAt: () => range };
      changed();
    },
    clear() { selection = { rangeCount: 0, isCollapsed: true }; changed(); },
    press(b) { b.dispatchEvent(new Event("pointerdown", { bubbles: true })); },
    async click(b) { b.dispatchEvent(new Event("click", { bubbles: true, cancelable: true })); await new Promise((r) => setImmediate(r)); },
  };
}

test("without a marking the button copies title, full address and the way to answer", async () => {
  const p = page();
  await p.click(p.head);
  assert.deepEqual(p.copied, [HEAD + "\n"]);
  assert.equal(p.bar.hidden, true);
});

test("the marked text follows as a quote, block by block", async () => {
  const p = page();
  p.mark("<h2>Findings</h2>\n<p>The  zebra\n<b>crossing</b> is <a><svg><title>x</title></svg>#1</a>.</p><ul><li>one</li><li>two</li></ul><pre>a\n  b</pre><table><tr><td>k</td><td>v</td></tr></table>");
  assert.equal(p.bar.hidden, false, "the second button shows while text is marked");
  await p.click(p.bar.querySelector("button"));
  assert.equal(p.copied[0], HEAD + "\n> Findings\n>\n> The zebra crossing is #1.\n>\n> - one\n> - two\n>\n> a\n>   b\n>\n> k | v\n\n");
});

test("a phone drops the marking on the tap; the quote is still copied, once", async () => {
  const p = page();
  p.mark("<p>Ship the stripes.</p>");
  p.press(p.head);
  p.clear();
  p.clock.advance(1000);
  await p.click(p.head);
  assert.equal(p.copied[0], HEAD + "\n> Ship the stripes.\n\n");
  p.clock.advance(5000);
  await p.click(p.head);
  assert.equal(p.copied[1], HEAD + "\n");
});

test("a marking that was taken back, or lies outside the text, is no quote", async () => {
  const p = page();
  p.mark("<p>old</p>");
  p.clear();
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, true);
  await p.click(p.head);
  p.mark("<p>menu</p>", false);
  await p.click(p.head);
  assert.deepEqual(p.copied, [HEAD + "\n", HEAD + "\n"]);
});

test("the folded outline opens on a tap and closes when a heading is chosen", async () => {
  const p = page(), nav = p.document.querySelector(".dctoc"), toggle = nav.querySelector("button");
  await p.click(toggle);
  assert.ok(nav.classList.contains("open"));
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  nav.querySelector("ol").innerHTML = '<li><a href="#h-next">Next</a></li>';
  await p.click(nav.querySelector("a"));
  assert.ok(!nav.classList.contains("open"));
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
});
