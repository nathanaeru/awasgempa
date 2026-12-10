// Mock backend untuk mengembangkan frontend tanpa MongoDB/Airflow.
// Jalankan: npm run mock   (port 8000, sama seperti backend asli)
// Mengikuti kontrak backend/openapi.yaml. Data sintetis, hanya untuk tampilan.
import fs from 'node:fs'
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

// ---- /api/v1/risk: port ringkas rule engine backend (backend/internal/evacuation) ----
// Aturan dibaca dari rules.json yang sama dengan backend, jadi angka dan teksnya tidak disalin di sini.
// Sumber kebenaran tetap backend Go; ini hanya agar halaman Lokasiku jalan saat memakai mock.
let RULES = null
try { RULES = JSON.parse(fs.readFileSync(new URL('../../backend/internal/evacuation/rules.json', import.meta.url), 'utf8')) } catch { /* /risk akan menjawab 503 */ }
const r1 = (v) => Math.round(v * 10) / 10
const idf = (v, d) => v.toFixed(d).replace('.', ',')
const levelRef = (l) => ({ id: l.id, key: l.key, label: l.label, color: l.color, text_color: l.text_color })

function assessQuake(ev, site, nowMs) {
  const gm = RULES.ground_motion, im = RULES.intensity, cls = RULES.sig_scale.classes, lvls = RULES.levels.list, dc = RULES.depth_classes, ts = RULES.tsunami_screening
  const [lon, lat] = ev.location.coordinates
  const epi = hav(site.lat, site.lon, lat, lon) / 1000, hypo = Math.hypot(epi, ev.depth_km)
  const a = {
    event_id: ev.event_id, evaluated: false, epicentral_km: r1(epi), hypocentral_km: r1(hypo), rupture_distance_km: null, pga_gal: null, mmi: null, sig: null, level: null,
    depth_class: ev.depth_km < dc.shallow_below_km ? 'dangkal' : ev.depth_km > dc.deep_above_km ? 'dalam' : 'menengah',
    phase: nowMs - Date.parse(ev.datetime) <= RULES.policy.shaking_window_seconds * 1000 ? 'during' : 'after',
    tsunami: { potential: ev.magnitude >= ts.min_magnitude && ev.depth_km <= ts.max_depth_km, offshore_known: false }, notes: [],
  }
  if (ev.magnitude < gm.validity.min_magnitude) { a.reason = `Magnitudo ${idf(ev.magnitude, 1)} di bawah rentang validitas model (M ≥ ${idf(gm.validity.min_magnitude, 1)}): guncangan tidak diperkirakan.`; return a }
  const L = gm.finite_source.enabled ? 10 ** (gm.finite_source.a + gm.finite_source.b * ev.magnitude) : 0
  const R = Math.max(hypo - L / 2, 0)
  const pga = 10 ** (gm.c1 * ev.magnitude - Math.log10(R + gm.c2 * 10 ** (gm.c3 * ev.magnitude)) - gm.c4 * R + gm.c5)
  const l = Math.log10(pga)
  const mmi = Math.min(im.max_mmi, Math.max(im.min_mmi, l < im.low.t1 ? im.low.c1 + im.low.c2 * l : l < im.mid.t1 ? im.mid.c1 + im.mid.c2 * l : im.high.c3 + im.high.c4 * l))
  const sig = [...cls].reverse().find((c) => pga >= c.pga_gal_min) ?? cls[0]
  const lv = [...lvls].reverse().find((x) => sig.sig >= x.min_sig) ?? lvls[0]
  Object.assign(a, { evaluated: true, rupture_distance_km: r1(R), pga_gal: r1(pga), mmi: r1(mmi), sig: { scale: sig.sig, name: sig.name, color: sig.color, mmi: sig.mmi, impact: sig.impact }, level: levelRef(lv) })
  if (a.depth_class !== 'dangkal') a.notes.push(`Gempa berkedalaman ${a.depth_class}: persamaan dikembangkan dari gempa dangkal, sehingga perkiraan guncangan kurang andal.`)
  return a
}

function riskResponse(rows, site, coastal, nowMs) {
  const lvls = RULES.levels.list
  const items = rows.map((x) => ({ event: x, assessment: assessQuake(x, site, nowMs) }))
  items.sort((x, y) => (y.assessment.evaluated - x.assessment.evaluated)
    || (x.assessment.evaluated ? (y.assessment.level.id - x.assessment.level.id) || (y.assessment.pga_gal - x.assessment.pga_gal) : 0)
    || Date.parse(y.event.datetime) - Date.parse(x.event.datetime))
  const top = items[0]?.assessment.evaluated ? items[0] : null
  const lv = top ? lvls[top.assessment.level.id] : lvls[0]
  const phase = top ? top.assessment.phase : 'none'
  const tsu = rows.filter((x) => x.magnitude >= RULES.tsunami_screening.min_magnitude && x.depth_km <= RULES.tsunami_screening.max_depth_km).sort((a, b) => b.magnitude - a.magnitude)[0]
  const t = RULES.tsunami_screening
  const evaluated = items.filter((i) => i.assessment.evaluated).length
  return {
    rules_version: RULES.version, level: levelRef(lv), headline: lv.headline, phase,
    instructions: [...(phase === 'during' ? lv.during : []), ...lv.after],
    trigger_event_id: top ? top.event.event_id : null,
    tsunami: tsu ? { event_id: tsu.event_id, advice: `${coastal ? t.advice_coastal : t.advice_general} ${t.unknown_offshore_note}`, official_levels: t.official_levels, basis: t.basis } : null,
    counts: { events: items.length, evaluated, not_evaluated: items.length - evaluated },
    model: { ground_motion: RULES.ground_motion.model, intensity: RULES.intensity.model, scale: 'SIG-BMKG' },
    levels: lvls.map((l) => ({ ...levelRef(l), min_sig: l.min_sig, headline: l.headline, during: l.during, after: l.after })),
    sig_scale: RULES.sig_scale.classes.map((c) => ({ scale: c.sig, name: c.name, color: c.color, mmi: c.mmi, pga_gal_min: c.pga_gal_min, impact: c.impact })),
    disclaimer: RULES.disclaimer, site: { lat: site.lat, lon: site.lon, coastal }, assessments: items,
  }
}

http.createServer((req, res) => {
  const u = new URL(req.url, 'http://x'); const q = u.searchParams; const p = u.pathname
  // latensi kecil supaya skeleton/animasi loading terlihat saat pengembangan
  setTimeout(() => {
    if (p === '/health') return json(res, 200, { status: 'ok' })
    if (p === '/ready') return json(res, 200, { status: 'ready' })
    if (p === '/api/v1/capabilities') return json(res, 200, { data: { region_filter: REGIONS_ON, location_notifications: false, risk_assessment: !!RULES, analytics_timezone: 'Asia/Jakarta' }, meta: {} })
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
    if (p === '/api/v1/risk') {
      if (!RULES) return err(res, 503, 'risk_unavailable', 'risk assessment unavailable')
      const e = bad(q, ['from', 'to', 'min_magnitude', 'max_magnitude', 'lat', 'lon', 'radius_km', 'limit', 'coastal']); if (e) return err(res, 400, 'invalid_query', e)
      const pol = RULES.policy, nowMs = Date.now()
      const w = q.get('from') || q.get('to') ? timeWindow(q, false) : { from: nowMs - pol.default_lookback_hours * 3600000, to: nowMs }
      if (w.e) return err(res, 400, 'invalid_query', w.e)
      const lat = Number(q.get('lat')), lon = Number(q.get('lon')), km = Number(q.get('radius_km') || pol.default_radius_km), limit = Number(q.get('limit') || 100)
      const cq = q.get('coastal'); if (cq !== null && cq !== 'true' && cq !== 'false') return err(res, 400, 'invalid_query', 'coastal must be true or false')
      if (![lat, lon, km].every(Number.isFinite) || km <= 0 || km > 500 || q.get('lat') === null || q.get('lon') === null) return err(res, 400, 'invalid_query', 'invalid lat/lon/radius_km')
      if (!q.has('min_magnitude')) q.set('min_magnitude', String(pol.default_min_magnitude))
      const all = filterBy(q, w).map((x) => ({ ...x, distance_m: Math.round(hav(lat, lon, x.location.coordinates[1], x.location.coordinates[0])) })).filter((x) => x.distance_m <= km * 1000).sort((a, b) => a.distance_m - b.distance_m)
      const data = riskResponse(all.slice(0, limit), { lat, lon }, cq === null ? null : cq === 'true', nowMs)
      return json(res, 200, { data, meta: { from: new Date(w.from).toISOString(), to: new Date(w.to).toISOString(), radius_km: km, min_magnitude: Number(q.get('min_magnitude')), limit, truncated: all.length > limit } })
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
