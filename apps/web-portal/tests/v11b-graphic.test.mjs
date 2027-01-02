import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'

function moduleSource(path, extra = {}) {
  const exports = {}
  vm.runInNewContext(ts.transpileModule(readFileSync(path, 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, crypto, console, ...extra })
  return exports
}
function setup(api = {}) {
  const graphic = moduleSource('src/components/graphicCanvas.ts')
  const source = readFileSync('src/components/GraphicCanvasEditor.vue', 'utf8').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}, events = []
  const props = { studioId: 7, draft: { aspect_ratio: '3:4', theme: 'warm_cafe', pages: [graphic.createPage('warm_cafe')], exported_asset_ids: [] } }
  const scope = vue.effectScope()
  scope.run(() => vm.runInNewContext(ts.transpileModule(source + '\nObject.assign(exports, { draft, activeIndex, addPage, deletePage, movePage, applyTheme, saveDraft, exportAll, replaceImage, dirty, exportIds, error })', {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, console, structuredClone, FormData, crypto, setTimeout: () => 1, clearTimeout() {},
    defineProps: () => props, defineEmits: () => (...args) => events.push(args),
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onBeforeUnmount() {} }
      if (id === './graphicCanvas') return { ...graphic, renderPage: async () => ({ toDataURL: () => 'data:image/png;base64,TEST' }) }
      if (id === '@/api/client') return { api, makeIdempotencyKey: () => 'v11b-export' }
      return {}
    },
  }))
  return { s: exports, events, stop: () => scope.stop() }
}

test('editor adds, selects, reorders and deletes pages within bounds', () => {
  const { s, stop } = setup()
  const first = s.draft.value.pages[0].id
  s.addPage(); const second = s.draft.value.pages[1].id
  assert.equal(s.activeIndex.value, 1)
  s.movePage(-1)
  assert.equal(s.draft.value.pages[0].id, second)
  assert.equal(s.draft.value.pages[1].id, first)
  s.deletePage()
  assert.equal(s.draft.value.pages.length, 1)
  s.deletePage(); assert.equal(s.draft.value.pages.length, 1)
  for (let i = 0; i < 20; i++) s.addPage()
  assert.equal(s.draft.value.pages.length, 12)
  stop()
})

test('theme changes all pages and image replacement preserves private asset identity', () => {
  const { s, stop } = setup()
  s.addPage(); s.applyTheme('dark_luxury')
  assert.ok(s.draft.value.pages.every(p => p.bg_color === '#171A20' && p.accent_color === '#DEC086'))
  s.replaceImage({ id: 91, url: '/media/1/photo.png', media_type: 'image' })
  assert.equal(s.draft.value.pages[1].image_asset_id, 91)
  assert.equal(s.draft.value.pages[1].image_url, '/media/1/photo.png')
  stop()
})

test('export saves the draft first and uploads all pages in order', async () => {
  const calls = []
  const { s, events, stop } = setup({
    put: async (url, body) => { calls.push({ url, body }); return { graphic_draft_json: body } },
    post: async (url, body, options) => { calls.push({ url, body, options }); return { asset_ids: [71, 72], items: [] } },
  })
  s.addPage()
  await s.exportAll()
  assert.match(calls[0].url, /graphic-draft$/)
  assert.match(calls[1].url, /graphic-export$/)
  assert.equal(calls[1].body.images.length, 2)
  assert.equal(calls[1].options.idempotencyKey, 'v11b-export')
  assert.deepEqual(Array.from(s.exportIds.value), [71, 72])
  assert.ok(events.some(([event]) => event === 'exported'))
  s.draft.value.pages[0].title = '改字后需重新导出'
  await vue.nextTick()
  assert.equal(s.exportIds.value.length, 0)
  stop()
})

test('failed save prevents export and displays the error', async () => {
  let posted = false
  const { s, stop } = setup({ put: async () => { throw Error('空间不足') }, post: async () => { posted = true } })
  await s.exportAll()
  assert.equal(posted, false)
  assert.match(s.error.value, /空间不足/)
  stop()
})

test('a draft conflict blocks repeated export until the latest draft is loaded', async () => {
  let puts = 0
  const { s, stop } = setup({
    put: async () => { puts++; throw Object.assign(new Error('其他窗口已修改'), { status: 409 }) },
  })
  await s.exportAll(); await s.exportAll()
  assert.equal(puts, 1)
  assert.match(s.error.value, /其他窗口/)
  stop()
})

test('renderer exports both high resolution sizes and waits for images', async () => {
  const seen = []
  const ctx = new Proxy({ measureText: text => ({ width: text.length * 32 }) }, { get: (target, name) => target[name] || ((...args) => { if (name === 'drawImage') seen.push(args) }) })
  const graphic = moduleSource('src/components/graphicCanvas.ts', {
    document: { createElement: () => ({ width: 0, height: 0, getContext: () => ctx }), fonts: { ready: Promise.resolve() } },
    Image: class { width = 800; height = 600; naturalWidth = 800; naturalHeight = 600; set src(value) { this.onload() } },
  })
  for (const [ratio, height] of [['3:4', 1440], ['1:1', 1080]]) {
    const page = graphic.createPage('clean_editorial'); page.image_url = '/media/1/test.png'
    const canvas = await graphic.renderPage(page, ratio)
    assert.equal(canvas.width, 1080); assert.equal(canvas.height, height)
  }
  assert.equal(seen.length, 2)
})

test('renderer rejects overflowing text instead of silently exporting missing bullets', async () => {
  const ctx = new Proxy({ measureText: text => ({ width: text.length * 20 }) }, { get: (target, name) => target[name] || (() => {}) })
  const graphic = moduleSource('src/components/graphicCanvas.ts', {
    document: { createElement: () => ({ width: 0, height: 0, getContext: () => ctx }), fonts: { ready: Promise.resolve() } },
    Image: class { naturalWidth = 800; naturalHeight = 600; set src(value) { this.onload() } },
  })
  const page = graphic.createPage('warm_cafe')
  page.image_url = '/media/photo.png'; page.bullets = Array(8).fill('长文字'.repeat(80))
  await assert.rejects(graphic.renderPage(page, '1:1'), /超出|过多/)
})

test('graphic generation reuses a request key after an uncertain network failure', async () => {
  const source = readFileSync('src/views/merchant/ViralCloneView.vue', 'utf8').match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}, keys = []
  let serial = 0
  vm.runInNewContext(ts.transpileModule(source + '\nObject.assign(exports, { studio, generateGraphic })', {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, console, confirm: () => true,
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {} }
      if (id === 'vue-router') return { useRouter: () => ({ push() {} }) }
      if (id === '@/store/session') return { pushToast() {}, refreshMerchantSummary: async () => {} }
      if (id === '@/api/client') return { makeIdempotencyKey: () => `key-${++serial}`, api: {
        get: async () => [], put: async (_, body) => ({ ...body, id: 7 }),
        post: async (_, body, options) => { keys.push(options.idempotencyKey); throw new TypeError('Failed to fetch') },
      } }
      return {}
    },
  })
  exports.studio.id = 7
  await exports.generateGraphic('from_video_analysis')
  await exports.generateGraphic('from_video_analysis')
  assert.equal(keys[0], keys[1])
  exports.studio.merchant_product = '另一款产品'
  await exports.generateGraphic('from_video_analysis')
  assert.notEqual(keys[1], keys[2])
})
