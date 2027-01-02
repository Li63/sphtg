import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { createRequire } from 'node:module'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'
import { pricingModule, withQuotes } from './creative-fixtures.mjs'

const require = createRequire(import.meta.url)
const toasts = []
// Exercise the actual SFC setup with real Vue reactivity and isolated API boundaries.
function setup(view, names, api = {}) {
  if (/merchant\/(VideoGenView|ImageGenView)/.test(view)) names += ', refreshQuote'
  const source = readFileSync(resolve('src/views', view), 'utf8').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const code = ts.transpileModule(`${source}\nObject.assign(exports, {${names}})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText
  const exports = {}
  vm.runInNewContext(code, {
    exports, console, FormData, URL, window: {}, document: {},
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onBeforeUnmount() {} }
      if (id === 'vue-router') return { useRoute: () => ({ meta: {} }), useRouter: () => ({ push() {} }) }
      if (id === '@/api/client') return { api: withQuotes(api), makeIdempotencyKey: () => 'test' }
      if (id === '@/utils/creativePricing') return pricingModule()
      if (id === '@/store/session') return { pushToast(...args) { toasts.push(args) }, refreshMerchantSummary: async () => {}, session: {} }
      if (id.endsWith('.vue')) return {}
      if (id === '@/utils/storeNavigation') {
        const module = { exports: {} }
        vm.runInNewContext(ts.transpileModule(readFileSync(resolve('src/utils/storeNavigation.ts'), 'utf8'), {
          compilerOptions: { module: ts.ModuleKind.CommonJS },
        }).outputText, { exports: module.exports, URLSearchParams })
        return module.exports
      }
      return require(id)
    },
  })
  return exports
}

test('qlmai presets replace only empty or known default values independently', () => {
  const { applyProviderPreset } = setup('admin/AdminAppsPricingView.vue', 'applyProviderPreset')
  const config = { provider_type: 'qlmai', capability: 'video_gen', base_url: 'https://dashscope.aliyuncs.com/api/v1/', default_model: 'wan2.6-t2v' }
  applyProviderPreset(config)
  assert.equal(config.base_url, 'https://www.qlmai.com/api/open/v1')
  assert.equal(config.default_model, 'h3-video')
  Object.assign(config, { capability: 'image_gen', base_url: 'https://custom.example/v1', default_model: '' })
  applyProviderPreset(config)
  assert.equal(config.base_url, 'https://custom.example/v1')
  assert.equal(config.default_model, 'img-2')
  config.default_model = 'my-custom-model'
  applyProviderPreset(config)
  assert.equal(config.default_model, 'my-custom-model')
})

test('H3 same-style editor generates timed shots and switches formats with real Vue reactivity', async () => {
  const state = setup('merchant/VideoGenView.vue', 'form, promptFormat, sameStyleFields, pickTemplate')
  state.pickTemplate({ id: 1, title: '同款' })
  assert.equal(state.sameStyleFields.value.length, 4)
  Object.assign(state.form.variables, { store_name: '拾光咖啡', product_name: '双人套餐', selling_points: '只需68元' })
  await vue.nextTick()
  for (const text of ['0–5 秒', '5–10 秒', '10–15 秒', '商业广告', '推', '拉', '近景', '(S1)', '普通话', '环境声与动作声', '轻快舒缓的背景轻音乐', '画面中不要出现任何文字、字幕或水印']) {
    assert.ok(state.form.prompt.includes(text), text)
  }
  assert.doesNotMatch(state.form.prompt.split('店主 (S1) 用')[0], /68元/)
  state.form.prompt += '\n保留暖色灯光。'
  state.form.variables.product_name = '春日套餐'
  await vue.nextTick()
  assert.match(state.form.prompt, /春日套餐/)
  assert.doesNotMatch(state.form.prompt, /双人套餐/)
  assert.match(state.form.prompt, /保留暖色灯光/)
  state.promptFormat.value = 'structured'
  await vue.nextTick()
  for (const text of ['integrated_multimodal_description:', '[Shot 1]', '[Shot 2] At 00:05.000,', '[Shot 3] At 00:10.000,', 'overall_soundscape:', 'non_diegetic_music:', '<d>[Chinese]', '(S1)']) {
    assert.ok(state.form.prompt.includes(text), text)
  }
  state.form.duration_sec = 30
  await vue.nextTick()
  assert.match(state.form.prompt, /\[Shot 2\] At 00:10\.000,/)
  assert.match(state.form.prompt, /\[Shot 3\] At 00:20\.000,/)
  state.promptFormat.value = 'natural'
  await vue.nextTick()
  assert.match(state.form.prompt, /20–30 秒/)
  assert.doesNotMatch(state.form.prompt, /integrated_multimodal_description/)
  assert.match(state.form.prompt, /保留暖色灯光/)
})

test('H3 shot boundaries cover custom durations without gaps or overruns', async () => {
  const { form, pickTemplate } = setup('merchant/VideoGenView.vue', 'form, pickTemplate')
  pickTemplate({ id: 1, title: '同款' })
  for (const duration of [1, 2, 4, 5, 7, 10, 15, 16, 30, 45, 59, 60]) {
    form.duration_sec = duration
    await vue.nextTick()
    const spans = Array.from(form.prompt.matchAll(/(\d+)–(\d+) 秒/g), (match) => [Number(match[1]), Number(match[2])])
    assert.ok(spans.length > 0)
    assert.equal(spans[0][0], 0)
    assert.equal(spans.at(-1)[1], duration)
    spans.forEach(([start, end], i) => {
      assert.ok(end > start)
      if (i) assert.equal(start, spans[i - 1][1])
    })
  }
})

test('H3 resolution defaults and long duration fallback are submitted with optimization', async () => {
  let payload
  const state = setup('merchant/VideoGenView.vue', 'form, loadAll, submitVideo', {
    get: async (path) => path.endsWith('/video-models') ? { provider_type: 'qlmai', default_model: 'h3-video', models: [{ model_code: 'h3-video' }] } : [],
    post: async (_, body) => { payload = body; return { task_id: 'h3' } },
  })
  await state.loadAll()
  assert.equal(state.form.resolution, '768p')
  assert.equal(state.form.optimize_prompt, false)
  state.form.title = '测试 H3'
  state.form.prompt = '真实门店咖啡特写'
  state.form.resolution = '1080p'
  state.form.optimize_prompt = true
  await state.refreshQuote()
  await state.submitVideo()
  assert.equal(payload.resolution, '1080p')
  assert.equal(payload.optimize_prompt, true)
  for (const resolution of ['1080p', '960p']) {
    state.form.duration_sec = 15
    state.form.resolution = resolution
    await vue.nextTick()
    assert.equal(state.form.resolution, resolution)
    const before = toasts.length
    state.form.duration_sec = 16
    await vue.nextTick()
    assert.equal(state.form.resolution, '768p')
    assert.ok(toasts.slice(before).some(([text]) => /768p/.test(text)))
  }
  state.form.optimize_prompt = false
  await state.refreshQuote()
  await state.submitVideo()
  assert.equal(payload.resolution, '768p')
  assert.equal(payload.optimize_prompt, false)
})

test('H3 controls and format labels are exposed in the template', () => {
  const view = readFileSync(resolve('src/views/merchant/VideoGenView.vue'), 'utf8').split('<script setup')[0]
  for (const text of ['自然语言分镜（推荐）', 'H3 结构化格式', '清晰度（分辨率）', '768p（清晰试稿）',
    '1080p（高清商业成片，≤15秒）', '720p（标准竖屏）', '480p（低分辨率试构图）', '开启官方提示词优化',
    '本次扣费以确认报价为准', 'PromptOptimizer', 'v-model="form.optimize_prompt"', 'v-model="form.resolution"', 'v-model="promptFormat"']) {
    assert.ok(view.includes(text), text)
  }
  assert.doesNotMatch(view, /v-if="sameStyleSource" class="same-style-editor/)
})

test('H3 template and group-buy entry retain dynamic timing and manual camera edits', async () => {
  const state = setup('merchant/VideoGenView.vue', 'pickTemplate, form, promptFormat, gbProducts, stores, fillFromGroupBuy')
  state.pickTemplate({ id: 4, title: '商业广告', duration_sec: 15,
    user_prompt_template: '商业广告，店主 (S1) 用普通话说：“{store_name}{product_name}{selling_points}”' })
  state.gbProducts.value = [{ id: 5, title: '春日双人餐', price_fen: 8800, status: 'on_sale', content_desc: '当天现做' }]
  state.stores.value = [{ name: '春日小店' }]
  state.fillFromGroupBuy('5')
  await vue.nextTick()
  assert.match(state.form.prompt, /10–15 秒/)
  assert.match(state.form.prompt, /春日小店.*春日双人餐.*八十八点零零元/)
  assert.doesNotMatch(state.form.prompt.split('店主 (S1) 用')[0], /88\.00元/)
  state.form.prompt = state.form.prompt.replace('缓慢向前推进', '从左侧缓慢推进')
  state.form.duration_sec = 30
  await vue.nextTick()
  assert.match(state.form.prompt, /20–30 秒/)
  assert.match(state.form.prompt, /从左侧缓慢推进/)
  state.promptFormat.value = 'structured'
  await vue.nextTick()
  assert.match(state.form.prompt, /\[Shot 2\] At 00:10\.000,/)
  assert.match(state.form.prompt, /从左侧缓慢推进/)
})

test('H3 long duration also corrects a newly selected high resolution', async () => {
  const { form } = setup('merchant/VideoGenView.vue', 'form')
  form.duration_sec = 30
  await vue.nextTick()
  form.resolution = '1080p'
  await vue.nextTick()
  assert.equal(form.resolution, '768p')
})

test('H3 format markers survive manual subject edits and removed shots restore their edits', async () => {
  const { form, promptFormat, trackManualPromptEdit, pickTemplate } = setup('merchant/VideoGenView.vue', 'form, promptFormat, trackManualPromptEdit, pickTemplate')
  pickTemplate({ id: 1, title: '同款' })
  await vue.nextTick()
  form.prompt = form.prompt.replace('发型', '马尾发型')
  trackManualPromptEdit()
  promptFormat.value = 'structured'
  await vue.nextTick()
  assert.match(form.prompt, /<Subject 1> 店主 \(S1\).*马尾发型/)
  form.prompt = form.prompt.replace('从左向右缓慢横摇', '从右向左缓慢横摇')
  trackManualPromptEdit()
  form.duration_sec = 1
  await vue.nextTick()
  assert.doesNotMatch(form.prompt, /横摇|\[Shot 2\]/)
  form.duration_sec = 15
  await vue.nextTick()
  assert.match(form.prompt, /\[Shot 2\] At 00:05\.000, .*从右向左缓慢横摇/)
})

for (const view of ['VideoGenView.vue', 'ImageGenView.vue']) {
  test(`${view}: editing a product does not rewrite overlapping store or manual text`, async () => {
    const state = setup(`merchant/${view}`, 'pickTemplate, form')
    state.pickTemplate({ id: 3, title: '同名词测试', user_prompt_template: '为{store_name}展示{product_name}，{selling_points}。' })
    state.form.variables.store_name = '咖啡工坊'
    state.form.variables.product_name = '咖啡'
    await vue.nextTick()
    state.form.prompt += '背景保留咖啡色。'
    state.form.variables.product_name = '红茶'
    await vue.nextTick()
    assert.match(state.form.prompt, /咖啡工坊展示红茶/)
    assert.match(state.form.prompt, /背景保留咖啡色/)
  })
  test(`${view}: every schema field, including promotion headline, updates public prompt`, async () => {
    const state = setup(`merchant/${view}`, 'pickTemplate, form')
    state.pickTemplate({ id: 2, title: '宣传模板', user_prompt_template: '{store_name}：{product_name}，{selling_points}，{scene_style}',
      variables_schema: [{ key: 'headline', label: '宣传主题' }, { key: 'product_name', label: '商品名' }, { key: 'offer_text', label: '优惠' }, { key: 'store_name', label: '门店' }],
    })
    state.form.variables.headline = '周末到店礼'
    state.form.variables.product_name = '春日花束'
    await vue.nextTick()
    assert.match(state.form.prompt, /周末到店礼/)
    state.form.variables.headline = '新店开业礼'
    await vue.nextTick()
    assert.match(state.form.prompt, /新店开业礼/)
    assert.doesNotMatch(state.form.prompt, /周末到店礼/)
  })
  test(`${view}: template fields update public prompt, preserve manual additions and fill product aliases`, async () => {
    const state = setup(`merchant/${view}`, 'pickTemplate, form, gbProducts, stores, ' + (view.startsWith('Video') ? 'fillFromGroupBuy' : 'fillFromProduct'))
    state.pickTemplate({ id: 1, title: '测试模板', duration_sec: 60, style: '自然光',
      user_prompt_template: '为{store_name}展示{product_name}，卖点：{selling_points}，风格：{scene_style}。',
      variables_schema: [{ key: 'store_name', label: '门店名' }, { key: 'product_title', label: '套餐名' }, { key: 'price', label: '价格' }, { key: 'selling_points', label: '卖点' }],
    })
    state.form.variables.store_name = '花间小店'
    state.form.variables.product_title = '鲜花礼盒'
    await vue.nextTick()
    assert.match(state.form.prompt, /花间小店.*鲜花礼盒/)
    assert.doesNotMatch(state.form.prompt, /\{\w+\}/)
    state.form.prompt += '请保留包装上的文字。'
    state.form.variables.product_title = '春日花束'
    await vue.nextTick()
    assert.match(state.form.prompt, /春日花束/)
    assert.doesNotMatch(state.form.prompt, /鲜花礼盒/)
    assert.match(state.form.prompt, /请保留包装上的文字/)
    state.gbProducts.value = [{ id: 8, title: '团购花篮', price_fen: 6800, content_desc: '当日鲜花', status: 'on_sale' }]
    state.stores.value = [{ name: '花店' }]
    ;(state.fillFromGroupBuy || state.fillFromProduct)('8')
    await vue.nextTick()
    assert.match(state.form.prompt, /团购花篮/)
    assert.match(state.form.prompt, /68/)
    assert.equal(state.form.variables.product_title, '团购花篮')
    if (view.startsWith('Video')) assert.equal(state.form.duration_sec, 60)
  })
}

test('map sends kilometer conversion and selected location coordinates', async () => {
  let payload
  const state = setup('merchant/MapLeadsView.vue', 'searchForm, radiusKm, selectSuggestion, searchPois, invalidateLocation', {
    post: async (_, body) => { payload = body; return { items: [] } },
  })
  state.selectSuggestion({ name: '西湖广场', lng: 120.1, lat: 30.2 })
  state.radiusKm.value = 15.8
  await state.searchPois()
  assert.equal(payload.radius_m, 15800)
  assert.equal(payload.center_lng, 120.1)
  assert.equal(payload.center_lat, 30.2)
  state.invalidateLocation()
  assert.equal(state.searchForm.center_lng, null)
  assert.equal(state.searchForm.center_lat, null)
})

test('all top video showcases enter the same simple editor, including uncatalogued cases', async () => {
  const state = setup('merchant/VideoGenView.vue', 'useShowcaseAsSameStyle, form, sameStyleFields, tab')
  await state.useShowcaseAsSameStyle({ app_code: 'digital_human', title: '品牌口播案例', category: '品牌口播' })
  await vue.nextTick()
  assert.equal(state.tab.value, 'create')
  assert.equal(state.sameStyleFields.value.length, 4)
  assert.match(state.form.prompt, /品牌口播案例/)
})

test('map does not replace a newly selected center with an old query response', async () => {
  let complete
  const state = setup('merchant/MapLeadsView.vue', 'searchForm, selectSuggestion, searchPois', {
    post: () => new Promise((resolve) => { complete = resolve }),
  })
  state.selectSuggestion({ name: '地点A', lng: 120.1, lat: 30.2 })
  const pending = state.searchPois()
  state.selectSuggestion({ name: '地点B', lng: 121.1, lat: 31.2 })
  complete({ center: { lng: 120.1, lat: 30.2 }, items: [] })
  await pending
  assert.equal(state.searchForm.location, '地点B')
  assert.equal(state.searchForm.center_lng, 121.1)
})

test('product edit copies image arrays and sends explicit removal', async () => {
  let payload
  const state = setup('merchant/GroupBuyView.vue', 'editProduct, prodForm, createProduct', {
    put: async (_, body) => { payload = structuredClone(body); return {} },
  })
  const product = { id: 3, title: '套餐', price_fen: 6800, original_price_fen: 9800, stock: 3, valid_days: 30, detail_images: ['/media/1/a.png'], cover_image_url: '/media/1/a.png', applicable_store_ids: [1], status: 'on_sale' }
  state.editProduct(product)
  state.prodForm.detail_images.splice(0, 1)
  state.prodForm.cover_image_url = ''
  assert.equal(product.detail_images.length, 1)
  await state.createProduct()
  assert.equal(payload.cover_image_url, '')
  assert.deepEqual(payload.detail_images, [])
})

test('video model default loads and submission keeps the new video outside the asset library', async () => {
  let payload
  const state = setup('merchant/VideoGenView.vue', 'loadAll, form, submitVideo, tab', {
    get: async (path) => path.endsWith('/video-models') ? {
      default_model: 'h3-video-flex', models: [{ model_code: 'h3-video-flex', label: 'Flex', is_default: true }],
    } : [],
    post: async (_, body) => { payload = body; return { task_id: 'task-selected' } },
  })
  await state.loadAll()
  assert.equal(state.form.model_code, 'h3-video-flex')
  state.form.title = '产品展示'
  state.form.prompt = '拍摄本店产品'
  await state.refreshQuote()
  await state.submitVideo()
  assert.equal(payload.model_code, 'h3-video-flex')
  assert.equal(payload.add_to_library, false)
  assert.equal(state.tab.value, 'mine')
})

test('free description stays empty and preserves merchant words when quick fields or timing change', async () => {
  const state = setup('merchant/VideoGenView.vue', 'form, promptFormat')
  assert.equal(state.form.prompt, '')
  state.form.variables.product_name = '双人套餐'
  await vue.nextTick()
  assert.equal(state.form.prompt, '')
  state.form.prompt = '想拍一个温暖的咖啡店故事'
  state.form.duration_sec = 30
  state.promptFormat.value = 'structured'
  state.form.variables.selling_points = '当天现磨'
  await vue.nextTick()
  assert.equal(state.form.prompt, '想拍一个温暖的咖啡店故事')
})

for (const action of ['openQuickPublish', 'openPublishModal', 'goToMatrix']) {
  test(`${action}: waits for successful library inclusion before continuing`, async () => {
    let complete, calls = 0, navigated = false
    const state = setup('merchant/VideoGenView.vue', `${action}, showQuickPub, pubTarget, router, creations, addingAssets`, {
      post: (path) => {
        assert.equal(path, '/api/v1/merchant/assets/42/add-to-library')
        calls++
        return new Promise((resolve) => { complete = resolve })
      },
    })
    state.router.push = async () => { navigated = true }
    const creation = { asset_id: 42, in_library: false, title: '成片' }
    state.creations.value = [creation]
    const pending = state[action](creation)
    assert.equal(state.showQuickPub.value, false)
    assert.equal(state.pubTarget.value, null)
    assert.equal(navigated, false)
    assert.equal(state.addingAssets.has(42), true)
    complete({ in_library: true })
    await pending
    assert.equal(creation.in_library, true)
    assert.equal(state.addingAssets.size, 0)
    assert.equal(action === 'goToMatrix' ? navigated : action === 'openQuickPublish' ? state.showQuickPub.value : !!state.pubTarget.value, true)
    await state[action](creation)
    assert.equal(calls, 1, 'already listed videos do not create a second request')
  })

  test(`${action}: library failure blocks publishing or navigation and allows retry`, async () => {
    let calls = 0, navigated = false
    const state = setup('merchant/VideoGenView.vue', `${action}, showQuickPub, pubTarget, router, addingAssets`, {
      post: async () => { calls++; throw new Error('入库失败') },
    })
    state.router.push = async () => { navigated = true }
    const creation = { asset_id: 42, in_library: false, title: '成片' }
    await state[action](creation)
    assert.equal(state.showQuickPub.value, false)
    assert.equal(state.pubTarget.value, null)
    assert.equal(navigated, false)
    assert.equal(creation.in_library, false)
    assert.equal(state.addingAssets.size, 0)
    await state[action](creation)
    assert.equal(calls, 2)
  })
}

test('manual library inclusion updates all matching rows and ignores repeated clicks while pending', async () => {
  let complete, calls = 0
  const state = setup('merchant/VideoGenView.vue', 'ensureInLibrary, creations', {
    post: () => { calls++; return new Promise((resolve) => { complete = resolve }) },
  })
  const creation = { asset_id: 42, in_library: false }
  state.creations.value = [{ ...creation }]
  const pending = state.ensureInLibrary(creation)
  assert.equal(await state.ensureInLibrary(creation), false)
  complete({ in_library: true })
  assert.equal(await pending, true)
  assert.equal(state.creations.value[0].in_library, true)
  assert.equal(calls, 1)
})

test('asset preview identifies all media types and clears playback state on close', async () => {
  const state = setup('merchant/AssetsView.vue', 'openPreview, closePreview, previewDialog, previewTarget, previewType')
  let opened = 0, closed = 0
  state.previewDialog.value = { showModal() { opened++ }, close() { closed++ } }
  for (const kind of ['video', 'image', 'audio']) {
    await state.openPreview({ name: kind, media_type: kind, url: `/media/${kind}` })
    assert.equal(state.previewType.value, kind)
    assert.equal(state.previewTarget.value.url, `/media/${kind}`)
    state.closePreview()
    assert.equal(state.previewTarget.value, null)
  }
  assert.equal(opened, 3)
  assert.equal(closed, 3)
})
