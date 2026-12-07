// Service worker Awas!Gempa.
// Tugasnya: menampilkan notifikasi sistem, membuka aplikasi saat notifikasi diketuk,
// dan (nanti) menerima Web Push dari backend. Tidak ada cache, jadi aman untuk pengembangan.
self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))

self.addEventListener('push', (event) => {
  // Disiapkan untuk Web Push/FCM: payload JSON { title, body, url, level }
  let d = {}
  try { d = event.data ? event.data.json() : {} } catch { d = { body: event.data ? event.data.text() : '' } }
  event.waitUntil(self.registration.showNotification(d.title || 'Awas!Gempa', {
    body: d.body || 'Ada gempa di sekitarmu. Buka aplikasi untuk panduan evakuasi.',
    icon: '/icon-192.png', badge: '/icon-192.png', tag: d.tag || 'awasgempa-push',
    vibrate: [240, 100, 240], data: { url: d.url || '/#/lokasi' },
  }))
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const url = (event.notification.data && event.notification.data.url) || '/#/lokasi'
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((list) => {
    for (const c of list) {
      if ('focus' in c) { if ('navigate' in c) c.navigate(url).catch(() => {}); return c.focus() }
    }
    return self.clients.openWindow(url)
  }))
})
