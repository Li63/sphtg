import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'

function setup(view, names, api = {}) {
  const source = readFileSync(resolve('src/views', view), 'utf8').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}
  vm.runInNewContext(ts.transpileModule(`${source}\nObject.assign(exports, {${names}})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, {
    exports, console, FormData, URL, localStorage: { getItem() {}, setItem() {}, removeItem() {} },
    window: { location: { origin: 'http://localhost' } }, document: { getElementById: () => ({ scrollIntoView() {} }) },
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onBeforeUnmount() {} }
      if (id === 'vue-router') return { useRoute: () => ({ meta: {}, query: {}, params: { merchantId: 1 } }), useRouter: () => ({ push() {} }) }
      if (id === '@/api/client') return { api: { get: async () => [], ...api }, makeIdempotencyKey: () => 'v9-test' }
      if (id === '@/store/session') return { pushToast() {}, refreshMerchantSummary: async () => {}, session: {} }
      return {}
    },
  })
  return exports
}

test('matrix submits whole video and normalizes a cleared end field', async () => {
  let payload
  const s = setup('merchant/MatrixView.vue', 'addClip, mashupForm, submitMashup', { post: async (_, body) => { payload = body; return {} } })
  s.addClip({ id: 1, asset_type: 'video' })
  assert.equal(s.mashupForm.clips[0].end_ms, null)
  s.mashupForm.clips[0].end_ms = ''
  await s.submitMashup()
  assert.equal(payload.clips[0].end_ms, null)
  assert.equal(payload.clips[0].start_ms, 0)
})

test('matrix displays returned QR image and replaces it on refresh', async () => {
  let n = 0
  const s = setup('merchant/MatrixView.vue', 'requestQr, qrImageUrl, qrTicket', { post: async () => ({ qr_id: `q${++n}`, qr_image_url: `data:image/svg+xml;base64,${n}` }) })
  await s.requestQr()
  assert.equal(s.qrTicket.value, 'q1')
  await s.requestQr()
  assert.equal(s.qrImageUrl.value, 'data:image/svg+xml;base64,2')
})

test('product drop uses the same validated upload flow and primary image stays single', async () => {
  let uploads = 0
  const s = setup('merchant/GroupBuyView.vue', 'dropProductImages, prodForm', { post: async (path) => {
    if (path.endsWith('/presign')) return { upload_url: '/upload' }
    if (path === '/upload') return { id: ++uploads }
    return { url: '/media/cover.png' }
  } })
  const file = new Blob(['image'], { type: 'image/png' }); file.name = 'cover.png'
  await s.dropProductImages({ dataTransfer: { files: [file, file] } }, 'cover')
  assert.equal(uploads, 1)
  assert.equal(s.prodForm.cover_image_url, '/media/cover.png')
})

test('H5 cannot add a sold-out product and opens each member operation', async () => {
  const s = setup('customer/CustomerH5View.vue', 'addToCart, cart, openMemberSection, showCouponsPanel, showRechargePanel, showPointsPanel, gbTab')
  s.addToCart({ id: 1, stock: 0 })
  assert.equal(s.cart[1], undefined)
  for (const section of ['recharge', 'points', 'coupons']) {
    await s.openMemberSection(section)
    assert.equal(s.gbTab.value, 'mine')
    assert.equal(s[{ recharge: 'showRechargePanel', points: 'showPointsPanel', coupons: 'showCouponsPanel' }[section]].value, true)
  }
})

test('H5 coupon claim uses server result and does not duplicate a claimed coupon', async () => {
  let calls = 0
  const s = setup('customer/CustomerH5View.vue', 'claimGroupCoupon, myCoupons', { post: async (path) => { calls++; assert.equal(path, '/api/v1/customer/group-buy/coupons/7/claim'); return { id: 9, campaign_id: 7, coupon_code: 'C9' } } })
  await s.claimGroupCoupon({ id: 7 })
  await s.claimGroupCoupon({ id: 7 })
  assert.equal(s.myCoupons.value.length, 1)
  assert.equal(calls, 1)
})

test('H5 login immediately restores the returning member coupon list', async () => {
  let identified = false
  const s = setup('customer/CustomerH5View.vue', 'bindCustomerMember, memberBindForm, myCoupons', {
    post: async () => { identified = true; return { nickname: '老会员' } },
    get: async (path) => { assert.equal(identified, true); assert.equal(path, '/api/v1/customer/group-buy/coupons'); return { items: [{ id: 8, coupon_code: 'C8' }] } },
  })
  s.memberBindForm.phone = '13800000001'
  await s.bindCustomerMember()
  assert.equal(s.myCoupons.value[0]?.coupon_code, 'C8')
})

test('simulator checkout, coupons and member panels have local state', () => {
  const s = setup('merchant/ShopDesignView.vue', 'simAdd, simCheckout, simOrders, simCart, shopProducts, simClaimCoupon, simClaimedCoupons, openSimPanel, simPanel')
  s.shopProducts.value = [{ id: 3, stock: 2, price_fen: 6800, title: '套餐' }]
  s.simAdd(3); s.simAdd(3); s.simAdd(3)
  assert.equal(s.simCart[3], 2)
  s.simCheckout()
  assert.equal(s.simOrders.value[0].quantity, 2)
  assert.match(s.simOrders.value[0].voucher_code, /PREVIEW/)
  s.simClaimCoupon({ id: 1 }); s.simClaimCoupon({ id: 1 })
  assert.equal(s.simClaimedCoupons.value.length, 1)
  s.openSimPanel('recharge')
  assert.equal(s.simPanel.value, 'recharge')
})

test('miniapp verify sends entered credentials and shows the offline distinction', async () => {
  const s = setup('merchant/ShopDesignView.vue', 'verifyMiniapp, verifyResult, secretInputs, state', { post: async (path, body) => {
    assert.equal(path, '/api/v1/merchant/shop-design/miniapp/verify')
    assert.equal(body.app_secret, 'private-value')
    return { valid: true, verified: false, mode: 'offline', message: '离线格式校验' }
  } })
  s.state.miniapp.app_id = 'wx0123456789abcdef'
  s.secretInputs.app_secret = 'private-value'
  await s.verifyMiniapp()
  assert.equal(s.verifyResult.value.mode, 'offline')
  assert.equal(s.state.miniapp.access_mode, 'merchant_own')
})

function miniPage(name, api = {}, wx = {}) {
  let page
  vm.runInNewContext(readFileSync(resolve('../wechat-miniapp/pages', name, `${name}.js`), 'utf8'), {
    Page(value) { page = value }, require: () => ({ config: {}, getMerchantId: () => 2, getMerchantStorage: (_, fallback) => fallback, ...api }), wx, setTimeout(fn) { fn() },
  })
  page.data = structuredClone(page.data)
  page.setData = function(values, cb) { Object.assign(this.data, values); cb?.() }
  return page
}

test('miniapp login immediately restores the returning member coupon list', async () => {
  let identified = false
  const p = miniPage('mine', {
    setMerchantStorage() {},
    post: async () => { identified = true; return { member_code: 'M1' } },
    get: async (path) => { assert.equal(identified, true); assert.equal(path, '/api/v1/customer/group-buy/coupons'); return { items: [{ id: 8, coupon_code: 'C8' }] } },
  }, { showToast() {} })
  await p.identifyMember('13800000001', '', 'M1', false)
  assert.equal(p.data.coupons[0]?.coupon_code, 'C8')
})

test('miniapp API resolves all nested media and preserves visitor session cookies', async () => {
  const storage = new Map(), requests = []
  const module = { exports: {} }
  vm.runInNewContext(readFileSync(resolve('../wechat-miniapp/utils/api.js'), 'utf8'), { module,
    require: () => ({ API_BASE_URL: 'https://api.example', MERCHANT_ID: 1 }),
    wx: { getStorageSync: key => storage.get(key), setStorageSync: (key, value) => storage.set(key, value),
      request(opts) { requests.push(opts); opts.success({ statusCode: 200, cookies: ['laike_visitor=visitor-one; Path=/api/v1/customer'], data: { code: 0, data: { detail_images: ['/media/1/a.jpg'], nested: { image_url: '/showcase/banner.jpg' } } } }) } },
  })
  const api = module.exports
  const result = await api.get('/api/v1/customer/shop/1')
  assert.equal(result.detail_images[0], 'https://api.example/media/1/a.jpg')
  assert.equal(result.nested.image_url, 'https://api.example/showcase/banner.jpg')
  await api.get('/api/v1/customer/shop/1')
  assert.equal(requests[1].header.Cookie, 'laike_visitor=visitor-one')
  assert.equal(api.resolveUrl('data:image/svg+xml;base64,a'), 'data:image/svg+xml;base64,a')
})

test('miniapp menu filters by store and drops unavailable cart items on store switch', () => {
  const p = miniPage('menu', { setMerchantStorage() {} }, { showToast() {} })
  p.data.stores = [{ id: 1 }, { id: 2 }]
  p.data.allProducts = [{ id: 1, stock: 0, applicable_store_ids: [1] }, { id: 2, stock: 4, applicable_store_ids: [2] }]
  p.onAddCart({ currentTarget: { dataset: { id: 1 } } })
  assert.equal(p.data.cartCount, 0)
  p.data.cart = { 1: 1 }
  p.onStoreChange({ detail: { value: 1 } })
  assert.equal(p.data.visibleProducts.length, 1)
  assert.equal(p.data.visibleProducts[0].id, 2)
  assert.equal(p.data.cartCount, 0)
})

test('miniapp detail add preserves the branch that can sell the product', async () => {
  const saved = new Map()
  const api = { getMerchantStorage: (key, fallback) => saved.get(key) ?? fallback, setMerchantStorage: (key, value) => saved.set(key, value), navigateSmart() {},
    resolveUrl: x => x, get: async () => ({ stores: [{ id: 1 }, { id: 2 }], products: [{ id: 3, stock: 2, applicable_store_ids: [2], detail_images: [] }] }) }
  const detail = miniPage('product', api, { showToast() {} })
  detail.data.product = { id: 3, stock: 2, applicable_store_ids: [2], stores: [{ id: 2 }] }
  detail.onAddCart()
  const menu = miniPage('menu', api)
  await menu.loadMenu()
  assert.equal(menu.data.stores[menu.data.selectedStoreIdx].id, 2)
  assert.equal(menu.data.cartCount, 1)
})

test('miniapp homepage claims real coupon with active merchant', async () => {
  let sent
  const p = miniPage('index', { post: async (path, data) => { sent = { path, data }; return { id: 1 } }, setMerchantStorage() {} }, { showToast() {} })
  await p.onClaimCoupon({ currentTarget: { dataset: { id: 7 } } })
  assert.equal(sent.path, '/api/v1/customer/group-buy/coupons/7/claim')
  assert.equal(sent.data.merchant_id, 2)
})

test('miniapp event bindings resolve to actual handlers', () => {
  for (const name of ['index', 'menu', 'orders', 'mine', 'product', 'booking', 'member']) {
    const p = miniPage(name)
    const template = readFileSync(resolve('../wechat-miniapp/pages', name, `${name}.wxml`), 'utf8')
    for (const [, handler] of template.matchAll(/(?:bind|catch)(?::)?\w+="([^"]*)"/g)) {
      assert.equal(typeof p[handler], 'function', `${name}: ${handler || 'empty event binding'}`)
    }
  }
})
