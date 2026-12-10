// Klien API untuk backend Go (lihat backend/openapi.yaml).
// Dibuat defensif karena backend punya rate limit (120 req/menit, burst 30)
// dan batas 8 query bersamaan: request diantre maksimal 3 sekaligus.
const BASE = import.meta.env.VITE_API_BASE ?? ''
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

// Probe status server (liveness /health dan readiness /ready); true bila 200.
async function probe(path) {
  try { return (await fetch(`${BASE}${path}`, { headers: { Accept: 'application/json' }, cache: 'no-store' })).ok } catch { return false }
}
export const health = () => probe('/health')
export const ready = () => probe('/ready')
