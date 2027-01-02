import { readFileSync, existsSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'

function load(file) {
  const exports = {}
  vm.runInNewContext(ts.transpileModule(readFileSync(file, 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, Date, setInterval, clearInterval,
    require: id => id === 'vue' ? { ...vue, onMounted() {}, onUnmounted() {} } : load(`src/utils/${id.split('/').at(-1)}.ts`) })
  return exports
}
const pricingPath = 'src/utils/creativePricing.ts'

test('model totals multiply rounded cents by selected seconds, image count or one call', () => {
  assert.ok(existsSync(pricingPath), 'shared pricing implementation exists')
  const { modelEstimate } = load(pricingPath)
  assert.equal(modelEstimate({ sale_unit_price: '1.01', billing_unit: 'second' }, 15).total, '15.15')
  assert.equal(modelEstimate({ sale_unit_price: '1.01', billing_unit: 'second' }, 30).total, '30.30')
  assert.equal(modelEstimate({ sale_unit_price: '5.00', billing_unit: 'second' }, 15).label, '15 秒预计 75.00 积分 · 5.00 积分/秒')
  assert.equal(modelEstimate({ sale_unit_price: '5.00', billing_unit: 'second' }, 30).label, '30 秒预计 150.00 积分 · 5.00 积分/秒')
  assert.equal(modelEstimate({ sale_unit_price: '2.00', billing_unit: 'call' }, 60).label, '预计 2.00 积分 · 2.00 积分/次')
  assert.equal(modelEstimate({ sale_unit_price: '2.00', billing_unit: 'call' }, 60).total, '2.00')
  assert.equal(modelEstimate({ sale_unit_price: '3.33', billing_unit: 'image' }, 15, 6).total, '19.98')
  assert.equal(modelEstimate({ sale_unit_price: null, billing_unit: 'second' }, 15).priced, false)
  assert.equal(modelEstimate({ sale_unit_price: '0.00', billing_unit: 'second' }, 15).priced, false)
  assert.equal(modelEstimate({ sale_unit_price: '2.00', billing_unit: 'second' }, 0).priced, false)
})

test('quote state rejects stale responses, expires, and keeps retries on one idempotency key', async () => {
  assert.ok(existsSync(pricingPath))
  const { useCreativeQuote } = load(pricingPath)
  const params = vue.ref({ model_code: 'one', duration_sec: 15 })
  const pending = []
  let n = 0
  const state = useCreativeQuote(() => 'video_gen', () => params.value, {
    post: (_, body) => new Promise(resolve => pending.push({ body, resolve })),
  }, () => `retry-${++n}`)
  await vue.nextTick()
  params.value = { model_code: 'two', duration_sec: 30 }
  await vue.nextTick()
  const quote = { quote_id: 'q2', sale_unit_price: '2.00', estimated_total: '60.00', balance: '100.00', remaining_balance: '40.00', can_submit: true, expires_at: new Date(Date.now() + 60000).toISOString() }
  pending[1].resolve(quote); await Promise.resolve(); await vue.nextTick()
  pending[0].resolve({ ...quote, quote_id: 'old' }); await Promise.resolve(); await vue.nextTick()
  assert.equal(state.quote.value.quote_id, 'q2')
  assert.equal(state.canSubmit.value, true)
  const key = state.submissionKey({ title: 'same' })
  assert.equal(state.submissionKey({ title: 'same' }), key)
  assert.notEqual(state.submissionKey({ title: 'changed' }), key)
  state.now.value = Date.now() + 120000
  assert.equal(state.canSubmit.value, false)
  assert.match(state.message.value, /过期/)
})

test('quote denies insufficient funds and invalidates when parameters change', async () => {
  assert.ok(existsSync(pricingPath))
  const { useCreativeQuote } = load(pricingPath)
  const params = vue.ref({ model_code: 'one', duration_sec: 15 })
  const state = useCreativeQuote(() => 'video_gen', () => params.value, { post: async () => ({ quote_id: 'q', can_submit: false, balance: '1.00', estimated_total: '20.00', expires_at: new Date(Date.now() + 60000).toISOString() }) }, () => 'key')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(state.canSubmit.value, false)
  assert.match(state.message.value, /余额不足/)
  params.value = { model_code: '', duration_sec: 15 }
  await vue.nextTick()
  assert.equal(state.quote.value, null)
})

test('video and image creation show authoritative balances and forward quote snapshots', () => {
  for (const view of ['VideoGenView', 'ImageGenView']) {
    const text = readFileSync(`src/views/merchant/${view}.vue`, 'utf8')
    assert.match(text, /quote_id:/)
    assert.match(text, /QuoteSummary/)
    assert.match(text, /submissionKey/)
    assert.match(text, /!canSubmit/)
  }
  const video = readFileSync('src/views/merchant/VideoGenView.vue', 'utf8')
  assert.match(video, /PromptOptimizer/)
  assert.doesNotMatch(video, /成功额外 \+5 积分|与720p同价更清|超省积分/)
})

test('unknown creation outcome replays original quote and key after refreshing the displayed quote', () => {
  const { useCreativeQuote } = load(pricingPath)
  let n = 0
  const state = useCreativeQuote(() => 'video_gen', () => ({}), {}, () => `key-${++n}`)
  const first = state.prepareSubmission({ title: 'same', quote_id: 'old' })
  const key = state.submissionKey(first)
  const retry = state.prepareSubmission({ title: 'same', quote_id: 'new' })
  assert.equal(retry.quote_id, 'old')
  assert.equal(state.submissionKey(retry), key)
  state.submitted()
  assert.equal(state.prepareSubmission({ title: 'same', quote_id: 'new' }).quote_id, 'new')
})
