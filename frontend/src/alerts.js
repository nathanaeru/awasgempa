import { reactive, watch } from 'vue'
import { api, iso, keyToBytes, newPushToken, num, PUSH_ID_RE, pushClient, subscriptionBody } from './lib/api.js'
import { LEVELS, catalog, fromAssessment, planFor, useCatalog } from './lib/risk.js'
import { bearingDeg, compass, destination, fmtMag, formatDistance, haversineKm } from './lib/format.js'
import { app, refreshPushCapability } from './store.js'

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


// Catatan lokal (id + token pemilik + tempat + digest endpoint) ditulis SEBELUM PUT, supaya pemilik tetap bisa
// mencabut walau hasil PUT tidak jelas. Endpoint dan kunci langganan tidak disimpan di sini.
const WP_KEY = 'awasgempa-webpush-v1'
export const push = reactive({ capable: false, supported: false, perm: 'unsupported', status: 'idle', msg: '', placeId: null, identity: null, acknowledged: null, proposed: null, revision: 0, busy: false })


export function createWebPush(d = {}) {
  const st = d.state ?? push
  const client = d.client ?? pushClient
  const N = () => d.Notification ?? globalThis.Notification
  const nav = () => d.navigator ?? globalThis.navigator
  const store = () => d.storage ?? globalThis.localStorage
  const places = d.places ?? (() => {
    try { return JSON.parse(store().getItem(KEY) || '{}').places ?? [] } catch { return [] }
  })
  const displayedPlaces = d.displayedPlaces ?? d.places ?? (() => watcher.places)
  const radius = d.radius ?? (() => watcher.radiusKm)
  const savedRadius = d.radius ?? (() => {
    try { return JSON.parse(store().getItem(KEY) || '{}').radiusKm ?? watcher.radiusKm } catch { return watcher.radiusKm }
  })
  const digest = d.digest ?? (async (s) => {
    const h = new Uint8Array(await globalThis.crypto.subtle.digest('SHA-256', new TextEncoder().encode(s)))
    return btoa(String.fromCharCode(...h))
  })
  const perm = () => (N() ? N().permission : 'unsupported')
  const supported = () => !!(N() && nav()?.serviceWorker && nav()?.locks && (d.hasPush ?? 'PushManager' in globalThis))
  const exclusive = (fn) => nav().locks.request(WP_KEY, { ifAvailable: true }, (lock) => (
    lock ? fn() : set('error', 'Pengaturan push sedang dibuka di tab lain. Coba lagi.')
  ))
  const unreadable = Symbol()
  const readRaw = () => {
    try { return store().getItem(WP_KEY) } catch { return unreadable }
  }
  const load = (raw = readRaw()) => {
    try { const r = JSON.parse(raw || 'null'); return r && PUSH_ID_RE.test(r.id) && typeof r.token === 'string' && r.place ? r : null } catch { return null }
  }
  const saveRec = (r) => {
    try { if (r) store().setItem(WP_KEY, JSON.stringify(r)); else store().removeItem(WP_KEY); return true } catch { return false }
  }
  const set = (status, msg, needsPilot = false) => { st.status = status; st.msg = msg; st.needsPilot = needsPilot; return false }
  const pilot = (status, msg) => set(status, msg, true)
  let observed = null
  let fallback = null
  let reconcileRequested = false
  async function flushReconcile() {
    while (reconcileRequested) {
      reconcileRequested = false
      await reconcileRecord()
    }
  }
  const effective = (r, snapshot) => {
    if (fallback && snapshot !== fallback.snapshot && snapshot !== unreadable) fallback = null
    return fallback?.snapshot === snapshot ? fallback.record : r
  }
  const stale = () => set('error', 'Pengaturan berubah di tab lain. Muat ulang pengaturan sebelum mencoba lagi.')
  const publish = (r, snapshot = readRaw()) => {
    observed = snapshot
    st.placeId = r?.placeId ?? null
    st.acknowledged = r?.acknowledged ?? (r?.state === 'active' ? r.place : null)
    st.proposed = r?.place ?? null
    st.identity = r?.id ?? null
  }
  function refresh() {
    st.perm = perm(); st.supported = supported()
    if (!d.state) watcher.notif = notifState()
    if (st.busy) return
    const snapshot = readRaw()
    if (snapshot === unreadable) return
    const changed = snapshot !== observed
    const r = effective(load(snapshot), snapshot)
    publish(r, snapshot)
    if (changed) st.revision = (st.revision ?? 0) + 1
    if (!changed && st.needsPilot) return
    if (!r) { set('idle', ''); return }
    if (r.state === 'active') set('active', '')
    else if (r.state === 'revoking' || r.state === 'local_cleanup') set('cleanup', 'Pencabutan belum selesai. Coba cabut lagi.')
    else set('error', 'Pendaftaran terakhir belum dipastikan server. Coba lagi untuk tempat yang sama, atau batalkan.')
  }

  // Dipanggil hanya dari tindakan eksplisit pengguna. Tidak ada pendaftaran diam-diam saat muat ulang atau rotasi VAPID.
  async function enable(placeId, minMagnitude) {
    if (st.busy) return false
    const p = displayedPlaces().find((x) => x.id === placeId)
    const expected = observed
    const expectedPlace = JSON.stringify(p)
    if (!st.capable) return set('error', 'Server ini belum mengaktifkan push.')
    if (!supported()) return set('error', 'Browser ini tidak mendukung push.')
    if (!p) return set('error', 'Pilih satu tempat tersimpan dulu.')
    const km = radius()
    if (!Number.isFinite(minMagnitude) || minMagnitude < 5 || minMagnitude > 8 || !Number.isFinite(km) || km < 25 || km > 500
      || !Number.isFinite(p.lat) || Math.abs(p.lat) > 90 || !Number.isFinite(p.lon) || Math.abs(p.lon) > 180) {
      return set('error', 'Koordinat, radius, atau magnitudo di luar batas push.')
    }
    st.busy = true
    try {
      const got = perm() === 'default' ? await N().requestPermission() : perm()
      st.perm = perm()
      if (!d.state) watcher.notif = notifState()
      if (got !== 'granted') return set('error', 'Izin notifikasi belum diberikan di browser.')
      return await exclusive(async () => {
        try {
          if (!st.capable || expected === unreadable || readRaw() !== expected || JSON.stringify(places().find((x) => x.id === placeId)) !== expectedPlace || radius() !== km || savedRadius() !== km) return stale()
          const result = await enroll(placeId, km, minMagnitude)
          await flushReconcile()
          return result && st.status === 'active'
        } finally { await flushReconcile() }
      })
    } catch {
      return set('error', 'Pengaturan notifikasi tidak bisa dibuka. Muat ulang halaman lalu coba lagi.')
    } finally {
      st.busy = false
      if (reconcileRequested) await reconcile()
    }
  }

  async function enroll(placeId, km, minMagnitude) {
    const p = places().find((x) => x.id === placeId)
    if (!p) return set('error', 'Tempat ini sudah dihapus.')
    const placeSnapshot = JSON.stringify(p)
    const snapshot = readRaw()
    if (snapshot === unreadable) return set('error', 'Penyimpanan lokal tidak tersedia.')
    let rec = effective(load(snapshot), snapshot)
    if (rec && rec.placeId !== placeId) return set('error', 'Sudah ada langganan untuk tempat lain. Cabut dulu, lalu pilih tempat baru.')
    if (rec?.state === 'revoking' || rec?.state === 'local_cleanup') return set('cleanup', 'Selesaikan pencabutan dulu.')
    set('pending', 'Menyiapkan langganan…')
    let key
    try { key = await client.config() }
    catch (e) {
      if (e?.code === 'pilot_session_required') return pilot('error', 'Masuk ke pilot, lalu kembali ke halaman ini untuk mengaktifkan notifikasi.')
      return set('error', 'Server belum bisa menyiapkan notifikasi. Coba lagi sebentar.')
    }
    const reg = await nav().serviceWorker.getRegistration()
    if (!reg?.active) return set('error', 'Browser belum siap menerima push. Muat ulang halaman lalu coba lagi.')
    const existing = await reg.pushManager.getSubscription()
    if (existing && (!rec || await digest(existing.endpoint) !== rec.digest
      || (rec.subscriptionDigest && await digest(JSON.stringify(subscriptionBody(existing, rec.place).subscription)) !== rec.subscriptionDigest))) {
      if (rec) {
        await reconcileRecord()
        if (st.status === 'cleanup') return false
      }
      return set('error', 'Langganan browser berbeda. Langganan tersebut tidak diubah.')
    }
    if (rec && !existing) {
      await reconcileRecord()
      return set(st.status === 'idle' ? 'error' : st.status, st.status === 'idle' ? 'Langganan browser hilang. Aktifkan lagi secara manual.' : st.msg)
    }
    let sub
    try { sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyToBytes(key) }) }
    catch {
      st.perm = perm()
      return set('error', st.perm === 'granted'
        ? 'Browser belum bisa membuat langganan. Coba lagi setelah memuat ulang halaman.'
        : 'Izinkan notifikasi untuk situs ini di pengaturan browser, lalu coba lagi.')
    }
    const body = subscriptionBody(sub, { lat: p.lat, lon: p.lon, radius_km: km, min_magnitude: minMagnitude })
    const acknowledged = rec?.acknowledged ?? (rec?.state === 'active' ? rec.place : null)
    const matches = async () => {
      st.perm = perm()
      if (st.perm !== 'granted') return false
      try {
        const current = await reg.pushManager.getSubscription()
        st.perm = perm()
        return st.perm === 'granted' && !!current && JSON.stringify(subscriptionBody(current, body.place)) === JSON.stringify(body)
      } catch {
        st.perm = perm()
        return st.perm === 'granted' ? null : false
      }
    }
    const cleanFresh = async () => {
      if (existing) return
      try {
        const current = await reg.pushManager.getSubscription()
        if (current && JSON.stringify(subscriptionBody(current, body.place)) === JSON.stringify(body)) await current.unsubscribe()
      } catch {}
    }
    let subDigest, subscriptionDigest
    try {
      subDigest = await digest(sub.endpoint)
      subscriptionDigest = await digest(JSON.stringify(body.subscription))
    } catch {
      await cleanFresh()
      return set('error', 'Langganan browser tidak dapat diperiksa. Pendaftaran tidak dikirim.')
    }
    if (!await matches() || readRaw() !== snapshot || JSON.stringify(places().find((x) => x.id === placeId)) !== placeSnapshot || radius() !== km || savedRadius() !== km || !st.capable) {
      await cleanFresh()
      if (rec && readRaw() === snapshot) {
        await reconcileRecord()
        if (st.status === 'cleanup') return false
      }
      return set('error', 'Izin atau langganan browser berubah. Pendaftaran tidak dikirim.')
    }
    let id = rec?.id, token = rec?.token
    if (!rec) {
      try {
        token = newPushToken()
        id = await client.reserve(token)
        if (typeof id !== 'string' || !PUSH_ID_RE.test(id)) throw new Error('invalid reservation')
      } catch (e) {
        await cleanFresh()
        if (e?.code === 'pilot_session_required') return pilot('error', 'Masuk ke pilot, lalu kembali ke halaman ini untuk mengaktifkan notifikasi.')
        return set('error', 'Server belum bisa menyiapkan pendaftaran. Coba lagi sebentar.')
      }
      if (!await matches() || readRaw() !== snapshot || JSON.stringify(places().find((x) => x.id === placeId)) !== placeSnapshot || radius() !== km || savedRadius() !== km || !st.capable) {
        await cleanFresh()
        return set('error', 'Pengaturan, izin, atau langganan browser berubah. Pendaftaran tidak dikirim.')
      }
    }
    rec = { id, token, placeId, place: body.place, acknowledged, digest: subDigest, subscriptionDigest, state: 'pending' }
    if (!saveRec(rec)) {
      await cleanFresh()
      return set('error', 'Penyimpanan lokal tidak tersedia. Langganan tidak didaftarkan.')
    }
    const pendingRaw = JSON.stringify(rec)
    publish(rec, pendingRaw)
    let confirmed = false, enrollmentError
    try { await client.put(rec.id, rec.token, body); confirmed = true } catch (e) { enrollmentError = e }
    const stillMatching = await matches()
    if (readRaw() !== pendingRaw) return stale()
    let reconcileRaw = pendingRaw
    let saved = false
    if (confirmed) {
      rec = { ...rec, state: 'active', acknowledged: rec.place }
      saved = saveRec(rec)
      if (saved) {
        reconcileRaw = JSON.stringify(rec)
        publish(rec, reconcileRaw)
      }
    }
    if (stillMatching === false) {
      reconcileRequested = false
      await revokeRecord(reconcileRaw, body)
      if (st.status === 'idle') st.msg = 'Izin atau langganan browser hilang, jadi langganan dicabut di server. Aktifkan lagi secara manual bila perlu.'
      return false
    }
    if (!confirmed) {
      if (enrollmentError?.code === 'pilot_session_required') return pilot('error', 'Akses pilot berakhir sebelum server mengonfirmasi. Masuk lagi untuk melanjutkan atau mencabut langganan.')
      return set('error', 'Hasil pendaftaran belum dipastikan. Coba lagi untuk tempat yang sama, atau cabut langganan.')
    }
    if (!saved) return set('error', 'Server menerima langganan, tetapi status belum tersimpan. Coba lagi atau cabut langganan.')
    if (stillMatching === null) return set('error', 'Server menerima langganan, tetapi browser belum dapat memeriksanya.')
    set('active', 'Pendaftaran diterima server.')
    return true
  }

  // Berhasil hanya bila server menjawab 204. Selain itu catatan dan token dipertahankan untuk coba lagi.
  async function underLock(fn) {
    if (st.busy) return false
    if (!nav()?.locks) return set('error', 'Buka kembali di browser yang mendukung pengaturan push.')
    st.busy = true
    try { return await exclusive(async () => {
      try { return await fn() } finally { await flushReconcile() }
    }) } catch { return set('error', 'Pengaturan push tidak bisa diperbarui. Coba lagi.') }
    finally {
      st.busy = false
      if (reconcileRequested) await reconcile()
    }
  }
  const revoke = () => {
    const expected = observed
    return underLock(() => revokeRecord(expected))
  }
  async function revokeRecord(snapshot, expectedBody = null) {
    if (snapshot === unreadable || readRaw() !== snapshot) return stale()
    let rec = effective(load(snapshot), snapshot)
    if (!rec) return true
    if (rec.state === 'pending' && rec.acknowledged != null
      && (typeof rec.acknowledged !== 'object' || Array.isArray(rec.acknowledged)
        || !['lat', 'lon', 'radius_km', 'min_magnitude'].every((k) => Number.isFinite(rec.acknowledged[k])))) {
      return set('error', 'Catatan push tidak valid. Pencabutan tidak dikirim.')
    }
    if (!['pending', 'active', 'revoking', 'local_cleanup'].includes(rec.state)
      || (rec.cancelUnconfirmed !== undefined && typeof rec.cancelUnconfirmed !== 'boolean')) {
      return set('error', 'Catatan pencabutan tidak valid. Pencabutan tidak dikirim.')
    }
    set('removing', 'Mencabut langganan...')
    if (rec.state !== 'local_cleanup') {
      rec = { ...rec, cancelUnconfirmed: rec.cancelUnconfirmed ?? (rec.state !== 'active' && rec.acknowledged == null), state: 'revoking' }
      if (saveRec(rec)) snapshot = JSON.stringify(rec)
      fallback = { snapshot, record: rec }
      publish(rec, snapshot)
      let ok = false
      try { ok = await client.remove(rec.id, rec.token, rec.cancelUnconfirmed === true) } catch (e) {
        if (e?.code === 'pilot_session_required') return pilot('cleanup', 'Akses pilot diperlukan untuk mencabut langganan. Masuk lagi, lalu coba cabut.')
      }
      if (ok !== true) return set('cleanup', 'Server belum mengonfirmasi pencabutan. Langganan mungkin masih aktif. Coba cabut lagi.')
      rec = { ...rec, state: 'local_cleanup' }
      fallback = { snapshot, record: rec }
      if (readRaw() !== snapshot) return stale()
      if (saveRec(rec)) {
        snapshot = JSON.stringify(rec)
        fallback = { snapshot, record: rec }
      }
      publish(rec, snapshot)
    }
    try {
      const reg = await nav().serviceWorker.getRegistration()
      const sub = await reg?.pushManager.getSubscription()
      if (sub && await digest(sub.endpoint) === rec.digest
        && (!rec.subscriptionDigest || await digest(JSON.stringify(subscriptionBody(sub, rec.place).subscription)) === rec.subscriptionDigest)
        && (!expectedBody || JSON.stringify(subscriptionBody(sub, expectedBody.place)) === JSON.stringify(expectedBody))) {
        if (readRaw() !== snapshot) return stale()
        const removed = await sub.unsubscribe()
        if (!removed) {
          const remaining = await reg.pushManager.getSubscription()
          if (remaining && await digest(remaining.endpoint) === rec.digest) return set('cleanup', 'Server sudah mencabut. Pembersihan browser perlu dicoba lagi.')
        }
      }
    } catch { return set('cleanup', 'Server sudah mencabut. Pembersihan browser perlu dicoba lagi.') }
    if (readRaw() !== snapshot) return stale()
    if (!saveRec(null)) return set('cleanup', 'Server sudah mencabut langganan, tetapi catatan browser belum terhapus. Coba lagi.')
    fallback = null
    publish(null)
    set('idle', 'Langganan dicabut di server.')
    return true
  }

  // Saat init, fokus, atau visibilitas: tidak pernah mendaftar ulang; bila izin atau langganan browser hilang, cabut.
  async function reconcile() {
    refresh()
    if (st.busy) { reconcileRequested = true; return }
    if (!load() || !nav()?.locks) { reconcileRequested = false; return }
    reconcileRequested = false
    await underLock(reconcileRecord)
  }
  async function reconcileRecord() {
    const snapshot = readRaw()
    const rec = effective(load(snapshot), snapshot)
    if (!rec) return
    if (perm() === 'unsupported' || !nav()?.serviceWorker) return
    let lost = perm() !== 'granted'
    if (!lost && rec.state !== 'revoking' && rec.state !== 'local_cleanup') {
      try {
        const reg = await nav().serviceWorker.getRegistration()
        const sub = await reg?.pushManager.getSubscription()
        lost = perm() !== 'granted' || !sub || await digest(sub.endpoint) !== rec.digest
          || (rec.subscriptionDigest && await digest(JSON.stringify(subscriptionBody(sub, rec.place).subscription)) !== rec.subscriptionDigest)
        lost = lost || perm() !== 'granted'
      } catch { return }
    }
    if (!lost && rec.state !== 'revoking' && rec.state !== 'local_cleanup') return
    if (await revokeRecord(snapshot) && lost) st.msg = 'Izin atau langganan browser hilang, jadi langganan dicabut di server. Aktifkan lagi secara manual bila perlu.'
  }

  function removeSavedPlace(placeId, drop) {
    const expected = observed
    const expectedPlace = JSON.stringify(displayedPlaces().find((p) => p.id === placeId))
    if (!nav()?.locks && readRaw() === null && !st.busy) {
      const latest = places()
      if (JSON.stringify(latest.find((p) => p.id === placeId)) !== expectedPlace) return stale()
      return drop(latest)
    }
    return underLock(async () => {
      const snapshot = readRaw()
      if (snapshot === unreadable || snapshot !== expected || JSON.stringify(places().find((p) => p.id === placeId)) !== expectedPlace) return stale()
      if (load(snapshot)?.placeId === placeId && !await revokeRecord(snapshot)) return false
      drop(places())
      return true
    })
  }

  return { enable, revoke, reconcile, refresh, removeSavedPlace }
}
export const webPush = createWebPush()

let pushBound = false
function bindPushReconcile() {
  if (pushBound || typeof document === 'undefined') return
  pushBound = true
  watch(() => app.pushCapability, (value) => { push.capable = value === true }, { immediate: true })
  const go = () => { if (!document.hidden) { watcher.notif = notifState(); refreshPushCapability(); webPush.reconcile() } }
  document.addEventListener('visibilitychange', go)
  window.addEventListener('focus', go)
  window.addEventListener('storage', (e) => { if (e.key === WP_KEY) webPush.refresh(); if (e.key === KEY) syncPlaces() })
  setInterval(go, 120_000)
  navigator.serviceWorker?.addEventListener?.('message', (e) => { if (e.data?.type === 'awasgempa:pushsubscriptionchange') webPush.reconcile() })
}

const seen = new Set() // "tempat:event" yang sudah diperingatkan
let startedAt = 0
let timer = null
let watchId = null

// ---------- Simpan / muat ----------
function syncPlaces() {
  try {
    const p = JSON.parse(localStorage.getItem(KEY) || '{}').places
    if (Array.isArray(p)) watcher.places = p.filter((x) => Number.isFinite(x?.lat) && Number.isFinite(x?.lon)).slice(0, MAX_PLACES)
  } catch { /* data rusak */ }
}
function save(placesChanged = false) {
  try {
    if (!placesChanged) syncPlaces()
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
  bindPushReconcile()
  webPush.reconcile()
}

// ---------- Tempat tersimpan ----------
export function addPlace(name, lat, lon) {
  const clean = String(name || '').trim().slice(0, 28) || 'Tempat saya'
  syncPlaces()
  if (watcher.places.length >= MAX_PLACES) return { error: `Maksimal ${MAX_PLACES} tempat. Hapus salah satu dulu.` }
  if (watcher.places.some((p) => haversineKm(p.lat, p.lon, lat, lon) < 0.3)) return { error: 'Tempat ini sudah tersimpan.' }
  watcher.places.push({ id: `p${Date.now().toString(36)}`, name: clean, lat: Number(lat.toFixed(4)), lon: Number(lon.toFixed(4)) })
  save(true)
  return { ok: true }
}
export function removePlace(id) {
  return webPush.removeSavedPlace(id, (places) => {
    watcher.places = places.filter((p) => p.id !== id)
    save(true)
  })
}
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
  if (typeof Notification !== 'undefined') {
    try { await Notification.requestPermission() } catch {}
  }
  watcher.notif = push.perm = notifState()
  return watcher.notif
}

async function showSystemNotification(entry) {
  watcher.notif = push.perm = notifState()
  if (watcher.notif !== 'granted') return
  const lv = LEVELS[entry.level]
  const title = `${entry.simulated ? '[SIMULASI] ' : ''}${lv.label}: gempa M ${fmtMag(entry.mag)}, ${formatDistance(entry.km * 1000)} dari ${entry.place}`
  const opts = {
    body: `${entry.region || 'Wilayah tidak tercatat'}. Ketuk untuk panduan evakuasi.`,
    icon: '/icon-192.png', badge: '/icon-192.png', tag: `local:${entry.id}`, renotify: true,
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
    id, eventId: quake.event_id, at: Date.now(), level: a.level, mag: quake.magnitude, km: a.km, depth: quake.depth_km, dir: a.dir, eta: a.eta, tsunami: a.tsunami,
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
