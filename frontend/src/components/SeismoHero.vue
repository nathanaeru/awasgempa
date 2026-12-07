<script setup>
// Seismograf hidup: garis bergulir terus, dan melonjak setiap ada gempa baru
// (atau saat kursor melewati gempa di daftar). Tinggi lonjakan mengikuti magnitudo.
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Halftone from './Halftone.vue'
import { app, selectQuake } from '../store.js'
import { depthStep, fmtMag, formatWIB, magStep, relativeTime } from '../lib/format.js'

const box = ref(null)
const canvas = ref(null)
const RAMP = ['#25C2B0', '#86D13B', '#F2D100', '#FF7A00', '#E0103A', '#7A1CFF']
const SPEED = 90 // px per detik

let ctx, W = 0, H = 0, samples = new Float32Array(0)
let raf = 0, last = 0, acc = 0, scroll = 0, noise = 0, tremorAt = 0, ro
const spikes = []
const reduce = typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

function addSpike(mag, delay = 0) {
  const m = Math.max(0.5, mag)
  spikes.push({ t0: performance.now() + delay, amp: Math.min(1, Math.pow(m / 7.5, 1.35)) + 0.05, freq: 6 + Math.random() * 4, tau: 0.45 + m * 0.13 })
  if (spikes.length > 8) spikes.shift()
}

function signal(now) {
  noise = noise * 0.97 + (Math.random() - 0.5) * 0.03
  let v = noise + 0.012 * Math.sin(now / 420)
  for (let i = spikes.length - 1; i >= 0; i--) {
    const s = spikes[i]
    const t = (now - s.t0) / 1000
    if (t < 0) continue
    if (t > s.tau * 6) { spikes.splice(i, 1); continue }
    v += s.amp * Math.exp(-t / s.tau) * Math.sin(2 * Math.PI * s.freq * t) * (1 - Math.exp(-t / 0.04))
  }
  return v
}

function resize() {
  if (!box.value || !canvas.value) return
  const r = box.value.getBoundingClientRect()
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  W = Math.max(40, Math.floor(r.width)); H = Math.max(60, Math.floor(r.height))
  canvas.value.width = W * dpr; canvas.value.height = H * dpr
  canvas.value.style.width = `${W}px`; canvas.value.style.height = `${H}px`
  ctx = canvas.value.getContext('2d')
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  samples = new Float32Array(W + 1)
  if (reduce) { // satu bingkai statis: lonjakan terakhir di dekat ujung kanan
    const mag = app.latest?.magnitude ?? 4
    const amp = Math.min(1, Math.pow(Math.max(mag, 0.5) / 7.5, 1.35)) + 0.05
    for (let x = 0; x <= W; x++) {
      const t = Math.max(0, (x - W * 0.62) / SPEED)
      samples[x] = x < W * 0.62 ? (Math.random() - 0.5) * 0.03 : amp * Math.exp(-t / 0.9) * Math.sin(2 * Math.PI * 7 * t)
    }
    draw(0)
  }
}

function draw(now) {
  if (!ctx) return
  ctx.clearRect(0, 0, W, H)
  const mid = H / 2
  // kisi waktu yang ikut bergulir
  ctx.lineWidth = 1
  ctx.strokeStyle = 'rgba(255,255,255,0.05)'
  ctx.beginPath()
  const off = scroll % 60
  for (let x = -off; x < W; x += 60) { ctx.moveTo(Math.round(x) + 0.5, 0); ctx.lineTo(Math.round(x) + 0.5, H) }
  for (const f of [0.25, 0.5, 0.75]) { ctx.moveTo(0, Math.round(H * f) + 0.5); ctx.lineTo(W, Math.round(H * f) + 0.5) }
  ctx.stroke()

  const g = ctx.createLinearGradient(0, 0, W, 0)
  RAMP.forEach((c, i) => g.addColorStop(i / (RAMP.length - 1), c))
  const amp = H * 0.44
  ctx.lineJoin = 'round'; ctx.lineCap = 'round'
  ctx.lineWidth = 2.6
  ctx.strokeStyle = g
  ctx.shadowColor = 'rgba(242, 209, 0, 0.5)'
  ctx.shadowBlur = 10
  ctx.beginPath()
  for (let x = 0; x <= W; x++) {
    const y = mid - samples[x] * amp
    x === 0 ? ctx.moveTo(x, y) : ctx.lineTo(x, y)
  }
  ctx.stroke()
  ctx.shadowBlur = 0
  // kepala garis (titik "sekarang")
  const hy = mid - samples[W] * amp
  const mag = app.latest?.magnitude ?? 3
  ctx.fillStyle = magStep(mag).color
  ctx.beginPath(); ctx.arc(W - 3, hy, 4.5, 0, Math.PI * 2); ctx.fill()
  if (!reduce) {
    const k = ((now / 1000) % 1.6) / 1.6
    ctx.strokeStyle = magStep(mag).color
    ctx.globalAlpha = 1 - k
    ctx.lineWidth = 2
    ctx.beginPath(); ctx.arc(W - 3, hy, 4.5 + k * 14, 0, Math.PI * 2); ctx.stroke()
    ctx.globalAlpha = 1
  }
}

function frame(now) {
  raf = requestAnimationFrame(frame)
  const dt = Math.min(0.05, (now - (last || now)) / 1000)
  last = now
  acc += dt * SPEED
  let n = Math.floor(acc)
  acc -= n
  if (n > 0 && samples.length) {
    n = Math.min(n, samples.length - 1)
    samples.copyWithin(0, n)
    for (let i = 0; i < n; i++) samples[samples.length - n + i] = signal(now - ((n - 1 - i) / SPEED) * 1000)
    scroll += n
  }
  if (now > tremorAt) { addSpike(1.1 + Math.random() * 1.2); tremorAt = now + 5000 + Math.random() * 5000 }
  draw(now)
}

onMounted(() => {
  resize()
  ro = new ResizeObserver(resize)
  ro.observe(box.value)
  tremorAt = performance.now() + 2500
  if (!reduce) raf = requestAnimationFrame(frame)
})
onBeforeUnmount(() => { cancelAnimationFrame(raf); ro?.disconnect() })

watch(() => app.pulse.t, () => addSpike(app.pulse.mag))
watch(() => app.latest?.event_id, (id, old) => { if (id && !old) addSpike(app.latest.magnitude, 500) })

const q = computed(() => app.latest)
const step = computed(() => (q.value ? magStep(q.value.magnitude) : null))
function open() {
  if (!q.value) return
  selectQuake(q.value)
  location.hash = '#/peta'
}
</script>

<template>
  <section class="hero" aria-label="Gempa terbaru" :style="{ '--c': step ? step.color : '#25C2B0' }">
    <div class="hero__rip" aria-hidden="true" :style="{ '--c': step ? step.color : '#25C2B0' }"><i></i><i></i><i></i><i></i></div>
    <div class="hero__ht" aria-hidden="true"><Halftone :cols="26" :rows="12" :cell="16" from="tr" /></div>
    <div class="hero__card">
      <div class="hero__tags">
        <span class="chip chip--signal">Indonesia Earthquake Dashboard</span>
        <p class="hero__label mono"><i aria-hidden="true"></i>Gempa terbaru</p>
      </div>
      <template v-if="q">
        <div class="hero__main">
          <span class="hero__num disp" :style="{ color: step.color }" :aria-label="`Magnitudo ${fmtMag(q.magnitude)}`">{{ fmtMag(q.magnitude) }}</span>
          <div class="hero__text">
            <p class="hero__region">{{ q.region || 'Wilayah tidak tercatat' }}</p>
            <p class="hero__meta mono tnum">{{ relativeTime(q.datetime, app.now) }} · {{ Math.round(q.depth_km) }} km ({{ depthStep(q.depth_km).name.toLowerCase() }})</p>
            <p class="hero__meta mono tnum">{{ formatWIB(q.datetime) }}</p>
          </div>
        </div>
        <button class="btn btn--sm hero__btn" type="button" @click="open">Lihat di peta →</button>
      </template>
      <template v-else>
        <div class="hero__main">
          <span class="hero__num disp skeleton" style="color: transparent; background: rgba(255,255,255,0.1)">0.0</span>
          <div class="hero__text">
            <p class="hero__region">{{ app.latestAt ? 'Belum ada data gempa 30 hari terakhir.' : 'Menunggu data dari server…' }}</p>
            <p class="hero__meta mono">Pastikan backend dan ETL sudah berjalan.</p>
          </div>
        </div>
      </template>
    </div>
    <div ref="box" class="hero__trace" role="img" aria-label="Seismograf animasi; lonjakan mengikuti magnitudo gempa terbaru">
      <canvas ref="canvas"></canvas>
    </div>
  </section>
</template>

<style scoped>
.hero {
  position: relative; display: flex; align-items: stretch; margin-top: 14px; min-height: 196px; overflow: hidden; color: #f4f2ec; border-radius: 34px;
  background: radial-gradient(620px 340px at 14% 45%, color-mix(in srgb, var(--c) 30%, transparent), transparent 70%), linear-gradient(135deg, #15122a 0%, #0a0a12 70%);
  box-shadow: 0 30px 60px -30px rgba(30, 10, 90, 0.7), inset 0 0 0 1px rgba(255, 255, 255, 0.08);
}
.hero__rip { position: absolute; left: 110px; top: 50%; width: 0; height: 0; pointer-events: none; }
.hero__rip i { position: absolute; left: -180px; top: -180px; width: 360px; height: 360px; border-radius: 50%; border: 2px solid var(--c); opacity: 0; animation: ripple 5.6s cubic-bezier(.2,.6,.3,1) infinite; }
.hero__rip i:nth-child(2) { animation-delay: 1.4s; } .hero__rip i:nth-child(3) { animation-delay: 2.8s; } .hero__rip i:nth-child(4) { animation-delay: 4.2s; }
@keyframes ripple { 0% { transform: scale(.15); opacity: .7; } 100% { transform: scale(1.5); opacity: 0; } }
.hero__ht { position: absolute; top: 0; right: 0; width: min(52%, 640px); color: rgba(244, 242, 236, 0.12); pointer-events: none; }
.hero__card { position: relative; flex: 0 1 580px; padding: 20px 28px 22px; display: grid; align-content: space-between; gap: 12px; z-index: 1; }
.hero__tags { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 14px; }
.hero__label { display: flex; align-items: center; gap: 8px; font-size: 0.72rem; font-weight: 700; letter-spacing: 0.06em; text-transform: uppercase; color: #bdbbd0; }
.hero__label i { width: 9px; height: 9px; border-radius: 50%; background: #ff4d6d; animation: beat 1.6s ease-in-out infinite; }
@keyframes beat { 0%, 100% { box-shadow: 0 0 0 0 rgba(255, 77, 109, 0.8); } 50% { box-shadow: 0 0 0 7px rgba(255, 77, 109, 0); } }
.hero__main { display: flex; gap: 22px; align-items: center; }
.hero__num { flex: none; font-size: clamp(4.6rem, 9vw, 6.6rem); line-height: 0.82; letter-spacing: -0.03em; font-variant-numeric: tabular-nums; min-width: 1.9ch; text-shadow: 0 0 60px color-mix(in srgb, var(--c) 70%, transparent); animation: rise .7s cubic-bezier(.2,.8,.2,1) both; }
.hero__num.skeleton { border-radius: 16px; }
.hero__text { min-width: 0; display: grid; gap: 5px; }
.hero__region { font-weight: 800; font-size: 1.25rem; line-height: 1.2; letter-spacing: -0.01em; display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.hero__meta { font-size: 0.76rem; color: #bdbbd0; }
.hero__btn { justify-self: start; background: #f4f2ec; color: #000; border: 0; box-shadow: 0 12px 26px -12px rgba(255, 255, 255, 0.5); }
.hero__trace { flex: 1; min-width: 0; position: relative; }
.hero__trace::before { content: ''; position: absolute; inset: 0; pointer-events: none; background: linear-gradient(90deg, #0d0c18 0, transparent 24%); z-index: 1; }
.hero__trace canvas { position: absolute; inset: 0; display: block; }
@keyframes rise { from { opacity: 0; transform: translateY(10px); } }
@media (max-width: 860px) {
  .hero { flex-direction: column; border-radius: 28px; }
  .hero__card { flex-basis: auto; }
  .hero__rip { left: 90px; top: 38%; }
  .hero__trace { height: 130px; flex: none; }
  .hero__trace::before { display: none; }
}
</style>
