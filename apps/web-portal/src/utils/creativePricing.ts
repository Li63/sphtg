import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

export type PricedModel = { sale_unit_price?: string | null; billing_unit?: string; priced?: boolean }
const unitNames: Record<string, string> = { second: '秒', image: '张', call: '次', piece: '张', set: '套', page: '页' }

export function pointsCents(value: unknown): bigint | null {
  if (typeof value !== 'string' || !/^\d+(?:\.\d{1,2})?$/.test(value)) return null
  const [whole, decimal = ''] = value.split('.')
  return BigInt(whole) * 100n + BigInt(decimal.padEnd(2, '0'))
}
function pointsText(cents: bigint) { return `${cents / 100n}.${String(cents % 100n).padStart(2, '0')}` }

export function modelEstimate(model: PricedModel | undefined, duration = 15, imageQuantity = 1) {
  const cents = pointsCents(model?.sale_unit_price)
  const unit = model?.billing_unit || ''
  const quantity = unit === 'second' ? Number(duration) : unit === 'image' ? imageQuantity : 1
  if (model?.priced === false || cents === null || cents <= 0n || !Number.isInteger(quantity) || quantity < 1 || quantity > 60) {
    return { priced: false, total: '—', unitLabel: '暂未定价', label: '暂未定价，请联系管理员', quantity }
  }
  const total = pointsText(cents * BigInt(quantity))
  const unitLabel = `${pointsText(cents)} 积分/${unitNames[unit] || '次'}`
  return { priced: true, total, unitLabel, label: `${unit === 'second' ? `${quantity} 秒` : ''}预计 ${total} 积分 · ${unitLabel}`, quantity }
}

export type CreativeQuote = {
  quote_id: string; sale_unit_price: string; billing_unit: string; billable_quantity: number;
  estimated_total: string; balance: string; remaining_balance: string; can_submit: boolean; expires_at: string;
}

/** A quote is immediately invalidated when its input changes. Old HTTP responses cannot revive it. */
export function useCreativeQuote(app: () => string, params: () => Record<string, any>,
  api: { post: (path: string, body: any, options?: { idempotencyKey: string }) => Promise<any> }, makeKey: (prefix?: string) => string) {
  const quote = ref<CreativeQuote | null>(null), loading = ref(false), error = ref(''), now = ref(Date.now())
  let revision = 0, submittedFingerprint = '', retryKey = '', interval: ReturnType<typeof setInterval> | undefined
  let retainedPayload: Record<string, any> | null = null, retainedApp = ''
  const retryAvailable = ref(false)
  const expires = computed(() => quote.value ? Date.parse(quote.value.expires_at) : 0)
  const expired = computed(() => !!quote.value && (!Number.isFinite(expires.value) || now.value >= expires.value))
  const canSubmit = computed(() => !!quote.value?.can_submit && !expired.value && !loading.value && !error.value)
  const message = computed(() => loading.value ? '正在确认最新报价…' : error.value || (expired.value ? '报价已过期，请重新确认' : !quote.value ? '请选择已定价的模型' : !quote.value.can_submit ? '余额不足，请先充值' : '价格已确认，按此报价扣费'))
  async function refresh() {
    const current = ++revision
    quote.value = null; error.value = ''; now.value = Date.now()
    const body = { ...params() }, code = app()
    if (!body.model_code) { loading.value = false; return }
    loading.value = true
    try {
      const result = await api.post(`/api/v1/merchant/creative/${code}/quote`, body)
      if (current === revision) quote.value = result
    } catch (cause: any) {
      if (current === revision) error.value = cause.message || '报价获取失败，请重新确认'
    } finally { if (current === revision) loading.value = false }
  }
  watch(() => JSON.stringify([app(), params()]), refresh, { immediate: true, flush: 'sync' })
  onMounted(() => { interval = setInterval(() => { now.value = Date.now() }, 1000) })
  onUnmounted(() => { revision++; if (interval) clearInterval(interval) })
  function submissionKey(payload: Record<string, any>) {
    const { quote_id: _quoteId, ...content } = payload
    const fingerprint = JSON.stringify([app(), content])
    if (!retryKey || fingerprint !== submittedFingerprint) { retryKey = makeKey(`creative_${app()}`); submittedFingerprint = fingerprint }
    return retryKey
  }
  function prepareSubmission(payload: Record<string, any>) {
    const { quote_id: _quoteId, ...content } = payload
    const fingerprint = JSON.stringify([app(), content])
    if (retainedPayload && fingerprint === submittedFingerprint) return JSON.parse(JSON.stringify(retainedPayload))
    retainedPayload = JSON.parse(JSON.stringify(payload)); retainedApp = app()
    submissionKey(payload)
    return JSON.parse(JSON.stringify(retainedPayload))
  }
  async function replaySubmission() {
    if (!retainedPayload || !retryKey) throw new Error('没有待查询的提交')
    return api.post(`/api/v1/merchant/creative/${retainedApp}/creations`, retainedPayload, { idempotencyKey: retryKey })
  }
  function submitted() { retryKey = ''; submittedFingerprint = ''; retainedPayload = null; retainedApp = ''; retryAvailable.value = false }
  function invalidate(message = '价格已变更，请重新确认报价') { revision++; quote.value = null; loading.value = false; error.value = message }
  return { quote, loading, error, now, expired, canSubmit, message, refresh, submissionKey, prepareSubmission, replaySubmission, retryAvailable, submitted, invalidate }
}
