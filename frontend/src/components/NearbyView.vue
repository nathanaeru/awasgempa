<script setup>
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import QuakeMap from './QuakeMap.vue'
import { api, iso, num } from '../lib/api.js'
import { CITIES } from '../lib/regions.js'
import { DAY_MS, fmtMag, formatDistance, formatWIB, magStep, relativeTime } from '../lib/format.js'
import { LEVELS, catalog, levelOfSig, levelStyle, useCatalog } from '../lib/risk.js'
import WatchPanel from './WatchPanel.vue'
import PushPanel from './PushPanel.vue'
import { app, selectQuake } from '../store.js'
import { MAX_SAVED, addPlace, me, removePlace, setMyLoc, useMyGps, watcher } from '../alerts.js'

// ---- Lokasi (dibagi dengan pemantau otomatis lewat `me`) ----
const loc = computed(() => me.loc)
const geo = watcher.gps // { asking, error }
const manual = reactive({ lat: '', lon: '', error: '' })
const city = ref('')
const citySelect = ref(null)
const saveButton = ref(null)
const save = reactive({ name: '', msg: '', err: '' })

function preparePlace() { (loc.value ? saveButton.value : citySelect.value)?.focus() }

function setLoc(lat, lon, label) { setMyLoc(lat, lon, label, 'manual'); geo.error = ''; manual.error = '' }
function locate() { city.value = ''; useMyGps() }
function pickCity() {
  const c = CITIES.find((x) => x.name === city.value)
  if (c) { manual.lat = ''; manual.lon = ''; setLoc(c.lat, c.lon, c.name) }
}
function applyManual() {
  const lat = Number(String(manual.lat).replace(',', '.'))
  const lon = Number(String(manual.lon).replace(',', '.'))
  if (manual.lat === '' || manual.lon === '' || !Number.isFinite(lat) || !Number.isFinite(lon) || Math.abs(lat) > 90 || Math.abs(lon) > 180) {
    manual.error = 'Isi lintang antara -90 dan 90, bujur antara -180 dan 180. Contoh: -6.2088 dan 106.8456.'
    return
  }
  city.value = ''
  setLoc(lat, lon, 'Koordinat manual')
}
function savePlace() {
  save.err = ''; save.msg = ''
  if (!loc.value) return
  const r = addPlace(save.name || loc.value.label, loc.value.lat, loc.value.lon)
  if (r.error) save.err = r.error
  else { save.msg = 'Tersimpan. Tempat ini ikut dipantau otomatis.'; save.name = '' }
}
const useSaved = (p) => { city.value = ''; setMyLoc(p.lat, p.lon, p.name, 'manual') }

// ---- Parameter pencarian ----
const radius = ref(200)
const lookback = ref('7d')
const minMag = ref(3)
const LOOKBACKS = [{ id: '24h', label: '24 jam', ms: DAY_MS }, { id: '7d', label: '7 hari', ms: 7 * DAY_MS }, { id: '30d', label: '30 hari', ms: 30 * DAY_MS }]

// entries: hasil /risk untuk rentang yang dipilih (daftar). verdict/trigger: hasil /risk untuk 24 jam terakhir (status).
const res = reactive({ loading: false, error: null, items: [], entries: [], verdict: null, trigger: null, truncated: false, version: 0 })
let ctl, timer
async function search() {
  if (!loc.value) return
  ctl?.abort()
  const mine = (ctl = new AbortController())
  res.loading = true; res.error = null
  try {
    const to = new Date(Math.floor(Date.now() / 1000) * 1000)
    const from = new Date(to.getTime() - LOOKBACKS.find((l) => l.id === lookback.value).ms)
    const base = { lat: num(loc.value.lat, 4), lon: num(loc.value.lon, 4), radius_km: num(radius.value, 0) }
    // Daftar memakai rentang pilihanmu; status selalu 24 jam terakhir (bawaan backend). 'Semua' = min_magnitude 0.
    const [list, now] = await Promise.all([
      api.risk({ ...base, from: iso(from), to: iso(to), limit: 100, min_magnitude: minMag.value != null ? num(minMag.value, 1) : 0 }, { signal: mine.signal }),
      api.risk(base, { signal: mine.signal }),
    ])
    if (ctl !== mine) return
    useCatalog(now.data)
    res.entries = list.data.assessments
    res.items = list.data.assessments.map((i) => i.event)
    res.verdict = now.data
    res.trigger = now.data.assessments.find((i) => i.event.event_id === now.data.trigger_event_id) ?? null
    res.truncated = list.meta.truncated
    res.version++
  } catch (e) {
    if (e.name === 'AbortError') return
    res.error = e.message
    res.items = []
    res.entries = []
    res.verdict = null
    res.trigger = null
  } finally {
    if (ctl === mine) res.loading = false
  }
}
watch([loc, lookback, minMag], () => { clearTimeout(timer); timer = setTimeout(search, 120) })
watch(radius, () => { clearTimeout(timer); timer = setTimeout(search, 450) })
onBeforeUnmount(() => { ctl?.abort(); clearTimeout(timer) })

// ---- Hasil + level ----
// Level, kelas SIG, dan panduan semuanya datang dari backend; di sini hanya ditampilkan.
const rows = computed(() => res.entries.map(({ event, assessment }) => ({
  ...event, assessment, evaluated: assessment.evaluated, recent: app.now - new Date(event.datetime).getTime() <= DAY_MS,
})))
const trigger = computed(() => res.trigger?.event ?? null)
const sig = computed(() => res.trigger?.assessment.sig ?? null)
const status = computed(() => {
  const v = res.verdict
  if (!v) return { ...LEVELS[0], headline: 'Memeriksa gempa di sekitar lokasi…', actions: [] }
  return { label: v.level.label, color: v.level.color, text: v.level.text_color, headline: v.headline, actions: v.instructions }
})
const tsunamiAdvice = computed(() => res.verdict?.tsunami?.advice ?? '')
const user = computed(() => (loc.value ? { lat: loc.value.lat, lon: loc.value.lon } : null))
</script>

<template>
  <div class="lk">
    <div class="lk__left">
      <section class="panel card" aria-label="Lokasi">
        <h2 class="panel-title">Lokasi yang dicek</h2>
        <p v-if="loc" class="where mono"><i aria-hidden="true"></i>{{ loc.label }} · {{ loc.lat.toFixed(4) }}, {{ loc.lon.toFixed(4) }}</p>
        <button class="btn btn--primary" type="button" :disabled="geo.asking" @click="locate">
          <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="3.5"/><path d="M12 2v4M12 18v4M2 12h4M18 12h4"/></svg>
          {{ geo.asking ? 'Mencari lokasi…' : 'Gunakan lokasi saya' }}
        </button>
        <p v-if="geo.error" class="err" role="alert">{{ geo.error }}</p>

        <label class="field">Atau pilih kota
          <select ref="citySelect" v-model="city" @change="pickCity">
            <option value="" disabled>Pilih kota…</option>
            <option v-for="c in CITIES" :key="c.name" :value="c.name">{{ c.name }}</option>
          </select>
        </label>

        <div class="coords">
          <label class="field">Lintang<input v-model="manual.lat" inputmode="decimal" placeholder="-6.2088" @keydown.enter="applyManual" /></label>
          <label class="field">Bujur<input v-model="manual.lon" inputmode="decimal" placeholder="106.8456" @keydown.enter="applyManual" /></label>
          <button class="btn btn--sm" type="button" @click="applyManual">Terapkan</button>
        </div>
        <p v-if="manual.error" class="err" role="alert">{{ manual.error }}</p>

        <hr />
        <label class="field">Radius pencarian: <b class="tnum">{{ radius }} km</b>
          <input v-model.number="radius" type="range" min="25" max="500" step="25" />
        </label>
        <div class="two">
          <div class="field">Rentang waktu
            <div class="seg" role="group" aria-label="Rentang waktu">
              <button v-for="l in LOOKBACKS" :key="l.id" type="button" :aria-pressed="lookback === l.id" @click="lookback = l.id">{{ l.label }}</button>
            </div>
          </div>
          <label class="field">Magnitudo min.
            <select v-model.number="minMag"><option :value="null">Semua</option><option :value="3">M 3+</option><option :value="4">M 4+</option><option :value="5">M 5+</option></select>
          </label>
        </div>
        <p class="muted small">Koordinat hanya dikirim ke server untuk pencarian ini dan tidak disimpan.</p>
      </section>

      <section v-if="loc" class="status" :style="{ background: status.color, color: status.text }" aria-live="polite" :aria-busy="res.loading">
        <p class="status__lab">Status di {{ loc.label }}</p>
        <h2 class="status__lv disp">{{ status.label }}</h2>
        <p class="status__hd">{{ status.headline }}</p>
        <p v-if="trigger" class="status__trig tnum">Dipicu gempa M {{ fmtMag(trigger.magnitude) }}, {{ formatDistance(trigger.distance_m) }} dari lokasi, {{ relativeTime(trigger.datetime, app.now) }}</p>
        <p v-if="sig" class="status__trig tnum">Perkiraan guncangan: SIG {{ sig.scale }} · {{ sig.name }} (MMI ≈ {{ res.trigger.assessment.mmi }})</p>
        <ul class="status__acts"><li v-for="a in status.actions" :key="a">{{ a }}</li><li v-if="tsunamiAdvice">{{ tsunamiAdvice }}</li></ul>
        <p class="status__disc">{{ res.verdict?.disclaimer ?? catalog.disclaimer }}</p>
      </section>

      <section class="panel card" aria-label="Tempat tersimpan">
        <h2 class="panel-title">Tempat tersimpan</h2>
        <p class="h-sub">Rumah, kampus, kantor. Semua tempat tersimpan dipantau otomatis oleh panel Pantau di bawah.</p>
        <ul v-if="watcher.places.length" class="places">
          <li v-for="p in watcher.places" :key="p.id">
            <button type="button" class="places__go" :class="{ on: loc && Math.abs(loc.lat - p.lat) < 0.0002 && Math.abs(loc.lon - p.lon) < 0.0002 }" @click="useSaved(p)">{{ p.name }}</button>
            <button type="button" class="places__x" :aria-label="`Hapus ${p.name}`" @click="removePlace(p.id)">✕</button>
          </li>
        </ul>
        <p v-else class="muted small">Belum ada tempat tersimpan.</p>
        <div class="save">
          <label class="field">Nama tempat<input v-model="save.name" maxlength="28" :placeholder="loc ? loc.label : 'Pilih lokasi dulu'" :disabled="!loc" @keydown.enter="savePlace" /></label>
          <button ref="saveButton" class="btn btn--sm" type="button" :disabled="!loc || watcher.places.length >= MAX_SAVED" @click="savePlace">Simpan lokasi ini</button>
        </div>
        <p v-if="save.err" class="err" role="alert">{{ save.err }}</p>
        <p v-else-if="save.msg" class="muted small" role="status">{{ save.msg }}</p>
        <p v-else-if="watcher.places.length >= MAX_SAVED" class="muted small">Penuh ({{ MAX_SAVED }} tempat). Hapus salah satu untuk menambah.</p>
      </section>

      <PushPanel @prepare-place="preparePlace" />

      <details class="panel card matrix">
        <summary>Bagaimana status dihitung?</summary>
        <p class="muted small">Status memakai gempa dalam 24 jam terakhir; tingkat tertinggi menentukan status. Server memperkirakan percepatan tanah (PGA) di lokasimu dari magnitudo, kedalaman, dan jarak (Fukushima &amp; Tanaka 1990), lalu mengelompokkannya ke skala SIG-BMKG. Gempa di bawah M 5,0 di luar rentang model sehingga tidak dinilai. Nama tingkat adalah kebijakan aplikasi, bukan klasifikasi resmi BMKG.</p>
        <div v-if="catalog.sigScale.length" class="mx" role="table" aria-label="Skala SIG-BMKG dan tingkat peringatan">
          <div class="mx__r mx__h" role="row"><span role="columnheader">Skala SIG</span><span role="columnheader">MMI</span><span role="columnheader">PGA</span><span role="columnheader">Tingkat</span></div>
          <div v-for="s in catalog.sigScale" :key="s.scale" class="mx__r" role="row">
            <span role="rowheader">{{ s.scale }} · {{ s.name }}</span>
            <span role="cell" class="mx__n">{{ s.mmi }}</span>
            <span role="cell" class="mx__n tnum">≥ {{ s.pga_gal_min }} gal</span>
            <span role="cell" :style="levelStyle(levelOfSig(s.scale))">{{ levelOfSig(s.scale).label }}</span>
          </div>
        </div>
        <p v-else class="muted small">Tabel muncul setelah data dimuat.</p>
      </details>
    </div>

    <div class="lk__right">
      <div class="panel lk__map">
        <QuakeMap :quakes="res.items" :selected="app.selected" :user="user" :radius-km="radius" :fit-key="res.version" fit-mode="radius" :legend="false" @select="selectQuake" />
        <div v-if="!loc" class="lk__hint panel"><strong>Pilih lokasi untuk memulai</strong><span>Gunakan GPS, pilih kota, atau isi koordinat.</span></div>
        <div v-if="res.loading" class="loadbar" aria-hidden="true"></div>
      </div>

      <section v-if="loc" class="panel card" aria-label="Gempa di sekitar">
        <header class="head">
          <h2 class="panel-title">Gempa dalam {{ radius }} km</h2>
          <span class="muted small tnum" role="status">{{ res.loading ? 'Memuat…' : `${rows.length} gempa, terdekat di atas` }}</span>
        </header>
        <div v-if="res.error" class="banner" role="alert"><span>{{ res.error }}</span><button class="btn btn--sm" type="button" @click="search">Coba lagi</button></div>
        <div v-else-if="!res.loading && !rows.length" class="empty"><strong>Tidak ada gempa di sekitarmu</strong><span>Tidak ada gempa M {{ minMag ?? 0 }}+ dalam {{ radius }} km pada rentang ini. Coba perbesar radius atau rentang waktu.</span></div>
        <ul v-else class="list">
          <li v-for="r in rows" :key="r.event_id">
            <button type="button" class="row" :class="{ sel: app.selected?.event_id === r.event_id }" @click="selectQuake(r)">
              <span class="mag" :style="{ background: magStep(r.magnitude).color, color: magStep(r.magnitude).text, '--glow': magStep(r.magnitude).color }">{{ fmtMag(r.magnitude) }}</span>
              <span class="row__b"><span class="row__r">{{ r.region || 'Wilayah tidak tercatat' }}</span><span class="muted small tnum">{{ formatDistance(r.distance_m) }} · {{ Math.round(r.depth_km) }} km dalam · {{ relativeTime(r.datetime, app.now) }}</span></span>
              <span v-if="r.evaluated" class="pill" :style="levelStyle(r.assessment.level)" :title="r.recent ? 'Dihitung untuk status saat ini' : 'Lebih dari 24 jam lalu: hanya riwayat'">{{ r.assessment.level.label }}</span>
              <span v-else class="pill pill--na" :title="r.assessment.reason">Tidak dinilai</span>
            </button>
          </li>
        </ul>
        <p v-if="res.truncated" class="muted small">Menampilkan 100 gempa terdekat. Naikkan magnitudo minimum untuk mempersempit.</p>
      </section>
    </div>

    <WatchPanel class="lk__wide" />
  </div>
</template>

<style scoped>
.lk { margin-top: 20px; display: grid; grid-template-columns: 410px minmax(0, 1fr); gap: 22px; align-items: start; }
.lk__wide { grid-column: 1 / -1; }
.lk__left, .lk__right { display: grid; gap: 22px; min-width: 0; }
.card { padding: 20px 22px; display: grid; gap: 12px; }
.small { font-size: 0.8rem; }
.err { color: var(--brand); font-weight: 700; font-size: 0.84rem; }
[data-theme='dark'] .err { color: #ff6b88; }
hr { border: 0; border-top: 2px dashed var(--line); margin: 2px 0; width: 100%; }
.where { display: flex; align-items: center; gap: 8px; font-size: 0.72rem; font-weight: 700; letter-spacing: 0.03em; padding: 7px 12px; border-radius: 999px; background: var(--surface-2); }
.where i { width: 9px; height: 9px; border-radius: 50%; background: #0a5cff; }
.coords { display: grid; grid-template-columns: 1fr 1fr auto; gap: 8px; align-items: end; }
.two { display: flex; flex-wrap: wrap; gap: 12px 16px; align-items: end; }
.field input[type='range'] { padding: 0; min-height: 28px; accent-color: var(--ink); border: 0; background: transparent; }
.field b { color: var(--ink); }
.places { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 8px; }
.places li { display: inline-flex; border-radius: 999px; overflow: hidden; border: 1px solid var(--line); background: var(--surface); box-shadow: var(--shadow-sm); }
.places button { border: 0; background: transparent; font-weight: 750; font-size: 0.82rem; padding: 5px 10px; }
.places__go:hover, .places__x:hover { background: var(--surface-2); }
.places__go.on { background: var(--signal); color: #000; }
.places__x { border-left: 1px solid var(--line) !important; padding: 5px 8px !important; color: var(--ink-3); }
.save { display: grid; grid-template-columns: 1fr auto; gap: 8px; align-items: end; }

.status { border-radius: 28px; padding: 22px 24px 20px; display: grid; gap: 8px; box-shadow: 0 24px 44px -24px rgba(0,0,0,.45); transition: background 0.4s ease, color 0.4s ease; animation: pop 0.25s ease; }
@keyframes pop { from { transform: translateY(5px); opacity: 0.4; } }
.status__lab { font-family: var(--font-mono); font-size: 0.72rem; font-weight: 700; letter-spacing: 0.06em; opacity: 0.85; }
.status__lv { font-size: clamp(3.4rem, 8vw, 5.4rem); line-height: 0.88; }
.status__hd { font-weight: 800; font-size: 1.05rem; }
.status__trig { font-size: 0.82rem; font-weight: 700; background: rgba(0, 0, 0, 0.14); padding: 6px 12px; border-radius: 999px; justify-self: start; }
.status__acts { margin: 6px 0 2px; padding-left: 1.1rem; display: grid; gap: 4px; font-weight: 600; font-size: 0.92rem; }
.status__disc { font-size: 0.74rem; opacity: 0.85; margin-top: 4px; }

.matrix summary { cursor: pointer; font-family: var(--font-display); font-weight: 800; font-variation-settings: 'wdth' 74; font-size: 1.05rem; }
.mx { display: grid; gap: 4px; font-size: 0.72rem; font-weight: 800; overflow-x: auto; }
.mx__r { display: grid; grid-template-columns: minmax(120px, 1.7fr) minmax(54px, 0.7fr) minmax(78px, 1fr) minmax(64px, 1fr); gap: 4px; align-items: stretch; }
.mx__n { background: var(--surface-2); color: var(--ink-2); font-family: var(--font-mono); font-weight: 700; }
.mx__r span { padding: 8px 6px; border-radius: 10px; text-align: center; }
.mx__h span { border-color: transparent; color: var(--ink-3); padding: 2px 6px; font-family: var(--font-mono); font-size: 0.64rem; text-transform: none; }
.mx__r span[role='rowheader'] { border-color: transparent; color: var(--ink-2); text-align: left; font-family: var(--font-mono); }

.lk__map { position: relative; height: 420px; overflow: hidden; }
.lk__hint { position: absolute; z-index: 800; left: 50%; top: 50%; transform: translate(-50%, -50%); padding: 16px 22px; display: grid; gap: 4px; text-align: center; font-size: 0.88rem; }
.lk__hint strong { font-family: var(--font-display); font-weight: 800; font-variation-settings: 'wdth' 74; font-size: 1.1rem; }
.loadbar { position: absolute; left: 0; right: 0; top: 0; height: 6px; z-index: 900; background: var(--ramp); background-size: 50% 100%; animation: slide 1.1s linear infinite; }
@keyframes slide { from { background-position: -100% 0; } to { background-position: 200% 0; } }
.head { display: flex; justify-content: space-between; gap: 10px; align-items: baseline; flex-wrap: wrap; }
.list { list-style: none; margin: 0; padding: 0; display: grid; gap: 4px; max-height: 460px; overflow-y: auto; scrollbar-width: thin; scrollbar-color: var(--ink) transparent; }
.row { display: flex; align-items: center; gap: 12px; width: 100%; text-align: left; padding: 8px 10px; border: 0; border-radius: 16px; background: transparent; transition: background 0.1s ease; }
.row:hover { background: var(--surface-2); }
.row.sel { background: color-mix(in srgb, var(--signal) 88%, transparent); color: #000; }
.row.sel .muted { color: #222; }
.row__b { display: grid; min-width: 0; flex: 1; }
.row__r { font-weight: 750; font-size: 0.9rem; line-height: 1.25; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.pill { flex: none; padding: 3px 11px; border-radius: 999px; font-size: 0.72rem; font-weight: 800; }
.pill--na { background: var(--surface-2); color: var(--ink-3); border: 1px dashed var(--line); }
@media (max-width: 980px) { .lk { grid-template-columns: 1fr; } .lk__map { height: 340px; } }
</style>
