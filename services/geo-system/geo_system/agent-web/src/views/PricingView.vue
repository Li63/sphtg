<template>
  <div class="page">
    <PageHeader title="差价与收益" description="配置客户价与进货价之间的差额；收益自动结算到钱包并可申请提现。" eyebrow="PRICING & REVENUE" />

    <SectionCard flush><a-tabs v-model:activeKey="tab" class="pricing-tabs">
      <!-- 算力值差价 -->
      <a-tab-pane key="credit" tab="算力值差价">
        <a-table
          :columns="creditCols"
          :data-source="creditRows"
          :pagination="false"
          :loading="loading"
          row-key="action"
          size="middle"
        >
          <template #emptyText>
            <a-empty description="暂无可配置的算力值项目" />
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'cost'">{{ record.cost }} 算力值</template>
            <template v-else-if="column.key === 'sell'">
              <a-input-number v-model:value="sell[record.action]" :min="record.cost" :precision="0" />
            </template>
            <template v-else-if="column.key === 'profit'">
              {{ Math.max(0, (sell[record.action] || 0) - record.cost) }} 算力值
            </template>
          </template>
        </a-table>
        <div class="hint mt-2">卖给客户档需 ≥ 进货价;每次客户生成你赚取差额折算的余额。</div>
        <a-button type="primary" class="mt-3" :loading="savingCredit" @click="saveCredit">保存</a-button>
      </a-tab-pane>

      <!-- 媒体差价 -->
      <a-tab-pane key="rules" tab="媒体差价">
        <a-alert
          class="mb-3"
          type="info"
          show-icon
          message="在「你的进货价」基础上,按区间阶梯加价卖给客户。命中:下限 ≤ 进货价 < 上限(上限 0=不限)。"
        />
        <a-table :columns="tierCols" :data-source="tiers" :pagination="false" row-key="_k" size="small">
          <template #emptyText>
            <a-empty description="暂无阶梯,点击下方「+ 加一档」新增" />
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'min'"><a-input-number v-model:value="record.minYuan" :min="0" /></template>
            <template v-else-if="column.key === 'max'"><a-input-number v-model:value="record.maxYuan" :min="0" /></template>
            <template v-else-if="column.key === 'type'"><a-select v-model:value="record.type" style="width:110px" :options="typeOpts" /></template>
            <template v-else-if="column.key === 'val'"><a-input-number v-model:value="record.val" :min="0" :addon-after="record.type === 'percent' ? '%' : '元'" /></template>
            <template v-else-if="column.key === 'op'"><a-button type="link" danger size="small" @click="removeTier(record._k)">删除</a-button></template>
          </template>
        </a-table>
        <a-space class="mt-2">
          <a-button size="small" @click="addTier">+ 加一档</a-button>
          <a-button type="primary" size="small" :loading="savingRule" @click="saveRule">保存媒体差价</a-button>
        </a-space>
      </a-tab-pane>

      <!-- 收益与提现 -->
      <a-tab-pane key="revenue" tab="收益与提现">
        <a-space class="mb-3" wrap>
          <a-statistic title="可提现收益(元)" :value="(availableCents / 100).toFixed(2)" style="margin-right: 12px" />
          <a-input-number v-model:value="wdYuan" :min="1" :max="availableCents / 100" placeholder="提现金额(元)" />
          <a-button type="primary" :loading="wdLoading" @click="requestWithdraw">申请提现</a-button>
          <span class="hint">仅可提现差价分账收益,不含充值进货本金</span>
        </a-space>

        <div class="rule-title">提现记录</div>
        <a-table
          :columns="wdCols"
          :data-source="wdRows"
          :loading="wdLoading"
          :pagination="wdPagination"
          row-key="id"
          size="small"
          class="mb-4"
          @change="onWdChange"
        >
          <template #emptyText>
            <a-empty description="暂无提现记录" />
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'amount'">{{ yuan(record.amount_cents) }}</template>
            <template v-else-if="column.key === 'status'"><a-tag :color="wdColor(record.status)">{{ wdLabel(record.status) }}</a-tag></template>
            <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
          </template>
        </a-table>

        <div class="rule-title">分账收益明细</div>
        <a-table
          :columns="revCols"
          :data-source="revRows"
          :loading="revLoading"
          :pagination="revPagination"
          row-key="id"
          size="small"
          @change="onRevChange"
        >
          <template #emptyText>
            <a-empty description="暂无分账收益记录" />
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
            <template v-else-if="column.key === 'event_type'">{{ eventLabel(record.event_type) }}</template>
            <template v-else-if="column.key === 'agent'">{{ yuan(record.agent_profit_cents) }}</template>
          </template>
        </a-table>
      </a-tab-pane>
    </a-tabs></SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { pricingApi, type RevenueShare, type Withdrawal } from '@/api/pricing'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

interface TierRow {
  _k: number
  minYuan: number
  maxYuan: number
  type: string
  val: number
}

const tab = ref('credit')
const loading = ref(false)

// 算力值:四类可配置动作(图片标注为独立动作,类同图片生成)
const CREDIT_ACTIONS = ['article', 'image', 'image_annotate', 'metric'] as const
const ACTION_LABEL: Record<string, string> = { article: '文章生成', image: '配图生成', image_annotate: '配图标注', metric: 'AI 测评' }
const creditRows = ref<{ action: string; cost: number }[]>([])
const sell = reactive<Record<string, number>>({})
const savingCredit = ref(false)
const creditCols = [
  { title: '动作', dataIndex: 'action', key: 'action', customRender: ({ text }: { text: string }) => ACTION_LABEL[text] || text },
  { title: '你的进货价', key: 'cost', width: 140 },
  { title: '卖给客户(每次)', key: 'sell', width: 180 },
  { title: '你赚', key: 'profit', width: 140 },
]

// 媒体
const typeOpts = [
  { value: 'fixed', label: '固定(元)' },
  { value: 'percent', label: '百分比(%)' },
]
const tiers = ref<TierRow[]>([])
const savingRule = ref(false)
let seq = 1
const tierCols = [
  { title: '区间下限(元)', key: 'min', width: 150 },
  { title: '区间上限(元,0=不限)', key: 'max', width: 180 },
  { title: '加价方式', key: 'type', width: 140 },
  { title: '加价值', key: 'val', width: 170 },
  { title: '', key: 'op', width: 70 },
]

// 收益 / 提现
const PAGE_SIZE = 20
const revRows = ref<RevenueShare[]>([])
const revLoading = ref(false)
const revPage = ref(1)
const revTotal = ref(0)
const wdRows = ref<Withdrawal[]>([])
const wdLoading = ref(false)
const wdPage = ref(1)
const wdTotal = ref(0)
const wdYuan = ref<number>(0)
const availableCents = ref<number>(0)
const EVENT_LABEL: Record<string, string> = {
  credit_article: '文章生成', credit_image: '配图生成', credit_image_annotate: '配图标注', credit_metric: 'AI 测评', media_publish: '媒体发文', b2b_shop_open: 'B2B 开店', b2b_news_publish: 'B2B 发文',
  credit_article_refund: '文章退款', credit_image_refund: '配图退款', credit_image_annotate_refund: '配图标注退款', credit_metric_refund: '测评退款', media_publish_refund: '媒体退款', b2b_shop_open_refund: 'B2B 开店退款', b2b_news_publish_refund: 'B2B 发文退款',
}
const WD_COLOR: Record<string, string> = { pending: 'orange', paid: 'green', rejected: 'red', approved: 'blue' }
const WD_LABEL: Record<string, string> = { pending: '待审', paid: '已打款', rejected: '已驳回', approved: '已通过' }
const revCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 160 },
  { title: '事件', dataIndex: 'event_type', key: 'event_type', width: 110 },
  { title: '消费方', dataIndex: 'payer_tenant_id', key: 'payer_tenant_id', width: 90 },
  { title: '我的收益(元)', dataIndex: 'agent_profit_cents', key: 'agent', width: 120 },
]
const wdCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 160 },
  { title: '金额(元)', dataIndex: 'amount_cents', key: 'amount', width: 110 },
  { title: '状态', dataIndex: 'status', key: 'status', width: 100 },
  { title: '备注', dataIndex: 'note', key: 'note' },
]

const revPagination = computed(() => ({
  current: revPage.value,
  pageSize: PAGE_SIZE,
  total: revTotal.value,
  showTotal: (t: number) => `共 ${t} 条`,
}))
const wdPagination = computed(() => ({
  current: wdPage.value,
  pageSize: PAGE_SIZE,
  total: wdTotal.value,
  showTotal: (t: number) => `共 ${t} 条`,
}))

function yuan(c: number): string {
  return ((c || 0) / 100).toFixed(2)
}
function eventLabel(s: string): string {
  return EVENT_LABEL[s] || s
}
function wdColor(s: string): string {
  return WD_COLOR[s] || 'default'
}
function wdLabel(s: string): string {
  return WD_LABEL[s] || s
}

async function loadCredit() {
  loading.value = true
  try {
    const { data } = await pricingApi.listCredit()
    const costByAction: Record<string, number> = {}
    for (const b of data.base) {
      if (b.level === 'agent') costByAction[b.action] = b.amount // 代理进货价
    }
    const ownByAction: Record<string, number> = {}
    for (const it of data.items) ownByAction[it.action] = it.amount
    const rows: { action: string; cost: number }[] = []
    for (const a of CREDIT_ACTIONS) {
      const cost = costByAction[a] || 0
      rows.push({ action: a, cost })
      sell[a] = ownByAction[a] || cost // 未设则默认进货价(不赚)
    }
    creditRows.value = rows
  } finally {
    loading.value = false
  }
}

async function saveCredit() {
  savingCredit.value = true
  try {
    for (const a of CREDIT_ACTIONS) {
      await pricingApi.saveCredit({ action: a, amount: sell[a] || 0 })
    }
    message.success('已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    savingCredit.value = false
  }
}

async function loadRules() {
  const { data } = await pricingApi.listRules()
  const rule = (data.items || []).find((r) => r.target === 'agent_customer')
  tiers.value = (rule?.tiers || []).map((t) => ({
    _k: seq++,
    minYuan: t.min_cents / 100,
    maxYuan: t.max_cents / 100,
    type: t.type || 'fixed',
    val: t.type === 'percent' ? t.value : t.value / 100,
  }))
}
function addTier() {
  tiers.value.push({ _k: seq++, minYuan: 0, maxYuan: 0, type: 'fixed', val: 0 })
}
function removeTier(k: number) {
  tiers.value = tiers.value.filter((r) => r._k !== k)
}
async function saveRule() {
  savingRule.value = true
  try {
    const payload = tiers.value.map((r) => ({
      min_cents: Math.round((r.minYuan || 0) * 100),
      max_cents: Math.round((r.maxYuan || 0) * 100),
      type: r.type,
      value: r.type === 'percent' ? Math.round(r.val || 0) : Math.round((r.val || 0) * 100),
    }))
    await pricingApi.saveRule(payload)
    message.success('已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    savingRule.value = false
  }
}

async function loadRevenue() {
  revLoading.value = true
  try {
    const { data } = await pricingApi.listRevenue({ page: revPage.value, page_size: PAGE_SIZE })
    revRows.value = data.items || []
    revTotal.value = data.total || 0
  } finally {
    revLoading.value = false
  }
}
function onRevChange(pag: { current?: number }) {
  revPage.value = pag.current || 1
  loadRevenue()
}

async function loadWithdrawals() {
  wdLoading.value = true
  try {
    const { data } = await pricingApi.listWithdrawals({ page: wdPage.value, page_size: PAGE_SIZE })
    wdRows.value = data.items || []
    wdTotal.value = data.total || 0
  } finally {
    wdLoading.value = false
  }
}
function onWdChange(pag: { current?: number }) {
  wdPage.value = pag.current || 1
  loadWithdrawals()
}

async function loadEarnings() {
  const { data } = await pricingApi.earnings()
  availableCents.value = data.available_cents
}
async function requestWithdraw() {
  if (!wdYuan.value || wdYuan.value <= 0) {
    message.warning('请输入提现金额')
    return
  }
  wdLoading.value = true
  try {
    await pricingApi.requestWithdrawal(Math.round(wdYuan.value * 100))
    message.success('提现申请已提交,待超管审批')
    wdYuan.value = 0
    wdPage.value = 1
    await Promise.all([loadWithdrawals(), loadEarnings()])
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '申请失败')
  } finally {
    wdLoading.value = false
  }
}

watch(tab, (t) => {
  if (t === 'rules') loadRules()
  else if (t === 'revenue') {
    loadRevenue()
    loadWithdrawals()
    loadEarnings()
  }
})

onMounted(loadCredit)
</script>

<style scoped>
.pricing-tabs { padding: 0 var(--g-space-5) var(--g-space-5); }
.sub { color: var(--g-tone-muted); font-size: 13px; margin: 4px 0 16px; max-width: 760px; }
.hint { color: var(--g-tone-muted); font-size: 12px; }
.mb-3 { margin-bottom: 12px; }
.mb-4 { margin-bottom: 16px; }
.mt-2 { margin-top: 8px; }
.mt-3 { margin-top: 12px; }
.rule-title { font-weight: 600; margin: 8px 0; }
@media (max-width: 520px) { .pricing-tabs { padding: 0 var(--g-space-3) var(--g-space-3); } }
</style>
