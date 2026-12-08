/*
 * webtopUI service worker: makes the app installable and shows an offline page.
 * It never caches anything. API calls, session streams (/s/...) and assets go
 * straight to the network; only top-level page navigations get a fallback page
 * when the network is unreachable.
 */

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      // Remove caches a previous version may have created.
      for (const key of await caches.keys()) await caches.delete(key);
      await self.clients.claim();
    })(),
  );
});

const OFFLINE_PAGE = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Offline</title>
<style>
  :root { color-scheme: light dark; --bg: #f8f9fc; --fg: #1f2330; --muted: #6b7080; --accent: #4f46e5; }
  @media (prefers-color-scheme: dark) { :root { --bg: #15171f; --fg: #eef0f5; --muted: #a3a8b8; --accent: #8b85ff; } }
  body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: var(--bg); color: var(--fg);
         font: 15px/1.5 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
  main { max-width: 22rem; padding: 2rem 1rem; text-align: center; }
  h1 { font-size: 1.25rem; margin: 1rem 0 0.25rem; }
  p { color: var(--muted); margin: 0 0 1.25rem; }
  button { font: inherit; border: 0; border-radius: 0.5rem; padding: 0.5rem 1rem; background: var(--accent); color: #fff; cursor: pointer; }
</style>
</head>
<body>
<main>
  <svg width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h.01"/><path d="M8.5 16.43a5 5 0 0 1 7 0"/><path d="M5 12.86a10 10 0 0 1 5.17-2.69"/><path d="M19 12.86a10 10 0 0 0-2-1.43"/><path d="M2 8.82a15 15 0 0 1 4.17-2.65"/><path d="M10.66 5c4.01-.36 8.14.9 11.34 3.76"/><path d="m2 2 20 20"/></svg>
  <h1>You are offline</h1>
  <p>The server cannot be reached. Your sessions keep running; reconnect when the network is back.</p>
  <button type="button" onclick="location.reload()">Try again</button>
</main>
</body>
</html>`;

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET' || req.mode !== 'navigate') return; // Let the browser handle it.
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/s/')) return;
  event.respondWith(
    fetch(req).catch(
      () =>
        new Response(OFFLINE_PAGE, {
          status: 503,
          headers: { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' },
        }),
    ),
  );
});
