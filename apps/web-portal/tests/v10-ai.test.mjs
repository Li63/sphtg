import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'
import { pricingModule, withQuotes } from './creative-fixtures.mjs'

function setup(path, names, api = {}) {
  if (/merchant\/(VideoGenView|ImageGenView)/.test(path)) names += ', refreshQuote'
  const source = readFileSync(resolve('src', path), 'utf8').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}
  vm.runInNewContext(ts.transpileModule(`${source}\nObject.assign(exports, {${names}})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, console, confirm: () => true,
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onBeforeUnmount() {} }
      if (id === 'vue-router') return { useRoute: () => ({ meta: {} }), useRouter: () => ({ push() {} }) }
      if (id === '@/api/client') return { api: withQuotes(api), makeIdempotencyKey: () => 'v10' }
      if (id === '@/utils/creativePricing') return pricingModule()
      if (id === '@/store/session') return { pushToast() {}, refreshMerchantSummary: async () => {} }
      return {}
    },
  })
  return exports
}

test('spoken numbers and pauses leave shot timing intact', async () => {
  const s = setup('views/merchant/VideoGenView.vue', 'preprocessSpokenText, form, pickTemplate')
  s.pickTemplate({ id: 1, title: '同款' })
  for (const [text, expected] of [['59元', '五十九元'], ['68.5元', '六十八点五元'], ['100%', '百分之百'], ['2人', '两人'], ['2.2人', '二点二人'], ['110元', '一百一十元']]) {
    assert.equal(s.preprocessSpokenText(text), expected)
  }
  s.form.variables.selling_points = '2人只需59元'
  await vue.nextTick()
  assert.match(s.form.prompt, /两人只需五十九元/)
  assert.match(s.form.prompt, /0–5 秒/)
  assert.match(s.form.prompt, /画面中绝对不要出现任何中英文文字/)
})

const models = [
  { channel_id: 7, model_code: 'same', provider_type: 'joojo', label: 'A', ratios: ['1:1'], resolutions: ['720p'], durations: [5, 10], default: true },
  { channel_id: 8, model_code: 'same', provider_type: 'joojo', label: 'B', ratios: ['9:16'], resolutions: ['1080p'], durations: [8] },
]

test('video selection disambiguates identical codes across channels and aligns capabilities', async () => {
  let payload
  const s = setup('views/merchant/VideoGenView.vue', 'loadAll, form, modelSelection, submitVideo', {
    get: async path => path.endsWith('/video-models') ? { models, default_model: 'same', default_channel_id: 7 } : [],
    post: async (_, body) => { payload = body; return {} },
  })
  await s.loadAll()
  s.modelSelection.value = '8:same'
  await vue.nextTick()
  assert.equal(s.form.channel_id, 8)
  assert.equal(s.form.resolution, '1080p')
  assert.equal(s.form.duration_sec, 8)
  assert.equal(s.form.aspect_ratio, '9:16')
  s.form.title = '展示'
  s.form.prompt = '商品细节特写'
  await s.refreshQuote()
  await s.submitVideo()
  assert.equal(payload.channel_id, 8)
  assert.equal(payload.model_code, 'same')
})

test('image loads catalog and sends chosen channel and model', async () => {
  let payload
  const s = setup('views/merchant/ImageGenView.vue', 'loadAll, form, modelSelection, submitImage', {
    get: async path => path.endsWith('/image-models') ? { models, default_model: 'same', default_channel_id: 7 } : [],
    post: async (_, body) => { payload = body; return {} },
  })
  await s.loadAll()
  s.modelSelection.value = '8:same'
  s.form.title = '图片'
  s.form.prompt = '杯子产品摄影'
  await s.refreshQuote()
  await s.submitImage()
  assert.equal(payload.channel_id, 8)
  assert.equal(payload.model_code, 'same')
})

test('admin channel editor presets, model toggles and save never repost masked key', async () => {
  let payload
  const s = setup('components/AIChannelsManager.vue', 'addChannel, channels, applyPreset, addModel, saveChannel', {
    post: async (_, body) => { payload = body; return { ...body, id: 1, api_key_masked: '****test', has_api_key: true } },
  })
  s.addChannel()
  const row = s.channels.value[0]
  row.provider_type = 'joojo'
  s.applyPreset(row)
  s.addModel(row)
  row.models_json[0].id = 'image-one'
  row.api_key = '****test'
  await s.saveChannel(row)
  assert.equal(payload.base_url, 'https://xbf.joojo.cn/v1')
  assert.equal(payload.models_json[0].enabled, true)
  assert.equal(payload.api_key, undefined)
})

test('template selection aligns model constraints and preserves valid Joojo long clips', async () => {
  const s = setup('views/merchant/VideoGenView.vue', 'loadAll, form, pickTemplate', {
    get: async path => path.endsWith('/video-models') ? { models, default_model: 'same', default_channel_id: 7 } : [],
  })
  await s.loadAll()
  await vue.nextTick()
  s.pickTemplate({ id: 1, title: '新模板', duration_sec: 7, aspect_ratio: '16:9' })
  assert.equal(s.form.aspect_ratio, '1:1')
  assert.ok([5, 10].includes(s.form.duration_sec))
  s.pickTemplate({ id: 2, title: '长模板', duration_sec: 30, aspect_ratio: '16:9' })
  assert.equal(s.form.duration_sec, 30)
  assert.equal(s.form.aspect_ratio, '1:1')
})

test('image template selection realigns ratio', async () => {
  const s = setup('views/merchant/ImageGenView.vue', 'loadAll, form, pickTemplate', {
    get: async path => path.endsWith('/image-models') ? { models, default_model: 'same', default_channel_id: 7 } : [],
  })
  await s.loadAll()
  await vue.nextTick()
  s.pickTemplate({ id: 1, title: '海报', aspect_ratio: '16:9' })
  assert.equal(s.form.aspect_ratio, '1:1')
})
