import { reactive } from 'vue'
import { bearingDeg, compass } from './format.js'

// Penilaian risiko dikerjakan backend (GET /api/v1/risk; aturan di backend/internal/evacuation/rules.json):
// magnitudo + kedalaman + jarak -> percepatan tanah (PGA) -> kelas SIG-BMKG -> tingkat peringatan.
// File ini TIDAK menghitung level. Isinya hanya:
//  - LEVELS: nama dan warna tampilan awal (sebelum respons pertama tiba) dan untuk simulasi,
//  - catalog: katalog panduan dari respons backend terakhir (teks instruksi, tabel SIG),
//  - adapter dari respons backend ke bentuk yang dipakai pemantau.
// Nama dan warna di LEVELS mencerminkan rules.json; teks panduan sengaja tidak disalin ke sini.
export const LEVELS = [
  { id: 0, key: 'aman', label: 'Aman', color: '#19C37D', text: '#000' },
  { id: 1, key: 'waspada', label: 'Waspada', color: '#F2D100', text: '#000' },
  { id: 2, key: 'siaga', label: 'Siaga', color: '#FF7A00', text: '#000' },
  { id: 3, key: 'awas', label: 'Awas', color: '#E0103A', text: '#fff' },
]

export const DISCLAIMER = 'Perkiraan indikatif, bukan peringatan resmi. Selalu ikuti informasi BMKG dan arahan BPBD setempat.'
const S_WAVE_KMS = 3.5 // kecepatan tipikal gelombang S di kerak, hanya untuk perkiraan kasar waktu tiba

// Katalog dari respons /risk terakhir: levels[] (label, warna, headline, during, after, min_sig) dan sig_scale[].
export const catalog = reactive({ levels: [], sigScale: [], disclaimer: DISCLAIMER })

export function useCatalog(data) {
  if (!Array.isArray(data?.levels) || !data.levels.length) return
  catalog.levels = data.levels
  catalog.sigScale = Array.isArray(data.sig_scale) ? data.sig_scale : []
  if (data.disclaimer) catalog.disclaimer = data.disclaimer
}

export const levelStyle = (lv) => ({ background: lv.color, color: lv.text_color ?? lv.text })

// Tingkat tertinggi yang dicapai oleh kelas SIG tertentu (pemetaan ada di backend: min_sig).
export function levelOfSig(scale) {
  const ls = catalog.levels
  for (let i = ls.length - 1; i > 0; i--) if (scale >= ls[i].min_sig) return ls[i]
  return ls[0] ?? LEVELS[0]
}

export const planFor = (level) => ({ during: catalog.levels[level]?.during ?? [], after: catalog.levels[level]?.after ?? [] })

// Satu elemen `assessments` dari /risk -> bentuk yang dipakai pemantau dan layar darurat.
// `tsunami` adalah blok `tsunami` pada respons (penapisan awal, bukan status resmi BMKG).
export function fromAssessment(as, q, place, tsunami) {
  const [lon, lat] = q.location.coordinates
  const mine = !!tsunami && tsunami.event_id === q.event_id
  return {
    level: as.level.id,
    km: as.epicentral_km,
    dir: compass(bearingDeg(place.lat, place.lon, lat, lon)),
    eta: as.hypocentral_km / S_WAVE_KMS,
    tsunami: mine,
    tsunamiAdvice: mine ? tsunami.advice : '',
    sig: as.sig ? { scale: as.sig.scale, name: as.sig.name } : null,
    mmi: as.mmi,
  }
}
