<template>
  <div class="wallet-page page-wrap">
    <PageHeader eyebrow="账户管理" title="账户与算力" :subtitle="walletSubText" />

    <!-- 概览:余额 / 算力值 双卡 -->
    <a-row :gutter="16" class="mb-4">
      <a-col :xs="24" :md="12">
        <a-card :loading="loading" class="hero hero--balance" :body-style="{ padding: '20px 24px' }">
          <div class="hero-row">
            <div>
              <div class="hero-label">账户余额</div>
              <div class="hero-value">
                <span class="hero-unit">¥</span>{{ yuan(summary.balance_cents).toFixed(2) }}
              </div>
            </div>
            <a-button v-if="!rechargeDisabled" type="primary" ghost @click="openRecharge">充值</a-button>
          </div>
          <!-- 充值入口被关闭(逐企业开关或代理/节点级总闸)时整块隐藏脚注:不再显示禁用提示,与隐藏的充值按钮一致 -->
          <div v-if="!rechargeDisabled" class="hero-foot">
            <template v-if="!exchangeDisabled">充值后可在下方兑换为算力值</template>
            <template v-else>充值后可用于媒体广场发文</template>
          </div>
        </a-card>
      </a-col>
      <a-col :xs="24" :md="12">
        <a-card :loading="loading" class="hero hero--credit" :body-style="{ padding: '20px 24px' }">
          <div class="hero-row">
            <div>
              <div class="hero-label">算力值余量</div>
              <div class="hero-value">{{ formatNum(summary.credits) }}</div>
            </div>
            <a-button v-if="!exchangeDisabled" type="primary" ghost @click="scrollToExchange">兑换</a-button>
          </div>
          <!-- 兑换入口被关闭(逐企业开关或代理/节点级总闸)时整块隐藏脚注:兑换比例等提示一并消失,只留算力值余量数字 -->
          <div v-if="!exchangeDisabled" class="hero-foot">
            兑换比例:1 元 = {{ formatNum(summary.credits_per_yuan) }} 算力值
          </div>
        </a-card>
      </a-col>
    </a-row>

    <!-- 兑换算力值(企业「余额兑换算力」开关关闭时整块隐藏:不留禁用入口/说明,彻底隐藏全部兑换 UI)-->
    <div v-if="!exchangeDisabled" ref="exchangeEl">
    <a-card title="兑换算力值" class="mb-4">
      <a-form layout="vertical">
        <a-segmented v-model:value="buyMode" :options="buyModeOptions" class="mb-3" />

        <template v-if="buyMode === 'amount'">
          <a-form-item label="兑换金额(元)">
            <a-input-number
              v-model:value="spendYuan"
              :min="1"
              :step="10"
              :precision="2"
              style="width: 100%"
              placeholder="输入要花费的余额(元)"
            />
          </a-form-item>
          <a-space wrap class="mb-2">
            <a-button v-for="p in amountPresets" :key="p" size="small" @click="spendYuan = p">{{ p }} 元</a-button>
          </a-space>
          <div class="preview">
            预计到账 <span class="preview-strong">{{ formatNum(creditsFromSpend) }}</span> 算力值
            <span class="preview-sub">(本次将从余额扣 {{ yuan(spendCents).toFixed(2) }} 元)</span>
          </div>
        </template>

        <template v-else>
          <a-form-item label="兑换数量(算力值)">
            <a-input-number
              v-model:value="buyCredits"
              :min="1"
              :step="1000"
              style="width: 100%"
              placeholder="输入要兑换的算力值数量"
            />
          </a-form-item>
          <div class="preview">
            预计消耗 <span class="preview-strong">{{ yuan(costFromCredits).toFixed(2) }}</span> 元余额
          </div>
        </template>

        <a-button
          type="primary"
          class="mt-3"
          :loading="buying"
          :disabled="!canBuy"
          @click="onBuy"
        >
          确认兑换
        </a-button>
        <span v-if="overBalanceHint" class="hint ml-2">{{ insufficientBalanceText }}</span>
      </a-form>
    </a-card>
    </div>

    <PayCashierModal
      v-model:open="rechargeOpen"
      :methods="methodOptions"
      :presets="[50, 100, 200, 500]"
      :default-amount="100"
      :create-recharge="createRecharge"
      :query-order="walletApi.rechargeOrder"
      :sync-order="walletApi.syncRechargeOrder"
      @paid="onRecharged"
    />

    <a-card title="账户流水">
      <a-tabs v-model:activeKey="tab" @change="onTxnTabChange">
        <a-tab-pane key="balance" tab="余额流水">
          <a-table
            :columns="walletCols"
            :data-source="walletRows"
            :loading="txnLoading"
            :pagination="txnPagination"
            row-key="id"
            size="small"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'created_at'">{{ fmtTime(record.created_at) }}</template>
              <template v-else-if="column.key === 'biz_type'">{{ bizLabel[record.biz_type] || record.biz_type }}</template>
              <template v-else-if="column.key === 'delta_cents'">
                <span :class="record.delta_cents >= 0 ? 'amt-pos' : 'amt-neg'">{{ signedYuan(record.delta_cents) }}</span>
              </template>
              <template v-else-if="column.key === 'balance_after'">{{ yuan(record.balance_after).toFixed(2) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
        <a-tab-pane key="credit" tab="算力值流水">
          <a-table
            :columns="creditCols"
            :data-source="creditRows"
            :loading="txnLoading"
            :pagination="txnPagination"
            row-key="id"
            size="small"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'created_at'">{{ fmtTime(record.created_at) }}</template>
              <template v-else-if="column.key === 'biz_type'">{{ bizLabel[record.biz_type] || record.biz_type }}</template>
              <template v-else-if="column.key === 'delta'">
                <span :class="record.delta >= 0 ? 'amt-pos' : 'amt-neg'">{{ signed(record.delta) }}</span>
              </template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </a-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { walletApi, type WalletTxn, type CreditTxn } from '@/api/wallet'
import { orgApi } from '@/api/org'
import PageHeader from '@/components/PageHeader.vue'
import PayCashierModal from '@/components/PayCashierModal.vue'
import { formatDateTime } from '@/utils/dateTime'

const loading = ref(false)

// ── 企业级功能开关(充值下单 / 余额兑换算力)────────────────────────────────
// 取自 /portal/org/me(0=关 / 1=开)。预先禁用入口;字段缺失或拉取失败按启用处理,
// 真正的拦截以后端提交时的 403(recharge_disabled / exchange_disabled)兜底为准,避免误禁用。
const rechargeEnabled = ref(1)
const creditExchangeEnabled = ref(1)
const rechargeDisabled = computed(() => rechargeEnabled.value === 0)
const exchangeDisabled = computed(() => creditExchangeEnabled.value === 0)
// 页面副标题:兑换被关闭时不再宣传「余额用于兑换算力值」,与隐藏的兑换 UI 保持一致。
const walletSubText = computed(() =>
  exchangeDisabled.value
    ? '余额用于媒体广场发文;算力值用于文章 / 图片生成等。'
    : '余额用于兑换算力值、媒体广场发文;算力值用于文章 / 图片生成等。',
)

async function loadOrgFlags() {
  try {
    const { data } = await orgApi.me()
    if (data.recharge_enabled !== undefined && data.recharge_enabled !== null) {
      rechargeEnabled.value = Number(data.recharge_enabled)
    }
    if (data.credit_exchange_enabled !== undefined && data.credit_exchange_enabled !== null) {
      creditExchangeEnabled.value = Number(data.credit_exchange_enabled)
    }
  } catch {
    /* 拉取失败:保持默认启用,仅靠提交错误兜底 */
  }
}
const summary = reactive({ balance_cents: 0, credits: 0, credits_per_yuan: 1000 })
const tab = ref<'balance' | 'credit'>('balance')
const txnLoading = ref(false)
const walletRows = ref<WalletTxn[]>([])
const creditRows = ref<CreditTxn[]>([])
// 账户流水服务端分页:此前两张表 :pagination="false" 且固定取 page:1,page_size:50 →
// 第 51 条及更早的财务流水被静默丢弃用户永远看不到。后端 /wallet/transactions 已回传 total。
const TXN_PAGE_SIZE = 20
const txnPage = ref(1)
const txnTotal = ref(0)
const txnPagination = computed(() => ({
  current: txnPage.value,
  pageSize: TXN_PAGE_SIZE,
  total: txnTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 条`,
  onChange: (p: number) => {
    txnPage.value = p
    loadTxns()
  },
}))
// 切换「余额/算力值」tab 时重置回第 1 页再拉。
function onTxnTabChange() {
  txnPage.value = 1
  loadTxns()
}

// ── 兑换算力值 ──────────────────────────────────────────────────────────────
const buyMode = ref<'amount' | 'credits'>('amount')
const buyModeOptions = [
  { label: '按金额', value: 'amount' },
  { label: '按数量', value: 'credits' },
]
const amountPresets = [10, 50, 100, 500]
const spendYuan = ref<number>(10)
const buyCredits = ref<number>(10000)
const buying = ref(false)

// 与后端折算保持一致:cents = round(元×100);到账算力值 = floor(cents × 兑换比例 / 100)
const spendCents = computed(() => Math.max(0, Math.round((spendYuan.value || 0) * 100)))
const creditsFromSpend = computed(() => Math.floor((spendCents.value * (summary.credits_per_yuan || 0)) / 100))
// 按数量兑换的成本(分),向上取整,与后端 buyCostCents 对齐
const costFromCredits = computed(() => {
  const cpy = summary.credits_per_yuan || 1
  return Math.ceil(((buyCredits.value || 0) * 100) / cpy)
})

const canBuy = computed(() => {
  if (buyMode.value === 'amount') return spendCents.value > 0 && creditsFromSpend.value > 0
  return (buyCredits.value || 0) > 0 && costFromCredits.value > 0
})
const overBalanceHint = computed(() => {
  const cost = buyMode.value === 'amount' ? spendCents.value : costFromCredits.value
  return cost > 0 && cost > summary.balance_cents
})
// 余额不足提示文案:充值入口可用时引导去充值;充值入口被隐藏时(代理线下充值/兑换模式)改为引导联系代理,
// 避免出现"请先充值"却无充值按钮的矛盾(「充值关 + 兑换开」是两个独立开关下的合法组合)。
const insufficientBalanceText = computed(() =>
  rechargeDisabled.value ? '余额不足,请联系您的代理或平台充值' : '余额不足,请先充值',
)

function yuan(cents: number): number {
  return (cents || 0) / 100
}
function signed(n: number): string {
  return (n > 0 ? '+' : '') + formatNum(n)
}
function signedYuan(cents: number): string {
  const v = yuan(cents)
  return (v > 0 ? '+' : '') + v.toFixed(2)
}
function formatNum(n: number): string {
  return (n || 0).toLocaleString('zh-CN')
}
const fmtTime = (value: string) => formatDateTime(value, '')

const exchangeEl = ref<HTMLElement | null>(null)
function scrollToExchange() {
  exchangeEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

const bizLabel: Record<string, string> = {
  recharge: '充值',
  buy_credit: '兑换算力值',
  media_publish: '媒体广场发文',
  b2b_shop_open: 'B2B 开店',
  b2b_news_publish: 'B2B 发文',
  refund: '退款',
  agent_earning: '代理收益',
  withdraw: '提现',
  admin_adjust: '管理员调账',
  agent_grant_in: '代理充值',
  agent_grant_out: '划转给客户',
  signup_gift: '注册赠送',
  customer_reclaim: '删除客户返还',
  buy: '兑换到账',
  consume_article: '文章生成',
  consume_image: '图片生成',
  consume_video: '短视频生成',
  consume_image_annotate: '图片标注',
  consume_metric: 'AI 测评',
}

const walletCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '类型', dataIndex: 'biz_type', key: 'biz_type', width: 120 },
  { title: '变动(元)', dataIndex: 'delta_cents', key: 'delta_cents', width: 110 },
  { title: '变动后余额(元)', dataIndex: 'balance_after', key: 'balance_after', width: 130 },
  { title: '备注', dataIndex: 'memo', key: 'memo' },
]
const creditCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '类型', dataIndex: 'biz_type', key: 'biz_type', width: 120 },
  { title: '变动', dataIndex: 'delta', key: 'delta', width: 110 },
  { title: '变动后余量', dataIndex: 'credits_after', key: 'credits_after', width: 130 },
  { title: '备注', dataIndex: 'memo', key: 'memo' },
]

async function loadSummary() {
  loading.value = true
  try {
    const { data } = await walletApi.summary()
    summary.balance_cents = data.balance_cents
    summary.credits = data.credits
    summary.credits_per_yuan = data.credits_per_yuan || 1000
  } finally {
    loading.value = false
  }
}

async function loadTxns() {
  txnLoading.value = true
  try {
    const params = { page: txnPage.value, page_size: TXN_PAGE_SIZE }
    if (tab.value === 'credit') {
      const { data } = await walletApi.creditTxns(params)
      creditRows.value = data.items
      txnTotal.value = data.total ?? data.items.length
    } else {
      const { data } = await walletApi.walletTxns(params)
      walletRows.value = data.items
      txnTotal.value = data.total ?? data.items.length
    }
    // 删除/翻到的页变空时回退一页(例如刚好删光当前末页)。
    if (
      (tab.value === 'credit' ? creditRows.value.length : walletRows.value.length) === 0 &&
      txnPage.value > 1
    ) {
      txnPage.value -= 1
      await loadTxns()
    }
  } finally {
    txnLoading.value = false
  }
}

// 节点形态兑换需幂等键:同一次兑换意图生成一次,跨重试/双击复用(防丢响应/重复提交重复兑换);成功后清空,下次兑换重新生成。
let convertIdemKey = ''
function genIdemKey(): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c?.randomUUID) return c.randomUUID()
  return `cv-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

async function onBuy() {
  if (!canBuy.value) return
  if (!convertIdemKey) convertIdemKey = genIdemKey()
  buying.value = true
  try {
    const resp =
      buyMode.value === 'amount'
        ? await walletApi.buyCreditsBySpend(spendCents.value, convertIdemKey)
        : await walletApi.buyCredits(Math.round(buyCredits.value), convertIdemKey)
    const { data } = resp
    if (data.code === 'insufficient_balance') {
      message.warning(data.error || insufficientBalanceText.value)
      return
    }
    convertIdemKey = '' // 成功:下次兑换用新幂等键
    message.success(`兑换成功,到账 ${formatNum(data.added || 0)} 算力值`)
    await loadSummary()
    await loadTxns()
  } catch (e) {
    // 失败保留 convertIdemKey:用户重试复用同键,中心按 ref 幂等不重复兑换(若服务端确已失败/参数变更会提示重发)。
    const err = e as { response?: { status?: number; data?: { code?: string; error?: string } } }
    // 余额兑换算力开关被关闭:识别专属 code,同步本地状态禁用入口并弹出后端文案(非普通失败)。
    if (err.response?.status === 403 && err.response.data?.code === 'exchange_disabled') {
      creditExchangeEnabled.value = 0
      message.error(err.response.data.error || '余额兑换算力已被关闭,请联系您的代理或平台')
      return
    }
    message.error(err.response?.data?.error || '兑换失败')
  } finally {
    buying.value = false
  }
}

// ── 充值 ──────────────────────────────────────────────────────────────────
// 收银台弹窗(PayCashierModal)自管下单 / 二维码 / 倒计时 / 轮询 / 成功动画 / 过期刷新 / 定时器清理;
// 本页只负责:打开前拉可用支付方式、把 walletApi 注入组件、监听 paid 后刷新余额与流水。
const rechargeOpen = ref(false)
const methodOptions = ref<{ value: string; label: string }[]>([])

// 包装注入给收银台的下单函数:充值开关被关闭时后端返回 403 + recharge_disabled,
// 这里识别并同步本地状态(后续入口立即禁用),错误文案由收银台 doCreate 的 catch 统一弹出
// (其已 message.error(err.response.data.error)),故此处不重复提示;仍向上抛让收银台走失败态。
function createRecharge(amountCents: number, method: string) {
  return walletApi.recharge(amountCents, method).catch((e) => {
    const err = e as { response?: { status?: number; data?: { code?: string } } }
    if (err.response?.status === 403 && err.response.data?.code === 'recharge_disabled') {
      rechargeEnabled.value = 0
    }
    throw e
  })
}

async function openRecharge() {
  // 先拉可用支付方式再开弹窗,避免空方式闪烁;失败也照常开(组件内有空方式提示)。
  try {
    const { data } = await walletApi.paymentMethods()
    methodOptions.value = data.items.map((m) => ({ value: m.method, label: m.display_name }))
  } catch {
    methodOptions.value = []
  }
  rechargeOpen.value = true
}

function onRecharged() {
  message.success('充值成功,余额已到账')
  loadSummary()
  loadTxns()
}

onMounted(() => {
  loadSummary()
  loadTxns()
  loadOrgFlags()
})
</script>

<style scoped>
.wallet-page {
  padding: 0;
}
.hint {
  color: var(--g-text-3);
  font-size: 12px;
}
.mb-2 {
  margin-bottom: 8px;
}
.mb-3 {
  margin-bottom: 12px;
}
.mb-4 {
  margin-bottom: 16px;
}
.mt-2 {
  margin-top: 8px;
}
.mt-3 {
  margin-top: 12px;
}
.ml-2 {
  margin-left: 8px;
}
.amt-pos {
  color: #389e0d;
}
.amt-neg {
  color: #cf1322;
}

/* 概览卡 */
.hero {
  border-radius: 10px;
  overflow: hidden;
}
.hero--balance {
  background: linear-gradient(135deg, #f0f5ff 0%, #fafcff 100%);
  border: 1px solid #d6e4ff;
}
.hero--credit {
  background: linear-gradient(135deg, #f6ffed 0%, #fcfff8 100%);
  border: 1px solid #d9f7be;
}
.hero-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.hero-label {
  color: var(--g-text-3);
  font-size: 13px;
}
.hero-value {
  font-size: 30px;
  font-weight: 700;
  line-height: 1.2;
  color: var(--g-text-1);
}
.hero-unit {
  font-size: 18px;
  font-weight: 600;
  margin-right: 2px;
}
.hero-foot {
  margin-top: 10px;
  color: var(--g-text-3);
  font-size: 12px;
}

/* 兑换预览 */
.preview {
  color: var(--g-text-2);
  font-size: 13px;
}
.preview-strong {
  color: #1677ff;
  font-weight: 700;
  font-size: 16px;
  margin: 0 2px;
}
.preview-sub {
  color: var(--g-text-4);
  margin-left: 6px;
}
@media (max-width: 480px) {
  .hero-row { align-items: flex-start; flex-direction: column; }
  .hero-value { font-size: 26px; }
}
</style>
