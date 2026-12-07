# Awas!Gempa Frontend (Vue 3 + Vite + Leaflet)

Tema "Seismograf Brutalis": hitam-putih + halftone seperti slide, warna hanya untuk data (skala magnitudo & level peringatan).

Halaman: **Peta** (titik/heatmap, batas pulau, daftar, CSV), **Analitik** (ringkasan, tren + rata-rata M, perbandingan pulau, sebaran), **Lokasiku** (status evakuasi, tempat tersimpan, Pantau otomatis).

## Menjalankan
```powershell
npm install
npm run dev      # http://localhost:5173, /api diteruskan ke http://localhost:8000
npm run mock     # (terminal lain) backend sintetis tanpa MongoDB
```

## Fitur backend yang dipakai
`/capabilities`, `/regions`, `/earthquakes` (+cursor), `/earthquakes/{id}` (tautan `#/peta/<event_id>`), `/earthquakes/nearby`, `/analytics/summary` & `/trends`, `/health`, `/ready`, `PUT/DELETE /me/devices/{id}` (otomatis muncul saat `location_notifications=true`; isi body masih sementara karena belum ada skemanya di openapi).

## Catatan
- Matriks evakuasi ada di `src/lib/risk.js` (frontend), karena backend belum punya rule engine.
- Pemantau + notifikasi sistem jalan selama tab terbuka; Web Push saat tertutup menunggu FCM di backend.
- Geolocation & service worker butuh HTTPS atau localhost.
- nginx.conf sudah menambah proxy `/ready`.

## Fitur tambahan
- **Mode layar penuh** (`#/tv`, tombol ikon di header): peta besar, gempa terbaru raksasa, statistik 24 jam, sorotan otomatis tiap 9 detik. Cocok untuk presentasi.
- **Kalender gempa** 365 hari di Analitik (dari `/analytics/trends?bucket=day`).
- **Animasi gempa baru**: marker jatuh + gelombang, peta terbang ke lokasi. Tombol "Demo gempa baru" untuk uji coba.
- **Filter bisa dilipat** di halaman Peta.
