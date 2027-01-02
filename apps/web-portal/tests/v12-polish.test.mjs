import { readFileSync, existsSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'

function setup(file, names, api = {}, extra = {}) {
  const text = readFileSync(`src/${file}`, 'utf8')
  const source = text.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)?.[1] || text
  const exports = {}
  const context = { exports, console, URLSearchParams, FormData, confirm: () => true,
    document: { getElementById: () => ({ focus() {}, scrollIntoView() {} }) },
    localStorage: { getItem: () => null, setItem() {} },
    defineProps: () => extra.props || {}, defineEmits: () => extra.emit || (() => {}),
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onUnmounted() {}, onBeforeUnmount() {} }
      if (id === 'vue-router') return { useRouter: () => ({ push() {} }), useRoute: () => ({ params: { merchantId: 1 }, meta: {}, query: {} }) }
      if (id === '@/api/client') return { api: { get: async () => [], ...api }, makeIdempotencyKey: () => 'v12' }
      if (id === '@/store/session') return { session: {}, pushToast() {}, refreshMerchantSummary: async () => {} }
      if (id.startsWith('@/') && existsSync(`src/${id.slice(2)}.ts`)) return setup(`${id.slice(2)}.ts`, '').s
      return {}
    }, ...extra.context }
  vm.runInNewContext(ts.transpileModule(`${source}\n${names ? `Object.assign(exports, {${names}})` : ''}`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, context)
  return { s: exports, text }
}

test('ModelPickerModal searches, filters families and emits channel-aware selection', () => {
  const models = [{ model_code: 'h3', channel_id: 1, family: '千里马 H3', short_label: 'H3', is_default: true },
    { model_code: 'h3', channel_id: 2, family: '千里马 H3', channel_name: '备用通道' },
    { model_code: 'seedance-2', channel_id: 3, family: 'Seedance' }]
  const events = []
  const { s } = setup('components/ModelPickerModal.vue', 'search,activeFamily,activeChannel,filteredModels,choose', {}, {
    props: { models, open: true, selectedKey: '1:h3' }, emit: (...args) => events.push(args),
  })
  assert.equal(s.filteredModels.value.length, 3)
  assert.equal(s.filteredModels.value[0].is_default, true)
  s.activeFamily.value = '全部'
  s.search.value = '备用'
  assert.equal(s.filteredModels.value[0].channel_id, 2)
  s.search.value = ''; s.activeFamily.value = 'Seedance'
  assert.equal(s.filteredModels.value.length, 1)
  s.choose(models[1])
  assert.equal(events[0][0], 'select'); assert.equal(events[0][1], '2:h3')
  assert.equal(events[1][0], 'close')
})

test('recommended models prioritize default and diverse families/channels, capped at six after filtering', () => {
  const models = Array.from({ length: 8 }, (_, i) => ({ model_code: `h${i}`, channel_id: 1, family: '千里马', is_default: i === 7 }))
  models.push({ model_code: 'seedance', channel_id: 2, family: 'Seedance' },
    { model_code: 'wan', channel_id: 3, family: '万相' }, { model_code: 'h3', channel_id: 4, family: '千里马' })
  const { s } = setup('components/ModelPickerModal.vue', 'search,activeFamily,activeChannel,filteredModels', {}, {
    props: { models, open: true, selectedKey: '1:h7' },
  })
  assert.equal(s.filteredModels.value.length, 6)
  assert.equal(s.filteredModels.value[0].model_code, 'h7')
  for (const code of ['seedance', 'wan', 'h3']) assert.ok(s.filteredModels.value.some(m => m.model_code === code && (code !== 'h3' || m.channel_id === 4)))
  assert.equal(new Set(s.filteredModels.value.map(m => `${m.channel_id}:${m.model_code}`)).size, 6)
  s.activeChannel.value = '4'
  assert.equal(s.filteredModels.value.length, 1)
  assert.equal(s.filteredModels.value[0].channel_id, 4)
  s.activeChannel.value = ''; s.search.value = 'wan'
  assert.equal(s.filteredModels.value[0].model_code, 'wan')
  s.search.value = ''; s.activeFamily.value = '全部'
  assert.equal(s.filteredModels.value.length, 11)
})

test('recommendations reserve room for other families even when one family spans many channels', () => {
  const models = Array.from({ length: 8 }, (_, i) => ({ model_code: 'h3', channel_id: i + 1, family: '千里马', is_default: i === 0 }))
  models.push({ model_code: 'wan', channel_id: 9, family: '万相' }, { ...models[0] })
  const { s } = setup('components/ModelPickerModal.vue', 'filteredModels', {}, {
    props: { models, open: true, selectedKey: '1:h3' },
  })
  assert.equal(s.filteredModels.value.length, 6)
  assert.equal(s.filteredModels.value[0].is_default, true)
  assert.ok(s.filteredModels.value.some(m => m.family === '万相'))
  assert.equal(new Set(s.filteredModels.value.map(m => `${m.channel_id}:${m.model_code}`)).size, 6)
})

test('MatrixView assembles intro, reordered middle and outro, supports clearing and requires middle', async () => {
  const calls = []
  const { s } = setup('views/merchant/MatrixView.vue', 'mashupForm,addClip,moveClip,submitMashup,mashupError', {
    post: async (_, body) => { calls.push(body); return { task_id: 'mock', result_asset_id: 9 } },
  })
  s.addClip({ id: 1, asset_type: 'video' }, 'intro')
  s.addClip({ id: 2, asset_type: 'image' })
  s.addClip({ id: 3, asset_type: 'video' })
  s.addClip({ id: 4, asset_type: 'image' }, 'outro')
  s.moveClip(1, -1)
  await s.submitMashup()
  assert.deepEqual(Array.from(calls[0].clips, c => c.asset_id), [1, 3, 2, 4])
  assert.equal(calls[0].clips[0].end_ms, null)
  s.mashupForm.intro = null; s.mashupForm.outro = null
  await s.submitMashup()
  assert.equal(calls[1].clips.length, 2)
  s.mashupForm.clips = []
  await s.submitMashup()
  assert.equal(calls.length, 2); assert.match(s.mashupError.value, /片中/)
})

test('GroupBuy fills verification code and correct store, highlights edit and resets it', () => {
  const { s, text } = setup('views/merchant/GroupBuyView.vue', 'voucherVerify,bookingVerify,fillVoucher,fillBooking,editProduct,editingProductId,prodForm,resetProductForm,productEditor')
  s.fillVoucher({ voucher_code: 'V12', store_id: 8 }); s.fillBooking({ booking_code: 'B12', store_id: 9 })
  assert.equal(s.voucherVerify.voucher_code, 'V12'); assert.equal(s.voucherVerify.store_id, 8)
  assert.equal(s.bookingVerify.booking_code, 'B12'); assert.equal(s.bookingVerify.store_id, 9)
  let options
  s.productEditor.value = { scrollIntoView: o => { options = o } }
  s.editProduct({ id: 12, title: '双人套餐' })
  assert.equal(s.editingProductId.value, 12); assert.equal(options.behavior, 'smooth')
  assert.match(text, /正在编辑：/)
  s.resetProductForm(); assert.equal(s.editingProductId.value, null)
})

test('H5 map URLs use provider-specific coordinate order, encoded names and GCJ02', () => {
  const { s } = setup('utils/storeNavigation.ts', '')
  const links = s.storeMapLinks({ lng: 116.4, lat: 39.9, name: '咖啡 & 茶', address: '南街 1号' })
  assert.equal(links.length, 3)
  const urls = links.map(l => new URL(l.url))
  assert.equal(urls[0].hostname, 'uri.amap.com'); assert.equal(urls[0].searchParams.get('to'), '116.4,39.9,咖啡 & 茶')
  assert.equal(urls[1].searchParams.get('marker'), 'coord:39.9,116.4;title:咖啡 & 茶;addr:南街 1号')
  assert.equal(urls[2].searchParams.get('location'), '39.9,116.4'); assert.equal(urls[2].searchParams.get('coord_type'), 'gcj02')
  assert.equal(s.storeMapLinks({ lat: null, lng: null }).length, 0)
  assert.equal(s.storeMapLinks({ lat: '', lng: '' }).length, 0)
  assert.equal(s.hasStoreCoordinates({ lat: 0, lng: 0 }), true)
})

test('miniapp navigation uses native location at scale 16 and offers clipboard fallback', () => {
  const exports = {}; let location, modal, copied
  vm.runInNewContext(readFileSync('../wechat-miniapp/utils/navigation.js', 'utf8'), { module: { exports }, wx: {
    openLocation: o => { location = o }, showModal: o => { modal = o },
    setClipboardData: o => { copied = o.data }, showToast() {},
  } })
  exports.navigateToStore({ lat: 31.2, lng: 121.5, name: '门店', address: '南街' })
  assert.equal(location.scale, 16); assert.equal(location.latitude, 31.2)
  exports.navigateToStore({ address: '南街' }); modal.success({ confirm: true })
  assert.equal(copied, '南街')
})

test('ViralClone switching and new studios clear stale media, transcript and original copy', () => {
  const { s } = setup('views/merchant/ViralCloneView.vue', 'studio,selectStudio,createNewStudio,extractTip')
  s.studio.id = 1; s.studio.source_assets = [{ id: 3 }]; s.studio.original_text = '旧内容'
  s.studio.source_media_json = { video_asset_id: 3 }; s.studio.transcript_segments_json = [{ text: '旧' }]
  s.selectStudio({ id: 2, name: '新记录' })
  assert.equal(s.studio.source_assets.length, 0); assert.equal(s.studio.original_text, '')
  s.studio.original_text = '第二份旧稿'; s.createNewStudio()
  assert.equal(s.studio.original_text, ''); assert.equal(s.studio.transcript_segments_json.length, 0)
})

test('H5 order refresh preserves new orders and displays used/refunded states accurately', async () => {
  const { s } = setup('views/customer/CustomerH5View.vue', 'myOrders,refreshGroupOrders,groupOrderStatus,applyRefundFor', {
    get: async () => ({ order_no: 'O1', pay_status: 'paid', refund_status: 'none', use_status: 'used', used_count: 1, quantity: 1 }),
    post: async () => ({}),
  })
  s.myOrders.value = [{ order_no: 'O1', use_status: 'unused' }]
  const pending = s.refreshGroupOrders()
  s.myOrders.value.unshift({ order_no: 'O2', pay_status: 'paid', refund_status: 'none', quantity: 1 })
  await pending
  assert.equal(s.myOrders.value.length, 2)
  assert.equal(s.groupOrderStatus(s.myOrders.value[1]), '已核销')
  assert.equal(s.groupOrderStatus({ refund_status: 'refunded' }), '已退款')
  const refundable = s.myOrders.value[0]
  await s.applyRefundFor(refundable)
  assert.equal(s.groupOrderStatus(refundable), '退款审核中')
})

test('GroupBuy coordinate suggestion selects real candidates and refuses demo coordinates', async () => {
  let demo = true, saved
  const { s } = setup('views/merchant/GroupBuyView.vue', 'storeForm,resolveStoreCoordinates,coordinateTip,createStore,editStore', {
    get: async path => path.endsWith('/suggest') ? { mode: demo ? 'demo' : 'amap_live', items: [{ lng: 120.5, lat: 30.5 }] } : [],
    put: async (path, body) => { saved = { path, body } },
  })
  s.editStore({ id: 3, name: '测试门店', address: '杭州市南街' })
  await s.resolveStoreCoordinates()
  assert.equal(s.storeForm.lng, ''); assert.match(s.coordinateTip.value, /模拟/)
  demo = false; await s.resolveStoreCoordinates()
  assert.equal(s.storeForm.lng, 120.5)
  await s.createStore()
  assert.ok(saved.path.endsWith('/stores/3')); assert.equal(saved.body.lat, 30.5)
})

test('verification refreshes both operational totals and lists, duplicate booking clicks are blocked', async () => {
  const gets = [], posts = []; let resolvePost
  const { s } = setup('views/merchant/GroupBuyView.vue', 'bookingVerify,verifyBooking,verifyingBooking,voucherVerify,verifyVoucher', {
    get: async path => { gets.push(path); return [] },
    post: async path => { posts.push(path); if (path.endsWith('/booking')) await new Promise(resolve => { resolvePost = resolve }) },
  })
  s.bookingVerify.booking_code = 'B1'; s.bookingVerify.store_id = 2
  const first = s.verifyBooking(); await s.verifyBooking(); assert.equal(posts.length, 1)
  resolvePost(); await first
  assert.equal(s.verifyingBooking.value, false); assert.equal(s.bookingVerify.booking_code, '')
  assert.ok(gets.some(p => p.endsWith('/overview'))); assert.ok(gets.some(p => p.endsWith('/dashboard'))); assert.ok(gets.some(p => p.endsWith('/bookings')))
  s.voucherVerify.voucher_code = 'V1'; await s.verifyVoucher()
  assert.equal(s.voucherVerify.voucher_code, ''); assert.ok(gets.some(p => p.endsWith('/orders')))
})

test('ViralClone rejects record switches while processing and retains lists on refresh failure', async () => {
  const { s } = setup('views/merchant/ViralCloneView.vue', 'busy,studio,studios,loadAll,loadError,selectHistoryStudio', {
    get: async () => { throw new Error('网络中断') },
  })
  s.studio.id = 1; s.busy.value = true; s.selectHistoryStudio({ id: 2 })
  assert.equal(s.studio.id, 1)
  s.studios.value = [{ id: 1 }]; await s.loadAll()
  assert.equal(s.studios.value.length, 1); assert.match(s.loadError.value, /网络中断/)
})

for (const refundFirst of [false, true]) test(`H5 refund stays authoritative during concurrent refresh (refundFirst=${refundFirst})`, async () => {
  let finishRefresh, finishRefund
  const { s } = setup('views/customer/CustomerH5View.vue', 'myOrders,refreshGroupOrders,applyRefundFor,groupOrderStatus', {
    get: () => new Promise(resolve => { finishRefresh = resolve }),
    post: () => new Promise(resolve => { finishRefund = resolve }),
  })
  const old = { order_no: 'O1', pay_status: 'paid', refund_status: 'none', used_count: 0, quantity: 1, voucher_code: 'V1', can_verify: true }
  s.myOrders.value = [{ ...old }]
  const refresh = s.refreshGroupOrders(), refund = s.applyRefundFor(s.myOrders.value[0])
  if (refundFirst) { finishRefund({}); await refund; finishRefresh({ ...old }); await refresh }
  else { finishRefresh({ ...old }); await refresh; finishRefund({}); await refund }
  assert.equal(s.groupOrderStatus(s.myOrders.value[0]), '退款审核中')
  assert.equal(s.myOrders.value[0].voucher_code, null)
})

test('H5 navigation moves keyboard focus into the panel and restores it when closed', async () => {
  let focused = 0, restored = 0
  const { s } = setup('views/customer/CustomerH5View.vue', 'navigationPanel,showNavigationPanel,showStoreContact', {}, {
    context: { document: { activeElement: { focus: () => restored++ } } },
  })
  s.navigationPanel.value = { focus: () => focused++ }
  s.showStoreContact('navigation', { name: '门店', lat: 30, lng: 120 })
  // The VM callback awaits its own realm's Promise; allow that microtask queue to settle.
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(focused, 1)
  s.showNavigationPanel.value = false; await vue.nextTick()
  assert.equal(restored, 1)
})
