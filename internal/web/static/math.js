/* Typesets LaTeX with the bundled KaTeX (loaded on first use). Used by the
   reader (app.js) and the public share page. */
// Papers from arXiv carry MathML with the LaTeX source in alttext: KaTeX
// renders that, and if a paper uses a macro KaTeX doesn't know, the
// browser's own MathML rendering stays. Titles and abstracts from arXiv
// use $...$, which is typeset in place (left as typed if it doesn't parse).
window.FRMath = (() => {
  "use strict";
  const ver = ((document.currentScript || {}).src || "").split("v=")[1] || "";
  let loading = null;
  function load() {
    if (window.katex) return Promise.resolve(window.katex);
    return loading || (loading = new Promise((ok, no) => {
      const css = document.createElement("link");
      css.rel = "stylesheet"; css.href = "/static/katex/katex.min.css?v=" + ver;
      const js = document.createElement("script");
      js.src = "/static/katex/katex.min.js?v=" + ver;
      js.onload = () => ok(window.katex);
      js.onerror = () => { loading = null; js.remove(); no(new Error("KaTeX didn't load")); };
      document.head.append(css, js);
    }));
  }
  // Only stand-ins that are safe whatever the author meant.
  const SAFE = { "\\mathbbm": "\\mathbb", "\\textsc": "\\text", "\\nicefrac": "{}^{#1}\\!/_{#2}" };
  // Abstracts have no MathML to fall back on, so also guess common shorthands.
  const LOOSE = { ...SAFE, "\\R": "\\mathbb{R}", "\\N": "\\mathbb{N}", "\\Z": "\\mathbb{Z}", "\\E": "\\mathbb{E}",
    "\\argmax": "\\operatorname*{arg\\,max}", "\\argmin": "\\operatorname*{arg\\,min}" };
  // \href and \url become ordinary links, only to web/mail addresses (so
  // never javascript: or data:). Everything else KaTeX gates stays off.
  const linkOK = (c) => (c.command === "\\href" || c.command === "\\url") && ["http", "https", "mailto"].includes(c.protocol);
  function render(k, tex, display, macros) {
    const el = document.createElement("span");
    k.render(tex, el, { displayMode: display, throwOnError: true, strict: "ignore", output: "html", macros: { ...macros }, trust: linkOK });
    for (const a of el.querySelectorAll("a")) { a.target = "_blank"; a.rel = "nofollow noopener noreferrer"; }
    el.setAttribute("role", "img");
    el.setAttribute("aria-label", tex);
    return el;
  }
  const DELIM = /\$\$([^$]+?)\$\$|\\\[([\s\S]+?)\\\]|\\\(([\s\S]+?)\\\)|\$(?=\S)((?:\\\$|[^$\n])+?)(?<=\S)\$(?!\d)/g;
  const TEXT_HINT = /\$|\\\(|\\\[/;
  function inText(root, k) {
    const nodes = [];
    const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
      acceptNode: (n) => TEXT_HINT.test(n.data) && !n.parentElement.closest("code, pre, .katex, math, textarea") ? 1 : 3,
    });
    while (walk.nextNode()) nodes.push(walk.currentNode);
    for (const n of nodes) {
      const s = n.data; let last = 0, m, frag = null;
      DELIM.lastIndex = 0;
      while ((m = DELIM.exec(s))) {
        const display = m[1] != null || m[2] != null;
        const tex = m[1] ?? m[2] ?? m[3] ?? m[4];
        let el;
        try { el = render(k, tex, display, LOOSE); } catch (e) { continue; }
        frag = frag || document.createDocumentFragment();
        frag.append(s.slice(last, m.index), el);
        last = DELIM.lastIndex;
      }
      if (frag) { frag.append(s.slice(last)); n.replaceWith(frag); }
    }
  }
  // MathML from arXiv papers; long papers are done in slices so the page
  // stays responsive.
  function inMathML(root, k, list, i = 0, done = () => {}) {
    const end = Math.min(list.length, i + 120);
    for (; i < end; i++) {
      const m = list[i];
      if (!m.isConnected && root.isConnected) continue;
      try { m.replaceWith(render(k, m.getAttribute("alttext"), m.getAttribute("display") === "block", SAFE)); }
      catch (e) { m.classList.add("mathml"); }
    }
    if (i < list.length && root.isConnected) requestAnimationFrame(() => inMathML(root, k, list, i, done));
    else done();
  }
  // typeset(root, {text}) renders formulas under root. text: also look for
  // $...$ in plain text (only for sources known to use it).
  async function typeset(root, { text = false } = {}) {
    const maths = [...root.querySelectorAll("math[alttext]")];
    if (!maths.length && !(text && TEXT_HINT.test(root.textContent))) return;
    let k;
    try { k = await load(); } catch (e) { return; } // MathML / plain text stay
    if (text) inText(root, k);
    // Resolves once every formula is done, so callers can rely on the text.
    if (maths.length) await new Promise((ok) => inMathML(root, k, maths, 0, ok));
  }
  return { typeset };
})();
