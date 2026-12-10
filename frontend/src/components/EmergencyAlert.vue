<script setup>
// Layar peringatan darurat: muncul saat pemantau menemukan gempa yang melewati ambang level.
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import Halftone from './Halftone.vue'
import { watcher, dismissAlert } from '../alerts.js'
import { selectQuake } from '../store.js'
import { LEVELS, catalog } from '../lib/risk.js'
import { fmtMag, formatDistance, formatDuration, formatWIB, relativeTime } from '../lib/format.js'

const a = computed(() => watcher.alert)
const lv = computed(() => (a.value ? LEVELS[a.value.level] : null))
const btn = ref(null)

function onKey(e) { if (e.key === 'Escape') dismissAlert() }
watch(a, async (v) => {
  document.removeEventListener('keydown', onKey)
  document.body.style.overflow = v ? 'hidden' : ''
  if (v) {
    document.addEventListener('keydown', onKey)
    await nextTick()
    btn.value?.focus()
  }
})
onBeforeUnmount(() => { document.removeEventListener('keydown', onKey); document.body.style.overflow = '' })

function showOnMap() {
  const q = a.value?.quake
  dismissAlert()
  if (q) { selectQuake(q); location.hash = '#/peta' }
}
</script>

<template>
  <Transition name="alert">
    <div v-if="a" class="ea" :style="{ '--bg': lv.color, '--fg': lv.text }" role="alertdialog" aria-modal="true" aria-labelledby="ea-title" aria-describedby="ea-desc">
      <div class="ea__ht" aria-hidden="true"><Halftone :cols="24" :rows="14" :cell="18" from="br" /></div>
      <div class="ea__inner">
        <p v-if="a.simulated" class="ea__sim">Simulasi untuk uji coba. Ini bukan gempa nyata.</p>
        <p class="ea__lab">{{ a.place }}</p>
        <h2 id="ea-title" class="ea__lv disp">{{ lv.label }}</h2>
        <p id="ea-desc" class="ea__hd">
          Gempa M {{ fmtMag(a.mag) }}, {{ formatDistance(a.km * 1000) }} ke {{ a.dir }} dari {{ a.place }}.
          <template v-if="a.level >= 1">Guncangan diperkirakan sampai sekitar {{ formatDuration(a.eta) }} setelah gempa terjadi.</template>
        </p>
        <p class="ea__meta tnum">{{ a.region || 'Wilayah tidak tercatat' }} · kedalaman {{ Math.round(a.depth) }} km · {{ relativeTime(a.quakeAt, Date.now()) }} ({{ formatWIB(a.quakeAt) }})<template v-if="a.sig"> · perkiraan guncangan SIG {{ a.sig.scale }} ({{ a.sig.name }}), MMI ≈ {{ a.mmi }}</template></p>

        <div class="ea__plan">
          <section v-if="a.plan.during.length" aria-label="Saat guncangan">
            <h3>Saat guncangan</h3>
            <ul><li v-for="t in a.plan.during" :key="t">{{ t }}</li></ul>
          </section>
          <section v-if="a.plan.after.length" aria-label="Setelah berhenti">
            <h3>Setelah berhenti</h3>
            <ul><li v-for="t in a.plan.after" :key="t">{{ t }}</li></ul>
          </section>
          <section v-if="a.tsunami && a.tsunamiAdvice" class="ea__tsu" aria-label="Potensi tsunami">
            <h3>Dekat pantai?</h3>
            <p>{{ a.tsunamiAdvice }}</p>
          </section>
        </div>

        <div class="ea__act">
          <button ref="btn" class="btn ea__ok" type="button" @click="dismissAlert">Saya sudah aman</button>
          <button class="btn ea__ghost" type="button" @click="showOnMap">Lihat di peta</button>
          <a v-if="a.level >= 3" class="btn ea__ghost" href="tel:112">Hubungi 112</a>
        </div>
        <p class="ea__disc">{{ catalog.disclaimer }}</p>
      </div>
    </div>
  </Transition>
</template>

<style scoped>
.ea { position: fixed; inset: 0; z-index: 3000; overflow-y: auto; background: var(--bg); color: var(--fg); display: grid; align-items: center; }
.ea__ht { position: absolute; right: 0; bottom: 0; width: min(60%, 700px); color: color-mix(in srgb, var(--fg) 14%, transparent); pointer-events: none; }
.ea__inner { position: relative; width: min(920px, 100%); margin: 0 auto; padding: clamp(22px, 5vw, 56px) clamp(18px, 5vw, 48px); display: grid; gap: 14px; }
.ea__sim { justify-self: start; padding: 4px 12px; border-radius: 999px; background: color-mix(in srgb, var(--fg) 16%, transparent); font-weight: 800; font-size: 0.82rem; }
.ea__lab { font-weight: 800; font-size: 1rem; opacity: 0.85; }
.ea__lv { font-size: clamp(4.6rem, 18vw, 11rem); font-variation-settings: 'wdth' 62; font-weight: 900; line-height: 0.9; margin: -2px 0 10px; padding-bottom: 0.06em; }
.ea__hd { font-weight: 750; font-size: clamp(1.1rem, 2.4vw, 1.5rem); line-height: 1.25; max-width: 40ch; }
.ea__meta { font-size: 0.86rem; font-weight: 600; opacity: 0.85; }
.ea__plan { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 14px 28px; margin-top: 8px; padding-top: 16px; border-top: 3px solid var(--fg); }
.ea__plan h3 { font-weight: 800; font-variation-settings: 'wdth' 76; font-size: 1.3rem; line-height: 1; margin-bottom: 8px; }
.ea__plan ul { margin: 0; padding-left: 1.1rem; display: grid; gap: 6px; font-weight: 600; font-size: 1rem; }
.ea__plan p { font-weight: 600; }
.ea__tsu { padding: 12px 16px; border-radius: 18px; background: color-mix(in srgb, var(--fg) 12%, transparent); }
.ea__act { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 6px; }
.ea .btn { border-radius: 999px; min-height: 50px; padding: 8px 22px; font-size: 0.95rem; border-color: var(--fg); color: var(--fg); background: transparent; box-shadow: none; }
.ea .btn:hover { background: var(--fg); color: var(--bg); }
.ea .btn.ea__ok,
.ea .btn.ea__ghost { background: transparent; color: var(--fg); }
.ea .btn.ea__ok:hover,
.ea .btn.ea__ghost:hover,
.ea .btn.ea__ok:active,
.ea .btn.ea__ghost:active { background: var(--fg); color: var(--bg); }
.ea .btn:focus-visible { outline: 3px solid var(--fg); outline-offset: 3px; }
.ea__disc { font-size: 0.76rem; opacity: 0.85; max-width: 70ch; }

/* Satu momen: layar "menghantam" masuk. Tidak ada gerak lain yang berulang. */
.alert-enter-active { animation: slam 0.34s cubic-bezier(0.2, 0.9, 0.2, 1); }
.alert-leave-active { transition: opacity 0.18s ease; }
.alert-leave-to { opacity: 0; }
@keyframes slam { from { transform: scale(1.04); opacity: 0; } }
</style>
