// Pemantau lokasi + peringatan darurat, seluruhnya di browser.
//
// Penilaian level dikerjakan rule engine backend (GET /api/v1/risk). Push notification dari server
// belum ada (/me/devices -> 503, capabilities.location_notifications = false), jadi modul ini
// menjalankan pemeriksaan berkala dari browser: tracking GPS, memanggil /risk, notifikasi sistem,
// dan modal darurat. Begitu push server siap, cukup ganti `checkNow()`; antarmukanya tetap sama.
import { reactive } from 'vue'
import { api, iso, num } from './lib/api.js'
import { LEVELS, catalog, fromAssessment, planFor, useCatalog } from './lib/risk.js'
import { bearingDeg, compass, destination, fmtMag, formatDistance, haversineKm } from './lib/format.js'

const KEY = 'awasgempa-pantau-v1'
const POLL_MS = 60_000
const WINDOW_MS = 6 * 3600 * 1000
const MAX_PLACES = 5

const notifState = () => (typeof Notification === 'undefined' ? 'unsupported' : Notification.permission)

// Lokasi yang sedang dicek (dipakai halaman Lokasiku, Peta, dan hero).
export const me = reactive({ loc: null, mode: null }) // loc: {lat, lon, label}; mode: 'gps' | 'manual' | null

export const watcher = reactive({
  enabled: false, // pemantauan otomatis tiap 60 detik
  live: false, // ikuti GPS terus-menerus
  minLevel: 2, // level terendah yang memunculkan peringatan (1 Waspada, 2 Siaga, 3 Awas)
  radiusKm: 300,
  places: [], // tempat tersimpan: [{ id, name, lat, lon }]
  notif: notifState(),
  gps: { lat: null, lon: null, accuracy: null, at: null, asking: false, error: '' },
  checking: false,
  lastCheckAt: null,
  error: null,
  log: [], // riwayat peringatan (maks 20)
  alert: null, // peringatan yang sedang tampil di modal
})
// Pendaftaran perangkat ke server (opt-in). Hanya tersedia bila capabilities.location_notifications = true.
export const server = reactive({ registered: false, busy: false, error: '' })
const INST_KEY = 'awasgempa-installation'
function installationId() {
  let id = null
  try { id = localStorage.getItem(INST_KEY) } catch { /* mode privat */ }
  if (!id) {
    id = globalThis.crypto?.randomUUID?.() ?? `i${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`
    try { localStorage.setItem(INST_KEY, id) } catch { /* abaikan */ }
  }
  return id
}
export async function registerDevice() {
  server.busy = true; server.error = ''
  try {
    const t = me.loc ?? watcher.places[0]
    // Skema isi permintaan belum ditetapkan backend (openapi: "reserved"); sesuaikan saat endpoint aktif.
    await api.registerDevice(installationId(), {
      min_level: watcher.minLevel, radius_km: watcher.radiusKm,
      ...(t ? { last_known_location: { type: 'Point', coordinates: [t.lon, t.lat] } } : {}),
    })
    server.registered = true
  } catch (e) { server.registered = false; server.error = e.message } finally { server.busy = false }
}
export async function unregisterDevice() {
  server.busy = true; server.error = ''
  try { await api.removeDevice(installationId()); server.registered = false } catch (e) { server.error = e.message } finally { server.busy = false }
}

const seen = new Set() // "tempat:event" yang sudah diperingatkan
let startedAt = 0
let timer = null
let watchId = null

// ---------- Simpan / muat ----------
function save() {
  try {
    localStorage.setItem(KEY, JSON.stringify({
      enabled: watcher.enabled, live: watcher.live, minLevel: watcher.minLevel, radiusKm: watcher.radiusKm,
      places: watcher.places, log: watcher.log.slice(0, 20), seen: [...seen].slice(-200),
    }))
  } catch { /* mode privat: abaikan */ }
}

export async function initWatcher() {
  try {
    const d = JSON.parse(localStorage.getItem(KEY) || 'null')
    if (d) {
      watcher.minLevel = [1, 2, 3].includes(d.minLevel) ? d.minLevel : 2
      watcher.radiusKm = Number.isFinite(d.radiusKm) ? Math.min(500, Math.max(25, d.radiusKm)) : 300
      watcher.places = Array.isArray(d.places) ? d.places.filter((p) => Number.isFinite(p?.lat) && Number.isFinite(p?.lon)).slice(0, MAX_PLACES) : []
      watcher.log = Array.isArray(d.log) ? d.log.slice(0, 20) : []
      ;(d.seen ?? []).forEach((k) => seen.add(k))
      watcher.enabled = !!d.enabled
      watcher.live = !!d.live
    }
  } catch { /* data rusak: mulai bersih */ }
  watcher.notif = notifState()
  // GPS hanya dilanjutkan otomatis jika izinnya sudah pernah diberikan (tanpa memunculkan pertanyaan baru).
  if (watcher.live) {
    let granted = false
    try { granted = (await navigator.permissions?.query({ name: 'geolocation' }))?.state === 'granted' } catch { /* tidak didukung */ }
    if (granted) startTracking(); else watcher.live = false
  }
  if (watcher.enabled) startMonitor()
}

// ---------- Tempat tersimpan ----------
export function addPlace(name, lat, lon) {
  const clean = String(name || '').trim().slice(0, 28) || 'Tempat saya'
  if (watcher.places.length >= MAX_PLACES) return { error: `Maksimal ${MAX_PLACES} tempat. Hapus salah satu dulu.` }
  if (watcher.places.some((p) => haversineKm(p.lat, p.lon, lat, lon) < 0.3)) return { error: 'Tempat ini sudah tersimpan.' }
  watcher.places.push({ id: `p${Date.now().toString(36)}`, name: clean, lat: Number(lat.toFixed(4)), lon: Number(lon.toFixed(4)) })
  save()
  return { ok: true }
}
export function removePlace(id) { watcher.places = watcher.places.filter((p) => p.id !== id); save() }
export const MAX_SAVED = MAX_PLACES

// ---------- Lokasi saya + GPS ----------
export function setMyLoc(lat, lon, label, mode = 'manual') { me.loc = { lat, lon, label }; me.mode = mode }

function gpsError(e) {
  return e.code === 1 ? 'Izin lokasi ditolak. Izinkan lokasi di pengaturan browser, atau pilih kota.'
    : e.code === 3 ? 'Pencarian lokasi terlalu lama. Coba lagi atau pilih kota.' : 'Lokasi tidak tersedia. Pilih kota atau isi koordinat manual.'
}
function gpsBlocked() {
  if (!window.isSecureContext) return 'Akses lokasi hanya jalan di HTTPS atau http://localhost. Pilih kota atau isi koordinat manual.'
  if (!navigator.geolocation) return 'Browser ini tidak mendukung akses lokasi.'
  return ''
}

// Sekali ambil (tombol "Gunakan lokasi saya").
export function useMyGps() {
  const g = watcher.gps
  g.error = gpsBlocked()
  if (g.error) return
  g.asking = true
  navigator.geolocation.getCurrentPosition(
    (p) => { g.asking = false; g.error = ''; setMyLoc(p.coords.latitude, p.coords.longitude, 'Lokasi saya', 'gps') },
    (e) => { g.asking = false; g.error = gpsError(e) },
    { timeout: 10000, maximumAge: 60000 },
  )
}

// Terus-menerus (tracking). Hanya memperbarui bila kamu berpindah lebih dari 0,5 km.
export function startTracking() {
  const g = watcher.gps
  g.error = gpsBlocked()
  if (g.error) { watcher.live = false; return }
  if (watchId != null) return
  g.asking = true
  watchId = navigator.geolocation.watchPosition(
    (p) => {
      const { latitude: lat, longitude: lon, accuracy } = p.coords
      const moved = g.lat == null || haversineKm(g.lat, g.lon, lat, lon) > 0.5
      Object.assign(g, { lat, lon, accuracy: Math.round(accuracy), at: Date.now(), asking: false, error: '' })
      if (moved) {
        if (me.mode === 'gps') me.loc = { lat, lon, label: 'Lokasi saya' }
        if (watcher.enabled) checkNow()
      }
    },
    (e) => { g.asking = false; g.error = gpsError(e); if (e.code === 1) stopTracking() },
    { enableHighAccuracy: false, maximumAge: 30000, timeout: 20000 },
  )
  watcher.live = true
  save()
}
export function stopTracking() {
  if (watchId != null) navigator.geolocation.clearWatch(watchId)
  watchId = null
  watcher.live = false
  watcher.gps.asking = false
  save()
}

// ---------- Notifikasi sistem ----------
export async function requestNotifPermission() {
  if (typeof Notification === 'undefined') { watcher.notif = 'unsupported'; return 'unsupported' }
  try { watcher.notif = await Notification.requestPermission() } catch { watcher.notif = notifState() }
  return watcher.notif
}

async function showSystemNotification(entry) {
  if (watcher.notif !== 'granted') return
  const lv = LEVELS[entry.level]
  const title = `${entry.simulated ? '[SIMULASI] ' : ''}${lv.label}: gempa M ${fmtMag(entry.mag)}, ${formatDistance(entry.km * 1000)} dari ${entry.place}`
  const opts = {
    body: `${entry.region || 'Wilayah tidak tercatat'}. Ketuk untuk panduan evakuasi.`,
    icon: '/icon-192.png', badge: '/icon-192.png', tag: entry.id, renotify: true,
    vibrate: [240, 100, 240, 100, 480], requireInteraction: entry.level >= 3, data: { url: '/#/lokasi' },
  }
  try {
    const reg = await navigator.serviceWorker?.getRegistration()
    if (reg) { await reg.showNotification(title, opts); return }
  } catch { /* lanjut ke cara biasa */ }
  try { new Notification(title, opts) } catch { /* beberapa HP hanya mengizinkan lewat service worker */ }
}

export async function sendTestNotification() {
  if (watcher.notif !== 'granted') return false
  await showSystemNotification({ id: `uji-${Date.now()}`, level: 1, mag: 5, km: 50, place: 'lokasi ujicoba', region: 'Ini hanya notifikasi uji', simulated: true })
  return true
}

// ---------- Peringatan ----------
function raise({ quake, a, place, simulated = false, modal = true }) {
  const id = `${place.id}:${quake.event_id}`
  if (!simulated) seen.add(id)
  const [lon, lat] = quake.location.coordinates
  const entry = {
    id, at: Date.now(), level: a.level, mag: quake.magnitude, km: a.km, depth: quake.depth_km, dir: a.dir, eta: a.eta, tsunami: a.tsunami,
    region: quake.region, place: place.name, quakeAt: quake.datetime, lat, lon, simulated,
    ...(a.sig ? { sig: a.sig, mmi: a.mmi } : {}),
  }
  watcher.log.unshift(entry)
  if (watcher.log.length > 20) watcher.log.length = 20
  save()
  if (modal) {
    watcher.alert = { ...entry, quake, plan: planFor(a.level), tsunamiAdvice: a.tsunamiAdvice ?? '' }
    try { navigator.vibrate?.(entry.level >= 3 ? [400, 150, 400, 150, 800] : [250, 100, 250]) } catch { /* tidak didukung */ }
  }
  // Notifikasi sistem hanya saat tab tersembunyi (atau simulasi), supaya tidak dobel dengan modal.
  if (document.hidden || simulated) showSystemNotification(entry)
}
export function dismissAlert() { watcher.alert = null }
export function clearLog() { watcher.log = []; save() }

// ---------- Pemeriksaan ----------
const targets = () => [
  ...watcher.places,
  ...(watcher.live && watcher.gps.lat != null ? [{ id: 'gps', name: 'Lokasi saya', lat: watcher.gps.lat, lon: watcher.gps.lon }] : []),
]

export async function checkNow() {
  if (watcher.checking) return
  const ts = targets()
  if (!ts.length) { watcher.error = 'Simpan minimal satu tempat atau nyalakan pelacakan GPS dulu.'; return }
  watcher.checking = true
  watcher.error = null
  try {
    const to = new Date(Math.floor(Date.now() / 1000) * 1000)
    const from = new Date(to.getTime() - WINDOW_MS)
    // Magnitudo minimum mengikuti kebijakan backend (rentang validitas model); gempa di bawahnya tidak dinilai.
    const out = await Promise.all(ts.map((t) => api.risk({
      lat: num(t.lat, 4), lon: num(t.lon, 4), radius_km: num(watcher.radiusKm, 0), from: iso(from), to: iso(to), limit: 50,
    }).then((r) => ({ t, data: r.data }))))
    const fresh = []
    for (const { t, data } of out) {
      useCatalog(data)
      for (const { event: q, assessment: as } of data.assessments) {
        if (!as.evaluated) continue
        const key = `${t.id}:${q.event_id}`
        if (seen.has(key) || new Date(q.datetime).getTime() < startedAt - 30 * 60000) continue
        const a = fromAssessment(as, q, t, data.tsunami)
        if (a.level >= watcher.minLevel) fresh.push({ quake: q, a, place: t })
      }
    }
    fresh.sort((x, y) => y.a.level - x.a.level || x.a.km - y.a.km)
    fresh.forEach((f, i) => raise({ ...f, modal: i === 0 })) // yang paling parah tampil di modal, sisanya masuk riwayat
    watcher.lastCheckAt = Date.now()
  } catch (e) {
    if (e?.name !== 'AbortError') watcher.error = e.message || 'Pemeriksaan gagal.'
  } finally {
    watcher.checking = false
  }
}

export function startMonitor() {
  watcher.enabled = true
  startedAt = Date.now()
  clearInterval(timer)
  timer = setInterval(checkNow, POLL_MS)
  checkNow()
  save()
}
export function stopMonitor() {
  watcher.enabled = false
  clearInterval(timer)
  timer = null
  save()
}
export function setMinLevel(v) { watcher.minLevel = v; save() }
export function setRadius(v) { watcher.radiusKm = v; save() }

// ---------- Simulasi (untuk demo dan uji coba) ----------
// Parameter dipilih supaya, menurut model backend (PGA di lokasi), jatuh ke level yang diminta:
// M5,0 pada 70 km ~ 18 gal (SIG II, Waspada); M5,6 pada 20 km ~ 136 gal (SIG III, Siaga); M6,8 pada 20 km ~ 509 gal (SIG IV, Awas).
// Teks panduan diambil dari katalog backend, jadi simulasi memanggil /risk sekali bila katalog belum ada.
const SIM = { 1: { mag: 5.0, km: 70 }, 2: { mag: 5.6, km: 20 }, 3: { mag: 6.8, km: 20 } }
export async function simulate(level) {
  const base = me.loc ?? (watcher.places[0] ? { ...watcher.places[0] } : { lat: -6.2088, lon: 106.8456, label: 'Jakarta' })
  const place = { id: 'sim', name: base.label ?? base.name ?? 'Lokasi uji', lat: base.lat, lon: base.lon }
  if (!catalog.levels.length) {
    try { useCatalog((await api.risk({ lat: num(place.lat, 4), lon: num(place.lon, 4), radius_km: 25, limit: 1 })).data) } catch (e) { watcher.error = e.message || 'Panduan belum bisa dimuat dari server.'; return }
  }
  const lv = SIM[level] ? level : 2
  const s = SIM[lv]
  const p = destination(place.lat, place.lon, s.km, 225)
  const quake = {
    event_id: `SIMULASI-${Date.now()}`, datetime: new Date().toISOString(), magnitude: s.mag, depth_km: 10,
    region: 'Simulasi: pusat gempa di barat daya lokasimu', source_note: 'Simulasi, bukan gempa nyata',
    location: { type: 'Point', coordinates: [Number(p.lon.toFixed(4)), Number(p.lat.toFixed(4))] }, distance_m: s.km * 1000,
  }
  const a = { level: lv, km: s.km, dir: compass(bearingDeg(place.lat, place.lon, p.lat, p.lon)), eta: Math.hypot(s.km, 10) / 3.5, tsunami: false, tsunamiAdvice: '' }
  raise({ quake, a, place, simulated: true })
}
