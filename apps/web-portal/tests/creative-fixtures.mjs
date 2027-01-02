import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'
import * as vue from 'vue'

export function pricingModule() {
  const exports = {}
  vm.runInNewContext(ts.transpileModule(readFileSync('src/utils/creativePricing.ts', 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, Date, setInterval, clearInterval,
    require: () => ({ ...vue, onMounted() {}, onUnmounted() {} }) })
  return exports
}

export function withQuotes(api) {
  return { get: async () => [], ...api,
    post: async (path, body, options) => path.endsWith('/quote') ? {
      quote_id: 'synthetic-quote', can_submit: true, sale_unit_price: '1.00', estimated_total: '15.00',
      balance: '100.00', remaining_balance: '85.00', billing_unit: 'second', billable_quantity: 15,
      expires_at: new Date(Date.now() + 60000).toISOString(),
    } : api.post?.(path, body, options),
  }
}
