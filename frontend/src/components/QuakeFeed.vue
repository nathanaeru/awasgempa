<script setup>
import { computed, ref, watch } from 'vue'
import { app, firePulse } from '../store.js'
import { depthStep, fmtMag, magStep, relativeTime } from '../lib/format.js'

const props = defineProps({ quakes: { type: Array, default: () => [] }, loading: Boolean })
const emit = defineEmits(['select'])
const sort = ref('new')
const term = ref('')
const shown = ref(60)

const rows = computed(() => {
  let r = props.quakes
  const t = term.value.trim().toLowerCase()
  if (t) r = r.filter((q) => (q.region || '').toLowerCase().includes(t))
  if (sort.value === 'mag') r = [...r].sort((a, b) => b.magnitude - a.magnitude || new Date(b.datetime) - new Date(a.datetime))
  return r
})
watch([() => props.quakes, sort, term], () => (shown.value = 60))
const isSel = (q) => app.selected?.event_id === q.event_id
</script>

<template>
  <section class="feed panel" aria-label="Daftar gempa">
    <header class="feed__head">
      <h2 class="panel-title">Daftar gempa</h2>
      <div class="seg" role="group" aria-label="Urutkan">
        <button type="button" :aria-pressed="sort === 'new'" @click="sort = 'new'">Terbaru</button>
        <button type="button" :aria-pressed="sort === 'mag'" @click="sort = 'mag'">Terkuat</button>
      </div>
    </header>
    <label class="field feed__search">
      <span class="sr-only">Cari wilayah</span>
      <input v-model="term" type="search" placeholder="Cari wilayah, mis. Banten" autocomplete="off" />
    </label>

    <ul v-if="loading && !quakes.length" class="feed__list" aria-busy="true">
      <li v-for="n in 7" :key="n" class="skeleton" style="height: 62px; margin-bottom: 8px"></li>
    </ul>
    <div v-else-if="!rows.length" class="empty">
      <strong>{{ term ? 'Tidak ada wilayah yang cocok' : 'Tidak ada gempa' }}</strong>
      <span>{{ term ? 'Coba kata kunci lain.' : 'Perluas rentang tanggal atau turunkan magnitudo minimum.' }}</span>
    </div>
    <ul v-else class="feed__list">
      <li v-for="q in rows.slice(0, shown)" :key="q.event_id">
        <button type="button" class="row" :class="{ 'row--sel': isSel(q) }" :aria-current="isSel(q) ? 'true' : undefined" @click="emit('select', q)" @mouseenter="firePulse(q.magnitude)" @focus="firePulse(q.magnitude)">
          <span class="mag" :style="{ background: magStep(q.magnitude).color, color: magStep(q.magnitude).text, '--glow': magStep(q.magnitude).color }">{{ fmtMag(q.magnitude) }}</span>
          <span class="row__body">
            <span class="row__region">{{ q.region || 'Wilayah tidak tercatat' }}</span>
            <span class="row__meta tnum">{{ Math.round(q.depth_km) }} km · {{ depthStep(q.depth_km).name.toLowerCase() }}</span>
          </span>
          <span class="row__time tnum">{{ relativeTime(q.datetime, app.now) }}</span>
        </button>
      </li>
      <li v-if="rows.length > shown"><button class="btn btn--sm feed__more" type="button" @click="shown += 60">Tampilkan {{ Math.min(60, rows.length - shown) }} lagi</button></li>
    </ul>
  </section>
</template>

<style scoped>
.feed { display: flex; flex-direction: column; min-height: 0; padding: 16px 8px 8px 16px; flex: 1; }
.feed__head { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding-right: 8px; margin-bottom: 10px; }
.feed__search { padding-right: 8px; margin-bottom: 8px; }
.feed__list { list-style: none; margin: 0; padding: 0 8px 0 0; overflow-y: auto; flex: 1; min-height: 0; scrollbar-width: thin; scrollbar-color: var(--ink) transparent; }
.row {
  display: flex; align-items: center; gap: 12px; width: 100%; text-align: left;
  padding: 8px 10px; margin-bottom: 3px; border-radius: 16px; border: 0; background: transparent;
  transition: background 0.1s ease;
}
.row:hover { background: var(--surface-2); }
.row--sel { background: color-mix(in srgb, var(--signal) 88%, transparent); color: #000; box-shadow: 0 10px 22px -12px rgba(242,209,0,.9); }
.row--sel .row__meta, .row--sel .row__time { color: #222; }
.row__body { display: grid; min-width: 0; flex: 1; gap: 1px; }
.row__region { font-weight: 750; font-size: 0.9rem; line-height: 1.25; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.row__meta { font-family: var(--font-mono); font-size: 0.68rem; color: var(--ink-3); font-weight: 600; }
.row__time { font-family: var(--font-mono); font-size: 0.66rem; color: var(--ink-3); font-weight: 600; white-space: nowrap; align-self: start; padding-top: 3px; }
.feed__more { width: 100%; margin: 4px 0 8px; }
</style>
