/* Highlights and comments on an article ("notes"), used by the reader and by
   the public share page.

   A note remembers the text it quotes plus a little context on either side
   and its rough position, not DOM paths, so it finds its place again after
   the article is re-fetched, rendered with formulas, or slightly edited.
   Formulas (KaTeX / MathML) are left out of the text entirely, so the same
   article reads the same whether or not they have been typeset yet.

   Comments are plain text. They're formatted here by escaping everything and
   adding a few tags of our own (bold, italic, code, links), never by parsing
   what someone typed as HTML. */
window.FRNotes = (() => {
  "use strict";

  const COLORS = ["yellow", "green", "blue", "pink", "purple"];
  const SKIP = "math, .katex, script, style, .nt-ui";
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const icon = (name) => `<svg><use href="#i-${name}"/></svg>`;
  const el = (h) => { const t = document.createElement("template"); t.innerHTML = h.trim(); return t.content.firstElementChild; };
  const clip = (s, n) => (s.length > n ? s.slice(0, n - 1).trimEnd() + "…" : s);

  function ago(ts) {
    const d = Date.now() / 1000 - ts;
    if (d < 60) return "just now";
    if (d < 3600) return Math.floor(d / 60) + "m";
    if (d < 86400) return Math.floor(d / 3600) + "h";
    if (d < 86400 * 7) return Math.floor(d / 86400) + "d";
    return new Date(ts * 1000).toLocaleDateString(undefined, { month: "short", day: "numeric", year: d > 86400 * 300 ? "numeric" : undefined });
  }
  const fullDate = (ts) => new Date(ts * 1000).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  function hue(name) { let h = 0; for (const c of String(name)) h = (h * 31 + c.codePointAt(0)) % 360; return h; }
  const avatar = (name) => `<span class="nt-av" style="--h:${hue(name)}" aria-hidden="true">${esc((String(name).trim()[0] || "?").toUpperCase())}</span>`;

  // ---- comment text → a little formatting, safely ----
  const URL_RE = /(https?:\/\/[^\s<>"'`]*[^\s<>"'`.,;:!?)\]}])/;
  function fmt(s) {
    let out = "";
    for (const part of String(s).split(/(`[^`\n]+`)/)) {
      if (/^`[^`\n]+`$/.test(part)) { out += `<code>${esc(part.slice(1, -1))}</code>`; continue; }
      part.split(URL_RE).forEach((g, i) => {
        if (i % 2) { out += `<a href="${esc(g)}" title="${esc(g)}" target="_blank" rel="nofollow noopener noreferrer ugc">${esc(clip(g.replace(/^https?:\/\/(www\.)?/, ""), 48))}</a>`; return; }
        out += esc(g)
          .replace(/\*\*(?=\S)([^*\n]*?\S)\*\*/g, "<b>$1</b>")
          .replace(/(^|[\s(])[*_](?=\S)([^*_\n]*?\S)[*_](?=[\s).,;:!?]|$)/g, "$1<i>$2</i>");
      });
    }
    return out;
  }

  // ---- the article's text, with formulas left out ----
  function model(root) {
    const nodes = [], starts = [];
    let len = 0;
    const w = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, {
      acceptNode: (n) => (n.nodeType === 1 ? (n.matches(SKIP) ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_SKIP) : NodeFilter.FILTER_ACCEPT),
    });
    while (w.nextNode()) { const n = w.currentNode; nodes.push(n); starts.push(len); len += n.data.length; }
    return { nodes, starts, len };
  }
  const isWS = (c) => c === 32 || (c >= 9 && c <= 13) || c === 160 || c === 0x85 || c === 0x1680 ||
    (c >= 0x2000 && c <= 0x200a) || c === 0x2028 || c === 0x2029 || c === 0x202f || c === 0x205f || c === 0x3000;
  // Whitespace collapsed to single spaces, with maps both ways to the raw text.
  function flatten(m) {
    const raw = m.nodes.map((n) => n.data).join("");
    const n2r = new Int32Array(raw.length + 1), r2n = new Int32Array(raw.length + 1);
    const out = [];
    let j = 0, ws = true;
    for (let i = 0; i < raw.length; i++) {
      r2n[i] = j;
      if (isWS(raw.charCodeAt(i))) { if (ws) continue; ws = true; out.push(" "); }
      else { ws = false; out.push(raw[i]); }
      n2r[j++] = i;
    }
    r2n[raw.length] = j; n2r[j] = raw.length;
    return { text: out.join(""), n2r, r2n };
  }
  // A boundary point → offset in the raw text (points inside formulas move
  // to the next piece of text).
  function rawOffset(m, node, offset) {
    if (node.nodeType === 3) { const i = m.nodes.indexOf(node); if (i >= 0) return m.starts[i] + Math.min(offset, node.data.length); }
    const r = document.createRange();
    r.setStart(node, offset);
    let lo = 0, hi = m.nodes.length;
    while (lo < hi) { const mid = (lo + hi) >> 1; if (r.comparePoint(m.nodes[mid], 0) < 0) lo = mid + 1; else hi = mid; }
    return lo < m.nodes.length ? m.starts[lo] : m.len;
  }
  function describe(root, range) {
    const all = document.createRange(); all.selectNodeContents(root);
    const r = range.cloneRange();
    if (r.compareBoundaryPoints(Range.START_TO_START, all) < 0) r.setStart(all.startContainer, all.startOffset);
    if (r.compareBoundaryPoints(Range.END_TO_END, all) > 0) r.setEnd(all.endContainer, all.endOffset);
    const m = model(root), t = flatten(m);
    let s = t.r2n[rawOffset(m, r.startContainer, r.startOffset)], e = t.r2n[rawOffset(m, r.endContainer, r.endOffset)];
    while (s < e && t.text[s] === " ") s++;
    while (e > s && t.text[e - 1] === " ") e--;
    if (e <= s) return null;
    // Whole words: a selection that starts or ends mid-word (easy to do on a
    // phone) takes in the rest of the word.
    const word = (c) => !!c && /[\p{L}\p{N}_'’]/u.test(c);
    for (let k = 0; k < 30 && s > 0 && word(t.text[s - 1]) && word(t.text[s]); k++) s--;
    for (let k = 0; k < 30 && e < t.text.length && word(t.text[e]) && word(t.text[e - 1]); k++) e++;
    return { quote: t.text.slice(s, e), prefix: t.text.slice(Math.max(0, s - 32), s), suffix: t.text.slice(e, e + 32), pos: s };
  }
  function score(text, s, e, n) {
    let sc = 0;
    const p = n.prefix || "", x = n.suffix || "";
    for (let a = 1; a <= p.length && text[s - a] === p[p.length - a]; a++) sc++;
    for (let a = 0; a < x.length && text[e + a] === x[a]; a++) sc++;
    if (n.pos >= 0) sc -= Math.min(16, Math.abs(s - n.pos) / 400);
    return sc;
  }
  // Where a note's quote is in the text now: exact match (the best one if it
  // appears several times), else a passage with the same start and end.
  function locate(t, n) {
    const q = n.quote, text = t.text;
    let best = null, top = -Infinity;
    const consider = (s, e) => { const sc = score(text, s, e, n); if (sc > top) { top = sc; best = [s, e]; } };
    for (let i = text.indexOf(q), k = 0; i !== -1 && k < 1000; i = text.indexOf(q, i + 1), k++) consider(i, i + q.length);
    if (best || q.length < 30) return best;
    const head = q.slice(0, 15), tail = q.slice(-15);
    for (let i = text.indexOf(head), k = 0; i !== -1 && k < 300; i = text.indexOf(head, i + 1), k++) {
      const j = text.indexOf(tail, i + head.length);
      if (j !== -1 && j + tail.length - i <= q.length * 1.25 + 20) consider(i, j + tail.length);
    }
    return best;
  }
  function wrap(root, rs, re, make) {
    const m = model(root), marks = [];
    for (let i = 0; i < m.nodes.length; i++) {
      const ns = m.starts[i], ne = ns + m.nodes[i].data.length;
      if (ne <= rs) continue;
      if (ns >= re) break;
      let node = m.nodes[i];
      const a = Math.max(rs, ns) - ns, b = Math.min(re, ne) - ns;
      if (!/\S/.test(node.data.slice(a, b))) continue;
      if (b < node.data.length) node.splitText(b);
      if (a > 0) node = node.splitText(a);
      const mk = make();
      node.replaceWith(mk);
      mk.append(node);
      marks.push(mk);
    }
    return marks;
  }
  function unwrapAll(root) {
    const parents = new Set();
    for (const mk of root.querySelectorAll("mark.nt-hl")) { const p = mk.parentNode; mk.replaceWith(...mk.childNodes); parents.add(p); }
    for (const p of parents) if (p.isConnected) p.normalize();
  }

  // ---- guests: a name and a random key kept in this browser ----
  const store = {
    get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
    set(k, v) { try { localStorage.setItem(k, v); } catch (e) { /* private mode */ } },
  };
  let memKey = "";
  function guestKey() {
    let k = store.get("fr-guest-key") || memKey;
    if (!k) {
      const b = new Uint8Array(24); crypto.getRandomValues(b);
      k = [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
      memKey = k; store.set("fr-guest-key", k);
    }
    return k;
  }

  /* mount({content, article, scroller, host, api, me, label, badges, onCount, toast, typeset})
       content   the article body (.content), where highlights go
       article   its container; the margin column and the comments section live in it
       scroller  the element that scrolls the article
       host      a positioned element that holds the drawer (narrow layouts)
       api       {list, add, edit, del} → promises
       me        {owner, name, canComment, guest} */
  function mount(o) {
    const st = { notes: [], active: 0, pending: null, adding: 0, replyTo: 0, editing: 0, mode: "", drawer: false, sig: "", hiddenMargin: false, threads: [] };
    const me = o.me;
    const coarse = matchMedia("(pointer: coarse)").matches;
    let dead = false;

    o.article.classList.add("nt-article");
    const margin = el(`<div class="nt-margin nt-ui" aria-label="Comments"></div>`);
    o.article.append(margin);
    const general = el(`<section class="nt-general nt-ui"><h3>${icon("message")}<span>${esc(o.label || "Comments")}</span><span class="nt-count"></span></h3><div class="nt-glist"></div><div class="nt-gnew"></div></section>`);
    o.content.after(general);
    const drawer = el(`<aside class="nt-drawer nt-ui" aria-label="Comments" hidden>
      <div class="nt-dhead"><b>${esc(o.label || "Comments")}</b><span class="nt-count"></span><span class="grow"></span>
        <button class="icon-btn" data-nt="close" title="Close">${icon("x")}</button></div>
      <div class="nt-dlist"></div></aside>`);
    o.host.append(drawer);
    const tool = el(`<div class="nt-tool nt-ui" role="toolbar" hidden></div>`);
    document.body.append(tool);
    // Clicking the toolbar mustn't clear the selection it acts on.
    tool.addEventListener("mousedown", (e) => e.preventDefault());

    // ---- data ----
    const byId = (id) => st.notes.find((n) => n.id === id);
    function threads() {
      const kids = new Map();
      for (const n of st.notes) if (n.parent_id) { if (!kids.has(n.parent_id)) kids.set(n.parent_id, []); kids.get(n.parent_id).push(n); }
      return st.notes.filter((n) => !n.parent_id).map((n) => ({ n, replies: kids.get(n.id) || [], marks: [], range: null }));
    }
    const hasTalk = (th) => !!(th.n.body || th.replies.length);
    async function load(quiet) {
      let d;
      try { d = await o.api.list(); } catch (e) { if (!quiet) o.toast(e.message, true); return; }
      if (dead) return;
      const sig = JSON.stringify(d.notes);
      if (sig === st.sig) return;
      st.sig = sig;
      st.notes = d.notes;
      if (d.allow_comments === false && !me.owner) me.canComment = false;
      paint();
    }
    async function call(p, okMsg) {
      try { const r = await p; if (okMsg) o.toast(okMsg); return r; }
      catch (e) { o.toast(e.message, true); return null; }
    }
    function upsert(n) {
      const i = st.notes.findIndex((x) => x.id === n.id);
      if (i >= 0) st.notes[i] = n; else st.notes.push(n);
      st.sig = "";
    }
    function remove(id) { st.notes = st.notes.filter((n) => n.id !== id && n.parent_id !== id); st.sig = ""; }

    // ---- highlights ----
    function paint() {
      if (dead) return;
      const keep = saveDrafts();
      unwrapAll(o.content);
      const ths = threads();
      const t = flatten(model(o.content));
      const toRaw = (r) => [t.n2r[r[0]], t.n2r[r[1] - 1] + 1];
      for (const th of ths) if (th.n.quote) { const r = locate(t, th.n); th.range = r && toRaw(r); }
      if (st.pending) { const r = locate(t, st.pending); st.pending.range = r && toRaw(r); if (!r) st.pending = null; }
      for (const th of ths) {
        if (!th.range) continue;
        const n = th.n;
        th.marks = wrap(o.content, th.range[0], th.range[1], () => {
          const mk = document.createElement("mark");
          mk.className = "nt-hl" + (hasTalk(th) ? " talk" : "") + (st.active === n.id ? " on" : "");
          mk.dataset.n = n.id; mk.dataset.c = n.color || "yellow";
          return mk;
        });
      }
      if (st.pending && st.pending.range) {
        st.pending.marks = wrap(o.content, st.pending.range[0], st.pending.range[1], () => {
          const mk = document.createElement("mark");
          mk.className = "nt-hl pending on"; mk.dataset.c = st.pending.color;
          return mk;
        });
      }
      st.threads = ths;
      render(keep);
    }

    // Active highlight changed, data didn't: no need to re-wrap the text.
    function refresh() {
      for (const mk of o.content.querySelectorAll("mark.nt-hl[data-n]")) mk.classList.toggle("on", +mk.dataset.n === st.active);
      render(saveDrafts());
    }

    // ---- cards ----
    const editable = (n) => n.mine;
    const deletable = (n) => n.mine || me.owner;
    // "Owner" only matters once someone else has joined in.
    const badge = (n) => (n.owner && (o.badges || st.notes.some((x) => !x.owner)) ? `<span class="nt-badge">Owner</span>` : "");
    function msgHTML(n, small) {
      const edited = n.updated_at - n.created_at > 60;
      const tools = (editable(n) && n.body ? `<button class="nt-ibtn" data-nt="edit" data-id="${n.id}" title="Edit">${icon("edit")}</button>` : "") +
        (deletable(n) ? `<button class="nt-ibtn" data-nt="del" data-id="${n.id}" title="Delete">${icon("trash")}</button>` : "");
      const body = st.editing === n.id ? composerHTML("edit", n.id, "Edit comment", "Save") :
        `<div class="nt-body">${fmt(n.body)}${edited ? `<span class="nt-edited"> (edited)</span>` : ""}</div>`;
      return `<div class="nt-msg ${small ? "reply" : ""}" data-msg="${n.id}">
        <div class="nt-head">${avatar(n.author)}<span class="nt-who"><b>${esc(n.author)}</b>${badge(n)}</span>
          <time title="${esc(fullDate(n.created_at))}">${ago(n.created_at)}</time><span class="nt-tools">${tools}</span></div>
        ${body}</div>`;
    }
    function composerHTML(kind, id, ph, label) {
      const needName = !me.owner && me.guest && !store.get("fr-guest-name");
      return `<form class="nt-compose" data-kind="${kind}" data-id="${id || 0}">
        ${needName ? `<input class="nt-name" name="name" placeholder="Your name" maxlength="60" autocomplete="name" required>` : ""}
        <textarea name="body" rows="1" placeholder="${esc(ph)}" maxlength="10000"></textarea>
        <div class="nt-cbar"><span class="nt-hint">${me.guest && !needName ? `as <b>${esc(store.get("fr-guest-name"))}</b> · <button type="button" class="nt-link" data-nt="rename">change</button>` : "**bold** · `code` · $math$"}</span>
          <button type="button" class="btn ghost sm" data-nt="cancel">Cancel</button>
          <button type="submit" class="btn primary sm">${esc(label)}</button></div></form>`;
    }
    function cardHTML(th, where) {
      const n = th.n, active = st.active === n.id || where === "general";
      const quote = n.quote && (where !== "margin" || !th.range)
        ? `<button class="nt-quote" data-nt="go" data-id="${n.id}" ${th.range ? "" : "disabled"}>${esc(clip(n.quote, 240))}</button>${th.range ? "" : `<div class="nt-lost">This passage isn't in the article any more.</div>`}` : "";
      const reps = th.replies;
      // Your own plain highlight, opened: the comment goes on the highlight.
      const adding = me.canComment && (st.adding === n.id || (active && where !== "general" && n.mine && !n.body && !reps.length));
      let inner = "";
      if (n.body || st.editing === n.id) inner += msgHTML(n);
      else if (adding) inner += `<div class="nt-msg"><div class="nt-head">${avatar(n.author)}<span class="nt-who"><b>${esc(n.author)}</b></span></div>${composerHTML("addbody", n.id, "Add a comment", "Comment")}</div>`;
      else inner += `<div class="nt-hlby">${avatar(n.author)}<span><b>${esc(n.author)}</b> highlighted</span><time title="${esc(fullDate(n.created_at))}">${ago(n.created_at)}</time>
        <span class="nt-tools">${deletable(n) ? `<button class="nt-ibtn" data-nt="del" data-id="${n.id}" title="Remove highlight">${icon("trash")}</button>` : ""}</span></div>`;
      if (reps.length) {
        if (active || reps.length <= 1) inner += reps.map((r) => msgHTML(r, true)).join("");
        else inner += msgHTML(reps[0], true) + `<button class="nt-more" data-nt="open" data-id="${n.id}">${reps.length - 1} more ${reps.length - 1 === 1 ? "reply" : "replies"}</button>`;
      }
      if (me.canComment && !adding && st.editing !== n.id) {
        const replying = (active && where !== "general") || st.replyTo === n.id;
        if (replying && (n.body || reps.length || where !== "margin" || st.active === n.id)) inner += composerHTML("reply", n.id, n.body || reps.length ? "Reply…" : "Comment on this highlight…", n.body || reps.length ? "Reply" : "Comment");
        else if (where === "general" || (!active && hasTalk(th))) inner += `<button class="nt-more" data-nt="reply" data-id="${n.id}">Reply</button>`;
      }
      return `<div class="nt-card ${active && where !== "general" ? "active" : ""}" data-t="${n.id}" data-c="${n.color || "yellow"}">${quote}${inner}</div>`;
    }
    function pendingHTML() {
      const p = st.pending;
      const q = st.mode === "margin" ? "" : `<div class="nt-quote static">${esc(clip(p.quote, 240))}</div>`;
      const who = me.owner ? me.name : store.get("fr-guest-name") || "You";
      return `<div class="nt-card active pending" data-t="pending" data-c="${p.color}">${q}
        <div class="nt-msg"><div class="nt-head">${avatar(who)}<span class="nt-who"><b>${esc(who)}</b></span></div>
        ${composerHTML("new", 0, "Add a comment…", "Comment")}</div></div>`;
    }

    function render(keep) {
      const ths = st.threads;
      const anchored = ths.filter((th) => th.range).sort((a, b) => a.range[0] - b.range[0]);
      const loose = ths.filter((th) => !th.range && (th.n.body || th.replies.length));
      // margin (wide) or drawer (narrow)
      const inMargin = st.mode === "margin";
      const marginThs = inMargin ? anchored.filter((th) => hasTalk(th) || st.active === th.n.id || st.adding === th.n.id) : [];
      margin.innerHTML = inMargin ? (st.pending ? pendingHTML() : "") + marginThs.map((th) => cardHTML(th, "margin")).join("") : "";
      margin.hidden = !inMargin || st.hiddenMargin;
      o.article.classList.toggle("nt-shift", inMargin && !st.hiddenMargin && (marginThs.length > 0 || !!st.pending));
      const list = drawer.querySelector(".nt-dlist");
      if (!inMargin) {
        list.innerHTML = (st.pending ? pendingHTML() : "") + anchored.map((th) => cardHTML(th, "drawer")).join("") ||
          `<div class="nt-empty">${icon("edit")}<p>${me.canComment ? (me.owner ? "Select text in the article to highlight it or add a comment." : "Select text in the article to comment on it.") : "No comments on the text yet."}</p></div>`;
      } else list.innerHTML = "";
      // comments on the whole article, and ones whose text has gone
      general.querySelector(".nt-glist").innerHTML = loose.map((th) => cardHTML(th, "general")).join("");
      const gnew = general.querySelector(".nt-gnew");
      if (!gnew.querySelector("form")) gnew.innerHTML = me.canComment ? composerHTML("general", 0, me.owner && !o.badges ? "Add a note about this article…" : "Add a comment about the whole article…", "Comment") : "";
      if (!me.canComment) gnew.innerHTML = me.guest ? `<p class="nt-off">Comments are turned off for this link.</p>` : "";
      const total = st.notes.filter((n) => !n.parent_id).length;
      const talk = st.notes.filter((n) => n.body).length;
      for (const c of document.querySelectorAll(".nt-count")) c.textContent = talk || "";
      general.querySelector(".nt-count").textContent = loose.length ? loose.length : "";
      general.classList.toggle("empty", !loose.length);
      o.onCount && o.onCount(total, talk, st.notes.length);
      for (const b of document.querySelectorAll(".nt-body")) if (b.textContent.includes("$") && o.typeset) o.typeset(b);
      restoreDrafts(keep);
      layout();
    }

    // Keep what someone is typing when the cards are redrawn.
    function saveDrafts() {
      const out = [];
      for (const f of document.querySelectorAll(".nt-compose")) {
        const ta = f.querySelector("textarea");
        out.push({ key: f.dataset.kind + ":" + f.dataset.id, v: ta.value, name: f.querySelector(".nt-name")?.value, focus: document.activeElement === ta, s: ta.selectionStart });
      }
      return out;
    }
    function restoreDrafts(keep) {
      for (const d of keep || []) {
        const f = document.querySelector(`.nt-compose[data-kind="${d.key.split(":")[0]}"][data-id="${d.key.split(":")[1]}"]`);
        if (!f) continue;
        const ta = f.querySelector("textarea");
        ta.value = d.v; grow(ta);
        if (d.name != null && f.querySelector(".nt-name")) f.querySelector(".nt-name").value = d.name;
        if (d.focus) { ta.focus({ preventScroll: true }); try { ta.setSelectionRange(d.s, d.s); } catch (e) { /* */ } }
      }
    }
    const grow = (ta) => { ta.style.height = "auto"; ta.style.height = Math.min(ta.scrollHeight + 2, 320) + "px"; };

    // ---- layout: cards beside their highlights, never overlapping ----
    function decideMode() {
      const need = o.article.getBoundingClientRect().width + 340;
      const mode = o.scroller.clientWidth >= need ? "margin" : "drawer";
      if (mode !== st.mode) {
        st.mode = mode;
        if (mode === "margin") setDrawer(false);
        render(saveDrafts());
      }
    }
    let layoutQueued = false;
    function layout() {
      if (st.mode !== "margin" || layoutQueued) return;
      layoutQueued = true;
      requestAnimationFrame(() => {
        layoutQueued = false;
        if (dead) return;
        const top0 = margin.getBoundingClientRect().top;
        const cards = [...margin.querySelectorAll(".nt-card")].map((c) => {
          const id = c.dataset.t;
          const mk = id === "pending" ? st.pending?.marks?.[0] : o.content.querySelector(`mark.nt-hl[data-n="${id}"]`);
          return { c, y: mk ? mk.getBoundingClientRect().top - top0 - 6 : 0, h: c.offsetHeight, act: c.classList.contains("active") };
        }).sort((a, b) => a.y - b.y);
        const gap = 10;
        let a = cards.findIndex((x) => x.act);
        if (a < 0) a = 0;
        if (cards.length) cards[a].top = Math.max(0, cards[a].y);
        for (let i = a - 1; i >= 0; i--) cards[i].top = Math.min(cards[i].y, cards[i + 1].top - cards[i].h - gap);
        for (let i = a + 1; i < cards.length; i++) cards[i].top = Math.max(cards[i].y, cards[i - 1].top + cards[i - 1].h + gap);
        // Cards pushed above the top shift everything back down.
        const over = cards.length ? Math.min(0, cards[0].top) : 0;
        let bottom = 0;
        for (const x of cards) { x.top -= over; x.c.style.transform = `translateY(${Math.round(x.top)}px)`; bottom = Math.max(bottom, x.top + x.h); }
        margin.style.height = bottom + "px";
      });
    }

    // ---- drawer (narrow layouts) ----
    function setDrawer(open) {
      st.drawer = open && st.mode !== "margin";
      drawer.hidden = !st.drawer;
      o.host.classList.toggle("nt-drawer-open", st.drawer);
    }

    // ---- selection toolbar ----
    let toolFor = null; // {kind:"sel", range, desc} | {kind:"hl", id}
    function hideTool() { tool.hidden = true; toolFor = null; }
    function placeTool(rects) {
      tool.hidden = false;
      const first = rects[0], last = rects[rects.length - 1];
      const tw = tool.offsetWidth, th = tool.offsetHeight;
      const below = coarse || first.top - th - 12 < 56;
      const r = below ? last : first;
      const x = Math.max(8, Math.min(innerWidth - tw - 8, r.left + r.width / 2 - tw / 2));
      const y = below ? r.bottom + 10 : r.top - th - 10;
      tool.style.transform = `translate(${Math.round(x)}px, ${Math.round(Math.min(innerHeight - th - 8, y))}px)`;
    }
    function selToolHTML() {
      const dots = me.owner ? COLORS.map((c) => `<button class="nt-dot" data-nt="hl" data-c="${c}" title="Highlight ${c}"></button>`).join("") + `<span class="nt-sep"></span>` : "";
      return dots + `<button class="nt-tbtn" data-nt="comment">${icon("message")}<span>Comment</span></button>` +
        `<button class="nt-tbtn icon" data-nt="copy" title="Copy">${icon("copy")}</button>`;
    }
    function showSelTool() {
      const sel = getSelection();
      if (!sel.rangeCount || sel.isCollapsed) { if (toolFor && toolFor.kind === "sel") hideTool(); return; }
      const range = sel.getRangeAt(0);
      if (!o.content.contains(sel.anchorNode) || !o.content.contains(sel.focusNode)) { if (toolFor && toolFor.kind === "sel") hideTool(); return; }
      const desc = describe(o.content, range);
      if (!desc || desc.quote.length < 2) return;
      if (!me.owner && !me.canComment) { if (toolFor) hideTool(); return; }
      toolFor = { kind: "sel", range: range.cloneRange(), desc };
      tool.innerHTML = selToolHTML();
      placeTool([...range.getClientRects()].filter((r) => r.width > 0));
    }
    function showHlTool(id) {
      const n = byId(id); if (!n) return;
      const marks = [...o.content.querySelectorAll(`mark.nt-hl[data-n="${id}"]`)];
      if (!marks.length) return;
      toolFor = { kind: "hl", id };
      const dots = n.mine ? COLORS.map((c) => `<button class="nt-dot ${n.color === c ? "on" : ""}" data-nt="recolor" data-c="${c}" title="${c}"></button>`).join("") + `<span class="nt-sep"></span>` : "";
      tool.innerHTML = dots +
        (me.canComment ? `<button class="nt-tbtn" data-nt="hl-comment">${icon("message")}<span>Comment</span></button>` : "") +
        (deletable(n) ? `<button class="nt-tbtn icon" data-nt="hl-del" title="Remove highlight">${icon("trash")}</button>` : "");
      if (!tool.innerHTML) return hideTool();
      placeTool(marks.flatMap((m) => [...m.getClientRects()]));
    }

    // ---- actions ----
    function activate(id, { scrollText = false, scrollCard = true } = {}) {
      st.active = id; st.adding = 0;
      refresh();
      if (st.mode === "drawer" && id) setDrawer(true);
      const card = document.querySelector(`.nt-card[data-t="${id}"]`);
      if (st.mode === "drawer" && card && scrollCard) card.scrollIntoView({ block: "nearest", behavior: "smooth" });
      if (scrollText) {
        const mk = o.content.querySelector(`mark.nt-hl[data-n="${id}"]`);
        if (mk) {
          const sc = o.scroller, r = mk.getBoundingClientRect(), sr = sc.getBoundingClientRect();
          if (r.top < sr.top + 60 || r.bottom > sr.bottom - 40) sc.scrollBy({ top: r.top - sr.top - (st.mode === "drawer" ? 90 : sc.clientHeight / 3), behavior: "smooth" });
        }
      }
    }
    function deactivate() {
      if (!st.active && !st.adding && !st.replyTo) return;
      if (document.querySelector(".nt-compose textarea:focus") || [...document.querySelectorAll(".nt-card.active textarea")].some((t) => t.value.trim())) return;
      st.active = 0; st.adding = 0; st.replyTo = 0;
      refresh();
    }
    async function highlight(color) {
      const d = toolFor && toolFor.desc; if (!d) return;
      getSelection().removeAllRanges(); hideTool();
      const n = await call(o.api.add({ ...d, color }));
      if (n) { upsert(n); paint(); }
    }
    function startComment() {
      const d = toolFor && toolFor.desc; if (!d) return;
      getSelection().removeAllRanges(); hideTool();
      st.pending = { ...d, color: "yellow" };
      st.active = 0; st.adding = 0;
      paint();
      if (st.mode === "drawer") setDrawer(true);
      focusComposer("new", 0);
    }
    function focusComposer(kind, id) {
      requestAnimationFrame(() => {
        const f = document.querySelector(`.nt-compose[data-kind="${kind}"][data-id="${id}"]`);
        if (!f) return;
        if (st.mode === "drawer") f.scrollIntoView({ block: "nearest", behavior: "smooth" });
        (f.querySelector(".nt-name:placeholder-shown") || f.querySelector("textarea")).focus({ preventScroll: st.mode === "margin" });
      });
    }
    async function submit(f) {
      const kind = f.dataset.kind, id = +f.dataset.id;
      const body = f.querySelector("textarea").value.trim();
      const nameIn = f.querySelector(".nt-name");
      const name = (nameIn ? nameIn.value.trim() : store.get("fr-guest-name")) || "";
      if (me.guest && !me.owner && !name) { nameIn && nameIn.focus(); return; }
      if (!body && kind !== "addbody") { f.querySelector("textarea").focus(); return; }
      if (nameIn) store.set("fr-guest-name", name);
      const btn = f.querySelector("[type=submit]");
      btn.disabled = true;
      let n = null;
      if (kind === "new") n = await call(o.api.add({ ...st.pending, marks: undefined, range: undefined, body, name }));
      else if (kind === "reply") n = await call(o.api.add({ parent_id: id, body, name }));
      else if (kind === "general") n = await call(o.api.add({ body, name }));
      else if (kind === "edit" || kind === "addbody") n = await call(o.api.edit(id, { body }));
      if (!n) { btn.disabled = false; return; }
      f.querySelector("textarea").value = "";
      upsert(n);
      if (kind === "new") { st.pending = null; st.active = n.id; }
      if (kind === "addbody" || kind === "edit") { st.adding = 0; st.editing = 0; }
      if (kind === "reply") st.replyTo = 0;
      paint();
    }
    function cancel(f) {
      const kind = f.dataset.kind;
      if (kind === "new") st.pending = null;
      else if (kind === "edit") st.editing = 0;
      else if (kind === "addbody") st.adding = 0;
      else if (kind === "reply") { st.replyTo = 0; if (st.mode === "margin") st.active = 0; }
      else if (kind === "general") { f.querySelector("textarea").value = ""; f.querySelector("textarea").blur(); grow(f.querySelector("textarea")); return; }
      if (kind === "new") paint(); else refresh();
    }
    let delArmed = 0, delTimer;
    async function del(id, btn) {
      if (delArmed !== id) {
        delArmed = id; btn.classList.add("armed"); btn.title = "Click again to delete";
        clearTimeout(delTimer); delTimer = setTimeout(() => { delArmed = 0; btn.classList.remove("armed"); }, 2500);
        return;
      }
      delArmed = 0;
      const ok = await call(o.api.del(id));
      if (ok) { remove(id); if (st.active === id) st.active = 0; paint(); }
    }

    // ---- events ----
    const onClick = (e) => {
      const b = e.target.closest("[data-nt]");
      if (b && (tool.contains(b) || margin.contains(b) || drawer.contains(b) || general.contains(b))) {
        const id = +b.dataset.id || 0;
        switch (b.dataset.nt) {
          case "hl": return highlight(b.dataset.c);
          case "comment": return startComment();
          case "copy": { const q = toolFor?.desc?.quote; hideTool(); if (q) navigator.clipboard?.writeText(q).then(() => o.toast("Copied")); return; }
          case "recolor": { const n = byId(toolFor.id); hideTool(); if (n) call(o.api.edit(n.id, { color: b.dataset.c })).then((x) => { if (x) { upsert(x); paint(); } }); return; }
          case "hl-comment": { const n = byId(toolFor.id); hideTool(); if (!n) return;
            if (n.mine && !n.body) { st.adding = n.id; st.active = n.id; refresh(); if (st.mode === "drawer") setDrawer(true); focusComposer("addbody", n.id); }
            else { activate(n.id); focusComposer("reply", n.id); }
            return; }
          case "hl-del": { const id2 = toolFor.id; hideTool(); call(o.api.del(id2)).then((x) => { if (x) { remove(id2); paint(); } }); return; }
          case "close": return setDrawer(false);
          case "go": return activate(id, { scrollText: true, scrollCard: false });
          case "open": st.replyTo = 0; return activate(id);
          case "reply": st.replyTo = id; refresh(); return focusComposer("reply", id);
          case "edit": st.editing = id; refresh(); { const f = document.querySelector(`.nt-compose[data-kind="edit"][data-id="${id}"] textarea`); if (f) { f.value = byId(id)?.body || ""; grow(f); f.focus(); } } return;
          case "del": return del(id, b);
          case "cancel": return cancel(b.closest("form"));
          case "rename": store.set("fr-guest-name", ""); general.querySelector(".nt-gnew").innerHTML = ""; return refresh();
        }
        return;
      }
      if (tool.contains(e.target)) return;
      const mk = e.target.closest("mark.nt-hl[data-n]");
      if (mk && o.content.contains(mk) && !e.target.closest("a") && getSelection().isCollapsed) {
        const id = +mk.dataset.n, th = st.threads.find((x) => x.n.id === id);
        if (th && hasTalk(th)) { hideTool(); activate(id); }
        else showHlTool(id);
        return;
      }
      const card = e.target.closest(".nt-card[data-t]");
      if (card && (margin.contains(card) || drawer.contains(card))) {
        if (card.dataset.t !== "pending" && st.active !== +card.dataset.t && !e.target.closest("a, button, textarea, input")) activate(+card.dataset.t, { scrollText: true, scrollCard: false });
        return;
      }
      if (toolFor && toolFor.kind === "hl") hideTool();
      if (!e.target.closest(".nt-ui") && getSelection().isCollapsed) deactivate();
    };
    document.addEventListener("click", onClick);
    const onSubmit = (e) => { const f = e.target.closest(".nt-compose"); if (f) { e.preventDefault(); submit(f); } };
    const onKey = (e) => {
      const ta = e.target.closest && e.target.closest(".nt-compose textarea, .nt-compose input");
      if (ta) {
        if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); submit(ta.closest("form")); }
        else if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); cancel(ta.closest("form")); }
        return;
      }
      if (e.key === "Escape" && !tool.hidden) { e.stopPropagation(); hideTool(); }
    };
    const onInput = (e) => { if (e.target.matches(".nt-compose textarea")) { grow(e.target); layout(); } };
    for (const box of [margin, drawer, general]) { box.addEventListener("submit", onSubmit); box.addEventListener("input", onInput); }
    document.addEventListener("keydown", onKey, true);
    let pressing = false, selTimer;
    const onDown = (e) => { if (!tool.contains(e.target)) pressing = e.pointerType === "mouse"; };
    const onUp = () => { if (pressing) { pressing = false; setTimeout(showSelTool, 10); } };
    const onSel = () => { if (pressing) return; clearTimeout(selTimer); selTimer = setTimeout(showSelTool, coarse ? 350 : 180); };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("pointerup", onUp);
    document.addEventListener("selectionchange", onSel);
    const onScroll = () => {
      if (tool.hidden || !toolFor) return;
      if (toolFor.kind === "sel") placeTool([...toolFor.range.getClientRects()].filter((r) => r.width > 0));
      else hideTool();
    };
    o.scroller.addEventListener("scroll", onScroll, { passive: true });
    const ro = new ResizeObserver(() => { decideMode(); layout(); });
    ro.observe(o.scroller); ro.observe(o.content);
    const poll = setInterval(() => { if (!document.hidden) load(true); }, 45000);
    const onVis = () => { if (!document.hidden) load(true); };
    document.addEventListener("visibilitychange", onVis);

    decideMode();
    paint();
    load(true);

    return {
      toggle() {
        if (st.mode === "margin") {
          if (!st.notes.some((n) => n.body)) { general.scrollIntoView({ behavior: "smooth" }); return; }
          st.hiddenMargin = !st.hiddenMargin; render(saveDrafts()); return;
        }
        setDrawer(!st.drawer);
      },
      reload: () => load(true),
      destroy() {
        dead = true;
        document.removeEventListener("click", onClick);
        document.removeEventListener("keydown", onKey, true);
        document.removeEventListener("pointerdown", onDown);
        document.removeEventListener("pointerup", onUp);
        document.removeEventListener("selectionchange", onSel);
        document.removeEventListener("visibilitychange", onVis);
        o.scroller.removeEventListener("scroll", onScroll);
        ro.disconnect(); clearInterval(poll); clearTimeout(selTimer);
        tool.remove(); drawer.remove(); margin.remove(); general.remove();
        o.host.classList.remove("nt-drawer-open");
        if (o.content.isConnected) unwrapAll(o.content);
      },
    };
  }

  return { mount, guestKey, fmt, describe };
})();
