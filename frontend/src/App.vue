<script setup>
import { computed, onBeforeUnmount, onMounted, watch } from 'vue'
import AppHeader from './components/AppHeader.vue'
import SeismoHero from './components/SeismoHero.vue'
import FilterBar from './components/FilterBar.vue'
import MapView from './components/MapView.vue'
import AnalyticsView from './components/AnalyticsView.vue'
import NearbyView from './components/NearbyView.vue'
import EmergencyAlert from './components/EmergencyAlert.vue'
import TvView from './components/TvView.vue'
import { app, checkStatus, clearStaleSelection, ensureLoaded, filters, filtersChanged, initTheme, loadCapabilities, openEvent, pollLatest, selectQuake } from './store.js'
import { initWatcher } from './alerts.js'
import { fmtMag, magStep } from './lib/format.js'

const VIEWS = { peta: MapView, analitik: AnalyticsView, lokasi: NearbyView, tv: TvView }
const TITLES = { peta: 'Peta', analitik: 'Analitik', lokasi: 'Lokasiku', tv: 'Layar penuh' }
const current = computed(() => VIEWS[app.view])

// Rute: #/peta, #/analitik, #/lokasi, dan #/peta/<event_id> untuk tautan langsung ke satu gempa.
function route() {
  const [name, ...rest] = location.hash.replace(/^#\/?/, '').split('/')
  app.view = name in VIEWS ? name : 'peta'
  document.title = `${TITLES[app.view]} | Awas!Gempa`
  if (app.view === 'peta' && rest.length) openEvent(decodeURIComponent(rest.join('/')))
}

let timers = []
let debounce
onMounted(async () => {
  initTheme()
  route()
  window.addEventListener('hashchange', route)
  timers.push(setInterval(() => (app.now = Date.now()), 30000))
  timers.push(setInterval(() => { if (!document.hidden) pollLatest() }, 60000))
  timers.push(setInterval(() => { if (!document.hidden) checkStatus() }, 120000))
  loadCapabilities().then(ensureLoaded)
  pollLatest()
  checkStatus()
  ensureLoaded()
  initWatcher()
})
onBeforeUnmount(() => { timers.forEach(clearInterval); window.removeEventListener('hashchange', route) })

watch(() => app.view, () => { clearStaleSelection(); ensureLoaded() })
watch(filters, () => { clearTimeout(debounce); debounce = setTimeout(filtersChanged, 350) }, { deep: true })

watch(() => app.toast?.id, (id) => { if (id) setTimeout(() => { if (app.toast?.id === id) app.toast = null }, 9000) })
function openToast() {
  const q = app.toast?.quake
  app.toast = null
  if (!q) return
  selectQuake(q)
  location.hash = '#/peta'
}

const dot = (ok) => (ok == null ? 'wait' : ok ? 'ok' : 'down')
</script>

<template>
  <TvView v-if="app.view === 'tv'" />
  <template v-else>
  <a class="skip" href="#main">Lompat ke konten</a>
  <AppHeader />
  <main id="main" class="wrap">
    <SeismoHero />
    <div v-if="app.linkError" class="banner linkerr" role="alert"><span>{{ app.linkError }}</span><button class="btn btn--sm" type="button" @click="app.linkError = null">Tutup</button></div>
    <FilterBar v-if="app.view !== 'lokasi'" />
    <component :is="current" />
  </main>

  <footer class="foot">
    <div class="wrap foot__in">
      <div class="foot__l">
        <p class="foot__brand disp">Awas<b>!</b>Gempa</p>
        <p>Data gempa dari BMKG, diolah pipeline Airflow + MongoDB. Panduan di aplikasi ini bukan peringatan resmi; ikuti selalu informasi BMKG dan BPBD.</p>
        <p class="mono foot__meta">Basis Data Lanjut · Fasilkom UI · kelompok apaya…</p>
      </div>
      <ul class="foot__status mono" aria-label="Status sistem">
        <li :data-s="dot(app.status.health)"><i aria-hidden="true"></i>Backend {{ app.status.health == null ? '…' : app.status.health ? 'hidup' : 'mati' }}</li>
        <li :data-s="dot(app.status.ready)"><i aria-hidden="true"></i>Database {{ app.status.ready == null ? '…' : app.status.ready ? 'siap' : 'belum siap' }}</li>
        <li :data-s="app.pushCapability === true ? 'ok' : 'off'"><i aria-hidden="true"></i>Push server {{ app.pushCapability === null ? 'tidak diketahui' : app.pushCapability ? 'aktif' : 'nonaktif' }}</li>
      </ul>
    </div>
  </footer>
  </template>

  <EmergencyAlert />

  <Transition name="toast">
    <div v-if="app.toast" class="toast panel" role="status">
      <span class="mag" :style="{ background: magStep(app.toast.quake.magnitude).color, color: magStep(app.toast.quake.magnitude).text }">{{ fmtMag(app.toast.quake.magnitude) }}</span>
      <div><strong class="disp">Gempa baru</strong><p>{{ app.toast.quake.region }}</p></div>
      <button class="btn btn--sm btn--primary" type="button" @click="openToast">Lihat</button>
      <button class="btn btn--sm btn--quiet" type="button" aria-label="Tutup" @click="app.toast = null">✕</button>
    </div>
  </Transition>
</template>

<style>
.skip { position: absolute; left: 12px; top: -60px; z-index: 3000; padding: 8px 14px; border-radius: 999px; background: var(--signal); color: #000; font-weight: 800; transition: top 0.15s; }
.skip:focus { top: 10px; }
main.wrap { padding-bottom: 36px; }
.linkerr { margin-top: 14px; }
.foot { margin: 8px clamp(14px, 3vw, 32px) 24px; border-radius: 30px; background: linear-gradient(135deg, #15122a, #0a0a12); color: #bdbbd0; font-size: 0.82rem; box-shadow: var(--shadow); max-width: 1376px; margin-inline: auto; width: calc(100% - 2 * clamp(14px, 3vw, 32px)); }
.foot__in { display: flex; justify-content: space-between; gap: 24px; flex-wrap: wrap; padding-top: 28px; padding-bottom: 30px; }
.foot__l { display: grid; gap: 6px; max-width: 62ch; }
.foot__brand { font-size: 2rem; line-height: 1; color: #f4f2ec; }
.foot__brand b { color: var(--signal); }
.foot__meta { font-size: 0.72rem; letter-spacing: 0.05em; text-transform: uppercase; color: #8f8e88; }
.foot__status { list-style: none; margin: 0; padding: 0; display: grid; gap: 8px; align-content: start; font-size: 0.74rem; letter-spacing: 0.04em; }
.foot__status li { display: flex; align-items: center; gap: 9px; color: #f4f2ec; }
.foot__status i { width: 10px; height: 10px; border-radius: 50%; background: #8f8e88; }
.foot__status [data-s='ok'] i { background: #19c37d; }
.foot__status [data-s='down'] i { background: #e0103a; }
.foot__status [data-s='off'] i { background: transparent; border: 2px solid #8f8e88; }
.toast { position: fixed; z-index: 2000; left: 50%; bottom: 20px; transform: translateX(-50%); display: flex; align-items: center; gap: 12px; padding: 10px 12px 10px 10px; width: min(500px, calc(100% - 24px)); }
.toast { border-radius: 22px; }
.toast strong { font-size: 1.05rem; }
.toast p { font-size: 0.82rem; color: var(--ink-2); line-height: 1.3; display: -webkit-box; -webkit-line-clamp: 1; -webkit-box-orient: vertical; overflow: hidden; }
.toast > div { flex: 1; min-width: 0; }
.toast-enter-active, .toast-leave-active { transition: transform 0.28s cubic-bezier(0.2, 0.9, 0.3, 1.2), opacity 0.22s; }
.toast-enter-from, .toast-leave-to { transform: translate(-50%, 30px); opacity: 0; }
</style>