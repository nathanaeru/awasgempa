<script setup>
// Peta Leaflet generik: dipakai di halaman Peta dan di mini-peta "Lokasiku".
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import L from 'leaflet'
import 'leaflet/dist/leaflet.css'
import 'leaflet.markercluster/dist/MarkerCluster.css'
import { app } from '../store.js'
import { ISLAND_BBOX } from '../lib/regions.js'
import { DEPTH_STEPS, MAG_STEPS, depthColor, depthStep, fmtMag, magColor, magRadius, relativeTime } from '../lib/format.js'

const props = defineProps({
  quakes: { type: Array, default: () => [] },
  mode: { type: String, default: 'dots' }, // 'dots' | 'heat'
  cluster: { type: Boolean, default: false }, // kelompokkan titik berdekatan (hanya mode 'dots')
  colorBy: { type: String, default: 'magnitude' }, // 'magnitude' | 'depth'
  selected: { type: Object, default: null },
  user: { type: Object, default: null }, // {lat, lon}
  radiusKm: { type: Number, default: 0 },
  fitKey: { type: Number, default: 0 }, // naik = sesuaikan zoom ke data/radius
  fitMode: { type: String, default: 'default' }, // 'default' | 'data' | 'radius'
  legend: { type: Boolean, default: true },
  boundaries: { type: Boolean, default: false }, // kotak batas pulau (perkiraan) + tombol filter
  activeBbox: { type: String, default: '' },
  liveFresh: { type: Boolean, default: false }, // animasi gempa baru + terbang ke lokasinya
})
const emit = defineEmits(['select', 'area'])

const el = ref(null)
const map = shallowRef(null)
let tiles, dots, rings, extra, heat, bounds, fresh, canvasRenderer, ro
const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
const INDONESIA = { center: [-2.6, 118], zoom: 5 }

// Tile OpenStreetMap (gratis, tanpa API key). Tema gelap dibuat dengan filter CSS pada tile.
const TILE = 'https://tile.openstreetmap.org/{z}/{x}/{y}.png'

const colorOf = (q) => (props.colorBy === 'depth' ? depthColor(q.depth_km) : magColor(q.magnitude))
const latlng = (q) => [q.location.coordinates[1], q.location.coordinates[0]]
const CLUSTER_OFF_ZOOM = 9 // di zoom ini titik selalu tampil satuan

// Teks hitam atau putih, mana yang lebih terbaca di atas warna latar hex (#RRGGBB).
const textOn = (hex) => { const n = parseInt(hex.slice(1), 16); return 0.299 * (n >> 16) + 0.587 * ((n >> 8) & 255) + 0.114 * (n & 255) > 150 ? '#000' : '#fff' }

// Kelompok: warna mengikuti gempa terkuat di dalamnya, ukuran mengikuti jumlah gempa.
function clusterIcon(c) {
  const qs = c.getAllChildMarkers().map((m) => m.options.quake)
  const top = qs.reduce((a, b) => (b.magnitude > a.magnitude ? b : a))
  const n = qs.length
  const size = n < 10 ? 38 : n < 100 ? 46 : 56
  return L.divIcon({
    className: 'qc', iconSize: [size, size],
    html: `<div style="--c:${colorOf(top)};--t:${textOn(colorOf(top))}"><b>${n}</b><small>M${fmtMag(top.magnitude)}</small></div>`,
  })
}

// Plugin membaca global L, sedangkan build ESM Leaflet tidak mengisinya (sama seperti leaflet.heat di atas).
let clusterLib
const loadCluster = () => (clusterLib ??= (window.L = L, import('leaflet.markercluster')))

let dotsToken = 0
async function makeDots() {
  const token = ++dotsToken
  const wantCluster = props.cluster && props.mode === 'dots'
  if (wantCluster) await loadCluster()
  if (token !== dotsToken || !map.value) return // ada permintaan yang lebih baru, atau peta sudah dibuang
  dots?.remove()
  if (wantCluster) {
    dots = L.markerClusterGroup({
      iconCreateFunction: clusterIcon, showCoverageOnHover: false, spiderfyOnMaxZoom: true, maxClusterRadius: 46,
      disableClusteringAtZoom: CLUSTER_OFF_ZOOM, chunkedLoading: true, animate: !reduce,
    })
    dots.on('clustermouseover', (e) => {
      const qs = e.layer.getAllChildMarkers().map((m) => m.options.quake)
      const top = qs.reduce((a, b) => (b.magnitude > a.magnitude ? b : a))
      e.layer.unbindTooltip().bindTooltip(`<b>${qs.length} gempa</b><br>terkuat M ${fmtMag(top.magnitude)}<br><small>klik untuk memperbesar</small>`, { direction: 'top', offset: [0, -6] }).openTooltip()
    })
  } else {
    dots = L.layerGroup()
  }
  dots.addTo(map.value)
}

function setTiles() {
  tiles?.remove()
  tiles = L.tileLayer(TILE, {
    maxZoom: 14, minZoom: 3,
    attribution: '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
  }).addTo(map.value)
  tiles.bringToBack()
}

async function drawHeat() {
  heat?.remove(); heat = null
  if (props.mode !== 'heat' || !props.quakes.length) return
  window.L = L // leaflet.heat membaca global L
  await import('leaflet.heat')
  if (props.mode !== 'heat') return
  heat = L.heatLayer(
    props.quakes.map((q) => [...latlng(q), Math.min(1, Math.max(0.08, (q.magnitude - 1) / 6))]),
    { radius: 20, blur: 18, maxZoom: 9, gradient: { 0.2: '#25C2B0', 0.45: '#F2D100', 0.7: '#FF7A00', 1: '#E0103A' } },
  ).addTo(map.value)
}

function drawQuakes() {
  if (!dots) return // kelompok titik masih dimuat; makeDots() menggambar ulang setelah siap
  dots.clearLayers(); rings.clearLayers()
  const stroke = app.theme === 'dark' ? '#0d0c14' : '#ffffff'
  const sorted = [...props.quakes].sort((a, b) => a.magnitude - b.magnitude) // yang kuat digambar paling atas
  if (props.mode === 'dots') {
    for (const q of sorted) {
      const m = L.circleMarker(latlng(q), {
        renderer: canvasRenderer, radius: magRadius(q.magnitude), weight: 1.6, color: stroke,
        fillColor: colorOf(q), fillOpacity: 0.82, quake: q,
      })
      m.bindTooltip(`<b>M ${fmtMag(q.magnitude)}</b> · ${Math.round(q.depth_km)} km<br>${q.region || '-'}<br><small>${relativeTime(q.datetime, app.now)}</small>`, { direction: 'top', offset: [0, -4] })
      m.on('click', () => emit('select', q))
      dots.addLayer(m)
    }
  }
  // cincin berdenyut: gempa < 24 jam terakhir (maks 25 terkuat)
  const cutoff = app.now - 24 * 3600 * 1000
  sorted.filter((q) => new Date(q.datetime).getTime() >= cutoff).slice(-25).forEach((q) => {
    const size = Math.round(magRadius(q.magnitude) * 2 + 16)
    rings.addLayer(L.marker(latlng(q), {
      interactive: false, keyboard: false,
      icon: L.divIcon({ className: 'pulse-ring', iconSize: [size, size], html: `<span style="--c:${colorOf(q)}"></span>` }),
    }))
  })
}

// Batas pulau: kotak area perkiraan (backend belum menyediakan geometri poligon). Label bisa diklik untuk memfilter.
function drawBounds() {
  bounds.clearLayers()
  if (!props.boundaries) return
  const ink = app.theme === 'dark' ? '#f4f2ec' : '#0b0b0c'
  for (const b of ISLAND_BBOX) {
    const [w, s, e, n] = b.bbox
    const on = props.activeBbox === b.id
    L.rectangle([[s, w], [n, e]], { pane: 'bounds', interactive: false, color: on ? '#f2d100' : ink, weight: on ? 3 : 1.4, dashArray: on ? null : '5 5', fillColor: ink, fillOpacity: on ? 0.0 : 0.025 }).addTo(bounds)
    const label = L.marker([n, w], {
      keyboard: true, title: `Filter ke ${b.name}`, zIndexOffset: 700,
      icon: L.divIcon({ className: 'bound-tag', iconSize: null, iconAnchor: [0, 0], html: `<button type="button" class="${on ? 'on' : ''}">${b.name}${on ? ' ✕' : ' ↗'}</button>` }),
    })
    label.on('click', () => emit('area', b.id))
    label.addTo(bounds)
  }
}

function drawExtra() {
  extra.clearLayers()
  if (props.user) {
    const u = [props.user.lat, props.user.lon]
    if (props.radiusKm > 0) L.circle(u, { radius: props.radiusKm * 1000, color: '#0a5cff', weight: 2.5, dashArray: '7 6', fillColor: '#0a5cff', fillOpacity: 0.07, interactive: false }).addTo(extra)
    L.marker(u, { interactive: false, icon: L.divIcon({ className: 'you-pin', iconSize: [22, 22], html: '<span></span>' }) }).addTo(extra)
  }
  const s = props.selected
  if (s) {
    L.marker(latlng(s), { interactive: false, zIndexOffset: 900, icon: L.divIcon({ className: 'select-ring', iconSize: [64, 64], html: '<span></span>' }) }).addTo(extra)
  }
}

function fit() {
  const m = map.value
  if (!m) return
  const go = (b, opts) => (reduce ? m.fitBounds(b, { ...opts, animate: false }) : m.flyToBounds(b, { ...opts, duration: 0.9 }))
  if (props.fitMode === 'radius' && props.user) {
    // toBounds(sisi dalam meter): kotak yang memuat lingkaran radius
    go(L.latLng(props.user.lat, props.user.lon).toBounds(Math.max(props.radiusKm, 5) * 2000), { padding: [24, 24], maxZoom: 10 })
  } else if (props.fitMode === 'data' && props.quakes.length) {
    go(L.latLngBounds(props.quakes.map(latlng)), { padding: [40, 40], maxZoom: 8 })
  } else {
    m.setView(INDONESIA.center, window.innerWidth < 700 ? 4 : INDONESIA.zoom, { animate: !reduce })
  }
}

onMounted(() => {
  const m = L.map(el.value, { center: INDONESIA.center, zoom: window.innerWidth < 700 ? 4 : INDONESIA.zoom, zoomControl: false, worldCopyJump: true, zoomSnap: 0.5, minZoom: 3, maxZoom: 14 })
  m.attributionControl.setPrefix(false)
  L.control.zoom({ position: 'topleft', zoomInTitle: 'Perbesar', zoomOutTitle: 'Perkecil' }).addTo(m)
  map.value = m
  canvasRenderer = L.canvas({ padding: 0.5 })
  rings = L.layerGroup().addTo(m)
  m.createPane('bounds').style.zIndex = 350 // di bawah titik gempa (overlayPane 400)
  bounds = L.layerGroup().addTo(m)
  extra = L.layerGroup().addTo(m)
  fresh = L.layerGroup().addTo(m)
  setTiles(); drawExtra(); drawHeat(); drawBounds()
  makeDots().then(drawQuakes)
  ro = new ResizeObserver(() => m.invalidateSize())
  ro.observe(el.value)
})
onBeforeUnmount(() => { ro?.disconnect(); map.value?.remove() })

watch(() => app.theme, () => { setTiles(); drawQuakes(); drawBounds() })
watch(() => [props.boundaries, props.activeBbox], drawBounds)
watch(() => [props.cluster, props.mode], () => { makeDots().then(drawQuakes) })
watch(() => [props.quakes, props.mode, props.colorBy], () => { drawQuakes(); drawHeat() })
watch(() => [props.selected, props.user, props.radiusKm], drawExtra)
watch(() => props.fitKey, fit)
// Gempa baru: marker "jatuh" dengan cincin gelombang selama 8 detik, lalu peta terbang ke sana.
watch(() => app.fresh, (f) => {
  if (!props.liveFresh || !f || !map.value) return
  const q = f.quake, c = magColor(q.magnitude)
  const mk = L.marker(latlng(q), { interactive: false, keyboard: false, zIndexOffset: 1500, icon: L.divIcon({ className: 'drop', iconSize: [0, 0], html: `<span style="--c:${c}"></span><span style="--c:${c}"></span><span style="--c:${c}"></span><div class="drop__core" style="--c:${c}"><b>${fmtMag(q.magnitude)}</b></div>` }) }).addTo(fresh)
  setTimeout(() => fresh.removeLayer(mk), 8000)
  const z = Math.max(map.value.getZoom(), q.magnitude >= 6 ? 6 : 7)
  reduce ? map.value.setView(latlng(q), z, { animate: false }) : map.value.flyTo(latlng(q), z, { duration: 1.4 })
})
watch(() => app.focusTick, () => {
  const s = props.selected
  if (!s || !map.value) return
  const z = Math.max(map.value.getZoom(), props.cluster ? CLUSTER_OFF_ZOOM : 7) // supaya titik terpilih tidak tersembunyi di dalam kelompok
  reduce ? map.value.setView(latlng(s), z, { animate: false }) : map.value.flyTo(latlng(s), z, { duration: 0.8 })
})
</script>

<template>
  <div class="mapbox" :class="{ 'mapbox--dark': app.theme === 'dark' }">
    <div ref="el" class="mapbox__el" role="application" aria-label="Peta sebaran gempa"></div>
    <div v-if="legend" class="legend" aria-label="Legenda">
      <template v-if="colorBy === 'magnitude' && mode === 'dots'">
        <p class="legend__t">Magnitudo (ukuran titik ikut membesar)</p>
        <ul>
          <li v-for="s in [...MAG_STEPS].reverse()" :key="s.min"><i :style="{ background: s.color }"></i>{{ s.range }}</li>
        </ul>
      </template>
      <template v-else-if="colorBy === 'depth' && mode === 'dots'">
        <p class="legend__t">Kedalaman</p>
        <ul>
          <li v-for="s in DEPTH_STEPS" :key="s.name"><i :style="{ background: s.color }"></i>{{ s.name }} ({{ s.range }})</li>
        </ul>
      </template>
      <template v-else>
        <p class="legend__t">Kepadatan gempa (lebih terang = lebih sering dan kuat)</p>
        <div class="legend__heat"></div>
      </template>
      <p class="legend__t legend__t--ring"><i class="legend__ring"></i>Cincin berdenyut = gempa 24 jam terakhir</p>
    </div>
  </div>
</template>

<style>
.mapbox { position: relative; width: 100%; height: 100%; min-height: 320px; border-radius: inherit; overflow: hidden; }
.mapbox__el { position: absolute; inset: 0; background: var(--surface-2); font-family: var(--font-body); }
.mapbox .leaflet-container { font-family: var(--font-body); background: var(--surface-2); }
/* Peta hitam-putih supaya warna data (magnitudo) menonjol */
.mapbox .leaflet-tile-pane { filter: grayscale(.8) contrast(.92) brightness(1.06) sepia(.06); }
.mapbox--dark .leaflet-tile-pane { filter: grayscale(.9) invert(1) hue-rotate(200deg) brightness(.8) contrast(.95); }
.mapbox .leaflet-control-zoom { border: 0; border-radius: 16px; box-shadow: var(--shadow); overflow: hidden; margin: 14px 0 0 14px; }
.mapbox .leaflet-control-zoom a { background: var(--surface); color: var(--ink); border-color: var(--rule); border-radius: 12px; font-weight: 800; }
.mapbox .leaflet-control-zoom a:hover { background: var(--signal); color: #000; }
.mapbox .leaflet-control-attribution { background: color-mix(in srgb, var(--surface) 85%, transparent); color: var(--ink-3); font-size: 10px; }
.mapbox .leaflet-control-attribution a { color: var(--ink-2); }
.mapbox .leaflet-tooltip { background: var(--surface); color: var(--ink); border: 1px solid var(--line); border-radius: 14px; box-shadow: var(--shadow); font-size: 12.5px; line-height: 1.4; padding: 7px 10px; }
.mapbox .leaflet-tooltip-top::before { border-top-color: var(--line); }

/* ikon kelompok (marker cluster) */
.qc div { width: 100%; height: 100%; border-radius: 50%; background: var(--c); color: var(--t); border: 3px solid var(--surface); box-shadow: 0 0 0 2px color-mix(in srgb, var(--c) 55%, transparent), var(--shadow-sm); display: grid; place-content: center; text-align: center; line-height: 1; font-family: var(--font-display); }
.qc b { font-size: 0.95rem; font-weight: 900; }
.qc small { font-size: 0.56rem; font-weight: 800; opacity: 0.85; font-family: var(--font-mono); }
.pulse-ring span { position: absolute; inset: 0; border-radius: 50%; border: 2.5px solid var(--c); animation: ring 2.2s ease-out infinite; }
.pulse-ring span::after { content: ''; position: absolute; inset: 0; border-radius: 50%; border: 2.5px solid var(--c); animation: ring 2.2s 1.1s ease-out infinite; }
@keyframes ring { 0% { transform: scale(0.35); opacity: 0.95; } 100% { transform: scale(1.5); opacity: 0; } }
.select-ring span { position: absolute; inset: 0; border-radius: 50%; border: 3px dashed var(--ink); background: color-mix(in srgb, var(--signal) 22%, transparent); animation: spin 8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.you-pin span { position: absolute; inset: 3px; border-radius: 50%; background: #0a5cff; border: 3px solid #fff; box-shadow: 0 0 0 0 rgba(10, 92, 255, 0.6); animation: you 2s ease-out infinite; }
@keyframes you { to { box-shadow: 0 0 0 16px rgba(10, 92, 255, 0); } }

.drop { background: none; border: 0; }
.drop span { position: absolute; left: 0; top: 0; width: 90px; height: 90px; margin: -45px 0 0 -45px; border-radius: 50%; border: 3px solid var(--c); opacity: 0; animation: dropring 2.4s cubic-bezier(.2,.6,.3,1) 3 both; }
.drop span:nth-child(2) { animation-delay: .5s; } .drop span:nth-child(3) { animation-delay: 1s; }
@keyframes dropring { 0% { transform: scale(.2); opacity: .9; } 100% { transform: scale(2.6); opacity: 0; } }
.drop__core { position: absolute; left: 0; top: 0; width: 40px; height: 40px; margin: -20px 0 0 -20px; border-radius: 50%; background: var(--c); border: 3px solid #fff; display: grid; place-items: center; box-shadow: 0 0 0 6px color-mix(in srgb, var(--c) 35%, transparent), 0 14px 30px -6px var(--c); animation: dropin .8s cubic-bezier(.3,1.5,.5,1) both; }
.drop__core b { font-family: var(--font-display); font-weight: 900; font-size: 14px; color: #000; font-variation-settings: 'wdth' 82; }
@keyframes dropin { 0% { transform: translateY(-160px) scale(2.4); opacity: 0; } 55% { opacity: 1; } 100% { transform: none; opacity: 1; } }
.bound-tag { background: none; border: 0; }
.bound-tag button { white-space: nowrap; padding: 4px 11px; border: 0; border-radius: 999px; background: var(--surface); color: var(--ink); font-family: var(--font-body); font-size: 11.5px; font-weight: 700; cursor: pointer; box-shadow: var(--shadow); transition: transform .15s ease; }
.bound-tag button:hover { transform: translateY(-2px); }
.bound-tag button:hover, .bound-tag button.on { background: var(--signal); color: #000; border-color: #000; }

.legend {
  position: absolute; left: 12px; bottom: 26px; z-index: 500; max-width: min(300px, calc(100% - 24px));
  padding: 12px 14px; font-size: 0.74rem; line-height: 1.35; background: color-mix(in srgb, var(--surface) 90%, transparent); backdrop-filter: blur(10px); border-radius: 18px; border: 1px solid var(--line); box-shadow: var(--shadow); pointer-events: none;
}
.legend__t { font-family: var(--font-body); font-size: 0.72rem; font-weight: 700; color: var(--ink-3); margin-bottom: 6px; }
.legend__t--ring { display: flex; align-items: center; gap: 6px; margin: 8px 0 0; }
.legend__ring { width: 12px; height: 12px; border-radius: 50%; border: 2px solid var(--ink-2); display: inline-block; }
.legend ul { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 4px 12px; }
.legend li { display: flex; align-items: center; gap: 5px; white-space: nowrap; color: var(--ink); font-weight: 700; }
.legend li i { width: 11px; height: 11px; border-radius: 50%; display: inline-block; box-shadow: 0 0 0 2px color-mix(in srgb, var(--surface) 80%, transparent); }
.legend__heat { height: 9px; border-radius: 9px; background: linear-gradient(90deg, #25c2b0, #f2d100, #ff7a00, #e0103a); }
@media (max-width: 640px) { .legend { left: 8px; right: 8px; bottom: 22px; max-width: none; padding: 6px 10px; font-size: 0.68rem; } .legend__t { margin-bottom: 3px; } .legend__t--ring { display: none; } }
</style>
