/* The public page for an article shared by link: read it, see the owner's
   highlights and notes, and comment. Guests have no account; their browser
   keeps a random key that lets them edit or delete their own comments. */
(() => {
  "use strict";
  const root = document.getElementById("share");
  if (!root) return;
  const $ = (s, el = document) => el.querySelector(s);
  const d = root.dataset;
  const owner = d.owner === "true";

  async function req(method, path, body) {
    const opt = { method, credentials: "same-origin", headers: { "X-Requested-With": "feedreader", "X-Guest-Key": FRNotes.guestKey() } };
    if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
    let res;
    try { res = await fetch(`/api/s/${encodeURIComponent(d.token)}/notes${path}`, opt); }
    catch (e) { throw new Error("Can't reach the server. Check your connection."); }
    let data = null;
    try { data = await res.json(); } catch (e) { /* empty */ }
    if (!res.ok) throw new Error((data && data.error) || `Request failed (${res.status})`);
    return data;
  }

  const toasts = document.createElement("div");
  toasts.className = "toasts"; toasts.setAttribute("aria-live", "polite");
  document.body.append(toasts);
  function toast(msg, error) {
    const t = document.createElement("div");
    t.className = "toast" + (error ? " error" : "");
    t.textContent = msg;
    toasts.append(t);
    setTimeout(() => t.remove(), error ? 5000 : 2200);
  }

  // Theme: same choices as the reader, remembered in this browser.
  const THEMES = ["system", "light", "dark", "oled"];
  function applyTheme(pref) {
    const resolved = pref === "system" ? (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light") : pref;
    document.documentElement.dataset.theme = resolved;
    document.documentElement.dataset.themePref = pref;
    try { localStorage.setItem("theme", pref); } catch (e) { /* */ }
  }

  // The sharer's avatar in the header.
  const av = $(".share-by .nt-av");
  if (av) {
    const name = av.dataset.name || "?";
    let h = 0; for (const c of name) h = (h * 31 + c.codePointAt(0)) % 360;
    av.style.setProperty("--h", h); av.textContent = name.trim()[0].toUpperCase();
  }

  const sc = $("#shareScroll"), prog = $(".progress", sc);
  sc.addEventListener("scroll", () => {
    const max = sc.scrollHeight - sc.clientHeight;
    prog.style.width = (max > 0 ? (sc.scrollTop / max) * 100 : 0) + "%";
    root.classList.toggle("scrolled", sc.scrollTop > 4);
  }, { passive: true });

  let notes = null;
  root.addEventListener("click", (e) => {
    const a = e.target.closest("[data-action]");
    if (!a) return;
    if (a.dataset.action === "theme") applyTheme(THEMES[(THEMES.indexOf(document.documentElement.dataset.themePref || "system") + 1) % THEMES.length]);
    if (a.dataset.action === "notes" && notes) notes.toggle();
  });
  // Citations and cross-references in papers jump within the page.
  root.addEventListener("click", (e) => {
    const a = e.target.closest('.content a[href^="#"]');
    if (!a) return;
    const t = document.getElementById(decodeURIComponent(a.getAttribute("href").slice(1)));
    if (!t) return;
    e.preventDefault();
    t.scrollIntoView({ behavior: "smooth", block: "center" });
    t.classList.remove("flash"); void t.offsetWidth; t.classList.add("flash");
  });

  // Signed in to this server as someone else: comment under that name.
  try { if (!owner && d.viewer && !localStorage.getItem("fr-guest-name")) localStorage.setItem("fr-guest-name", d.viewer); } catch (e) { /* */ }

  const head = $(".article-head", root), content = $(".content", root);
  const ready = Promise.all([
    FRMath.typeset(head, { text: d.paper === "true" }),
    FRMath.typeset(content, { text: d.textMath === "true" }),
  ]);
  ready.finally(() => {
    notes = FRNotes.mount({
      content, article: $(".article", root), scroller: sc, host: root,
      api: {
        list: () => req("GET", ""),
        add: (b) => req("POST", "", b),
        edit: (id, b) => req("PATCH", "/" + id, b),
        del: (id) => req("DELETE", "/" + id),
      },
      me: { owner, name: owner ? d.ownerName : "", canComment: owner || d.allow === "true", guest: !owner },
      label: "Comments",
      badges: true,
      toast,
      typeset: (el) => FRMath.typeset(el, { text: true }),
    });
  });
})();
