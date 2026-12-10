<script setup>
import { computed, ref } from 'vue'
import QuakeMap from './QuakeMap.vue'
import QuakeFeed from './QuakeFeed.vue'
import QuakeDetail from './QuakeDetail.vue'
import { app, areaLabel, demoQuake, filters, items, list, loadList, selectQuake } from '../store.js'
import { formatNumber } from '../lib/format.js'

const mode = ref('dots')
const colorBy = ref('magnitude')
const bounds = ref(false)
const cluster = ref(true)
const fitMode = computed(() => (filters.area === 'all' ? 'default' : 'data'))
const activeBbox = computed(() => (filters.area.startsWith('bbox:') ? filters.area.slice(5) : ''))

function pickArea(id) { filters.area = filters.area === `bbox:${id}` ? 'all' : `bbox:${id}` }

// Unduh data yang sedang tampil sebagai CSV (BOM supaya Excel membaca UTF-8 dengan benar).
function exportCsv() {
  const esc = (v) => `"${String(v ?? '').replace(/"/g, '""')}"`
  const rows = [['event_id', 'datetime_utc', 'magnitude', 'depth_km', 'latitude', 'longitude', 'region', 'source_note']]
  for (const q of items.value) rows.push([q.event_id, q.datetime, q.magnitude, q.depth_km, q.location.coordinates[1], q.location.coordinates[0], q.region, q.source_note])
  const blob = new Blob(['\ufeff' + rows.map((r) => r.map(esc).join(',')).join('\r\n')], { type: 'text/csv;charset=utf-8' })
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = `awasgempa-${new Date().toISOString().slice(0, 10)}.csv`
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 2000)
}
</script>

<template>
  <div class="mv">
    <div class="mv__bar">
      <div class="mv__tools">
        <div class="seg" role="group" aria-label="Gaya peta">
          <button type="button" :aria-pressed="mode === 'dots'" @click="mode = 'dots'">Titik</button>
          <button type="button" :aria-pressed="mode === 'heat'" @click="mode = 'heat'">Heatmap</button>
        </div>
        <div class="seg" role="group" aria-label="Warna titik">
          <button type="button" :aria-pressed="colorBy === 'magnitude'" :disabled="mode === 'heat'" @click="colorBy = 'magnitude'">Magnitudo</button>
          <button type="button" :aria-pressed="colorBy === 'depth'" :disabled="mode === 'heat'" @click="colorBy = 'depth'">Kedalaman</button>
        </div>
        <button class="btn btn--sm" type="button" :aria-pressed="bounds" :class="{ 'btn--on': bounds }" @click="bounds = !bounds">Batas pulau {{ bounds ? 'ON' : 'OFF' }}</button>
        <button class="btn btn--sm" type="button" :aria-pressed="cluster" :class="{ 'btn--on': cluster }" :disabled="mode === 'heat'" title="Kelompokkan titik yang berdekatan; warna ikut gempa terkuat di dalamnya" @click="cluster = !cluster">Kelompokkan {{ cluster ? 'ON' : 'OFF' }}</button>
      </div>
      <p class="mv__count mono tnum" role="status">
        <template v-if="list.loading">memuat gempa…</template>
        <template v-else-if="!list.error">
          <b>{{ formatNumber(items.length) }}</b> gempa · {{ areaLabel() }}<template v-if="list.nextCursor"> · masih ada yang lebih lama</template>
        </template>
      </p>
      <button v-if="list.nextCursor && !list.loading" class="btn btn--sm" type="button" :disabled="list.loadingMore" @click="loadList({ more: true })">{{ list.loadingMore ? 'Memuat…' : 'Muat 200 lagi' }}</button>
      <button class="btn btn--sm" type="button" title="Gempa tiruan untuk uji coba animasi" @click="demoQuake">Demo gempa baru</button>
      <button class="btn btn--sm" type="button" :disabled="!items.length" @click="exportCsv">Unduh CSV</button>
    </div>

    <p v-if="list.clamped" class="mv__note muted">Rentang lebih dari 365 hari: peta menampilkan 365 hari terakhir. Gunakan halaman Analitik untuk rentang panjang.</p>
    <div v-if="list.error" class="banner" role="alert">
      <span>{{ list.error }}</span>
      <button class="btn btn--sm" type="button" @click="loadList()">Coba lagi</button>
    </div>

    <div class="mv__stage panel">
      <div class="mv__map">
        <QuakeMap :quakes="items" :mode="mode" :cluster="cluster" :color-by="colorBy" :selected="app.selected" :fit-key="list.version" :fit-mode="fitMode" :boundaries="bounds" :active-bbox="activeBbox" live-fresh @select="selectQuake" @area="pickArea" />
        <div v-if="list.loading" class="loadbar" aria-hidden="true"></div>
        <div v-if="!list.loading && !list.error && !items.length" class="mv__empty panel">
          <strong class="disp">Tidak ada gempa</strong>
          <span>Perluas rentang tanggal, turunkan magnitudo minimum, atau pilih Seluruh Indonesia.</span>
        </div>
      </div>
      <aside class="mv__side">
        <QuakeDetail />
        <QuakeFeed :quakes="items" :loading="list.loading" @select="selectQuake" />
      </aside>
    </div>
  </div>
</template>

<style scoped>
.mv { margin-top: 18px; display: grid; gap: 12px; }
.mv__bar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 12px; }
.mv__tools { display: flex; flex-wrap: wrap; gap: 8px; }
.mv__count { margin-right: auto; font-size: 0.76rem; font-weight: 600; color: var(--ink-2); letter-spacing: 0.02em; }
.mv__count b { color: var(--ink); font-size: 0.95rem; }
.mv__note { font-size: 0.82rem; }
.btn--on { background: var(--signal); color: #000; border-color: #000; }
.mv__stage { position: relative; height: clamp(640px, 82vh, 880px); overflow: hidden; border-radius: 30px; animation: none; }
.mv__map { position: absolute; inset: 0; }
.mv__side { position: absolute; z-index: 600; top: 14px; right: 14px; bottom: 14px; width: min(390px, calc(100% - 28px)); display: flex; flex-direction: column; gap: 12px; min-height: 0; pointer-events: none; }
.mv__side > :deep(*) { pointer-events: auto; }
/* panel kaca di atas peta */
.mv__side :deep(.panel) { background: color-mix(in srgb, var(--surface) 80%, transparent); backdrop-filter: blur(20px) saturate(1.5); -webkit-backdrop-filter: blur(20px) saturate(1.5); border-color: color-mix(in srgb, var(--surface) 60%, transparent); box-shadow: 0 24px 50px -24px rgba(20, 10, 70, 0.55); animation: rise .45s cubic-bezier(.2,.8,.2,1) both; }
.loadbar { position: absolute; left: 0; right: 0; top: 0; height: 5px; z-index: 900; background: var(--ramp); background-size: 50% 100%; animation: slide 1.1s linear infinite; }
@keyframes slide { from { background-position: -100% 0; } to { background-position: 200% 0; } }
.mv__empty { position: absolute; z-index: 800; left: 50%; top: 50%; transform: translate(-50%, -50%); display: grid; gap: 4px; padding: 18px 22px; max-width: 320px; text-align: center; font-size: 0.88rem; }
.mv__empty strong { font-size: 1.6rem; }
@media (max-width: 980px) {
  .mv__stage { height: auto; overflow: visible; border-radius: 0; box-shadow: none; border: 0; background: none; display: grid; gap: 14px; }
  .mv__map { position: relative; inset: auto; height: 62vh; min-height: 380px; border-radius: 26px; overflow: hidden; box-shadow: var(--shadow); }
  .mv__side { position: static; width: auto; height: 640px; pointer-events: auto; }
}
</style>
