// The command palette (REQ-840). Ctrl+K (Cmd+K) and "/" open it, a click or the first
// letter typed into the search field of the header too. What is typed asks the
// address in data-palette for the groups of rows (templates/palette.html,
// "palettegroups"): objects by number, pages, repositories, commands and the search
// for the whole text last. Without a text the script puts what the person visited
// last above them, from the browser's own storage. The palette is a combobox over
// a listbox: the focus stays in the field, the row in use is aria-activedescendant,
// arrows move it, Enter follows it, Escape closes. Without this script the field of
// the header is a plain search form.
(() => {
  const root = document.getElementById("pal");
  if (!root || !window.fetch) return;
  const input = document.getElementById("pal-q");
  const list = document.getElementById("pal-list");
  const header = document.getElementById("shell-search");
  if (!input || !list) return;
  document.documentElement.dataset.palette = "1";
  // The field of the header hands over to the palette: it keeps no drop-down of its own.
  if (header) header.removeAttribute("data-suggest");

  const RECENT_MAX = 8;
  const RECENT_SHOWN = 5;
  const storeKey = "gt-recent:" + (root.dataset.user || "");
  let seq = 0;
  let timer = 0;
  let pending = null;
  let active = -1;
  let opener = null;

  const fragment = (html) => {
    const t = document.createElement("template");
    t.innerHTML = html;
    return t.content;
  };
  const isOpen = () => !root.hidden;
  const options = () => Array.from(list.querySelectorAll("li.pal-o"));

  // What was visited last: the address and the title of the page, per person, in the
  // storage of this browser. The page that is open does not list itself.
  // Storage is the browser's, but anything may stand in it: only an address of this
  // interface is followed (no javascript:, no //host, no backslash).
  const safeHref = (h) => typeof h === "string" && h.startsWith("/ui/") && !h.includes("//") && !h.includes("\\");
  const readRecent = () => {
    try {
      const rows = JSON.parse(localStorage.getItem(storeKey) || "[]");
      return Array.isArray(rows) ? rows.filter((r) => r && safeHref(r.href) && typeof r.title === "string") : [];
    } catch (_) { return []; }
  };
  const here = () => location.pathname + location.search;
  const remember = () => {
    const path = location.pathname || "";
    if (!path.startsWith("/ui/") || path === "/ui/search" || path === "/ui/palette" || path === "/ui/new") return;
    const title = (document.title || "").replace(/\s·\sghosttree$/, "").trim();
    const href = here();
    if (!title || href.length > 300) return;
    const rows = readRecent().filter((r) => r.href !== href);
    rows.unshift({ href, title });
    try { localStorage.setItem(storeKey, JSON.stringify(rows.slice(0, RECENT_MAX))); } catch (_) {}
  };
  const recentGroup = () => {
    const rows = readRecent().filter((r) => r.href !== here()).slice(0, RECENT_SHOWN);
    if (!rows.length) return null;
    const ul = document.createElement("ul");
    ul.className = "pal-g";
    ul.setAttribute("role", "group");
    ul.setAttribute("aria-label", root.dataset.recent || "");
    const head = document.createElement("li");
    head.className = "pal-h";
    head.setAttribute("role", "presentation");
    head.setAttribute("aria-hidden", "true");
    head.textContent = root.dataset.recent || "";
    ul.append(head);
    const tpl = root.querySelector("template[data-pal-icon]");
    const icon = tpl && tpl.content.children[0];
    for (const r of rows) {
      const li = document.createElement("li");
      li.className = "pal-o";
      li.setAttribute("role", "option");
      const a = document.createElement("a");
      a.className = "pal-a";
      a.setAttribute("href", r.href);
      a.setAttribute("tabindex", "-1");
      if (icon) {
        const m = document.createElement("span");
        m.className = "pal-m";
        m.append(icon.cloneNode(true));
        a.append(m);
      }
      const t = document.createElement("span");
      t.className = "pal-t";
      t.textContent = r.title;
      a.append(t);
      li.append(a);
      ul.append(li);
    }
    return ul;
  };

  const mark = (at) => {
    const all = options();
    active = all.length ? (at + all.length) % all.length : -1;
    all.forEach((li, i) => li.setAttribute("aria-selected", i === active ? "true" : "false"));
    if (active >= 0) {
      input.setAttribute("aria-activedescendant", all[active].id);
      if (all[active].scrollIntoView) all[active].scrollIntoView({ block: "nearest" });
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  };
  const show = (html, withRecent) => {
    list.textContent = "";
    const recent = withRecent ? recentGroup() : null;
    if (recent) list.append(recent);
    list.append(fragment(html));
    options().forEach((li, i) => { li.id = "pal-o-" + i; });
    mark(options().length ? 0 : -1);
  };

  const ask = () => {
    const mine = ++seq;
    if (pending) pending.abort();
    const text = input.value;
    const u = new URL(root.dataset.palette, location.href);
    u.searchParams.set("q", text);
    if (root.dataset.project) u.searchParams.set("project", root.dataset.project);
    const ctl = window.AbortController ? new AbortController() : null;
    pending = ctl;
    const init = { credentials: "same-origin", headers: { Accept: "text/html" } };
    if (ctl) init.signal = ctl.signal;
    list.setAttribute("aria-busy", "true");
    fetch(u.pathname + u.search, init)
      // A redirect (to the login page) or a whole page is not a list of rows.
      .then((res) => (res.ok && !res.redirected ? res.text() : ""))
      .then((html) => (/<(?:!doctype|html|body)\b/i.test(html) ? "" : html))
      .then((html) => {
        if (mine !== seq) return;
        list.removeAttribute("aria-busy");
        show(html, text.trim() === "");
      })
      .catch((err) => {
        if (mine !== seq || (err && err.name === "AbortError")) return;
        list.removeAttribute("aria-busy");
        show("", text.trim() === "");
      });
  };

  const open = (text) => {
    if (isOpen()) {
      input.focus();
      return;
    }
    opener = document.activeElement;
    root.hidden = false;
    document.body.classList.add("pal-open");
    input.value = text || "";
    input.focus();
    show("", input.value.trim() === "");
    ask();
  };
  const close = () => {
    if (!isOpen()) return;
    seq++;
    if (pending) pending.abort();
    pending = null;
    clearTimeout(timer);
    root.hidden = true;
    document.body.classList.remove("pal-open");
    // The focus goes back to where it was, except to the field of the header, which
    // would open the palette again.
    const back = opener;
    opener = null;
    if (back && back !== header && back !== document.body && back.focus) back.focus();
  };

  const follow = () => {
    const li = options()[active];
    const link = li && li.querySelector("a");
    if (link) {
      link.click();
    } else if (input.value.trim()) {
      location.href = "/ui/search?q=" + encodeURIComponent(input.value.trim());
    }
  };

  input.addEventListener("input", () => {
    clearTimeout(timer);
    timer = setTimeout(ask, 90);
  });
  input.addEventListener("keydown", (event) => {
    // Enter that confirms a composition (an input method) is not ours.
    if (event.isComposing || event.keyCode === 229) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      mark(active < 0 ? (event.key === "ArrowDown" ? 0 : -1) : active + (event.key === "ArrowDown" ? 1 : -1));
    } else if (event.key === "Enter" && !event.altKey) {
      event.preventDefault();
      follow();
    }
  });
  root.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      event.preventDefault();
      close();
    } else if (event.key === "Tab") {
      // The palette holds the focus: the field and the close button are all there is.
      const x = root.querySelector("button[data-pal-close]");
      event.preventDefault();
      (document.activeElement === input && x ? x : input).focus();
    }
  });
  // The field keeps the focus while a row is pressed; a row under the pointer is the one in use.
  list.addEventListener("mousedown", (event) => event.preventDefault());
  list.addEventListener("mousemove", (event) => {
    const li = event.target instanceof Element ? event.target.closest("li.pal-o") : null;
    const at = li ? options().indexOf(li) : -1;
    if (at >= 0 && at !== active) mark(at);
  });
  for (const x of root.querySelectorAll("[data-pal-close]")) x.addEventListener("click", close);

  // Ctrl+K belongs to the palette unless the page's own editor took it (the link of a
  // composer): that one has already prevented the default. "/" is typing in a field.
  document.addEventListener("keydown", (event) => {
    if (event.defaultPrevented || event.isComposing || event.altKey) return;
    if ((event.ctrlKey || event.metaKey) && !event.shiftKey && (event.key || "").toLowerCase() === "k") {
      event.preventDefault();
      if (isOpen()) close(); else open("");
      return;
    }
    if (event.key !== "/" || event.ctrlKey || event.metaKey || isOpen()) return;
    const target = event.target;
    if (target instanceof Element && target.closest("input, textarea, select, [contenteditable]")) return;
    event.preventDefault();
    open("");
  });
  if (header) {
    header.addEventListener("click", () => open(header.value));
    header.addEventListener("input", () => {
      const text = header.value;
      header.value = "";
      open(text);
    });
  }
  // Signing out forgets what was visited.
  for (const form of document.querySelectorAll("form")) {
    if ((form.getAttribute("action") || "") !== "/ui/logout") continue;
    form.addEventListener("submit", () => {
      try { localStorage.removeItem(storeKey); } catch (_) {}
    });
  }
  remember();
})();
