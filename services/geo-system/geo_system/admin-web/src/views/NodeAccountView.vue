<template>
  <div class="node-account page-wrap">
    <PageHeader
      eyebrow="NODE FINANCE"
      title="代理钱包"
      subtitle="代理钱包 = 本节点在中心的算力/资金账户。先在这里充值你在中心的余额/算力;给客户充值时按等额 1:1 从中心账户扣除并转入「已分配额度」,客户消费时从该额度核销(不再二次扣你的账户)。"
    />

    <a-spin :spinning="loading">
      <a-row :gutter="16" class="mb-4">
        <a-col :xs="24" :sm="12" :md="6">
          <a-card><a-statistic title="中心余额·可分配(元)" :value="(acct.balance_cents / 100).toFixed(2)" /></a-card>
        </a-col>
        <a-col :xs="24" :sm="12" :md="6">
          <a-card><a-statistic title="中心算力·可分配" :value="acct.credits" /></a-card>
        </a-col>
        <a-col :xs="24" :sm="12" :md="6">
          <a-card><a-statistic title="已分配待消费(元)" :value="(acct.pool_cents / 100).toFixed(2)" /></a-card>
        </a-col>
        <a-col :xs="24" :sm="12" :md="6">
          <a-card><a-statistic title="已分配待消费(算力)" :value="acct.pool_credits" /></a-card>
        </a-col>
      </a-row>

      <!-- 需求4:节点代理醒目看「自己赚的分成」(C端累计充值卡已下线,余额/最近充值改在企业列表行内看) -->
      <a-row :gutter="16" class="mb-4">
        <a-col :xs="24" :md="24">
          <a-card class="kpi-card kpi-earning">
            <a-statistic
              title="我的累计分成收益(元)"
              :value="financeReady ? (fin.earnings_cents / 100).toFixed(2) : '—'"
              :value-style="{ color: '#389e0d' }"
            />
            <div class="hint mt-2">客户消费后我累计赚取的分成。</div>
          </a-card>
        </a-col>
      </a-row>

      <!-- 收益提现:把差价分账收益从中心钱包提现(经中心,中心校验可提现收益 + 平台超管审批打款) -->
      <SectionCard class="mb-4" title="收益提现" featured>
        <a-space wrap class="mb-3">
          <a-statistic title="可提现收益(元)" :value="(availableCents / 100).toFixed(2)" style="margin-right: 12px" />
          <a-input-number
            v-model:value="wdYuan"
            :min="1"
            :max="availableCents / 100"
            :precision="2"
            placeholder="提现金额(元)"
            style="width: 180px"
          />
          <a-button type="primary" :loading="wdLoading" :disabled="availableCents <= 0" @click="requestWithdraw">
            申请提现
          </a-button>
          <span class="hint">仅可提现差价分账收益,不含充值进货本金;提交后由平台审批打款。</span>
        </a-space>
        <a-table
          :columns="wdCols"
          :data-source="wdRows"
          :loading="wdLoading"
          :pagination="wdPagination"
          row-key="id"
          size="small"
          @change="onWdChange"
        >
          <template #emptyText><a-empty description="暂无提现记录" /></template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'amount_cents'">{{ yuan(record.amount_cents) }}</template>
            <template v-else-if="column.key === 'status'">
              <a-tag :color="wdColor(record.status)">{{ wdLabel(record.status) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
          </template>
        </a-table>
      </SectionCard>

      <a-space>
        <a-button type="primary" @click="openRecharge">充值余额</a-button>
        <a-button @click="buyOpen = true">买算力值</a-button>
        <a-button @click="openGift">新客赠送设置</a-button>
        <a-button :loading="txnLoading" @click="refreshAll">刷新</a-button>
        <a-popconfirm
          title="把本节点存量客户余额一次性写入「已分配额度」(不扣你的中心额度)。仅升级后执行一次,执行前请勿给客户充值。"
          ok-text="确认赦免"
          @confirm="doAmnesty"
        >
          <a-button :loading="busy">赦免存量额度</a-button>
        </a-popconfirm>
      </a-space>
      <a-alert v-if="err" type="warning" show-icon class="mt-3" :message="err" />
    </a-spin>

    <!-- 代理账户流水明细(数据在中心库,经 fed 按本节点代理隔离查询) -->
    <SectionCard class="mt-4" title="资金流水">
      <template #actions>
        <a-radio-group v-model:value="txnKind" button-style="solid" size="small" @change="onTxnKindChange">
          <a-radio-button value="balance">余额流水</a-radio-button>
          <a-radio-button value="credit">算力值流水</a-radio-button>
        </a-radio-group>
      </template>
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
          <template v-else-if="column.key === 'balance_after'">{{ yuan(record.balance_after) }}</template>
          <template v-else-if="column.key === 'delta'">
            <span :class="(record.delta ?? 0) >= 0 ? 'amt-pos' : 'amt-neg'">{{ signed(record.delta) }}</span>
          </template>
          <template v-else-if="column.key === 'target'">{{ targetLabel(record) }}</template>
        </template>
      </a-table>
      <div class="hint mt-2">
        流水为本节点代理在中心账户的变动记录;「划转给客户」即给客户充值时按 1:1 转入「已分配额度」的扣减。
      </div>
    </SectionCard>

    <PayCashierModal
      v-model:open="rechargeOpen"
      title="充值中心余额"
      :methods="methodOptions"
      :presets="[1000, 5000, 10000, 50000]"
      :default-amount="1000"
      :create-recharge="nodeApi.nodeRecharge"
      :query-order="nodeApi.nodeRechargeOrder"
      :sync-order="nodeApi.nodeSyncRechargeOrder"
      @paid="onRecharged"
    />

    <a-modal v-model:open="buyOpen" title="买算力值" :confirm-loading="busy" ok-text="确认购买" @ok="doBuy">
      <a-form layout="vertical">
        <a-form-item label="购买数量(算力值)">
          <a-input-number v-model:value="buyAmount" :min="1" :step="1000" style="width: 100%" />
        </a-form-item>
        <div class="hint">
          兑换比例 1 元 = {{ acct.credits_per_yuan }} 算力值,约需 {{ (buyCostCents / 100).toFixed(2) }} 元,从中心余额扣除。
        </div>
      </a-form>
    </a-modal>

    <!-- 新客自费赠送设置(从代理算力池扣) -->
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
              开启后,你每新建一个企业客户,系统从<b>你的代理算力(中心额度·预扣池)</b>里扣出下方数量赠送给该客户;关闭则回落平台默认赠送(平台出,不扣你)。
            </div>
          </a-form-item>
          <a-form-item v-if="giftEnabled" label="每个新客户赠送(算力值)">
            <a-input-number v-model:value="giftCredits" :min="1" :max="giftMax" :step="500" style="width: 100%" />
            <div class="hint mt-2">
              当前你的中心算力·可分配 {{ giftAgentCredits }};上限 {{ giftMax }}。算力不足时新客户将收不到赠送(不影响建客户)。
            </div>
          </a-form-item>
          <div v-else class="hint">关闭中:新客户由平台默认赠送 {{ giftPlatformDefault }} 算力值(平台出,不扣你)。</div>
        </a-form>
      </a-spin>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import type { TablePaginationConfig } from 'ant-design-vue'
import { nodeApi, type NodeWalletTxn, type NodeWithdrawal } from '@/api/node'
import PageHeader from '@/components/PageHeader.vue'
import PayCashierModal from '@/components/PayCashierModal.vue'
import SectionCard from '@/components/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

const loading = ref(false)
const busy = ref(false)
const err = ref('')
const acct = reactive({ credits: 0, balance_cents: 0, credits_per_yuan: 1000, pool_credits: 0, pool_cents: 0 })

// 需求4:C端汇总(累计充值 / 我的累计分成)。失败不阻塞页面,未就绪显示「—」。
const fin = reactive({ customer_recharge_cents: 0, earnings_cents: 0 })
const financeReady = ref(false)

// 与后端 buyCostCents 对齐:向上取整 ceil(算力值 × 100 / 兑换比例)
const buyCostCents = computed(() => {
  const cpy = acct.credits_per_yuan || 1
  return Math.ceil(((buyAmount.value || 0) * 100) / cpy)
})

// 充值收银台(PayCashierModal)自管下单/二维码/倒计时/轮询/成功动画/过期刷新;本页只注入 nodeApi、paid 后刷新。
// 节点支付统一回中心收银台:订单落中心库,组件经 nodeApi 轮询中心订单状态。
const rechargeOpen = ref(false)
// 支付方式不再硬编码:开弹窗前经中心拉「已开通且通道已配置」的方式,只显示中心实际启用的(如仅微信)。
const methodOptions = ref<{ value: string; label: string }[]>([])
async function openRecharge() {
  try {
    const { data } = await nodeApi.nodePaymentMethods()
    methodOptions.value = data.items.map((m) => ({ value: m.method, label: m.display_name }))
  } catch {
    methodOptions.value = []
  }
  rechargeOpen.value = true
}
const buyOpen = ref(false)
const buyAmount = ref(1000)
// 新客自费赠送设置(从代理算力池扣)
const giftOpen = ref(false)
const giftFetching = ref(false)
const giftLoading = ref(false)
const giftEnabled = ref(false)
const giftCredits = ref(5000)
const giftMax = ref(1000000)
const giftAgentCredits = ref(0)
const giftPlatformDefault = ref(0)

async function load() {
  loading.value = true
  err.value = ''
  try {
    const { data } = await nodeApi.nodeAccount()
    Object.assign(acct, data)
  } catch (e) {
    err.value = (e as { response?: { data?: { error?: string } } }).response?.data?.error || '无法读取中心额度'
  } finally {
    loading.value = false
  }
}

// 需求4:拉 C端汇总;失败不阻塞页面(告警 + 维持 0/「—」)。
async function loadFinance() {
  try {
    const { data } = await nodeApi.nodeFinanceSummary()
    fin.customer_recharge_cents = data.customer_recharge_cents || 0
    fin.earnings_cents = data.earnings_cents || 0
    financeReady.value = true
  } catch (e) {
    financeReady.value = false
    console.warn('读取 C端汇总失败', e)
  }
}

// ── 收益提现(差价分账收益从中心钱包提现,经中心校验可提现收益 + 平台超管审批)──────────────
const availableCents = ref(0)
const wdYuan = ref<number>(0)
const wdLoading = ref(false)
const wdRows = ref<NodeWithdrawal[]>([])
const wdPage = ref(1)
const wdPageSize = ref(20)
const wdTotal = ref(0)
const wdPagination = computed<TablePaginationConfig>(() => ({
  current: wdPage.value,
  pageSize: wdPageSize.value,
  total: wdTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 条`,
}))
const wdCols = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '金额(元)', dataIndex: 'amount_cents', key: 'amount_cents', width: 120 },
  { title: '状态', dataIndex: 'status', key: 'status', width: 110 },
  { title: '备注', dataIndex: 'note', key: 'note' },
]
// 状态映射(与中心 pricing.WithdrawPending/Approved/Paid/Rejected 同口径)。
const WD_STATUS: Record<string, { label: string; color: string }> = {
  pending: { label: '待审批', color: 'gold' },
  approved: { label: '审批通过', color: 'blue' },
  paid: { label: '已打款', color: 'green' },
  rejected: { label: '已驳回', color: 'red' },
}
function wdLabel(s?: string): string {
  return (s && WD_STATUS[s]?.label) || s || '—'
}
function wdColor(s?: string): string {
  return (s && WD_STATUS[s]?.color) || 'default'
}

async function loadEarnings() {
  try {
    const { data } = await nodeApi.nodeEarnings()
    availableCents.value = data.available_cents || 0
  } catch (e) {
    console.warn('读取可提现收益失败', e)
  }
}
async function loadWithdrawals() {
  wdLoading.value = true
  try {
    const { data } = await nodeApi.nodeWithdrawals({ page: wdPage.value, page_size: wdPageSize.value })
    wdRows.value = data.items || []
    wdTotal.value = data.total || 0
  } catch (e) {
    message.error(
      (e as { response?: { data?: { error?: string } } }).response?.data?.error || '读取提现记录失败(检查与中心连通)',
    )
  } finally {
    wdLoading.value = false
  }
}
function onWdChange(pag: TablePaginationConfig) {
  wdPage.value = pag.current || 1
  wdPageSize.value = pag.pageSize || 20
  loadWithdrawals()
}
async function requestWithdraw() {
  if (!wdYuan.value || wdYuan.value <= 0) {
    message.warning('请输入提现金额')
    return
  }
  wdLoading.value = true
  try {
    await nodeApi.nodeRequestWithdrawal(Math.round(wdYuan.value * 100))
    message.success('提现申请已提交,待平台审批')
    wdYuan.value = 0
    // 提现冻结后:刷新提现记录/可提现收益/中心余额/分成/余额流水(refreshAll 已含全部)。
    refreshAll()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '申请失败')
  } finally {
    wdLoading.value = false
  }
}

// ── 资金流水(代理在中心账户的余额/算力两本账,服务端分页) ─────────────────────
const txnLoading = ref(false)
const txnKind = ref<'balance' | 'credit'>('balance')
const txnRows = ref<NodeWalletTxn[]>([])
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

// biz_type → 中文(与 portal/agent 钱包页同一字典口径;未知类型兜底显示原值)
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
function yuan(c?: number): string {
  return ((c || 0) / 100).toFixed(2)
}
function signedYuan(c?: number): string {
  const v = (c || 0) / 100
  return (v >= 0 ? '+' : '') + v.toFixed(2)
}
function signed(n?: number): string {
  const v = n || 0
  return (v >= 0 ? '+' : '') + v
}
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
  { title: '变动', dataIndex: 'delta', key: 'delta', width: 100 },
  { title: '变动后余量', dataIndex: 'credits_after', key: 'credits_after', width: 110 },
  { title: '目标企业', key: 'target', width: 180 },
  { title: '备注', dataIndex: 'memo', key: 'memo' },
]

// 目标企业展示:中心解析中心实体、节点本地账册补齐本地客户(给谁充值/赚谁的差价);
// 无目标(充值/兑换/调账等自身账务)显示 —。
function targetLabel(r: { target_tenant_id?: number; target_tenant_name?: string }): string {
  if (!r.target_tenant_id) return '—'
  return r.target_tenant_name
    ? `${r.target_tenant_name} (#${r.target_tenant_id})`
    : `企业 #${r.target_tenant_id}`
}

// 在途守卫(同 PayCashierModal 的 pollSeq):fed 双跳延迟方差大,切 kind 时旧响应后到会把
// 余额行灌进算力列(错账本张冠李戴);只认最后一次发起的请求,旧响应直接丢弃。
let txnSeq = 0
async function loadTxns() {
  const seq = ++txnSeq
  txnLoading.value = true
  try {
    const { data } = await nodeApi.nodeTransactions(txnKind.value, {
      page: txnPage.value,
      page_size: txnPageSize.value,
    })
    if (seq !== txnSeq) return
    txnRows.value = data.items || []
    txnTotal.value = data.total || 0
  } catch (e) {
    if (seq !== txnSeq) return
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '读取流水失败(检查与中心连通)')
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
  load()
  loadFinance()
  loadEarnings()
  txnPage.value = 1
  loadTxns()
  wdPage.value = 1
  loadWithdrawals()
}

function onRecharged() {
  message.success('充值成功,中心余额已到账')
  refreshAll()
}

async function doBuy() {
  if (!buyAmount.value || buyAmount.value <= 0) {
    message.warning('请输入购买数量')
    return
  }
  busy.value = true
  try {
    await nodeApi.nodeBuyCredits(Math.round(buyAmount.value))
    buyOpen.value = false
    message.success('购买成功')
    refreshAll()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '购买失败(检查中心余额)')
  } finally {
    busy.value = false
  }
}

async function doAmnesty() {
  busy.value = true
  try {
    const { data } = await nodeApi.amnestySeed()
    message.success(`赦免完成:算力 ${data.credits}、余额 ${(data.cents / 100).toFixed(2)} 元已写入已分配额度`)
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '赦免失败(检查与中心连通)')
  } finally {
    busy.value = false
  }
}

async function openGift() {
  giftOpen.value = true
  giftFetching.value = true
  try {
    const { data } = await nodeApi.getSignupGift()
    giftEnabled.value = data.enabled === 1
    giftCredits.value = data.credits > 0 ? data.credits : data.platform_default || 5000
    giftMax.value = data.max_credits || 1000000
    giftAgentCredits.value = data.agent_credits || 0
    giftPlatformDefault.value = data.platform_default || 0
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '读取赠送设置失败')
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
    await nodeApi.saveSignupGift({ enabled: enabled as 0 | 1, credits })
    giftOpen.value = false
    message.success('已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    giftLoading.value = false
  }
}

onMounted(() => {
  load()
  loadFinance()
  loadEarnings()
  loadTxns()
  loadWithdrawals()
})
</script>

<style scoped>
.mb-4 {
  margin-bottom: 16px;
}
.mt-2 {
  margin-top: 8px;
}
.mt-3 {
  margin-top: 12px;
}
.mt-4 {
  margin-top: 16px;
}
.hint {
  color: var(--g-text-3);
  font-size: 12px;
}
.amt-pos {
  color: #389e0d;
}
.amt-neg {
  color: #cf1322;
}
/* 需求4:C端汇总 KPI 卡——比上方额度卡更醒目 */
.kpi-card {
  border: 1px solid #91caff;
  background: var(--g-primary-bg-2);
}
.kpi-card :deep(.ant-statistic-content) {
  font-size: 28px;
}
.kpi-earning {
  border-color: #b7eb8f;
  background: #f6ffed;
}
</style>
