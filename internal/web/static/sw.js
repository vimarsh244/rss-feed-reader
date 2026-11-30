/* Service worker: keeps the app itself (page, CSS, JS, icons) and article
   images available offline. Article text lives in IndexedDB and is managed by
   app.js, which knows how to answer API requests from it. */
"use strict";
const VERSION = "__VERSION__";
const SHELL = "shell-" + VERSION;
const IMAGES = "images-v1";
const MAX_IMAGES = 400;

self.addEventListener("install", (e) => {
  self.skipWaiting();
  e.waitUntil(precache());
});

self.addEventListener("activate", (e) => {
  e.waitUntil((async () => {
    for (const k of await caches.keys()) if (k.startsWith("shell-") && k !== SHELL) await caches.delete(k);
    await self.clients.claim();
  })());
});

// Cache the app page plus every versioned asset it references.
async function precache() {
  try {
    const res = await fetch("/", { credentials: "include", cache: "no-store" });
    if (!res.ok || res.redirected) return;
    const cache = await caches.open(SHELL);
    const html = await res.clone().text();
    await cache.put("/", res);
    const urls = new Set();
    for (const m of html.matchAll(/(?:href|src)="(\/(?:static|icons)\/[^"]+|\/manifest\.webmanifest[^"]*)"/g)) urls.add(m[1].replace(/&amp;/g, "&"));
    await cache.addAll([...urls]);
  } catch (e) { /* offline during install: the next visit fills the cache */ }
}

const timeout = (ms) => new Promise((_, rej) => setTimeout(() => rej(new Error("timeout")), ms));

self.addEventListener("fetch", (e) => {
  const req = e.request;
  if (req.method !== "GET") return;
  const url = new URL(req.url);
  if (url.origin === location.origin) {
    if (req.mode === "navigate" && url.pathname === "/") e.respondWith(appPage(req));
    else if (url.pathname.startsWith("/static/") || url.pathname.startsWith("/icons/") || url.pathname === "/manifest.webmanifest") e.respondWith(cacheFirst(req, SHELL));
    return; // the API and other pages go straight to the network
  }
  if (req.destination === "image") e.respondWith(image(req));
});

// The app page: network first (it carries fresh data), the saved copy when
// offline or when the network is too slow to be useful.
async function appPage(req) {
  const cache = await caches.open(SHELL);
  try {
    const res = await Promise.race([fetch(req), timeout(6000)]);
    if (res.ok && !res.redirected && new URL(res.url).pathname === "/") cache.put("/", res.clone());
    else if (res.redirected || res.type === "opaqueredirect") cache.delete("/"); // signed out: forget the old page
    return res;
  } catch (err) {
    const hit = await cache.match("/");
    if (hit) return hit;
    return fetch(req);
  }
}

async function cacheFirst(req, name) {
  const cache = await caches.open(name);
  const hit = await cache.match(req);
  if (hit) return hit;
  const res = await fetch(req);
  if (res.ok) cache.put(req, res.clone());
  return res;
}

// Images from feeds (other sites): keep what has been seen so articles read
// offline still have their pictures.
async function image(req) {
  const cache = await caches.open(IMAGES);
  const hit = await cache.match(req.url);
  if (hit) return hit;
  try {
    const res = await fetch(req);
    if (res.ok || res.type === "opaque") { await cache.put(req.url, res.clone()).catch(() => {}); trim(cache); }
    return res;
  } catch (err) {
    return new Response("", { status: 504 });
  }
}

let trimming = false;
async function trim(cache) {
  if (trimming) return;
  trimming = true;
  try {
    const keys = await cache.keys();
    for (let i = 0; i < keys.length - MAX_IMAGES; i++) await cache.delete(keys[i]);
  } finally { trimming = false; }
}

self.addEventListener("message", (e) => {
  const d = e.data || {};
  if (d.type === "cache-images") e.waitUntil(prefetchImages(d.urls || []));
  if (d.type === "clear") e.waitUntil(Promise.all([caches.delete(IMAGES), caches.open(SHELL).then((c) => c.delete("/"))]));
  if (d.type === "refresh-shell") e.waitUntil(precache());
  if (d.type === "cache-katex") e.waitUntil(precacheKatex());
});

// KaTeX (script, styles and the fonts its styles name), so formulas in saved
// papers render offline too.
async function precacheKatex() {
  try {
    const cache = await caches.open(SHELL);
    const css = "/static/katex/katex.min.css?v=" + VERSION;
    const urls = ["/static/katex/katex.min.js?v=" + VERSION, css];
    const res = (await cache.match(css)) || (await fetch(css));
    for (const m of (await res.clone().text()).matchAll(/url\((fonts\/[^)]+)\)/g)) urls.push("/static/katex/" + m[1]);
    for (const u of urls) if (!(await cache.match(u))) await cache.add(u);
  } catch (e) { /* next sync tries again */ }
}

async function prefetchImages(urls) {
  const cache = await caches.open(IMAGES);
  for (const u of urls.slice(0, MAX_IMAGES / 2)) {
    try {
      if (await cache.match(u)) continue;
      const res = await fetch(u, { mode: "no-cors", credentials: "omit" });
      if (res.ok || res.type === "opaque") await cache.put(u, res);
    } catch (err) { /* skip it */ }
  }
  trim(cache);
}
