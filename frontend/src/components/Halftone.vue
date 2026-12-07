<script setup>
// Ornamen halftone seperti di slide: titik membesar menjauhi sudut, seolah gelombang yang merambat.
import { computed } from 'vue'
const props = defineProps({
  cols: { type: Number, default: 22 },
  rows: { type: Number, default: 12 },
  cell: { type: Number, default: 14 },
  from: { type: String, default: 'tr' }, // sudut asal gelombang: tl | tr | bl | br
})
const dots = computed(() => {
  const out = []
  const maxD = Math.hypot(props.cols, props.rows)
  for (let r = 0; r < props.rows; r++) {
    for (let c = 0; c < props.cols; c++) {
      const cx = props.from.includes('r') ? props.cols - 1 - c : c
      const cy = props.from.includes('b') ? props.rows - 1 - r : r
      const t = 1 - Math.hypot(cx, cy) / maxD
      const rad = Math.pow(Math.max(0, t), 1.6) * props.cell * 0.46
      if (rad > 0.5) out.push({ x: c * props.cell + props.cell / 2, y: r * props.cell + props.cell / 2, r: rad })
    }
  }
  return out
})
</script>

<template>
  <svg class="ht" :viewBox="`0 0 ${cols * cell} ${rows * cell}`" aria-hidden="true" focusable="false">
    <circle v-for="(d, i) in dots" :key="i" :cx="d.x" :cy="d.y" :r="d.r" />
  </svg>
</template>

<style scoped>
.ht { display: block; width: 100%; height: auto; fill: currentColor; }
</style>
