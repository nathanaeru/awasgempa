<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { push, watcher, webPush } from '../alerts.js'
import { app } from '../store.js'

const emit = defineEmits(['prepare-place'])
const pick = ref('')
const minMag = ref(5)
const agree = ref(false)
const status = ref(null)
const mags = [5, 5.5, 6, 6.5, 7, 7.5, 8]
const available = computed(() => app.pushCapability === true)
const selected = computed(() => watcher.places.find(p => p.id === pick.value))
const canConfigure = computed(() => available.value && push.supported && push.perm !== 'denied' && push.status !== 'cleanup')
const canEnable = computed(() => canConfigure.value && !push.busy && !!selected.value && agree.value && (!push.placeId || push.placeId === pick.value))
const label = computed(() => ({
  idle: 'Belum aktif', pending: 'Sedang mendaftar', active: 'Aktif', error: 'Perlu diperiksa',
  removing: 'Sedang mencabut', cleanup: 'Pencabutan belum selesai',
}[push.status]))
const next = computed(() => {
  if (!selected.value) return 'Pilih satu tempat untuk melanjutkan.'
  if (!agree.value) return 'Centang persetujuan untuk melanjutkan.'
  return push.perm === 'default' ? 'Setelah menekan tombol, pilih Izinkan jika browser meminta izin.' : 'Notifikasi browser sudah diizinkan.'
})

onMounted(webPush.refresh)
watch([() => push.identity, () => push.revision], ([id]) => {
  pick.value = id ? push.placeId ?? '' : ''
  minMag.value = id ? (push.acknowledged ?? push.proposed)?.min_magnitude ?? 5 : 5
  agree.value = false
}, { flush: 'sync', immediate: true })

async function activate() {
  if (!canEnable.value) return
  status.value?.focus({ preventScroll: true })
  await webPush.enable(pick.value, minMag.value)
}
async function revoke() {
  if (push.busy) return
  status.value?.focus({ preventScroll: true })
  await webPush.revoke()
}
</script>

<template>
  <section v-if="available || push.placeId" class="panel wpush" aria-labelledby="push-title">
    <header>
      <h2 id="push-title" class="panel-title">Notifikasi saat tab ditutup</h2>
      <p class="h-sub">Terima info gempa BMKG di sekitar satu tempat tersimpan. Ini bukan peringatan dini, dan pengiriman tidak dijamin.</p>
    </header>
    <div ref="status" class="wpush__status" role="status" tabindex="-1">
      <strong>{{ label }}</strong>
      <p v-if="push.msg">{{ push.msg }}</p>
      <p v-if="push.busy && push.status === 'idle'">Menunggu izin atau menyiapkan langganan…</p>
      <p v-if="push.acknowledged">Terakhir dikonfirmasi: {{ selected?.name ?? 'tempat tidak tersedia' }}, M {{ push.acknowledged.min_magnitude }} ke atas, radius {{ push.acknowledged.radius_km }} km.</p>
    </div>
    <a v-if="push.needsPilot" class="btn btn--sm wpush__jump" href="/__pilot" target="_blank" rel="noopener">Masuk ke pilot (tab baru)</a>
    <p v-if="!available" class="wpush__hint">Pendaftaran baru sedang ditutup. Langganan lama masih bisa dicabut.</p>
    <p v-else-if="!push.supported" class="wpush__hint">Browser ini tidak mendukung notifikasi saat tab ditutup.</p>
    <p v-else-if="push.perm === 'denied'" class="wpush__hint">Buka pengaturan situs di browser, izinkan notifikasi untuk situs ini, lalu muat ulang.</p>
    <p v-else-if="push.placeId && !selected" class="wpush__hint">Tempat langganan sudah tidak ada. Cabut langganan sebelum memilih tempat lain.</p>
    <div v-else-if="canConfigure && !watcher.places.length" class="wpush__empty">
      <p>Pilih kota atau lokasi, lalu klik <strong>Simpan lokasi ini</strong>. Tempat itu akan muncul di sini.</p>
      <button class="btn btn--sm wpush__jump" type="button" @click="emit('prepare-place')">Pilih atau simpan lokasi</button>
    </div>
    <form v-else-if="canConfigure" class="wpush__form" @submit.prevent="activate">
      <fieldset class="wpush__places" :disabled="push.busy">
        <legend>{{ push.placeId ? 'Tempat langganan' : '1. Pilih tempat' }}</legend>
        <label v-for="p in watcher.places" :key="p.id" class="wpush__choice" :class="{ 'wpush__choice--selected': pick === p.id }">
          <input v-model="pick" type="radio" name="push-place" :value="p.id" :disabled="!!push.placeId && push.placeId !== p.id" @change="agree = false" />
          <span>{{ p.name }}</span>
        </label>
      </fieldset>
      <template v-if="selected">
        <div class="wpush__settings">
          <label class="field" for="push-mag">Magnitudo minimum
            <select id="push-mag" v-model.number="minMag" :disabled="push.busy"><option v-for="m in mags" :key="m" :value="m">M {{ m }}</option></select>
          </label>
          <p class="wpush__hint">Radius {{ watcher.radiusKm }} km, mengikuti pengaturan Pantau otomatis.</p>
        </div>
        <label class="wpush__consent">
          <input v-model="agree" type="checkbox" :disabled="push.busy" />
          <span><strong>{{ push.placeId ? 'Setujui pengaturan' : '2. Setujui notifikasi' }}</strong><br />Saya setuju server menyimpan koordinat {{ selected.name }} untuk mencocokkan gempa.</span>
        </label>
      </template>
      <button class="btn btn--primary wpush__action" type="submit" :disabled="!canEnable" aria-describedby="push-next">{{ push.acknowledged ? 'Perbarui langganan' : 'Aktifkan notifikasi' }}</button>
      <p id="push-next" class="wpush__hint">{{ next }}</p>
    </form>
    <div v-if="push.placeId || push.status === 'cleanup'" class="wpush__manage">
      <button class="btn btn--sm wpush__jump" type="button" :disabled="push.busy" @click="revoke">{{ push.status === 'cleanup' ? 'Coba cabut lagi' : 'Cabut langganan' }}</button>
      <p v-if="push.placeId && watcher.places.length > 1" class="wpush__hint">Untuk mengganti tempat, cabut langganan ini terlebih dahulu.</p>
    </div>
  </section>
</template>

<style scoped>
.wpush { display: grid; gap: 14px; min-width: 0; padding: 20px; overflow-wrap: anywhere; }
.wpush header { display: grid; gap: 6px; }
.wpush .h-sub, .wpush__hint, .wpush__status, .wpush__empty, .wpush__consent { font-size: .875rem; line-height: 1.5; color: var(--ink); }
.wpush__status { padding: 8px 12px; background: var(--surface-2); border-radius: 8px; }
.wpush__status p { margin-top: 2px; }
.wpush__form, .wpush__manage, .wpush__settings, .wpush__empty { display: grid; gap: 8px; min-width: 0; }
.wpush__places { min-width: 0; border: 0; padding: 0; margin: 0; }
.wpush__places legend { margin-bottom: 4px; font-weight: 750; }
.wpush__choice, .wpush__consent { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 8px 10px; border: 1px solid var(--rule); border-radius: 8px; }
.wpush__choice + .wpush__choice { margin-top: 6px; }
.wpush__choice--selected, .wpush__choice:hover, .wpush__consent:hover { background: var(--surface-2); }
.wpush__choice input, .wpush__consent input { flex: none; width: 18px; height: 18px; accent-color: var(--ink); }
.wpush__settings { margin: 2px 0 4px; }
.wpush select, .wpush__action, .wpush__jump { min-height: 44px; min-width: 44px; }
.wpush__action { width: 100%; }
.wpush__jump { justify-self: start; white-space: normal; text-align: center; }
.wpush :is(button, input, select, a):focus-visible, .wpush__status:focus { outline: 2px solid var(--ink); outline-offset: 2px; }
.wpush :is(button, input, select, label, a) { cursor: pointer; }
.wpush :is(button, input, select):disabled, .wpush label:has(input:disabled) { cursor: not-allowed; }
.wpush__choice:active, .wpush__consent:active { box-shadow: inset 0 0 0 1px var(--ink); }
@media (max-width: 380px) { .wpush { padding: 14px; } }
</style>
