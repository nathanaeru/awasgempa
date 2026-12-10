<script setup>
// Mode layar penuh untuk presentasi/dashboard dinding: peta besar, gempa terbaru raksasa, sorotan otomatis.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import QuakeMap from './QuakeMap.vue'
import QuakeDetail from './QuakeDetail.vue'
import { app, demoQuake, items, list, selectQuake, setTheme } from '../store.js'
import { DAY_MS, depthStep, fmtMag, formatNumber, magStep, relativeTime } from '../lib/format.js'

const spot = ref(true)
const clock = ref('')
const prevTheme = app.theme
let t1, t2

const recent = computed(() => items.value.slice(0, 7))
const last24 = computed(() => items.value.filter((q) => app.now - new Date(q.datetime).getTime() <= DAY_MS))
const max24 = computed(() => last24.value.reduce((m, q) => Math.max(m, q.magnitude), 0))
const latest = computed(() => app.latest ?? items.value[0] ?? null)
const step = computed(() => (latest.value ? magStep(latest.value.magnitude) : null))

function tick() { clock.value = new Date().toLocaleTimeString('id-ID', { timeZone: 'Asia/Jakarta', hour12: false }) }
let idx = 0
function nextSpot() {
  if (!spot.value) return
  const pool = [...(last24.value.length ? last24.value : items.value)].sort((a, b) => b.magnitude - a.magnitude).slice(0, 6)
  if (pool.length) selectQuake(pool[idx++ % pool.length])
}
async function full() { try { document.fullscreenElement ? await document.exitFullscreen() : await document.documentElement.requestFullscreen() } catch { /* tidak didukung */ } }
function exit() { if (document.fullscreenElement) document.exitFullscreen?.(); location.hash = '#/peta' }
function onKey(e) { if (e.key === 'Escape' && !document.fullscreenElement) exit() }

onMounted(() => { setTheme('dark'); tick(); t1 = setInterval(tick, 1000); t2 = setInterval(nextSpot, 9000); document.addEventListener('keydown', onKey) })
onBeforeUnmount(() => { clearInterval(t1); clearInterval(t2); document.removeEventListener('keydown', onKey); setTheme(prevTheme) })
</script>

<template>
  <div class="tv" :style="{ '--c': step ? step.color : '#25C2B0' }">
    <div class="tv__map">
      <QuakeMap :quakes="items" :selected="app.selected" :fit-key="list.version" :legend="false" live-fresh @select="selectQuake" />
      <div class="tv__veil" aria-hidden="true"></div>
    </div>

    <header class="tv__top">
      <p class="tv__brand disp">Awas<b>!</b>Gempa</p>
      <p class="tv__clock mono tnum">{{ clock }} <small>WIB</small></p>
      <div class="tv__btns">
        <button class="btn btn--sm" type="button" :aria-pressed="spot" @click="spot = !spot">Sorotan {{ spot ? 'ON' : 'OFF' }}</button>
        <button class="btn btn--sm" type="button" @click="demoQuake">Demo gempa baru</button>
        <button class="btn btn--sm" type="button" @click="full">Layar penuh</button>
        <button class="btn btn--sm btn--primary" type="button" @click="exit">Keluar ✕</button>
      </div>
    </header>

    <aside class="tv__side">
      <QuakeDetail v-if="app.selected" />
      <section class="tv__now" v-else-if="latest">
        <p class="chip chip--signal">Gempa terbaru</p>
        <p class="tv__num disp" :style="{ color: step.color }">{{ fmtMag(latest.magnitude) }}</p>
        <p class="tv__reg">{{ latest.region || 'Wilayah tidak tercatat' }}</p>
        <p class="mono tv__meta">{{ relativeTime(latest.datetime, app.now) }} · {{ Math.round(latest.depth_km) }} km ({{ depthStep(latest.depth_km).name.toLowerCase() }})</p>
      </section>
      <section v-else class="tv__now"><p class="tv__reg">Menunggu data…</p></section>

      <div class="tv__stats">
        <div><b class="disp tnum">{{ formatNumber(last24.length) }}</b><span>gempa 24 jam</span></div>
        <div><b class="disp tnum">{{ max24 ? fmtMag(max24) : '-' }}</b><span>M tertinggi 24 jam</span></div>
      </div>

      <ul class="tv__list">
        <li v-for="q in recent" :key="q.event_id" :class="{ on: app.selected?.event_id === q.event_id }">
          <button type="button" @click="selectQuake(q)">
            <span class="mag" :style="{ background: magStep(q.magnitude).color, color: magStep(q.magnitude).text, '--glow': magStep(q.magnitude).color }">{{ fmtMag(q.magnitude) }}</span>
            <span class="tv__lr">{{ q.region || '-' }}</span>
            <span class="mono tv__lt">{{ relativeTime(q.datetime, app.now) }}</span>
          </button>
        </li>
      </ul>
    </aside>
  </div>
</template>

<style scoped>
.tv { position: fixed; inset: 0; z-index: 1500; background: #0a0a12; color: #f4f2ec; overflow: hidden; }
.tv__map { position: absolute; inset: 0; }
.tv__veil { position: absolute; inset: 0; pointer-events: none; z-index: 400; background: radial-gradient(700px 400px at 0 0, rgba(10,10,18,.85), transparent 70%), linear-gradient(270deg, rgba(10,10,18,.92) 0, rgba(10,10,18,.55) 380px, transparent 640px); }
.tv__top { position: absolute; z-index: 700; top: 0; left: 0; right: 0; display: flex; align-items: center; gap: 22px; padding: 18px 26px; pointer-events: none; }
.tv__top > * { pointer-events: auto; }
.tv__brand { font-size: 2.2rem; line-height: 1; }
.tv__brand b { color: #f2d100; }
.tv__clock { font-size: 1.5rem; font-weight: 700; padding: 4px 16px; border-radius: 999px; background: rgba(255,255,255,.08); backdrop-filter: blur(10px); }
.tv__clock small { font-size: .7rem; opacity: .6; }
.tv__btns { margin-left: auto; display: flex; gap: 8px; flex-wrap: wrap; }
.tv .btn { background: rgba(255,255,255,.1); color: #fff; border-color: rgba(255,255,255,.15); backdrop-filter: blur(10px); }
.tv .btn--primary { background: #f2d100; color: #000; border: 0; }
.tv__side { position: absolute; z-index: 700; top: 84px; right: 26px; bottom: 26px; width: min(410px, calc(100% - 52px)); display: flex; flex-direction: column; gap: 16px; min-height: 0; }
.tv__now { padding: 20px 22px; border-radius: 28px; background: radial-gradient(420px 220px at 20% 30%, color-mix(in srgb, var(--c) 30%, transparent), transparent 70%), rgba(20,18,38,.78); backdrop-filter: blur(18px); box-shadow: inset 0 0 0 1px rgba(255,255,255,.1), 0 30px 60px -30px #000; display: grid; gap: 6px; justify-items: start; }
.tv__num { font-size: clamp(6rem, 11vw, 9rem); line-height: .85; text-shadow: 0 0 60px color-mix(in srgb, var(--c) 70%, transparent); font-variant-numeric: tabular-nums; }
.tv__reg { font-weight: 800; font-size: 1.3rem; line-height: 1.2; }
.tv__meta { font-size: .78rem; color: #bdbbd0; }
.tv__stats { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.tv__stats div { display: grid; padding: 14px 18px; border-radius: 22px; background: rgba(20,18,38,.78); backdrop-filter: blur(18px); box-shadow: inset 0 0 0 1px rgba(255,255,255,.1); }
.tv__stats b { font-size: 2.4rem; line-height: 1; }
.tv__stats span { font-size: .72rem; color: #bdbbd0; font-weight: 600; }
.tv__list { list-style: none; margin: 0; padding: 8px; flex: 1; min-height: 0; overflow: hidden; border-radius: 26px; background: rgba(20,18,38,.78); backdrop-filter: blur(18px); box-shadow: inset 0 0 0 1px rgba(255,255,255,.1); display: grid; align-content: start; gap: 2px; }
.tv__list button { display: flex; align-items: center; gap: 12px; width: 100%; text-align: left; padding: 7px 10px; border: 0; border-radius: 18px; background: transparent; color: #f4f2ec; transition: background .2s; }
.tv__list li.on button, .tv__list button:hover { background: rgba(255,255,255,.1); }
.tv__lr { flex: 1; min-width: 0; font-weight: 700; font-size: .88rem; line-height: 1.25; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.tv__lt { font-size: .66rem; color: #bdbbd0; white-space: nowrap; }
/* zoom di bawah bilah atas supaya tidak menimpa logo */
.tv :deep(.leaflet-control-zoom) { margin-top: 96px !important; }
@media (max-width: 900px) { .tv__side { top: auto; height: 52%; } .tv__clock { display: none; } .tv__brand { font-size: 1.6rem; } .tv__veil { background: linear-gradient(0deg, rgba(10,10,18,.95) 0, rgba(10,10,18,.5) 55%, transparent 80%); } }
</style>
