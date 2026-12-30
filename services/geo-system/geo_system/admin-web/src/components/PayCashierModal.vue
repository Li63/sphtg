<!--
  PayCashierModal 收银台弹窗(两步式)。

  设计参考成熟收银台(独角数卡 / Jeepay / 微信支付官方规范 / Vant·NutUI / Stripe)共识:
    Step 1 选金额 + 品牌化支付方式卡片 → Step 2 二维码大字金额 + 倒计时 + 状态机。

  铁律:
    - 支付成功以【后端订单状态】为唯一权威(后端由「回调入账」驱动,主动查单兜底回调丢失);
      本组件只轮询只读、绝不前端自判成功。
    - 微信 Native 的 code_url(weixin://wxpay/bizpayurl?pr=...)是 scheme 不是链接,只能编码成二维码,
      传给 <a-qrcode :value> 时【原样】传、绝不 encodeURIComponent。
    - 定时器(轮询/倒计时/自动关闭)四处收口清理:终态、过期、关闭、卸载,防离开后仍打接口。
    - API 由 props 注入(createRecharge/queryOrder/syncOrder),解耦 portal(/api/v1/portal/*)
      与 agent(/api/v1/agent/*)前缀,两个独立 Vite 工程共用同一份组件。

  事件:update:open(关闭) / paid(orderNo)(到账,父组件据此刷新余额)。
-->
<template>
  <a-modal
    :open="open"
    :title="step === 'pay' ? '' : title"
    :footer="null"
    :width="step === 'pay' ? 416 : 480"
    :mask-closable="false"
    :keyboard="false"
    :body-style="{ padding: step === 'pay' ? '8px 24px 20px' : '20px 24px' }"
    wrap-class-name="pay-cashier-modal"
    :confirm-close="false"
    @cancel="requestClose"
  >
  <!-- confirm-close=false:关闭确认由 requestClose 自己分级做(支付中=专业文案含到账安抚,
       其他步骤=通用确认),避免全局守卫再叠一层双重确认 -->
    <!-- ── Step 1:选金额 + 支付方式 ───────────────────────────── -->
    <div v-if="step === 'form'" class="cashier-form">
      <div class="field-label">充值金额</div>
      <div class="amount-grid">
        <button
          v-for="p in presetList"
          :key="p"
          type="button"
          class="amt-chip"
          :class="{ active: amountChoice === p }"
          @click="amountChoice = p"
        >
          <span class="amt-num">{{ p }}</span><span class="amt-unit">元</span>
        </button>
        <button
          type="button"
          class="amt-chip amt-chip--custom"
          :class="{ active: amountChoice === 'custom' }"
          @click="amountChoice = 'custom'"
        >
          自定义
        </button>
      </div>
      <a-input-number
        v-if="amountChoice === 'custom'"
        v-model:value="customYuan"
        :min="1"
        :precision="2"
        class="custom-input"
        addon-before="¥"
        placeholder="输入充值金额"
        style="width: 100%"
      />

      <div class="field-label mt-4">支付方式</div>
      <div v-if="methods.length === 0" class="empty-methods">
        平台尚未开通支付方式,请联系平台管理员。
      </div>
      <div v-else class="pm-list">
        <label
          v-for="m in methods"
          :key="m.value"
          class="pm-card"
          :class="{ active: methodValue === m.value }"
          @click="methodValue = m.value"
        >
          <span class="pm-ico">
            <component :is="methodIcon(m.value)" :style="{ color: methodColor(m.value) }" />
          </span>
          <span class="pm-text">
            <span class="pm-name">{{ m.label }}</span>
            <span class="pm-desc">{{ methodDesc(m.value) }}</span>
          </span>
          <span class="pm-check"><CheckCircleFilled v-if="methodValue === m.value" /></span>
        </label>
      </div>

      <div class="cashier-foot">
        <div class="foot-amount">
          <span class="foot-amount-label">合计</span>
          <span class="foot-amount-val">{{ formatCNY(amountCents) }}</span>
        </div>
        <a-button type="primary" size="large" :loading="creating" :disabled="!canPay" @click="doCreate">
          确认支付
        </a-button>
      </div>
    </div>

    <!-- ── Step 2:支付 ────────────────────────────────────────── -->
    <div v-else class="cashier-pay">
      <!-- 成功 -->
      <div v-if="payState === 'paid'" class="pay-result">
        <a-result status="success" title="支付成功" :sub-title="`${formatCNY(paidAmountCents)} 已到账`" />
        <div class="result-hint">窗口即将自动关闭…</div>
      </div>

      <!-- 失败 -->
      <div v-else-if="payState === 'failed'" class="pay-result">
        <a-result status="error" title="支付未成功" sub-title="本次支付未完成,未发生扣款。可重新发起支付。">
          <template #extra>
            <a-button type="primary" @click="onRefresh">重新支付</a-button>
            <a-button @click="backToForm">改金额</a-button>
          </template>
        </a-result>
      </div>

      <!-- 扫码态(QR) -->
      <template v-else-if="payMode === 'qr'">
        <div class="pay-head">
          <span class="pay-brand"><WechatFilled class="pay-brand-ico" />微信扫码支付</span>
          <span class="pay-secure"><LockFilled /> 安全加密</span>
        </div>
        <div class="pay-amount">{{ formatCNY(paidAmountCents) }}</div>
        <div class="qr-wrap">
          <a-qrcode :value="codeUrl" :size="208" :bordered="false" error-level="M" />
          <div v-if="payState === 'expired'" class="qr-mask">
            <div class="qr-mask-text">二维码已失效</div>
            <a-button type="primary" size="small" @click="onRefresh">
              <template #icon><ReloadOutlined /></template>
              刷新二维码
            </a-button>
          </div>
        </div>
        <div class="pay-tip"><ScanOutlined /> 请使用微信「扫一扫」,扫描二维码完成支付</div>
        <div class="pay-meta">
          <span v-if="payState === 'pending'" class="pay-count" :class="{ urgent: nearExpiry }">
            二维码将于 <b>{{ remainText }}</b> 后失效
          </span>
          <span v-else class="pay-count expired">二维码已过期,请点击上方刷新</span>
        </div>
        <div class="pay-actions">
          <a-button :loading="checking" @click="onManualCheck">我已完成支付</a-button>
          <a-button type="link" @click="backToForm">改金额 / 换方式</a-button>
        </div>
      </template>

      <!-- 外部跳转 / 表单支付态(支付宝网页 / 银联表单等) -->
      <template v-else>
        <div class="pay-head">
          <span class="pay-brand">
            <component :is="methodIcon(methodValue)" :style="{ color: methodColor(methodValue) }" class="pay-brand-ico" />
            {{ currentMethodLabel }}
          </span>
          <span class="pay-secure"><LockFilled /> 安全加密</span>
        </div>
        <div class="pay-amount">{{ formatCNY(paidAmountCents) }}</div>

        <!-- 过期态:明确反馈 + 重新发起支付(复用重下单链路,重置订单/倒计时/轮询) -->
        <div v-if="payState === 'expired'" class="ext-panel ext-expired">
          <div class="ext-text ext-text--expired">支付已超时,订单已失效</div>
          <a-button type="primary" @click="onRefresh">
            <template #icon><ReloadOutlined /></template>
            重新发起支付
          </a-button>
        </div>
        <!-- 进行中 -->
        <div v-else class="ext-panel">
          <LoadingOutlined class="ext-spin" />
          <div class="ext-text">已在新窗口打开支付页面<br />完成支付后将自动到账</div>
          <a-button @click="reopenExternal">
            <template #icon><ReloadOutlined /></template>
            重新打开支付页
          </a-button>
        </div>

        <div class="pay-meta">
          <span v-if="payState === 'pending'" class="pay-count" :class="{ urgent: nearExpiry }">
            支付将于 <b>{{ remainText }}</b> 后超时
          </span>
          <span v-else class="pay-count expired">支付已超时,请重新发起</span>
        </div>

        <div class="pay-actions">
          <a-button :loading="checking" @click="onManualCheck">我已完成支付</a-button>
          <a-button type="link" @click="backToForm">改金额 / 换方式</a-button>
        </div>
      </template>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import {
  CheckCircleFilled,
  LockFilled,
  ReloadOutlined,
  LoadingOutlined,
  ScanOutlined,
  WechatFilled,
  AlipayCircleFilled,
  CreditCardOutlined,
} from '@ant-design/icons-vue'

interface MethodOption {
  value: string
  label: string
  channel?: string
}
interface RechargeResult {
  order_no: string
  pay_url?: string
  form_html?: string
  /** 部分通道/节点充值响应不含金额,组件回退到用户输入的金额。 */
  amount_cents?: number
  method?: string
  channel?: string
  expire_at?: string | null
}
interface OrderStatusResult {
  order_no: string
  status: string
  amount_cents: number
  paid_at?: string | null
  expire_at?: string | null
}

const props = withDefaults(
  defineProps<{
    open: boolean
    /** 可用支付方式(后端 payment-methods 返回,{value,label})。 */
    methods: MethodOption[]
    /** 快捷金额(元)。 */
    presets?: number[]
    /** 初始金额(元)。 */
    defaultAmount?: number
    /** 弹窗标题(Step 1)。 */
    title?: string
    /** 发起充值:返回含 order_no / pay_url(微信为 code_url)/ expire_at。 */
    createRecharge: (amountCents: number, method: string) => Promise<{ data: RechargeResult }>
    /** 轮询查单(只读 DB 状态,高频)。 */
    queryOrder: (orderNo: string) => Promise<{ data: OrderStatusResult }>
    /** 「我已完成支付」主动查单兜底(低频,可选;缺省回退 queryOrder)。 */
    syncOrder?: (orderNo: string) => Promise<{ data: OrderStatusResult }>
  }>(),
  {
    presets: () => [50, 100, 200, 500],
    defaultAmount: 100,
    title: '账户充值',
    syncOrder: undefined,
  },
)

const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'paid', orderNo: string): void
}>()

type Step = 'form' | 'pay'
type PayState = 'pending' | 'paid' | 'expired' | 'failed'
type PayMode = 'qr' | 'external'

const step = ref<Step>('form')
const payState = ref<PayState>('pending')
const payMode = ref<PayMode>('qr')

const amountChoice = ref<number | 'custom'>(100)
const customYuan = ref<number>(100)
const methodValue = ref<string>('')

const creating = ref(false)
const checking = ref(false)

const orderNo = ref('')
const codeUrl = ref('')
const paidAmountCents = ref(0)
const expireAtMs = ref(0)
const remainMs = ref(0)
const lastFormHtml = ref('')
const lastPayUrl = ref('')

// ── 计算 ──────────────────────────────────────────────────────────────────
const presetList = computed(() => (props.presets && props.presets.length ? props.presets : [50, 100, 200, 500]))
const amountYuan = computed(() => (amountChoice.value === 'custom' ? customYuan.value || 0 : amountChoice.value))
const amountCents = computed(() => Math.max(0, Math.round((amountYuan.value || 0) * 100)))
const canPay = computed(() => !!methodValue.value && amountCents.value > 0)
const currentMethodLabel = computed(
  () => props.methods.find((m) => m.value === methodValue.value)?.label || '在线支付',
)
const remainText = computed(() => {
  const s = Math.max(0, Math.floor(remainMs.value / 1000))
  const m = Math.floor(s / 60)
  const ss = s % 60
  return `${String(m).padStart(2, '0')}:${String(ss).padStart(2, '0')}`
})
const nearExpiry = computed(() => remainMs.value > 0 && remainMs.value < 60_000)

const cnyFmt = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
function formatCNY(cents: number): string {
  return '¥' + cnyFmt.format((cents || 0) / 100)
}

function methodIcon(v: string) {
  if (v === 'wechat') return WechatFilled
  if (v === 'alipay') return AlipayCircleFilled
  return CreditCardOutlined
}
function methodColor(v: string): string {
  if (v === 'wechat') return '#07c160'
  if (v === 'alipay') return '#1677ff'
  return '#6b7280'
}
function methodDesc(v: string): string {
  switch (v) {
    case 'wechat':
      return '微信扫码,即时到账'
    case 'alipay':
      return '支付宝支付'
    case 'unionpay':
      return '银联卡支付'
    default:
      return '在线支付'
  }
}

// ── 定时器(轮询 / 倒计时 / 自动关闭)──────────────────────────────────────
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollSeq = 0 // 递增令牌:刷新/关闭后旧 tick 自动失效,杜绝竞态与泄漏
let cdTimer: ReturnType<typeof setInterval> | null = null
let closeTimer: ReturnType<typeof setTimeout> | null = null

function stopPoll() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}
function beginPoll() {
  stopPoll()
  if (!orderNo.value) return
  const seq = ++pollSeq
  let retry = 0
  const run = async () => {
    if (seq !== pollSeq) return
    // 页面不可见(后台标签):轻量等待,可见时由 visibilitychange 立即续(后台 setTimeout 会被浏览器节流)。
    if (typeof document !== 'undefined' && document.hidden) {
      pollTimer = setTimeout(run, 2500)
      return
    }
    try {
      const { data } = await props.queryOrder(orderNo.value)
      if (seq !== pollSeq) return
      if (data.status === 'paid') return onPaid()
      if (data.status === 'expired') return onExpired()
      if (data.status === 'failed') return onFailed()
    } catch {
      /* 单次轮询失败忽略,退避后重试 */
    }
    if (seq !== pollSeq) return
    retry = Math.min(retry + 1, 9)
    pollTimer = setTimeout(run, Math.min(1500 * 2 ** Math.floor(retry / 3), 8000))
  }
  pollTimer = setTimeout(run, 1800)
}

function stopCountdown() {
  if (cdTimer) {
    clearInterval(cdTimer)
    cdTimer = null
  }
}
function startCountdown() {
  stopCountdown()
  const tick = () => {
    remainMs.value = Math.max(0, expireAtMs.value - Date.now())
    if (remainMs.value <= 0) {
      stopCountdown()
      void onCountdownFinish()
    }
  }
  tick()
  cdTimer = setInterval(tick, 1000)
}
async function onCountdownFinish() {
  if (payState.value !== 'pending') return
  // 归零瞬间再查一次:可能刚支付成功但轮询尚未轮到,避免把已付的单误判过期。
  try {
    const { data } = await props.queryOrder(orderNo.value)
    if (data.status === 'paid') return onPaid()
  } catch {
    /* ignore */
  }
  onExpired()
}

// ── 状态流转 ──────────────────────────────────────────────────────────────
// 三个终态回写入口统一加 props.open 守卫:弹窗已关闭则一律 no-op。
// 防止「我已完成支付」的在途查单(无 pollSeq 令牌)在 teardown 之后 resolve 时复活 closeTimer / 误 emit('paid') /
// 回写 payState,进而误杀用户后开的新会话。
function onPaid() {
  if (!props.open || payState.value === 'paid') return
  stopPoll()
  stopCountdown()
  payState.value = 'paid'
  emit('paid', orderNo.value)
  if (closeTimer) clearTimeout(closeTimer)
  closeTimer = setTimeout(() => doClose(), 2200)
}
function onExpired() {
  if (!props.open) return
  stopPoll()
  stopCountdown()
  if (payState.value === 'pending') payState.value = 'expired'
}
function onFailed() {
  if (!props.open) return
  stopPoll()
  stopCountdown()
  if (payState.value === 'pending') payState.value = 'failed'
}

// ── 动作 ──────────────────────────────────────────────────────────────────
async function doCreate() {
  if (!canPay.value) {
    message.warning(methodValue.value ? '请输入有效充值金额' : '请选择支付方式')
    return
  }
  creating.value = true
  try {
    const { data } = await props.createRecharge(amountCents.value, methodValue.value)
    orderNo.value = data.order_no
    paidAmountCents.value = data.amount_cents || amountCents.value
    expireAtMs.value = data.expire_at ? new Date(data.expire_at).getTime() : Date.now() + 10 * 60 * 1000
    lastFormHtml.value = data.form_html || ''
    lastPayUrl.value = data.pay_url || ''
    if (data.form_html) {
      payMode.value = 'external'
      openExternalWindow()
    } else if (data.pay_url && /^https?:\/\//i.test(data.pay_url)) {
      payMode.value = 'external'
      openExternalWindow()
    } else if (data.pay_url) {
      payMode.value = 'qr'
      codeUrl.value = data.pay_url // 原样:weixin://wxpay/bizpayurl?pr=... 整体编码进二维码
    } else {
      message.error('未获取到支付信息,请重试')
      return
    }
    step.value = 'pay'
    payState.value = 'pending'
    beginPoll()
    startCountdown()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '发起支付失败')
  } finally {
    creating.value = false
  }
}

function openExternalWindow() {
  const w = window.open('', '_blank')
  if (!w) {
    message.warning('浏览器拦截了支付窗口,请允许弹窗后点「重新打开支付页」')
    return
  }
  if (lastFormHtml.value) {
    w.document.write(lastFormHtml.value)
    w.document.close()
  } else if (lastPayUrl.value) {
    w.location.href = lastPayUrl.value
  }
}
function reopenExternal() {
  openExternalWindow()
}

// 刷新二维码 / 重新支付:沿用当前金额+方式重新下单(后端旧单由 sweeper 关掉),回到 pending。
function onRefresh() {
  void doCreate()
}

async function onManualCheck() {
  if (!orderNo.value) return
  checking.value = true
  // 捕获会话令牌:关闭(teardown)、刷新/重下单(beginPoll)、返回(backToForm)都会 pollSeq++,且重开(resetForm)不回退它,
  // 故捕获的 seq 在「关闭→重开新会话」后恒失效——比瞬时 props.open(重开后又变 true)更可靠地丢弃旧单在途结果。
  const seq = pollSeq
  try {
    const fn = props.syncOrder || props.queryOrder
    const { data } = await fn(orderNo.value)
    if (seq !== pollSeq) return // 已关闭/已刷新/已切会话:丢弃旧单在途结果,不回写状态/不弹提示(防误杀新会话)
    if (data.status === 'paid') {
      onPaid()
      return
    }
    if (data.status === 'expired') {
      onExpired()
      // 文案按支付形态区分:扫码模式刷新二维码,外部跳转模式重新发起支付。
      message.warning(payMode.value === 'qr' ? '订单已过期,请刷新二维码重新支付' : '订单已过期,请点击重新发起支付')
      return
    }
    if (data.status === 'failed') {
      onFailed()
      return
    }
    message.info('尚未查询到支付成功;若你已付款,请稍候,系统会自动到账')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '查询失败,请稍后重试')
  } finally {
    checking.value = false
  }
}

function backToForm() {
  stopPoll()
  stopCountdown()
  pollSeq++ // 让在途 tick 失效
  step.value = 'form'
  payState.value = 'pending'
}

// ── 关闭 / 清理 ───────────────────────────────────────────────────────────
function requestClose() {
  if (step.value === 'pay' && payState.value === 'pending') {
    Modal.confirm({
      title: '支付尚未完成',
      content: '关闭后本次支付将中断(若已扫码付款,到账不受影响)。确定关闭吗?',
      okText: '关闭',
      cancelText: '继续支付',
      onOk: () => doClose(),
    })
    return
  }
  // 非支付进行中的步骤也过一道通用二次确认(全局防误触约定;支付中走上面的专业文案)
  confirmClose(doClose)
}
function teardown() {
  stopPoll()
  stopCountdown()
  pollSeq++ // 失效所有在途 tick
  if (closeTimer) {
    clearTimeout(closeTimer)
    closeTimer = null
  }
}
function doClose() {
  teardown()
  emit('update:open', false)
}

function resetForm() {
  step.value = 'form'
  payState.value = 'pending'
  payMode.value = 'qr'
  orderNo.value = ''
  codeUrl.value = ''
  lastFormHtml.value = ''
  lastPayUrl.value = ''
  const def =
    props.defaultAmount && presetList.value.includes(props.defaultAmount)
      ? props.defaultAmount
      : presetList.value[0]
  amountChoice.value = def ?? 'custom'
  customYuan.value = props.defaultAmount || presetList.value[0] || 100
  syncMethodSelection()
}
function syncMethodSelection() {
  if (!props.methods.length) {
    methodValue.value = ''
    return
  }
  if (!props.methods.find((m) => m.value === methodValue.value)) {
    methodValue.value = props.methods[0].value
  }
}

// ── 监听 / 生命周期 ───────────────────────────────────────────────────────
watch(
  () => props.open,
  (v) => {
    if (v) resetForm()
    else teardown()
  },
)
watch(
  () => props.methods,
  () => {
    if (props.open) syncMethodSelection()
  },
  { deep: true },
)
const onVisible = () => {
  if (!document.hidden && step.value === 'pay' && payState.value === 'pending') beginPoll()
}
onMounted(() => {
  document.addEventListener('visibilitychange', onVisible)
})
onBeforeUnmount(() => {
  teardown()
  document.removeEventListener('visibilitychange', onVisible)
})
</script>

<style scoped>
/* ── Step 1 表单 ── */
.field-label {
  font-size: 13px;
  font-weight: 600;
  color: var(--g-text-1);
  margin-bottom: 10px;
}
.mt-4 {
  margin-top: 20px;
}
.amount-grid {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 10px;
}
.amt-chip {
  display: flex;
  align-items: baseline;
  justify-content: center;
  gap: 2px;
  height: 56px;
  border: 1.5px solid var(--g-border);
  border-radius: 10px;
  background: var(--g-surface-card);
  cursor: pointer;
  transition: all 0.15s;
  color: var(--g-text-1);
}
.amt-chip:hover {
  border-color: var(--g-platform-wechat);
}
.amt-chip.active {
  border-color: var(--g-platform-wechat);
  background: #f0fdf4;
  box-shadow: 0 0 0 2px rgba(7, 193, 96, 0.12);
}
.amt-num {
  font-size: 22px;
  font-weight: 700;
}
.amt-unit {
  font-size: 13px;
  color: var(--g-text-3);
}
.amt-chip--custom {
  font-size: 15px;
  font-weight: 500;
  color: var(--g-text-2);
}
.custom-input {
  margin-top: 10px;
}

.empty-methods {
  color: var(--g-text-4);
  font-size: 13px;
  padding: 10px 0;
}
.pm-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.pm-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
  border: 1.5px solid var(--g-border);
  border-radius: 10px;
  cursor: pointer;
  transition: all 0.15s;
}
.pm-card:hover {
  border-color: var(--g-border-strong);
}
.pm-card.active {
  border-color: var(--g-platform-wechat);
  background: #f6fffb;
}
.pm-ico {
  font-size: 26px;
  line-height: 1;
  display: flex;
}
.pm-text {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-width: 0;
}
.pm-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--g-text-1);
}
.pm-desc {
  font-size: 12px;
  color: var(--g-text-4);
}
.pm-check {
  font-size: 18px;
  color: var(--g-platform-wechat);
}

.cashier-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 22px;
  padding-top: 16px;
  border-top: 1px solid var(--g-border-light);
}
.foot-amount {
  display: flex;
  align-items: baseline;
  gap: 6px;
}
.foot-amount-label {
  font-size: 13px;
  color: var(--g-text-3);
}
.foot-amount-val {
  font-size: 22px;
  font-weight: 700;
  color: var(--g-platform-wechat);
}

/* ── Step 2 支付 ── */
.cashier-pay {
  text-align: center;
}
.pay-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 4px;
}
.pay-brand {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 15px;
  font-weight: 600;
  color: var(--g-text-1);
}
.pay-brand-ico {
  font-size: 20px;
}
.pay-secure {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  color: var(--g-text-4);
}
.pay-amount {
  font-size: 34px;
  font-weight: 800;
  color: var(--g-text-1);
  letter-spacing: 0.5px;
  margin: 6px 0 14px;
}
.qr-wrap {
  position: relative;
  width: 224px;
  height: 224px;
  margin: 0 auto;
  padding: 8px;
  border: 1px solid var(--g-border);
  border-radius: 14px;
  background: var(--g-surface-card);
  display: flex;
  align-items: center;
  justify-content: center;
}
.qr-mask {
  position: absolute;
  inset: 8px;
  border-radius: 8px;
  background: var(--g-surface-overlay);
  backdrop-filter: blur(2px);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
}
.qr-mask-text {
  font-size: 14px;
  color: var(--g-text-3);
}
.pay-tip {
  margin-top: 14px;
  font-size: 13px;
  color: var(--g-text-2);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}
.pay-meta {
  margin-top: 6px;
  font-size: 12px;
}
.pay-count {
  color: var(--g-text-4);
}
.pay-count b {
  color: var(--g-platform-wechat);
  font-variant-numeric: tabular-nums;
}
.pay-count.urgent b {
  color: #f5222d;
}
.pay-count.expired {
  color: #f5222d;
}
.pay-actions {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  margin-top: 18px;
  padding-top: 14px;
  border-top: 1px solid var(--g-border-light);
}

.ext-panel {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 14px;
  padding: 28px 0;
}
.ext-spin {
  font-size: 30px;
  color: var(--g-info);
}
.ext-text {
  font-size: 14px;
  color: var(--g-text-2);
  line-height: 1.7;
}
.ext-text--expired {
  color: #f5222d;
  font-weight: 600;
}

.pay-result {
  padding: 6px 0 0;
}
.result-hint {
  text-align: center;
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: -8px;
  padding-bottom: 8px;
}
@media (max-width: 480px) {
  .amount-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .cashier-foot { align-items: stretch; flex-direction: column; }
  .cashier-foot :deep(.ant-btn) { width: 100%; }
  .qr-wrap { width: min(224px, 100%); height: auto; aspect-ratio: 1; }
  .pay-actions { flex-wrap: wrap; }
}
</style>
