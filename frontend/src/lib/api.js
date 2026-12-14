// Klien API untuk backend Go (lihat backend/openapi.yaml).
// Dibuat defensif karena backend punya rate limit (120 req/menit, burst 30)
// dan batas 8 query bersamaan: request diantre maksimal 3 sekaligus.
const BASE = import.meta.env?.VITE_API_BASE ?? ''
const MAX_PARALLEL = 3

export class ApiError extends Error {
  constructor({ status = 0, code = 'unknown', message = 'Terjadi kesalahan', fields, requestId, retryAfter }) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.fields = fields
    this.requestId = requestId
    this.retryAfter = retryAfter
  }
}

let running = 0
const waiting = []
function pump() {
  while (running < MAX_PARALLEL && waiting.length) {
    const job = waiting.shift()
    if (job.signal?.aborted) { job.reject(new DOMException('Aborted', 'AbortError')); continue }
    running++
    job.fn().then(job.resolve, job.reject).finally(() => { running--; pump() })
  }
}
const schedule = (fn, signal) => new Promise((resolve, reject) => { waiting.push({ fn, resolve, reject, signal }); pump() })

const sleep = (ms, signal) => new Promise((resolve, reject) => {
  const t = setTimeout(resolve, ms)
  signal?.addEventListener('abort', () => { clearTimeout(t); reject(new DOMException('Aborted', 'AbortError')) }, { once: true })
})

function toQuery(params) {
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue
    qs.set(k, String(v))
  }
  const s = qs.toString()
  return s ? `?${s}` : ''
}

async function request(path, params = {}, { signal, method = 'GET', body: payload } = {}) {
  const url = `${BASE}${path}${toQuery(params)}`
  for (let attempt = 0; attempt < 2; attempt++) {
    let res
    try {
      res = await schedule(() => fetch(url, { signal, method, headers: { Accept: 'application/json', ...(payload ? { 'Content-Type': 'application/json' } : {}) }, ...(payload ? { body: JSON.stringify(payload) } : {}) }), signal)
    } catch (e) {
      if (e.name === 'AbortError') throw e
      throw new ApiError({ code: 'network', message: 'Tidak bisa terhubung ke server. Pastikan backend berjalan.' })
    }
    if (res.status === 429 && attempt === 0) {
      const wait = Math.min(Number(res.headers.get('Retry-After')) || 1, 5)
      await sleep(wait * 1000, signal)
      continue
    }
    let body = null
    try { body = await res.json() } catch { /* body kosong atau bukan JSON */ }
    if (!res.ok) {
      const err = body?.error
      throw new ApiError({
        status: res.status,
        code: err?.code ?? `http_${res.status}`,
        message: friendly(res.status, err),
        fields: err?.fields,
        requestId: body?.request_id,
        retryAfter: Number(res.headers.get('Retry-After')) || undefined,
      })
    }
    return body
  }
  throw new ApiError({ status: 429, code: 'rate_limited', message: 'Terlalu banyak permintaan. Coba lagi sebentar.' })
}

function friendly(status, err) {
  if (status === 429) return 'Terlalu banyak permintaan ke server. Tunggu beberapa detik lalu coba lagi.'
  if (status === 503) return err?.code === 'notifications_disabled' ? 'Fitur notifikasi belum diaktifkan.' : 'Database sedang tidak tersedia. Coba lagi sebentar.'
  if (status === 504) return 'Query terlalu lama. Persempit rentang tanggal atau wilayahnya.'
  if (status === 400) return err?.message ? `Filter tidak valid: ${err.message}` : 'Filter tidak valid.'
  return err?.message ?? 'Terjadi kesalahan di server.'
}

// Backend hanya menerima angka desimal polos (tanpa notasi ilmiah, maks 15 desimal).
export const num = (v, digits = 4) => String(Number(Number(v).toFixed(digits)))
export const iso = (d) => d.toISOString() // contoh: 2026-12-05T03:00:00.000Z (cocok dengan format API)

export const api = {
  capabilities: (o) => request('/api/v1/capabilities', {}, o),
  regions: (o) => request('/api/v1/regions', {}, o),
  earthquakes: (p, o) => request('/api/v1/earthquakes', p, o),
  detail: (id, o) => request(`/api/v1/earthquakes/${encodeURIComponent(id)}`, {}, o),
  nearby: (p, o) => request('/api/v1/earthquakes/nearby', p, o),
  // Penilaian risiko di sebuah lokasi (rule engine backend). Tanpa from/to dipakai 24 jam terakhir.
  risk: (p, o) => request('/api/v1/risk', p, o),
  summary: (p, o) => request('/api/v1/analytics/summary', p, o),
  trends: (p, o) => request('/api/v1/analytics/trends', p, o),
  // Pendaftaran perangkat untuk push (opt-in). Backend rilis ini masih menjawab 503 notifications_disabled.
  registerDevice: (id, body, o) => request(`/api/v1/me/devices/${encodeURIComponent(id)}`, {}, { ...o, method: 'PUT', body }),
  removeDevice: (id, o) => request(`/api/v1/me/devices/${encodeURIComponent(id)}`, {}, { ...o, method: 'DELETE' }),
}


// Permintaan berkredensial ini selalu same-origin (tidak memakai VITE_API_BASE), tanpa redirect, tanpa cache,
// supaya token Bearer tidak bocor ke origin lain. Tidak ada jalur lama (/me/devices) yang dipanggil dari sini.
export const pushEnabled = (caps) => caps?.web_push === true
const b64u = (bytes) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
// Token pemilik: 32 byte acak, base64url tanpa padding, dibuat terpisah dari id langganan.
export const newPushToken = (c = globalThis.crypto) => b64u(c.getRandomValues(new Uint8Array(32)))
export const newPushId = (c = globalThis.crypto) => c.randomUUID()
export const PUSH_ID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
export function keyToBytes(s) {
  const p = String(s).replace(/-/g, '+').replace(/_/g, '/')
  const raw = atob(p + '='.repeat((4 - (p.length % 4)) % 4))
  return Uint8Array.from(raw, (ch) => ch.charCodeAt(0))
}
export function subscriptionBody(sub, place) {
  const j = typeof sub.toJSON === 'function' ? sub.toJSON() : sub
  const exp = Number.isInteger(j.expirationTime) ? j.expirationTime : null
  return {
    subscription: { endpoint: j.endpoint, keys: { p256dh: j.keys?.p256dh, auth: j.keys?.auth }, expiration_time_ms: exp },
    place: { lat: place.lat, lon: place.lon, radius_km: place.radius_km, min_magnitude: place.min_magnitude },
    consent_version: 'v1',
  }
}
export function createPushClient(f = (...a) => globalThis.fetch(...a)) {
  async function call(method, path, token, body, cancelUnconfirmed = false) {
    const headers = { Accept: 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(body ? { 'Content-Type': 'application/json' } : {}), ...(cancelUnconfirmed === true ? { 'X-AWG-Cancel-Unconfirmed': '1' } : {}) }
    try {
      // Pilot admission uses a same-origin cookie; write validation needs the browser's Origin.
      return await f(path, { method, headers, ...(body ? { body: JSON.stringify(body) } : {}), mode: 'same-origin', credentials: 'same-origin', redirect: 'error', cache: 'no-store', referrerPolicy: 'origin', signal: AbortSignal.timeout(8000) })
    } catch { throw new ApiError({ code: 'network', message: 'Tidak bisa terhubung ke server.' }) }
  }
  async function failure(res, message) {
    let code = `http_${res.status}`
    if (res.status === 403) {
      try { if ((await res.json())?.error === 'pilot_session_required') code = 'pilot_session_required' } catch {}
    }
    return new ApiError({ status: res.status, code, message })
  }
  const path = (id) => { if (!PUSH_ID_RE.test(id)) throw new Error('id langganan tidak valid'); return `/api/v1/push/subscriptions/${id}` }
  return {
    async config() {
      const res = await call('GET', '/api/v1/push/config')
      if (!res.ok) throw await failure(res, 'Konfigurasi push belum tersedia.')
      let b = null
      try { b = await res.json() } catch { /* bukan JSON */ }
      const k = b?.data?.vapid_public_key
      if (typeof k !== 'string' || !k) throw new ApiError({ status: res.status, code: 'bad_config', message: 'Konfigurasi push tidak valid.' })
      return k
    },
    async reserve(token) {
      const res = await call('POST', '/api/v1/push/subscriptions', token)
      if (res.status !== 200) throw await failure(res, 'Server belum bisa menyiapkan pendaftaran.')
      let body
      try { body = await res.json() } catch {}
      const id = body?.data?.installation_id
      if (typeof id !== 'string' || !PUSH_ID_RE.test(id)) throw new ApiError({ status: res.status, code: 'bad_reservation', message: 'Jawaban pendaftaran tidak valid.' })
      return id
    },
    async put(id, token, body) {
      const res = await call('PUT', path(id), token, body)
      if (res.status !== 204) throw await failure(res, 'Server belum mengonfirmasi pendaftaran.')
      return true
    },
    async remove(id, token, cancelUnconfirmed = false) {
      const res = await call('DELETE', path(id), token, undefined, cancelUnconfirmed)
      if (res.status === 403) throw await failure(res, 'Server belum mengonfirmasi pencabutan.')
      return res.status === 204
    },
  }
}
export const pushClient = createPushClient()

// Probe status server (liveness /health dan readiness /ready); true bila 200.
async function probe(path) {
  try { return (await fetch(`${BASE}${path}`, { headers: { Accept: 'application/json' }, cache: 'no-store' })).ok } catch { return false }
}
export const health = () => probe('/health')
export const ready = () => probe('/ready')
