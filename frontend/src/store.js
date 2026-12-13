// State bersama (filter, data peta, analitik). Dipakai semua halaman supaya
// filter yang dipilih di Peta otomatis ikut ke Analitik.
import { reactive, shallowRef } from 'vue'
import { api, health, iso, num, ready } from './lib/api.js'
import { ISLAND_BBOX } from './lib/regions.js'
import { DAY_MS, MAG_STEPS, addDays, startOfDayWIB } from './lib/format.js'

export const PRESETS = [
  { id: '24h', label: '24 jam', ms: DAY_MS },
  { id: '7d', label: '7 hari', ms: 7 * DAY_MS },
  { id: '30d', label: '30 hari', ms: 30 * DAY_MS },
  { id: '1y', label: '1 tahun', ms: 365 * DAY_MS },
  { id: 'all', label: 'Semua', ms: 7300 * DAY_MS },
]
const LIST_MAX = 365 * DAY_MS // batas server: 366 hari untuk /earthquakes
const ANALYTICS_MAX = 7300 * DAY_MS // batas server: 7.320 hari
const PAGE_SIZE = 200

export const app = reactive({
  view: 'peta',
  theme: 'light',
  now: Date.now(),
  capabilities: null,
  pushCapability: null,
  regions: [],
  latest: null,
  latestAt: null,
  selected: null,
  focusTick: 0,
  pulse: { mag: 0, t: 0 },
  toast: null,
  status: { health: null, ready: null, at: null }, // /health dan /ready backend
  linkError: null,
  fresh: null, // gempa baru yang "jatuh" ke peta: { quake, t }
})

export const filters = reactive({ preset: '30d', from: '', to: '', minMag: null, maxMag: null, area: 'all' })

export const items = shallowRef([])
export const list = reactive({ loading: false, loadingMore: false, error: null, nextCursor: null, clamped: false, query: null, version: 0, window: null })
export const analytics = reactive({ loading: false, error: null, summary: null, trend: null, bucket: 'month', bucketMode: 'auto', magBins: [], islands: [], islandsLoading: false, daily: [], dailyLoading: false, notice: null, version: 0 })

// ---------- Filter -> parameter API ----------
export function resolveWindow(now = new Date()) {
  const f = filters
  if (f.preset === 'custom') {
    if (!f.from || !f.to) return { error: 'Isi tanggal mulai dan tanggal akhir.' }
    const from = startOfDayWIB(f.from)
    const to = addDays(startOfDayWIB(f.to), 1) // tanggal akhir ikut dihitung (batas "to" eksklusif)
    if (!(from < to)) return { error: 'Tanggal mulai harus sebelum tanggal akhir.' }
    return { from, to }
  }
  const p = PRESETS.find((x) => x.id === f.preset) ?? PRESETS[2]
  const to = new Date(Math.floor(now.getTime() / 1000) * 1000)
  return { from: new Date(to.getTime() - p.ms), to }
}

export function filterProblem() {
  if (filters.minMag != null && filters.maxMag != null && filters.minMag > filters.maxMag) return 'Magnitudo minimum tidak boleh lebih besar dari maksimum.'
  return resolveWindow().error ?? null
}

const clampWindow = (w, maxMs) => (w.to - w.from > maxMs ? { from: new Date(w.to.getTime() - maxMs), to: w.to, clamped: true } : { ...w, clamped: false })

function areaParams() {
  const a = filters.area
  if (a.startsWith('region:')) return { region_id: a.slice(7) }
  if (a.startsWith('bbox:')) {
    const b = ISLAND_BBOX.find((x) => x.id === a.slice(5))
    if (b) return { bbox: b.bbox.map((v) => num(v)).join(',') }
  }
  return {}
}

function filterParams(win, { magnitude = true, area = true } = {}) {
  return {
    from: iso(win.from),
    to: iso(win.to),
    ...(magnitude && filters.minMag != null ? { min_magnitude: num(filters.minMag, 1) } : {}),
    ...(magnitude && filters.maxMag != null ? { max_magnitude: num(filters.maxMag, 1) } : {}),
    ...(area ? areaParams() : {}),
  }
}

export const areaLabel = () => {
  const a = filters.area
  if (a === 'all') return 'Seluruh Indonesia'
  if (a.startsWith('bbox:')) return ISLAND_BBOX.find((x) => x.id === a.slice(5))?.name ?? a
  return app.regions.find((r) => `region:${r.id}` === a)?.name ?? a
}

const isAbort = (e) => e?.name === 'AbortError'

// ---------- Daftar gempa (peta + feed) ----------
let listCtl
export async function loadList({ more = false } = {}) {
  const problem = filterProblem()
  if (problem) { list.error = problem; items.value = []; list.nextCursor = null; return }
  if (more && !list.nextCursor) return
  listCtl?.abort()
  const ctl = (listCtl = new AbortController())
  if (more) list.loadingMore = true
  else { list.loading = true; list.error = null }
  try {
    let params
    if (more) params = { ...list.query, cursor: list.nextCursor }
    else {
      const raw = resolveWindow()
      const win = clampWindow(raw, LIST_MAX)
      list.clamped = win.clamped
      params = { ...filterParams(win), limit: PAGE_SIZE }
      list.query = params
      list.window = win
    }
    const res = await api.earthquakes(params, { signal: ctl.signal })
    items.value = more ? [...items.value, ...res.data] : res.data
    list.nextCursor = res.meta.next_cursor
    list.error = null
    if (!more) list.version++
  } catch (e) {
    if (isAbort(e)) return
    list.error = e.message
    if (!more) { items.value = []; list.nextCursor = null }
  } finally {
    if (listCtl === ctl) { list.loading = false; list.loadingMore = false }
  }
}

// ---------- Analitik ----------
// Kelas magnitudo untuk hitungan eksak per rentang (asumsi presisi 1 desimal seperti data BMKG).
const MAG_BINS = [...MAG_STEPS].reverse().map((s, i, arr) => ({
  name: s.name, range: s.range, color: s.color,
  lo: s.min, hi: i < arr.length - 1 ? arr[i + 1].min - 0.01 : Infinity,
}))

export function effectiveBucket(span) {
  const mode = analytics.bucketMode
  if (mode === 'day' && span <= 366 * DAY_MS) return 'day'
  if (mode === 'month') return 'month'
  return span <= 120 * DAY_MS ? 'day' : 'month'
}

let anaCtl
export async function loadAnalytics() {
  const problem = filterProblem()
  if (problem) { analytics.error = problem; return }
  anaCtl?.abort()
  const ctl = (anaCtl = new AbortController())
  analytics.loading = true
  analytics.error = null
  try {
    const raw = resolveWindow()
    const span = raw.to - raw.from
    const bucket = effectiveBucket(span)
    const sumWin = clampWindow(raw, ANALYTICS_MAX)
    const trendWin = bucket === 'day' ? clampWindow(raw, 365 * DAY_MS) : sumWin
    const o = { signal: ctl.signal }
    const userMin = filters.minMag ?? -Infinity
    const userMax = filters.maxMag ?? Infinity

    const binCalls = MAG_BINS.map((b) => {
      const lo = Math.max(b.lo, userMin)
      const hi = Math.min(b.hi, userMax)
      if (lo > hi) return Promise.resolve(0)
      const p = { ...filterParams(sumWin, { magnitude: false }) }
      if (Number.isFinite(lo)) p.min_magnitude = num(lo, 2)
      if (Number.isFinite(hi)) p.max_magnitude = num(hi, 2)
      return api.summary(p, o).then((r) => r.data.count)
    })
    const [summary, trend, ...counts] = await Promise.all([
      api.summary(filterParams(sumWin), o),
      api.trends({ ...filterParams(trendWin), bucket }, o),
      ...binCalls,
    ])
    if (ctl.signal.aborted) return
    analytics.summary = summary.data
    analytics.trend = trend.data
    analytics.bucket = bucket
    analytics.magBins = MAG_BINS.map((b, i) => ({ name: b.name, range: b.range, color: b.color, count: counts[i] }))
    const notes = []
    if (sumWin.clamped) notes.push('Rentang dipotong ke 20 tahun terakhir (batas server).')
    if (trendWin.clamped && bucket === 'day') notes.push('Tren harian dipotong ke 365 hari terakhir.')
    analytics.notice = notes.join(' ') || null
    analytics.version++
    loadIslands(sumWin, ctl)
    loadDaily(raw, ctl)
  } catch (e) {
    if (isAbort(e)) return
    analytics.error = e.message
  } finally {
    if (anaCtl === ctl) analytics.loading = false
  }
}

// Perbandingan pulau: satu ringkasan per kotak area pulau (memakai /analytics/summary + bbox).
async function loadIslands(win, ctl) {
  analytics.islandsLoading = true
  try {
    const rows = await Promise.all(ISLAND_BBOX.map((b) => api.summary(
      { ...filterParams(win, { area: false }), bbox: b.bbox.map((v) => num(v)).join(',') }, { signal: ctl.signal },
    ).then((r) => ({ id: b.id, name: b.name, count: r.data.count, avg: r.data.average_magnitude, max: r.data.max_magnitude }))))
    if (ctl.signal.aborted) return
    analytics.islands = rows.sort((a, b) => b.count - a.count)
  } catch (e) {
    if (!isAbort(e)) analytics.islands = []
  } finally {
    if (anaCtl === ctl) analytics.islandsLoading = false
  }
}

// Kalender: gempa per hari selama 365 hari terakhir (ikut filter magnitudo dan wilayah).
async function loadDaily(raw, ctl) {
  analytics.dailyLoading = true
  try {
    const win = { from: new Date(raw.to.getTime() - 365 * DAY_MS), to: raw.to }
    const r = await api.trends({ ...filterParams(win), bucket: 'day' }, { signal: ctl.signal })
    if (ctl.signal.aborted) return
    analytics.daily = r.data
  } catch (e) {
    if (!isAbort(e)) analytics.daily = []
  } finally {
    if (anaCtl === ctl) analytics.dailyLoading = false
  }
}

// ---------- Muat lazy: hanya halaman yang sedang dibuka ----------
const stale = { list: true, analytics: true }
export function ensureLoaded() {
  if ((app.view === 'peta' || app.view === 'tv') && stale.list) { stale.list = false; loadList() }
  if (app.view === 'analitik') {
    if (stale.analytics) { stale.analytics = false; loadAnalytics() }
    if (stale.list) { stale.list = false; loadList() } // sebaran kedalaman dihitung dari daftar yang dimuat
  }
}
export function filtersChanged() { stale.list = stale.analytics = true; ensureLoaded() }
export function reloadAll() { filtersChanged() }
export function setBucketMode(mode) { analytics.bucketMode = mode; stale.analytics = false; loadAnalytics() }

// ---------- Status server + tautan langsung ke satu gempa ----------
export async function checkStatus() {
  const [h, r] = await Promise.all([health(), ready()])
  app.status = { health: h, ready: r, at: Date.now() }
}

// Buka gempa dari tautan (#/peta/<event_id>) lewat GET /earthquakes/{event_id}.
export async function openEvent(id) {
  app.linkError = null
  try {
    const q = (await api.detail(id)).data
    selectQuake(q)
  } catch (e) {
    app.linkError = e.status === 404 ? 'Gempa dari tautan ini tidak ditemukan di database.' : e.message
  }
}
export const quakeLink = (q) => `${location.origin}/#/peta/${encodeURIComponent(q.event_id)}`

// ---------- Info awal + polling gempa terbaru ----------
let capabilityGeneration = 0
export async function refreshPushCapability() {
  const generation = ++capabilityGeneration
  try {
    const result = await api.capabilities({ signal: AbortSignal.timeout(8000) })
    if (generation === capabilityGeneration) app.pushCapability = result.data?.web_push === true
  } catch { if (generation === capabilityGeneration) app.pushCapability = null }
}
export async function loadCapabilities() {
  const generation = ++capabilityGeneration
  try {
    const caps = (await api.capabilities({ signal: AbortSignal.timeout(8000) })).data
    app.capabilities = caps
    if (generation === capabilityGeneration) app.pushCapability = caps?.web_push === true
    if (caps.region_filter) app.regions = (await api.regions()).data ?? []
  } catch { if (generation === capabilityGeneration) app.pushCapability = null }
}

export async function pollLatest() {
  try {
    const res = await api.earthquakes({ limit: 1 })
    const q = res.data[0]
    app.latestAt = Date.now()
    if (!q) return
    const isNew = app.latest && app.latest.event_id !== q.event_id && new Date(q.datetime) > new Date(app.latest.datetime)
    app.latest = q
    if (isNew) {
      firePulse(q.magnitude)
      app.fresh = { quake: q, t: Date.now() }
      app.toast = { id: Date.now(), quake: q }
      if (filters.preset !== 'custom') { stale.list = stale.analytics = true; ensureLoaded() }
    }
  } catch { /* polling gagal diam-diam; banner error hanya untuk aksi pengguna */ }
}

// Gempa tiruan untuk demo/presentasi: jatuh ke peta, seismograf melonjak, toast muncul. Tidak masuk daftar data.
export function demoQuake() {
  const b = ISLAND_BBOX[Math.floor(Math.random() * ISLAND_BBOX.length)]
  const [w, so, e, n] = b.bbox
  const q = {
    event_id: `DEMO-${Date.now()}`, datetime: new Date().toISOString(), magnitude: Math.round((4.6 + Math.random() * 2.4) * 10) / 10,
    depth_km: Math.round(8 + Math.random() * 60), region: `Demo: gempa tiruan di sekitar ${b.name}`, source_note: 'Demo, bukan gempa nyata',
    location: { type: 'Point', coordinates: [Number((w + Math.random() * (e - w)).toFixed(3)), Number((so + Math.random() * (n - so)).toFixed(3))] },
  }
  firePulse(q.magnitude)
  app.fresh = { quake: q, t: Date.now() }
  app.toast = { id: Date.now(), quake: q }
}
export function firePulse(mag) { app.pulse = { mag, t: performance.now() } }
let selectedAt = 0
export function selectQuake(q) { app.selected = q; app.focusTick++; selectedAt = performance.now() }
// Pilihan lama dibersihkan saat pindah halaman; pilihan baru (mis. dari tombol hero/toast) dipertahankan.
export function clearStaleSelection() { if (performance.now() - selectedAt > 600) app.selected = null }
export function clearSelected() { app.selected = null }

// ---------- Tema ----------
export function initTheme() {
  let t = null
  try { t = localStorage.getItem('awasgempa-theme') } catch { /* private mode */ }
  if (t !== 'light' && t !== 'dark') t = window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  setTheme(t)
}
export function setTheme(t) {
  app.theme = t
  document.documentElement.dataset.theme = t
  try { localStorage.setItem('awasgempa-theme', t) } catch { /* abaikan */ }
}
