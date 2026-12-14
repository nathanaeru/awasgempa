// Uji Web Push sisi browser. Semua memakai fake: tidak ada jaringan, notifikasi nyata, atau browser.
import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { readFileSync } from 'node:fs'
import { ApiError, createPushClient, newPushToken, PUSH_ID_RE, pushEnabled, subscriptionBody } from '../src/lib/api.js'
import { createWebPush } from '../src/alerts.js'

const ID = '123e4567-e89b-42d3-a456-426614174000'

function loadSw() {
  const handlers = {}
  const shown = []
  const calls = { open: [], navigate: [], focus: 0 }
  let clients = []
  const self = {
    location: { origin: 'https://gempa.example' },
    addEventListener: (n, f) => { handlers[n] = f },
    skipWaiting() {}, registration: { showNotification: async (t, o) => { shown.push({ t, o }) } },
    clients: { claim() {}, matchAll: async () => clients, openWindow: async (u) => { calls.open.push(u) } },
  }
  vm.runInNewContext(readFileSync(new URL('../public/sw.js', import.meta.url), 'utf8'), { self, URL, decodeURIComponent })
  return { handlers, shown, calls, setClients: (c) => { clients = c } }
}
const pushEvt = (payload, raw) => { const p = []; return { data: { json: () => (raw ? JSON.parse(raw) : payload) }, waitUntil: (x) => p.push(x), p } }

test('sw: payload valid ditampilkan dengan tag stabil dan atribusi BMKG', async () => {
  const sw = loadSw(); const e = pushEvt({ title: 'M 5,1', body: 'Gempa dekat', url: '/#/peta/bmkg%3A123', tag: 'quake:bmkg%3A123', level: 3 })
  sw.handlers.push(e); await Promise.all(e.p)
  const { t, o } = sw.shown[0]
  assert.equal(t, 'M 5,1'); assert.equal(o.tag, 'quake:bmkg%3A123'); assert.equal(o.data.url, '/#/peta/bmkg%3A123')
  assert.match(o.body, /BMKG/); assert.notEqual(o.requireInteraction, true)
})
test('sw: url eksternal atau berbahaya diganti peta, tag diturunkan atau default', async () => {
  for (const url of ['https://evil.example/x', '//evil.example', '/#/peta/../x', '/#/peta/%61', '/#/peta/a%2bb', 'javascript:alert(1)', '/#/peta/a b', 42, null]) {
    const sw = loadSw(); const e = pushEvt({ url, tag: 'bebas', body: 'x'.repeat(999), title: 7 })
    sw.handlers.push(e); await Promise.all(e.p)
    const { t, o } = sw.shown[0]
    assert.equal(o.data.url, '/#/peta'); assert.equal(o.tag, 'awasgempa-push'); assert.ok(o.body.length <= 220); assert.match(t, /Awas!Gempa/)
  }
  const sw = loadSw(); const e = pushEvt({ url: '/#/peta/abc', tag: 'x' }); sw.handlers.push(e); await Promise.all(e.p)
  assert.equal(sw.shown[0].o.tag, 'quake:abc'); assert.match(sw.shown[0].o.body, /bukan peringatan dini/)
})
test('sw: payload rusak atau bukan objek tetap menampilkan notifikasi netral', async () => {
  for (const mk of [() => pushEvt(null, '{rusak'), () => pushEvt([1, 2]), () => ({ data: null, waitUntil: (x) => x })]) {
    const sw = loadSw(); const e = mk(); sw.handlers.push(e); await e.p?.[0]
    assert.equal(sw.shown.length, 1)
  }
})
test('sw: klik divalidasi ulang, tidak membuka origin lain', async () => {
  const sw = loadSw(); let closed = false
  const click = (url) => { const p = []; sw.handlers.notificationclick({ notification: { close() { closed = true }, data: { url } }, waitUntil: (x) => p.push(x) }); return Promise.all(p) }
  await click('https://evil.example/'); assert.ok(closed)
  assert.deepEqual(sw.calls.open, ['https://gempa.example/#/peta'])
  await click('/#/peta/q%201'); assert.equal(sw.calls.open[1], 'https://gempa.example/#/peta/q%201')
  await click('/#/lokasi'); assert.equal(sw.calls.open[2], 'https://gempa.example/#/lokasi')
  // klien beda origin diabaikan, klien same-origin di-navigate dan difokus
  let nav = null, foc = 0
  sw.setClients([{ url: 'https://evil.example/', focus() { foc += 100 }, navigate() { nav = 'evil' } }, { url: 'https://gempa.example/#/x', focus() { foc++ }, navigate: async (u) => { nav = u } }])
  await click('/#/peta/abc'); assert.equal(nav, 'https://gempa.example/#/peta/abc'); assert.equal(foc, 1)
})
test('sw: pushsubscriptionchange hanya memberi tahu halaman', async () => {
  const sw = loadSw(); const msgs = []
  sw.setClients([{ postMessage: (m) => msgs.push(m) }]); const p = []
  sw.handlers.pushsubscriptionchange({ waitUntil: (x) => p.push(x) }); await Promise.all(p)
  assert.deepEqual(msgs.map((m) => m.type), ['awasgempa:pushsubscriptionchange']); assert.equal(sw.calls.open.length, 0)
})

test('api: token 32 byte tanpa padding, id uuid v4, capability ketat', () => {
  const t = newPushToken(); assert.match(t, /^[A-Za-z0-9_-]{43}$/); assert.notEqual(t, newPushToken())
  assert.match(ID, PUSH_ID_RE); assert.ok(!PUSH_ID_RE.test('123e4567-e89b-12d3-a456-426614174000'))
  assert.equal(pushEnabled({ web_push: true }), true); assert.equal(pushEnabled({ web_push: 'true' }), false); assert.equal(pushEnabled({ location_notifications: true }), false)
})
test('api: permintaan same-origin, tanpa redirect, no-store, 204 saja sukses', async () => {
  const seen = []; let status = 204
  const c = createPushClient(async (u, o) => { seen.push([u, o]); return { ok: status < 300, status, json: async () => ({ data: { vapid_public_key: 'AQAB' }, meta: {} }) } })
  assert.equal(await c.config(), 'AQAB')
  const body = subscriptionBody({ endpoint: 'https://push.example/e', expirationTime: null, keys: { p256dh: 'p', auth: 'a' } }, { lat: -6.2, lon: 106.8, radius_km: 300, min_magnitude: 5 })
  assert.deepEqual(Object.keys(body), ['subscription', 'place', 'consent_version']); assert.equal(body.consent_version, 'v1'); assert.equal(body.subscription.expiration_time_ms, null)
  await c.put(ID, 'tok', body)
  assert.equal(await c.remove(ID, 'tok'), true); status = 200; assert.equal(await c.remove(ID, 'tok'), false)
  for (const [u, o] of seen) {
    assert.ok(u.startsWith('/api/v1/push/'))
    assert.equal(o.redirect, 'error'); assert.equal(o.cache, 'no-store')
    assert.equal(o.mode, 'same-origin'); assert.equal(o.credentials, 'same-origin'); assert.equal(o.referrerPolicy, 'origin')
  }
  assert.equal(seen[1][1].headers.Authorization, 'Bearer tok'); assert.equal(seen[1][1].method, 'PUT')
  assert.equal(seen[0][1].headers.Authorization, undefined)
  await assert.rejects(() => c.put('bukan-uuid', 't', body))
})

function rig({ perm = 'default', putFail = false, removeOk = true, sub } = {}) {
  const mem = new Map(); const log = []
  const storage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => mem.set(k, v), removeItem: (k) => mem.delete(k) }
  const subscription = sub ?? { endpoint: 'https://push.example/mine', unsubscribe: async () => { log.push('unsub'); subscription.gone = true }, toJSON: () => ({ endpoint: 'https://push.example/mine', expirationTime: null, keys: { p256dh: 'P', auth: 'A' } }) }
  const Notification = { permission: perm, requestPermission: async () => { log.push('ask'); Notification.permission = 'granted'; return 'granted' } }
  const pushManager = { current: null, subscribe: async () => { log.push('subscribe'); pushManager.current = subscription; return subscription }, getSubscription: async () => (subscription.gone ? null : pushManager.current) }
  const reg = { active: {}, pushManager }
  let held = false
  const locks = { async request(_name, { ifAvailable }, fn) {
    assert.equal(ifAvailable, true)
    if (held) return fn(null)
    held = true
    try { return await fn({}) } finally { held = false }
  } }
  const navigator = { locks, serviceWorker: { getRegistration: async () => reg } }
  const client = {
    config: async () => { log.push('config'); return 'AQAB' },
    reserve: async () => { log.push('reserve'); return ID },
    put: async (id, tok, body) => { log.push('put'); if (putFail) throw new Error('x'); client.last = { id, tok, body } },
    remove: async () => { log.push('remove'); return removeOk },
  }
  const state = { capable: true, supported: false, perm: 'default', status: 'idle', msg: '', placeId: null, busy: false }
  const places = [{ id: 'p1', name: 'Rumah', lat: -6.2, lon: 106.8 }, { id: 'p2', name: 'Kantor', lat: -7, lon: 110 }]
  const makeTab = (tabState) => createWebPush({ state: tabState, client, Notification, navigator, storage, places: () => places, radius: () => 300, digest: async (s) => `h${[...s].reduce((a, c) => a + c.charCodeAt(0), 0)}`, hasPush: true })
  return { wp: makeTab(state), makeTab, state, mem, storage, log, client, Notification, pushManager, subscription }
}
const rec = (r) => JSON.parse(r.mem.get('awasgempa-webpush-v1'))

test('pilot session denial is distinct from a generic forbidden response', async () => {
  let error = 'pilot_session_required'
  const c = createPushClient(async () => Response.json({ error }, { status: 403 }))
  for (const request of [() => c.config(), () => c.put(ID, 'test', {}), () => c.remove(ID, 'test')]) {
    await assert.rejects(request, { status: 403, code: error })
  }
  error = 'forbidden'
  await assert.rejects(c.config(), { status: 403, code: 'http_403' })
})

test('missing pilot session points to sign-in without creating a subscription', async () => {
  const r = rig({ perm: 'granted' })
  r.client.config = async () => { throw new ApiError({ status: 403, code: 'pilot_session_required' }) }
  assert.equal(await r.wp.enable('p1', 5), false)
  r.wp.refresh()
  assert.equal(r.state.needsPilot, true)
  assert.match(r.state.msg, /Masuk ke pilot/)
  assert.ok(!r.log.includes('subscribe') && !r.log.includes('put'))
  assert.equal(r.mem.size, 0)
})

test('expired pilot access during PUT or DELETE preserves the pending owner for recovery', async () => {
  const r = rig({ perm: 'granted' })
  const denied = async () => { throw new ApiError({ status: 403, code: 'pilot_session_required' }) }
  r.client.put = denied
  assert.equal(await r.wp.enable('p1', 5), false)
  const pending = rec(r)
  assert.equal(pending.state, 'pending')
  assert.equal(r.state.needsPilot, true)
  r.client.remove = denied
  assert.equal(await r.wp.revoke(), false)
  assert.equal(r.state.needsPilot, true)
  assert.equal(rec(r).token, pending.token)
  assert.equal(rec(r).cancelUnconfirmed, true)
  assert.ok(!r.log.includes('unsub'))
  r.client.remove = async () => true
  assert.equal(await r.wp.revoke(), true)
  assert.equal(r.state.needsPilot, false)
})

test('revoke sends the owner DELETE even when local writes fail, then retries only browser cleanup', async () => {
  const r = rig({ perm: 'granted' })
  assert.equal(await r.wp.enable('p1', 7), true)
  const original = rec(r)
  r.storage.setItem = () => { throw new Error('quota') }
  const remove = r.storage.removeItem
  r.storage.removeItem = () => { throw new Error('unavailable') }
  const requests = []
  let confirmed = false
  r.client.remove = async (id, token, flag) => { requests.push([id, token, flag]); return confirmed }
  assert.equal(await r.wp.revoke(), false)
  assert.equal(r.state.status, 'cleanup')
  assert.deepEqual(rec(r), original)
  assert.equal(await r.wp.enable('p1', 5), false)
  assert.equal(r.log.filter(x => x === 'put').length, 1)
  assert.ok(!r.log.includes('unsub'))
  confirmed = true
  assert.equal(await r.wp.revoke(), false)
  assert.match(r.state.msg, /Server sudah mencabut/)
  assert.ok(r.log.includes('unsub'))
  r.wp.refresh()
  assert.equal(r.state.status, 'cleanup')
  r.storage.removeItem = remove
  assert.equal(await r.wp.revoke(), true)
  assert.deepEqual(requests, [[original.id, original.token, false], [original.id, original.token, false]])
  assert.equal(r.mem.size, 0)
})

test('revoke does not clean up against a changed raw record after the server response', async () => {
  const r = rig({ perm: 'granted' })
  assert.equal(await r.wp.enable('p1', 7), true)
  const key = 'awasgempa-webpush-v1'
  let replacement
  r.client.remove = async () => {
    replacement = JSON.stringify(rec(r), null, 2)
    r.mem.set(key, replacement)
    return true
  }
  assert.equal(await r.wp.revoke(), false)
  assert.equal(r.mem.get(key), replacement)
  assert.ok(!r.log.includes('unsub'))
})

test('legacy revoking records use the cancellation flag, but explicit false is preserved', async () => {
  for (const [ownerExists, flag] of [[false, undefined], [true, undefined], [true, false], [false, false]]) {
    const r = rig({ perm: 'granted' })
    const original = { id: ID, token: newPushToken(), placeId: 'p1', place: { lat: -6, lon: 106, radius_km: 300, min_magnitude: 7 }, state: 'revoking' }
    if (flag !== undefined) original.cancelUnconfirmed = flag
    r.mem.set('awasgempa-webpush-v1', JSON.stringify(original))
    const requests = []
    r.client.remove = async (id, token, cancel) => { requests.push([id, token, cancel]); return ownerExists || cancel }
    r.wp.refresh()
    assert.equal(await r.wp.revoke(), ownerExists || flag === undefined)
    assert.deepEqual(requests, [[ID, original.token, flag === undefined]])
    if (!ownerExists && flag === false) assert.equal(rec(r).token, original.token)
    else assert.equal(r.mem.size, 0)
  }
})

test('external updates to the same installation publish exactly one new form revision', async () => {
  const r = rig({ perm: 'granted' })
  const other = { ...r.state }
  const tab = r.makeTab(other)
  assert.equal(await r.wp.enable('p1', 6), true)
  tab.refresh()
  const initial = other.revision
  const id = other.identity
  tab.refresh()
  assert.equal(other.revision, initial)
  assert.equal(await r.wp.enable('p1', 7), true)
  tab.refresh()
  assert.equal(other.revision, initial + 1)
  assert.equal(other.identity, id)
  assert.equal(other.acknowledged.min_magnitude, 7)
  tab.refresh()
  assert.equal(other.revision, initial + 1)
})

test('enable: izin diminta lebih dulu, catatan lokal ditulis sebelum PUT tanpa endpoint atau kunci', async () => {
  const r = rig()
  const p = r.wp.enable('p1', 5)
  assert.deepEqual(r.log, ['ask']) // tidak ada await lain sebelum requestPermission
  r.client.put = async (id, tok) => { r.log.push('put'); const s = r.mem.get('awasgempa-webpush-v1'); assert.ok(s, 'catatan harus ada sebelum PUT'); assert.ok(!/push\.example|"P"|"A"/.test(s)); assert.match(s, new RegExp(tok)) }
  assert.equal(await p, true); assert.equal(r.state.status, 'active'); assert.equal(rec(r).state, 'active')
  assert.ok(r.log.indexOf('config') > r.log.indexOf('ask'))
})
test('enable: tanpa capability, tanpa izin, atau tanpa tempat tidak meminta apa pun', async () => {
  let r = rig(); r.state.capable = false; assert.equal(await r.wp.enable('p1', 5), false); assert.deepEqual(r.log, [])
  r = rig(); assert.equal(await r.wp.enable('', 5), false); assert.deepEqual(r.log, [])
  r = rig({ perm: 'denied' }); assert.equal(await r.wp.enable('p1', 5), false); assert.ok(!r.log.includes('put')); assert.equal(r.state.perm, 'denied')
})
test('enable: PUT gagal tidak mengklaim sukses, catatan dan token tetap ada, revoke bisa diulang', async () => {
  const r = rig({ perm: 'granted', putFail: true })
  assert.equal(await r.wp.enable('p1', 5), false); assert.equal(r.state.status, 'error'); assert.equal(rec(r).state, 'pending')
  const tok = rec(r).token
  r.client.remove = async () => false
  assert.equal(await r.wp.revoke(), false); assert.equal(r.state.status, 'cleanup'); assert.equal(rec(r).token, tok); assert.ok(!r.log.includes('unsub')); assert.ok(!/dicabut di server/.test(r.state.msg))
  r.client.remove = async () => true
  assert.equal(await r.wp.revoke(), true); assert.equal(r.mem.size, 0); assert.ok(r.log.includes('unsub'))
})
test('update hanya untuk tempat yang sama; tempat lain wajib cabut dulu; id dan token dipertahankan', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5); const first = rec(r)
  assert.equal(await r.wp.enable('p2', 5), false); assert.match(r.state.msg, /Cabut dulu/)
  assert.equal(await r.wp.enable('p1', 5.5), true); assert.equal(rec(r).id, first.id); assert.equal(rec(r).token, first.token); assert.equal(rec(r).place.min_magnitude, 5.5)
})
test('revoke: tidak membatalkan langganan browser milik pihak lain', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5)
  r.pushManager.current = { endpoint: 'https://other.example/x', unsubscribe: async () => r.log.push('unsub-other') }
  assert.equal(await r.wp.revoke(), true); assert.ok(!r.log.includes('unsub-other')); assert.ok(!r.log.includes('unsub'))
})
test('reconcile: izin hilang atau langganan berubah mencabut, tidak mendaftar ulang; tanpa perubahan tidak melakukan apa pun', async () => {
  let r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5); r.log.length = 0
  await r.wp.reconcile(); assert.deepEqual(r.log, []); assert.equal(r.state.status, 'active')
  r.Notification.permission = 'denied'; await r.wp.reconcile()
  assert.ok(r.log.includes('remove')); assert.ok(!r.log.includes('subscribe')); assert.ok(!r.log.includes('put')); assert.equal(r.mem.size, 0)
  r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5); r.pushManager.current = null; r.log.length = 0
  r.client.remove = async () => { throw new Error('net') }
  await r.wp.reconcile(); assert.equal(r.state.status, 'cleanup'); assert.equal(r.mem.size, 1); assert.ok(!r.log.includes('put'))
  r.wp.refresh(); assert.equal(r.state.status, 'cleanup') // muat ulang: kredensial dipertahankan, tombol coba lagi
})
test('reload dengan catatan pending tidak mendaftar diam-diam', async () => {
  const r = rig({ perm: 'granted', putFail: true }); await r.wp.enable('p1', 5); r.log.length = 0
  await r.wp.reconcile(); r.wp.refresh(); assert.equal(r.state.status, 'error'); assert.ok(!r.log.includes('put') && !r.log.includes('subscribe'))
})
test('local alert path tidak bergantung pada status push atau capability', () => {
  const source = readFileSync(new URL('../src/alerts.js', import.meta.url), 'utf8')
  const raise = source.slice(source.indexOf('function raise('), source.indexOf('export function dismissAlert'))
  assert.match(raise, /if \(document\.hidden \|\| simulated\) showSystemNotification\(entry\)/)
  assert.doesNotMatch(raise, /push|capab|suppress/i)
})
test('reload M7 memakai pengaturan diterima tanpa PUT diam-diam', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 7)
  const state = { ...r.state, identity: null, acknowledged: null }
  const tab = r.makeTab(state); r.log.length = 0; tab.refresh()
  assert.equal(state.identity, rec(r).id); assert.equal(state.placeId, 'p1')
  assert.equal(state.acknowledged.min_magnitude, 7); assert.equal(state.acknowledged.radius_km, 300)
  await tab.reconcile(); assert.ok(!r.log.includes('put') && !r.log.includes('subscribe'))
})
test('aksi tab lama tidak mencabut atau memperbarui identitas pengganti', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5)
  const tab = r.makeTab({ ...r.state }); tab.refresh()
  const replacement = { ...rec(r), id: '123e4567-e89b-42d3-a456-426614174001', token: 'replacement' }
  r.mem.set('awasgempa-webpush-v1', JSON.stringify(replacement)); r.log.length = 0
  assert.equal(await tab.revoke(), false); assert.equal(await tab.enable('p1', 7), false)
  assert.deepEqual(rec(r), replacement); assert.ok(!r.log.includes('remove') && !r.log.includes('put'))
})
test('204 menyimpan cleanup lokal dan retry unsubscribe tanpa DELETE ulang', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5); r.log.length = 0
  r.subscription.unsubscribe = async () => { r.log.push('unsub'); return false }
  assert.equal(await r.wp.revoke(), false); assert.equal(rec(r).state, 'local_cleanup')
  r.subscription.unsubscribe = async () => { r.log.push('unsub'); r.subscription.gone = true; return true }
  assert.equal(await r.wp.revoke(), true); assert.equal(r.log.filter(x => x === 'remove').length, 1)
  assert.equal(r.log.filter(x => x === 'unsub').length, 2); assert.equal(r.mem.size, 0)
})
test('copy baru tanpa em dash', () => {
  for (const f of ['../public/sw.js', '../src/components/WatchPanel.vue', '../src/components/PushPanel.vue']) {
    const s = readFileSync(new URL(f, import.meta.url), 'utf8'); assert.ok(!s.includes('—'), f)
  }
})

test('tab lain tidak dapat mendaftarkan ulang atau menghapus tempat selama PUT', async () => {
  const r = rig({ perm: 'granted' })
  const tab = r.makeTab({ ...r.state })
  let unblock, entered
  const began = new Promise((resolve) => { entered = resolve })
  r.client.put = async () => new Promise((resolve) => { r.log.push('put'); unblock = resolve; entered() })
  const first = r.wp.enable('p1', 5)
  await began
  const pending = rec(r)
  assert.equal(await tab.enable('p2', 5), false)
  assert.equal(await tab.removeSavedPlace('p1', () => assert.fail('removed during PUT')), false)
  unblock()
  assert.equal(await first, true)
  assert.equal(rec(r).id, pending.id)
  assert.equal(rec(r).token, pending.token)
  assert.equal(r.log.filter((line) => line === 'put').length, 1)
  assert.equal(await tab.enable('p2', 5), false)
})

test('hapus tempat terdaftar hanya setelah server mengonfirmasi pencabutan', async () => {
  const r = rig({ perm: 'granted' })
  await r.wp.enable('p1', 5)
  r.client.remove = async () => false
  let removed = 0
  assert.equal(await r.wp.removeSavedPlace('p1', () => { removed++ }), false)
  assert.equal(removed, 0)
  r.client.remove = async () => true
  assert.equal(await r.wp.removeSavedPlace('p1', () => { removed++ }), true)
  assert.equal(removed, 1)
})

test('api: header pembatalan hanya untuk permintaan unconfirmed eksplisit', async () => {
  const seen = []; let status = 204
  const c = createPushClient(async (url, options) => { seen.push({ url, options }); return { status } })
  assert.equal(await c.remove(ID, 'tok'), true)
  assert.equal(await c.remove(ID, 'tok', false), true)
  assert.equal(await c.remove(ID, 'tok', 'true'), true)
  status = 401; assert.equal(await c.remove(ID, 'tok', true), false)
  status = 503; assert.equal(await c.remove(ID, 'tok', true), false)
  for (const { url, options } of seen) {
    assert.equal(url, `/api/v1/push/subscriptions/${ID}`)
    assert.equal(options.method, 'DELETE'); assert.equal(options.headers.Authorization, 'Bearer tok')
    assert.equal(options.mode, 'same-origin'); assert.equal(options.redirect, 'error')
  }
  for (const { options } of seen.slice(0, 3)) assert.equal(options.headers['X-AWG-Cancel-Unconfirmed'], undefined)
  for (const { options } of seen.slice(3)) assert.equal(options.headers['X-AWG-Cancel-Unconfirmed'], '1')
})

test('pending pertama: 503 lalu reload mempertahankan intent dan kredensial untuk DELETE ulang', async () => {
  const r = rig({ perm: 'granted', putFail: true })
  await r.wp.enable('p1', 5)
  const original = rec(r); const requests = []
  const client = createPushClient(async (url, options) => {
    requests.push({ url, options })
    assert.equal(rec(r).state, 'revoking'); assert.equal(rec(r).cancelUnconfirmed, true)
    return { status: requests.length === 1 ? 503 : 204 }
  })
  r.client.remove = client.remove
  assert.equal(await r.wp.revoke(), false)
  assert.equal(rec(r).id, original.id); assert.equal(rec(r).token, original.token)
  assert.ok(!r.log.includes('unsub'))
  const tab = r.makeTab({ ...r.state, busy: false }); r.log.length = 0
  await tab.reconcile()
  assert.equal(requests.length, 2)
  for (const { url, options } of requests) {
    assert.equal(url, `/api/v1/push/subscriptions/${original.id}`)
    assert.equal(options.headers.Authorization, `Bearer ${original.token}`)
    assert.equal(options.headers['X-AWG-Cancel-Unconfirmed'], '1')
  }
  assert.equal(r.mem.size, 0); assert.ok(!r.log.includes('put') && !r.log.includes('subscribe'))
})

test('pending update dengan pengaturan diterima memakai DELETE biasa', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5)
  r.client.put = async () => { throw new Error('503') }
  assert.equal(await r.wp.enable('p1', 6), false)
  assert.equal(rec(r).acknowledged.min_magnitude, 5)
  let options
  r.client.remove = createPushClient(async (_url, o) => { options = o; return { status: 204 } }).remove
  assert.equal(await r.wp.revoke(), true)
  assert.equal(options.headers['X-AWG-Cancel-Unconfirmed'], undefined)
})

test('reservation uses same-origin empty POST and requires a canonical UUID on HTTP 200', async () => {
  const seen = []; let status = 200; let body = { data: { installation_id: ID } }
  const c = createPushClient(async (url, options) => { seen.push({ url, options }); return Response.json(body, { status }) })
  assert.equal(await c.reserve('owner'), ID)
  const { url, options } = seen[0]
  assert.equal(url, '/api/v1/push/subscriptions'); assert.equal(options.method, 'POST')
  assert.equal(options.headers.Authorization, 'Bearer owner'); assert.equal(options.body, undefined)
  assert.equal(options.mode, 'same-origin'); assert.equal(options.credentials, 'same-origin'); assert.equal(options.redirect, 'error')
  for (const bad of [null, {}, { data: { installation_id: ID.toUpperCase() } }, { data: { installation_id: 1 } }, { data: { installation_id: '123e4567-e89b-12d3-a456-426614174000' } }]) {
    body = bad; await assert.rejects(c.reserve('owner'))
  }
  body = { data: { installation_id: ID } }; status = 201
  await assert.rejects(c.reserve('owner'))
  status = 403; body = { error: 'pilot_session_required' }
  await assert.rejects(c.reserve('owner'), { code: 'pilot_session_required' })
})

test('reserve precedes pending PUT and is not repeated on updates', async () => {
  const r = rig({ perm: 'granted' }); let token
  r.client.reserve = async (t) => { r.log.push('reserve'); token = t; assert.equal(r.mem.size, 0); return ID }
  assert.equal(await r.wp.enable('p1', 5), true)
  assert.equal(rec(r).id, ID); assert.equal(rec(r).token, token)
  assert.ok(r.log.indexOf('subscribe') < r.log.indexOf('reserve')); assert.ok(r.log.indexOf('reserve') < r.log.indexOf('put'))
  assert.equal(await r.wp.enable('p1', 6), true)
  assert.equal(r.log.filter(x => x === 'reserve').length, 1)
})

test('reserve failures do not persist or PUT and distinguish pilot denial', async () => {
  for (const code of ['pilot_session_required', 'network', 'bad_reservation']) {
    const r = rig({ perm: 'granted' })
    r.client.reserve = async () => { throw new ApiError({ code }) }
    assert.equal(await r.wp.enable('p1', 5), false)
    assert.equal(r.state.needsPilot, code === 'pilot_session_required')
    assert.equal(r.mem.size, 0); assert.ok(!r.log.includes('put')); assert.ok(r.log.includes('unsub'))
  }
})

test('lost reserve response requires explicit retry and sends no subscription payload', async () => {
  const r = rig({ perm: 'granted' }); const requests = []
  const transport = createPushClient(async (url, options) => {
    requests.push({ url, options })
    if (requests.length === 1) throw new Error('response lost')
    return Response.json({ data: { installation_id: ID } })
  })
  r.client.reserve = transport.reserve
  assert.equal(await r.wp.enable('p1', 5), false)
  assert.equal(r.mem.size, 0); assert.ok(!r.log.includes('put'))
  await r.wp.reconcile(); assert.equal(requests.length, 1)
  r.subscription.gone = false; r.pushManager.current = null
  assert.equal(await r.wp.enable('p1', 5), true)
  assert.equal(requests.length, 2); assert.equal(rec(r).id, ID)
  for (const { options } of requests) assert.equal(options.body, undefined)
})

test('held reserve rechecks permission, snapshot and storage before PUT', async () => {
  for (const loss of ['permission', 'snapshot', 'storage', 'subscription']) {
    const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
    r.client.reserve = async () => { entered.resolve(); await release.promise; return ID }
    const enabling = r.wp.enable('p1', 5); await entered.promise
    if (loss === 'permission') r.Notification.permission = 'denied'
    if (loss === 'snapshot') r.mem.set('awasgempa-webpush-v1', 'replacement')
    if (loss === 'storage') r.storage.setItem = () => { throw new Error('quota') }
    if (loss === 'subscription') r.pushManager.current = null
    release.resolve(); assert.equal(await enabling, false)
    assert.ok(!r.log.includes('put'))
    assert.equal(r.mem.get('awasgempa-webpush-v1') ?? null, loss === 'snapshot' ? 'replacement' : null)
    assert.equal(r.log.includes('unsub'), loss !== 'subscription')
  }
})

const deferred = () => {
  let resolve, reject
  const promise = new Promise((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

test('permission lost before PUT cleans only the fresh matching subscription without a tombstone', async () => {
  const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
  const subscribe = r.pushManager.subscribe
  r.pushManager.subscribe = async (...args) => {
    const sub = await subscribe(...args); entered.resolve(); await release.promise; return sub
  }
  const enabling = r.wp.enable('p1', 5)
  await entered.promise; r.Notification.permission = 'denied'; release.resolve()
  assert.equal(await enabling, false)
  assert.deepEqual(r.log, ['config', 'subscribe', 'unsub'])
  assert.equal(r.mem.size, 0)
})

test('replacement before PUT is not unsubscribed', async () => {
  const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
  const subscribe = r.pushManager.subscribe
  r.pushManager.subscribe = async (...args) => {
    const sub = await subscribe(...args); entered.resolve(); await release.promise; return sub
  }
  const enabling = r.wp.enable('p1', 5)
  await entered.promise
  let touched = false
  r.pushManager.current = { endpoint: 'https://push.example/other', unsubscribe: async () => { touched = true }, toJSON: () => ({ endpoint: 'https://push.example/other', keys: { p256dh: 'Q', auth: 'B' } }) }
  release.resolve()
  assert.equal(await enabling, false); assert.equal(touched, false)
  assert.ok(!r.log.includes('put') && !r.log.includes('remove') && !r.log.includes('unsub'))
  assert.equal(r.mem.size, 0)
})

test('held PUT settles before revocation on permission or subscription loss', async () => {
  for (const outcome of ['success', 'failure']) for (const loss of ['permission', 'missing', 'replacement']) {
    const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
    r.client.put = async () => { r.log.push('put-start'); entered.resolve(); await release.promise; r.log.push('put-settled'); if (outcome === 'failure') throw new Error('ambiguous') }
    let touched = false; let flag
    r.client.remove = async (_id, _token, cancel) => { r.log.push('remove'); flag = cancel; return true }
    const enabling = r.wp.enable('p1', 5); await entered.promise
    if (loss === 'permission') r.Notification.permission = 'denied'
    if (loss === 'missing') r.pushManager.current = null
    if (loss === 'replacement') r.pushManager.current = { endpoint: 'https://push.example/other', unsubscribe: async () => { touched = true }, toJSON: () => ({ endpoint: 'https://push.example/other', keys: { p256dh: 'Q', auth: 'B' } }) }
    if (loss !== 'missing') await r.wp.reconcile()
    assert.ok(!r.log.includes('remove'))
    release.resolve(); assert.equal(await enabling, false)
    assert.ok(r.log.indexOf('remove') > r.log.indexOf('put-settled'))
    assert.equal(flag, outcome === 'failure')
    assert.equal(touched, false); assert.equal(r.mem.size, 0)
    assert.equal(r.log.includes('unsub'), loss === 'permission')
  }
})

test('unreadable subscription after PUT does not revoke without evidence of loss', async () => {
  for (const confirmed of [true, false]) {
    const r = rig({ perm: 'granted' })
    const get = r.pushManager.getSubscription
    r.client.put = async () => {
      r.pushManager.getSubscription = async () => { throw new Error('temporarily unavailable') }
      if (!confirmed) throw new Error('unknown result')
    }
    assert.equal(await r.wp.enable('p1', 7), false)
    assert.equal(rec(r).state, confirmed ? 'active' : 'pending')
    assert.ok(!r.log.includes('remove'))
    assert.ok(!r.log.includes('unsub'))
    r.pushManager.getSubscription = get
    await r.wp.reconcile()
    assert.ok(!r.log.includes('remove'))
  }
})

test('changed owner after PUT is not mutated or revoked by permission reconciliation', async () => {
  const r = rig({ perm: 'granted' })
  let replacement
  r.client.put = async () => {
    r.Notification.permission = 'denied'
    replacement = JSON.stringify({ ...rec(r), id: ID, token: newPushToken() })
    r.mem.set('awasgempa-webpush-v1', replacement)
  }
  assert.equal(await r.wp.enable('p1', 7), false)
  assert.equal(r.mem.get('awasgempa-webpush-v1'), replacement)
  assert.ok(!r.log.includes('remove'))
  assert.ok(!r.log.includes('unsub'))
})

test('lost existing subscription before PUT reconciles its owner', async () => {
  const r = rig({ perm: 'granted' }); await r.wp.enable('p1', 5); r.log.length = 0
  const entered = deferred(); const release = deferred()
  r.client.config = async () => { entered.resolve(); await release.promise; return 'AQAB' }
  const enabling = r.wp.enable('p1', 6); await entered.promise
  r.pushManager.current = null; release.resolve()
  assert.equal(await enabling, false); assert.deepEqual(r.log, ['remove'])
  assert.equal(r.mem.size, 0)
})

test('same-endpoint replacement survives failed cancellation and later retry', async () => {
  const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
  r.client.put = async () => { entered.resolve(); await release.promise; throw new Error('ambiguous') }
  let removed = 0; r.client.remove = async () => ++removed > 1
  const enabling = r.wp.enable('p1', 5); await entered.promise
  let touched = false
  r.pushManager.current = { endpoint: r.subscription.endpoint, unsubscribe: async () => { touched = true }, toJSON: () => ({ endpoint: r.subscription.endpoint, expirationTime: null, keys: { p256dh: 'different', auth: 'B' } }) }
  release.resolve(); assert.equal(await enabling, false)
  assert.equal(r.state.status, 'cleanup'); assert.equal(await r.wp.revoke(), true)
  assert.equal(touched, false); assert.equal(r.mem.size, 0)
})

test('reconcile requested during PUT runs after settlement without reacquiring the lock', async () => {
  const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred()
  let reads = 0; const get = r.pushManager.getSubscription
  r.pushManager.getSubscription = async () => { reads++; return get() }
  r.client.put = async () => { entered.resolve(); await release.promise }
  const enabling = r.wp.enable('p1', 5); await entered.promise
  await r.wp.reconcile(); const before = reads
  release.resolve(); assert.equal(await enabling, true)
  assert.equal(reads - before, 2, 'post-PUT read and deferred reconciliation read')
  assert.equal(r.state.status, 'active')
})

test('unconfirmed revoke after held PUT retains owner and cancellation flag for retry', async () => {
  const r = rig({ perm: 'granted' }); const entered = deferred(); const release = deferred(); const flags = []
  r.client.put = async () => { entered.resolve(); await release.promise; throw new Error('ambiguous') }
  r.client.remove = async (_id, _token, cancel) => { flags.push(cancel); return flags.length > 1 }
  const enabling = r.wp.enable('p1', 5); await entered.promise
  const token = rec(r).token; r.Notification.permission = 'denied'; await r.wp.reconcile(); release.resolve()
  assert.equal(await enabling, false); assert.equal(rec(r).token, token)
  assert.equal(rec(r).cancelUnconfirmed, true); assert.equal(r.state.status, 'cleanup')
  assert.deepEqual(flags, [true]); assert.ok(!r.log.includes('unsub'))
  assert.equal(await r.wp.revoke(), true); assert.deepEqual(flags, [true, true])
})

test('data intent rusak tidak memicu penulisan atau DELETE saat reconcile', async () => {
  for (const damaged of [
    { state: 'pending', acknowledged: 'bad' },
    { state: 'pending', acknowledged: {} },
    { state: 'revoking', cancelUnconfirmed: 'true' },
  ]) {
    const r = rig({ perm: 'granted', putFail: true }); await r.wp.enable('p1', 5)
    const record = { ...rec(r), ...damaged }
    r.mem.set('awasgempa-webpush-v1', JSON.stringify(record)); r.log.length = 0
    r.Notification.permission = 'denied'
    await r.wp.reconcile()
    assert.deepEqual(rec(r), record)
    assert.ok(!r.log.includes('remove') && !r.log.includes('put') && !r.log.includes('subscribe'))
  }
})
