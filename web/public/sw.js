// BurnerByte Service Worker — static-asset caching and an offline page.
//
// What this worker deliberately does NOT do: cache API responses. Inbox and
// email data is per-user and authenticated; caching it by URL meant the next
// person on a shared browser could be served the previous user's inbox list,
// and a stale-while-revalidate copy could show mail that had already been
// deleted. Any request under /api/ or to another origin (the API normally
// lives on its own origin) passes straight through to the network.
//
// Bump CACHE_VERSION whenever the caching rules change: activate deletes
// every cache whose name is not the current one, which is also how caches
// written by older versions of this file (including cached API responses)
// are purged from existing installs.
const CACHE_VERSION = "4";
const CACHE_NAME = `burnerbyte-v${CACHE_VERSION}`;
const OFFLINE_URL = "/offline.html";
const PRECACHE = [OFFLINE_URL, "/favicon.svg", "/manifest.json", "/icon-512.png"];

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => cache.addAll(PRECACHE)).then(() => self.skipWaiting())
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

// The page posts CLEAR_CACHES on sign-out so nothing written while one user
// was signed in survives for the next. The precache is restored afterwards so
// the offline page keeps working.
self.addEventListener("message", (event) => {
  const data = event.data;
  if (!data || typeof data !== "object") return;
  if (data.type === "CLEAR_CACHES") {
    event.waitUntil(
      caches
        .keys()
        .then((keys) => Promise.all(keys.map((k) => caches.delete(k))))
        .then(() => caches.open(CACHE_NAME))
        .then((cache) => cache.addAll(PRECACHE))
        .catch(() => {})
    );
  } else if (data.type === "SKIP_WAITING") {
    self.skipWaiting();
  }
});

function isStaticAsset(url) {
  // Hashed build output is immutable, so cache-first is always correct.
  if (url.pathname.startsWith("/_next/static/")) return true;
  return /\.(?:js|css|svg|png|jpg|jpeg|gif|webp|ico|woff2?)$/.test(url.pathname);
}

self.addEventListener("fetch", (event) => {
  const { request } = event;
  if (request.method !== "GET") return;

  // The Cache API only accepts http(s); extension requests (chrome-extension://)
  // must be left alone or cache.put() rejects on every page load.
  const url = new URL(request.url);
  if (url.protocol !== "http:" && url.protocol !== "https:") return;

  // Only ever touch same-origin requests. The API, WebSocket and any
  // third-party resource go straight to the network.
  if (url.origin !== self.location.origin) return;

  // Never intercept API traffic, even when it is proxied onto this origin.
  if (url.pathname.startsWith("/api/") || url.pathname.includes("/api/") || url.pathname.startsWith("/ws")) return;

  // Navigations: always the network, so pages are never served stale. When
  // offline, fall back to the precached offline page.
  if (request.mode === "navigate") {
    event.respondWith(
      fetch(request).catch(() =>
        caches
          .match(OFFLINE_URL)
          .then(
            (cached) =>
              cached ||
              new Response("You are offline.", { status: 503, headers: { "Content-Type": "text/plain; charset=utf-8" } })
          )
      )
    );
    return;
  }

  // Static assets: cache-first, populated on first use.
  if (isStaticAsset(url)) {
    event.respondWith(
      caches.match(request).then((cached) => {
        if (cached) return cached;
        return fetch(request).then((response) => {
          // Only store complete, same-origin ("basic") successful responses.
          if (response.ok && response.type === "basic") {
            const clone = response.clone();
            caches
              .open(CACHE_NAME)
              .then((cache) => cache.put(request, clone))
              .catch(() => {});
          }
          return response;
        });
      })
    );
  }
});
