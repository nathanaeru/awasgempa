<script setup>
// Kalender gempa 365 hari (gaya "kontribusi"): pekat = banyak gempa, warna = magnitudo tertinggi hari itu.
import { computed, ref } from 'vue'
import { fmtMag, formatNumber, magColor, ymdWIB } from '../lib/format.js'

const props = defineProps({ data: { type: Array, default: () => [] } })
const CELL = 15, GAP = 4, LEFT = 30, TOP = 22
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'Mei', 'Jun', 'Jul', 'Agu', 'Sep', 'Okt', 'Nov', 'Des']
const DAYS = ['Sen', '', 'Rab', '', 'Jum', '', 'Min']
const hover = ref(null)

const days = computed(() => props.data.map((d) => {
  const ymd = ymdWIB(new Date(d.bucket_start))
  const dow = (new Date(`${ymd}T00:00:00Z`).getUTCDay() + 6) % 7 // Senin = 0
  return { ymd, dow, count: d.count, max: d.max_magnitude, avg: d.average_magnitude }
}))
const maxCount = computed(() => Math.max(1, ...days.value.map((d) => d.count)))
const cells = computed(() => {
  const first = days.value[0]?.dow ?? 0
  return days.value.map((d, i) => {
    const col = Math.floor((i + first) / 7)
    const level = d.count === 0 ? 0 : 0.28 + 0.72 * Math.sqrt(d.count / maxCount.value)
    return { ...d, col, x: LEFT + col * (CELL + GAP), y: TOP + d.dow * (CELL + GAP), level }
  })
})
const cols = computed(() => (cells.value.at(-1)?.col ?? 0) + 1)
const W = computed(() => LEFT + cols.value * (CELL + GAP))
const H = TOP + 7 * (CELL + GAP)
const monthLabels = computed(() => {
  const out = []; let last = -1
  for (const c of cells.value) {
    const m = Number(c.ymd.slice(5, 7)) - 1
    if (m !== last && c.dow < 4) { out.push({ x: c.x, t: MONTHS[m] }); last = m }
  }
  return out
})
const total = computed(() => days.value.reduce((s, d) => s + d.count, 0))
const busiest = computed(() => days.value.reduce((b, d) => (!b || d.count > b.count ? d : b), null))
const label = (ymd) => new Date(`${ymd}T00:00:00Z`).toLocaleDateString('id-ID', { timeZone: 'UTC', weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
</script>

<template>
  <div class="cal">
    <p v-if="busiest && busiest.count" class="cal__sum mono">{{ formatNumber(total) }} gempa dalam {{ days.length }} hari · hari tersibuk: <b>{{ label(busiest.ymd) }}</b> ({{ formatNumber(busiest.count) }})</p>
    <div class="cal__scroll">
      <svg :width="W" :height="H" :viewBox="`0 0 ${W} ${H}`" role="img" :aria-label="`Kalender gempa ${days.length} hari, total ${formatNumber(total)} gempa`" @pointerleave="hover = null">
        <g class="ml"><text v-for="m in monthLabels" :key="m.x" :x="m.x" y="12">{{ m.t }}</text></g>
        <g class="dl"><text v-for="(d, i) in DAYS" :key="i" x="0" :y="TOP + i * (CELL + GAP) + 12">{{ d }}</text></g>
        <rect v-for="(c, i) in cells" :key="c.ymd" class="cell" :x="c.x" :y="c.y" :width="CELL" :height="CELL" rx="5"
          :fill="c.count ? magColor(c.max ?? 0) : 'var(--surface-2)'" :fill-opacity="c.count ? c.level : 1" :style="{ '--i': Math.min(c.col, 60) }"
          @pointerenter="hover = c" @pointerdown="hover = c" />
      </svg>
      <div v-if="hover" class="tip" :style="{ left: `${hover.x + CELL / 2}px`, top: `${hover.y - 8}px` }">
        <strong>{{ label(hover.ymd) }}</strong>
        <span v-if="hover.count" class="tnum">{{ formatNumber(hover.count) }} gempa · maks M {{ fmtMag(hover.max) }}</span>
        <span v-else>Tidak ada gempa</span>
      </div>
    </div>
    <div class="cal__leg mono"><span>sedikit</span><i style="opacity:.28"></i><i style="opacity:.5"></i><i style="opacity:.75"></i><i></i><span>banyak</span><em>· warna = magnitudo tertinggi hari itu</em></div>
  </div>
</template>

<style scoped>
.cal { display: grid; gap: 10px; }
.cal__sum { font-size: 0.74rem; color: var(--ink-2); }
.cal__sum b { color: var(--ink); }
.cal__scroll { position: relative; overflow-x: auto; padding-bottom: 6px; scrollbar-width: thin; }
svg { display: block; }
.ml text, .dl text { fill: var(--ink-3); font-family: var(--font-mono); font-size: 10px; font-weight: 600; }
.cell { transform-box: fill-box; transform-origin: center; animation: pop .5s cubic-bezier(.2,.9,.3,1.3) both; animation-delay: calc(var(--i) * 14ms); cursor: pointer; transition: stroke .1s; }
.cell:hover { stroke: var(--ink); stroke-width: 2; }
@keyframes pop { from { transform: scale(0); opacity: 0; } }
.tip { position: absolute; transform: translate(-50%, -100%); display: grid; gap: 2px; padding: 8px 12px; border-radius: 14px; background: var(--ink); color: var(--paper); font-size: 0.8rem; white-space: nowrap; pointer-events: none; box-shadow: var(--shadow); z-index: 2; }
.cal__leg { display: flex; align-items: center; gap: 6px; font-size: 0.68rem; color: var(--ink-3); }
.cal__leg i { width: 13px; height: 13px; border-radius: 4px; background: #25c2b0; }
.cal__leg em { font-style: normal; margin-left: 6px; }
</style>
