const CACHE = 'xxgkami-v3'
self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(['/', '/manifest.json'])))
})
self.addEventListener('activate', (e) => {
  e.waitUntil(caches.keys().then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k)))))
})
const isCacheableStatic = (url) => {
  if (url.origin !== self.location.origin) return false
  const p = url.pathname
  return p === '/' || p === '/manifest.json' || p.startsWith('/assets/') ||
    /\.(?:css|js|mjs|png|jpe?g|gif|svg|webp|ico|woff2?|ttf)$/i.test(p)
}

self.addEventListener('fetch', (e) => {
  if (e.request.method !== 'GET') return
  const requestURL = new URL(e.request.url)
  if (!isCacheableStatic(requestURL)) return
  e.respondWith((async () => {
    try {
      const response = await fetch(e.request)
      const cacheControl = (response.headers.get('Cache-Control') || '').toLowerCase()
      if (response && response.ok && response.type === 'basic' && !cacheControl.includes('no-store') && !cacheControl.includes('private')) {
        const copy = response.clone()
        // Keep the write alive even after respondWith settles.
        e.waitUntil(caches.open(CACHE).then((cache) => cache.put(e.request, copy)).catch(() => {}))
      }
      return response
    } catch {
      return (await caches.match(e.request)) || (await caches.match('/')) ||
        new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
    }
  })())
})
