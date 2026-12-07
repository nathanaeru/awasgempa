<script setup>
import { computed } from 'vue'
import { app, setTheme } from '../store.js'
import { watcher } from '../alerts.js'
import { relativeTime } from '../lib/format.js'

const tabs = [
  { id: 'peta', n: '01', label: 'Peta' },
  { id: 'analitik', n: '02', label: 'Analitik' },
  { id: 'lokasi', n: '03', label: 'Lokasiku' },
]
const watching = computed(() => watcher.enabled)
</script>

<template>
  <header class="top">
    <div class="wrap"><div class="top__row">
      <a class="brand" href="#/peta" aria-label="Awas!Gempa, ke halaman peta">
        <svg class="brand__mark" viewBox="0 0 64 64" aria-hidden="true">
          <rect width="64" height="64" fill="#f2d100" />
          <path class="brand__wave" d="M4 36h11l5-10 6 24 7-38 7 30 5-6h15" fill="none" stroke="#000" stroke-width="5.5" stroke-linecap="square" />
        </svg>
        <span class="brand__name disp">Awas<b>!</b>Gempa</span>
      </a>

      <nav class="nav" aria-label="Halaman">
        <a v-for="t in tabs" :key="t.id" :href="`#/${t.id}`" :aria-current="app.view === t.id ? 'page' : undefined"><small class="mono">{{ t.n }}</small>{{ t.label }}</a>
      </nav>

      <div class="top__right">
        <a v-if="watching" class="guard" href="#/lokasi" title="Pemantauan otomatis aktif. Buka untuk mengatur."><i aria-hidden="true"></i>Pantau aktif</a>
        <span class="live mono" :title="app.latestAt ? 'Data diperiksa otomatis tiap 60 detik' : ''">
          <i :class="{ on: app.latestAt }" aria-hidden="true"></i>
          {{ app.latestAt ? `diperiksa ${relativeTime(app.latestAt, app.now)}` : 'menghubungkan…' }}
        </span>
        <a class="theme tvbtn" href="#/tv" title="Mode layar penuh (presentasi)" aria-label="Mode layar penuh"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/></svg></a>
        <button class="theme" type="button" :aria-label="app.theme === 'dark' ? 'Ganti ke tema terang' : 'Ganti ke tema gelap'" @click="setTheme(app.theme === 'dark' ? 'light' : 'dark')">
          <svg v-if="app.theme === 'dark'" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="square" aria-hidden="true"><circle cx="12" cy="12" r="4.5"/><path d="M12 2v2.5M12 19.5V22M4.2 4.2l1.8 1.8M18 18l1.8 1.8M2 12h2.5M19.5 12H22M4.2 19.8L6 18M18 6l1.8-1.8"/></svg>
          <svg v-else viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="square" aria-hidden="true"><path d="M20.5 14.5A8.5 8.5 0 0 1 9.5 3.5a8.5 8.5 0 1 0 11 11z"/></svg>
        </button>
      </div>
    </div></div>
  </header>
</template>

<style scoped>
.top { position: sticky; top: 0; z-index: 1000; padding-top: 12px; pointer-events: none; }
.top .wrap { pointer-events: none; }
.top__row {
  pointer-events: auto; position: relative; display: flex; align-items: center; gap: 18px; padding: 8px 10px 8px 14px; border-radius: 999px; overflow: hidden;
  background: color-mix(in srgb, #0d0c14 88%, transparent); backdrop-filter: blur(16px) saturate(1.4); color: #f4f2ec;
  box-shadow: 0 18px 40px -18px rgba(20, 10, 60, 0.6), inset 0 0 0 1px rgba(255, 255, 255, 0.08);
}
.top__row::after { content: ''; position: absolute; left: 24px; right: 24px; bottom: 0; height: 3px; border-radius: 3px; background: var(--ramp); opacity: .9; }
.brand { display: flex; align-items: center; gap: 10px; text-decoration: none; color: #f4f2ec; }
.brand__mark { width: 36px; height: 36px; display: block; border-radius: 12px; }
.brand__wave { stroke-dasharray: 150; stroke-dashoffset: 150; animation: draw 1.3s 0.2s ease forwards; }
@keyframes draw { to { stroke-dashoffset: 0; } }
.brand__name { font-size: 1.55rem; line-height: 1; }
.brand__name b { color: #f2d100; }
.nav { display: flex; gap: 4px; margin-left: 6px; padding: 4px; border-radius: 999px; background: rgba(255, 255, 255, 0.07); }
.nav a { display: flex; align-items: baseline; gap: 7px; padding: 7px 16px; border-radius: 999px; text-decoration: none; color: #bdbbd0; font-weight: 700; font-size: 0.88rem; transition: color .15s ease, background .2s ease; }
.nav a small { font-size: 0.62rem; opacity: 0.6; }
.nav a:hover { color: #fff; background: rgba(255, 255, 255, 0.08); }
.nav a[aria-current='page'] { background: #f2d100; color: #000; box-shadow: 0 6px 16px -6px rgba(242, 209, 0, 0.7); }
.top__right { margin-left: auto; display: flex; align-items: center; gap: 12px; }
.guard { display: inline-flex; align-items: center; gap: 8px; padding: 5px 12px; border-radius: 999px; background: rgba(25, 195, 125, 0.14); color: #3ee59d; font-size: 0.74rem; font-weight: 700; text-decoration: none; white-space: nowrap; }
.guard i { width: 8px; height: 8px; border-radius: 50%; background: #19c37d; animation: beat 1.8s ease-in-out infinite; }
.live { display: inline-flex; align-items: center; gap: 8px; font-size: 0.68rem; font-weight: 600; color: #9b99b0; letter-spacing: .03em; white-space: nowrap; }
.live i { width: 8px; height: 8px; border-radius: 50%; background: #77758a; }
.live i.on { background: #25c2b0; animation: beat 2s ease-in-out infinite; }
@keyframes beat { 0%, 100% { box-shadow: 0 0 0 0 rgba(37, 194, 176, 0.7); } 50% { box-shadow: 0 0 0 6px rgba(37, 194, 176, 0); } }
.theme { display: grid; place-items: center; width: 38px; height: 38px; padding: 0; border-radius: 50%; background: rgba(255, 255, 255, 0.08); color: #f4f2ec; border: 0; transition: background .15s ease, transform .2s ease; }
.tvbtn { text-decoration: none; }
.theme:hover { background: #f2d100; color: #000; transform: rotate(18deg); }
@media (max-width: 1100px) { .live { display: none; } }
@media (max-width: 760px) {
  .top__row { flex-wrap: wrap; gap: 8px 12px; border-radius: 26px; padding: 10px 12px 12px; }
  .brand__name { font-size: 1.35rem; }
  .nav { order: 3; width: 100%; margin-left: 0; }
  .nav a { flex: 1; justify-content: center; padding: 8px 4px; }
  .guard { display: none; }
}
</style>
