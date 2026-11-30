/* Feed reader client — vanilla JS, no build step. */
(() => {
  "use strict";

  // ------------------------------------------------------------------ utils
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => Array.from(el.querySelectorAll(s));
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const num = (v, def = 0) => (Number.isFinite(v) ? v : def);
  const icon = (name, cls = "") => `<svg class="${cls}"><use href="#i-${name}"/></svg>`;
  const html = (s) => { const t = document.createElement("template"); t.innerHTML = s.trim(); return t.content.firstElementChild; };
  const debounce = (fn, ms) => { let t; return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); }; };
  const isNarrow = () => matchMedia("(max-width: 1020px)").matches;
  const isMobile = () => matchMedia("(max-width: 760px)").matches;

  // GETs the app can answer from the device when the server can't be reached.
  const OFFLINE_GET = /^\/api\/(bootstrap$|items(\?|\/\d+$))/;
  async function api(method, path, body) {
    const opt = { method, headers: { "X-Requested-With": "feedreader" }, credentials: "same-origin" };
    if (body instanceof FormData) opt.body = body;
    else if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
    const local = method === "GET" && OFFLINE_GET.test(path) && OFF.enabled();
    let res;
    try {
      if (!navigator.onLine && local) throw new TypeError("offline");
      // With articles saved on the device, don't sit on a hopeless connection.
      let timer;
      if (local) { const ac = new AbortController(); opt.signal = ac.signal; timer = setTimeout(() => ac.abort(), 8000); }
      try { res = await fetch(path, opt); } finally { clearTimeout(timer); }
    } catch (e) {
      const alt = method === "GET" ? (local ? await OFF.get(path) : null) : await OFF.queue(method, path, body);
      if (alt) { setOffline(true); return alt; }
      setOffline(!navigator.onLine || S.offline);
      throw new Error(method === "GET" && local ? "You're offline, and this article isn't saved on this device." : navigator.onLine ? "Can't reach the server. Check your connection." : "You're offline.");
    }
    if (res.status === 401) { location.href = "/login"; throw new Error("signed out"); }
    setOffline(false);
    let data = null;
    try { data = await res.json(); } catch (e) { /* empty */ }
    if (!res.ok) throw new Error((data && data.error) || `Request failed (${res.status})`);
    if (method === "GET" && local) OFF.remember(path, data);
    return data;
  }

  // ------------------------------------------------------------------ offline
  // Articles are kept on the device (IndexedDB) so the installed app works
  // without a connection: Read later, recent starred and the newest unread,
  // with full text. Actions taken offline are queued and replayed later.
  const OFF = (() => {
    let dbp = null, syncing = false;
    const ls = (k, d) => { try { const v = localStorage.getItem(k); return v === null ? d : v; } catch (e) { return d; } };
    const lsSet = (k, v) => { try { v === null ? localStorage.removeItem(k) : localStorage.setItem(k, v); } catch (e) { /* ignore */ } };
    const limit = () => +ls("offline-limit", "150");
    const images = () => ls("offline-images", "1") === "1";
    const enabled = () => typeof indexedDB !== "undefined" && limit() > 0;
    const done = (r) => new Promise((res, rej) => { r.onsuccess = () => res(r.result); r.onerror = () => rej(r.error); });
    const finished = (t) => new Promise((res, rej) => { t.oncomplete = res; t.onerror = () => rej(t.error); t.onabort = () => rej(t.error); });
    function db() {
      return dbp || (dbp = new Promise((res, rej) => {
        const r = indexedDB.open("feeds-offline", 1);
        r.onupgradeneeded = () => { const d = r.result; d.createObjectStore("items", { keyPath: "id" }); d.createObjectStore("kv"); d.createObjectStore("outbox", { autoIncrement: true }); };
        r.onsuccess = () => res(r.result); r.onerror = () => { dbp = null; rej(r.error); };
      }));
    }
    const store = async (name, mode = "readonly") => (await db()).transaction(name, mode).objectStore(name);
    const get = async (name, key) => done((await store(name)).get(key));
    const put = async (name, val, key) => done((await store(name, "readwrite")).put(val, key));
    const all = async (name) => done((await store(name)).getAll());
    async function entries(name) {
      const out = []; const c = (await store(name)).openCursor();
      return new Promise((res, rej) => { c.onsuccess = () => { const cur = c.result; if (!cur) return res(out); out.push([cur.key, cur.value]); cur.continue(); }; c.onerror = () => rej(c.error); });
    }

    // ---- answering GETs from the device
    function descendants(fid) {
      const ids = new Set([fid]); let grew = true;
      while (grew) { grew = false; for (const f of S.folders) if (f.parent_id && ids.has(f.parent_id) && !ids.has(f.id)) { ids.add(f.id); grew = true; } }
      return ids;
    }
    async function list(params) {
      const p = new URLSearchParams(params);
      const view = p.get("view"), feed = +p.get("feed"), folder = +p.get("folder"), q = (p.get("q") || "").toLowerCase();
      const oldest = p.get("oldest") === "1", lim = +p.get("limit") || 40;
      const before = +p.get("before"), beforeId = +p.get("before_id");
      const folders = folder ? descendants(folder) : null;
      const feedFolder = new Map(S.feeds.map((f) => [f.id, f.folder_id]));
      const day = Date.now() / 1000 - 86400;
      const special = ["starred", "later", "archive"].includes(view);
      let items = (await all("items")).filter((it) => {
        if (view === "starred" && !it.starred) return false;
        if (view === "later" && !it.later) return false;
        if (view === "archive" && !it.archived) return false;
        if (view === "unread" && it.read) return false;
        if (view === "today" && it.published_at < day) return false;
        if (!q && !special && it.archived) return false;
        if (p.get("unread") === "1" && !special && it.read) return false;
        if (feed && it.feed_id !== feed) return false;
        if (folders && !folders.has(feedFolder.get(it.feed_id))) return false;
        if (q && !`${it.title} ${it.summary} ${it.feed_title} ${it.author}`.toLowerCase().includes(q)) return false;
        return true;
      });
      const dir = oldest ? 1 : -1;
      items.sort((a, b) => dir * (a.published_at - b.published_at || a.id - b.id));
      if (before) items = items.filter((it) => oldest ? (it.published_at > before || (it.published_at === before && it.id > beforeId)) : (it.published_at < before || (it.published_at === before && it.id < beforeId)));
      return { items: items.slice(0, lim), more: items.length > lim, _offline: true };
    }
    async function getLocal(path) {
      try {
        if (path === "/api/bootstrap") {
          const b = await get("kv", "boot"); if (!b) return null;
          // Keep counts that were adjusted by offline actions.
          return S.user ? { ...b, counts: S.counts, feeds: S.feeds, folders: S.folders } : b;
        }
        const m = path.match(/^\/api\/items\/(\d+)$/);
        if (m) { const it = await get("items", +m[1]); return it ? { ...it, _offline: true } : null; }
        if (path.startsWith("/api/items?")) return await list(path.slice(11));
      } catch (e) { /* storage unavailable */ }
      return null;
    }
    async function remember(path, data) {
      try {
        if (path === "/api/bootstrap") {
          const prev = await get("kv", "user");
          if (prev && prev !== data.user.id) await wipe();
          await put("kv", data.user.id, "user");
          await put("kv", data, "boot");
        } else if (/^\/api\/items\/\d+$/.test(path) && data && data.id) {
          await put("items", data);
        }
      } catch (e) { /* ignore */ }
    }

    // ---- queueing actions taken offline
    const ACTIONS = [
      [/^\/api\/items\/read$/, (b) => b.ids.map((id) => [id, { read: b.read }])],
      [/^\/api\/items\/(\d+)\/read$/, (b, m) => [[+m[1], { read: b.read }]]],
      [/^\/api\/items\/(\d+)\/star$/, (b, m) => [[+m[1], { starred: b.starred }]]],
      [/^\/api\/items\/(\d+)\/later$/, (b, m) => [[+m[1], b.later ? { later: true, archived: false } : { later: false }]]],
      [/^\/api\/items\/(\d+)\/archive$/, (b, m) => [[+m[1], b.archived ? { archived: true, read: true, later: false } : { archived: false }]]],
      [/^\/api\/items\/(\d+)\/restore$/, (b, m) => [[+m[1], { read: b.read, starred: b.starred, later: b.later, archived: b.archived }]]],
      [/^\/api\/prefs$/, () => []],
    ];
    async function queue(method, path, body) {
      if (!enabled() || body instanceof FormData || (method !== "POST" && method !== "PUT")) return null;
      let patches = null;
      for (const [re, fn] of ACTIONS) { const m = path.match(re); if (m) { patches = fn(body || {}, m); break; } }
      if (!patches) return null;
      try {
        await put("outbox", { method, path, body });
        const counts = { ...S.counts };
        const t = (await db()).transaction("items", "readwrite"); const st = t.objectStore("items");
        for (const [id, patch] of patches) {
          const it = await done(st.get(id)); if (!it) continue;
          for (const [k, key] of [["read", "unread"], ["starred", "starred"], ["later", "later"], ["archived", "archived"]]) {
            if (!(k in patch) || !!patch[k] === !!it[k]) continue;
            const on = k === "read" ? !patch[k] : !!patch[k];
            counts[key] = Math.max(0, (counts[key] || 0) + (on ? 1 : -1));
          }
          st.put({ ...it, ...patch });
        }
        await finished(t);
        return { ok: true, counts, _queued: true };
      } catch (e) { return null; }
    }
    async function flush() {
      let sent = 0;
      for (const [key, op] of await entries("outbox")) {
        let res;
        try {
          res = await fetch(op.path, { method: op.method, credentials: "same-origin", headers: { "X-Requested-With": "feedreader", "Content-Type": "application/json" }, body: JSON.stringify(op.body) });
        } catch (e) { return sent; }
        if (res.status === 401 || res.status >= 500) return sent; // try again later
        (await store("outbox", "readwrite")).delete(key); // done, or rejected for good (e.g. the article was deleted)
        sent++;
      }
      return sent;
    }

    // ---- downloading articles
    async function sync() {
      if (!enabled() || syncing || !navigator.onLine) return;
      syncing = true;
      try {
        await flush();
        const mine = await all("items");
        const have = mine.map((it) => [it.id, it.full_content ? 1 : 0]);
        const res = await fetch("/api/offline", { method: "POST", credentials: "same-origin", headers: { "X-Requested-With": "feedreader", "Content-Type": "application/json" }, body: JSON.stringify({ limit: limit(), have }) });
        if (!res.ok) return;
        const d = await res.json();
        const old = new Map(mine.map((it) => [it.id, it]));
        const keep = new Set(d.items.map((x) => x.id));
        const saved = [];
        const t = (await db()).transaction("items", "readwrite"); const st = t.objectStore("items");
        for (const id of old.keys()) if (!keep.has(id)) st.delete(id);
        for (const x of d.items) {
          let it = x;
          if (x.slim) { const o = old.get(x.id); if (!o) continue; it = { ...o, read: x.read, starred: x.starred, later: x.later, archived: x.archived }; }
          st.put(it); saved.push(it);
        }
        await finished(t);
        lsSet("offline-synced", String(Date.now()));
        if (navigator.storage && navigator.storage.persist) navigator.storage.persist().catch(() => {});
        if (images()) cacheImages(saved);
        // Papers with formulas need KaTeX (script, styles, fonts) to read offline.
        if (navigator.serviceWorker && navigator.serviceWorker.controller &&
          saved.some((it) => parseMeta(it.meta).type === "paper" || (it.full_content || "").includes("<math")))
          navigator.serviceWorker.controller.postMessage({ type: "cache-katex" });
      } catch (e) { /* try again next time */ } finally { syncing = false; }
    }
    function cacheImages(items) {
      if (!navigator.serviceWorker || !navigator.serviceWorker.controller) return;
      const urls = new Set();
      // Pictures for what you're most likely to read: saved, starred, newest unread.
      const pick = items.filter((it) => it.later || it.starred).concat(items.filter((it) => !it.read && !it.later && !it.starred).sort((a, b) => b.published_at - a.published_at).slice(0, 60));
      for (const it of pick) {
        if (it.image_url) urls.add(it.image_url);
        for (const m of (it.full_content || it.content || "").matchAll(/<img[^>]+?src="([^"]+)"/g)) urls.add(m[1].replace(/&amp;/g, "&"));
      }
      for (const f of S.feeds) if (f.icon_url) urls.add(f.icon_url);
      navigator.serviceWorker.controller.postMessage({ type: "cache-images", urls: [...urls].filter((u) => /^https?:/.test(u)) });
    }
    async function wipe() {
      try {
        const t = (await db()).transaction(["items", "kv", "outbox"], "readwrite");
        ["items", "kv", "outbox"].forEach((n) => t.objectStore(n).clear());
        await finished(t);
      } catch (e) { /* ignore */ }
      lsSet("offline-synced", null);
      if (navigator.serviceWorker && navigator.serviceWorker.controller) navigator.serviceWorker.controller.postMessage({ type: "clear" });
    }
    async function status() {
      let count = 0, queued = 0, bytes = 0;
      try { count = await done((await store("items")).count()); queued = await done((await store("outbox")).count()); } catch (e) { /* ignore */ }
      try { bytes = (await navigator.storage.estimate()).usage || 0; } catch (e) { /* ignore */ }
      return { count, queued, bytes, synced: +ls("offline-synced", "0") };
    }
    return { enabled, limit, images, get: getLocal, remember, queue, flush, sync, wipe, status,
      setLimit: (n) => lsSet("offline-limit", String(n)), setImages: (v) => lsSet("offline-images", v ? "1" : "0"),
      clearItems: async () => { try { (await store("items", "readwrite")).clear(); } catch (e) { /* ignore */ } lsSet("offline-synced", null); } };
  })();

  function setOffline(v) {
    if (S.offline === v) return;
    S.offline = v;
    document.body.classList.toggle("is-offline", v);
    const sub = $("#listSub"); if (sub && S.user) sub.textContent = viewSub();
  }
  async function backOnline() {
    if (!navigator.onLine) return;
    const sent = await OFF.flush();
    try { await refreshCounts(); } catch (e) { return; }
    if (S.listOffline) loadItems();
    if (sent) toast(`Back online · synced ${sent} change${sent === 1 ? "" : "s"}`);
    OFF.sync();
  }

  // Formulas: see math.js (shared with the public share page).
  const MATH = window.FRMath;

  function ago(ts) {
    const d = Date.now() / 1000 - ts;
    if (d < 60) return "now";
    if (d < 3600) return Math.floor(d / 60) + "m";
    if (d < 86400) return Math.floor(d / 3600) + "h";
    if (d < 86400 * 7) return Math.floor(d / 86400) + "d";
    const dt = new Date(ts * 1000);
    const sameYear = dt.getFullYear() === new Date().getFullYear();
    return dt.toLocaleDateString(undefined, sameYear ? { month: "short", day: "numeric" } : { year: "numeric", month: "short", day: "numeric" });
  }
  const fullDate = (ts) => new Date(ts * 1000).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  const host = (u) => { try { return new URL(u).hostname.replace(/^www\./, ""); } catch (e) { return ""; } };
  const parseMeta = (m) => { try { return typeof m === "string" ? JSON.parse(m || "{}") : (m || {}); } catch (e) { return {}; } };

  // ------------------------------------------------------------------ state
  const S = {
    user: null, prefs: {}, folders: [], feeds: [], counts: {},
    view: { type: "smart", id: "all" }, q: "", unreadOnly: false,
    items: [], more: false, loading: false, selectedId: null, current: null,
    mode: "feed", // feed | full
    layout: "list",
    pendingRead: new Set(),
    offline: false, listOffline: false,
  };
  const feedById = (id) => S.feeds.find((f) => f.id === id);
  const folderById = (id) => S.folders.find((f) => f.id === id);
  const feedTitle = (f) => (f && (f.custom_title || f.title || f.url)) || "";

  // ------------------------------------------------------------------ toasts
  function toast(msg, opts = {}) {
    const el = html(`<div class="toast ${opts.error ? "error" : ""}"><span>${esc(msg)}</span></div>`);
    if (opts.action) {
      const b = html(`<button>${esc(opts.action)}</button>`);
      b.onclick = () => { opts.onAction(); el.remove(); };
      el.appendChild(b);
    }
    $("#toasts").appendChild(el);
    setTimeout(() => el.remove(), opts.ms || (opts.action ? 6000 : 3200));
  }
  const fail = (e) => toast(e.message || String(e), { error: true, ms: 5000 });

  // ------------------------------------------------------------------ theme
  const THEMES = ["system", "light", "dark", "oled"];
  function applyTheme(pref) {
    const resolved = pref === "system" ? (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light") : pref;
    document.documentElement.dataset.theme = resolved;
    document.documentElement.dataset.themePref = pref;
    try { localStorage.setItem("theme", pref); } catch (e) { /* ignore */ }
  }
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => { if (S.prefs.theme === "system") applyTheme("system"); });
  async function savePrefs(patch) {
    Object.assign(S.prefs, patch);
    try { await api("PUT", "/api/prefs", S.prefs); } catch (e) { fail(e); }
  }
  function cycleTheme() {
    const next = THEMES[(THEMES.indexOf(S.prefs.theme || "system") + 1) % THEMES.length];
    applyTheme(next);
    savePrefs({ theme: next });
    toast("Theme: " + ({ system: "System", light: "Light", dark: "Dark", oled: "OLED black" })[next]);
  }

  // ------------------------------------------------------------------ popover
  const pop = $("#popover");
  function closePopover() { pop.hidden = true; pop.innerHTML = ""; }
  function openPopover(anchor, items) {
    pop.innerHTML = "";
    for (const it of items) {
      if (it === "-") { pop.appendChild(document.createElement("hr")); continue; }
      if (it.header) { pop.appendChild(html(`<div class="mh">${esc(it.header)}</div>`)); continue; }
      const b = html(`<button class="mi ${it.danger ? "danger" : ""} ${it.checked ? "checked" : ""}">${it.icon ? icon(it.icon) : ""}<span>${esc(it.label)}</span>${it.kbd ? `<kbd class="kbd">${esc(it.kbd)}</kbd>` : ""}</button>`);
      b.onclick = (e) => { e.stopPropagation(); closePopover(); it.run(); };
      pop.appendChild(b);
    }
    pop.hidden = false;
    const r = anchor.getBoundingClientRect();
    const pw = pop.offsetWidth, ph = pop.offsetHeight;
    let left = Math.min(r.left, innerWidth - pw - 8);
    let top = r.bottom + 6;
    if (top + ph > innerHeight - 8) top = Math.max(8, r.top - ph - 6);
    pop.style.left = Math.max(8, left) + "px";
    pop.style.top = top + "px";
  }
  document.addEventListener("click", (e) => { if (!pop.hidden && !pop.contains(e.target)) closePopover(); });

  // ------------------------------------------------------------------ modal
  function modal({ title, body, actions = [], tabs = null, onClose, wide = false }) {
    const root = $("#modalRoot");
    const bd = html(`<div class="modal-backdrop"><div class="modal" role="dialog" aria-modal="true" ${wide ? 'style="width:min(720px,100%)"' : ""}>
      <div class="modal-head"><h2>${esc(title)}</h2><button class="icon-btn" data-close>${icon("x")}</button></div>
      <div class="modal-tabs"></div><div class="modal-body"></div><div class="modal-foot"></div></div></div>`);
    const m = { el: bd, body: $(".modal-body", bd), foot: $(".modal-foot", bd) };
    let closed = false;
    // fromHistory: the back button closed it (its history entry is already gone).
    m.close = (fromHistory) => {
      if (closed) return; closed = true;
      bd.remove(); document.removeEventListener("keydown", onKey, true);
      if (fromHistory !== true) dropOverlay(ov);
      onClose && onClose();
    };
    const ov = pushOverlay(() => m.close(true));
    const onKey = (e) => { if (e.key === "Escape") { e.stopPropagation(); m.close(); } };
    document.addEventListener("keydown", onKey, true);
    bd.addEventListener("mousedown", (e) => { if (e.target === bd) m.close(); });
    $("[data-close]", bd).onclick = () => m.close();
    if (typeof body === "string") m.body.innerHTML = body; else if (body) m.body.appendChild(body);
    m.setActions = (acts) => {
      m.foot.innerHTML = "";
      m.foot.hidden = !acts.length;
      for (const a of acts) {
        if (a === "spacer") { m.foot.appendChild(html('<span class="grow"></span>')); continue; }
        const b = html(`<button class="btn ${a.primary ? "primary" : ""} ${a.danger ? "danger" : ""} ${a.ghost ? "ghost" : ""}">${a.icon ? icon(a.icon) : ""}${esc(a.label)}</button>`);
        b.onclick = async () => {
          if (b.disabled) return;
          b.disabled = true;
          const prev = b.innerHTML;
          if (a.busy !== false) b.innerHTML = `<span class="spinner"></span>${esc(a.label)}`;
          try { const r = await a.run(m); if (r !== false && a.close !== false) m.close(); }
          catch (e) { fail(e); }
          finally { b.disabled = false; b.innerHTML = prev; }
        };
        m.foot.appendChild(b);
      }
    };
    m.setActions(actions);
    if (tabs) {
      const tb = html('<div class="tabs" role="tablist"></div>');
      tabs.items.forEach((t, i) => {
        const b = html(`<button role="tab">${t.icon ? icon(t.icon) : ""}${esc(t.label)}</button>`);
        b.onclick = () => { $$("button", tb).forEach((x) => x.classList.remove("on")); b.classList.add("on"); b.scrollIntoView({ block: "nearest", inline: "nearest", behavior: "smooth" }); tabs.onSelect(t.id, m); };
        if (i === (tabs.initial || 0)) b.classList.add("on");
        tb.appendChild(b);
      });
      $(".modal-tabs", bd).appendChild(tb);
    }
    root.appendChild(bd);
    const tbEl = $(".tabs", bd);
    if (tbEl) {
      const edge = () => tbEl.classList.toggle("more", tbEl.scrollLeft + tbEl.clientWidth < tbEl.scrollWidth - 4);
      tbEl.addEventListener("scroll", edge, { passive: true });
      $(".on", tbEl)?.scrollIntoView({ block: "nearest", inline: "nearest" });
      edge();
    }
    setTimeout(() => { const f = $("input:not([type=hidden]):not([type=checkbox]), select, textarea", m.body); f && f.focus(); }, 30);
    return m;
  }

  function confirmDialog(title, text, { ok = "Confirm", danger = false, extra } = {}) {
    return new Promise((resolve) => {
      let done = false;
      const actions = [{ label: "Cancel", ghost: true, busy: false, run: () => { done = true; resolve(false); } }];
      if (extra) actions.push({ label: extra.label, busy: false, run: () => { done = true; resolve(extra.value); } });
      actions.push({ label: ok, primary: !danger, danger, busy: false, run: () => { done = true; resolve(true); } });
      modal({ title, body: `<p class="muted" style="margin:0">${text}</p>`, actions, onClose: () => { if (!done) resolve(false); } });
    });
  }

  // ------------------------------------------------------------------ history
  // In-app navigation goes through the browser history so the phone's back
  // button closes the open article, menu or dialog instead of leaving the app.
  // History writes are queued because history.back() is asynchronous.
  let histQ = Promise.resolve(), ignorePops = 0;
  const overlays = [];
  function hist(fn) { histQ = histQ.then(fn, fn); return histQ; }
  function backAndWait(silent) {
    return new Promise((res) => {
      if (silent) ignorePops++;
      const done = () => { clearTimeout(t); removeEventListener("popstate", done); res(); };
      const t = setTimeout(() => { removeEventListener("popstate", done); if (silent && ignorePops > 0) ignorePops--; res(); }, 700);
      addEventListener("popstate", done);
      history.back();
    });
  }
  function pushOverlay(close) {
    const o = { close };
    overlays.push(o);
    hist(() => history.pushState({ ...(history.state || {}), overlay: true }, "", location.href));
    return o;
  }
  // The UI closed an overlay itself: drop its history entry too.
  function dropOverlay(o) {
    const i = overlays.indexOf(o);
    if (i < 0) return;
    overlays.splice(i, 1);
    hist(() => (history.state && history.state.overlay ? backAndWait(true) : null));
  }
  function onPopState() {
    if (ignorePops > 0) { ignorePops--; return; }
    if (overlays.length) { overlays.pop().close(); return; }
    routeFromURL();
  }
  const viewKey = () => JSON.stringify([S.view.type, String(S.view.id), S.q]);
  function routeFromURL() {
    closePopover();
    const before = viewKey();
    const item = readURL();
    if (viewKey() !== before) {
      renderNav(); loadItems();
      $("#searchbar").hidden = !S.q; $("#searchInput").value = S.q;
    }
    if (item) {
      if (!S.current || S.current.id !== item || $("#reader").classList.contains("empty")) select(item, { push: false });
      else { S.selectedId = item; if (isNarrow()) showPane("reader"); }
    } else {
      S.selectedId = null;
      $$(".item.selected").forEach((x) => x.classList.remove("selected"));
      if (isNarrow()) showPane("list");
    }
  }
  // Leave the article (back arrow, swipe from the edge, Esc on phones).
  function closeReader() {
    hist(() => {
      if (history.state && history.state.item) return backAndWait(false);
      S.selectedId = null; showPane("list");
      const p = new URLSearchParams(location.search); p.delete("item");
      history.replaceState({}, "", location.pathname + (p.toString() ? "?" + p : ""));
    });
  }

  // ------------------------------------------------------------------ data
  async function bootstrap() {
    const d = await api("GET", "/api/bootstrap");
    S.user = d.user; S.prefs = d.prefs; S.folders = d.folders; S.feeds = d.feeds; S.counts = d.counts;
    document.documentElement.dataset.accent = S.prefs.accent || "orange";
    return d;
  }

  function folderTree() {
    const byParent = new Map();
    for (const f of S.folders) {
      const k = f.parent_id || 0;
      if (!byParent.has(k)) byParent.set(k, []);
      byParent.get(k).push(f);
    }
    const feedsBy = new Map();
    for (const f of S.feeds) {
      if (f.kind === "saved") continue;
      const k = f.folder_id || 0;
      if (!feedsBy.has(k)) feedsBy.set(k, []);
      feedsBy.get(k).push(f);
    }
    const unreadOf = (fid) => {
      let n = (feedsBy.get(fid) || []).reduce((a, f) => a + f.unread, 0);
      for (const c of byParent.get(fid) || []) n += unreadOf(c.id);
      return n;
    };
    return { byParent, feedsBy, unreadOf };
  }

  function folderPath(id) {
    const parts = [];
    let f = folderById(id);
    while (f) { parts.unshift(f.name); f = f.parent_id ? folderById(f.parent_id) : null; }
    return parts.join(" / ");
  }

  function folderOptions(selected, exclude) {
    const { byParent } = folderTree();
    let out = `<option value="0">— No folder —</option>`;
    const walk = (pid, depth) => {
      for (const f of byParent.get(pid) || []) {
        if (exclude && (f.id === exclude)) continue;
        out += `<option value="${f.id}" ${f.id === selected ? "selected" : ""}>${"   ".repeat(depth)}${esc(f.name)}</option>`;
        walk(f.id, depth + 1);
      }
    };
    walk(0, 0);
    return out;
  }

  // ------------------------------------------------------------------ sidebar
  const KIND_ICON = { github: "github", hackernews: "hn", apache: "mailing", arxiv: "flask", saved: "bookmark", rss: "rss" };
  function feedIcon(f) {
    if (f.icon_url) return `<img src="${esc(f.icon_url)}" alt="" loading="lazy" onerror="this.replaceWith(Object.assign(document.createElementNS('http://www.w3.org/2000/svg','svg'),{innerHTML:'<use href=&quot;#i-${KIND_ICON[f.kind] || "rss"}&quot;/>'}))">`;
    return icon(KIND_ICON[f.kind] || "rss");
  }

  function isActive(type, id) { return S.view.type === type && String(S.view.id) === String(id); }

  function renderNav() {
    const nav = $("#nav");
    const c = S.counts || {};
    const smart = [
      ["all", "All articles", "inbox", c.unread],
      ["today", "Today", "sun", c.today],
      ["starred", "Starred", "star", c.starred],
      ["later", "Read later", "bookmark", c.later],
      ["notes", "Notes", "highlighter", c.notes],
      ["archive", "Archive", "archive", 0],
    ];
    let out = `<div class="nav-smart">`;
    for (const [id, name, ic, n] of smart) {
      out += `<a class="nav-item ${isActive("smart", id) ? "active" : ""} ${n && id === "all" ? "has-unread" : ""}" data-nav="smart:${id}" href="?view=${id}">
        <span class="ico">${icon(ic)}</span><span class="name">${name}</span><span class="count">${n || ""}</span></a>`;
    }
    out += `</div>`;
    const { byParent, feedsBy, unreadOf } = folderTree();
    const feedRow = (f) => `<a class="nav-item feed ${isActive("feed", f.id) ? "active" : ""} ${f.unread ? "has-unread" : ""} ${f.paused ? "paused" : ""}" draggable="true" data-nav="feed:${f.id}" data-feed="${f.id}" href="?feed=${f.id}" title="${esc(feedTitle(f))}${f.last_error ? "\n⚠ " + esc(f.last_error) : ""}">
        <span class="ico">${feedIcon(f)}</span><span class="name">${esc(feedTitle(f))}</span>
        ${f.last_error ? `<span class="err">${icon("alert")}</span>` : ""}
        <span class="count">${f.unread || ""}</span>
        <button class="icon-btn more" data-feed-menu="${f.id}" aria-label="Feed options">${icon("more")}</button></a>`;
    const folderBlock = (fo) => {
      const n = unreadOf(fo.id);
      let s = `<div class="folder ${fo.collapsed ? "" : "open"}" data-folder-wrap="${fo.id}">
        <a class="nav-item folder-row ${isActive("folder", fo.id) ? "active" : ""} ${n ? "has-unread" : ""}" draggable="true" data-nav="folder:${fo.id}" data-folder="${fo.id}" href="?folder=${fo.id}">
          <span class="caret" data-toggle="${fo.id}">${icon("chevron")}</span>
          <span class="ico">${icon(fo.collapsed ? "folder" : "folder-open")}</span><span class="name">${esc(fo.name)}</span>
          <span class="count">${n || ""}</span>
          <button class="icon-btn more" data-folder-menu="${fo.id}" aria-label="Folder options">${icon("more")}</button></a>
        <div class="children">`;
      for (const sub of byParent.get(fo.id) || []) s += folderBlock(sub);
      for (const f of feedsBy.get(fo.id) || []) s += feedRow(f);
      s += `</div></div>`;
      return s;
    };
    out += `<div class="nav-section"><div class="nav-label"><span>Subscriptions</span></div>`;
    const tops = byParent.get(0) || [];
    const loose = feedsBy.get(0) || [];
    if (!tops.length && !loose.length) {
      out += `<div class="nav-empty">No subscriptions yet.<br>Click <b>Add</b> to follow a website, Substack, GitHub repo, Hacker News, a mailing list or arXiv.</div>`;
    }
    for (const fo of tops) out += folderBlock(fo);
    for (const f of loose) out += feedRow(f);
    out += `<div class="drop-root" data-drop-root>Drop here to move to top level</div></div>`;
    nav.innerHTML = out;
    document.title = (c.unread ? `(${c.unread}) ` : "") + ($(".brand span:last-child")?.textContent || "Feeds");
  }

  function bindNav() {
    const nav = $("#nav");
    nav.addEventListener("click", (e) => {
      const tog = e.target.closest("[data-toggle]");
      if (tog) { e.preventDefault(); e.stopPropagation(); toggleFolder(+tog.dataset.toggle); return; }
      const fm = e.target.closest("[data-feed-menu]");
      if (fm) { e.preventDefault(); e.stopPropagation(); feedMenu(fm, +fm.dataset.feedMenu); return; }
      const dm = e.target.closest("[data-folder-menu]");
      if (dm) { e.preventDefault(); e.stopPropagation(); folderMenu(dm, +dm.dataset.folderMenu); return; }
      const a = e.target.closest("[data-nav]");
      if (a) {
        if (e.metaKey || e.ctrlKey) return;
        e.preventDefault();
        const [type, id] = a.dataset.nav.split(":");
        closeSidebar();
        setView({ type, id: type === "smart" ? id : +id });
      }
    });
    nav.addEventListener("contextmenu", (e) => {
      const f = e.target.closest("[data-feed]"), d = e.target.closest("[data-folder]");
      if (f) { e.preventDefault(); feedMenu(f, +f.dataset.feed); }
      else if (d) { e.preventDefault(); folderMenu(d, +d.dataset.folder); }
    });
    // drag & drop organisation
    let drag = null;
    nav.addEventListener("dragstart", (e) => {
      const f = e.target.closest("[data-feed]"), d = e.target.closest("[data-folder]");
      if (f) drag = { type: "feed", id: +f.dataset.feed };
      else if (d) drag = { type: "folder", id: +d.dataset.folder };
      else return;
      e.dataTransfer.effectAllowed = "move";
      e.dataTransfer.setData("text/plain", drag.type + ":" + drag.id);
      document.body.classList.add("dragging");
    });
    nav.addEventListener("dragend", () => { drag = null; document.body.classList.remove("dragging"); $$(".drop-target", nav).forEach((x) => x.classList.remove("drop-target")); });
    nav.addEventListener("dragover", (e) => {
      if (!drag) return;
      const t = e.target.closest("[data-folder], [data-drop-root]");
      $$(".drop-target", nav).forEach((x) => x !== t && x.classList.remove("drop-target"));
      if (!t || (drag.type === "folder" && t.dataset.folder && +t.dataset.folder === drag.id)) return;
      e.preventDefault();
      t.classList.add("drop-target");
    });
    nav.addEventListener("drop", async (e) => {
      if (!drag) return;
      const t = e.target.closest("[data-folder], [data-drop-root]");
      if (!t) return;
      e.preventDefault();
      const target = t.dataset.folder ? +t.dataset.folder : 0;
      const d = drag; drag = null;
      try {
        if (d.type === "feed") await moveFeed(d.id, target);
        else if (d.id !== target) await moveFolder(d.id, target);
      } catch (err) { fail(err); }
    });
  }

  async function moveFeed(id, folderId) {
    await api("PATCH", `/api/feeds/${id}`, { folder_id: folderId || null });
    const f = feedById(id); if (f) f.folder_id = folderId || null;
    renderNav();
    toast(`Moved to ${folderId ? folderPath(folderId) : "top level"}`);
  }
  async function moveFolder(id, parentId) {
    await api("PATCH", `/api/folders/${id}`, { parent_id: parentId || null });
    const f = folderById(id); if (f) f.parent_id = parentId || null;
    renderNav();
    toast(`Moved to ${parentId ? folderPath(parentId) : "top level"}`);
  }
  function toggleFolder(id) {
    const f = folderById(id); if (!f) return;
    f.collapsed = !f.collapsed;
    renderNav();
    api("PATCH", `/api/folders/${id}`, { collapsed: f.collapsed }).catch(fail);
  }

  let sbOverlay = null;
  function openSidebar() {
    $("#app").classList.add("sb-open");
    if (isNarrow() && !sbOverlay) sbOverlay = pushOverlay(() => { sbOverlay = null; $("#app").classList.remove("sb-open"); });
  }
  function closeSidebar() {
    $("#app").classList.remove("sb-open");
    if (sbOverlay) { const o = sbOverlay; sbOverlay = null; dropOverlay(o); }
  }

  // ------------------------------------------------------------------ views
  function viewTitle() {
    const v = S.view;
    if (S.q) return `Search: “${S.q}”`;
    if (v.type === "feed") return feedTitle(feedById(v.id)) || "Feed";
    if (v.type === "folder") return folderById(v.id)?.name || "Folder";
    return { all: "All articles", unread: "Unread", today: "Today", starred: "Starred", later: "Read later", notes: "Notes", archive: "Archive" }[v.id] || "All articles";
  }
  function viewSub() { return (S.offline ? "Offline · " : "") + viewSubText(); }
  function viewSubText() {
    const v = S.view, c = S.counts;
    if (v.type === "feed") { const f = feedById(v.id); return f ? `${f.unread} unread${f.last_error ? " · last fetch failed" : ""}` : ""; }
    if (v.type === "folder") return `${folderTree().unreadOf(v.id)} unread · ${folderPath(v.id)}`;
    if (v.id === "starred") return `${c.starred || 0} starred`;
    if (v.id === "later") return `${c.later || 0} saved`;
    if (v.id === "archive") return `${c.archived || 0} archived`;
    if (v.id === "notes") return `${c.notes || 0} with highlights, comments or a share link`;
    if (v.id === "today") return `${c.today || 0} unread in the last 24 hours`;
    return `${c.unread || 0} unread`;
  }

  function syncURL(replace) {
    hist(() => {
      const p = new URLSearchParams();
      const v = S.view;
      if (v.type === "feed") p.set("feed", v.id);
      else if (v.type === "folder") p.set("folder", v.id);
      else if (v.id !== "all") p.set("view", v.id);
      if (S.q) p.set("q", S.q);
      if (S.selectedId) p.set("item", S.selectedId);
      const url = location.pathname + (p.toString() ? "?" + p : "");
      if (url === location.pathname + location.search) return;
      // `item` marks an entry pushed when an article was opened, so leaving
      // the article can simply go back.
      if (replace) history.replaceState({ ...(history.state || {}), item: !!(S.selectedId && history.state && history.state.item) }, "", url);
      else history.pushState({ item: !!S.selectedId }, "", url);
    });
  }
  function readURL() {
    const p = new URLSearchParams(location.search);
    if (p.get("feed")) S.view = { type: "feed", id: +p.get("feed") };
    else if (p.get("folder")) S.view = { type: "folder", id: +p.get("folder") };
    else S.view = { type: "smart", id: p.get("view") || "all" };
    S.q = p.get("q") || "";
    return p.get("item") ? +p.get("item") : null;
  }

  function setView(v, { keepItem = false } = {}) {
    S.view = v;
    if (!keepItem) { S.selectedId = null; }
    renderNav();
    loadItems();
    syncURL();
    if (!keepItem && isNarrow()) showPane("list");
  }

  function showPane(p) { $("#app").dataset.pane = p; }

  // ------------------------------------------------------------------ list
  function renderFilterbar() {
    $$("[data-filter]").forEach((b) => b.classList.toggle("on", (b.dataset.filter === "unread") === S.unreadOnly));
    $$("button[data-layout]").forEach((b) => b.classList.toggle("on", b.dataset.layout === S.layout));
    const noFilter = S.view.type === "smart" && ["starred", "later", "archive"].includes(S.view.id);
    $("#filterbar .seg[role=tablist]").style.visibility = noFilter ? "hidden" : "";
  }

  let loadSeq = 0;
  async function loadItems(append = false) {
    const seq = ++loadSeq;
    const list = $("#items");
    if (!append) {
      S.items = []; S.more = false;
      $("#listTitle").textContent = viewTitle();
      $("#listSub").textContent = viewSub();
      list.className = "items layout-" + S.layout;
      list.innerHTML = S.layout === "list" ? '<div class="skeleton"><i></i><i></i><i></i></div>'.repeat(6) : "";
      $("#listFoot").textContent = "";
      $("#listScroll").scrollTop = 0;
      renderFilterbar();
    }
    S.loading = true;
    const p = new URLSearchParams();
    const v = S.view;
    if (v.type === "feed") p.set("feed", v.id);
    else if (v.type === "folder") p.set("folder", v.id);
    else p.set("view", v.id);
    if (S.q) p.set("q", S.q);
    if (S.unreadOnly) p.set("unread", "1");
    if (S.prefs.sort_oldest) p.set("oldest", "1");
    p.set("limit", "40");
    const last = S.items[S.items.length - 1];
    if (append && last) { p.set("before", last.published_at); p.set("before_id", last.id); }
    try {
      const d = await api("GET", "/api/items?" + p);
      if (seq !== loadSeq) return;
      if (!append) list.innerHTML = "";
      S.items.push(...d.items);
      S.more = d.more;
      if (!append) S.listOffline = !!d._offline;
      const frag = document.createDocumentFragment();
      d.items.forEach((it) => frag.appendChild(itemEl(it)));
      list.appendChild(frag);
      observeItems();
      if (!S.items.length) list.innerHTML = d._offline && !S.q ? `<div class="empty-state">${icon("archive")}<h3>Nothing saved here</h3><p>You're offline. This device keeps Read later, recent starred and your newest unread articles; set how many in <b>View options → Offline reading</b>.</p></div>` : emptyState();
      $("#listFoot").innerHTML = S.more ? '<span class="spinner"></span>' : (S.items.length > 6 ? "You're all caught up ✨" : "");
    } catch (e) {
      if (seq === loadSeq) { list.innerHTML = `<div class="empty-state">${icon("alert")}<h3>Couldn't load articles</h3><p>${esc(e.message)}</p></div>`; }
    } finally {
      if (seq === loadSeq) S.loading = false;
    }
  }

  function emptyState() {
    const v = S.view;
    if (S.q) return `<div class="empty-state">${icon("search")}<h3>No matches</h3><p>Nothing matches “${esc(S.q)}”.</p></div>`;
    if (v.id === "starred") return `<div class="empty-state">${icon("star")}<h3>No starred articles</h3><p>Press <kbd>s</kbd> on an article to keep it here forever.</p></div>`;
    if (v.id === "archive") {
      const dir = S.prefs.swipe_right === "archive" ? "Swipe an article right" : S.prefs.swipe_left === "archive" ? "Swipe an article left" : "";
      return `<div class="empty-state">${icon("archive")}<h3>Nothing archived yet</h3><p>${dir ? dir + " or press" : "Press"} <kbd>e</kbd> to clear it out of your feeds. Archived articles are kept here and still turn up in search.</p></div>`;
    }
    if (v.id === "later") return `<div class="empty-state">${icon("bookmark")}<h3>Your reading list is empty</h3><p>Press <kbd>b</kbd> on any article, or <kbd>Shift</kbd>+<kbd>L</kbd> to save a link from anywhere on the web.</p></div>`;
    if (!S.feeds.filter((f) => f.kind !== "saved").length) return `<div class="empty-state">${icon("rss")}<h3>Welcome!</h3><p>Add your first subscription to get started.</p><p><button class="btn primary" data-action="add">${icon("plus")}Add a subscription</button></p></div>`;
    if (S.unreadOnly) return `<div class="empty-state">${icon("check-check")}<h3>All caught up</h3><p>No unread articles here. <a href="#" data-action="show-all">Show read articles</a></p></div>`;
    return `<div class="empty-state">${icon("inbox")}<h3>Nothing here yet</h3><p>New articles will appear as feeds refresh.</p></div>`;
  }

  function chipsFor(it, meta) {
    let s = "";
    switch (meta.type) {
      case "pr": s += `<span class="chip merged">${icon("git-merge")}Merged</span>`; break;
      case "release": s += `<span class="chip release">${icon("tag")}${esc(meta.tag || "Release")}${meta.prerelease ? " · pre" : ""}</span>`; break;
      case "issue": s += `<span class="chip">Issue</span>`; break;
      case "commit": s += `<span class="chip">Commit</span>`; break;
      case "hn": s += `<span class="chip accent">▲ ${num(meta.points)}</span><span class="chip">${icon("message")}${num(meta.comments)}</span>${meta.domain ? `<span class="chip">${esc(meta.domain)}</span>` : ""}`; break;
      case "mail": s += `<span class="chip">${icon("message")}${num(meta.replies)} replies</span>`; break;
      case "paper": (meta.tags || []).slice(0, 4).forEach((t) => { s += `<span class="chip ${t === (meta.tags || [])[0] ? "accent" : ""}">${esc(t)}</span>`; }); break;
    }
    if (meta.labels) meta.labels.slice(0, 4).forEach((l) => { s += `<span class="chip label" style="--c:#${esc(l.color || "888")}">${esc(l.name)}</span>`; });
    return s;
  }

  function itemEl(it) {
    const meta = parseMeta(it.meta);
    const f = feedById(it.feed_id);
    const fav = it.feed_icon ? `<img class="fav" src="${esc(it.feed_icon)}" alt="" loading="lazy" onerror="this.remove()">` : "";
    const thumb = it.image_url && meta.type !== "hn" ? `<img class="thumb" src="${esc(it.image_url)}" alt="" loading="lazy" onerror="this.remove()">` : "";
    const chips = chipsFor(it, meta);
    const initial = esc((it.title || "?").trim().charAt(0).toUpperCase());
    const el = html(`<article class="item ${it.read ? "read" : ""} ${it.id === S.selectedId ? "selected" : ""}" data-id="${it.id}">
      ${it.read ? "" : '<span class="unread-dot"></span>'}
      <div class="meta">${fav}<span class="src">${esc(it.feed_title || feedTitle(f))}</span>
        <span class="flags">${it.notes ? `<span class="nb" title="${it.notes} highlight${it.notes > 1 ? "s and comments" : " or comment"}">${icon("highlighter")}${it.notes}</span>` : ""}${it.shared ? `<span title="Shared by link">${icon("link")}</span>` : ""}${it.starred ? `<span class="star">${icon("star")}</span>` : ""}${it.later ? icon("bookmark") : ""}</span>
        <span class="time" title="${esc(fullDate(it.published_at))}">${ago(it.published_at)}</span></div>
      <div class="title">${esc(it.title || "(untitled)")}</div>
      ${S.layout === "cards" && meta.type === "paper" && meta.authors ? `<div class="authors">${esc(meta.authors.slice(0, 6).join(", "))}${meta.authors.length > 6 ? " et al." : ""}</div>` : ""}
      ${it.summary && meta.type !== "hn" ? `<div class="summary">${esc(it.summary)}</div>` : ""}
      ${thumb || `<div class="noimg">${initial}</div>`}
      ${chips ? `<div class="chips">${chips}</div>` : ""}
      <div class="card-actions">
        <button class="icon-btn ${it.starred ? "on" : ""}" data-card="star" title="Star">${icon("star")}</button>
        <button class="icon-btn ${it.later ? "on" : ""}" data-card="later" title="Read later">${icon("bookmark")}</button>
        <button class="icon-btn ${it.archived ? "on" : ""}" data-card="archive" title="${it.archived ? "Unarchive" : "Archive"}">${icon("archive")}</button>
        ${meta.pdf ? `<a class="icon-btn" href="${esc(meta.pdf)}" target="_blank" rel="noopener" title="PDF">${icon("file-text")}</a>` : ""}
        ${meta.alphaxiv ? `<a class="icon-btn" href="${esc(meta.alphaxiv)}" target="_blank" rel="noopener" title="Discuss on alphaXiv">${icon("message")}</a>` : ""}
        ${it.url ? `<a class="icon-btn" href="${esc(it.url)}" target="_blank" rel="noopener" title="Open original">${icon("external")}</a>` : ""}
      </div>
    </article>`);
    if (meta.type === "paper") MATH.typeset(el, { text: true });
    return el;
  }

  function updateItemEl(it) {
    const el = $(`.item[data-id="${it.id}"]`);
    if (!el) return;
    const fresh = itemEl(it);
    el.replaceWith(fresh);
    readObserver && S.prefs.mark_read_on_scroll && !it.read && readObserver.observe(fresh);
  }

  // infinite scroll + mark-as-read on scroll
  let moreObserver, readObserver;
  function setupObservers() {
    const root = $("#listScroll");
    moreObserver = new IntersectionObserver((es) => {
      if (es.some((e) => e.isIntersecting) && S.more && !S.loading) loadItems(true);
    }, { root, rootMargin: "600px" });
    moreObserver.observe($("#listFoot"));
    readObserver = new IntersectionObserver((es) => {
      for (const e of es) {
        if (!e.isIntersecting && e.boundingClientRect.bottom < e.rootBounds.top + 4) {
          const id = +e.target.dataset.id;
          const it = S.items.find((x) => x.id === id);
          if (it && !it.read) { it.read = true; S.pendingRead.add(id); e.target.classList.add("read"); e.target.querySelector(".unread-dot")?.remove(); }
          readObserver.unobserve(e.target);
        }
      }
      flushReads();
    }, { root, threshold: 0 });
  }
  function observeItems() {
    if (!S.prefs.mark_read_on_scroll || !readObserver) return;
    $$(".item:not(.read)").forEach((el) => readObserver.observe(el));
  }
  const flushReads = debounce(async () => {
    if (!S.pendingRead.size) return;
    const ids = [...S.pendingRead]; S.pendingRead.clear();
    try { const d = await api("POST", "/api/items/read", { ids, read: true }); applyCounts(d.counts, ids.map((id) => ({ id, delta: -1 }))); } catch (e) { fail(e); }
  }, 600);

  function applyCounts(counts, deltas = []) {
    if (counts) S.counts = counts;
    for (const { id, feed_id, delta } of deltas) {
      const it = S.items.find((x) => x.id === id) || (S.current && S.current.id === id ? S.current : null);
      const f = feedById(feed_id || (it && it.feed_id));
      if (f) f.unread = Math.max(0, f.unread + delta);
    }
    renderNav();
    $("#listSub").textContent = viewSub();
  }

  // ------------------------------------------------------------------ item actions
  async function setRead(it, read) {
    if (!it || it.read === read) return;
    it.read = read;
    const li = S.items.find((x) => x.id === it.id); if (li && li !== it) li.read = read;
    updateItemEl(li || it);
    renderReaderBar();
    try { const d = await api("POST", `/api/items/${it.id}/read`, { read }); applyCounts(d.counts, [{ id: it.id, delta: read ? -1 : 1 }]); }
    catch (e) { fail(e); }
  }
  // Does the item still belong in the list being shown?
  function belongs(it) {
    if (S.q) return true;
    const v = S.view;
    if (v.type === "smart" && v.id === "starred") return it.starred;
    if (v.type === "smart" && v.id === "later") return it.later;
    if (v.type === "smart" && v.id === "archive") return it.archived;
    return !it.archived;
  }
  const flagsOf = (it) => ({ read: !!it.read, starred: !!it.starred, later: !!it.later, archived: !!it.archived });
  function patchItem(id, patch) {
    for (const x of [S.items.find((y) => y.id === id), S.current && S.current.id === id ? S.current : null]) if (x) Object.assign(x, patch);
  }
  // Take an item out of the list (animated). Returns its old index, for Undo.
  function dropFromList(id) {
    const idx = S.items.findIndex((x) => x.id === id);
    if (idx < 0) return null;
    S.items.splice(idx, 1);
    const el = $(`.item[data-id="${id}"]`);
    if (el) {
      el.style.height = el.offsetHeight + "px";
      el.classList.add("leaving");
      requestAnimationFrame(() => requestAnimationFrame(() => { el.style.height = "0px"; }));
      setTimeout(() => el.remove(), 260);
    }
    if (!S.items.length) setTimeout(() => { if (!S.items.length) $("#items").innerHTML = emptyState(); }, 270);
    if (S.selectedId === id) {
      if (isNarrow()) closeReader();
      else if (S.items[idx] || S.items[idx - 1]) select((S.items[idx] || S.items[idx - 1]).id, { push: false });
    }
    return idx;
  }
  function putBack(it, idx) {
    const li = S.items.find((x) => x.id === it.id);
    if (li) { updateItemEl(li); return; }
    const list = $("#items");
    if (!S.items.length) list.innerHTML = "";
    idx = Math.min(idx, S.items.length);
    S.items.splice(idx, 0, it);
    const next = S.items[idx + 1] && $(`.item[data-id="${S.items[idx + 1].id}"]:not(.leaving)`);
    const el = itemEl(it);
    next ? list.insertBefore(el, next) : list.appendChild(el);
  }
  // After a change, either refresh the item's row or take it out of the list.
  function settle(id) {
    const li = S.items.find((x) => x.id === id);
    renderReaderBar();
    if (!li) return null;
    if (!belongs(li)) return dropFromList(id);
    updateItemEl(li);
    return null;
  }
  // Apply a change optimistically, call the API, and offer Undo.
  async function changeItem(it, patch, path, body, msg) {
    if (!it) return;
    const before = flagsOf(it);
    const listCopy = S.items.find((x) => x.id === it.id) || it;
    Object.assign(it, patch); patchItem(it.id, patch);
    const idx = settle(it.id);
    const delta = before.read === !!it.read ? 0 : it.read ? -1 : 1;
    try {
      const d = await api("POST", `/api/items/${it.id}/${path}`, body);
      applyCounts(d.counts, delta ? [{ id: it.id, feed_id: it.feed_id, delta }] : []);
      if (msg) toast(msg, { action: "Undo", onAction: () => restoreItem(listCopy, before, idx) });
    } catch (e) { fail(e); patchItem(it.id, before); if (idx != null) putBack(listCopy, idx); else settle(it.id); }
  }
  async function restoreItem(it, flags, idx) {
    const delta = flags.read === !!it.read ? 0 : flags.read ? -1 : 1;
    Object.assign(it, flags); patchItem(it.id, flags);
    if (idx != null && belongs(it)) putBack(it, idx); else settle(it.id);
    renderReaderBar();
    try { const d = await api("POST", `/api/items/${it.id}/restore`, flags); applyCounts(d.counts, delta ? [{ id: it.id, feed_id: it.feed_id, delta }] : []); }
    catch (e) { fail(e); }
  }
  function toggleStar(it) {
    if (!it) return;
    const v = !it.starred;
    return changeItem(it, { starred: v }, "star", { starred: v }, v ? "Starred" : "Unstarred");
  }
  function toggleLater(it) {
    if (!it) return;
    const v = !it.later;
    return changeItem(it, v ? { later: true, archived: false } : { later: false }, "later", { later: v }, v ? "Saved to Read later" : "Removed from Read later");
  }
  function toggleArchive(it) {
    if (!it) return;
    const v = !it.archived;
    return changeItem(it, v ? { archived: true, read: true, later: false } : { archived: false }, "archive", { archived: v }, v ? "Archived" : "Moved back to your feeds");
  }

  async function archiveAll(readOnly, older = 0) {
    const v = S.view;
    if (!readOnly && !(await confirmDialog("Archive everything here?", `Every article in <b>${esc(viewTitle())}</b>${older ? " older than " + (older >= 604800 ? "a week" : "a day") : ""} moves to the Archive and is marked as read. Starred articles stay starred.`, { ok: "Archive" }))) return;
    try {
      const d = await api("POST", "/api/archive-all", { view: v.type === "smart" ? v.id : "", feed_id: v.type === "feed" ? v.id : 0, folder_id: v.type === "folder" ? v.id : 0, q: S.q, read_only: readOnly, older_than: older });
      await refreshCounts();
      loadItems();
      toast(`Archived ${d.archived} article${d.archived === 1 ? "" : "s"}`);
      if (S.current) { const fresh = await api("GET", `/api/items/${S.current.id}`); Object.assign(S.current, flagsOf(fresh)); renderReaderBar(); }
    } catch (e) { fail(e); }
  }

  async function markAll(anchor) {
    const scope = viewTitle();
    const run = async (older) => {
      const v = S.view;
      const body = { view: v.type === "smart" ? v.id : "", feed_id: v.type === "feed" ? v.id : 0, folder_id: v.type === "folder" ? v.id : 0, q: S.q, older_than: older };
      try {
        const d = await api("POST", "/api/mark-all-read", body);
        await refreshCounts();
        loadItems();
        toast(`Marked ${d.marked} article${d.marked === 1 ? "" : "s"} as read`);
      } catch (e) { fail(e); }
    };
    openPopover(anchor || $("[data-action=mark-all]"), [
      { header: `Mark read · ${scope}` },
      { label: "Everything", icon: "check-check", run: () => run(0) },
      { label: "Older than a day", icon: "check", run: () => run(86400) },
      { label: "Older than a week", icon: "check", run: () => run(86400 * 7) },
      ...(S.view.id === "archive" && S.view.type === "smart" ? [] : [
        { header: `Archive · ${scope}` },
        { label: "Articles I've read", icon: "archive", run: () => archiveAll(true) },
        { label: "Older than a week", icon: "archive", run: () => archiveAll(false, 86400 * 7) },
        { label: "Everything", icon: "archive", run: () => archiveAll(false) },
      ]),
    ]);
  }

  async function refreshCounts() {
    const d = await api("GET", "/api/bootstrap");
    S.counts = d.counts; S.feeds = d.feeds; S.folders = d.folders;
    renderNav();
    $("#listSub").textContent = viewSub();
    return d;
  }

  async function refreshAll() {
    const b = $("[data-action=refresh]");
    b.classList.add("spinning");
    try {
      if (S.view.type === "feed") {
        const d = await api("POST", `/api/feeds/${S.view.id}/refresh`);
        if (d.error) toast("Fetch failed: " + d.error, { error: true });
        else toast(d.added ? `${d.added} new article${d.added === 1 ? "" : "s"}` : "No new articles");
        await refreshCounts();
        loadItems();
      } else {
        await api("POST", "/api/refresh");
        toast("Refreshing your feeds…");
        const before = S.counts.all;
        for (const wait of [2500, 5000, 9000]) {
          await new Promise((r) => setTimeout(r, wait));
          await refreshCounts();
        }
        if (S.counts.all !== before) loadItems();
        OFF.sync();
      }
    } catch (e) { fail(e); }
    finally { b.classList.remove("spinning"); }
  }

  // ------------------------------------------------------------------ reader
  // push: add a history entry (only when going from the list to an article,
  // so the back button returns to the list; stepping j/k replaces it).
  function select(id, { open = true, push } = {}) {
    if (push === undefined) push = !S.selectedId || (isNarrow() && $("#app").dataset.pane !== "reader");
    S.selectedId = id;
    $$(".item.selected").forEach((x) => x.classList.remove("selected"));
    const el = $(`.item[data-id="${id}"]`);
    if (el) { el.classList.add("selected"); el.scrollIntoView({ block: "nearest" }); }
    if (open) openItem(id, { push });
  }

  let openSeq = 0;
  async function openItem(id, { push = false } = {}) {
    const seq = ++openSeq;
    dropNotes();
    S.selectedId = id;
    syncURL(!push);
    if (isNarrow()) showPane("reader");
    const rd = $("#reader");
    rd.classList.remove("empty");
    const stub = S.items.find((x) => x.id === id);
    rd.innerHTML = `<div class="reader-bar"></div><div class="reader-scroll"><div class="article"><div class="article-head">
      <div class="article-src">${stub ? esc(stub.feed_title) : ""}</div><h1 class="article-title">${stub ? esc(stub.title) : ""}</h1></div>
      <div class="skeleton" style="border:0;padding:0"><i></i><i></i><i></i><i></i></div></div></div>`;
    let it;
    try { it = await api("GET", `/api/items/${id}`); }
    catch (e) { if (seq === openSeq) rd.innerHTML = `<div class="reader-empty">${icon("alert", "big-icon")}<p>${esc(e.message)}</p></div>`; return; }
    if (seq !== openSeq) return;
    S.current = it;
    const meta = parseMeta(it.meta);
    S.mode = it.full_content && S.prefs.open_full_by_default !== false ? "full" : "feed";
    renderReader();
    if (S.prefs.mark_read_on_open && !it.read) setRead(it, true);
    // Auto-fetch the full article when the feed only carries a teaser.
    const teaser = (it.content || "").replace(/<[^>]+>/g, "").trim().length < 600;
    const autoFetch = S.prefs.open_full_by_default !== false && !it.full_content && it.url && !it.extract_error &&
      teaser && !["pr", "release", "issue", "commit", "mail", "paper", "saved"].includes(meta.type) && it.url !== it.comments_url;
    if (autoFetch && !S.offline) fetchFull("", true);
  }

  function renderReaderBar() {
    const it = S.current; const bar = $(".reader-bar"); if (!it || !bar) return;
    const idx = S.items.findIndex((x) => x.id === it.id);
    bar.innerHTML = `
      <button class="icon-btn only-narrow" data-action="back" title="Back (Esc)">${icon("arrow-left")}</button>
      <button class="icon-btn" data-action="prev" title="Previous (k)" ${idx <= 0 ? "disabled" : ""}>${icon("chevron-up")}</button>
      <button class="icon-btn" data-action="next" title="Next (j)">${icon("chevron-down")}</button>
      <span class="sep hide-sm"></span>
      <button class="icon-btn ${it.starred ? "on" : ""}" data-action="star" title="Star (s)">${icon("star")}</button>
      <button class="icon-btn ${it.later ? "on" : ""}" data-action="later" title="Read later (b)">${icon("bookmark")}</button>
      <button class="icon-btn" data-action="toggle-read" title="${it.read ? "Mark unread" : "Mark read"} (m)">${icon(it.read ? "circle" : "dot")}</button>
      <button class="icon-btn ${it.archived ? "on" : ""}" data-action="archive" title="${it.archived ? "Unarchive" : "Archive"} (e)">${icon("archive")}</button>
      <span class="grow"></span>
      <button class="icon-btn notes-btn" data-action="notes" title="Highlights &amp; comments">${icon("message")}<span class="nb"></span></button>
      <button class="icon-btn ${it.shared ? "on" : ""}" data-action="share" title="Share with your notes">${icon("share")}</button>
      <button class="icon-btn hide-narrow" data-action="focus" title="Wide reading (z)">${icon($("#app").classList.contains("focus") ? "minimize" : "maximize")}</button>
      ${it.url ? `<a class="icon-btn" href="${esc(it.url)}" target="_blank" rel="noopener" title="Open original (v)">${icon("external")}</a>` : ""}
      <button class="icon-btn" data-action="item-menu" title="More">${icon("more")}</button>`;
  }

  function sourceNote(it) {
    if (S.mode === "full" && it.full_content) {
      const via = { direct: "fetched from the website", "archive.ph": "via archive.ph", wayback: "via the Wayback Machine" }[it.extract_source] || "extracted";
      return `<b>Full article</b> ${via}`;
    }
    if (it.extract_error) return `<b>Feed content</b> · couldn't load the full page: ${esc(it.extract_error.slice(0, 140))}`;
    return `<b>Feed content</b>`;
  }

  function renderReader() {
    const it = S.current; if (!it) return;
    const meta = parseMeta(it.meta);
    const f = feedById(it.feed_id);
    const words = ((S.mode === "full" ? it.full_content : it.content) || "").replace(/<math[\s\S]*?<\/math>/g, " x ").replace(/<[^>]+>/g, " ").split(/\s+/).filter(Boolean).length;
    const mins = Math.max(1, Math.round(words / 230));
    const fs = S.prefs.font_size || 18;
    const body = S.mode === "full" && it.full_content ? it.full_content : (it.content || (it.full_content || ""));
    const canFull = it.url && !["pr", "release", "issue", "commit", "mail"].includes(meta.type);
    const hasDiscussion = meta.type === "hn" || meta.type === "mail";
    const rd = $("#reader");
    rd.innerHTML = `<div class="reader-bar"></div>
      <div class="reader-scroll"><div class="progress"></div>
      <article class="article w-${esc(S.prefs.content_width || "normal")}">
        <header class="article-head">
          <div class="article-src">${it.feed_icon ? `<img src="${esc(it.feed_icon)}" alt="" onerror="this.remove()">` : ""}<a href="?feed=${it.feed_id}" data-goto-feed="${it.feed_id}">${esc(it.feed_title || feedTitle(f))}</a></div>
          <h1 class="article-title">${it.url ? `<a href="${esc(it.url)}" target="_blank" rel="noopener">${esc(it.title || "(untitled)")}</a>` : esc(it.title || "(untitled)")}</h1>
          <div class="article-meta">
            ${it.author ? `<span>${esc(it.author)}</span>` : ""}
            <span class="${it.author ? "dot" : ""}" title="${esc(fullDate(it.published_at))}">${esc(fullDate(it.published_at))}</span>
            ${words > 80 ? `<span class="dot">${mins} min read</span>` : ""}
            ${it.url ? `<span class="dot">${esc(host(it.url))}</span>` : ""}
          </div>
          ${chipsFor(it, meta) ? `<div class="article-chips">${chipsFor(it, meta)}</div>` : ""}
          ${meta.type === "paper" ? `<div class="paper-actions">
              <button class="btn primary" data-action="full">${icon("file-text")}Read full paper here</button>
              ${meta.pdf ? `<a class="btn" href="${esc(meta.pdf)}" target="_blank" rel="noopener">${icon("paper")}PDF</a>` : ""}
              ${meta.alphaxiv ? `<a class="btn" href="${esc(meta.alphaxiv)}" target="_blank" rel="noopener">${icon("message")}alphaXiv</a>` : ""}
            </div>` : ""}
          ${canFull ? `<div class="source-switch">
              <span class="note" id="srcNote">${sourceNote(it)}</span>
              <div class="seg">
                <button data-mode="feed" class="${S.mode === "feed" ? "on" : ""}">Feed</button>
                <button data-mode="full" class="${S.mode === "full" ? "on" : ""}">Full article</button>
              </div>
              <button class="icon-btn" data-action="via-menu" title="Fetch via archive.ph / Wayback">${icon("archive")}</button>
            </div>` : ""}
        </header>
        <div class="content f-${esc(S.prefs.font_family || "serif")}" style="--fs:${fs}px">${body || `<p class="muted">No content in the feed. ${canFull ? "Loading the full article…" : ""}</p>`}</div>
        ${hasDiscussion ? `<section class="discussion" id="discussion"><h3>${icon("message")}Discussion</h3>
            <button class="btn" data-action="comments">${icon("message")}Load ${meta.type === "hn" ? `${num(meta.comments, "")} comments` : `${num(meta.replies, "")} replies`}</button>
            ${it.comments_url ? `<a class="btn ghost" href="${esc(it.comments_url)}" target="_blank" rel="noopener">${icon("external")}Open thread</a>` : ""}</section>` : ""}
      </article></div>`;
    renderReaderBar();
    // $...$ only where arXiv uses it: titles and abstracts, not LaTeXML full text.
    const paper = meta.type === "paper";
    dropNotes();
    const content = $(".content", rd);
    Promise.all([
      MATH.typeset($(".article-head", rd), { text: paper }),
      MATH.typeset(content, { text: paper && body !== it.full_content }),
    ]).finally(() => { if (S.current === it && content.isConnected) mountNotes(it, rd); });
    const sc = $(".reader-scroll", rd);
    const prog = $(".progress", rd);
    sc.addEventListener("scroll", () => {
      const max = sc.scrollHeight - sc.clientHeight;
      prog.style.width = (max > 0 ? (sc.scrollTop / max) * 100 : 0) + "%";
      $(".reader-bar", rd).classList.toggle("scrolled", sc.scrollTop > 4);
    }, { passive: true });
  }

  // ---- highlights, comments and share links (see notes.js) ----
  let NOTES = null;
  function dropNotes() { if (NOTES) { NOTES.destroy(); NOTES = null; } }
  function mountNotes(it, rd) {
    dropNotes();
    NOTES = FRNotes.mount({
      content: $(".content", rd), article: $(".article", rd), scroller: $(".reader-scroll", rd), host: rd,
      api: {
        list: () => api("GET", `/api/items/${it.id}/notes`).then((d) => { setShared(it, !!d.share); return d; }),
        add: (b) => api("POST", `/api/items/${it.id}/notes`, b),
        edit: (id, b) => api("PATCH", `/api/notes/${id}`, b),
        del: (id) => api("DELETE", `/api/notes/${id}`),
      },
      me: { owner: true, name: S.user.username, canComment: true, guest: false },
      label: "Notes",
      toast: (m, err) => (err ? fail(new Error(m)) : toast(m)),
      typeset: (el) => MATH.typeset(el, { text: true }),
      onCount: (total, talk, all) => {
        const nb = $(".notes-btn .nb", rd); if (nb) nb.textContent = total || "";
        const x = S.items.find((i) => i.id === it.id);
        const had = !!it.notes;
        it.notes = all;
        if (x && (x.notes || 0) !== all) { x.notes = all; updateItemEl(x); }
        if (had !== !!all) refreshCounts();
      },
    });
  }
  function setShared(it, on) {
    if (!!it.shared === on) return;
    it.shared = on;
    const x = S.items.find((i) => i.id === it.id);
    if (x) { x.shared = on; updateItemEl(x); }
    if (S.current === it) $(`.reader-bar [data-action="share"]`)?.classList.toggle("on", on);
  }
  function toggleFocus() {
    const on = $("#app").classList.toggle("focus");
    try { localStorage.setItem("focus", on ? "1" : ""); } catch (e) { /* */ }
    const b = $(`.reader-bar [data-action="focus"]`); if (b) b.innerHTML = icon(on ? "minimize" : "maximize");
  }

  async function shareModal() {
    const it = S.current; if (!it) return;
    let share;
    try { share = (await api("GET", `/api/items/${it.id}/notes`)).share; } catch (e) { return fail(e); }
    const m = modal({ title: "Share with your notes", body: "" });
    const url = () => location.origin + "/s/" + share.token;
    const copy = () => navigator.clipboard.writeText(url()).then(() => toast("Link copied"), () => $(".share-link input", m.body)?.select());
    const save = async (patch) => {
      const d = await api("PUT", `/api/items/${it.id}/share`, { allow_comments: share ? share.allow_comments : true, ...patch });
      share = d.share; applyCounts(d.counts); setShared(it, true); NOTES && NOTES.reload();
    };
    let armed = "";
    const arm = (b, what, label) => {
      if (armed === what) return true;
      armed = what; b.textContent = label; b.classList.add("armed");
      setTimeout(() => { if (armed === what) { armed = ""; draw(); } }, 3000);
      return false;
    };
    function draw() {
      armed = "";
      if (!share) {
        m.body.innerHTML = `<div class="share-intro"><span class="share-ico">${icon("link")}</span><div>
            <b>Anyone with the link can read “${esc(it.title || "this article")}”</b>
            <p>They'll see the article as you see it here, with your highlights and notes. Nothing is listed or searchable; only people you send the link to can open it.</p></div></div>
          <label class="check"><input type="checkbox" name="allow" checked> Let them add comments too</label>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} },
          { label: "Create link", icon: "link", primary: true, close: false, run: async () => { await save({ allow_comments: $("[name=allow]", m.body).checked }); draw(); copy(); } }]);
        return;
      }
      m.body.innerHTML = `<div class="share-link"><input readonly value="${esc(url())}" aria-label="Share link"><button class="btn primary" data-sh="copy">${icon("link")}Copy</button></div>
        <label class="check"><input type="checkbox" name="allow" ${share.allow_comments ? "checked" : ""}> People with the link can comment</label>
        <p class="muted small share-note">Shared ${esc(fullDate(share.created_at))}. Your highlights and notes are visible to anyone with the link; you can delete anyone's comment.</p>
        <div class="share-acts"><button class="btn ghost" data-sh="open">${icon("external")}Open</button>${navigator.share ? `<button class="btn ghost" data-sh="native">${icon("share")}Send…</button>` : ""}
          <span class="grow"></span><button class="btn ghost" data-sh="reset">${icon("refresh")}New link</button><button class="btn ghost danger-text" data-sh="stop">Stop sharing</button></div>`;
      m.setActions([]);
      $("[name=allow]", m.body).onchange = (e) => save({ allow_comments: e.target.checked }).then(() => toast(e.target.checked ? "Comments on" : "Comments off"), fail);
      m.body.onclick = async (e) => {
        const b = e.target.closest("[data-sh]"); if (!b) return;
        const act = b.dataset.sh;
        if (act === "copy") copy();
        if (act === "open") window.open(url(), "_blank", "noopener");
        if (act === "native") navigator.share({ title: it.title, url: url() }).catch(() => {});
        if (act === "reset" && arm(b, "reset", "Old link stops working — confirm")) { try { await save({ new_link: true }); draw(); copy(); } catch (x) { fail(x); } }
        if (act === "stop" && arm(b, "stop", "Click again to stop")) {
          try { const d = await api("DELETE", `/api/items/${it.id}/share`); applyCounts(d.counts); setShared(it, false); m.close(); toast("Link turned off"); } catch (x) { fail(x); }
        }
      };
      $(".share-link input", m.body).onfocus = (e) => e.target.select();
    }
    draw();
  }

  let fetchingFull = false;
  async function fetchFull(via = "", silent = false) {
    const it = S.current; if (!it || fetchingFull) return;
    fetchingFull = true;
    const note = $("#srcNote");
    if (note) note.innerHTML = `<span class="spinner"></span> Fetching the full article${via ? " via " + esc(via) : ""}…`;
    const id = it.id;
    try {
      const d = await api("POST", `/api/items/${id}/extract`, { via });
      if (!S.current || S.current.id !== id) return;
      Object.assign(S.current, d);
      S.mode = "full";
      const sc = $(".reader-scroll"); const top = sc ? sc.scrollTop : 0;
      renderReader();
      if (sc && silent) $(".reader-scroll").scrollTop = top;
    } catch (e) {
      if (!S.current || S.current.id !== id) return;
      S.current.extract_error = e.message;
      if (note) note.innerHTML = sourceNote(S.current) + ` <button class="link-btn" data-action="via-menu">Try an archive</button>`;
      if (!silent) fail(e);
    } finally { fetchingFull = false; }
  }

  async function loadComments() {
    const it = S.current; if (!it) return;
    const sec = $("#discussion"); if (!sec) return;
    const btn = $("[data-action=comments]", sec);
    if (btn) btn.innerHTML = `<span class="spinner"></span> Loading…`;
    try {
      const d = await api("GET", `/api/items/${it.id}/discussion`);
      if (!S.current || S.current.id !== it.id) return;
      const render = (cs) => cs.map((c) => `<div class="comment">
          <div class="c-head"><b>${esc(c.author || "anonymous")}</b><span>${ago(c.time)}</span>${c.children && c.children.length ? `<button class="c-toggle" data-ctoggle>[–]</button>` : ""}</div>
          <div class="c-body">${c.html}</div>
          ${c.children && c.children.length ? `<div class="c-children">${render(c.children)}</div>` : ""}</div>`).join("");
      sec.innerHTML = `<h3>${icon("message")}Discussion</h3>${d.comments.length ? render(d.comments) : '<p class="muted">No replies yet.</p>'}
        ${d.url ? `<p><a class="btn ghost" href="${esc(d.url)}" target="_blank" rel="noopener">${icon("external")}Open thread</a></p>` : ""}`;
    } catch (e) { fail(e); if (btn) btn.textContent = "Retry"; }
  }

  function itemMenu(anchor) {
    const it = S.current; if (!it) return;
    const f = feedById(it.feed_id);
    const items = [
      { label: it.read ? "Mark as unread" : "Mark as read", icon: "check", kbd: "m", run: () => setRead(it, !it.read) },
      { label: it.starred ? "Unstar" : "Star", icon: "star", kbd: "s", run: () => toggleStar(it) },
      { label: it.later ? "Remove from Read later" : "Read later", icon: "bookmark", kbd: "b", run: () => toggleLater(it) },
      { label: it.archived ? "Move back to feeds" : "Archive", icon: it.archived ? "inbox" : "archive", kbd: "e", run: () => toggleArchive(it) },
      "-",
    ];
    if (it.url) {
      items.push({ label: "Copy link", icon: "link", run: () => navigator.clipboard.writeText(it.url).then(() => toast("Link copied")) });
      items.push({ label: "Share with your notes…", icon: "link", run: shareModal });
      if (navigator.share) items.push({ label: "Send original link…", icon: "share", run: () => navigator.share({ title: it.title, url: it.url }).catch(() => {}) });
      items.push({ label: "Reload full article", icon: "refresh", run: () => fetchFull("direct") });
      items.push({ label: "Load via archive.ph", icon: "archive", run: () => fetchFull("archive.ph") });
      items.push({ label: "Load via Wayback Machine", icon: "archive", run: () => fetchFull("wayback") });
      items.push({ label: "Open on archive.ph", icon: "external", run: () => window.open("https://archive.ph/newest/" + it.url, "_blank", "noopener") });
      items.push("-");
    }
    if (f && f.kind !== "saved") {
      items.push({ label: `Go to ${feedTitle(f)}`, icon: "rss", run: () => setView({ type: "feed", id: f.id }) });
      items.push({ label: "Feed settings…", icon: "settings", run: () => feedSettings(f.id) });
    }
    openPopover(anchor, items);
  }

  function step(dir) {
    if (!S.items.length) return;
    let idx = S.items.findIndex((x) => x.id === S.selectedId);
    idx = idx < 0 ? 0 : Math.min(S.items.length - 1, Math.max(0, idx + dir));
    if (idx >= S.items.length - 3 && S.more && !S.loading) loadItems(true);
    select(S.items[idx].id);
  }

  // ------------------------------------------------------------------ add subscription
  function addModal(initialTab = 0, prefill = "") {
    const folderSel = (sel) => `<label>Folder<select name="folder">${folderOptions(sel ?? (S.view.type === "folder" ? S.view.id : 0))}</select></label>`;
    let chosen = null;
    const tabs = [
      { id: "url", label: "Website / RSS", icon: "rss" },
      { id: "github", label: "GitHub", icon: "github" },
      { id: "hn", label: "Hacker News", icon: "hn" },
      { id: "apache", label: "Mailing list", icon: "mailing" },
      { id: "arxiv", label: "arXiv", icon: "flask" },
      { id: "opml", label: "Import", icon: "upload" },
    ];
    const subscribe = async (req) => {
      const d = await api("POST", "/api/feeds", req);
      await refreshCounts();
      setView({ type: "feed", id: d.feed.id });
      if (d.warning) toast("Subscribed, but the first fetch failed: " + d.warning, { error: true, ms: 7000 });
      else toast(`Subscribed to ${feedTitle(d.feed)} · ${d.added} articles`);
    };
    const folderVal = (m) => +($("[name=folder]", m.body)?.value || 0) || null;
    const panels = {
      url(m) {
        m.body.innerHTML = `
          <label>Website, feed URL or shortcut<input name="q" placeholder="e.g. simonwillison.net, someone.substack.com, reddit.com/r/golang" value="${esc(prefill)}"></label>
          <p class="hint">Paste any site and we'll find its feed. Works with Substack, Medium, Reddit, YouTube channels, Mastodon, podcasts… Shortcuts: <code>github.com/owner/repo</code>, <code>news.ycombinator.com</code>, <code>dev@kafka.apache.org</code>, <code>arxiv:cs.LG</code>.</p>
          <div class="cands" id="cands"></div>
          <div id="candOpts" hidden>${folderSel()}<label class="check"><input type="checkbox" name="full"> Download full articles automatically (for feeds that only include summaries)</label></div>`;
        const find = async () => {
          const q = $("[name=q]", m.body).value.trim(); if (!q) return false;
          const box = $("#cands", m.body);
          box.innerHTML = `<p class="muted"><span class="spinner"></span> Looking for feeds…</p>`;
          try {
            const d = await api("POST", "/api/discover", { input: q });
            box.innerHTML = "";
            d.candidates.forEach((c, i) => {
              const el = html(`<div class="cand ${i === 0 ? "on" : ""}"><span class="ico">${icon(KIND_ICON[c.kind] || "rss")}</span><div class="ct"><b>${esc(c.title)}</b><small>${esc(c.hint ? c.hint + " · " : "")}${esc(c.url.startsWith("http") ? c.url : c.site)}</small></div>${icon("check")}</div>`);
              el.onclick = () => { $$(".cand", box).forEach((x) => x.classList.remove("on")); el.classList.add("on"); chosen = c; $("[name=full]", m.body).checked = !!c.full_content; };
              box.appendChild(el);
            });
            chosen = d.candidates[0];
            $("#candOpts", m.body).hidden = false;
            $("[name=full]", m.body).checked = !!chosen.full_content;
            m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Subscribe", primary: true, close: true, run: () => subscribe({ kind: chosen.kind, url: chosen.url, config: chosen.config || "{}", folder_id: folderVal(m), full_content: $("[name=full]", m.body).checked }) }]);
          } catch (e) { box.innerHTML = `<div class="alert error">${esc(e.message)}</div>`; }
          return false;
        };
        $("[name=q]", m.body).addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); find(); } });
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Find feed", primary: true, close: false, run: find }]);
        if (prefill) find();
      },
      github(m) {
        m.body.innerHTML = `
          <label>Repository<input name="repo" placeholder="owner/repo or https://github.com/owner/repo"></label>
          <fieldset><legend>Follow</legend><div class="checks">
            <label class="check"><input type="checkbox" name="merged_prs" checked> Merged pull requests</label>
            <label class="check"><input type="checkbox" name="releases" checked> Releases</label>
            <label class="check"><input type="checkbox" name="issues"> New issues</label>
            <label class="check"><input type="checkbox" name="commits"> Commits</label></div></fieldset>
          <label>Only PRs merged into branch <span class="muted small">(optional)</span><input name="branch" placeholder="main"></label>
          ${folderSel()}
          <p class="hint">Each merged PR shows its description, labels and branch. Without a server <code>GITHUB_TOKEN</code> the API allows 60 requests/hour, so repos refresh hourly.</p>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Follow repository", primary: true, run: () => {
          const raw = $("[name=repo]", m.body).value.trim().replace(/^https?:\/\/(www\.)?github\.com\//, "").replace(/\.git$/, "");
          const [owner, repo] = raw.split("/");
          if (!owner || !repo) throw new Error("Enter a repository like golang/go");
          const cb = (n) => $(`[name=${n}]`, m.body).checked;
          return subscribe({ kind: "github", url: "", folder_id: folderVal(m), config: { owner, repo, merged_prs: cb("merged_prs"), releases: cb("releases"), issues: cb("issues"), commits: cb("commits"), branch: $("[name=branch]", m.body).value.trim() } });
        } }]);
      },
      hn(m) {
        m.body.innerHTML = `
          <div class="grid2"><label>List<select name="list">
              <option value="front_page">Front page</option><option value="best">Best (last 3 days)</option><option value="show_hn">Show HN</option>
              <option value="ask_hn">Ask HN</option><option value="newest">Newest</option><option value="search">Keyword search</option></select></label>
            <label>Minimum points<input name="min_points" type="number" min="0" value="0"></label></div>
          <label>Keywords <span class="muted small">(optional — e.g. “rust”, “postgres”)</span><input name="query" placeholder="Only stories mentioning…"></label>
          ${folderSel()}
          <label class="check"><input type="checkbox" name="full" checked> Download linked articles so you can read them here</label>
          <p class="hint">Comments can be read inline in the reader — no need to leave the app.</p>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Subscribe", primary: true, run: () => subscribe({ kind: "hackernews", url: "", folder_id: folderVal(m), full_content: $("[name=full]", m.body).checked,
          config: { list: $("[name=list]", m.body).value, min_points: +$("[name=min_points]", m.body).value || 0, query: $("[name=query]", m.body).value.trim() } }) }]);
      },
      apache(m) {
        m.body.innerHTML = `
          <label>Mailing list address or lists.apache.org URL<input name="list" placeholder="dev@kafka.apache.org"></label>
          <label class="check"><input type="checkbox" name="bots"> Include automated Jira / GitHub / CI notification threads</label>
          ${folderSel()}
          <p class="hint">Follows an Apache Software Foundation list via <code>lists.apache.org</code> (PonyMail). Each discussion thread becomes one article; replies load inline. Try <code>dev@spark.apache.org</code>, <code>dev@arrow.apache.org</code> or <code>dev@airflow.apache.org</code>.</p>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Subscribe", primary: true, run: () => {
          const v = $("[name=list]", m.body).value.trim().toLowerCase();
          const mm = v.match(/([a-z0-9._-]+)@([a-z0-9.-]+\.[a-z]+)/);
          if (!mm) throw new Error("Enter a list address like dev@kafka.apache.org");
          return subscribe({ kind: "apache", url: v, folder_id: folderVal(m), config: { list: mm[1], domain: mm[2], include_bots: $("[name=bots]", m.body).checked } });
        } }]);
      },
      arxiv(m) {
        m.body.innerHTML = `
          <label>Categories<input name="cats" placeholder="cs.LG, cs.CL, stat.ML" value="cs.LG"></label>
          <label>Keywords <span class="muted small">(optional)</span><input name="kw" placeholder="e.g. diffusion, retrieval"></label>
          ${folderSel()}
          <p class="hint">New papers with authors and abstracts, in an alphaXiv-style card feed. Open the full paper (HTML version) right in the reader, or jump to the PDF and alphaXiv discussion. Category list: <a href="https://arxiv.org/category_taxonomy" target="_blank" rel="noopener">arxiv.org/category_taxonomy</a>.</p>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Subscribe", primary: true, run: async () => {
          const cats = $("[name=cats]", m.body).value.split(/[\s,+]+/).filter(Boolean);
          await subscribe({ kind: "arxiv", url: "", folder_id: folderVal(m), config: { categories: cats, keywords: $("[name=kw]", m.body).value.trim() } });
          if (S.layout === "list") setLayout("cards");
        } }]);
      },
      opml(m) {
        m.body.innerHTML = `<p class="muted" style="margin:0">Import subscriptions from another reader (Feedly, Inoreader, Feedbin, Miniflux, NetNewsWire…). Nested folders are kept.</p>
          <input type="file" name="opml" accept=".opml,.xml,text/xml">
          <p class="hint">You can export your subscriptions any time from <a href="/settings#import">Settings</a>.</p>`;
        m.setActions([{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Import", primary: true, run: async () => {
          const file = $("[name=opml]", m.body).files[0]; if (!file) throw new Error("Choose a file first");
          const fd = new FormData(); fd.append("opml", file);
          const d = await api("POST", "/api/opml", fd);
          toast(`Imported ${d.imported} subscriptions — fetching now…`);
          setTimeout(refreshCounts, 3000); setTimeout(() => { refreshCounts(); loadItems(); }, 9000);
          await refreshCounts();
        } }]);
      },
    };
    const m = modal({ title: "Add a subscription", tabs: { items: tabs, initial: initialTab, onSelect: (id, mm) => panels[id](mm) }, wide: true });
    panels[tabs[initialTab].id](m);
  }

  function saveLinkModal() {
    const m = modal({ title: "Save a link for later", body: `
      <label>Web page<input name="url" type="url" placeholder="https://…"></label>
      <p class="hint">The article is downloaded and cleaned up so you can read it here — even if the site is slow, cluttered or later disappears (archive.ph is used as a fallback).</p>`,
      actions: [{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Save to Read later", primary: true, icon: "bookmark", run: async (mm) => {
        const url = $("[name=url]", mm.body).value.trim(); if (!url) throw new Error("Paste a link");
        const d = await api("POST", "/api/save", { url });
        await refreshCounts();
        toast("Saved to Read later", { action: "Open", onAction: () => { setView({ type: "smart", id: "later" }, { keepItem: true }); select(d.item.id); } });
        if (S.view.id === "later") loadItems();
      } }] });
    navigator.clipboard?.readText?.().then((t) => { if (/^https?:\/\//.test(t) && !$("[name=url]", m.body).value) $("[name=url]", m.body).value = t; }).catch(() => {});
  }

  // ------------------------------------------------------------------ feed & folder management
  function feedMenu(anchor, id) {
    const f = feedById(id); if (!f) return;
    openPopover(anchor, [
      { header: feedTitle(f) },
      { label: "Refresh now", icon: "refresh", run: async () => { try { const d = await api("POST", `/api/feeds/${id}/refresh`); d.error ? toast(d.error, { error: true }) : toast(`${d.added} new`); await refreshCounts(); if (isActive("feed", id)) loadItems(); } catch (e) { fail(e); } } },
      { label: "Mark all as read", icon: "check-check", run: async () => { await api("POST", "/api/mark-all-read", { feed_id: id }); await refreshCounts(); loadItems(); } },
      { label: "Settings…", icon: "settings", run: () => feedSettings(id) },
      { label: "Move to…", icon: "folder", run: () => moveDialog("feed", id) },
      "-",
      ...(f.site_url ? [{ label: "Open website", icon: "external", run: () => window.open(f.site_url, "_blank", "noopener") }] : []),
      { label: "Unsubscribe", icon: "trash", danger: true, run: () => unsubscribe(id) },
    ]);
  }

  async function unsubscribe(id) {
    const f = feedById(id);
    if (!(await confirmDialog("Unsubscribe?", `Remove <b>${esc(feedTitle(f))}</b> and its articles? Starred articles from this feed will be deleted too.`, { ok: "Unsubscribe", danger: true }))) return;
    try {
      await api("DELETE", `/api/feeds/${id}`);
      await refreshCounts();
      if (isActive("feed", id)) setView({ type: "smart", id: "all" }); else loadItems();
      toast("Unsubscribed");
    } catch (e) { fail(e); }
  }

  function folderMenu(anchor, id) {
    const fo = folderById(id); if (!fo) return;
    openPopover(anchor, [
      { header: fo.name },
      { label: "Mark all as read", icon: "check-check", run: async () => { await api("POST", "/api/mark-all-read", { folder_id: id }); await refreshCounts(); loadItems(); } },
      { label: "New subfolder…", icon: "folder-plus", run: () => folderDialog(null, id) },
      { label: "Rename…", icon: "edit", run: () => folderDialog(id) },
      { label: "Move to…", icon: "folder", run: () => moveDialog("folder", id) },
      { label: "Add subscription here…", icon: "plus", run: () => { S.view = { type: "folder", id }; addModal(); } },
      "-",
      { label: "Delete folder", icon: "trash", danger: true, run: () => deleteFolder(id) },
    ]);
  }

  function folderDialog(id, parentId = 0) {
    const fo = id ? folderById(id) : null;
    modal({
      title: fo ? "Rename folder" : "New folder",
      body: `<label>Name<input name="name" value="${esc(fo ? fo.name : "")}" placeholder="e.g. Open source"></label>
        ${fo ? "" : `<label>Inside<select name="parent">${folderOptions(parentId)}</select></label>`}`,
      actions: [{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: fo ? "Rename" : "Create folder", primary: true, run: async (m) => {
        const name = $("[name=name]", m.body).value.trim(); if (!name) throw new Error("Give the folder a name");
        if (fo) await api("PATCH", `/api/folders/${id}`, { name });
        else await api("POST", "/api/folders", { name, parent_id: +$("[name=parent]", m.body).value || null });
        await refreshCounts();
        toast(fo ? "Folder renamed" : `Folder “${name}” created — drag feeds onto it`);
      } }],
    });
  }

  function moveDialog(type, id) {
    const cur = type === "feed" ? feedById(id)?.folder_id : folderById(id)?.parent_id;
    modal({
      title: type === "feed" ? `Move “${feedTitle(feedById(id))}”` : `Move “${folderById(id)?.name}”`,
      body: `<label>Destination folder<select name="dest">${folderOptions(cur || 0, type === "folder" ? id : null)}</select></label>`,
      actions: [{ label: "Cancel", ghost: true, busy: false, run: () => {} }, { label: "Move", primary: true, run: async (m) => {
        const dest = +$("[name=dest]", m.body).value;
        if (type === "feed") await moveFeed(id, dest); else await moveFolder(id, dest);
      } }],
    });
  }

  async function deleteFolder(id) {
    const fo = folderById(id);
    const r = await confirmDialog("Delete folder?", `What should happen to the subscriptions inside <b>${esc(fo.name)}</b>?`, { ok: "Delete folder & feeds", danger: true, extra: { label: "Keep feeds", value: "keep" } });
    if (!r) return;
    try {
      await api("DELETE", `/api/folders/${id}${r === true ? "?delete_feeds=1" : ""}`);
      await refreshCounts();
      if (isActive("folder", id)) setView({ type: "smart", id: "all" }); else loadItems();
      toast("Folder deleted");
    } catch (e) { fail(e); }
  }

  function feedSettings(id) {
    const f = feedById(id); if (!f) return;
    let cfg = {}; try { cfg = JSON.parse(f.config || "{}"); } catch (e) { /* ignore */ }
    const kindLabel = { rss: "RSS / Atom feed", github: "GitHub repository", hackernews: "Hacker News", apache: "Mailing list", arxiv: "arXiv" }[f.kind] || f.kind;
    let extra = "";
    if (f.kind === "github") extra = `<fieldset><legend>Follow</legend><div class="checks">
        <label class="check"><input type="checkbox" name="merged_prs" ${cfg.merged_prs ? "checked" : ""}> Merged pull requests</label>
        <label class="check"><input type="checkbox" name="releases" ${cfg.releases ? "checked" : ""}> Releases</label>
        <label class="check"><input type="checkbox" name="issues" ${cfg.issues ? "checked" : ""}> New issues</label>
        <label class="check"><input type="checkbox" name="commits" ${cfg.commits ? "checked" : ""}> Commits</label></div></fieldset>
        <label>Only PRs into branch<input name="branch" value="${esc(cfg.branch || "")}" placeholder="any"></label>`;
    if (f.kind === "hackernews") extra = `<div class="grid2"><label>Minimum points<input name="min_points" type="number" min="0" value="${cfg.min_points || 0}"></label>
        <label>Keywords<input name="query" value="${esc(cfg.query || "")}"></label></div>`;
    if (f.kind === "apache") extra = `<label class="check"><input type="checkbox" name="bots" ${cfg.include_bots ? "checked" : ""}> Include automated Jira / GitHub / CI notification threads</label>`;
    if (f.kind === "arxiv") extra = `<div class="grid2"><label>Categories<input name="cats" value="${esc((cfg.categories || []).join(", "))}"></label>
        <label>Keywords<input name="kw" value="${esc(cfg.keywords || "")}"></label></div>`;
    const m = modal({
      title: "Feed settings",
      body: `
        <div class="grid2"><label>Name<input name="title" value="${esc(f.custom_title)}" placeholder="${esc(f.title || f.url)}"></label>
        <label>Folder<select name="folder">${folderOptions(f.folder_id || 0)}</select></label></div>
        ${f.kind === "rss" ? `<label>Feed URL<input name="url" value="${esc(f.url)}"></label>` : ""}
        ${extra}
        <div class="checks">
          <label class="check"><input type="checkbox" name="full_content" ${f.full_content ? "checked" : ""}> Download full articles</label>
          <label class="check"><input type="checkbox" name="include_in_digest" ${f.include_in_digest ? "checked" : ""}> Include in email digest</label>
          <label class="check"><input type="checkbox" name="paused" ${f.paused ? "checked" : ""}> Pause updates</label>
        </div>
        <label>Hide articles matching <span class="muted small">(regular expression on title/author)</span><input name="filter" value="${esc(f.filter_exclude)}" placeholder="e.g. sponsored|giveaway|^\\[ANNOUNCE\\]"></label>
        <div class="feed-stat">
          <span>Type</span><b>${esc(kindLabel)}</b>
          ${f.site_url ? `<span>Website</span><b><a href="${esc(f.site_url)}" target="_blank" rel="noopener">${esc(host(f.site_url) || f.site_url)}</a></b>` : ""}
          <span>Last fetched</span><b>${f.last_fetched_at ? fullDate(f.last_fetched_at) : "never"}</b>
          <span>Next fetch</span><b>${f.paused ? "paused" : f.next_fetch_at ? fullDate(f.next_fetch_at) : "soon"}</b>
          ${f.last_error ? `<span>Last error</span><b class="err">${esc(f.last_error)}</b>` : ""}
        </div>`,
      actions: [
        { label: "Unsubscribe", ghost: true, busy: false, run: () => unsubscribe(id) },
        "spacer",
        { label: "Cancel", ghost: true, busy: false, run: () => {} },
        { label: "Save", primary: true, run: async (mm) => {
          const v = (n) => $(`[name=${n}]`, mm.body);
          const body = {
            custom_title: v("title").value, folder_id: +v("folder").value || null,
            full_content: v("full_content").checked, include_in_digest: v("include_in_digest").checked, paused: v("paused").checked,
            filter_exclude: v("filter").value,
          };
          if (f.kind === "rss") body.url = v("url").value;
          if (f.kind === "github") body.config = { ...cfg, merged_prs: v("merged_prs").checked, releases: v("releases").checked, issues: v("issues").checked, commits: v("commits").checked, branch: v("branch").value.trim() };
          if (f.kind === "hackernews") body.config = { ...cfg, min_points: +v("min_points").value || 0, query: v("query").value.trim() };
          if (f.kind === "apache") body.config = { ...cfg, include_bots: v("bots").checked };
          if (f.kind === "arxiv") body.config = { ...cfg, categories: v("cats").value.split(/[\s,+]+/).filter(Boolean), keywords: v("kw").value.trim() };
          await api("PATCH", `/api/feeds/${id}`, body);
          await refreshCounts();
          toast("Feed updated");
        } },
      ],
    });
    return m;
  }

  // ------------------------------------------------------------------ list menu, layouts, search
  function setLayout(l) {
    S.layout = l;
    $("#app").dataset.layout = l;
    savePrefs({ view: l });
    const list = $("#items");
    list.className = "items layout-" + l;
    list.innerHTML = "";
    S.items.forEach((it) => list.appendChild(itemEl(it)));
    if (!S.items.length) list.innerHTML = emptyState();
    observeItems();
    renderFilterbar();
  }

  function listMenu(anchor) {
    openPopover(anchor, [
      { header: "Show" },
      { label: "Unread only", checked: S.unreadOnly, run: () => { S.unreadOnly = !S.unreadOnly; savePrefs({ unread_only: S.unreadOnly }); loadItems(); } },
      { label: "Oldest first", checked: !!S.prefs.sort_oldest, run: () => { savePrefs({ sort_oldest: !S.prefs.sort_oldest }); loadItems(); } },
      { header: "Layout" },
      { label: "List", icon: "list", checked: S.layout === "list", kbd: "1", run: () => setLayout("list") },
      { label: "Cards", icon: "cards", checked: S.layout === "cards", kbd: "2", run: () => setLayout("cards") },
      { label: "Magazine", icon: "grid", checked: S.layout === "magazine", kbd: "3", run: () => setLayout("magazine") },
      { header: "Reading" },
      { label: "Swipe actions…", icon: "sliders", run: swipeSettings },
      { label: "Offline reading…", icon: "download", run: offlineSettings },
      { label: "Mark read when opened", checked: !!S.prefs.mark_read_on_open, run: () => savePrefs({ mark_read_on_open: !S.prefs.mark_read_on_open }) },
      { label: "Mark read on scroll", checked: !!S.prefs.mark_read_on_scroll, run: () => { savePrefs({ mark_read_on_scroll: !S.prefs.mark_read_on_scroll }); observeItems(); } },
      { label: "Larger text", icon: "type", run: () => { savePrefs({ font_size: Math.min(28, (S.prefs.font_size || 18) + 1) }); renderReader(); } },
      { label: "Smaller text", icon: "type", run: () => { savePrefs({ font_size: Math.max(13, (S.prefs.font_size || 18) - 1) }); renderReader(); } },
      { label: `Font: ${({ serif: "Serif", sans: "Sans", mono: "Mono" })[S.prefs.font_family || "serif"]} → switch`, icon: "type", run: () => { const order = ["serif", "sans", "mono"]; savePrefs({ font_family: order[(order.indexOf(S.prefs.font_family || "serif") + 1) % 3] }); renderReader(); } },
    ]);
  }

  const SWIPE_CHOICES = [["later", "Read later"], ["archive", "Archive"], ["read", "Mark read / unread"], ["star", "Star"], ["none", "Nothing"]];
  function swipeSettings() {
    const sel = (name, cur) => `<select name="${name}">${SWIPE_CHOICES.map(([v, l]) => `<option value="${v}" ${v === cur ? "selected" : ""}>${l}</option>`).join("")}</select>`;
    modal({
      title: "Swipe actions",
      body: `<p class="hint" style="margin:0">Swipe an article sideways in the list (on touch screens) to act on it without opening it.</p>
        <label>Swipe left ←${sel("swipe_left", S.prefs.swipe_left || "later")}</label>
        <label>Swipe right →${sel("swipe_right", S.prefs.swipe_right || "archive")}</label>`,
      actions: [{ label: "Cancel", ghost: true, busy: false, run: () => {} },
        { label: "Save", primary: true, run: async (m) => { await savePrefs({ swipe_left: $("[name=swipe_left]", m.body).value, swipe_right: $("[name=swipe_right]", m.body).value }); toast("Swipe actions saved"); } }],
    });
  }

  const fmtBytes = (n) => n > 1e9 ? (n / 1e9).toFixed(1) + " GB" : n > 1e6 ? Math.round(n / 1e6) + " MB" : Math.round(n / 1e3) + " KB";
  function offlineSettings() {
    const n = OFF.limit();
    const opts = [[0, "Off"], [50, "50"], [150, "150"], [300, "300"], [500, "500"]];
    const m = modal({
      title: "Offline reading",
      body: `<p class="hint" style="margin:0">This device keeps articles so you can read them with no connection, which is handy in the installed app. It saves everything in <b>Read later</b>, your recent starred articles and the newest unread ones, with the full text. Marking read, starring and archiving work offline and sync when you're back.</p>
        <label>Newest unread articles to keep<select name="limit">${opts.map(([v, l]) => `<option value="${v}" ${v === n ? "selected" : ""}>${l}</option>`).join("")}</select></label>
        <label class="check"><input type="checkbox" name="images" ${OFF.images() ? "checked" : ""}> Save pictures too (uses more space)</label>
        <p class="hint" id="offStatus" style="margin:0">…</p>`,
      actions: [
        { label: "Remove saved articles", ghost: true, run: async () => { await OFF.clearItems(); toast("Saved articles removed from this device"); } },
        { label: "Save", primary: true, run: async (mm) => {
          const lim = +$("[name=limit]", mm.body).value;
          OFF.setLimit(lim); OFF.setImages($("[name=images]", mm.body).checked);
          if (!lim) { await OFF.clearItems(); toast("Offline reading is off"); return; }
          toast("Saving articles for offline reading…");
          await OFF.sync();
          const st = await OFF.status();
          toast(`${st.count} articles available offline`);
        } }],
    });
    OFF.status().then((st) => {
      const el = $("#offStatus", m.body); if (!el) return;
      el.textContent = st.synced ? `${st.count} articles saved · updated ${ago(st.synced / 1000)}${ago(st.synced / 1000) === "now" ? "" : " ago"} · ${fmtBytes(st.bytes)} used${st.queued ? ` · ${st.queued} change${st.queued === 1 ? "" : "s"} waiting to sync` : ""}` : "Nothing saved yet.";
    });
  }

  function openSearch() {
    $("#searchbar").hidden = false;
    const inp = $("#searchInput");
    inp.value = S.q;
    inp.focus(); inp.select();
  }
  function closeSearch() {
    $("#searchbar").hidden = true;
    if (S.q) { S.q = ""; loadItems(); syncURL(); }
  }

  function helpModal() {
    const k = (keys, label) => `<div><span>${label}</span><span>${keys.split(" ").map((x) => `<kbd>${esc(x)}</kbd>`).join(" ")}</span></div>`;
    modal({ title: "Keyboard shortcuts", wide: true, body: `<div class="shortcuts">
      <h4>Navigation</h4>
      ${k("j", "Next article")}${k("k", "Previous article")}${k("Space", "Scroll article / next")}${k("Esc", "Back / close")}
      ${k("g a", "All articles")}${k("g t", "Today")}${k("g s", "Starred")}${k("g l", "Read later")}${k("g n", "Notes")}${k("g e", "Archive")}
      ${k("/", "Search")}${k("u", "Toggle unread only")}
      <h4>Article</h4>
      ${k("m", "Toggle read")}${k("s", "Star")}${k("b", "Read later")}${k("e", "Archive")}${k("v", "Open original")}
      ${k("f", "Full article / feed content")}${k("c", "Load comments")}${k("z", "Wide reading")}${k("Shift S", "Share with your notes")}
      <h4>General</h4>
      ${k("a", "Add subscription")}${k("Shift L", "Save a link")}${k("r", "Refresh")}${k("Shift A", "Mark all read")}
      ${k("1 2 3", "List / cards / magazine")}${k("t", "Cycle theme")}${k("[", "Toggle sidebar")}${k("?", "This help")}
    </div>` });
  }

  // ------------------------------------------------------------------ events
  function bindUI() {
    document.addEventListener("click", (e) => {
      const a = e.target.closest("[data-action]");
      if (!a) return;
      const act = a.dataset.action;
      const it = S.current;
      const handlers = {
        add: () => addModal(), "save-link": saveLinkModal, "new-folder": () => folderDialog(null, S.view.type === "folder" ? S.view.id : 0),
        "cycle-theme": cycleTheme, help: helpModal, "open-sidebar": openSidebar, "close-sidebar": closeSidebar,
        search: openSearch, "close-search": closeSearch, refresh: refreshAll, "mark-all": () => markAll(a), "list-menu": () => listMenu(a),
        back: closeReader, prev: () => step(-1), next: () => step(1),
        star: () => toggleStar(it), later: () => toggleLater(it), archive: () => toggleArchive(it), "toggle-read": () => setRead(it, !it.read),
        "item-menu": () => itemMenu(a), full: () => (it.full_content ? (S.mode = "full", renderReader()) : fetchFull()),
        comments: loadComments, "show-all": () => { S.unreadOnly = false; loadItems(); },
        notes: () => NOTES && NOTES.toggle(), share: shareModal, focus: toggleFocus,
        "via-menu": () => openPopover(a, [
          { label: "Fetch directly again", icon: "refresh", run: () => fetchFull("direct") },
          { label: "Via archive.ph", icon: "archive", run: () => fetchFull("archive.ph") },
          { label: "Via Wayback Machine", icon: "archive", run: () => fetchFull("wayback") },
          "-",
          { label: "Open on archive.ph", icon: "external", run: () => window.open("https://archive.ph/newest/" + S.current.url, "_blank", "noopener") },
        ]),
      };
      if (handlers[act]) { e.preventDefault(); handlers[act](); }
    });
    // list clicks
    $("#items").addEventListener("click", (e) => {
      const card = e.target.closest("[data-card]");
      const el = e.target.closest(".item");
      if (!el) return;
      const it = S.items.find((x) => x.id === +el.dataset.id);
      if (card) { e.stopPropagation(); ({ star: toggleStar, later: toggleLater, archive: toggleArchive })[card.dataset.card](it); return; }
      if (Date.now() - lastSwipe < 450) return;
      if (e.target.closest("a")) return;
      select(+el.dataset.id);
    });
    $("#items").addEventListener("auxclick", (e) => {
      const el = e.target.closest(".item"); if (!el || e.button !== 1) return;
      const it = S.items.find((x) => x.id === +el.dataset.id); if (it && it.url) { window.open(it.url, "_blank", "noopener"); setRead(it, true); }
    });
    $("#reader").addEventListener("click", (e) => {
      const m = e.target.closest("[data-mode]");
      if (m) {
        const mode = m.dataset.mode;
        if (mode === "full" && !S.current.full_content) { fetchFull(); return; }
        S.mode = mode; renderReader(); return;
      }
      const a = e.target.closest('.content a[href^="#"]');
      if (a) {
        e.preventDefault();
        const t = document.getElementById(decodeURIComponent(a.getAttribute("href").slice(1)));
        if (t) { t.scrollIntoView({ behavior: "smooth", block: "center" }); t.classList.remove("flash"); void t.offsetWidth; t.classList.add("flash"); }
        return;
      }
      const g = e.target.closest("[data-goto-feed]");
      if (g) { e.preventDefault(); setView({ type: "feed", id: +g.dataset.gotoFeed }); return; }
      const t = e.target.closest("[data-ctoggle]");
      if (t) { const c = t.closest(".comment"); c.classList.toggle("collapsed"); t.textContent = c.classList.contains("collapsed") ? "[+]" : "[–]"; }
    });
    $$("[data-filter]").forEach((b) => b.addEventListener("click", () => { S.unreadOnly = b.dataset.filter === "unread"; savePrefs({ unread_only: S.unreadOnly }); loadItems(); }));
    $$("button[data-layout]").forEach((b) => b.addEventListener("click", () => setLayout(b.dataset.layout)));
    $("#searchInput").addEventListener("input", debounce((e) => { S.q = e.target.value.trim(); loadItems(); syncURL(true); }, 280));
    $("#searchInput").addEventListener("keydown", (e) => { if (e.key === "Escape") { e.stopPropagation(); closeSearch(); e.target.blur(); } if (e.key === "Enter") e.target.blur(); });
    addEventListener("popstate", onPopState);
    bindSwipe();

    // swipe right on reader (mobile) to go back
    let sx = null, sy = null;
    const rp = $("#readerPane");
    rp.addEventListener("touchstart", (e) => { sx = e.touches[0].clientX; sy = e.touches[0].clientY; }, { passive: true });
    rp.addEventListener("touchend", (e) => {
      if (sx === null) return;
      const dx = e.changedTouches[0].clientX - sx, dy = Math.abs(e.changedTouches[0].clientY - sy);
      if (sx < 40 && dx > 80 && dy < 60 && isNarrow()) closeReader();
      sx = null;
    }, { passive: true });

    // keyboard
    let gPending = false;
    document.addEventListener("keydown", (e) => {
      if (e.target.matches("input, textarea, select") || e.metaKey || e.ctrlKey || e.altKey) return;
      if ($("#modalRoot").children.length) return;
      const it = S.current;
      if (gPending) {
        gPending = false;
        const map = { a: "all", t: "today", s: "starred", l: "later", u: "unread", e: "archive", n: "notes" };
        if (map[e.key]) { setView({ type: "smart", id: map[e.key] }); e.preventDefault(); }
        return;
      }
      const sc = $(".reader-scroll");
      switch (e.key) {
        case "j": case "ArrowDown": if (e.key === "ArrowDown" && sc && document.activeElement !== document.body) return; step(1); break;
        case "k": case "ArrowUp": if (e.key === "ArrowUp" && sc && document.activeElement !== document.body) return; step(-1); break;
        case "n": step(1); break;
        case "p": step(-1); break;
        case " ":
          if (sc && sc.scrollTop + sc.clientHeight < sc.scrollHeight - 8) { sc.scrollBy({ top: sc.clientHeight * 0.85 * (e.shiftKey ? -1 : 1), behavior: "smooth" }); }
          else step(e.shiftKey ? -1 : 1);
          break;
        case "s": toggleStar(it); break;
        case "b": toggleLater(it); break;
        case "e": toggleArchive(it); break;
        case "m": it && setRead(it, !it.read); break;
        case "v": case "o": if (it && it.url) window.open(it.url, "_blank", "noopener"); break;
        case "Enter": if (!it && S.items.length) select(S.items[0].id); break;
        case "f": if (it) { if (S.mode === "full") { S.mode = "feed"; renderReader(); } else if (it.full_content) { S.mode = "full"; renderReader(); } else fetchFull(); } break;
        case "c": loadComments(); break;
        case "r": refreshAll(); break;
        case "A": markAll(); break;
        case "a": addModal(); break;
        case "L": saveLinkModal(); break;
        case "u": S.unreadOnly = !S.unreadOnly; loadItems(); break;
        case "/": openSearch(); break;
        case "t": cycleTheme(); break;
        case "1": setLayout("list"); break;
        case "2": setLayout("cards"); break;
        case "3": setLayout("magazine"); break;
        case "[": $("#app").classList.toggle("sb-open"); break;
        case "z": toggleFocus(); break;
        case "S": shareModal(); break;
        case "?": helpModal(); break;
        case "g": gPending = true; setTimeout(() => (gPending = false), 1200); break;
        case "Escape":
          closePopover();
          if (isNarrow() && $("#app").dataset.pane === "reader") closeReader();
          else if (!$("#searchbar").hidden) closeSearch();
          closeSidebar();
          break;
        default: return;
      }
      e.preventDefault();
    });
  }

  // ------------------------------------------------------------------ swipe (touch)
  // Swiping an article sideways runs the action chosen in the swipe settings
  // (default: left = Read later, right = Archive).
  let lastSwipe = 0;
  const SWIPE = {
    later: (it) => [it.later ? "Remove" : "Read later", "bookmark"],
    archive: (it) => [it.archived ? "Unarchive" : "Archive", it.archived ? "inbox" : "archive"],
    read: (it) => [it.read ? "Unread" : "Read", it.read ? "dot" : "check"],
    star: (it) => [it.starred ? "Unstar" : "Star", "star"],
  };
  const runSwipe = (action, it) => ({ later: toggleLater, archive: toggleArchive, star: toggleStar, read: (x) => setRead(x, !x.read) })[action](it);
  function bindSwipe() {
    const list = $("#items");
    let st = null;
    list.addEventListener("touchstart", (e) => {
      st = null;
      const el = e.touches.length === 1 && e.target.closest(".item");
      if (!el || e.target.closest("a, button")) return;
      st = { el, x: e.touches[0].clientX, y: e.touches[0].clientY, dx: 0, on: false };
    }, { passive: true });
    list.addEventListener("touchmove", (e) => {
      if (!st) return;
      const t = e.touches[0], dx = t.clientX - st.x, dy = t.clientY - st.y;
      if (!st.on) {
        if (Math.abs(dx) < 12 && Math.abs(dy) < 12) return;
        if (Math.abs(dx) < Math.abs(dy) * 1.5) { st = null; return; } // vertical: let it scroll
        st.it = S.items.find((x) => x.id === +st.el.dataset.id);
        if (!st.it) { st = null; return; }
        st.on = true;
        const u = document.createElement("div");
        u.className = "swipe-under";
        Object.assign(u.style, { top: st.el.offsetTop + "px", left: st.el.offsetLeft + "px", width: st.el.offsetWidth + "px", height: st.el.offsetHeight + "px" });
        st.el.before(u);
        st.under = u;
        st.el.classList.add("swiping");
      }
      e.preventDefault();
      const action = (dx < 0 ? S.prefs.swipe_left : S.prefs.swipe_right) || "none";
      const usable = !!SWIPE[action];
      const w = st.el.offsetWidth, threshold = Math.min(110, w * 0.3);
      st.el.style.transform = `translateX(${usable ? dx : dx * 0.15}px)`;
      const key = action + (dx < 0 ? "L" : "R");
      if (key !== st.key) {
        st.key = key;
        st.under.className = `swipe-under ${dx < 0 ? "from-right" : "from-left"} act-${action}`;
        if (usable) { const [label, ic] = SWIPE[action](st.it); st.under.innerHTML = `<span class="sw">${icon(ic)}<b>${label}</b></span>`; }
        else st.under.innerHTML = "";
      }
      const armed = usable && Math.abs(dx) > threshold;
      if (armed !== st.armed) { st.armed = armed; st.under.classList.toggle("armed", armed); if (armed && navigator.vibrate) navigator.vibrate(8); }
      st.dx = dx; st.action = action;
    }, { passive: false });
    const end = (e) => {
      const s = st; st = null;
      if (!s || !s.on) return;
      lastSwipe = Date.now();
      const { el, under, it, action, dx } = s;
      const go = s.armed && e.type === "touchend";
      const after = { ...it, ...({ later: { later: !it.later }, archive: { archived: !it.archived }, star: { starred: !it.starred }, read: {} })[action] || {} };
      const leaves = go && !belongs(after);
      el.style.transition = "transform .2s var(--ease)";
      el.style.transform = leaves ? `translateX(${dx < 0 ? -110 : 110}%)` : "";
      setTimeout(() => {
        under.remove();
        el.classList.remove("swiping");
        el.style.transition = ""; if (!leaves) el.style.transform = "";
        if (go) runSwipe(action, it);
      }, 200);
    };
    list.addEventListener("touchend", end);
    list.addEventListener("touchcancel", end);
  }

  // periodic background refresh of counts
  function startPolling() {
    let lastAll = S.counts.all;
    setInterval(async () => {
      if (document.hidden) return;
      try {
        await refreshCounts();
        if (S.counts.all > lastAll && !S.q) {
          const n = S.counts.all - lastAll;
          toast(`${n} new article${n === 1 ? "" : "s"}`, { action: "Show", onAction: () => loadItems() });
        }
        lastAll = S.counts.all;
      } catch (e) { /* offline */ }
    }, 120000);
  }

  // ------------------------------------------------------------------ init
  async function init() {
    try { await bootstrap(); } catch (e) { fail(e); return; }
    applyTheme(S.prefs.theme || "system");
    S.layout = S.prefs.view || "list";
    $("#app").dataset.layout = S.layout;
    try { if (localStorage.getItem("focus")) $("#app").classList.add("focus"); } catch (e) { /* */ }
    S.unreadOnly = !!S.prefs.unread_only;
    const item = readURL();
    if (S.q) { $("#searchbar").hidden = false; $("#searchInput").value = S.q; }
    renderNav();
    bindNav();
    bindUI();
    setupObservers();
    await loadItems();
    if (item) { S.selectedId = item; select(item, { push: false }); }
    startPolling();
    startOffline();
  }

  function startOffline() {
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
    addEventListener("online", backOnline);
    addEventListener("offline", () => { setOffline(true); toast("You're offline. Showing articles saved on this device."); });
    if (!navigator.onLine) setOffline(true);
    // Signing out removes this account's articles from the device.
    const out = $('form[action="/logout"]');
    if (out) out.addEventListener("submit", (e) => { e.preventDefault(); OFF.wipe().finally(() => out.submit()); });
    let last = 0;
    const tick = () => { if (!document.hidden && navigator.onLine && Date.now() - last > 10 * 60000) { last = Date.now(); OFF.flush().then(() => OFF.sync()); } };
    setTimeout(tick, 4000);
    setInterval(tick, 60000);
    document.addEventListener("visibilitychange", tick);
  }
  init();
})();
