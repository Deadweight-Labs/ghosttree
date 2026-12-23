// Behaviour of the components in components.html: menus (div.dd with a button,
// details.dd), composer (write/preview, mode with fields and button label), the
// copy button, command blocks with OS tabs. No inline script, no inline style.
(() => {
  const $ = (s, c) => (c || document).querySelector(s);
  const $$ = (s, c) => [...(c || document).querySelectorAll(s)];

  // Menus: a div.dd opens with its button (data-dd), a details.dd by itself. Both
  // close with Escape (focus goes back to the button) and with a click outside,
  // and both are moved back into the window when they would stick out of it.
  // details.rvk (tokens page) and details.cfm (everywhere else) are the confirmation popovers; they close the same way.
  // The proof form of a requirement (details.resolve) closes in its own handler below; it is placed here like the others.
  const POPS = ":scope > .pop, :scope > .rvp, :scope > .cfp, :scope > .resolve-form";
  const OPEN = ".dd.open, details.dd[open], details.rvk[open], details.cfm[open]";
  const trigger = (dd) => $(":scope > [data-dd], :scope > summary", dd);
  const closeMenus = (except) => {
    for (const dd of $$(OPEN)) {
      if (dd === except || (except && dd.contains(except))) continue;
      if (dd.tagName === "DETAILS") {
        dd.open = false;
      } else {
        dd.classList.remove("open");
        const b = $("[data-dd]", dd);
        if (b) b.setAttribute("aria-expanded", "false");
      }
    }
  };
  const resetPop = (dd) => {
    const pop = $(POPS, dd);
    if (!pop) return null;
    pop.removeAttribute("data-side");
    pop.style.removeProperty("--caret-x");
    pop.style.transform = "";
    pop.style.top = "";
    pop.style.bottom = "";
    pop.style.maxHeight = "";
    return pop;
  };
  // A menu of more than ten entries gets a filter field at its top (the head line, when
  // there is one, stays above it). Typing hides the entries that do not contain the text.
  const filterable = (dd) => {
    const pop = $(":scope > .pop", dd);
    if (!pop || pop.hasAttribute("data-nofilter") || $(".pf", pop)) return;
    const opts = $$(".opt", pop);
    if (opts.length <= 10) return;
    const find = document.createElement("input");
    find.type = "search";
    find.className = "pf";
    find.autocomplete = "off";
    // The words come from the page (data-filter on the body), in its language.
    const word = document.body.getAttribute("data-filter") || "";
    find.placeholder = word;
    find.setAttribute("aria-label", word);
    find.addEventListener("input", () => {
      const q = find.value.trim().toLowerCase();
      for (const opt of opts) opt.hidden = q !== "" && !opt.textContent.toLowerCase().includes(q);
    });
    find.addEventListener("keydown", (event) => { if (event.key === "Enter") event.preventDefault(); });
    const head = $(":scope > .ph", pop);
    if (head) head.after(find); else pop.prepend(find);
  };
  // 8 px of air to the edge of the window; opens above the button when there is
  // more room there than below.
  const place = (dd) => {
    const pop = resetPop(dd);
    if (!pop) return;
    const box = pop.getBoundingClientRect();
    const width = document.documentElement.clientWidth;
    let shift = 0;
    if (box.right > width - 8) shift = width - 8 - box.right;
    if (box.left + shift < 8) shift = 8 - box.left;
    if (shift) pop.style.transform = "translateX(" + Math.round(shift) + "px)";
    const room = window.innerHeight - 8;
    if (box.bottom > room) {
      const at = dd.getBoundingClientRect();
      const above = at.top - 12;
      const below = room - at.bottom - 4;
      if (above > below) {
        pop.style.top = "auto";
        pop.style.bottom = "calc(100% + 4px)";
        pop.style.maxHeight = Math.max(160, Math.min(above, 420)) + "px";
        pop.setAttribute("data-side", "up");
      } else {
        pop.style.maxHeight = Math.max(160, Math.min(below, 420)) + "px";
      }
    }
    // The caret of an anchored popover points at the middle of its button, wherever the box ended up.
    const t = trigger(dd);
    if (t) {
      const from = t.getBoundingClientRect();
      const now = pop.getBoundingClientRect();
      const x = from.left + from.width / 2 - now.left;
      pop.style.setProperty("--caret-x", Math.round(Math.max(14, Math.min(now.width - 14, x))) + "px");
    }
  };
  document.addEventListener("click", (event) => {
    const button = event.target.closest("[data-dd]");
    if (button) {
      const dd = button.closest(".dd");
      const open = !dd.classList.contains("open");
      closeMenus(dd);
      dd.classList.toggle("open", open);
      button.setAttribute("aria-expanded", String(open));
      if (open) {
        filterable(dd);
        place(dd);
        const find = $(".pf", dd);
        if (find) {
          find.value = "";
          find.dispatchEvent(new Event("input"));
          find.focus();
        }
      } else {
        resetPop(dd);
      }
      return;
    }
    if (!event.target.closest(".dd .pop")) closeMenus(event.target.closest("details.dd, details.rvk, details.cfm"));
  });
  document.addEventListener("toggle", (event) => {
    const d = event.target;
    if (!d.matches || !d.matches("details.dd, details.rvk, details.cfm, details.resolve")) return;
    if (d.open) {
      closeMenus(d);
      filterable(d);
      place(d);
    } else {
      resetPop(d);
    }
  }, true);
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    const open = $$(OPEN);
    if (!open.length) return;
    const last = open[open.length - 1];
    closeMenus();
    // One Escape closes one thing: the menu, not the field or dialog it stands in
    event.stopImmediatePropagation();
    const t = trigger(last);
    if (t) t.focus();
  });

  // Menus by keyboard (R04): on the closed button the arrow keys open the menu and
  // put the focus on the chosen entry (or the first); in the open menu the arrows, Home
  // and End move between the entries (the filter field of a long menu is the first stop),
  // and the page does not scroll along. Enter chooses, since an entry is a button or a
  // link; Escape and Tab are handled above and by the browser.
  const stops = (dd) => {
    const find = $(".pop .pf", dd);
    return [...(find ? [find] : []), ...$$(".pop .opt", dd).filter((o) => !o.hidden && !o.disabled)];
  };
  document.addEventListener("keydown", (event) => {
    const key = event.key;
    if (key !== "ArrowDown" && key !== "ArrowUp" && key !== "Home" && key !== "End") return;
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const dd = event.target.closest && event.target.closest(".dd");
    if (!dd) return;
    const t = event.target;
    const onButton = t.matches("[data-dd]") || (t.tagName === "SUMMARY" && t.parentNode === dd);
    if (!onButton && !t.closest(".pop")) return;
    // Home and End belong to the text of the filter field.
    if ((key === "Home" || key === "End") && event.target.classList && event.target.classList.contains("pf")) return;
    const isOpen = dd.classList.contains("open") || (dd.tagName === "DETAILS" && dd.open);
    if (onButton && !isOpen) {
      if (key === "Home" || key === "End") return;
      event.preventDefault();
      t.click();
      const list = stops(dd).filter((s) => !s.classList.contains("pf"));
      const chosen = list.find((o) => o.getAttribute("aria-selected") === "true" && o.dataset.val) || list[0];
      const first = stops(dd)[0];
      // A long menu starts in its filter field (the click handler focused it); a short one on an entry.
      if (first && first.classList.contains("pf")) first.focus(); else if (chosen) chosen.focus();
      return;
    }
    const list = stops(dd);
    if (!list.length) return;
    event.preventDefault();
    const at = list.indexOf(event.target);
    let next;
    if (key === "Home") next = 0;
    else if (key === "End") next = list.length - 1;
    else if (key === "ArrowDown") next = at < 0 ? 0 : Math.min(at + 1, list.length - 1);
    else next = at <= 0 ? 0 : at - 1;
    list[next].focus();
  });

  // Composer: write/preview. The preview renders the Markdown (ui-md.js) into nodes. It is at
  // least as tall as the text field it replaces, so the box does not jump, and it grows with its
  // content, whatever its length (CSS: .cx-pv; only the chat composers have a cap): a table or a
  // diagram can be checked before sending. The toolbar stays where it is while the preview is
  // open and is greyed out, because it belongs to writing.
  for (const tab of $$(".cx [data-wtab]")) {
    tab.addEventListener("click", (event) => {
      event.preventDefault();
      const cx = tab.closest(".cx");
      const preview = tab.dataset.wtab === "p";
      const ta = $("textarea", cx);
      const pv = $(".cx-pv", cx);
      const w = $(".cx-w", cx);
      if (preview) {
        if (!w.hidden) pv.style.minHeight = w.offsetHeight + "px";
        pv.textContent = "";
        if (window.GTMarkdown) {
          pv.appendChild(window.GTMarkdown.render(ta.value, { empty: pv.dataset.empty, done: pv.dataset.done, open: pv.dataset.open }));
        } else {
          pv.textContent = ta.value;
        }
        if (window.GTCards) window.GTCards.scan(pv);
        if (window.GTRefs) window.GTRefs.resolve(pv);
      }
      w.hidden = preview;
      pv.hidden = !preview;
      const tools = $(".wtools", cx);
      if (tools) {
        tools.classList.toggle("off", preview);
        if (preview) tools.setAttribute("aria-disabled", "true"); else tools.removeAttribute("aria-disabled");
        for (const b of $$("[data-tool]", tools)) b.disabled = preview;
      }
      for (const x of $$("[data-wtab]", cx)) {
        const li = x.closest("li");
        li.classList.toggle("sel", x === tab);
        if (x === tab) x.setAttribute("aria-current", "true"); else x.removeAttribute("aria-current");
      }
    });
  }

  // Toolbar: every button works on the text that is marked (or on the line the cursor is in).
  // The text goes in through the editing command of the browser, so Ctrl+Z takes a step back.
  const put = (ta, from, to, text, selFrom, selTo) => {
    ta.focus();
    ta.setSelectionRange(from, to);
    let done = false;
    try { done = document.execCommand("insertText", false, text); } catch (_) { done = false; }
    if (!done || ta.value.slice(from, from + text.length) !== text) {
      ta.setRangeText(text, from, to, "end");
      ta.dispatchEvent(new Event("input", { bubbles: true }));
    }
    ta.setSelectionRange(selFrom, selTo);
  };
  // **text**, _text_, `text`: marks the text or, when it is marked already, takes the marks off.
  const wrap = (ta, pre, post) => {
    const a = ta.selectionStart, b = ta.selectionEnd, v = ta.value;
    const text = v.slice(a, b);
    if (v.slice(a - pre.length, a) === pre && v.slice(b, b + post.length) === post) {
      put(ta, a - pre.length, b + post.length, text, a - pre.length, b - pre.length);
    } else if (text.length >= pre.length + post.length && text.startsWith(pre) && text.endsWith(post)) {
      const inner = text.slice(pre.length, text.length - post.length);
      put(ta, a, b, inner, a, a + inner.length);
    } else {
      put(ta, a, b, pre + text + post, a + pre.length, a + pre.length + text.length);
    }
  };
  // A marker at the start of every line the selection touches; all lines marked already: take it off.
  const lines = (ta, mark, has) => {
    const v = ta.value;
    const a = ta.selectionStart;
    let b = ta.selectionEnd;
    if (b > a && v[b - 1] === "\n") b -= 1;
    const from = v.lastIndexOf("\n", a - 1) + 1;
    let to = v.indexOf("\n", b);
    if (to < 0) to = v.length;
    const rows = v.slice(from, to).split("\n");
    const all = rows.every((r) => has.test(r));
    const out = rows.map((r) => (all ? r.replace(has, "") : mark + r.replace(has, ""))).join("\n");
    put(ta, from, to, out, from, from + out.length);
  };
  const TOOLS = {
    bold: (ta) => wrap(ta, "**", "**"),
    italic: (ta) => wrap(ta, "_", "_"),
    quote: (ta) => lines(ta, "> ", /^> ?/),
    list: (ta) => lines(ta, "- ", /^[-*] (?!\[[ xX]\] )/),
    tasks: (ta) => lines(ta, "- [ ] ", /^[-*] \[[ xX]\] /),
    code: (ta) => {
      const a = ta.selectionStart, b = ta.selectionEnd, text = ta.value.slice(a, b);
      if (text.includes("\n")) put(ta, a, b, "```\n" + text + "\n```", a + 4, a + 4 + text.length);
      else wrap(ta, "`", "`");
    },
    link: (ta) => {
      const a = ta.selectionStart, b = ta.selectionEnd, text = ta.value.slice(a, b);
      if (/^https?:\/\/\S+$/.test(text)) put(ta, a, b, "[](" + text + ")", a + 1, a + 1);
      else if (text) put(ta, a, b, "[" + text + "](url)", a + text.length + 3, a + text.length + 6);
      else put(ta, a, b, "[](url)", a + 1, a + 1);
    },
    at: (ta) => {
      const a = ta.selectionStart, b = ta.selectionEnd;
      const lead = a > 0 && !/\s/.test(ta.value[a - 1]) ? " @" : "@";
      put(ta, a, b, lead, a + lead.length, a + lead.length);
    },
  };
  document.addEventListener("click", (event) => {
    const button = event.target.closest(".wtools [data-tool]");
    if (!button) return;
    const ta = $("textarea", button.closest(".cx"));
    if (ta && TOOLS[button.dataset.tool]) TOOLS[button.dataset.tool](ta);
  });
  // One tab stop for the whole toolbar; the arrow keys move inside it.
  document.addEventListener("keydown", (event) => {
    const bar = event.target.closest && event.target.closest(".wtools");
    if (!bar || !["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
    const all = $$("[data-tool]", bar);
    const at = all.indexOf(event.target.closest("[data-tool]"));
    if (at < 0) return;
    event.preventDefault();
    let next = event.key === "Home" ? 0 : event.key === "End" ? all.length - 1 : at + (event.key === "ArrowRight" ? 1 : -1);
    next = (next + all.length) % all.length;
    for (const x of all) x.tabIndex = x === all[next] ? 0 : -1;
    all[next].focus();
  });
  document.addEventListener("keydown", (event) => {
    if (!(event.ctrlKey || event.metaKey) || event.altKey || event.shiftKey) return;
    const ta = event.target;
    if (!ta.matches || !ta.matches(".cx textarea")) return;
    const tool = { b: "bold", i: "italic", k: "link" }[event.key.toLowerCase()];
    if (!tool) return;
    event.preventDefault();
    TOOLS[tool](ta);
  });

  // Ctrl+Enter (Cmd+Enter on a Mac) in the field of a composer sends it, the same way its button does: through
  // the submit of the form, so the checks of the browser (a required text) and the scripts that take the form
  // over still apply. The button names the keys in its tooltip.
  const sendKeys = /mac|iphone|ipad/.test(((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || "").toLowerCase())
    ? "⌘ Enter"
    : (document.documentElement.lang || "").toLowerCase().startsWith("de") ? "Strg+Enter" : "Ctrl+Enter";
  const withKeys = (tip) => (tip ? tip + " · " : "") + sendKeys;
  // The button that sends a composer: the comment composers name theirs (data-submit); the composers of the rooms
  // and threads have the send button of the room (.comp-send), not the request button beside it.
  const sendButton = (cx) => $("[data-submit]", cx) || $(".comp-send", cx);
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Enter" || !(event.ctrlKey || event.metaKey) || event.altKey || event.shiftKey || event.isComposing) return;
    const ta = event.target;
    if (!ta.matches || !ta.matches(".cx textarea")) return;
    const form = ta.closest("form");
    const btn = sendButton(ta.closest(".cx"));
    if (!form || !btn || btn.disabled) return;
    event.preventDefault();
    if (typeof form.requestSubmit === "function") form.requestSubmit(btn); else btn.click();
  });
  for (const b of $$(".cx [data-submit], .cx .comp-send")) {
    b.title = withKeys(b.getAttribute("title") || "");
    b.setAttribute("aria-keyshortcuts", "Control+Enter");
  }

  // The tile of a picture (ATT-n) puts its line, ![description](ATT-n), into the field of the composer that was
  // used last (else the first one that is shown), at the cursor, on a line of its own. The buttons are only shown
  // when the page has such a field (.has-cx).
  if ($(".cx textarea")) document.documentElement.classList.add("has-cx");
  let lastField = null;
  document.addEventListener("focusin", (event) => {
    if (event.target.matches && event.target.matches(".cx textarea")) lastField = event.target;
  });
  document.addEventListener("click", (event) => {
    const button = event.target.closest && event.target.closest("[data-att-insert]");
    if (!button) return;
    // A field is "shown" unless it sits in a closed part of the page (the field itself is hidden while the preview is open).
    const shown = (t) => { const h = t.closest("[hidden]"); return !h || h.classList.contains("cx-w"); };
    const ta = lastField && shown(lastField) ? lastField : $$(".cx textarea").find(shown);
    if (!ta) return;
    const cx = ta.closest(".cx");
    const write = cx && $('[data-wtab="w"]', cx);
    if (write && $(".cx-w", cx) && $(".cx-w", cx).hidden) write.click();
    const desc = (button.dataset.desc || "").replace(/[\[\]\s]+/g, " ").trim();
    const line = "![" + desc + "](" + button.dataset.attInsert + ")";
    const a = ta.selectionStart || 0, b = ta.selectionEnd || 0, v = ta.value;
    const lead = a > 0 && v[a - 1] !== "\n" ? "\n" : "";
    const text = lead + line + "\n";
    put(ta, a, b, text, a + text.length, a + text.length);
  });

  // Composer with a mode (state, signal): the entry that is chosen sets the button label and
  // class, the placeholder, whether the words are required and the fields that belong to it.
  for (const cx of $$(".cx[data-cfg]")) {
    let cfg = {};
    try { cfg = JSON.parse(cx.dataset.cfg); } catch (_) { continue; }
    const btn = $("[data-submit]", cx);
    const ta = $("textarea", cx);
    const label = () => {
      const c = cfg[cx.dataset.mode];
      if (c && btn) btn.textContent = c.labelText && ta.value.trim() ? c.labelText : c.label;
    };
    const set = (mode) => {
      const c = cfg[mode];
      if (!c) return;
      cx.dataset.mode = mode;
      if (btn) {
        btn.className = "gbtn " + (c.cls === undefined ? "pri" : c.cls);
        btn.title = withKeys(c.tip || "");
      }
      label();
      if (c.ph) { ta.placeholder = c.ph; ta.setAttribute("aria-label", c.ph); }
      ta.required = !!c.need;
      for (const el of $$("[data-show]", cx)) {
        el.hidden = el.dataset.show.split(" ").indexOf(mode) < 0;
        for (const f of $$("[data-need]", el)) f.required = !el.hidden;
      }
      for (const r of $$("input[data-mode-input]", cx)) {
        if (r.type === "radio") r.checked = r.value === mode; else r.value = mode;
      }
    };
    cx.gtSetMode = set;
    for (const r of $$("input[type=radio][data-mode-input]", cx)) r.addEventListener("change", () => { if (r.checked) set(r.value); });
    ta.addEventListener("input", label);
    if (cx.dataset.unset === undefined) set(cx.dataset.mode);
  }

  // A text that was written is never thrown away. While typing it is kept in this tab (with the mode and the
  // fields); a send marks it as sent. When the page comes back from a refusal (?fail=, ?comment=failed) the text
  // is put back, the way it was; when the send went through, the copy is dropped.
  const draft = {
    get: (k) => { try { return JSON.parse(sessionStorage.getItem(k) || "null"); } catch (_) { return null; } },
    set: (k, v) => { try { sessionStorage.setItem(k, JSON.stringify(v)); } catch (_) { /* full or blocked: the text stays in the field */ } },
    drop: (k) => { try { sessionStorage.removeItem(k); } catch (_) { /* nothing to drop */ } },
  };
  // The refusal shows as the alert banner of the page (its query values are taken out of the address by ui-notice.js).
  const refused = !!$('.callout.is-danger[role="alert"]') || /[?&](fail=|comment=(empty|too_long|failed))/.test(location.search);
  for (const form of $$("form[data-draft]")) {
    const cx = $(".cx", form);
    const ta = cx && $("textarea", cx);
    if (!ta) continue;
    const key = "gt-draft:" + form.getAttribute("action") + ":" + $$("input[type=hidden]", form).filter((i) => i.name !== "csrf_token").map((i) => i.name + "=" + i.value).join("&");
    const fields = () => $$(".cx-m input.gfield, .cx-m select.gfield", cx).filter((f) => f.name);
    const snapshot = (sent) => ({ t: ta.value, m: cx.dataset.mode || "", f: Object.fromEntries(fields().map((f) => [f.name, f.value])), sent });
    const saved = draft.get(key);
    if (saved) {
      if (saved.sent && !refused) {
        draft.drop(key);
      } else if (saved.t && ta.value !== saved.t) {
        ta.value = saved.t;
        if (saved.m && cx.gtSetMode) cx.gtSetMode(saved.m);
        for (const f of fields()) {
          if (saved.f && saved.f[f.name] !== undefined) { f.value = saved.f[f.name]; f.dispatchEvent(new Event("change", { bubbles: true })); }
        }
        ta.dispatchEvent(new Event("input"));
        const closed = ta.closest("[hidden]");
        if (closed) closed.hidden = false;
        if (saved.sent) ta.focus();
      }
    }
    const keep = () => { if (ta.value.trim()) draft.set(key, snapshot(false)); else draft.drop(key); };
    ta.addEventListener("input", keep);
    cx.addEventListener("change", keep);
    // A second send of the same text (a double click) is held back: it would be refused, the text would come back
    // into the field, and sending it again would write the comment twice. A form that a script takes over
    // (it calls preventDefault) is left alone, and a page that comes back from the history can send again.
    const sendBtn = $("[data-submit]", cx);
    const reopen = () => { delete form.dataset.sending; if (sendBtn) sendBtn.disabled = false; form.removeAttribute("aria-busy"); };
    window.addEventListener("pageshow", (e) => { if (e.persisted) reopen(); });
    form.addEventListener("submit", (e) => {
      if (form.dataset.sending) { e.preventDefault(); return; }
      if (ta.value.trim()) draft.set(key, snapshot(true));
      form.dataset.sending = "1";
      setTimeout(() => {
        if (e.defaultPrevented) { reopen(); return; }
        form.setAttribute("aria-busy", "true");
        if (sendBtn) sendBtn.disabled = true;
      }, 0);
    });
  }

  // Reporting a task as done (the button, and "Report anyway" of the question about the steps still open) is a
  // form of its own; the note that was typed into the field of the page is not part of it. So the note goes along:
  // at the moment of the report it is copied into a hidden field of that form, and the server writes it as the
  // note of the report. Nothing that was typed is thrown away by the report. A note that is refused (it looks like
  // a secret) comes back into the field of the page, the way the draft above keeps it.
  for (const form of $$(".treport form")) {
    form.addEventListener("submit", () => {
      const ta = $$('textarea[name="note"]').find((t) => !form.contains(t));
      const text = ta ? ta.value.trim() : "";
      let carry = $('input[type="hidden"][name="note"]', form);
      if (!text) {
        if (carry) carry.remove();
        return;
      }
      if (!carry) {
        carry = document.createElement("input");
        carry.type = "hidden";
        carry.name = "note";
        form.appendChild(carry);
      }
      carry.value = text;
    });
  }

  // Selects that show their choice in the button: label, check mark, hidden field.
  for (const dd of $$(".dd[data-pick]")) {
    for (const opt of $$(".opt[data-val]", dd)) {
      opt.addEventListener("click", () => {
        const shown = $(".ddv", dd);
        if (shown) shown.textContent = opt.dataset.label || opt.textContent.trim();
        for (const o of $$(".opt", dd)) {
          const chk = $(".chk", o);
          if (chk) chk.classList.toggle("off", o !== opt);
        }
        const field = $("input[data-pick-input]", dd);
        if (field) field.value = opt.dataset.val;
        if (field) field.dispatchEvent(new Event("change", { bubbles: true }));
        closeMenus();
      });
    }
  }

  // The file field shows the name of the file that was chosen, in place of its call to choose one.
  document.addEventListener("change", (event) => {
    const input = event.target;
    if (!input.matches || !input.matches(".filepick input[type=file]")) return;
    const label = input.closest(".filepick");
    const name = $(".fpt", label);
    const file = input.files && input.files[0];
    name.textContent = file ? file.name : name.dataset.empty;
    label.classList.toggle("has", !!file);
  });

  // The remove card of a comment closes with its Cancel button, with Escape and with a click outside.
  document.addEventListener("click", (event) => {
    const cancel = event.target.closest("[data-cdel-close]");
    if (cancel) {
      const d = cancel.closest("details.cdel");
      d.open = false;
      $("summary", d).focus();
      return;
    }
    for (const d of $$("details.cdel[open], details.resolve[open]")) if (!d.contains(event.target)) d.open = false;
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    for (const d of $$("details.cdel[open], details.resolve[open]")) {
      d.open = false;
      $("summary", d).focus();
    }
  });

  // Reactions: without script every button is a form that reloads the page. With
  // script the form is sent in the background; the answer is the row of reactions
  // as HTML (the server draws names and counts) and it replaces the old row. A
  // failure leaves the row as it is and lets the form go the plain way.
  const placePicker = (details) => {
    const pop = $(".rpop", details);
    if (!pop) return;
    // Moves the picker sideways until it lies inside the window (8px margin).
    pop.style.left = "0px";
    const box = pop.getBoundingClientRect();
    const width = document.documentElement.clientWidth;
    let shift = 0;
    if (box.right > width - 8) shift = width - 8 - box.right;
    if (box.left + shift < 8) shift = 8 - box.left;
    pop.style.left = shift + "px";
  };
  document.addEventListener("toggle", (event) => {
    const d = event.target;
    if (d.classList && d.classList.contains("rpick") && d.open) {
      for (const other of $$(".rpick[open]")) if (other !== d) other.open = false;
      placePicker(d);
    }
  }, true);
  document.addEventListener("click", (event) => {
    if (event.target.closest(".rpick")) return;
    for (const d of $$(".rpick[open]")) d.open = false;
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    for (const d of $$(".rpick[open]")) {
      d.open = false;
      const s = $("summary", d);
      if (s) s.focus();
    }
  });
  document.addEventListener("submit", async (event) => {
    const form = event.target;
    const row = form.closest && form.closest("[data-reacts]");
    if (!row || !window.fetch || !window.DOMParser) return;
    event.preventDefault();
    const body = new URLSearchParams(new FormData(form));
    body.delete("next");
    row.classList.toggle("busy", true);
    try {
      const response = await fetch(form.action, {
        method: "POST", body, credentials: "same-origin", cache: "no-store",
        headers: { "Content-Type": "application/x-www-form-urlencoded", Accept: "text/html" },
      });
      if (!response.ok) throw new Error(String(response.status));
      const doc = new DOMParser().parseFromString(await response.text(), "text/html");
      const fresh = $("[data-reacts]", doc);
      row.replaceWith(fresh ? document.adoptNode(fresh) : document.createComment(""));
    } catch (_) {
      row.classList.toggle("busy", false);
      form.submit();
    }
  });

  // Copy: the one button of the interface (template "uicopy"). The text comes from
  // data-copy-text, from the element data-copy-from names, from the command block
  // around the button (data-copy-here) or is the address of the page
  // (data-copy-page, or the one it names). The tick shows only after the browser took the text. Over
  // plain HTTP the clipboard API is missing: then a hidden field and execCommand
  // do it, and when that fails too the text is selected, so Ctrl+C is one key away.
  // Both outcomes are said: "Copied" to a screen reader (the button shows it), a
  // failure to everyone, with the event copyfail for the script of the page.
  const copyText = async (text) => {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (_) { /* fall through to the older way */ }
    const keep = document.activeElement;
    // Selecting the field takes the marking of the page away; it is put back.
    const selection = window.getSelection(), ranges = [];
    for (let i = 0; selection && i < selection.rangeCount; i++) ranges.push(selection.getRangeAt(i).cloneRange());
    const field = document.createElement("textarea");
    field.value = text;
    field.setAttribute("readonly", "");
    field.setAttribute("aria-hidden", "true");
    field.style.position = "fixed";
    field.style.top = "0";
    field.style.opacity = "0";
    document.body.appendChild(field);
    field.select();
    let ok = false;
    try { ok = document.execCommand("copy"); } catch (_) { ok = false; }
    field.remove();
    if (keep && keep.focus) keep.focus();
    if (ranges.length) {
      selection.removeAllRanges();
      for (const range of ranges) selection.addRange(range);
    }
    return ok;
  };
  // The place a screen reader listens to has to be there before the words are.
  const said = document.createElement("div");
  said.className = "copysaid";
  said.setAttribute("role", "status");
  document.body.appendChild(said);
  let saidTimer = 0;
  const say = (text) => {
    clearTimeout(saidTimer);
    said.textContent = text || "";
    saidTimer = setTimeout(() => { said.textContent = ""; }, 5000);
  };
  const copyFailed = (on) => {
    const old = $(".flash.copyfail");
    if (old) old.remove();
    if (!on) return;
    const text = document.body.dataset.copyFailed || "";
    const note = document.createElement("div"), line = document.createElement("div");
    note.className = "flash fly note copyfail";
    line.textContent = text;
    note.appendChild(line);
    document.body.appendChild(note);
    say(text);
  };
  const copySource = (b) => {
    if (b.hasAttribute("data-copy-page")) return null;
    if (b.dataset.copyFrom) return $(b.dataset.copyFrom);
    const here = b.closest(".cmdc, .g-cmd, .copyline");
    return here ? $(".cmd, code", here) : null;
  };
  document.addEventListener("click", async (event) => {
    const b = event.target.closest("button.copy");
    if (!b) return;
    const source = copySource(b);
    let text = "";
    if (b.hasAttribute("data-copy-page")) text = b.dataset.copyPage ? new URL(b.dataset.copyPage, location.href).href : location.origin + location.pathname;
    else if (b.dataset.copyText) text = b.dataset.copyText;
    else if (source) text = (source.innerText || source.textContent).trim();
    if (!text) return;
    if (await copyText(text)) {
      b.classList.add("done");
      clearTimeout(b.copyTimer);
      b.copyTimer = setTimeout(() => b.classList.remove("done"), 1600);
      copyFailed(false);
      say(document.body.dataset.copied);
      return;
    }
    b.classList.remove("done");
    copyFailed(true);
    b.dispatchEvent(new Event("copyfail", { bubbles: true }));
    if (source) {
      const range = document.createRange();
      range.selectNodeContents(source);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
    }
  });

  // A colour dot in front of a hex field shows the colour that stands in it.
  for (const dot of $$("[data-swatch]")) {
    const field = $("input", dot.parentNode);
    if (!field) continue;
    const paint = () => {
      const value = "#" + field.value.trim().replace(/^#/, "");
      dot.style.background = /^#[0-9a-f]{6}$/i.test(value) ? value : "";
    };
    field.addEventListener("input", paint);
    paint();
  }

  // OS tabs: macOS or Linux by platform, a click switches.
  const platform = ((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || "").toLowerCase();
  const preferred = /mac|iphone|ipad/.test(platform) ? "mac" : "lin";
  // The choice counts for every command block of the page.
  const groups = $$("[data-ostabs]");
  const pickAll = (os) => {
    for (const w of groups) {
      for (const t of $$('[role="tab"]', w)) t.setAttribute("aria-selected", t.dataset.os === os ? "true" : "false");
      for (const p of $$('[role="tabpanel"]', w)) p.hidden = p.dataset.os !== os;
    }
  };
  for (const w of groups) {
    for (const t of $$('[role="tab"]', w)) t.addEventListener("click", () => pickAll(t.dataset.os));
  }
  pickAll(preferred);
})();
