import { bearingDeg, compass, haversineKm } from './format.js'

// Matriks evakuasi (jarak x magnitudo) di sisi frontend.
// PENTING: backend saat ini sengaja TIDAK menghitung risiko ("does not estimate shaking or risk"),
// jadi ini panduan indikatif untuk demo. Ambang batas bisa disesuaikan tim di MATRIX di bawah.
export const LEVELS = [
  {
    id: 0, key: 'aman', label: 'Aman', color: '#19C37D', text: '#000',
    plan: { during: [], after: [] },
    headline: 'Tidak ada gempa yang perlu ditindaklanjuti',
    actions: ['Tidak ada gempa signifikan di sekitar lokasi ini dalam 24 jam terakhir.', 'Tetap kenali jalur evakuasi dan siapkan tas siaga bencana.'],
  },
  {
    id: 1, key: 'perhatian', label: 'Perhatian', color: '#F2D100', text: '#000',
    plan: { during: ['Jauhi rak tinggi, lemari, dan kaca.', 'Tetap tenang. Jika guncangan terasa, merunduk dan berlindung.'], after: ['Periksa sekitar, lalu pantau informasi resmi BMKG.'] },
    headline: 'Guncangan ringan mungkin terasa',
    actions: ['Jauhi benda yang mudah jatuh: rak tinggi, lemari, kaca.', 'Tetap tenang dan pantau informasi resmi BMKG.'],
  },
  {
    id: 2, key: 'waspada', label: 'Waspada', color: '#FF7A00', text: '#000',
    plan: { during: ['Merunduk, berlindung di bawah meja kokoh, dan pegangan sampai guncangan berhenti.', 'Jauhi jendela, kaca, dan benda yang bisa jatuh.'], after: ['Periksa diri dan sekitar, waspadai gempa susulan.', 'Siapkan tas siaga dan kenali jalur evakuasi terdekat.'] },
    headline: 'Guncangan sedang hingga kuat mungkin terasa',
    actions: ['Merunduk, berlindung di bawah meja kokoh, lalu bertahan sampai guncangan berhenti.', 'Setelah berhenti, periksa sekitar dan waspadai gempa susulan.', 'Siapkan tas siaga dan kenali jalur evakuasi terdekat.'],
  },
  {
    id: 3, key: 'bahaya', label: 'Bahaya', color: '#E0103A', text: '#fff',
    plan: { during: ['MERUNDUK, BERLINDUNG, BERTAHAN. Lindungi kepala dan leher.', 'Di luar ruangan: menjauh dari bangunan, tiang listrik, dan pohon.', 'Jangan gunakan lift.'], after: ['Keluar ke ruang terbuka lewat jalur evakuasi, dengan tenang.', 'Matikan listrik dan gas jika aman. Waspadai gempa susulan.', 'Ikuti arahan BPBD dan BMKG.'] },
    headline: 'Guncangan kuat berpotensi merusak',
    actions: ['Merunduk, berlindung, bertahan. Setelah guncangan berhenti, keluar ke ruang terbuka lewat jalur evakuasi.', 'Jauhi bangunan, tiang listrik, dan kaca. Jangan gunakan lift.', 'Waspadai gempa susulan dan ikuti arahan BPBD/BMKG.'],
  },
]

export const DIST_BANDS = [25, 100, 250, 500] // batas atas (km)
export const MAG_BANDS = [4.5, 6, 7] // batas bawah kolom 2,3,4
// Baris = jarak (<=25, <=100, <=250, <=500). Kolom = magnitudo (<4,5 | 4,5–5,9 | 6–6,9 | >=7). Nilai = id level.
export const MATRIX = [
  [1, 2, 3, 3],
  [0, 1, 2, 3],
  [0, 0, 1, 2],
  [0, 0, 0, 1],
]
const MIN_MAG = 3.5 // di bawah ini selalu dianggap aman

export function levelFor(mag, distKm, depthKm = 0) {
  if (mag < MIN_MAG || distKm > DIST_BANDS[DIST_BANDS.length - 1]) return 0
  const row = DIST_BANDS.findIndex((d) => distKm <= d)
  const col = mag >= MAG_BANDS[2] ? 3 : mag >= MAG_BANDS[1] ? 2 : mag >= MAG_BANDS[0] ? 1 : 0
  let level = MATRIX[row][col]
  if (depthKm >= 300) level = Math.max(0, level - 1) // gempa sangat dalam: guncangan di permukaan melemah
  return level
}

export const needsTsunamiNote = (mag, depthKm, level) => mag >= 6.5 && depthKm <= 70 && level >= 2
export const TSUNAMI_NOTE = 'Jika Anda berada di pesisir dan merasakan guncangan kuat atau lama, segera menjauh dari pantai ke tempat tinggi tanpa menunggu peringatan resmi.'
export const DISCLAIMER = 'Panduan umum berdasarkan jarak dan magnitudo, bukan peringatan resmi. Selalu ikuti informasi BMKG dan arahan BPBD setempat.'

// Menilai satu gempa terhadap satu tempat: level, jarak, arah, perkiraan waktu tiba guncangan (gelombang S ~3,5 km/dtk).
export function assess(q, place) {
  const [lon, lat] = q.location.coordinates
  const km = q.distance_m != null ? q.distance_m / 1000 : haversineKm(place.lat, place.lon, lat, lon)
  const level = levelFor(q.magnitude, km, q.depth_km)
  return {
    level, km,
    dir: compass(bearingDeg(place.lat, place.lon, lat, lon)),
    eta: Math.hypot(km, q.depth_km || 0) / 3.5,
    tsunami: needsTsunamiNote(q.magnitude, q.depth_km, level),
  }
}
