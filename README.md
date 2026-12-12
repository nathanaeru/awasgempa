# Awas!Gempa — Indonesia Earthquake Dashboard & Real-Time Mitigation System

![Project Status](https://img.shields.io/badge/Status-Active-brightgreen)
![Course](https://img.shields.io/badge/Course-Basis%20Data%20Lanjut-blue)
![Stack](https://img.shields.io/badge/Stack-MongoDB%20|%20SeaweedFS%20|%20Airflow%20|%20Go%20|%20Vue%203-orange)

**Awas!Gempa** adalah platform pemantauan, mitigasi risiko, dan analitik data gempa bumi terintegrasi untuk wilayah Indonesia. Sistem ini mengolah data gempa *real-time* dari API BMKG serta data historis berskala masif (2008–2026), memanfaatkan arsitektur *pipeline* NoSQL (MongoDB) untuk kalkulasi jarak geospasial (*Spatial Proximity*) dan *Dynamic Evacuation Rule Engine*.

---

## 🚀 Latar Belakang & Fitur Utama

Indonesia terletak di jalur *Ring of Fire* dengan aktivitas seismik sangat tinggi. Sebagian besar aplikasi pasif hanya memberikan informasi satu arah. **Awas!Gempa** mengisi celah tersebut dengan fitur mitigasi aktif:

1. **Real-Time Spatial Proximity & Risk Matching**: Menghitung jarak presisi antara lokasi GPS pengguna dengan episentrum gempa secara instan menggunakan kueri geospasial MongoDB (`$geoNear`, jarak dalam meter).
2. **Dynamic Evacuation Rule Engine & Push Notification**: Mengolah matriks Jarak + Magnitudo di GoBackend untuk memberikan instruksi evakuasi spesifik dan notifikasi darurat via Firebase Cloud Messaging (`fcm_token`).
3. **Interactive Earthquake Mapping**: Visualisasi sebaran titik gempa bumi interaktif berbasis Vue 3 dan Leaflet.js dengan penanda (*marker/cluster*) dinamis sesuai magnitudo dan kedalaman.
4. **Deep-Dive Analytics & Custom Historical Filter**: Dashboard analitik statistik tren frekuensi gempa, rata-rata magnitudo, dan filter wilayah/pulau berbasis rentang tanggal.

---

## Arsitektur System & Tech Stack

Sistem dibangun menggunakan arsitektur *microservices* berbasis **Docker Compose** dengan 6 services: MongoDB, SeaweedFS, backend Go, frontend Vue, Airflow, dan PostgreSQL untuk metadata Airflow.

* **Database NoSQL Utama**: `MongoDB` — Penyimpanan dokumen GeoJSON native dengan indeks `2dsphere`.
* **Object Storage & Staging**: `SeaweedFS` — Pengarsipan *raw JSON/TSV* (S3-compatible, ultra-lightweight).
* **ETL & Data Pipeline**: `Python 3.10` (`Pandas`, `PyMongo`, `Boto3`, `Requests`); skrip ETL dijalankan sebagai task di dalam kontainer Airflow, bukan sebagai service/kontainer terpisah.
* **Orkestrator Workflows**: `Apache Airflow 2.9` — Menjadwalkan ETL API BMKG setiap 5 menit dengan retry. Import historis dijalankan manual di kontainer Airflow, di luar DAG terjadwal.
* **Backend REST API**: `GoLang 1.27` — High-concurrency REST API, penanganan kueri geospasial, dan *evacuation rule engine*.
* **Frontend Web Dashboard**: `Vue 3` + `Leaflet.js` + `Vite` — Dashboard interaktif dan penangkapan koordinat via HTML5 Geolocation.

---

## Alur Data (Ingestion dan Serving)

```mermaid
flowchart LR
    bmkg["API BMKG<br/>gempaterkini + gempadirasakan"]

    subgraph airflow["Kontainer Airflow (standalone)"]
        scheduler["Scheduler / DAG<br/>tiap 5 menit; 2 retry"]
        etl["Python ETL task<br/>ambil JSON, parse field,<br/>bentuk GeoJSON Point"]
        scheduler -->|"jadwalkan / retry"| etl
    end

    s3[("SeaweedFS<br/>S3 staging")]
    mongo[("MongoDB<br/>earthquakes")]
    ui["Vue 3 + Leaflet"]
    api["Go Backend API"]

    bmkg -->|"HTTP JSON"| etl
    etl -->|"stage raw JSON"| s3
    etl -->|"upsert dokumen<br/>berdasarkan event_id"| mongo
    ui <-->|"REST request / response"| api
    api <-->|"list/detail: find<br/>nearby/risk: $geoNear<br/>analytics: aggregate"| mongo
```

Pada ingestion terjadwal, Airflow menjalankan task Python di kontainer Airflow yang sama (bukan service ETL terpisah). Task mengambil dua feed BMKG, men-stage respons mentah ke SeaweedFS, lalu mengubah record menjadi dokumen dengan lokasi GeoJSON dan melakukan upsert ke MongoDB berdasarkan `event_id`. DAG dikonfigurasi untuk mencoba ulang task dua kali dengan jeda satu menit jika gagal.

Untuk serving, frontend mengirim request ke Go Backend dan menerima response melalui REST API. Backend membaca MongoDB: endpoint daftar/detail memakai query dokumen, endpoint nearby dan risk memakai `$geoNear`, sementara endpoint analitik memakai aggregation. `$geoNear` hanya digunakan untuk pencarian berbasis kedekatan, bukan untuk semua request.

Import data historis dijalankan manual di kontainer Airflow, bukan oleh DAG terjadwal. Skrip mengunduh arsip TSV terkompresi dari `https://gempa.kekavigi.xyz/katalog_gempa_v2.tsv.gz`, mengekstraknya ke direktori sementara, men-stage TSV ke SeaweedFS, lalu memprosesnya dalam batch untuk upsert ke MongoDB. Arsip unduhan dan hasil ekstraksi sementara dihapus setelah proses selesai; berkas dataset tidak perlu disimpan atau di-mount secara lokal.

---

## Evacuation Rule Engine (Backend Go)

Mesin aturan evakuasi ada di `backend/internal/evacuation` dan dipakai oleh `GET /api/v1/risk?lat=&lon=` (opsional `radius_km`, `from`, `to`, `min_magnitude`, `limit`, `coastal=true|false`). Dokumentasi lengkap parameter dan respons ada di `backend/openapi.yaml`.

**Alur perhitungan** (setiap tahap bersumber dan dapat diaudit di `rules.json`):

1. **PGA di lokasi**: Fukushima & Tanaka (1990), dengan koreksi jarak rupture dari panjang rupture Wells & Coppersmith (1994).
2. **Kelas intensitas**: PGA diklasifikasikan ke skala **SIG-BMKG I-V** memakai batas PGA pada tabel SIG-BMKG. Padanan MMI (Worden dkk. 2012) ditampilkan sebagai informasi.
3. **Tingkat peringatan**: kelas SIG dipetakan ke tingkat **Aman, Waspada, Siaga, Awas**. Nama tingkat meminjam tangga peringatan BMKG/BNPB, tetapi pemetaannya adalah **kebijakan aplikasi** (bukan klasifikasi resmi BMKG) dan dapat diubah lewat `min_sig`.
4. **Instruksi**: teks tindakan dipilih menurut tingkat dan fase (`during` bila gempa baru saja terjadi, `after` sesudahnya).

**Batasan yang sengaja dijaga**

- Gempa di bawah rentang validitas model (M < 5,0) dikembalikan dengan `evaluated: false`, tidak diekstrapolasi.
- Untuk gempa menengah/dalam atau di luar rentang model, hasil diberi catatan (`notes`) bahwa perkiraan kurang andal.
- Tsunami hanya **penapisan awal** (M >= 7,0, kedalaman <= 100 km, pusat gempa di laut). Status resmi Waspada (< 0,5 m), Siaga (0,5-3 m), dan Awas (> 3 m) ditetapkan BMKG lewat pemodelan dan **tidak pernah dihitung** oleh mesin ini.
- Hasil bersifat indikatif: kondisi tanah dan bangunan setempat tidak diperhitungkan. Selalu ikuti informasi BMKG dan arahan BPBD.

**Mengubah aturan tanpa mengubah kode**: salin `backend/internal/evacuation/rules.json`, ubah nilainya, mount ke kontainer backend, lalu setel `EVACUATION_RULES_FILE`. Berkas divalidasi saat start; nilai yang tidak masuk akal atau field yang salah ketik membuat backend menolak berjalan. Tanpa variabel itu dipakai aturan bawaan yang tertanam di binary.

**Sumber**: Fukushima & Tanaka (1990) BSSA 80(4); Wells & Coppersmith (1994) BSSA 84(4); Worden dkk. (2012) BSSA 102(1); Muzli (2016) Jurnal Meteorologi dan Geofisika 17(2) untuk SIG-BMKG; klasifikasi kedalaman dan status tsunami dari BMKG/BNPB.

## Desain Basis Data (MongoDB NoSQL)

### 1. Skema Dokumen Gempa (`earthquakes`)
```json
{
  "event_id": "20261027103000_105.12_-6.75",
  "datetime": { "$date": "2026-10-27T10:30:00Z" },
  "magnitude": 5.4,
  "depth_km": 15.0,
  "region": "Sumur, Banten",
  "potential": "Tidak berpotensi tsunami",
  "location": {
    "type": "Point",
    "coordinates": [105.12, -6.75]
  },
  "created_at": { "$date": "2026-10-27T10:31:05Z" }
}
```

### 2. Skema Dokumen Pengguna (`users`)
```json
{
  "fcm_token": "eXamPleFCMTokenFrontendPushNotif...",
  "name": "Budi Santoso",
  "last_known_location": {
    "type": "Point",
    "coordinates": [106.8272, -6.1754]
  },
  "updated_at": { "$date": "2026-10-27T08:00:00Z" }
}
```

### 3. Indeks MongoDB (`mongodb/init-mongo.js`)
* **Indeks Geospasial**:
  * `db.earthquakes.createIndex({ "location": "2dsphere" });`
  * `db.users.createIndex({ "last_known_location": "2dsphere" });`
* **Compound Index**:
  * `db.earthquakes.createIndex({ "datetime": -1, "magnitude": -1 });`
* **Unique Index**:
  * `db.earthquakes.createIndex({ "event_id": 1 }, { unique: true });`

---

## 🛠 Prerequisites (Persyaratan Sistem)

Sebelum memulai, pastikan perangkat Anda telah terpasang dependensi berikut:

1. **Docker Engine** (v24.0+) & **Docker Compose** (v2.20+)
2. **WSL2** (khusus pengguna Windows, direkomendasikan Ubuntu 22.04 / 24.04 / 26.04 LTS)
3. **Node.js** (v18+) & **npm** (opsional, jika ingin running frontend secara lokal tanpa Docker)
4. **Go** (v1.22+) & **Python** (v3.10+) (opsional, untuk pengembangan lokal)

---

## Struktur Proyek

```text
awasgempa/
├── .env.example               # Template variabel lingkungan
├── docker-compose.yml         # Konfigurasi Orchestration 5 Kontainer
├── mongodb/
│   └── init-mongo.js          # Script inisialisasi DB & Indexing MongoDB
├── etl/
│   ├── Dockerfile             # Container ETL Python
│   ├── requirements.txt       # Dependencies Python (pymongo, boto3, pandas, dll)
│   ├── script.py              # Script ETL Polling Real-time API BMKG
│   └── import_historical.py   # Download, ekstrak, dan import dataset historis
├── airflow/
│   └── dags/
│       └── earthquake_dag.py  # Airflow DAG for Scheduled Ingestion
├── backend/
│   ├── Dockerfile             # Multi-stage build Go Backend
│   ├── go.mod                 # Go module file
│   └── main.go                # REST API Service & Evacuation Engine
└── frontend/
    ├── Dockerfile             # Vue 3 Nginx Production Build
    ├── package.json           # Node Dependencies (Leaflet, Vue, Vite)
    ├── vite.config.js
    └── src/                   # Master Code UI Vue 3 Component & Maps
```

---

## Langkah Setup & Instalasi

### 1. Clone Repositori & Konfigurasi Variabel Lingkungan
```bash
git clone https://github.com/username/awasgempa.git
cd awasgempa

# Salin berkas lingkungan
cp .env.example .env
```

### 2. Jalankan Seluruh Cluster dengan Docker Compose
Jalankan perintah berikut untuk mengonstruksi image dan menjalankan seluruh kontainer di latar belakang (*detached mode*):

```bash
docker compose up -d --build

# Wajib sebelum memakai API; aman dijalankan ulang setelah pembaruan skema backend
docker compose run --rm backend migrate
```

### 3. Verifikasi Status Kontainer
Pastikan kontainer berjalan dan backend siap:
```bash
docker compose ps
curl http://localhost:8000/ready
```

### 4. Menjalankan Aplikasi Frontend
Buka web browser pada alamat [http://localhost:5173](http://localhost:5173) untuk mengakses halaman frontend aplikasi.

---

## Eksekusi Import Data Historis

Dataset historis diunduh saat import dari [https://gempa.kekavigi.xyz/katalog_gempa_v2.tsv.gz](https://gempa.kekavigi.xyz/katalog_gempa_v2.tsv.gz) dan diekstrak di dalam kontainer. Tidak perlu mengunduh atau menempatkan `katalog_gempa_v2.tsv` secara manual.

Untuk memuat dataset historis ini ke dalam SeaweedFS (Staging) dan MongoDB:

```bash
# Unduh, ekstrak, lalu import dataset historis melalui kontainer Airflow/ETL
docker compose exec airflow python /opt/airflow/etl/import_historical.py
```

*Skrip ini men-stage TSV hasil ekstraksi ke SeaweedFS, lalu memproses data dalam batch 5.000 dokumen dan melakukan upsert ke MongoDB berbasis `event_id`. Berkas unduhan dan ekstraksi disimpan sementara dan dibersihkan setelah proses selesai.*

---

## Daftar Port & Layanan

Setelah seluruh kontainer aktif, Anda dapat mengakses layanan berikut melalui peramban web:

| Layanan | Deskripsi | URL / Endpoint | Credentials |
| :--- | :--- | :--- | :--- |
| **Frontend Web** | Dashboard Interaktif & Peta Leaflet | `http://localhost:5173` | - |
| **Backend REST API** | Service API GoLang | `http://localhost:8000/health` | - |
| **Apache Airflow** | Workflow Orchestrator UI | `http://localhost:8085` | User: `airflow` \| Pass: `airflow_password` |
| **SeaweedFS S3 API** | Object Storage Staging Endpoint | `http://localhost:8333` | AccessKey: `any` \| Secret: `any` |
| **SeaweedFS Master** | Master Admin UI | `http://localhost:9333` | - |
| **MongoDB** | Database Engine | `mongodb://localhost:27017` | User: `admin` \| Pass: `password123` |

---

## Anggota Kelompok

**Tugas Akhir Mata Kuliah Basis Data Lanjut (Gasal 2026/2027)**  
*Fakultas Ilmu Komputer, Universitas Indonesia*

| Nama | NPM |
| :--- | :--- |
| **Nathanael Leander Herdanatra** | 2406421320 |
| **Ardyana Feby Pratiwi** | 2406398274 |
| **Michael Stephen Daniel Panjaitan** | 2406496321 |
| **Muhammad Faza Al-Banna** | 2406496082 |
| **Tasya Nabila Anggita Saragih** | 2406351005 |