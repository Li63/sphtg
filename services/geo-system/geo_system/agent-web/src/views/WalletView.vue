<template>
  <div class="page">
    <PageHeader title="钱包" description="向平台充值、批发算力，并追踪交易、订单与分成收益。" eyebrow="FINANCE CENTER">
      <template #actions><a-space wrap>
        <a-button type="primary" @click="openRecharge">充值余额</a-button>
        <a-button @click="openBuy">买算力值</a-button>
        <a-button @click="openGift">新客赠送设置</a-button>
        <a-button :loading="loading || agentLoading || txnLoading || orderLoading" @click="refreshAll">
          <template #icon><ReloadOutlined /></template>
          刷新
        </a-button>
      </a-space></template>
    </PageHeader>

    <a-spin :spinning="loading || agentLoading"><a-row :gutter="[16, 16]" class="mb-4">
      <a-col :xs="24" :sm="12">
        <StatCard label="账户余额（元）" :value="yuan(summary.balance_cents).toFixed(2)" :hint="`兑换比例 1 元 = ${summary.credits_per_yuan} 算力值`" tone="primary" />
      </a-col>
      <a-col :xs="24" :sm="12">
        <StatCard label="算力值余量" :value="summary.credits" hint="用于按量计费，购买时从余额扣除" />
      </a-col>
    </a-row>

    <!-- C 端经营 KPI:我的累计分成收益(C端累计充值改为在企业列表逐行展示) -->
    <a-row :gutter="16" class="mb-4">
      <a-col :xs="24" :sm="24">
        <StatCard label="我的累计分成收益（元）" :value="`¥${yuan(agentSummary.earnings_cents).toFixed(2)}`" hint="客户消费后累计赚取的分成" tone="success" />
      </a-col>
    </a-row></a-spin>

    <!-- 充值收银台 -->
    <PayCashierModal
      v-model:open="rechargeOpen"
      title="充值余额"
      :methods="methodOptions"
      :presets="[1000, 5000, 10000, 50000]"
      :default-amount="1000"
      :create-recharge="walletApi.recharge"
      :query-order="walletApi.orderStatus"
      :sync-order="walletApi.syncOrderStatus"
      @paid="onRecharged"
    />

    <!-- 买算力值 -->
    <a-modal v-model:open="buyOpen" title="买算力值" :confirm-loading="buyLoading" ok-text="确认购买" @ok="doBuy">
      <a-form layout="vertical">
        <a-form-item label="购买数量(算力值)">
          <a-input-number v-model:value="buyAmount" :min="1" :step="1000" style="width: 100%" />
        </a-form-item>
        <div class="hint">
          兑换比例 1 元 = {{ summary.credits_per_yuan }} 算力值,约需 {{ yuan(buyCostCents).toFixed(2) }} 元,从账户余额扣除。
        </div>
      </a-form>
    </a-modal>

    <!-- 新客自费赠送设置 -->
    <a-modal
      v-model:open="giftOpen"
      title="新客赠送设置"
      :confirm-loading="giftLoading"
      ok-text="保存"
      @ok="doSaveGift"
    >
      <a-spin :spinning="giftFetching">
        <a-form layout="vertical">
          <a-form-item label="为新建客户自动赠送算力值">
            <a-switch v-model:checked="giftEnabled" checked-children="开" un-checked-children="关" />
            <div class="hint mt-2">
              开启后,你每新建一个企业客户,系统从<b>你的算力值</b>里扣出下方数量赠送给该客户;关闭则回落平台默认赠送(平台出,不扣你)。
            </div>
          </a-form-item>
          <a-form-item v-if="giftEnabled" label="每个新客户赠送(算力值)">
            <a-input-number v-model:value="giftCredits" :min="1" :max="giftMax" :step="500" style="width: 100%" />
            <div class="hint mt-2">
              当前你的算力值余量 {{ giftAgentCredits }};上限 {{ giftMax }}。算力不足时新客户将收不到赠送(不影响建客户)。
            </div>
          </a-form-item>
          <div v-else class="hint">关闭中:新客户由平台默认赠送 {{ giftPlatformDefault }} 算力值(平台出,不扣你)。</div>
        </a-form>
      </a-spin>
    </a-modal>

    <SectionCard flush>
      <a-tabs v-model:activeKey="mainTab">
        <!-- 充值订单 -->
        <a-tab-pane key="orders" tab="充值订单">
          <a-table
            :columns="orderCols"
            :data-source="orderRows"
            :loading="orderLoading"
            :pagination="orderPagination"
            row-key="order_no"
            size="small"
            @change="onOrderTableChange"
          >
            <template #emptyText><a-empty description="暂无充值订单" /></template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'amount_cents'">{{ yuan(record.amount_cents).toFixed(2) }}</template>
              <template v-else-if="column.key === 'method'">{{ methodLabel(record.method) }}</template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
              <template v-else-if="column.key === 'paid_at'">{{ formatDateTime(record.paid_at) }}</template>
              <template v-else-if="column.key === 'action'">
                <a-button
                  type="link"
                  size="small"
                  :loading="refreshingOrder === record.order_no"
                  @click="refreshOrder(record.order_no)"
                  >刷新状态</a-button
                >
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- 资金流水 -->
        <a-tab-pane key="txns" tab="资金流水">
          <a-radio-group v-model:value="txnKind" button-style="solid" class="mb-4" @change="onTxnKindChange">
            <a-radio-button value="balance">余额流水</a-radio-button>
            <a-radio-button value="credit">算力值流水</a-radio-button>
          </a-radio-group>
          <a-table
            :columns="txnKind === 'balance' ? balanceCols : creditCols"
            :data-source="txnRows"
            :loading="txnLoading"
            :pagination="txnPagination"
            row-key="id"
            size="small"
            @change="onTxnTableChange"
          >
            <template #emptyText><a-empty description="暂无流水" /></template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
              <template v-else-if="column.key === 'biz_type'">{{ bizLabel(record.biz_type) }}</template>
              <template v-else-if="column.key === 'delta_cents'">
                <span :class="(record.delta_cents ?? 0) >= 0 ? 'amt-pos' : 'amt-neg'">{{
                  signedYuan(record.delta_cents)
                }}</span>
              </template>
              <template v-else-if="column.key === 'balance_after'">{{ yuan(record.balance_after).toFixed(2) }}</template>
              <template v-else-if="column.key === 'delta'">
                <span :class="(record.delta ?? 0) >= 0 ? 'amt-pos' : 'amt-neg'">{{ signed(record.delta) }}</span>
              </template>
              <template v-else-if="column.key === 'target'">{{ targetLabel(record) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import type { TablePaginationConfig } from 'ant-design-vue'
import { walletApi, type Txn, type RechargeOrder } from '@/api/wallet'
import type { AgentSummary } from '@/api/wallet'
import { agentApi } from '@/api/agent'
import PayCashierModal from '@/components/PayCashierModal.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatCard from '@/components/ui/StatCard.vue'
import { formatDateTime } from '@/utils/dateTime'

const loading = ref(false)
const summary = reactive({ balance_cents: 0, credits: 0, credits_per_yuan: 1000 })
const mainTab = ref<'orders' | 'txns'>('orders')

// C 端经营汇总(名下客户累计充值 + 我赚的分成),失败不阻塞页面其余部分
const agentLoading = ref(false)
const agentSummary = reactive<AgentSummary>({ customer_recharge_cents: 0, earnings_cents: 0 })

// 与后端 buyCostCents 对齐:向上取整 ceil(算力值 × 100 / 兑换比例)
const buyCostCents = computed(() => {
  const cpy = summary.credits_per_yuan || 1
  return Math.ceil(((buyAmount.value || 0) * 100) / cpy)
})

// 充值:收银台弹窗(PayCashierModal)自管下单/二维码/倒计时/轮询/成功动画/过期刷新/定时器清理;
// 本页只负责拉可用支付方式、注入 walletApi、paid 后刷新。
const rechargeOpen = ref(false)
const methodOptions = ref<{ value: string; label: string }[]>([])
// 买算力值
const buyOpen = ref(false)
const buyLoading = ref(false)
const buyAmount = ref<number>(1000)
// 新客自费赠送设置
const giftOpen = ref(false)
const giftFetching = ref(false)
const giftLoading = ref(false)
const giftEnabled = ref(false)
const giftCredits = ref<number>(5000)
const giftMax = ref<number>(1000000)
const giftAgentCredits = ref<number>(0)
const giftPlatformDefault = ref<number>(0)

// 充值订单
const orderLoading = ref(false)
const orderRows = ref<RechargeOrder[]>([])
const orderPage = ref(1)
const orderPageSize = ref(20)
const orderTotal = ref(0)
const refreshingOrder = ref('')
const orderPagination = computed<TablePaginationConfig>(() => ({
  current: orderPage.value,
  pageSize: orderPageSize.value,
  total: orderTotal.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条`,
}))

// 资金流水
const txnLoading = ref(false)
const txnKind = ref<'balance' | 'credit'>('balance')
const txnRows = ref<Txn[]>([])
const txnPage = ref(1)
const txnPageSize = ref(20)
const txnTotal = ref(0)
const txnPagination = computed<TablePaginationConfig>(() => ({
  current: txnPage.value,
  pageSize: txnPageSize.value,
  total: txnTotal.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条`,
}))

const METHOD_LABELS: Record<string, string> = {
  wechat: '微信支付',
  alipay: '支付宝',
  unionpay: '银联',
}
function methodLabel(m?: string): string {
  return (m && (METHOD_LABELS[m] || m)) || '—'
}
const STATUS_LABELS: Record<string, string> = {
  pending: '待支付',
  paid: '已到账',
  failed: '失败',
  expired: '已过期',
}
// biz_type → 中文(与 portal/节点钱包页同一字典口径;未知类型兜底显示原值)
const BIZ_LABELS: Record<string, string> = {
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
function bizLabel(b?: string): string {
  return (b && (BIZ_LABELS[b] || b)) || '—'
}
function statusLabel(s?: string): string {
  return (s && (STATUS_LABELS[s] || s)) || '—'
}
function statusColor(s?: string): string {
  switch (s) {
    case 'paid':
      return 'green'
    case 'pending':
      return 'gold'
    case 'failed':
      return 'red'
    case 'expired':
      return 'default'
    default:
      return 'default'
  }
}

function yuan(c?: number): number {
  return (c || 0) / 100
}
function signedYuan(c?: number): string {
  const v = yuan(c)
  return (v >= 0 ? '+' : '') + v.toFixed(2)
}
function signed(n?: number): string {
  const v = n || 0
  return (v >= 0 ? '+' : '') + v
}
const orderCols = [
  { title: '订单号', dataIndex: 'order_no', key: 'order_no', width: 220, ellipsis: true },
  { title: '金额(元)', dataIndex: 'amount_cents', key: 'amount_cents', width: 110 },
  { title: '支付方式', dataIndex: 'method', key: 'method', width: 110 },
  { title: '状态', dataIndex: 'status', key: 'status', width: 100 },
  { title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '到账时间', dataIndex: 'paid_at', key: 'paid_at', width: 170 },
  { title: '操作', key: 'action', width: 100 },
]
const balanceCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '类型', dataIndex: 'biz_type', key: 'biz_type', width: 130 },
  { title: '变动(元)', dataIndex: 'delta_cents', key: 'delta_cents', width: 110 },
  { title: '变动后余额(元)', dataIndex: 'balance_after', key: 'balance_after', width: 130 },
  { title: '目标企业', key: 'target', width: 180 },
  { title: '备注', dataIndex: 'memo', key: 'memo' },
]
const creditCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '类型', dataIndex: 'biz_type', key: 'biz_type', width: 130 },
  { title: '变动', dataIndex: 'delta', key: 'delta', width: 90 },
  { title: '变动后余量', dataIndex: 'credits_after', key: 'credits_after', width: 110 },
  { title: '目标企业', key: 'target', width: 180 },
  { title: '备注', dataIndex: 'memo', key: 'memo' },
]

// 目标企业展示:后端读时解析(给谁充值/赚谁的差价);无目标(充值/兑换/调账等自身账务)显示 —。
function targetLabel(r: Txn): string {
  if (!r.target_tenant_id) return '—'
  return r.target_tenant_name
    ? `${r.target_tenant_name} (#${r.target_tenant_id})`
    : `企业 #${r.target_tenant_id}`
}

async function loadSummary() {
  loading.value = true
  try {
    const { data } = await walletApi.summary()
    Object.assign(summary, data)
  } finally {
    loading.value = false
  }
}

// C 端经营汇总:失败仅告警并保留 0,不影响余额/订单/流水等其余区块
async function loadAgentSummary() {
  agentLoading.value = true
  try {
    const { data } = await walletApi.agentSummary()
    agentSummary.customer_recharge_cents = data?.customer_recharge_cents || 0
    agentSummary.earnings_cents = data?.earnings_cents || 0
  } catch (e) {
    console.warn('加载 C 端经营汇总失败', e)
  } finally {
    agentLoading.value = false
  }
}

async function loadOrders() {
  orderLoading.value = true
  try {
    const { data } = await walletApi.rechargeOrders({ page: orderPage.value, page_size: orderPageSize.value })
    orderRows.value = data.items || []
    orderTotal.value = data.total || 0
  } finally {
    orderLoading.value = false
  }
}
function onOrderTableChange(pag: TablePaginationConfig) {
  orderPage.value = pag.current || 1
  orderPageSize.value = pag.pageSize || 20
  loadOrders()
}
async function refreshOrder(orderNo: string) {
  refreshingOrder.value = orderNo
  try {
    const { data } = await walletApi.orderStatus(orderNo)
    const idx = orderRows.value.findIndex((o) => o.order_no === orderNo)
    if (idx >= 0) {
      // OrderStatus 仅返回 status/amount_cents/paid_at,合并保留列表已有字段
      orderRows.value[idx] = { ...orderRows.value[idx], ...data }
    }
    if (data.status === 'paid') {
      message.success('订单已到账')
      loadSummary()
    } else {
      message.info(`订单状态:${statusLabel(data.status)}`)
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '刷新失败')
  } finally {
    refreshingOrder.value = ''
  }
}

// 在途守卫(同 PayCashierModal 的 pollSeq):切 kind 时旧响应后到会把余额行灌进算力列,只认最后一次请求。
let txnSeq = 0
async function loadTxns() {
  const seq = ++txnSeq
  txnLoading.value = true
  try {
    const { data } = await walletApi.transactions(txnKind.value, { page: txnPage.value, page_size: txnPageSize.value })
    if (seq !== txnSeq) return
    txnRows.value = data.items || []
    txnTotal.value = data.total || 0
  } finally {
    if (seq === txnSeq) txnLoading.value = false
  }
}
function onTxnTableChange(pag: TablePaginationConfig) {
  txnPage.value = pag.current || 1
  txnPageSize.value = pag.pageSize || 20
  loadTxns()
}
function onTxnKindChange() {
  txnPage.value = 1
  loadTxns()
}

function refreshAll() {
  loadSummary()
  loadAgentSummary()
  loadOrders()
  loadTxns()
}

async function openRecharge() {
  // 先拉可用支付方式再开弹窗;失败也照常开(组件内有空方式提示)。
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
  orderPage.value = 1
  refreshAll()
}

function openBuy() {
  buyOpen.value = true
}

async function openGift() {
  giftOpen.value = true
  giftFetching.value = true
  try {
    const { data } = await agentApi.getSignupGiftSetting()
    giftEnabled.value = data.enabled === 1
    giftCredits.value = data.credits > 0 ? data.credits : data.platform_default || 5000
    giftMax.value = data.max_credits || 1000000
    giftAgentCredits.value = data.agent_credits || 0
    giftPlatformDefault.value = data.platform_default || 0
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '读取赠送设置失败')
  } finally {
    giftFetching.value = false
  }
}

async function doSaveGift() {
  const enabled = giftEnabled.value ? 1 : 0
  // 关闭时也保留已设金额(后端 enabled=0 即不生效),便于临时关再开不丢配置。
  const credits = Math.round(giftCredits.value || 0)
  if (enabled === 1 && credits <= 0) {
    message.warning('请输入赠送的算力值数量')
    return
  }
  giftLoading.value = true
  try {
    await agentApi.saveSignupGiftSetting({ enabled, credits })
    giftOpen.value = false
    message.success('已保存')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    giftLoading.value = false
  }
}
async function doBuy() {
  if (!buyAmount.value || buyAmount.value <= 0) {
    message.warning('请输入购买数量')
    return
  }
  buyLoading.value = true
  try {
    const { data } = await walletApi.buyCredits(Math.round(buyAmount.value))
    if (data.code === 'insufficient_balance') {
      message.warning(data.error || '余额不足,请先充值')
      return
    }
    if (data.error) {
      message.error(data.error)
      return
    }
    buyOpen.value = false
    message.success('购买成功')
    await loadSummary()
    // 买算力同事务写两本账(余额扣减 buy_credit + 算力入账 buy),停在哪本流水都要刷新。
    if (mainTab.value === 'txns') {
      txnPage.value = 1
      loadTxns()
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '购买失败,请检查余额是否充足')
  } finally {
    buyLoading.value = false
  }
}

onMounted(() => {
  loadSummary()
  loadAgentSummary()
  loadOrders()
  loadTxns()
})
</script>

<style scoped>
.page {
  padding: 16px;
}
.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
}
.page h2 {
  font-size: 20px;
  margin: 0;
}
.mb-4 {
  margin-bottom: 16px;
}
.mt-2 {
  margin-top: 8px;
}
.hint {
  color: var(--g-tone-muted);
  font-size: 12px;
}
.amt-pos {
  color: #389e0d;
}
.amt-neg {
  color: #cf1322;
}
/* C 端经营 KPI 卡:醒目突出客户充值与我赚的分成 */
.kpi-card {
  background: linear-gradient(135deg, #f6ffed 0%, #f0f5ff 100%);
  border: 1px solid #d9f7be;
}
@media (max-width: 520px) { .head :deep(.ant-space) { width: 100%; } }
</style>
