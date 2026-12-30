<template>
  <div class="page page-wrap">
    <PageHeader eyebrow="COMMERCIAL CONTROL" title="差价与分账" subtitle="配置算力值各档消耗、媒体广场差价规则;查看三方分账对账、审批代理提现。逐级累加:成本→平台、超管加价→超管收益、代理加价→代理收益。" />

    <SectionCard class="pricing-workspace" featured>
    <a-tabs v-model:activeKey="tab">
      <!-- 算力值档位 -->
      <a-tab-pane key="credit" tab="算力值档位">
        <a-alert class="mb-3" type="info" show-icon
          message="每次生成消耗的算力值。AI 测评：企业自有账号每任务计 1 次，平台托管账号按每个实际执行的‘问题 × AI 账号’计 1 次，缺号未测不计费。cost=平台成本,agent=卖给代理价,direct=卖给直属企业价。" />
        <a-table :columns="creditCols" :data-source="creditRows" :pagination="false" :loading="loading" row-key="key" size="middle">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'amount'">
              <a-input-number v-model:value="creditAmounts[record.key]" :min="0" />
            </template>
          </template>
        </a-table>
        <a-space class="mt-3">
          <a-button type="primary" :loading="savingCredit" @click="saveCredit">保存档位</a-button>
          <a-button @click="loadRecommendedCredit">载入推荐默认</a-button>
        </a-space>
      </a-tab-pane>

      <!-- 媒体差价 -->
      <a-tab-pane key="rules" tab="媒体差价">
        <a-alert class="mb-3" type="info" show-icon
          message="按媒体底价区间阶梯加价。命中条件:下限 ≤ 底价 < 上限(上限填 0=无上限)。加价方式:固定(元)或百分比(%)。" />
        <div v-for="t in ['agent', 'direct']" :key="t" class="rule-block">
          <div class="rule-title">{{ t === 'agent' ? '对代理的加价(代理进货价 = 底价 + 此加价)' : '对超管直属企业的加价' }}</div>
          <a-table :columns="tierCols" :data-source="rules[t]" :pagination="false" row-key="_k" size="small">
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'min'"><a-input-number v-model:value="record.minYuan" :min="0" /></template>
              <template v-else-if="column.key === 'max'"><a-input-number v-model:value="record.maxYuan" :min="0" /></template>
              <template v-else-if="column.key === 'type'">
                <a-select v-model:value="record.type" style="width: 110px" :options="typeOpts" />
              </template>
              <template v-else-if="column.key === 'val'">
                <a-input-number v-model:value="record.val" :min="0" :addon-after="record.type === 'percent' ? '%' : '元'" />
              </template>
              <template v-else-if="column.key === 'op'">
                <a-button type="link" danger size="small" @click="removeTier(t, record._k)">删除</a-button>
              </template>
            </template>
          </a-table>
          <a-space class="mt-2" wrap>
            <a-button size="small" @click="addTier(t)">+ 加一档</a-button>
            <a-button size="small" @click="loadRecommendedRule(t)">载入推荐默认</a-button>
            <a-button type="primary" size="small" :loading="savingRule === t" @click="saveRule(t)">保存「{{ t === 'agent' ? '对代理' : '对直属' }}」</a-button>
          </a-space>
          <div v-if="rules[t].length" class="preview">
            <span class="preview__lbl">效果预览(底价 → {{ t === 'agent' ? '进货价' : '直客价' }})</span>
            <span v-for="b in previewBases" :key="b" class="preview__chip">
              {{ b }}元 → <strong>{{ previewFinal(t, b).toFixed(2) }}</strong>元
            </span>
          </div>
        </div>
      </a-tab-pane>

      <!-- 分账对账 -->
      <a-tab-pane key="revenue" tab="分账对账">
        <a-table :columns="revCols" :data-source="revRows" :loading="revLoading" :pagination="revPagination" row-key="id" size="small">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'event_type'">{{ eventLabel(record.event_type) }}</template>
            <template v-else-if="column.key === 'gross'">{{ yuan(record.gross_cents) }}</template>
            <template v-else-if="column.key === 'platform'">{{ yuan(record.platform_cost_cents) }}</template>
            <template v-else-if="column.key === 'super'">{{ yuan(record.super_profit_cents) }}</template>
            <template v-else-if="column.key === 'agent'">{{ yuan(record.agent_profit_cents) }}</template>
            <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
          </template>
        </a-table>
      </a-tab-pane>

      <!-- 提现审批 -->
      <a-tab-pane key="withdraw" tab="提现审批">
        <a-table :columns="wdCols" :data-source="wdRows" :loading="wdLoading" :pagination="wdPagination" row-key="id" size="small">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'amount'">{{ yuan(record.amount_cents) }}</template>
            <template v-else-if="column.key === 'status'"><a-tag :color="wdColor(record.status)">{{ wdLabel(record.status) }}</a-tag></template>
            <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
            <template v-else-if="column.key === 'op'">
              <template v-if="record.status === 'pending'">
                <a-button type="link" size="small" @click="review(record, true)">通过打款</a-button>
                <a-button type="link" size="small" danger @click="review(record, false)">驳回退回</a-button>
              </template>
            </template>
          </template>
        </a-table>
      </a-tab-pane>
    </a-tabs>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { pricingApi, type RevenueShare, type Withdrawal } from '@/api/pricing'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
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

// ── 算力值档位 ──
const ACTIONS = ['article', 'image', 'image_annotate', 'metric']
const LEVELS = ['cost', 'agent', 'direct']
const ACTION_LABEL: Record<string, string> = { article: '文章生成', image: '图片生成', image_annotate: '图片标注', metric: 'AI 测评单次' }
const LEVEL_LABEL: Record<string, string> = { cost: '成本(cost)', agent: '卖给代理(agent)', direct: '卖给直属(direct)' }
const creditAmounts = reactive<Record<string, number>>({})
const creditRows = ref<{ key: string; action: string; level: string }[]>([])
const savingCredit = ref(false)

const creditCols = [
  { title: '动作', dataIndex: 'action', key: 'action', customRender: ({ text }: { text: string }) => ACTION_LABEL[text] || text },
  { title: '档位', dataIndex: 'level', key: 'level', customRender: ({ text }: { text: string }) => LEVEL_LABEL[text] || text },
  { title: '消耗算力值', key: 'amount', width: 200 },
]

// ── 媒体差价 ──
const typeOpts = [
  { value: 'fixed', label: '固定(元)' },
  { value: 'percent', label: '百分比(%)' },
]
const rules = reactive<Record<string, TierRow[]>>({ agent: [], direct: [] })
const savingRule = ref('')
let tierKeySeq = 1
const tierCols = [
  { title: '区间下限(元)', key: 'min', width: 150 },
  { title: '区间上限(元,0=不限)', key: 'max', width: 180 },
  { title: '加价方式', key: 'type', width: 140 },
  { title: '加价值', key: 'val', width: 170 },
  { title: '', key: 'op', width: 70 },
]

// ── 分账 / 提现 ──
const revRows = ref<RevenueShare[]>([])
const revLoading = ref(false)
const wdRows = ref<Withdrawal[]>([])
const wdLoading = ref(false)
// 分账对账 / 提现审批 是持续增长的财务流水。此前两张表 :pagination="false" 且固定取 page:1,page_size:100,
// 超过 100 条的历史记录被静默丢弃 → 对账不完整。后端 /admin/revenue、/admin/withdrawals 已回传 total,改服务端分页。
const FIN_PAGE_SIZE = 20
const revPage = ref(1)
const revTotal = ref(0)
const wdPage = ref(1)
const wdTotal = ref(0)
const revPagination = computed(() => ({
  current: revPage.value,
  pageSize: FIN_PAGE_SIZE,
  total: revTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 条`,
  onChange: (p: number) => { revPage.value = p; loadRevenue() },
}))
const wdPagination = computed(() => ({
  current: wdPage.value,
  pageSize: FIN_PAGE_SIZE,
  total: wdTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 条`,
  onChange: (p: number) => { wdPage.value = p; loadWithdrawals() },
}))
const EVENT_LABEL: Record<string, string> = {
  credit_article: '文章生成', credit_image: '图片生成', credit_image_annotate: '图片标注', credit_metric: 'AI 测评', media_publish: '媒体发文', b2b_shop_open: 'B2B 开店', b2b_news_publish: 'B2B 发文',
  credit_article_refund: '文章退款', credit_image_refund: '图片退款', credit_image_annotate_refund: '图片标注退款', credit_metric_refund: '测评退款', media_publish_refund: '媒体退款', b2b_shop_open_refund: 'B2B 开店退款', b2b_news_publish_refund: 'B2B 发文退款',
}
const WD_COLOR: Record<string, string> = { pending: 'orange', paid: 'green', rejected: 'red', approved: 'blue' }
const WD_LABEL: Record<string, string> = { pending: '待审', paid: '已打款', rejected: '已驳回', approved: '已通过' }
const revCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 160 },
  { title: '事件', dataIndex: 'event_type', key: 'event_type', width: 100 },
  { title: '消费方', dataIndex: 'payer_tenant_id', key: 'payer_tenant_id', width: 80 },
  { title: '代理', dataIndex: 'agent_tenant_id', key: 'agent_tenant_id', width: 70 },
  { title: '总额(元)', dataIndex: 'gross_cents', key: 'gross', width: 90 },
  { title: '平台成本', dataIndex: 'platform_cost_cents', key: 'platform', width: 90 },
  { title: '超管利润', dataIndex: 'super_profit_cents', key: 'super', width: 90 },
  { title: '代理利润', dataIndex: 'agent_profit_cents', key: 'agent', width: 90 },
]
const wdCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 160 },
  { title: '代理', dataIndex: 'agent_tenant_id', key: 'agent_tenant_id', width: 80 },
  { title: '金额(元)', dataIndex: 'amount_cents', key: 'amount', width: 100 },
  { title: '状态', dataIndex: 'status', key: 'status', width: 100 },
  { title: '备注', dataIndex: 'note', key: 'note' },
  { title: '操作', key: 'op', width: 170 },
]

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

function buildCreditRows() {
  const rows: { key: string; action: string; level: string }[] = []
  for (const a of ACTIONS) {
    for (const l of LEVELS) {
      const key = `${a}.${l}`
      rows.push({ key, action: a, level: l })
      if (creditAmounts[key] === undefined) creditAmounts[key] = 0
    }
  }
  creditRows.value = rows
}

async function loadCredit() {
  loading.value = true
  try {
    const { data } = await pricingApi.listCredit()
    for (const it of data.items) creditAmounts[`${it.action}.${it.level}`] = it.amount
  } finally {
    loading.value = false
  }
  buildCreditRows()
}

async function saveCredit() {
  savingCredit.value = true
  try {
    for (const a of ACTIONS) {
      for (const l of LEVELS) {
        await pricingApi.saveCredit({ action: a, level: l, amount: creditAmounts[`${a}.${l}`] || 0 })
      }
    }
    message.success('算力值档位已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    savingCredit.value = false
  }
}

async function loadRules() {
  const { data } = await pricingApi.listRules()
  const byTarget: Record<string, TierRow[]> = { agent: [], direct: [] }
  for (const r of data.items) {
    if (!byTarget[r.target]) continue
    byTarget[r.target] = (r.tiers || []).map((t) => ({
      _k: tierKeySeq++,
      minYuan: t.min_cents / 100,
      maxYuan: t.max_cents / 100,
      type: t.type || 'fixed',
      val: t.type === 'percent' ? t.value : t.value / 100,
    }))
  }
  rules.agent = byTarget.agent
  rules.direct = byTarget.direct
}

function addTier(target: string) {
  rules[target].push({ _k: tierKeySeq++, minYuan: 0, maxYuan: 0, type: 'fixed', val: 0 })
}
function removeTier(target: string, k: number) {
  rules[target] = rules[target].filter((r) => r._k !== k)
}
async function saveRule(target: string) {
  savingRule.value = target
  try {
    const tiers = rules[target].map((r) => ({
      min_cents: Math.round((r.minYuan || 0) * 100),
      max_cents: Math.round((r.maxYuan || 0) * 100),
      type: r.type,
      value: r.type === 'percent' ? Math.round(r.val || 0) : Math.round((r.val || 0) * 100),
    }))
    await pricingApi.saveRule({ target, tiers })
    message.success('差价规则已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    savingRule.value = ''
  }
}

// ── 推荐默认值(article/metric 同迁移 0059;image 同 0062;image_annotate 同 0126) ──
const RECOMMENDED_CREDIT: Record<string, number> = {
  'article.cost': 8, 'article.agent': 10, 'article.direct': 12,
  'image.cost': 40, 'image.agent': 80, 'image.direct': 120,
  'image_annotate.cost': 40, 'image_annotate.agent': 80, 'image_annotate.direct': 120,
  'metric.cost': 12, 'metric.agent': 15, 'metric.direct': 18,
}
function loadRecommendedCredit() {
  for (const k in RECOMMENDED_CREDIT) creditAmounts[k] = RECOMMENDED_CREDIT[k]
  message.info('已载入推荐档位,确认后点「保存档位」')
}

// [下限元, 上限元(0=不限), 方式, 加价值(fixed=元 / percent=%)]
type TierDef = [number, number, 'fixed' | 'percent', number]
const DIRECT_DEF: TierDef[] = [
  [0, 2, 'fixed', 2], [2, 5, 'fixed', 3], [5, 10, 'fixed', 5], [10, 20, 'fixed', 8], [20, 50, 'fixed', 18],
  [50, 100, 'percent', 50], [100, 300, 'percent', 48], [300, 600, 'percent', 45],
  [600, 1500, 'percent', 42], [1500, 3000, 'percent', 38], [3000, 0, 'percent', 34],
]
const AGENT_DEF: TierDef[] = [
  [0, 2, 'fixed', 1], [2, 5, 'fixed', 1.5], [5, 10, 'fixed', 2.5], [10, 20, 'fixed', 4], [20, 50, 'fixed', 9],
  [50, 100, 'percent', 25], [100, 300, 'percent', 24], [300, 600, 'percent', 22],
  [600, 1500, 'percent', 20], [1500, 3000, 'percent', 18], [3000, 0, 'percent', 16],
]
function loadRecommendedRule(target: string) {
  const defs = target === 'direct' ? DIRECT_DEF : AGENT_DEF
  rules[target] = defs.map((d) => ({ _k: tierKeySeq++, minYuan: d[0], maxYuan: d[1], type: d[2], val: d[3] }))
  message.info('已载入推荐差价,确认后点保存')
}

// 效果预览:对给定底价(元)按当前编辑中的阶梯算出加价后价格(元)。
const previewBases = [1, 8, 30, 80, 500, 2000]
function previewFinal(target: string, baseYuan: number): number {
  const baseCents = Math.round(baseYuan * 100)
  for (const r of rules[target]) {
    const min = Math.round((r.minYuan || 0) * 100)
    const max = Math.round((r.maxYuan || 0) * 100)
    if (baseCents >= min && (max === 0 || baseCents < max)) {
      const mk = r.type === 'percent' ? baseYuan * (r.val || 0) / 100 : r.val || 0
      return baseYuan + mk
    }
  }
  return baseYuan
}

async function loadRevenue() {
  revLoading.value = true
  try {
    const { data } = await pricingApi.listRevenue({ page: revPage.value, page_size: FIN_PAGE_SIZE })
    revRows.value = data.items
    revTotal.value = data.total ?? data.items.length
    if (revRows.value.length === 0 && revPage.value > 1) {
      revPage.value -= 1
      await loadRevenue()
    }
  } finally {
    revLoading.value = false
  }
}
async function loadWithdrawals() {
  wdLoading.value = true
  try {
    const { data } = await pricingApi.listWithdrawals({ page: wdPage.value, page_size: FIN_PAGE_SIZE })
    wdRows.value = data.items
    wdTotal.value = data.total ?? data.items.length
    if (wdRows.value.length === 0 && wdPage.value > 1) {
      wdPage.value -= 1
      await loadWithdrawals()
    }
  } finally {
    wdLoading.value = false
  }
}
async function review(w: Withdrawal, approve: boolean) {
  try {
    await pricingApi.reviewWithdrawal(w.id, approve, approve ? '已打款' : '驳回')
    message.success('已处理')
    await loadWithdrawals()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '操作失败')
  }
}

watch(tab, (t) => {
  if (t === 'rules') loadRules()
  else if (t === 'revenue') loadRevenue()
  else if (t === 'withdraw') loadWithdrawals()
})

onMounted(loadCredit)
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }
.mt-2 { margin-top: 8px; }
.mt-3 { margin-top: 12px; }
.rule-block { margin-bottom: 24px; }
.rule-title { font-weight: 600; margin-bottom: 8px; }
.preview {
  margin-top: 12px;
  padding: 10px 12px;
  background: var(--g-surface-inset);
  border-radius: 8px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
}
.preview__lbl { color: var(--g-text-3); margin-right: 4px; }
.preview__chip {
  padding: 2px 8px;
  background: var(--g-surface-card);
  border: 1px solid #eef0f3;
  border-radius: 6px;
  color: var(--g-text-2);
  font-variant-numeric: tabular-nums;
}
.preview__chip strong { color: #16a34a; }
</style>
