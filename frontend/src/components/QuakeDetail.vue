<script setup>
import { ref } from 'vue'
import { app, clearSelected, quakeLink } from '../store.js'
import { depthStep, fmtMag, formatCoord, formatUTC, formatWIB, magStep, relativeTime } from '../lib/format.js'

const copied = ref(false)
const linked = ref(false)
async function copyLink(q) {
  try { await navigator.clipboard.writeText(quakeLink(q)); linked.value = true; setTimeout(() => (linked.value = false), 1600) } catch { /* clipboard tidak tersedia */ }
}
async function copy(q) {
  const [lon, lat] = q.location.coordinates
  try { await navigator.clipboard.writeText(`${lat}, ${lon}`); copied.value = true; setTimeout(() => (copied.value = false), 1600) } catch { /* clipboard tidak tersedia */ }
}
const osm = (q) => `https://www.openstreetmap.org/?mlat=${q.location.coordinates[1]}&mlon=${q.location.coordinates[0]}#map=8/${q.location.coordinates[1]}/${q.location.coordinates[0]}`
</script>

<template>
  <article v-if="app.selected" class="detail panel" aria-live="polite">
    <header class="detail__head">
      <span class="mag" :style="{ background: magStep(app.selected.magnitude).color, color: magStep(app.selected.magnitude).text }">{{ fmtMag(app.selected.magnitude) }}</span>
      <div class="detail__title">
        <h3>{{ app.selected.region || 'Wilayah tidak tercatat' }}</h3>
        <p class="muted">Magnitudo {{ magStep(app.selected.magnitude).name.toLowerCase() }} · {{ relativeTime(app.selected.datetime, app.now) }}</p>
      </div>
      <button class="btn btn--quiet btn--sm detail__x" type="button" aria-label="Tutup detail" @click="clearSelected">✕</button>
    </header>
    <dl class="detail__grid tnum">
      <div><dt>Waktu</dt><dd>{{ formatWIB(app.selected.datetime) }}</dd><dd class="muted">{{ formatUTC(app.selected.datetime) }}</dd></div>
      <div><dt>Kedalaman</dt><dd>{{ app.selected.depth_km }} km</dd><dd class="muted">{{ depthStep(app.selected.depth_km).name }}</dd></div>
      <div><dt>Koordinat</dt><dd>{{ formatCoord(app.selected.location.coordinates[1], app.selected.location.coordinates[0]) }}</dd></div>
      <div v-if="app.selected.source_note"><dt>Catatan sumber</dt><dd>{{ app.selected.source_note }}</dd></div>
    </dl>
    <div class="detail__act">
      <button class="btn btn--sm" type="button" @click="copy(app.selected)">{{ copied ? 'Tersalin' : 'Salin koordinat' }}</button>
      <button class="btn btn--sm" type="button" @click="copyLink(app.selected)">{{ linked ? 'Tautan tersalin' : 'Salin tautan' }}</button>
      <a class="btn btn--sm" :href="osm(app.selected)" target="_blank" rel="noopener">OpenStreetMap ↗</a>
    </div>
  </article>
</template>

<style scoped>
.detail { padding: 14px 16px; display: grid; gap: 12px; animation: pop 0.22s ease-out; border-top: 0; background-image: linear-gradient(var(--surface), var(--surface)), var(--ramp); background-origin: border-box; background-clip: padding-box, border-box; border-top: 5px solid transparent; }
@keyframes pop { from { transform: translateY(6px); opacity: 0; } }
.detail__head { display: flex; gap: 12px; align-items: flex-start; }
.detail__title { min-width: 0; flex: 1; }
.detail__title h3 { font-size: 1.1rem; line-height: 1.1; overflow-wrap: anywhere; text-transform: none; font-variation-settings: 'wdth' 82; }
.detail__title p { font-size: 0.8rem; }
.detail__x { min-height: 30px; width: 30px; padding: 0; box-shadow: none; }
.detail__grid { margin: 0; display: grid; grid-template-columns: 1fr 1fr; gap: 10px 14px; font-size: 0.86rem; }
.detail__grid dt { font-family: var(--font-mono); font-size: 0.64rem; font-weight: 700; letter-spacing: 0.06em; color: var(--ink-3); }
.detail__grid dd { margin: 0; font-weight: 650; }
.detail__grid dd.muted { font-weight: 500; font-size: 0.78rem; }
.detail__act { display: flex; flex-wrap: wrap; gap: 8px; }
.detail__act a { text-decoration: none; color: inherit; }
</style>
