// The page of a document. The copy button takes what the server wrote into
// data-copy-text (title, address, how an answer gets into the document) and adds
// the marked text of the document as a quote, ready to paste into a chat; the
// copying itself is the shared button of ui-parts.js. While text is marked, a
// second button floats at the bottom, because the head is out of sight in the
// middle of a long document. On a narrow screen the outline opens on a tap.
(() => {
  const article = document.querySelector(".dcdoc");
  const bar = document.querySelector(".dcquote");
  const heads = new Map();
  for (const box of document.querySelectorAll("[data-doc-chat]")) {
    const button = box.querySelector("button.copy");
    if (!button) continue;
    // Without a public address the server only knows the path.
    const link = box.dataset.docChat;
    heads.set(button, button.dataset.copyText.replace(link, () => new URL(link, location.href).href));
  }

  const BLOCK = /^(P|DIV|H[1-6]|UL|OL|LI|PRE|BLOCKQUOTE|TABLE|TR|HR|DETAILS|SUMMARY|SECTION)$/;
  // The marked part as plain text: a line per block, "- " before a list item, the
  // cells of a row beside each other, code with its line breaks.
  const plain = (range) => {
    let out = "";
    // Ends the line, with an empty one behind it for n = 2; a gap that is there stays.
    const line = (n) => {
      if (!out) return;
      const tail = /[ \n]*$/.exec(out)[0], have = tail.split("\n").length - 1;
      out = out.slice(0, out.length - tail.length) + "\n".repeat(Math.min(2, Math.max(n, have)));
    };
    const walk = (node, pre) => {
      for (const child of node.childNodes) {
        if (child.nodeType === 3) {
          const text = pre ? child.nodeValue : child.nodeValue.replace(/\s+/g, " ");
          out += !pre && /(^|\s)$/.test(out) ? text.replace(/^ /, "") : text;
          continue;
        }
        const tag = String(child.tagName || "").toUpperCase();
        if (!tag || tag === "SVG" || tag === "BUTTON" || child.getAttribute("aria-hidden") === "true") continue;
        if (tag === "BR") { line(1); continue; }
        const block = BLOCK.test(tag), gap = tag === "LI" || tag === "TR" ? 1 : 2;
        if (block) line(gap);
        if (tag === "LI") out += "- ";
        if ((tag === "TD" || tag === "TH") && !/(^|\n)$/.test(out)) out += " | ";
        walk(child, pre || tag === "PRE");
        if (block) line(gap);
      }
    };
    const from = range.commonAncestorContainer;
    const el = from.nodeType === 1 ? from : from.parentNode;
    walk(range.cloneContents(), !!el.closest("pre"));
    return out.trim();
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

  // A tap on a button takes the marking away before the click arrives (phones),
  // so the last one is kept a moment, and from the press until the click.
  const KEEP = 400, SHOWN = 1600;
  let kept = null, pressed = false, copiedAt = -SHOWN, timer = 0;
  const forget = () => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      if (pressed) return;
      kept = null;
      if (bar) bar.hidden = true;
    }, Math.max(KEEP, copiedAt + SHOWN - Date.now()));
  };
  document.addEventListener("selectionchange", () => {
    const range = marked();
    if (!range) { forget(); return; }
    clearTimeout(timer);
    kept = range;
    if (bar) bar.hidden = false;
  });
  const own = (event) => { const b = event.target.closest && event.target.closest("button.copy"); return heads.has(b) ? b : null; };
  document.addEventListener("pointerdown", (event) => { pressed = !!own(event); }, true);
  document.addEventListener("pointercancel", () => { if (pressed) { pressed = false; if (!marked()) forget(); } }, true);
  document.addEventListener("click", (event) => {
    const button = own(event);
    if (!button) { if (pressed) { pressed = false; if (!marked()) forget(); } return; }
    const quote = kept ? plain(kept) : "";
    button.dataset.copyText = heads.get(button) + (quote ? "\n" + quote.split("\n").map((l) => (l ? "> " + l : ">")).join("\n") + "\n\n" : "\n");
    pressed = false;
    copiedAt = Date.now();
    if (!marked()) forget();
  }, true);

  const nav = document.querySelector(".dctoc"), toggle = nav && nav.querySelector("button");
  if (toggle) {
    const open = (on) => { nav.classList.toggle("open", on); toggle.setAttribute("aria-expanded", String(on)); };
    toggle.addEventListener("click", () => open(!nav.classList.contains("open")));
    // Closed before the browser jumps: the outline stands above the text.
    nav.addEventListener("click", (event) => { if (event.target.closest("a")) open(false); });
  }
})();
