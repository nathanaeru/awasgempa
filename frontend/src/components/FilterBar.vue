<script setup>
import { computed, ref, watch } from 'vue'
import { PRESETS, app, filters, resolveWindow } from '../store.js'
import { ISLAND_BBOX } from '../lib/regions.js'
import { DAY_MS, formatDateWIB, ymdWIB } from '../lib/format.js'

// Di halaman Peta filter diringkas dulu supaya peta langsung terlihat; di Analitik selalu terbuka.
const open = ref(app.view !== 'peta')
watch(() => app.view, (v) => { open.value = v !== 'peta' })
const chips = computed(() => {
  const out = [filters.preset === 'custom' ? 'Kustom' : (PRESETS.find((p) => p.id === filters.preset)?.label ?? '30 hari')]
  out.push(filters.area === 'all' ? 'Seluruh Indonesia' : (filters.area.startsWith('bbox:') ? (ISLAND_BBOX.find((b) => b.id === filters.area.slice(5))?.name ?? 'Wilayah') : (app.regions.find((r) => `region:${r.id}` === filters.area)?.name ?? 'Wilayah')))
  if (filters.minMag != null || filters.maxMag != null) out.push(`M ${filters.minMag ?? 0}${filters.maxMag != null ? `–${filters.maxMag}` : '+'}`)
  return out
})
const today = computed(() => ymdWIB(new Date(app.now)))
const MIN_OPTS = [null, 2, 3, 4, 5, 6, 7]
const MAX_OPTS = [null, 3, 4, 5, 6, 7, 8]

function setPreset(id) {
  if (id === 'custom' && filters.preset !== 'custom') {
    filters.from = ymdWIB(new Date(app.now - 30 * DAY_MS))
    filters.to = ymdWIB(new Date(app.now))
  }
  filters.preset = id
}

const KIND = { island: 'Pulau', province: 'Provinsi', city: 'Kota' }
const regionGroups = computed(() => {
  const g = {}
  for (const r of app.regions) (g[KIND[r.kind] ?? 'Wilayah'] ??= []).push(r)
  return g
})

const summary = computed(() => {
  const w = resolveWindow(new Date(app.now))
  if (w.error) return w.error
  return `${formatDateWIB(w.from)} – ${formatDateWIB(new Date(w.to.getTime() - 1))} (WIB)`
})
const dirty = computed(() => filters.preset !== '30d' || filters.minMag != null || filters.maxMag != null || filters.area !== 'all')
function reset() { Object.assign(filters, { preset: '30d', from: '', to: '', minMag: null, maxMag: null, area: 'all' }) }
</script>

<template>
  <section class="filters panel" :class="{ 'filters--shut': !open }" aria-label="Filter data gempa">
    <button class="filters__tag chip" type="button" :aria-expanded="open" @click="open = !open">Filter data {{ open ? '▲' : '▼' }}</button>
    <div v-if="!open" class="filters__chips">
      <span v-for="c in chips" :key="c" class="fchip">{{ c }}</span>
      <span class="muted mono fsum">{{ summary }}</span>
      <button class="btn btn--sm" type="button" @click="open = true">Ubah filter</button>
    </div>
    <div v-show="open" class="filters__row">
      <div class="seg" role="group" aria-label="Rentang waktu">
        <button v-for="p in PRESETS" :key="p.id" type="button" :aria-pressed="filters.preset === p.id" @click="setPreset(p.id)">{{ p.label }}</button>
        <button type="button" :aria-pressed="filters.preset === 'custom'" @click="setPreset('custom')">Kustom</button>
      </div>

      <label class="field">
        Wilayah
        <select v-model="filters.area">
          <option value="all">Seluruh Indonesia</option>
          <template v-if="app.regions.length">
            <optgroup v-for="(rs, label) in regionGroups" :key="label" :label="label">
              <option v-for="r in rs" :key="r.id" :value="`region:${r.id}`">{{ r.name }}</option>
            </optgroup>
          </template>
          <optgroup label="Pulau (kotak area perkiraan)">
            <option v-for="b in ISLAND_BBOX" :key="b.id" :value="`bbox:${b.id}`">{{ b.name }}</option>
          </optgroup>
        </select>
      </label>

      <label class="field">
        Magnitudo min.
        <select v-model="filters.minMag">
          <option v-for="m in MIN_OPTS" :key="String(m)" :value="m">{{ m == null ? 'Semua' : `M ${m}+` }}</option>
        </select>
      </label>
      <label class="field">
        Magnitudo maks.
        <select v-model="filters.maxMag">
          <option v-for="m in MAX_OPTS" :key="String(m)" :value="m">{{ m == null ? 'Tanpa batas' : `M ${m}` }}</option>
        </select>
      </label>

      <button class="btn btn--quiet btn--sm" type="button" :disabled="!dirty" @click="reset">Atur ulang</button>
    </div>

    <Transition name="drop">
      <div v-if="open && filters.preset === 'custom'" class="filters__dates">
        <label class="field">Dari tanggal<input type="date" v-model="filters.from" :max="filters.to || today" /></label>
        <label class="field">Sampai tanggal<input type="date" v-model="filters.to" :min="filters.from" :max="today" /></label>
        <p class="muted hint">Data tersedia sejak 2008. Peta menampilkan maksimal 365 hari terakhir dari rentang ini; Analitik sampai 20 tahun.</p>
      </div>
    </Transition>
    <p v-show="open" class="filters__sum tnum" :class="{ bad: !!resolveWindow().error }">{{ summary }}</p>
  </section>
</template>

<style scoped>
.filters { position: relative; margin-top: 20px; padding: 22px 22px 12px; }
.filters__tag { position: absolute; left: 14px; top: -11px; border: 0; cursor: pointer; }
.filters--shut { padding: 22px 18px 12px; }
.filters__chips { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 10px; }
.fchip { padding: 5px 13px; border-radius: 999px; background: var(--surface-2); font-weight: 700; font-size: 0.84rem; }
.fsum { font-size: 0.72rem; margin-right: auto; }
.filters__row { display: flex; flex-wrap: wrap; align-items: end; gap: 14px 18px; }
.filters__dates { display: flex; flex-wrap: wrap; align-items: end; gap: 12px 18px; padding-top: 12px; overflow: hidden; }
.hint { font-size: 0.8rem; max-width: 46ch; }
.filters__sum { margin-top: 12px; padding-top: 8px; border-top: 1px dashed var(--line); font-family: var(--font-mono); font-size: 0.74rem; font-weight: 600; color: var(--ink-3); }
.filters__sum.bad { color: var(--brand); }
.drop-enter-active, .drop-leave-active { transition: opacity 0.2s ease, max-height 0.25s ease; max-height: 140px; }
.drop-enter-from, .drop-leave-to { opacity: 0; max-height: 0; }
@media (max-width: 640px) { .filters__row { gap: 12px; } .field { flex: 1 1 140px; } }
</style>
