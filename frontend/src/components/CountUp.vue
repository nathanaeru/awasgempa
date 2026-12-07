<script setup>
// Angka yang "berhitung" ke nilai barunya (hormati prefers-reduced-motion).
import { onBeforeUnmount, ref, watch } from 'vue'
const props = defineProps({ value: { type: Number, default: 0 }, decimals: { type: Number, default: 0 } })
const shown = ref(props.value)
const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
let raf = 0
watch(() => props.value, (to) => {
  cancelAnimationFrame(raf)
  const from = shown.value
  if (reduce || from === to) { shown.value = to; return }
  const t0 = performance.now()
  const tick = (now) => {
    const k = Math.min(1, (now - t0) / 700)
    shown.value = from + (to - from) * (1 - Math.pow(1 - k, 3))
    if (k < 1) raf = requestAnimationFrame(tick)
  }
  raf = requestAnimationFrame(tick)
}, { immediate: false })
onBeforeUnmount(() => cancelAnimationFrame(raf))
const fmt = (n) => n.toLocaleString('id-ID', { minimumFractionDigits: props.decimals, maximumFractionDigits: props.decimals })
</script>
<template><span class="tnum">{{ fmt(shown) }}</span></template>
