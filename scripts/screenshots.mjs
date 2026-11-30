#!/usr/bin/env node
// Takes README screenshots of a running instance using Chrome's DevTools
// protocol directly (Node 22+, no npm dependencies).
//
//   BASE=http://localhost:8080 USER=demo PASS=demo-password OUT=docs/screenshots node scripts/screenshots.mjs
import { spawn } from "node:child_process";
import { mkdirSync, writeFileSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const BASE = process.env.BASE || "http://localhost:8080";
const USER = process.env.USER_NAME || "demo";
const PASS = process.env.PASS || "demo-password";
const OUT = process.env.OUT || "docs/screenshots";
const CHROME = process.env.CHROME || "google-chrome";
const ONLY = process.env.ONLY || "";
mkdirSync(OUT, { recursive: true });

const port = 9300 + Math.floor(Math.random() * 500);
const profile = mkdtempSync(join(tmpdir(), "shots-"));
const chrome = spawn(CHROME, ["--headless=new", "--disable-gpu", "--hide-scrollbars", "--no-first-run", "--no-default-browser-check",
  `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`, "about:blank"], { stdio: "ignore" });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function targets() {
  for (let i = 0; i < 50; i++) {
    try { return await (await fetch(`http://127.0.0.1:${port}/json`)).json(); } catch { await sleep(200); }
  }
  throw new Error("chrome did not start");
}

class Page {
  constructor(ws) { this.ws = ws; this.id = 0; this.pending = new Map(); this.events = [];
    ws.onmessage = (m) => { const d = JSON.parse(m.data); if (d.id && this.pending.has(d.id)) { const p = this.pending.get(d.id); this.pending.delete(d.id); d.error ? p.reject(new Error(d.error.message)) : p.resolve(d.result); } else this.events.push(d); };
  }
  send(method, params = {}) { const id = ++this.id; this.ws.send(JSON.stringify({ id, method, params })); return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject })); }
  async eval(expr) { const r = await this.send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + " " + (r.exceptionDetails.exception?.description || "")); return r.result.value; }
  async waitFor(expr, ms = 15000) { const t = Date.now(); while (Date.now() - t < ms) { if (await this.eval(`!!(${expr})`)) return; await sleep(150); } throw new Error("timeout waiting for " + expr); }
  async goto(url) { await this.send("Page.navigate", { url }); await sleep(400); await this.waitFor("document.readyState === 'complete'"); }
  async size(w, h, mobile = false) { await this.send("Emulation.setDeviceMetricsOverride", { width: w, height: h, deviceScaleFactor: mobile ? 3 : 2, mobile }); }
  async theme(t) { await this.eval(`(()=>{document.documentElement.dataset.theme=${JSON.stringify(t)};})()`); }
  async shot(name) { await sleep(500); const r = await this.send("Page.captureScreenshot", { format: "png" }); writeFileSync(join(OUT, name + ".png"), Buffer.from(r.data, "base64")); console.log("saved", name); }
}

const want = (n) => !ONLY || ONLY.split(",").includes(n);

try {
  const list = await targets();
  const t = list.find((x) => x.type === "page");
  const ws = new WebSocket(t.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  const p = new Page(ws);
  await p.send("Page.enable"); await p.send("Runtime.enable");

  // Login page (light) before signing in.
  await p.size(1440, 900);
  await p.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "light" }] });
  await p.goto(BASE + "/login");
  if (want("login")) { await p.eval(`localStorage.setItem("theme","light")`); await p.goto(BASE + "/login"); await p.shot("login"); }
  await p.eval(`(()=>{document.querySelector('[name=username]').value=${JSON.stringify(USER)};document.querySelector('[name=password]').value=${JSON.stringify(PASS)};document.querySelector('form').submit();})()`);
  await sleep(800);

  const setPrefs = (patch) => p.eval(`fetch('/api/bootstrap').then(r=>r.json()).then(d=>fetch('/api/prefs',{method:'PUT',headers:{'X-Requested-With':'feedreader','Content-Type':'application/json'},body:JSON.stringify(Object.assign(d.prefs, ${JSON.stringify(patch)}))}))`);
  const firstItem = async (q) => p.eval(`fetch('/api/items?${q}&limit=1').then(r=>r.json()).then(d=>d.items[0]&&d.items[0].id)`);
  const feedId = (kind) => p.eval(`fetch('/api/bootstrap').then(r=>r.json()).then(d=>(d.feeds.find(f=>f.kind===${JSON.stringify(kind)})||{}).id)`);
  const openApp = async (path, theme) => {
    await setPrefs({ theme });
    await p.goto(BASE + path);
    await p.waitFor("document.querySelector('.item') || document.querySelector('.empty-state')");
    await sleep(600);
  };
  // A blog/news article whose full text was fetched and has a picture (some
  // sites refuse automated requests, which would leave just a teaser).
  const goodArticle = () => p.eval(`fetch('/api/bootstrap').then(r=>r.json()).then(async b=>{
    const rss = new Set(b.feeds.filter(f=>f.kind==='rss').map(f=>f.id));
    const d = await (await fetch('/api/items?view=all&limit=200')).json();
    const ok = d.items.filter(i=>rss.has(i.feed_id) && i.extract_source && !i.extract_error);
    return (ok.find(i=>i.image_url) || ok[0] || d.items.find(i=>rss.has(i.feed_id)) || d.items[0]).id;
  })`);
  const waitReader = async () => { await p.waitFor("document.querySelector('.content') && !document.querySelector('#reader .skeleton')"); await sleep(1500); };

  // 1. Desktop, light: All articles with a full article open.
  if (want("reader-light")) {
    const id = await goodArticle();
    await openApp(`/?item=${id}`, "light");
    await waitReader();
    await p.shot("reader-light");
  }
  // 2. Desktop, dark: Hacker News with extracted article + comments.
  if (want("hn-dark")) {
    const hn = await feedId("hackernews");
    const id = await p.eval(`fetch('/api/items?feed=${hn}&limit=40').then(r=>r.json()).then(d=>(d.items.find(i=>i.extract_source)||d.items[0]).id)`);
    await openApp(`/?feed=${hn}&item=${id}`, "dark");
    await waitReader();
    await p.eval(`document.querySelector('[data-action=comments]')?.click()`);
    await sleep(3500);
    await p.eval(`(()=>{const s=document.querySelector('.reader-scroll');const d=document.querySelector('#discussion');if(s&&d)s.scrollTop=d.offsetTop-260;})()`);
    await p.shot("hn-dark");
  }
  // 3. OLED: GitHub merged PRs.
  if (want("github-oled")) {
    const gh = await feedId("github");
    const id = await firstItem(`feed=${gh}`);
    await openApp(`/?feed=${gh}&item=${id}`, "oled");
    await waitReader();
    await p.shot("github-oled");
  }
  // 4. arXiv cards (alphaXiv-style), light.
  if (want("arxiv-cards")) {
    const ax = await feedId("arxiv");
    await setPrefs({ view: "cards" });
    const id = await firstItem(`feed=${ax}`);
    await openApp(`/?feed=${ax}&item=${id}`, "light");
    await waitReader();
    await p.shot("arxiv-cards");
    await setPrefs({ view: "list" });
  }
  // 4b. A full arXiv paper with typeset formulas, dark.
  if (want("arxiv-paper")) {
    const ax = await feedId("arxiv");
    const ids = await p.eval(`fetch('/api/items?feed=${ax}&limit=12').then(r=>r.json()).then(d=>d.items.map(i=>i.id))`);
    for (const id of ids) {
      await openApp(`/?feed=${ax}&item=${id}`, "dark");
      await waitReader();
      await p.eval(`document.querySelector('[data-action=full]')?.click()`);
      const ok = await p.waitFor("document.querySelectorAll('.content .eq .katex').length > 2", 60000).then(() => true, () => false);
      if (!ok) continue;
      await sleep(2000);
      await p.eval(`(()=>{const e=document.querySelectorAll('.content .eq')[1];const s=document.querySelector('.reader-scroll');s.scrollTop+=e.getBoundingClientRect().top-s.getBoundingClientRect().top-300;})()`);
      await p.shot("arxiv-paper");
      break;
    }
  }
  // 5. Magazine layout, dark.
  if (want("magazine-dark")) {
    await setPrefs({ view: "magazine" });
    await openApp(`/?view=all`, "dark");
    await sleep(1500);
    await p.shot("magazine-dark");
    await setPrefs({ view: "list" });
  }
  // 6. Mailing list thread, light.
  if (want("apache-light")) {
    const ap = await feedId("apache");
    const id = await p.eval(`fetch('/api/items?feed=${ap}&limit=40').then(r=>r.json()).then(d=>{const it=d.items.find(i=>JSON.parse(i.meta).replies>2)||d.items[0];return it.id})`);
    await openApp(`/?feed=${ap}&item=${id}`, "light");
    await waitReader();
    await p.eval(`document.querySelector('[data-action=comments]')?.click()`);
    await sleep(3000);
    await p.shot("apache-light");
  }
  // 6b. Highlights and comments beside an article (wide reading), then the
  // same article as a guest sees it through its share link (at the end).
  let shareURL = "";
  if (want("notes") || want("share")) {
    const id = await goodArticle();
    const H = `{"X-Requested-With":"feedreader","Content-Type":"application/json"}`;
    // start clean
    await p.eval(`fetch('/api/items/${id}/notes').then(r=>r.json()).then(d=>Promise.all(d.notes.filter(n=>!n.parent_id).map(n=>fetch('/api/notes/'+n.id,{method:'DELETE',headers:${H}}))))`);
    await p.eval(`localStorage.setItem("focus","1")`);
    await openApp(`/?item=${id}`, "light");
    await waitReader();
    await p.waitFor("document.querySelector('.nt-general')");
    // the n-th sentence-ish run of a long paragraph
    const pick = (n, from = 0, len = 0) => `(()=>{const ps=[...document.querySelectorAll('.content p')].filter(p=>p.textContent.length>160&&!p.closest('figure'));const para=ps[${n}]||ps[ps.length-1];
      const w=document.createTreeWalker(para,NodeFilter.SHOW_TEXT);const t=w.nextNode();const r=document.createRange();
      const txt=t.data;const start=${from};let end=${len}?start+${len}:txt.indexOf('. ',start+40);if(end<0||end>txt.length)end=Math.min(txt.length,start+120);else if(!${len})end+=1;
      r.setStart(t,start);r.setEnd(t,end);return FRNotes.describe(document.querySelector('.content'),r);})()`;
    const post = (body) => p.eval(`fetch('/api/items/${id}/notes',{method:'POST',headers:${H},body:JSON.stringify(${body})}).then(r=>r.json())`);
    const d1 = await p.eval(pick(0));
    const c1 = await post(`Object.assign(${JSON.stringify(d1)},{color:"yellow",body:"This is the key claim of the piece. Worth checking against the original announcement before Thursday."})`);
    await post(`Object.assign(${JSON.stringify(await p.eval(pick(1)))},{color:"green"})`);
    await post(`{body:"Shared for Thursday's reading group. Add your thoughts inline: select any passage to comment."}`);
    const sh = await p.eval(`fetch('/api/items/${id}/share',{method:'PUT',headers:${H},body:JSON.stringify({allow_comments:true})}).then(r=>r.json())`);
    shareURL = BASE + "/s/" + sh.share.token;
    const pub = `/api/s/${sh.share.token}/notes`;
    const guest = (key, body) => p.eval(`fetch('${pub}',{method:'POST',credentials:'omit',headers:{"X-Requested-With":"feedreader","Content-Type":"application/json","X-Guest-Key":"${key}-screenshot-guest-key"},body:JSON.stringify(${body})}).then(r=>r.json())`);
    await guest("priya", `{parent_id:${c1.id},name:"Priya",body:"Agreed. The follow-up coverage has a few more numbers on this, I'll dig them out."}`);
    await guest("sam", `Object.assign(${JSON.stringify(await p.eval(pick(2)))},{name:"Sam",body:"Is there a source for this? Would love to read the details."})`);
    if (want("notes")) {
      await openApp(`/?item=${id}`, "light");
      await waitReader();
      await p.waitFor("document.querySelector('mark.nt-hl.talk')");
      await p.eval(`document.querySelector('mark.nt-hl.talk').click()`);
      await sleep(400);
      await p.eval(`(()=>{const s=document.querySelector('.reader-scroll');const m=document.querySelector('mark.nt-hl.talk');s.scrollTop+=m.getBoundingClientRect().top-220;})()`);
      await p.shot("notes");
    }
    await p.eval(`localStorage.removeItem("focus")`);
  }
  // 7. Add subscription modal.
  if (want("add-modal")) {
    await openApp(`/?view=all`, "dark");
    await p.eval(`document.querySelector('[data-action=add]').click()`);
    await sleep(400);
    await p.eval(`document.querySelectorAll('.tabs button')[1].click()`);
    await sleep(300);
    await p.eval(`(()=>{const i=document.querySelector('.modal [name=repo]'); i.value='apache/arrow';})()`);
    await p.shot("add-modal");
  }
  // 8. Settings (digest + themes).
  if (want("settings")) {
    await setPrefs({ theme: "light" });
    await p.goto(BASE + "/settings");
    await p.shot("settings");
  }
  // 9. Admin panel.
  if (want("admin")) {
    await setPrefs({ theme: "oled" });
    await p.goto(BASE + "/admin");
    await p.shot("admin");
  }
  // 10. Email digest preview.
  if (want("email")) {
    await p.size(760, 1300);
    await p.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "light" }] });
    await p.goto(BASE + "/settings/digest/preview");
    await p.shot("email-digest");
    await p.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });
    await p.goto(BASE + "/settings/digest/preview");
    await p.shot("email-digest-dark");
  }
  // 11. Mobile: list and reader (OLED).
  if (want("mobile")) {
    await p.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });
    await p.size(390, 844, true);
    await p.goto(BASE + "/settings"); // leave the email preview (its CSP blocks API calls)
    await openApp(`/?view=all`, "oled");
    await p.shot("mobile-list");
    const id = await goodArticle();
    await p.goto(BASE + `/?item=${id}`);
    await waitReader();
    await p.shot("mobile-reader");
    await p.goto(BASE + `/?view=all`);
    await p.waitFor("document.querySelector('.item')");
    await p.eval(`document.querySelector('[data-action=open-sidebar]').click()`);
    await sleep(500);
    await p.shot("mobile-sidebar");
  }
  // 12. The shared article as someone with the link sees it (signed out).
  if (want("share") && shareURL) {
    await p.send("Network.enable");
    await p.send("Network.clearBrowserCookies");
    await p.size(1440, 900);
    await p.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });
    await p.goto(BASE + "/static/icon.svg");
    await p.eval(`localStorage.setItem("theme","dark")`);
    await p.goto(shareURL);
    await p.waitFor("document.querySelectorAll('mark.nt-hl.talk').length >= 2");
    await p.eval(`document.querySelector('mark.nt-hl.talk').click()`);
    await sleep(600);
    await p.shot("share-dark");
    await p.size(390, 844, true);
    await p.eval(`(()=>{const m=document.querySelector('mark.nt-hl.talk');const s=document.querySelector('#shareScroll');s.scrollTop+=m.getBoundingClientRect().top-150;m.click();})()`);
    await sleep(800);
    await p.shot("share-mobile");
  }
  ws.close();
} catch (e) {
  console.error(e);
  process.exitCode = 1;
} finally {
  chrome.kill();
}
