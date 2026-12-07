<script setup>
// Panel "Pantau otomatis": tracking GPS, ambang peringatan, notifikasi sistem, simulasi, dan riwayat.
import { computed, ref } from 'vue'
import { app } from '../store.js'
import {
  checkNow, clearLog, me, registerDevice, requestNotifPermission, sendTestNotification, server, setMinLevel, setRadius, simulate,
  startMonitor, startTracking, stopMonitor, stopTracking, unregisterDevice, watcher,
} from '../alerts.js'
import { LEVELS } from '../lib/risk.js'
import { fmtMag, formatDistance, relativeTime } from '../lib/format.js'

const testMsg = ref('')
const serverPush = computed(() => app.capabilities?.location_notifications === true)
const targetCount = computed(() => watcher.places.length + (watcher.live && watcher.gps.lat != null ? 1 : 0))
const canStart = computed(() => watcher.places.length > 0 || watcher.live)
const secure = typeof window !== 'undefined' && window.isSecureContext
const notifLabel = computed(() => ({
  granted: 'Notifikasi sistem aktif', denied: 'Notifikasi diblokir di browser', default: 'Notifikasi belum diizinkan', unsupported: 'Browser ini tidak mendukung notifikasi',
}[watcher.notif]))

function toggleMonitor() { watcher.enabled ? stopMonitor() : startMonitor() }
function toggleLive() { watcher.live ? stopTracking() : startTracking() }
async function enableNotif() {
  const p = await requestNotifPermission()
  if (p === 'granted') testMsg.value = (await sendTestNotification()) ? 'Notifikasi uji terkirim. Cek bilah notifikasi perangkatmu.' : ''
}
async function testNotif() { testMsg.value = (await sendTestNotification()) ? 'Notifikasi uji terkirim.' : 'Izinkan notifikasi dulu.' }
const LV_OPTS = [{ v: 1, label: 'Perhatian' }, { v: 2, label: 'Waspada' }, { v: 3, label: 'Bahaya' }]
</script>

<template>
  <section class="wp panel" aria-label="Pantau otomatis">
    <header class="wp__head">
      <div>
        <h2 class="panel-title">Pantau otomatis</h2>
        <p class="h-sub">Cek tempat tersimpan dan lokasi GPS-mu tiap 60 detik. Kalau ada gempa yang melewati ambang, layar peringatan muncul dan notifikasi dikirim.</p>
      </div>
      <button class="sw" type="button" role="switch" :aria-checked="watcher.enabled" :disabled="!canStart && !watcher.enabled" @click="toggleMonitor">
        <span class="sw__t">{{ watcher.enabled ? 'Aktif' : 'Mati' }}</span><i aria-hidden="true"></i>
      </button>
    </header>

    <p v-if="!canStart && !watcher.enabled" class="note">Simpan satu tempat (kartu Tempat tersimpan), atau nyalakan pelacakan GPS, supaya ada yang dipantau.</p>

    <div class="wp__grid">
      <div class="blk">
        <h3>Yang dipantau</h3>
        <ul class="targets">
          <li v-for="p in watcher.places" :key="p.id"><i class="sq" aria-hidden="true"></i>{{ p.name }}</li>
          <li v-if="watcher.live"><i class="dot" aria-hidden="true"></i>
            <template v-if="watcher.gps.lat != null">Lokasi GPS saya <small class="muted tnum">±{{ watcher.gps.accuracy }} m · {{ relativeTime(watcher.gps.at, app.now) }}</small></template>
            <template v-else>{{ watcher.gps.asking ? 'Mencari sinyal GPS…' : 'Menunggu GPS' }}</template>
          </li>
          <li v-if="!targetCount && !watcher.gps.asking" class="muted">Belum ada.</li>
        </ul>
        <label class="tg">
          <input type="checkbox" :checked="watcher.live" :disabled="!secure" @change="toggleLive" />
          <span><b>Ikuti GPS saat saya berpindah</b><small class="muted">Memperbarui posisi bila bergeser lebih dari 0,5 km. Posisi tidak disimpan.</small></span>
        </label>
        <p v-if="watcher.gps.error" class="err" role="alert">{{ watcher.gps.error }}</p>
        <p v-if="!secure" class="err">GPS butuh HTTPS atau http://localhost.</p>
      </div>

      <div class="blk">
        <h3>Kapan memberi peringatan</h3>
        <div class="field">Level terendah
          <div class="seg" role="group" aria-label="Level terendah">
            <button v-for="o in LV_OPTS" :key="o.v" type="button" :aria-pressed="watcher.minLevel === o.v" @click="setMinLevel(o.v)">{{ o.label }}</button>
          </div>
        </div>
        <label class="field">Radius pantau: <b class="tnum">{{ watcher.radiusKm }} km</b>
          <input type="range" min="50" max="500" step="50" :value="watcher.radiusKm" @input="setRadius(Number($event.target.value))" />
        </label>
        <p class="muted small">Peringatan memakai matriks jarak dan magnitudo yang sama dengan status di atas.</p>
      </div>

      <div class="blk">
        <h3>Notifikasi</h3>
        <p class="ns" :data-s="watcher.notif"><i aria-hidden="true"></i>{{ notifLabel }}</p>
        <div class="btnrow">
          <button v-if="watcher.notif === 'default'" class="btn btn--sm btn--primary" type="button" @click="enableNotif">Izinkan notifikasi</button>
          <button v-if="watcher.notif === 'granted'" class="btn btn--sm" type="button" @click="testNotif">Kirim notifikasi uji</button>
        </div>
        <p v-if="watcher.notif === 'denied'" class="muted small">Buka pengaturan situs di browser, izinkan notifikasi untuk situs ini, lalu muat ulang.</p>
        <p v-if="testMsg" class="muted small" role="status">{{ testMsg }}</p>
        <template v-if="serverPush">
          <p class="muted small">Server siap menerima pendaftaran perangkat untuk push saat aplikasi tertutup.</p>
          <button v-if="!server.registered" class="btn btn--sm" type="button" :disabled="server.busy" @click="registerDevice">{{ server.busy ? 'Mendaftar…' : 'Daftarkan perangkat ke server' }}</button>
          <button v-else class="btn btn--sm" type="button" :disabled="server.busy" @click="unregisterDevice">Batalkan pendaftaran</button>
          <p v-if="server.registered" class="muted small" role="status">Perangkat terdaftar di server.</p>
          <p v-if="server.error" class="err" role="alert">{{ server.error }}</p>
        </template>
        <p v-else class="muted small">Notifikasi bekerja selama tab atau aplikasi ini masih terbuka. Push ke perangkat yang sudah tertutup menunggu backend FCM (server belum mengaktifkannya).</p>
      </div>
    </div>

    <div v-if="watcher.enabled" class="status" role="status">
      <span class="status__t tnum">
        <template v-if="watcher.checking">Memeriksa…</template>
        <template v-else-if="watcher.lastCheckAt">Terakhir diperiksa {{ relativeTime(watcher.lastCheckAt, app.now) }}</template>
        <template v-else>Belum diperiksa</template>
      </span>
      <button class="btn btn--sm" type="button" :disabled="watcher.checking" @click="checkNow">Periksa sekarang</button>
    </div>
    <p v-if="watcher.error" class="err" role="alert">{{ watcher.error }}</p>

    <div class="sim">
      <div>
        <h3>Uji coba sistem</h3>
        <p class="muted small">Buat gempa tiruan di barat daya {{ me.loc ? me.loc.label : 'lokasimu' }} untuk melihat layar peringatan dan notifikasi. Tidak dikirim ke server.</p>
      </div>
      <div class="btnrow">
        <button v-for="l in [1, 2, 3]" :key="l" class="btn btn--sm" type="button" :style="{ background: LEVELS[l].color, color: LEVELS[l].text, border: 0 }" @click="simulate(l)">Simulasi {{ LEVELS[l].label }}</button>
      </div>
    </div>

    <div class="log">
      <header class="log__h"><h3>Riwayat peringatan</h3><button v-if="watcher.log.length" class="btn btn--quiet btn--sm" type="button" @click="clearLog">Hapus</button></header>
      <p v-if="!watcher.log.length" class="muted small">Belum ada peringatan. Peringatan nyata dan simulasi akan tercatat di sini.</p>
      <ul v-else>
        <li v-for="e in watcher.log" :key="e.id + e.at">
          <span class="lvdot" :style="{ background: LEVELS[e.level].color, color: LEVELS[e.level].text }">{{ LEVELS[e.level].label }}</span>
          <span class="log__b">M {{ fmtMag(e.mag) }}, {{ formatDistance(e.km * 1000) }} dari {{ e.place }}<small class="muted">{{ e.region }}</small></span>
          <span class="muted small tnum">{{ relativeTime(e.at, app.now) }}<template v-if="e.simulated"> · simulasi</template></span>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.wp { padding: 22px 24px; display: grid; gap: 18px; }
.wp__head { display: flex; justify-content: space-between; gap: 16px; align-items: flex-start; }
.wp h3 { font-size: 1.05rem; line-height: 1.1; margin-bottom: 8px; }
.wp__grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(250px, 1fr)); gap: 0; border: 1px solid var(--line); border-radius: 18px; overflow: hidden; }
.blk { display: grid; gap: 10px; align-content: start; padding: 14px 16px; border-right: 1px solid var(--line); }
.blk:last-child { border-right: 0; }
.small { font-size: 0.8rem; }
.err { color: #e0103a; font-weight: 700; font-size: 0.84rem; }
[data-theme='dark'] .err { color: #ff6b88; }
.note { font-size: 0.86rem; font-weight: 600; padding: 8px 12px; border-radius: 14px; background: color-mix(in srgb, #f2d100 18%, var(--surface)); }

.sw { flex: none; display: inline-flex; align-items: center; gap: 10px; padding: 4px 4px 4px 12px; border: 1.5px solid var(--rule); border-radius: 999px; background: var(--surface); font-weight: 800; font-size: 0.86rem; }
.sw i { width: 34px; height: 24px; border-radius: 999px; background: var(--surface-2); border: 1.5px solid var(--rule); position: relative; transition: background 0.15s ease; }
.sw i::after { content: ''; position: absolute; left: 2px; top: 2px; width: 17px; height: 17px; border-radius: 50%; background: var(--ink); transition: transform 0.15s ease; }
.sw[aria-checked='true'] i { background: #19c37d; }
.sw[aria-checked='true'] i::after { transform: translateX(10px); background: #000; }
.sw[disabled] { opacity: 0.5; cursor: not-allowed; }

.targets { list-style: none; margin: 0; padding: 0; display: grid; gap: 6px; font-weight: 650; font-size: 0.9rem; }
.targets li { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.sq { width: 10px; height: 10px; background: var(--ink); transform: rotate(45deg); flex: none; }
.dot { width: 10px; height: 10px; border-radius: 50%; background: #0a5cff; flex: none; }
.tg { display: flex; gap: 10px; align-items: flex-start; font-size: 0.86rem; cursor: pointer; }
.tg input { width: 18px; height: 18px; margin-top: 2px; accent-color: var(--ink); flex: none; }
.tg span { display: grid; gap: 1px; }
.tg small { font-size: 0.76rem; }
.field input[type='range'] { padding: 0; min-height: 26px; accent-color: var(--ink); border: 0; background: transparent; }
.field b { color: var(--ink); }
.ns { display: flex; align-items: center; gap: 8px; font-weight: 750; font-size: 0.9rem; }
.ns i { width: 10px; height: 10px; border-radius: 50%; background: var(--ink-3); flex: none; }
.ns[data-s='granted'] i { background: #1faa6b; }
.ns[data-s='denied'] i { background: #e0103a; }
.btnrow { display: flex; flex-wrap: wrap; gap: 8px; }

.status { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; font-size: 0.86rem; font-weight: 650; }
.sim { display: flex; justify-content: space-between; gap: 12px 24px; align-items: center; flex-wrap: wrap; padding: 12px 14px; background: var(--surface-2); border-radius: 18px; }
.log__h { display: flex; justify-content: space-between; align-items: center; }
.log__h h3 { margin: 0; }
.log ul { list-style: none; margin: 8px 0 0; padding: 0; display: grid; max-height: 260px; overflow-y: auto; scrollbar-width: thin; }
.log li { display: flex; gap: 10px; align-items: center; padding: 8px 0; border-bottom: 1px solid var(--line); font-size: 0.86rem; font-weight: 650; }
.lvdot { flex: none; min-width: 74px; text-align: center; padding: 2px 8px; border-radius: 3px; font-size: 0.74rem; font-weight: 800; }
.log__b { display: grid; flex: 1; min-width: 0; line-height: 1.3; }
.log__b small { font-weight: 500; font-size: 0.78rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
@media (max-width: 640px) { .blk { border-right: 0; border-bottom: 1px solid var(--line); } .blk:last-child { border-bottom: 0; } .wp__head { flex-direction: column; } }
</style>
