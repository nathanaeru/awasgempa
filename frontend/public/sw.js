// Service worker Awas!Gempa.
// Payload push tidak dipercaya: hanya {title, body, url, tag, level} yang dibatasi panjang dan tipenya,
// dan url hanya boleh berupa jalur lokal /#/peta/<event_id ter-encode> atau tautan lokal yang sudah ada.

self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))

const MAP = '/#/peta'
const ATTRIB = 'Sumber: BMKG.'
const NEUTRAL = 'Gempa tercatat setelah kejadian. Informasi ini tidak dijamin dan bukan peringatan dini.'
const EVENT_URL = /^\/#\/peta\/((?:[A-Za-z0-9._~!()*'-]|%[0-9A-F]{2}){1,160})$/
const LOCAL_URLS = ['/#/lokasi', MAP]

function eventIdOf(url) {
  const m = typeof url === 'string' ? EVENT_URL.exec(url) : null
  if (!m) return null
  try {
    const id = decodeURIComponent(m[1])
    return encodeURIComponent(id) === m[1] ? m[1] : null
  } catch { return null }
}
const cleanUrl = (u) => (eventIdOf(u) || LOCAL_URLS.includes(u) ? u : MAP)
const text = (v, max) => (typeof v === 'string' ? v.replace(/[\u0000-\u001f\u007f]/g, ' ').trim().slice(0, max) : '')

function normalize(raw) {
  const d = raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : {}
  const url = cleanUrl(d.url)
  const id = eventIdOf(url)
  let body = text(d.body, 200) || NEUTRAL
  if (!/BMKG/i.test(body)) body = `${body} ${ATTRIB}`
  const tag = id ? `quake:${id}` : 'awasgempa-push'
  return { title: text(d.title, 80) || 'Awas!Gempa: gempa tercatat', body, url, tag }
}

self.addEventListener('push', (event) => {
  let raw = null
  try { raw = event.data ? event.data.json() : null } catch { raw = null }
  const d = normalize(raw)
  event.waitUntil(self.registration.showNotification(d.title, {
    body: d.body, icon: '/icon-192.png', badge: '/icon-192.png', tag: d.tag, data: { url: d.url },
  }))
})

// Langganan berubah atau kedaluwarsa: tidak mendaftar ulang di sini, hanya memberi tahu halaman yang terbuka.
self.addEventListener('pushsubscriptionchange', (event) => {
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    .then((list) => list.forEach((c) => c.postMessage({ type: 'awasgempa:pushsubscriptionchange' }))))
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const url = cleanUrl(event.notification.data && event.notification.data.url) // validasi ulang saat diketuk
  const target = new URL(url, self.location.origin).href
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((list) => {
    for (const c of list) {
      if (!String(c.url).startsWith(`${self.location.origin}/`) || !('focus' in c)) continue
      const go = 'navigate' in c ? Promise.resolve(c.navigate(target)).catch(() => {}) : Promise.resolve()
      return go.then(() => c.focus())
    }
    return self.clients.openWindow(target)
  }))
})
