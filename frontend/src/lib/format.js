// Helper format: waktu (WIB), skala magnitudo, kedalaman, koordinat.
export const WIB = 'Asia/Jakarta'
const DAY = 86400000

const partsFmt = new Intl.DateTimeFormat('id-ID', {
  timeZone: WIB, day: '2-digit', month: 'short', year: 'numeric',
  hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
})
const dateFmt = new Intl.DateTimeFormat('id-ID', { timeZone: WIB, day: '2-digit', month: 'short', year: 'numeric' })
const monthFmt = new Intl.DateTimeFormat('id-ID', { timeZone: WIB, month: 'short', year: 'numeric' })
const numFmt = new Intl.NumberFormat('id-ID')

const pick = (parts, type) => parts.find((p) => p.type === type)?.value ?? ''

export function formatWIB(iso) {
  if (!iso) return '-'
  const p = partsFmt.formatToParts(new Date(iso))
  return `${pick(p, 'day')} ${pick(p, 'month')} ${pick(p, 'year')}, ${pick(p, 'hour')}:${pick(p, 'minute')} WIB`
}
export const formatDateWIB = (iso) => dateFmt.format(new Date(iso))
export const formatMonthWIB = (iso) => monthFmt.format(new Date(iso))
export const formatNumber = (n) => numFmt.format(n)

export function formatUTC(iso) {
  const d = new Date(iso)
  const z = (n) => String(n).padStart(2, '0')
  return `${d.getUTCFullYear()}-${z(d.getUTCMonth() + 1)}-${z(d.getUTCDate())} ${z(d.getUTCHours())}:${z(d.getUTCMinutes())} UTC`
}

export function relativeTime(iso, now = Date.now()) {
  const diff = Math.max(0, now - new Date(iso).getTime())
  const min = Math.floor(diff / 60000)
  if (min < 1) return 'baru saja'
  if (min < 60) return `${min} menit lalu`
  const hr = Math.floor(min / 60)
  if (hr < 24) return `${hr} jam lalu`
  const day = Math.floor(hr / 24)
  if (day < 30) return `${day} hari lalu`
  return formatDateWIB(iso)
}

// ---- Tanggal input (YYYY-MM-DD, kalender WIB) <-> Date ----
export const startOfDayWIB = (ymd) => new Date(`${ymd}T00:00:00+07:00`)
export function ymdWIB(date) {
  const p = new Intl.DateTimeFormat('en-CA', { timeZone: WIB, year: 'numeric', month: '2-digit', day: '2-digit' }).format(date)
  return p // en-CA => YYYY-MM-DD
}
export const addDays = (date, n) => new Date(date.getTime() + n * DAY)
export const DAY_MS = DAY

// ---- Skala magnitudo: palet utama aplikasi ----
export const MAG_STEPS = [
  { min: 7, color: '#7A1CFF', text: '#fff', range: '7 atau lebih', name: 'Besar' },
  { min: 6, color: '#E0103A', text: '#fff', range: '6,0 – 6,9', name: 'Kuat' },
  { min: 5, color: '#FF7A00', text: '#000', range: '5,0 – 5,9', name: 'Sedang' },
  { min: 4, color: '#F2D100', text: '#000', range: '4,0 – 4,9', name: 'Ringan' },
  { min: 3, color: '#86D13B', text: '#000', range: '3,0 – 3,9', name: 'Minor' },
  { min: -Infinity, color: '#25C2B0', text: '#000', range: 'di bawah 3', name: 'Mikro' },
]
export const magStep = (m) => MAG_STEPS.find((s) => m >= s.min) ?? MAG_STEPS[MAG_STEPS.length - 1]
export const magColor = (m) => magStep(m).color
export const magRadius = (m) => Math.max(3, 2 + 0.34 * m * m)
export const fmtMag = (m) => (m == null ? '-' : Number(m).toFixed(1))

// ---- Kedalaman ----
export const DEPTH_STEPS = [
  { max: 70, color: '#E0103A', name: 'Dangkal', range: '< 70 km' },
  { max: 300, color: '#7A1CFF', name: 'Menengah', range: '70 – 300 km' },
  { max: Infinity, color: '#25C2B0', name: 'Dalam', range: '> 300 km' },
]
export const depthStep = (km) => DEPTH_STEPS.find((s) => km < s.max) ?? DEPTH_STEPS[2]
export const depthColor = (km) => depthStep(km).color

export function formatCoord(lat, lon) {
  const ns = lat < 0 ? 'LS' : 'LU'
  const ew = lon < 0 ? 'BB' : 'BT'
  return `${Math.abs(lat).toFixed(2)}° ${ns}, ${Math.abs(lon).toFixed(2)}° ${ew}`
}

export function formatDistance(m) {
  const km = m / 1000
  return km < 10 ? `${km.toFixed(1).replace('.', ',')} km` : `${Math.round(km)} km`
}

// ---- Geodesi ringan (untuk arah, jarak, dan simulasi) ----
const rad = (d) => (d * Math.PI) / 180
const deg = (r) => (r * 180) / Math.PI
const R_EARTH = 6371.0088
export function haversineKm(lat1, lon1, lat2, lon2) {
  const dLat = rad(lat2 - lat1), dLon = rad(lon2 - lon1)
  const a = Math.sin(dLat / 2) ** 2 + Math.cos(rad(lat1)) * Math.cos(rad(lat2)) * Math.sin(dLon / 2) ** 2
  return 2 * R_EARTH * Math.asin(Math.min(1, Math.sqrt(a)))
}
export function bearingDeg(lat1, lon1, lat2, lon2) {
  const dLon = rad(lon2 - lon1)
  const y = Math.sin(dLon) * Math.cos(rad(lat2))
  const x = Math.cos(rad(lat1)) * Math.sin(rad(lat2)) - Math.sin(rad(lat1)) * Math.cos(rad(lat2)) * Math.cos(dLon)
  return (deg(Math.atan2(y, x)) + 360) % 360
}
const DIRS = ['utara', 'timur laut', 'timur', 'tenggara', 'selatan', 'barat daya', 'barat', 'barat laut']
export const compass = (b) => DIRS[Math.round(b / 45) % 8]
export function destination(lat, lon, km, bearing) {
  const d = km / R_EARTH, b = rad(bearing), p1 = rad(lat), l1 = rad(lon)
  const p2 = Math.asin(Math.sin(p1) * Math.cos(d) + Math.cos(p1) * Math.sin(d) * Math.cos(b))
  const l2 = l1 + Math.atan2(Math.sin(b) * Math.sin(d) * Math.cos(p1), Math.cos(d) - Math.sin(p1) * Math.sin(p2))
  return { lat: deg(p2), lon: ((deg(l2) + 540) % 360) - 180 }
}
export function formatDuration(sec) {
  if (!Number.isFinite(sec)) return '-'
  if (sec < 90) return `${Math.max(1, Math.round(sec))} detik`
  return `${Math.round(sec / 60)} menit`
}
