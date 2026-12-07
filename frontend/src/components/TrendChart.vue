<script setup>
// Grafik batang buatan sendiri (SVG): tinggi = jumlah gempa, warna = magnitudo tertinggi pada periode.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { fmtMag, formatDateWIB, formatMonthWIB, formatNumber, magColor } from '../lib/format.js'

const props = defineProps({ data: { type: Array, default: () => [] }, bucket: { type: String, default: 'month' }, version: { type: Number, default: 0 }, showAvg: { type: Boolean, default: false } })
const box = ref(null)
const W = ref(720)
const H = 300
const M = { l: 46, r: 40, t: 14, b: 32 }
const hover = ref(-1)
let ro
onMounted(() => { ro = new ResizeObserver(([e]) => (W.value = Math.max(280, Math.floor(e.contentRect.width)))); ro.observe(box.value) })
onBeforeUnmount(() => ro?.disconnect())

function niceScale(max) {
  for (let mag = 1; ; mag *= 10) for (const s of [1, 2, 5]) {
    const step = s * mag
    if (Math.ceil(max / step) <= 5) return { step, top: Math.max(1, Math.ceil(max / step)) * step }
  }
}
const label = (iso) => (props.bucket === 'day' ? formatDateWIB(iso) : formatMonthWIB(iso))
const innerW = computed(() => W.value - M.l - M.r)
const innerH = H - M.t - M.b
const scale = computed(() => niceScale(Math.max(0, ...props.data.map((d) => d.count))))
const ticks = computed(() => { const t = []; for (let v = 0; v <= scale.value.top; v += scale.value.step) t.push(v); return t })
const band = computed(() => innerW.value / Math.max(1, props.data.length))
const barW = computed(() => Math.max(1.5, band.value * 0.74))
const bars = computed(() => props.data.map((d, i) => {
  const h = (d.count / scale.value.top) * innerH
  return { i, d, x: M.l + i * band.value + (band.value - barW.value) / 2, y: M.t + innerH - h, h, color: magColor(d.max_magnitude ?? 0) }
}))
const xLabels = computed(() => {
  const per = Math.max(1, Math.floor(innerW.value / 96))
  const stride = Math.ceil(props.data.length / per)
  return props.data.map((d, i) => ({ i, text: label(d.bucket_start), x: M.l + i * band.value + band.value / 2 })).filter((l) => l.i % stride === 0)
})
// Garis rata-rata magnitudo per periode (sumbu kanan, skala 0 sampai 8).
const avgPts = computed(() => props.data.map((d, i) => (d.average_magnitude == null ? null : [M.l + i * band.value + band.value / 2, M.t + innerH - (Math.min(8, d.average_magnitude) / 8) * innerH])))
const avgPath = computed(() => { let out = '', pen = false; for (const p of avgPts.value) { if (!p) { pen = false; continue } out += `${pen ? 'L' : 'M'}${p[0].toFixed(1)} ${p[1].toFixed(1)}`; pen = true } return out })
const total = computed(() => props.data.reduce((s, d) => s + d.count, 0))
const tip = computed(() => (hover.value >= 0 ? bars.value[hover.value] : null))

function move(e) {
  const r = box.value.getBoundingClientRect()
  const i = Math.floor((e.clientX - r.left - M.l) / band.value)
  hover.value = i >= 0 && i < props.data.length ? i : -1
}
function key(e) {
  if (!props.data.length) return
  if (e.key === 'ArrowRight') { hover.value = Math.min(props.data.length - 1, hover.value + 1); e.preventDefault() }
  if (e.key === 'ArrowLeft') { hover.value = Math.max(0, hover.value < 0 ? 0 : hover.value - 1); e.preventDefault() }
  if (e.key === 'Escape') hover.value = -1
}
const summary = computed(() => `Grafik batang ${props.bucket === 'day' ? 'harian' : 'bulanan'}, total ${formatNumber(total.value)} gempa dalam ${props.data.length} periode. Gunakan panah kiri dan kanan untuk membaca tiap batang.`)
</script>

<template>
  <div ref="box" class="trend" @pointermove="move" @pointerleave="hover = -1">
    <svg :width="W" :height="H" :viewBox="`0 0 ${W} ${H}`" role="img" :aria-label="summary" tabindex="0" @keydown="key" @blur="hover = -1">
      <g class="grid">
        <g v-for="t in ticks" :key="t">
          <line :x1="M.l" :x2="W - M.r" :y1="M.t + innerH - (t / scale.top) * innerH" :y2="M.t + innerH - (t / scale.top) * innerH" />
          <text :x="M.l - 8" :y="M.t + innerH - (t / scale.top) * innerH + 4" text-anchor="end">{{ formatNumber(t) }}</text>
        </g>
      </g>
      <rect v-if="tip" class="hl" :x="M.l + hover * band" :y="M.t" :width="band" :height="innerH" rx="8" />
      <g :key="version">
        <rect v-for="b in bars" :key="b.i" class="bar" :style="{ '--i': Math.min(b.i, 60) }" :x="b.x" :y="b.y" :width="barW" :height="Math.max(0, b.h)" :fill="b.color" rx="4" />
      </g>
      <g v-if="showAvg" class="avg">
        <path :d="avgPath" />
        <circle v-for="(p, i) in avgPts.filter(Boolean)" :key="i" :cx="p[0]" :cy="p[1]" r="2.6" />
        <text v-for="t in [0, 2, 4, 6, 8]" :key="t" :x="W - M.r + 8" :y="M.t + innerH - (t / 8) * innerH + 4">{{ t }}</text>
      </g>
      <g class="xl">
        <text v-for="l in xLabels" :key="l.i" :x="l.x" :y="H - 10" text-anchor="middle">{{ l.text }}</text>
      </g>
    </svg>
    <div v-if="tip" class="tip" :style="{ left: `${Math.min(Math.max(M.l + hover * band + band / 2, 90), W - 90)}px`, top: `${Math.max(tip.y - 8, 6)}px` }">
      <strong>{{ label(tip.d.bucket_start) }}</strong>
      <span class="tnum">{{ formatNumber(tip.d.count) }} gempa</span>
      <span v-if="tip.d.count" class="tnum"><i :style="{ background: tip.color }"></i>maks M {{ fmtMag(tip.d.max_magnitude) }} · rata-rata {{ fmtMag(tip.d.average_magnitude) }}</span>
    </div>
    <p v-if="!total" class="trend__empty muted">Tidak ada gempa pada periode ini.</p>
  </div>
</template>

<style scoped>
.trend { position: relative; width: 100%; }
svg { display: block; overflow: visible; }
svg:focus-visible { outline-offset: 4px; }
.grid line { stroke: var(--line); stroke-dasharray: 3 5; }
.grid text, .xl text { fill: var(--ink-3); font-family: var(--font-mono); font-size: 10.5px; font-weight: 600; font-variant-numeric: tabular-nums; }
.hl { fill: var(--surface-2); }
.avg path { fill: none; stroke: var(--ink); stroke-width: 2; stroke-linejoin: round; }
.avg circle { fill: var(--signal); stroke: var(--ink); stroke-width: 1.5; }
.avg text { fill: var(--ink-2); font-family: var(--font-mono); font-size: 10.5px; font-weight: 700; }
.bar { transform-box: fill-box; transform-origin: 50% 100%; animation: grow 0.6s cubic-bezier(0.2, 0.9, 0.3, 1) both; animation-delay: calc(var(--i) * 12ms); }
@keyframes grow { from { transform: scaleY(0); } }
.tip { position: absolute; transform: translate(-50%, -100%); display: grid; gap: 2px; padding: 8px 12px; min-width: 160px; pointer-events: none; font-size: 0.8rem; background: var(--ink); color: var(--paper); border-radius: 14px; box-shadow: var(--shadow); z-index: 2; }
.tip strong { font-size: 0.8rem; }
.tip i { display: inline-block; width: 9px; height: 9px; border-radius: 50%; margin-right: 6px; }
.trend__empty { position: absolute; inset: 0; display: grid; place-items: center; font-weight: 650; }
</style>
