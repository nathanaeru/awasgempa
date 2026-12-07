// Kotak area (bbox: barat,selatan,timur,utara) perkiraan per pulau besar.
// Dipakai sebagai filter wilayah kalau server belum punya katalog region resmi.
export const ISLAND_BBOX = [
  { id: 'sumatera', name: 'Sumatera', bbox: [95.0, -6.2, 106.2, 6.2] },
  { id: 'jawa', name: 'Jawa', bbox: [105.0, -8.9, 114.7, -5.8] },
  { id: 'bali-nusa', name: 'Bali & Nusa Tenggara', bbox: [114.5, -11.0, 125.2, -8.0] },
  { id: 'kalimantan', name: 'Kalimantan', bbox: [108.7, -4.3, 119.2, 4.5] },
  { id: 'sulawesi', name: 'Sulawesi', bbox: [118.7, -6.5, 125.4, 2.0] },
  { id: 'maluku', name: 'Maluku', bbox: [124.5, -8.5, 135.0, 3.0] },
  { id: 'papua', name: 'Papua', bbox: [130.0, -9.5, 141.1, 0.8] },
]

export const CITIES = [
  { name: 'Jakarta', lat: -6.2088, lon: 106.8456 },
  { name: 'Bekasi', lat: -6.2383, lon: 106.9756 },
  { name: 'Depok', lat: -6.4025, lon: 106.7942 },
  { name: 'Bandung', lat: -6.9175, lon: 107.6191 },
  { name: 'Yogyakarta', lat: -7.7956, lon: 110.3695 },
  { name: 'Surabaya', lat: -7.2575, lon: 112.7521 },
  { name: 'Denpasar', lat: -8.6705, lon: 115.2126 },
  { name: 'Medan', lat: 3.5952, lon: 98.6722 },
  { name: 'Padang', lat: -0.9471, lon: 100.4172 },
  { name: 'Makassar', lat: -5.1477, lon: 119.4327 },
  { name: 'Palu', lat: -0.8917, lon: 119.8707 },
  { name: 'Ambon', lat: -3.6954, lon: 128.1814 },
  { name: 'Jayapura', lat: -2.5337, lon: 140.7181 },
]
