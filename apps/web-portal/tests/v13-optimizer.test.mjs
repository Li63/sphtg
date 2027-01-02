import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'

function setup(api = {}, props = {}) {
  const text = readFileSync('src/components/PromptOptimizer.vue', 'utf8')
  const source = text.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}, events = [], notices = []
  let refreshed = 0, sequence = 0
  const context = { exports, console, defineProps: () => ({ appCode: 'video_gen', rawPrompt: '咖啡店 59 元双人套餐', variables: { price: '59 元' }, durationSec: 15, aspectRatio: '9:16', ...props }),
    defineEmits: () => (...args) => events.push(args),
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {}, onUnmounted() {} }
      if (id === '@/api/client') return { api: { get: async () => ({ models: [], balance: '100.00' }), ...api }, makeIdempotencyKey: () => `opt-${++sequence}` }
      if (id === '@/store/session') return { pushToast: (...args) => notices.push(args), refreshMerchantSummary: async () => { refreshed++ } }
      return {}
    } }
  vm.runInNewContext(ts.transpileModule(`${source}\nObject.assign(exports, {loadModels, models, selectedKey, optimize, restore, busy, selectedModel, balance, shotSummary, promptFormat, styleHint, error})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, context)
  return { s: exports, events, notices, refreshed: () => refreshed, text }
}

const model = { channel_id: 1, model_code: 'qwen-plus', label: '通义', price_label: '2.00 积分/次', sale_unit_price: '2.00', available: true, default: true }

test('optimizer uses model price and merges facts, fills results and restores original words', async () => {
  const calls = []
  const { s, events, refreshed, text } = setup({
    get: async () => ({ models: [model], balance: '100.00' }),
    post: async (path, body, options) => { calls.push({ path, body, options }); return { optimized_prompt: '专业分镜', suggested_title: '咖啡时光', shot_summary: ['细节推进'], balance: '98.00' } },
  })
  await s.loadModels(); assert.equal(s.selectedModel.value.sale_unit_price, '2.00')
  s.promptFormat.value = 'structured'; s.styleHint.value = '电影质感'
  await s.optimize()
  assert.equal(calls[0].body.raw_prompt, '咖啡店 59 元双人套餐')
  assert.equal(calls[0].body.variables.price, '59 元'); assert.equal(calls[0].body.duration_sec, 15)
  assert.equal(calls[0].body.prompt_format, 'structured'); assert.equal(calls[0].body.llm_channel_id, 1)
  assert.equal(events[0][0], 'optimized'); assert.equal(refreshed(), 1)
  assert.equal(s.shotSummary.value[0], '细节推进'); assert.equal(s.balance.value, '98.00')
  s.restore(); assert.equal(events[1][0], 'restore'); assert.equal(events[1][1], '咖啡店 59 元双人套餐')
  assert.match(text, /AI 大模型优化分镜提示词/); assert.match(text, /还原我的原话/)
})

test('optimizer keeps same idempotency key for network retry and prevents duplicate clicks', async () => {
  let complete, attempts = 0
  const keys = []
  const { s } = setup({
    get: async () => ({ models: [model], balance: '100.00' }),
    post: async (_, __, options) => { keys.push(options.idempotencyKey); attempts++; if (attempts === 1) throw new Error('连接中断'); return await new Promise(resolve => { complete = resolve }) },
  })
  await s.loadModels(); await s.optimize()
  const retry = s.optimize(); await s.optimize()
  assert.equal(keys.length, 2); assert.equal(keys[0], keys[1]); assert.equal(s.busy.value, true)
  complete({ optimized_prompt: '分镜', suggested_title: '', shot_summary: [], balance: '98.00' }); await retry
  assert.equal(s.busy.value, false)
})

test('optimizer blocks insufficient balance and preserves original text on failure', async () => {
  let posts = 0
  const { s, events } = setup({ get: async () => ({ models: [model], balance: '1.00' }), post: async () => { posts++; throw new Error('失败，已全额退回') } })
  await s.loadModels(); await s.optimize(); assert.equal(posts, 0)
  s.balance.value = '10.00'; await s.optimize(); assert.equal(posts, 1)
  assert.equal(events.length, 0); assert.match(s.error.value, /已全额退回/)
})

test('optimizer starts a fresh task after a definite refunded failure', async () => {
  const keys = []
  const { s } = setup({ get: async () => ({ models: [model], balance: '100.00' }),
    post: async (_, __, options) => { keys.push(options.idempotencyKey); throw Object.assign(new Error('优化失败，已全额退回'), { data: { task_id: 'failed', balance: '100.00' } }) },
  })
  await s.loadModels(); await s.optimize(); await s.optimize()
  assert.notEqual(keys[0], keys[1])
})
