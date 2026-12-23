// The page of a document. The copy button takes what the server wrote into
// data-copy-text (title, address, how an answer gets into the document, and a last
// line where the answer starts) and puts the marked text of the document before
// that line as a quote, ready to paste into a chat; the copying itself is the
// shared button of ui-parts.js. While text is marked, a second button floats over
// the page, because the head is out of sight in the middle of a long document. On
// a narrow screen the outline opens on a tap.
(() => {
  const article = document.querySelector(".dcdoc");
  const bar = document.querySelector(".dcquote");
  const heads = new Map();
  for (const box of document.querySelectorAll("[data-doc-chat]")) {
    const button = box.querySelector("button.copy");
    if (!button) continue;
    // Without a public address the server only knows the path.
    const link = box.dataset.docChat;
    const text = button.dataset.copyText.replace(link, () => new URL(link, location.href).href);
    const cut = text.lastIndexOf("\n\n");
    heads.set(button, { about: text.slice(0, cut), answer: text.slice(cut + 2) });
    button.dataset.copyText = text;
  }

  // The text of a document is somebody else's: what one cannot see (control, format,
  // tag and direction characters) does not go along, and every kind of line break
  // is one, so that no line of the quote stands without its mark. The joiner and the
  // variation selector stay where they make an emoji.
  const PICTURE = /\p{Extended_Pictographic}/u;
  const clean = (text) => text.replace(/\r\n|[\r\v\f\u0085\u2028\u2029]/g, "\n").replace(/[\p{Cc}\p{Cf}\p{Cs}\p{DI}]/gu, (c, at, all) => {
    if (c === "\n" || c === "\t") return c;
    const before = all.slice(Math.max(0, at - 2), at);
    if (c === "\ufe0f" || c === "\ufe0e") return /\p{Emoji}$/u.test(before) ? c : "";
    if (c === "\u200d") return /(?:\p{Extended_Pictographic}|\p{Emoji_Modifier}|\ufe0f)$/u.test(before) && PICTURE.test(all.slice(at + 1, at + 3)) ? c : "";
    return "";
  });

  // The marked part as Markdown: headings, lists with their numbers and levels, code
  // blocks and quotes keep their form, the cells of a row stand beside each other.
  // It walks the page and not a copy of the range, which would lose the number of
  // an item in the middle of a list.
  const BLOCK = "p, div, h1, h2, h3, h4, h5, h6, ul, ol, li, pre, blockquote, table, details, summary, section, article";
  const plain = (range) => {
    const clip = (node) => {
      let text = node.nodeValue;
      if (node === range.endContainer) text = text.slice(0, range.endOffset);
      if (node === range.startContainer) text = text.slice(range.startOffset);
      return clean(text);
    };
    const raw = (node) => {
      if (node.nodeType === 3) return clip(node);
      return Array.from(node.childNodes).filter((n) => range.intersectsNode(n)).map(raw).join("");
    };
    const under = (mark, text) => text.split("\n").map((l, i) => (i ? (l ? " ".repeat(mark.length) + l : "") : mark + l)).join("\n");
    const fence = (pre) => {
      const code = raw(pre).replace(/\n$/, "");
      if (!code.trim()) return "";
      const ticks = "`".repeat(Math.max(3, ...(code.match(/`+/g) || []).map((t) => t.length + 1)));
      const lang = /^[\w+#.-]{1,30}$/.exec(pre.getAttribute("data-lang") || "");
      return ticks + (lang ? lang[0] : "") + "\n" + code + "\n" + ticks;
    };
    const list = (el) => {
      let n = Number(el.getAttribute("start") || 1) - 1;
      const items = [];
      for (const li of el.children) {
        n++;
        if (!range.intersectsNode(li)) continue;
        const text = flow(li, "\n");
        if (text) items.push(under(el.localName === "ol" ? n + ". " : "- ", text));
      }
      return items.join("\n");
    };
    const rows = (table) => Array.from(table.querySelectorAll("tr")).filter((tr) => range.intersectsNode(tr))
      .map((tr) => Array.from(tr.children).filter((c) => range.intersectsNode(c)).map((c) => flow(c).replace(/\n+/g, " ")))
      .filter((cells) => cells.some(Boolean)).map((cells) => cells.join(" | ")).join("\n");
    const block = (el) => {
      const tag = el.localName;
      if (tag === "pre") return fence(el);
      if (tag === "ul" || tag === "ol") return list(el);
      if (tag === "table") return rows(el);
      const text = flow(el);
      if (!text) return "";
      if (/^h[1-6]$/.test(tag)) return "#".repeat(Number(tag[1])) + " " + text.replace(/\n/g, " ");
      return tag === "blockquote" ? text.split("\n").map((l) => (l ? "> " + l : ">")).join("\n") : text;
    };
    // The lines of an element: running text and the blocks in it, an empty line
    // between two of them; before a list in an item none (beforeList).
    const flow = (el, beforeList = "\n\n") => {
      let out = "", run = "";
      const add = (text, gap) => { if (text) out += (out ? gap : "") + text; };
      const flush = () => { add(run.replace(/ {2,}/g, " ").replace(/ ?\n ?/g, "\n").trim(), "\n\n"); run = ""; };
      const visit = (parent) => {
        for (const child of parent.childNodes) {
          if (!range.intersectsNode(child)) continue;
          if (child.nodeType === 3) { run += clip(child).replace(/\s+/g, " "); continue; }
          if (child.nodeType !== 1) continue;
          const tag = child.localName;
          if (tag === "svg" || tag === "button" || child.getAttribute("aria-hidden") === "true") continue;
          // A section that is folded shows its first line only.
          if (parent.localName === "details" && tag !== "summary" && !parent.hasAttribute("open")) continue;
          if (tag === "br") run += "\n";
          else if (child.classList.contains("cbx")) run += child.classList.contains("on") ? "[x] " : "[ ] ";
          else if (child.matches(BLOCK)) { flush(); add(block(child), tag === "ul" || tag === "ol" ? beforeList : "\n\n"); }
          else visit(child);
        }
      };
      visit(el);
      flush();
      return out;
    };
    const from = range.commonAncestorContainer;
    const root = (from.nodeType === 1 ? from : from.parentNode).closest(BLOCK);
    const words = (text) => clean(text).replace(/\s+/g, "");
    const whole = words(range.toString()) === words(root.textContent);
    // A few words out of a heading, an item or a line of code are only words.
    if (root.localName === "pre") return whole || raw(root).trim().includes("\n") ? fence(root) : raw(root).trim();
    if (root.localName === "li" && whole) return list(root.parentNode);
    return whole || /^(ul|ol|table)$/.test(root.localName) ? block(root) : flow(root);
  };

  // The range that is marked now, cut to the document (a triple click ends
  // behind its paragraph, "select all" takes the whole page).
  const marked = () => {
    const selection = window.getSelection();
    if (!article || !selection || !selection.rangeCount || selection.isCollapsed) return null;
    const range = selection.getRangeAt(0).cloneRange();
    if (!range.intersectsNode(article)) return null;
    if (!article.contains(range.startContainer)) range.setStart(article, 0);
    if (!article.contains(range.endContainer)) range.setEnd(article, article.childNodes.length);
    return range.toString().trim() ? range : null;
  };
  const sameStart = (a, b) => a.startContainer === b.startContainer && a.startOffset === b.startOffset;
  const same = (a, b) => sameStart(a, b) && a.endContainer === b.endContainer && a.endOffset === b.endOffset;

  // A tap on a button takes the marking away before the click arrives (phones), so
  // the last one is kept a moment (KEEP), and from the press until the click.
  //
  // The floating button must never be under a pointer that is still marking: the
  // marking would jump to it, that is to the end of the document. With a mouse it
  // waits for the release. The handles of a phone send no pointer events: there it
  // goes with each change, comes back when the marking has rested (QUIET), and stands
  // at the top while the end that moved is in the lower half, where the finger is.
  const KEEP = 400, SHOWN = 1600, QUIET = 400;
  let kept = null, used = null, pressed = false, dragging = false, touch = false, offered = false, byKey = false;
  let copiedAt = -SHOWN, keepTimer = 0, barTimer = 0;
  const show = (on) => { clearTimeout(barTimer); if (bar) bar.hidden = !on; };
  const forget = () => {
    clearTimeout(keepTimer);
    clearTimeout(barTimer);
    keepTimer = setTimeout(() => { if (!pressed && !byKey) kept = null; }, KEEP);
    // "Copied" stays readable.
    barTimer = setTimeout(() => { if (!pressed && !byKey) show(false); }, Math.max(KEEP, copiedAt + SHOWN - Date.now()));
  };
  const place = (range, atStart) => {
    const rects = touch ? range.getClientRects() : [];
    const y = !rects.length ? 0 : atStart ? rects[0].top : rects[rects.length - 1].bottom;
    bar.classList.toggle("up", y > window.innerHeight / 2 && y < window.innerHeight + 40);
  };
  document.addEventListener("selectionchange", () => {
    const range = marked();
    if (!range) { forget(); return; }
    clearTimeout(keepTimer);
    const before = kept;
    kept = range;
    if (!bar || dragging || pressed || (before && same(before, range) && !bar.hidden)) return;
    offered = false;
    show(false);
    const come = () => { place(range, !!before && !sameStart(before, range)); show(true); };
    if (touch) barTimer = setTimeout(come, QUIET); else come();
  });
  const own = (event) => { const b = event.target.closest && event.target.closest("button.copy"); return heads.has(b) ? b : null; };
  const release = () => { if (!pressed) return; pressed = false; if (!marked()) forget(); };
  // After the event, because a plain click takes the marking away only then.
  const settle = () => {
    if (!dragging) return;
    dragging = false;
    setTimeout(() => { if (bar && !dragging && marked()) { offered = false; place(kept, false); show(true); } }, 0);
  };
  document.addEventListener("pointerdown", (event) => {
    byKey = false;
    pressed = !!own(event);
    touch = event.pointerType === "touch";
    if (pressed || touch || event.button !== 0) return;
    dragging = true;
    show(false);
  }, true);
  document.addEventListener("pointerup", (event) => { settle(); if (!own(event)) release(); }, true);
  document.addEventListener("pointercancel", () => { settle(); release(); }, true);
  // A release that never arrived (over a menu, outside the window).
  document.addEventListener("contextmenu", settle, true);
  document.addEventListener("pointermove", (event) => { if (event.buttons === 0) settle(); }, true);

  document.addEventListener("click", (event) => {
    const button = own(event);
    if (!button) { release(); return; }
    // The marking is gone but the button still stands there ("Copied"): the same text again.
    if (kept || button.closest(".dcquote") !== bar || !bar) {
      const head = heads.get(button), quote = kept ? plain(kept) : "";
      button.dataset.copyText = head.about + "\n\n" + (quote ? quote.split("\n").map((l) => (l ? "> " + l : ">")).join("\n") + "\n\n" : "") + head.answer;
    }
    used = kept;
    pressed = false;
    copiedAt = Date.now();
    if (!marked()) forget();
  }, true);
  // The browser did not take the text: the marking comes back for another try.
  document.addEventListener("copyfail", (event) => {
    if (!own(event) || !used || !bar) return;
    if (!marked()) {
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(used);
    }
    clearTimeout(keepTimer);
    kept = used;
    // On a phone the message takes the bottom edge.
    if (window.matchMedia("(max-width: 767px)").matches) bar.classList.add("up");
    show(true);
  });
  // The floating button stands behind the whole document: the first Tab after
  // marking goes to it, every other one where it always goes.
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Tab" || event.shiftKey || event.ctrlKey || event.altKey || event.metaKey || !bar || bar.hidden || offered) return;
    const at = document.activeElement;
    if (at && at !== document.body && !article.contains(at)) return;
    offered = byKey = true;
    event.preventDefault();
    bar.querySelector("button").focus();
  });
  // WebKit takes the marking away with the focus: it is kept until the focus leaves.
  if (bar) bar.addEventListener("focusout", () => { byKey = false; if (!marked()) forget(); });

  const nav = document.querySelector(".dctoc"), toggle = nav && nav.querySelector("button");
  if (toggle) {
    const open = (on) => { nav.classList.toggle("open", on); toggle.setAttribute("aria-expanded", String(on)); };
    toggle.addEventListener("click", () => open(!nav.classList.contains("open")));
    // Closed before the browser jumps: the outline stands above the text.
    nav.addEventListener("click", (event) => { if (event.target.closest("a")) open(false); });
  }
})();
