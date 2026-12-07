// Mock backend untuk mengembangkan frontend tanpa MongoDB/Airflow.
// Jalankan: npm run mock   (port 8000, sama seperti backend asli)
// Mengikuti kontrak backend/openapi.yaml. Data sintetis, hanya untuk tampilan.
import http from 'node:http'

const PORT = Number(process.env.PORT || 8000)
const REGIONS_ON = process.env.MOCK_REGIONS !== '0'
const WIB = 7 * 3600 * 1000

// RNG deterministik supaya data konsisten antar restart
let seed = 20261205
const rnd = () => ((seed = (seed * 1664525 + 1013904223) % 4294967296) / 4294967296)

const ZONES = [
  { n: 'Sumur, Banten', lon: 105.3, lat: -6.9, w: 3 }, { n: 'Pangandaran, Jawa Barat', lon: 108.5, lat: -8.0, w: 3 },
  { n: 'Padang, Sumatera Barat', lon: 99.9, lat: -1.5, w: 4 }, { n: 'Nias, Sumatera Utara', lon: 97.2, lat: 1.5, w: 3 },
  { n: 'Bengkulu', lon: 101.8, lat: -4.4, w: 3 }, { n: 'Malang, Jawa Timur', lon: 112.8, lat: -9.2, w: 3 },
  { n: 'Lombok, NTB', lon: 116.4, lat: -8.4, w: 3 }, { n: 'Kupang, NTT', lon: 123.7, lat: -10.2, w: 3 },
  { n: 'Palu, Sulawesi Tengah', lon: 119.8, lat: -0.8, w: 3 }, { n: 'Talaud, Sulawesi Utara', lon: 126.8, lat: 3.9, w: 2 },
  { n: 'Ambon, Maluku', lon: 128.3, lat: -3.9, w: 3 }, { n: 'Halmahera, Maluku Utara', lon: 127.6, lat: 1.6, w: 3 },
  { n: 'Jayapura, Papua', lon: 140.6, lat: -2.8, w: 3 }, { n: 'Nabire, Papua Tengah', lon: 135.6, lat: -3.3, w: 2 },
  { n: 'Banda Aceh', lon: 95.5, lat: 5.2, w: 2 }, { n: 'Kalimantan Timur', lon: 117.4, lat: 0.5, w: 1 },
]
const DIRS = ['Utara', 'Timur Laut', 'Timur', 'Tenggara', 'Selatan', 'Barat Daya', 'Barat', 'Barat Laut']
const totalW = ZONES.reduce((s, z) => s + z.w, 0)

const now = Date.now()
const quakes = []
const START = Date.UTC(2008, 0, 1)
for (let i = 0; i < 9000; i++) {
  // lebih padat di waktu dekat sekarang
  const t = i < 1400 ? now - Math.pow(rnd(), 1.8) * 40 * 86400000 : START + rnd() * (now - START)
  let pick = rnd() * totalW, z = ZONES[0]
  for (const c of ZONES) { pick -= c.w; if (pick <= 0) { z = c; break } }
  const lon = z.lon + (rnd() - 0.5) * 4.5, lat = z.lat + (rnd() - 0.5) * 3.5
  const mag = Math.min(8.2, Math.round((2.6 - Math.log10(1 - rnd() * 0.999) / 0.95) * 10) / 10)
  const depth = rnd() < 0.7 ? Math.round(5 + rnd() * 60) : rnd() < 0.85 ? Math.round(70 + rnd() * 230) : Math.round(300 + rnd() * 350)
  const d = new Date(Math.floor(t / 1000) * 1000)
  const km = Math.round(10 + rnd() * 90)
  const kind = rnd() < 0.55 ? 'laut' : 'darat'
  quakes.push({
    event_id: `${d.toISOString().replace(/[-:T]/g, '').slice(0, 14)}_${lon.toFixed(2)}_${lat.toFixed(2)}`,
    datetime: d.toISOString().replace('.000Z', '.000Z'),
    magnitude: mag, depth_km: depth,
    region: `Pusat gempa berada di ${kind} ${km} km ${DIRS[Math.floor(rnd() * 8)]} ${z.n.split(',')[0]}`,
    source_note: rnd() < 0.5 ? 'Tidak berpotensi tsunami' : null,
    location: { type: 'Point', coordinates: [Number(lon.toFixed(2)), Number(lat.toFixed(2))] },
  })
}
// gempa sangat baru agar hero & status terlihat hidup
const fresh = [[5.4, 15, 'Pusat gempa berada di laut 62 km Barat Daya Sumur', 105.12, -6.75, 14], [4.1, 10, 'Pusat gempa berada di darat 12 km Timur Laut Bekasi', 107.1, -6.1, 95]]
for (const [m, dp, r, lon, lat, minAgo] of fresh) {
  const d = new Date(Math.floor((now - minAgo * 60000) / 1000) * 1000)
  quakes.push({ event_id: `${d.toISOString().replace(/[-:T]/g, '').slice(0, 14)}_${lon}_${lat}`, datetime: d.toISOString(), magnitude: m, depth_km: dp, region: r, source_note: 'Tidak berpotensi tsunami', location: { type: 'Point', coordinates: [lon, lat] } })
}
quakes.sort((a, b) => (a.datetime < b.datetime ? 1 : a.datetime > b.datetime ? -1 : a.event_id < b.event_id ? 1 : -1))

const PROVINCES = [
  { id: 'banten', name: 'Banten', kind: 'province', bbox: [105.0, -7.1, 106.8, -5.8] }, { id: 'jawa-barat', name: 'Jawa Barat', kind: 'province', bbox: [106.4, -7.9, 109.0, -5.9] },
  { id: 'sumatera-barat', name: 'Sumatera Barat', kind: 'province', bbox: [98.5, -3.4, 101.9, 0.9] }, { id: 'nusa-tenggara-barat', name: 'Nusa Tenggara Barat', kind: 'province', bbox: [115.7, -9.2, 119.2, -8.0] },
  { id: 'sulawesi-tengah', name: 'Sulawesi Tengah', kind: 'province', bbox: [119.3, -3.8, 124.0, 1.5] }, { id: 'papua', name: 'Papua', kind: 'province', bbox: [138.0, -9.2, 141.1, -1.0] },
]

const json = (res, status, body, extra = {}) => { res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store', 'X-Request-ID': Math.random().toString(16).slice(2), ...extra }); res.end(JSON.stringify(body)) }
const err = (res, status, code, message, fields) => json(res, status, { error: { code, message, ...(fields ? { fields } : {}) }, request_id: 'mock' })

function bad(q, allowed) { for (const k of q.keys()) if (!allowed.includes(k)) return `unknown parameter ${k}`; return null }
function timeWindow(q, required) {
  const f = q.get('from'), t = q.get('to')
  if (!!f !== !!t) return { e: 'from and to must be provided together' }
  if (!f) return required ? { e: 'from and to are required' } : { from: now - 30 * 86400000, to: now }
  if (!/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,3})?(Z|[+-]\d\d:\d\d)$/.test(f) || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,3})?(Z|[+-]\d\d:\d\d)$/.test(t)) return { e: 'invalid timestamp' }
  return { from: Date.parse(f), to: Date.parse(t) }
}
function filterBy(q, w) {
  const min = q.get('min_magnitude') != null ? Number(q.get('min_magnitude')) : -Infinity
  const max = q.get('max_magnitude') != null ? Number(q.get('max_magnitude')) : Infinity
  let box = q.get('bbox')?.split(',').map(Number)
  const rid = q.get('region_id')
  if (rid) { const p = PROVINCES.find((x) => x.id === rid); box = p ? p.bbox : [0, 0, 0, 0] }
  return quakes.filter((x) => {
    const t = Date.parse(x.datetime)
    if (t < w.from || t >= w.to || x.magnitude < min || x.magnitude > max) return false
    if (box) { const [lon, lat] = x.location.coordinates; if (lon < box[0] || lon > box[2] || lat < box[1] || lat > box[3]) return false }
    return true
  })
}
const hav = (lat1, lon1, lat2, lon2) => { const r = Math.PI / 180, a = Math.sin(((lat2 - lat1) * r) / 2) ** 2 + Math.cos(lat1 * r) * Math.cos(lat2 * r) * Math.sin(((lon2 - lon1) * r) / 2) ** 2; return 2 * 6371008.8 * Math.asin(Math.sqrt(a)) }
const stats = (rows) => ({ count: rows.length, average_magnitude: rows.length ? Math.round((rows.reduce((s, r) => s + r.magnitude, 0) / rows.length) * 1000) / 1000 : null, max_magnitude: rows.length ? Math.max(...rows.map((r) => r.magnitude)) : null })

http.createServer((req, res) => {
  const u = new URL(req.url, 'http://x'); const q = u.searchParams; const p = u.pathname
  // latensi kecil supaya skeleton/animasi loading terlihat saat pengembangan
  setTimeout(() => {
    if (p === '/health') return json(res, 200, { status: 'ok' })
    if (p === '/ready') return json(res, 200, { status: 'ready' })
    if (p === '/api/v1/capabilities') return json(res, 200, { data: { region_filter: REGIONS_ON, location_notifications: false, analytics_timezone: 'Asia/Jakarta' }, meta: {} })
    if (p === '/api/v1/regions') return json(res, 200, { data: REGIONS_ON ? PROVINCES.map(({ bbox, ...r }) => ({ ...r, parent_id: null })) : [], meta: { available: REGIONS_ON, version: REGIONS_ON ? 'mock-v1' : null } })
    if (p === '/api/v1/earthquakes') {
      const e = bad(q, ['from', 'to', 'min_magnitude', 'max_magnitude', 'bbox', 'region_id', 'limit', 'cursor']); if (e) return err(res, 400, 'invalid_query', e)
      const w = timeWindow(q, false); if (w.e) return err(res, 400, 'invalid_query', w.e)
      if (w.to - w.from > 366 * 86400000) return err(res, 400, 'invalid_query', 'time window too large', { to: 'time window too large' })
      const limit = Number(q.get('limit') || 100); if (limit < 1 || limit > 200) return err(res, 400, 'invalid_query', 'limit out of range')
      const off = q.get('cursor') ? Number(Buffer.from(q.get('cursor'), 'base64url').toString()) : 0
      const all = filterBy(q, w); const data = all.slice(off, off + limit)
      const next = off + limit < all.length ? Buffer.from(String(off + limit)).toString('base64url') : null
      return json(res, 200, { data, meta: { from: new Date(w.from).toISOString(), to: new Date(w.to).toISOString(), limit, next_cursor: next } })
    }
    if (p.startsWith('/api/v1/earthquakes/') && p !== '/api/v1/earthquakes/nearby') { // detail (earthquakeDetail)
      const id = decodeURIComponent(p.slice('/api/v1/earthquakes/'.length)); const hit = quakes.find((x) => x.event_id === id)
      return hit ? json(res, 200, { data: hit, meta: {} }) : err(res, 404, 'not_found', 'earthquake not found')
    }
    if (p === '/api/v1/earthquakes/nearby') {
      const e = bad(q, ['from', 'to', 'min_magnitude', 'max_magnitude', 'lat', 'lon', 'radius_km', 'limit']); if (e) return err(res, 400, 'invalid_query', e)
      const w = timeWindow(q, false); if (w.e) return err(res, 400, 'invalid_query', w.e)
      const lat = Number(q.get('lat')), lon = Number(q.get('lon')), km = Number(q.get('radius_km')), limit = Number(q.get('limit') || 25)
      if (![lat, lon, km].every(Number.isFinite) || km <= 0 || km > 500) return err(res, 400, 'invalid_query', 'invalid lat/lon/radius_km')
      const rows = filterBy(q, w).map((x) => ({ ...x, distance_m: Math.round(hav(lat, lon, x.location.coordinates[1], x.location.coordinates[0])) })).filter((x) => x.distance_m <= km * 1000).sort((a, b) => a.distance_m - b.distance_m)
      return json(res, 200, { data: rows.slice(0, limit), meta: { from: new Date(w.from).toISOString(), to: new Date(w.to).toISOString(), limit, truncated: rows.length > limit } })
    }
    if (p === '/api/v1/analytics/summary' || p === '/api/v1/analytics/trends') {
      const trend = p.endsWith('trends')
      const e = bad(q, ['from', 'to', 'min_magnitude', 'max_magnitude', 'bbox', 'region_id', ...(trend ? ['bucket'] : [])]); if (e) return err(res, 400, 'invalid_query', e)
      const w = timeWindow(q, true); if (w.e) return err(res, 400, 'invalid_query', w.e)
      const span = w.to - w.from
      const rows = filterBy(q, w)
      const meta = { from: new Date(w.from).toISOString(), to: new Date(w.to).toISOString(), timezone: 'Asia/Jakarta' }
      if (!trend) {
        if (span > 7320 * 86400000) return err(res, 400, 'invalid_query', 'time window too large')
        return json(res, 200, { data: { ...stats(rows), latest_event_at: rows[0]?.datetime ?? null }, meta })
      }
      const bucket = q.get('bucket')
      if (!['day', 'month'].includes(bucket)) return err(res, 400, 'invalid_query', 'bucket must be day or month')
      if ((bucket === 'day' && span > 366 * 86400000) || span > 7320 * 86400000) return err(res, 400, 'invalid_query', 'time window too large')
      const startOf = (t) => { const d = new Date(t + WIB); return bucket === 'day' ? Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()) - WIB : Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1) - WIB }
      const nextOf = (t) => { const d = new Date(t + WIB); return bucket === 'day' ? Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() + 1) - WIB : Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1) - WIB }
      const map = new Map()
      for (let t = startOf(w.from); t < w.to; t = nextOf(t)) map.set(t, [])
      for (const r of rows) map.get(startOf(Date.parse(r.datetime)))?.push(r)
      return json(res, 200, { data: [...map].map(([t, rs]) => ({ bucket_start: new Date(t).toISOString(), ...stats(rs) })), meta: { ...meta, bucket } })
    }
    const m = p.match(/^\/api\/v1\/earthquakes\/([^/]+)$/)
    if (m) { const x = quakes.find((r) => r.event_id === decodeURIComponent(m[1])); return x ? json(res, 200, { data: x, meta: {} }) : err(res, 404, 'not_found', 'not found') }
    return err(res, 404, 'not_found', 'not found')
  }, 120)
}).listen(PORT, () => console.log(`Mock API Awas!Gempa di http://localhost:${PORT} (${quakes.length} gempa sintetis, region filter: ${REGIONS_ON ? 'aktif' : 'nonaktif'})`))
