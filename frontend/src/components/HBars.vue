<script setup>
import { computed, onMounted, ref } from 'vue'
import { formatNumber } from '../lib/format.js'
const props = defineProps({ rows: { type: Array, default: () => [] } })
const ready = ref(false)
onMounted(() => requestAnimationFrame(() => (ready.value = true)))
const total = computed(() => props.rows.reduce((s, r) => s + r.count, 0))
const max = computed(() => Math.max(1, ...props.rows.map((r) => r.count)))
const pct = (r) => (total.value ? Math.round((r.count / total.value) * 100) : 0)
</script>

<template>
  <ul class="hb">
    <li v-for="r in rows" :key="r.name" class="hb__row">
      <span class="hb__label"><strong>{{ r.name }}</strong><small class="muted">{{ r.range }}</small></span>
      <span class="hb__track"><span class="hb__fill" :style="{ width: ready ? `${(r.count / max) * 100}%` : '0%', background: r.color }"></span></span>
      <span class="hb__val tnum"><strong>{{ formatNumber(r.count) }}</strong><small class="muted">{{ pct(r) }}%</small></span>
    </li>
  </ul>
</template>

<style scoped>
.hb { list-style: none; margin: 0; padding: 0; display: grid; gap: 10px; }
.hb__row { display: grid; grid-template-columns: 112px 1fr 76px; align-items: center; gap: 12px; }
.hb__label { display: grid; line-height: 1.15; font-size: 0.88rem; }
.hb__label strong { font-weight: 800; letter-spacing: 0.03em; font-size: 0.8rem; }
.hb__label small, .hb__val small { font-family: var(--font-mono); font-size: 0.66rem; font-weight: 600; }
.hb__track { height: 20px; border-radius: 999px; background: var(--surface-2); overflow: hidden; }
.hb__fill { display: block; height: 100%; min-width: 0; border-radius: 999px; transition: width 0.8s cubic-bezier(0.2, 0.8, 0.2, 1); }
.hb__val { display: grid; text-align: right; line-height: 1.15; font-size: 0.9rem; }
@media (max-width: 520px) { .hb__row { grid-template-columns: 92px 1fr 62px; gap: 8px; } }
</style>
