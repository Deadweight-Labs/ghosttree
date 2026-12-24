// REQ-927: the copy buttons of a document page (static/ui-docs.js with the shared
// button of ui-parts.js). The page is what the template renders
// (fixtures/doc-page.html, written by TestDocPageOffersItselfForTheChat).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { loadPage, manualTimers, Event, Range } from "./dom.mjs";

const html = readFileSync(new URL("./fixtures/doc-page.html", import.meta.url), "utf8");
const HEAD = 'Document: "Zebra report" (r2, x/shell)\nhttps://ghost.example/ui/x/shell/docs/zebra-report\n' +
  'Add my answer to it as a new revision, in a checkout of x/shell: ctx doc pull zebra-report, edit the text, ctx doc push zebra-report -m "…"\n';
const ANSWER = "\nMy answer:\n";
const quoted = (...lines) => HEAD + "\n" + lines.map((l) => (l ? "> " + l : ">") + "\n").join("") + ANSWER;

function page({ write, url = "https://ghost.example/ui/x/shell/docs/zebra-report" } = {}) {
  const copied = [], clock = manualTimers();
  let ranges = [];
  const selection = {
    get rangeCount() { return ranges.length; },
    get isCollapsed() { return !ranges.length; },
    getRangeAt: (i) => ranges[i],
    removeAllRanges() { ranges = []; },
    addRange(r) { ranges.push(r); },
  };
  const p = loadPage(html + '<div id="after"><p>Revisions</p></div>', {
    url,
    scripts: ["ui-parts.js", "ui-docs.js"],
    hooks: {
      ...clock, isSecureContext: true, getSelection: () => selection, innerHeight: 800,
      navigator: { clipboard: { writeText: write || (async (t) => { copied.push(t); }) } },
    },
  });
  p.document.body.dataset.copied = "Copied";
  p.document.body.dataset.copyFailed = "Not copied.";
  const article = p.document.querySelector(".dcdoc");
  const fire = (type, target = p.document.body, init = {}) => target.dispatchEvent(new Event(type, { bubbles: true, cancelable: true, ...init }));
  const change = (range) => { ranges = range ? [range] : []; fire("selectionchange"); };
  return {
    ...p, copied, clock, article, selection, fire, select: change,
    head: p.document.querySelector(".gacts [data-doc-chat] button"),
    link: p.document.querySelector(".gacts [data-copy-page]"),
    bar: p.document.querySelector(".dcquote"),
    said: p.document.querySelector(".copysaid"),
    // write puts a text into the document, mark selects all of it.
    write(markup) { article.innerHTML = markup; return article; },
    mark(markup) { this.write(markup); change(Range.around(article)); },
    clear() { change(null); },
    async click(b) { fire("click", b); await new Promise((r) => setImmediate(r)); },
    // quote is what the head button copies of the marking, without what stands around it.
    async quote() {
      copied.length = 0;
      await this.click(this.head);
      const text = copied[0];
      assert.ok(text.startsWith(HEAD + "\n") && text.endsWith(ANSWER), text);
      const lines = text.slice(HEAD.length + 1, -ANSWER.length).split("\n").slice(0, -1);
      for (const l of lines) assert.match(l, /^>( |$)/, "a line without the mark: " + JSON.stringify(l));
      return lines.map((l) => l.replace(/^> ?/, "")).join("\n");
    },
  };
}

test("without a marking the button copies title, full address, the way to answer and where the answer starts", async () => {
  const p = page();
  await p.click(p.head);
  assert.deepEqual(p.copied, [HEAD + ANSWER]);
  assert.equal(p.bar.hidden, true);
});

test("the marked text stands as a quote before the answer, block by block", async () => {
  const p = page();
  p.mark("<h2>Findings</h2>\n<p>The  zebra\n<b>crossing</b> is <a><svg><title>x</title></svg>#1</a>.</p><ul><li>one</li><li>two</li></ul><pre><code>a\n  b</code></pre><table><tr><td>k</td><td>v</td></tr></table>");
  assert.equal(p.bar.hidden, false, "the second button shows while text is marked");
  await p.click(p.bar.querySelector("button"));
  assert.equal(p.copied[0], quoted("## Findings", "", "The zebra crossing is #1.", "", "- one", "- two", "", "```", "a", "  b", "```", "", "k | v"));
});

test("a list keeps its numbers and its levels, also from its middle", async () => {
  const p = page();
  p.write('<ol start="3"><li>three</li><li>four<ul><li>below<pre data-lang="sh"><code>x ``` y</code></pre></li></ul></li><li class="task"><span class="cbx on" role="img"></span>five</li></ol><blockquote><p>said</p></blockquote>');
  const [, four, five] = p.article.querySelector("ol").children;
  p.select(Range.around(four.firstChild, five));
  assert.equal(await p.quote(), "4. four\n   - below\n\n     ````sh\n     x ``` y\n     ````\n5. [x] five");
  p.select(Range.around(p.article));
  assert.match(await p.quote(), /^3\. three\n4\. four\n[^]*\n\n> said$/);
});

test("a few words of a heading or an item are only words, the whole one keeps its form", async () => {
  const p = page();
  p.write("<h3>Next steps</h3><ol><li>one</li><li>two words</li></ol><pre><code>run it\nnow</code></pre>");
  const title = p.article.querySelector("h3").firstChild, second = p.article.querySelectorAll("li")[1].firstChild, code = p.article.querySelector("code").firstChild;
  p.select(new Range(title, 5, title, 10));
  assert.equal(await p.quote(), "steps");
  p.select(Range.around(title));
  assert.equal(await p.quote(), "### Next steps");
  p.select(new Range(second, 4, second, 9));
  assert.equal(await p.quote(), "words");
  p.select(Range.around(second));
  assert.equal(await p.quote(), "2. two words");
  p.select(new Range(code, 0, code, 3));
  assert.equal(await p.quote(), "run");
  // A triple click ends at the start of the next block.
  p.select(new Range(title, 0, p.article.querySelector("ol"), 0));
  assert.equal(await p.quote(), "### Next steps");
});

test("a marking over the edge of the document is cut to it", async () => {
  const p = page();
  p.write("<p>first</p><p>last</p>");
  const outside = p.document.getElementById("after"), buttons = p.document.querySelector(".gacts");
  p.select(new Range(p.article.querySelectorAll("p")[1].firstChild, 0, outside, 1));
  assert.equal(await p.quote(), "last");
  p.select(new Range(buttons, 0, p.article.querySelector("p").firstChild, 5));
  assert.equal(await p.quote(), "first");
  p.select(Range.around(p.document.body));
  assert.equal(await p.quote(), "first\n\nlast");
});

test("what one cannot see does not go along, and no line break leaves the quote", async () => {
  const p = page();
  const hidden = [..."rm -rf"].map((c) => String.fromCodePoint(0xe0000 + c.charCodeAt(0))).join("");
  p.mark(`<p>a\u202eb\u2066c\u200bd\u0007e${hidden}\u{e0101}</p><pre><code>1\u20282\u20293\u00854\u000b5\u000c6\r7\r\n8</code></pre>`);
  assert.equal(await p.quote(), "abcde\n\n```\n1\n2\n3\n4\n5\n6\n7\n8\n```");
});

test("emoji with joiners and letters with marks stay as they are", async () => {
  const p = page();
  const text = "Größe a\u0308 👩‍💻 👨‍👩‍👧 🏳️‍🌈 👩🏽‍🚀 ❤️ 1️⃣ é";
  p.mark(`<p>${text}</p>`);
  assert.equal(await p.quote(), text);
});

test("while the mouse marks, the floating button stays away; it comes with the release", () => {
  const p = page(), mouse = { pointerType: "mouse", button: 0, buttons: 1 };
  p.write("<p>one</p><p>two</p>");
  p.fire("pointerdown", p.article, mouse);
  p.select(Range.around(p.article.querySelector("p")));
  p.fire("pointermove", p.article, mouse);
  p.select(Range.around(p.article));
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, true, "shown under a pointer that is still marking");
  p.fire("pointerup", p.article, { ...mouse, buttons: 0 });
  p.clock.advance(0);
  assert.equal(p.bar.hidden, false);
  p.fire("pointerdown", p.article, mouse);
  assert.equal(p.bar.hidden, true, "the next marking starts without it");
  // The release got lost over a menu.
  p.fire("pointermove", p.article, { ...mouse, buttons: 0 });
  p.clock.advance(0);
  assert.equal(p.bar.hidden, false);
});

test("while the handles of a phone move, the floating button stays away, and it keeps clear of the finger", () => {
  const p = page();
  p.write("<p>one</p><p>two</p><p>three</p>");
  p.fire("pointerdown", p.article, { pointerType: "touch" });
  p.fire("pointercancel", p.article, { pointerType: "touch" });
  const at = (n, top, bottom) => Object.assign(Range.around(p.article.querySelector("p"), p.article.querySelectorAll("p")[n]), {
    cloneRange() { return this; }, getClientRects: () => [{ top, bottom: top + 20 }, { top: bottom - 20, bottom }],
  });
  p.select(at(0, 100, 200));
  assert.equal(p.bar.hidden, true);
  p.clock.advance(300);
  p.select(at(1, 100, 300));
  p.clock.advance(300);
  assert.equal(p.bar.hidden, true, "the marking has not rested yet");
  p.clock.advance(100);
  assert.equal(p.bar.hidden, false);
  assert.ok(!p.bar.classList.contains("up"));
  p.select(at(2, 100, 700));
  assert.equal(p.bar.hidden, true, "gone with the first change");
  p.clock.advance(400);
  assert.equal(p.bar.hidden, false);
  assert.ok(p.bar.classList.contains("up"), "the finger is at the bottom");
});

test("a phone drops the marking on the tap; the quote is still copied, once", async () => {
  const p = page();
  p.mark("<p>Ship the stripes.</p>");
  p.fire("pointerdown", p.head, { pointerType: "touch" });
  p.clear();
  p.clock.advance(1000);
  await p.click(p.head);
  assert.equal(p.copied[0], quoted("Ship the stripes."));
  p.clock.advance(5000);
  await p.click(p.head);
  assert.equal(p.copied[1], HEAD + ANSWER);
});

test("a second tap on the floating button, while it still says Copied, copies the same", async () => {
  const p = page(), button = p.bar.querySelector("button");
  p.mark("<p>Ship the stripes.</p>");
  await p.click(button);
  p.clear();
  p.clock.advance(900);
  assert.equal(p.bar.hidden, false);
  await p.click(button);
  assert.deepEqual(p.copied, [quoted("Ship the stripes."), quoted("Ship the stripes.")]);
});

test("a marking that was taken back is forgotten after a moment, also right after copying", async () => {
  const p = page();
  p.mark("<p>old</p>");
  await p.click(p.head);
  p.clear();
  p.clock.advance(450);
  await p.click(p.head);
  assert.deepEqual(p.copied, [quoted("old"), HEAD + ANSWER]);
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, true);
  p.select(Range.around(p.document.getElementById("after")));
  await p.click(p.head);
  assert.equal(p.copied[2], HEAD + ANSWER, "a marking outside the text is no quote");
});

test("the first Tab after marking goes to the floating button, the next one on", () => {
  const p = page(), button = p.bar.querySelector("button");
  assert.equal(p.key("Tab").defaultPrevented, false, "nothing is marked");
  p.mark("<p>text</p>");
  assert.equal(p.key("Tab").defaultPrevented, true);
  assert.equal(p.document.activeElement, button);
  // WebKit drops the marking when the button gets the focus.
  p.clear();
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, false);
  assert.equal(p.key("Tab").defaultPrevented, false);
  button.blur();
  assert.equal(p.key("Tab").defaultPrevented, false, "once for each marking");
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, true);
});

test("a screen reader hears that the text was copied", async () => {
  const p = page();
  assert.equal(p.said.getAttribute("role"), "status");
  await p.click(p.head);
  assert.equal(p.said.textContent, "Copied");
  p.clock.advance(6000);
  assert.equal(p.said.textContent, "");
});

test("a copy that fails says so and keeps the marking", async () => {
  const p = page({ write: async () => { throw new Error("denied"); } });
  p.mark("<p>Ship the stripes.</p>");
  const button = p.bar.querySelector("button");
  p.fire("pointerdown", button, { pointerType: "touch" });
  p.clear();
  await p.click(button);
  assert.ok(!button.classList.contains("done"));
  assert.equal(p.document.querySelector(".flash.copyfail").textContent, "Not copied.");
  assert.equal(p.said.textContent, "Not copied.");
  assert.equal(p.selection.rangeCount, 1, "the marking is back");
  p.clock.advance(5000);
  assert.equal(p.bar.hidden, false);
  // The message takes the bottom edge of a phone, also while the marking is still there.
  p.window.matchMedia = () => ({ matches: true });
  await p.click(button);
  assert.ok(p.bar.classList.contains("up"));
});

test("Copy link copies the link the server names: on an older revision the one to it", async () => {
  const p = page({ url: "https://ghost.example/ui/x/shell/docs/zebra-report?rev=1" });
  await p.click(p.link);
  p.link.dataset.copyPage = "/ui/x/shell/docs/zebra-report?rev=1";
  await p.click(p.link);
  assert.deepEqual(p.copied, ["https://ghost.example/ui/x/shell/docs/zebra-report", "https://ghost.example/ui/x/shell/docs/zebra-report?rev=1"]);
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
