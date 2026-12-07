<script setup>
import { computed } from 'vue'
import CountUp from './CountUp.vue'
import HBars from './HBars.vue'
import CalendarHeat from './CalendarHeat.vue'
import TrendChart from './TrendChart.vue'
import { ref } from 'vue'
import { analytics, app, areaLabel, filters, items, list, loadAnalytics, resolveWindow, selectQuake, setBucketMode } from '../store.js'
import { DAY_MS, DEPTH_STEPS, depthStep, fmtMag, formatNumber, formatWIB, magColor, magStep, relativeTime } from '../lib/format.js'

const showAvg = ref(false)
const s = computed(() => analytics.summary)
const topQuakes = computed(() => [...items.value].sort((a, b) => b.magnitude - a.magnitude || new Date(b.datetime) - new Date(a.datetime)).slice(0, 5))
const islandMax = computed(() => Math.max(1, ...analytics.islands.map((r) => r.count)))
const islandOn = (id) => filters.area === `bbox:${id}`
function openQuake(q) { selectQuake(q); location.hash = '#/peta' }
function pickIsland(id) { filters.area = islandOn(id) ? 'all' : `bbox:${id}` }
const span = computed(() => { const w = resolveWindow(new Date(app.now)); return w.error ? 0 : w.to - w.from })
const dayOk = computed(() => span.value <= 366 * DAY_MS)

const depthRows = computed(() => DEPTH_STEPS.map((d) => ({ name: d.name, range: d.range, color: d.color, count: 0 })).map((r, i, rows) => {
  rows[i].count = items.value.filter((q) => depthStep(q.depth_km).name === r.name).length
  return r
}))
const avgDepth = computed(() => (items.value.length ? items.value.reduce((a, q) => a + q.depth_km, 0) / items.value.length : null))
</script>

<template>
  <div class="av">
    <div v-if="analytics.error" class="banner" role="alert">
      <span>{{ analytics.error }}</span>
      <button class="btn btn--sm" type="button" @click="loadAnalytics()">Coba lagi</button>
    </div>
    <p v-if="analytics.notice" class="muted note">{{ analytics.notice }}</p>

    <section class="tiles" aria-label="Ringkasan" :aria-busy="analytics.loading">
      <template v-if="!s">
        <div v-for="n in 4" :key="n" class="tile panel"><div class="skeleton" style="height: 54px"></div></div>
      </template>
      <template v-else>
        <article class="tile panel">
          <p class="tile__v"><CountUp :value="s.count" /></p>
          <p class="tile__l">kejadian tercatat</p>
          <i class="tile__bar" style="background: #25c2b0"></i>
        </article>
        <article class="tile panel">
          <p class="tile__v"><CountUp :value="s.average_magnitude ?? 0" :decimals="2" /></p>
          <p class="tile__l">rata-rata magnitudo</p>
          <i class="tile__bar" :style="{ background: magColor(s.average_magnitude ?? 0) }"></i>
        </article>
        <article class="tile panel">
          <p class="tile__v"><CountUp :value="s.max_magnitude ?? 0" :decimals="1" /></p>
          <p class="tile__l">magnitudo tertinggi<template v-if="s.max_magnitude != null"> ({{ magStep(s.max_magnitude).name.toLowerCase() }})</template></p>
          <i class="tile__bar" :style="{ background: magColor(s.max_magnitude ?? 0) }"></i>
        </article>
        <article class="tile panel">
          <p class="tile__v tile__v--sm">{{ s.latest_event_at ? relativeTime(s.latest_event_at, app.now) : '-' }}</p>
          <p class="tile__l">{{ s.latest_event_at ? formatWIB(s.latest_event_at) : 'belum ada gempa' }}</p>
          <i class="tile__bar" style="background: #e0103a"></i>
        </article>
      </template>
    </section>

    <section class="panel card" aria-label="Tren frekuensi">
      <header class="card__head">
        <div>
          <h2 class="panel-title">Gempa per {{ analytics.bucket === 'day' ? 'hari' : 'bulan' }}</h2>
          <p class="muted sub">{{ areaLabel() }} · tinggi batang = jumlah, warna = magnitudo tertinggi periode itu</p>
        </div>
        <div class="seg" role="group" aria-label="Opsi grafik"><button type="button" :aria-pressed="showAvg" @click="showAvg = !showAvg">Rata-rata M</button></div>
        <div class="seg" role="group" aria-label="Satuan waktu">
          <button type="button" :aria-pressed="analytics.bucketMode === 'auto'" @click="setBucketMode('auto')">Otomatis</button>
          <button type="button" :aria-pressed="analytics.bucketMode === 'day'" :disabled="!dayOk" :title="dayOk ? '' : 'Harian hanya untuk rentang sampai 366 hari'" @click="setBucketMode('day')">Harian</button>
          <button type="button" :aria-pressed="analytics.bucketMode === 'month'" @click="setBucketMode('month')">Bulanan</button>
        </div>
      </header>
      <div v-if="!analytics.trend" class="skeleton" style="height: 300px"></div>
      <TrendChart v-else :data="analytics.trend" :show-avg="showAvg" :bucket="analytics.bucket" :version="analytics.version" :class="{ dim: analytics.loading }" />
    </section>

    <section class="panel card" aria-label="Kalender gempa">
      <header class="card__head">
        <div>
          <h2 class="panel-title">Kalender gempa</h2>
          <p class="muted sub">365 hari terakhir, ikut filter magnitudo dan wilayah. Arahkan atau ketuk kotak untuk detail harian.</p>
        </div>
        <span v-if="analytics.dailyLoading" class="chip">menghitung…</span>
      </header>
      <div v-if="!analytics.daily.length" class="skeleton" style="height: 150px"></div>
      <CalendarHeat v-else :data="analytics.daily" />
    </section>

    <section class="panel card" aria-label="Perbandingan pulau">
      <header class="card__head">
        <div>
          <h2 class="panel-title">Perbandingan pulau</h2>
          <p class="muted sub">Jumlah dan rata-rata magnitudo per pulau pada rentang terpilih (kotak area perkiraan). Klik baris untuk memfilter.</p>
        </div>
        <span v-if="analytics.islandsLoading" class="chip">menghitung…</span>
      </header>
      <div v-if="!analytics.islands.length" class="skeleton" style="height: 180px"></div>
      <ul v-else class="isl">
        <li v-for="r in analytics.islands" :key="r.id">
          <button type="button" class="isl__row" :class="{ on: islandOn(r.id) }" :aria-pressed="islandOn(r.id)" @click="pickIsland(r.id)">
            <span class="isl__n">{{ r.name }}</span>
            <span class="isl__track"><span class="isl__fill" :style="{ width: `${(r.count / islandMax) * 100}%`, background: magColor(r.max ?? 0) }"></span></span>
            <span class="isl__v tnum"><b>{{ formatNumber(r.count) }}</b></span>
            <span class="isl__m mono tnum">rata-rata M {{ r.avg != null ? r.avg.toFixed(2).replace('.', ',') : '-' }} · maks {{ r.max != null ? fmtMag(r.max) : '-' }}</span>
          </button>
        </li>
      </ul>
    </section>

    <div class="two">
      <section class="panel card" aria-label="Sebaran magnitudo">
        <h2 class="panel-title">Sebaran magnitudo</h2>
        <p class="muted sub">Hitungan eksak dari seluruh rentang terpilih</p>
        <div v-if="!analytics.magBins.length" class="skeleton" style="height: 200px"></div>
        <HBars v-else :rows="analytics.magBins" />
      </section>
      <section class="panel card" aria-label="Sebaran kedalaman">
        <h2 class="panel-title">Sebaran kedalaman</h2>
        <p class="muted sub">
          Dari {{ items.length }} gempa terbaru yang dimuat<template v-if="list.nextCursor"> (bukan seluruh data)</template><template v-if="avgDepth != null">, rata-rata {{ Math.round(avgDepth) }} km</template>
        </p>
        <div v-if="list.loading && !items.length" class="skeleton" style="height: 120px"></div>
        <p v-else-if="!items.length" class="muted">Belum ada data untuk dihitung.</p>
        <HBars v-else :rows="depthRows" />
      </section>
    </div>

    <section class="panel card" aria-label="Gempa terkuat">
      <h2 class="panel-title">Gempa terkuat</h2>
      <p class="muted sub">Dari {{ items.length }} gempa yang dimuat<template v-if="list.nextCursor"> (bukan seluruh data)</template>. Klik untuk melihatnya di peta.</p>
      <p v-if="!topQuakes.length" class="muted">Belum ada data.</p>
      <ol v-else class="top5">
        <li v-for="q in topQuakes" :key="q.event_id">
          <button type="button" @click="openQuake(q)">
            <span class="mag" :style="{ background: magStep(q.magnitude).color, color: magStep(q.magnitude).text, '--glow': magStep(q.magnitude).color }">{{ fmtMag(q.magnitude) }}</span>
            <span class="top5__b"><b>{{ q.region || 'Wilayah tidak tercatat' }}</b><small class="mono">{{ formatWIB(q.datetime) }} · {{ Math.round(q.depth_km) }} km</small></span>
          </button>
        </li>
      </ol>
    </section>

    <p class="muted fine">Angka menghitung baris data di database, bukan kejadian geologis unik. Waktu dan pengelompokan harian/bulanan memakai WIB.</p>
  </div>
</template>

<style scoped>
.av { margin-top: 20px; display: grid; gap: 20px; }
.note { font-size: 0.84rem; }
.tiles { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px; }
.tile { position: relative; padding: 18px 20px 30px; overflow: hidden; display: grid; gap: 2px; }
.tile__v { font-family: var(--font-display); font-weight: 900; font-variation-settings: 'wdth' 66; font-size: clamp(2.4rem, 4.4vw, 3.8rem); line-height: 0.95; letter-spacing: -0.01em; }
.tile__v--sm { font-size: clamp(1.5rem, 2.4vw, 2.1rem); padding-top: 10px; padding-bottom: 4px; }
.tile__l { font-family: var(--font-mono); font-size: 0.7rem; font-weight: 700; letter-spacing: 0.05em; color: var(--ink-2); }
.tile__bar { position: absolute; left: 18px; right: 18px; bottom: 12px; height: 6px; border-radius: 6px; transition: background 0.4s ease; }
.card { padding: 20px 22px 22px; display: grid; gap: 12px; align-content: start; }
.card__head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 10px; align-items: flex-start; }
.card__head > .seg { margin-left: auto; }
.card__head > .seg + .seg { margin-left: 0; }
.sub { font-size: 0.82rem; color: var(--ink-3); margin-top: -4px; }
.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 20px; }
.fine { font-size: 0.78rem; }
.dim { opacity: 0.55; transition: opacity 0.2s ease; }

.isl { list-style: none; margin: 0; padding: 0; display: grid; }
.isl__row { display: grid; grid-template-columns: 170px 1fr 60px; grid-template-areas: 'n t v' '. m m'; gap: 2px 14px; align-items: center; width: 100%; text-align: left; padding: 9px 8px; border: 0; border-bottom: 1px solid var(--line); background: transparent; border-radius: 14px; transition: background .15s ease; }
.isl__row:hover { background: var(--surface-2); }
.isl__row.on { background: color-mix(in srgb, var(--signal) 85%, transparent); color: #000; border-radius: 14px; }
.isl__row.on .isl__m { color: #222; }
.isl__n { grid-area: n; font-weight: 800; letter-spacing: 0.03em; font-size: 0.82rem; }
.isl__track { grid-area: t; height: 18px; border-radius: 999px; background: var(--surface-2); overflow: hidden; }
.isl__fill { display: block; height: 100%; border-radius: 999px; transition: width 0.7s cubic-bezier(0.2, 0.8, 0.2, 1); }
.isl__v { grid-area: v; text-align: right; font-size: 0.95rem; }
.isl__m { grid-area: m; font-size: 0.68rem; color: var(--ink-3); font-weight: 600; }

.top5 { list-style: none; margin: 0; padding: 0; display: grid; }
.top5 button { display: flex; align-items: center; gap: 14px; width: 100%; text-align: left; padding: 8px 8px; border: 0; border-bottom: 1px solid var(--line); border-radius: 14px; background: transparent; }
.top5 button:hover { background: var(--surface-2); }
.top5__b { display: grid; min-width: 0; line-height: 1.25; }
.top5__b b { font-weight: 750; }
.top5__b small { font-size: 0.68rem; color: var(--ink-3); }
@media (max-width: 900px) { .tiles { grid-template-columns: repeat(2, minmax(0, 1fr)); } .two { grid-template-columns: 1fr; } .isl__row { grid-template-columns: 110px 1fr 52px; } }
</style>
