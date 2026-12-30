<template>
  <div class="page">
    <section class="business-hero">
      <div>
        <div class="business-kicker">PARTNER GROWTH WORKSPACE</div>
        <h1 class="welcome-title">{{ welcomeTitle }}</h1>
        <p class="welcome-sub">掌握客户增长、资金与审核进度，继续处理当前最重要的经营动作。</p>
      </div>
      <div class="business-hero__actions">
        <a-button type="primary" @click="goRoute('customers')"><TeamOutlined />管理企业</a-button>
        <a-button @click="goRoute('review')"><AuditOutlined />审核中心</a-button>
      </div>
      <div class="business-hero__facts">
        <span>企业 {{ stats.total }}</span>
        <span>本月新增 {{ stats.newThisMonth }}</span>
        <span>暂停客户 {{ stats.disabled }}</span>
        <span>待审核 {{ pending.total }}</span>
      </div>
    </section>

    <!-- 真实经营指标 -->
    <a-row :gutter="[16, 16]" class="kpi-row">
      <a-col :xs="12" :sm="12" :md="8" :lg="{ span: 4, flex: '1 1 0' }">
        <a-card size="small" class="kpi-card kpi-card--customers">
          <TeamOutlined class="kpi-watermark" />
          <a-statistic title="企业总数" :value="stats.total" :loading="loadingCustomers" />
        </a-card>
      </a-col>
      <a-col :xs="12" :sm="12" :md="8" :lg="{ span: 4, flex: '1 1 0' }">
        <a-card size="small" class="kpi-card kpi-card--growth">
          <RiseOutlined class="kpi-watermark" />
          <a-statistic title="本月新增" :value="stats.newThisMonth" :loading="loadingCustomers" />
        </a-card>
      </a-col>
      <a-col :xs="12" :sm="12" :md="8" :lg="{ span: 4, flex: '1 1 0' }">
        <a-card size="small" class="kpi-card kpi-card--wallet">
          <WalletOutlined class="kpi-watermark" />
          <a-statistic title="余额(元)" :value="balanceYuan" :precision="2" :loading="loadingWallet" />
        </a-card>
      </a-col>
      <a-col :xs="12" :sm="12" :md="8" :lg="{ span: 4, flex: '1 1 0' }">
        <a-card size="small" class="kpi-card kpi-card--credits">
          <ThunderboltOutlined class="kpi-watermark" />
          <a-statistic title="算力值" :value="stats.credits" :loading="loadingWallet" />
        </a-card>
      </a-col>
      <a-col :xs="12" :sm="12" :md="8" :lg="{ span: 4, flex: '1 1 0' }">
        <a-card size="small" class="kpi-card kpi-card--earnings">
          <AccountBookOutlined class="kpi-watermark" />
          <a-statistic title="可提现(元)" :value="withdrawableYuan" :precision="2" :loading="loadingEarnings" />
        </a-card>
      </a-col>
    </a-row>

    <div class="workspace-grid">
      <!-- 待办区:三类待审(认证 / 投放 / 自动任务) -->
      <a-card size="small" class="sec todo-section">
        <template #title>
          <div class="section-title"><span>待办事项</span><small>{{ pending.total }} 项</small></div>
        </template>
        <a-spin :spinning="loadingPending">
          <template v-if="pendingTodos.length > 0">
            <div class="todo-list">
              <button
                v-for="t in pendingTodos"
                :key="t.key"
                type="button"
                class="todo-item todo-item--clickable"
                @click="goReview(t.tab)"
              >
                <span class="todo-name">
                  {{ t.label }}
                  <a-badge :count="t.count" :number-style="{ backgroundColor: 'var(--g-warning)' }" />
                </span>
                <span class="todo-go">去审核 →</span>
              </button>
            </div>
          </template>
          <a-empty v-else :description="pendingFailed ? '待办加载失败，请稍后刷新' : '暂无待办'" :image="emptyImage" />
        </a-spin>
      </a-card>

      <!-- 快捷入口 -->
      <a-card size="small" class="sec quick-section">
        <template #title><div class="section-title"><span>经营入口</span><small>常用功能</small></div></template>
        <div class="quick-grid">
          <button v-for="q in quickLinks" :key="q.name" type="button" class="quick-card" @click="goRoute(q.name)">
            <component :is="q.icon" class="quick-icon" />
            <span class="quick-copy">
              <span class="quick-title">{{ q.title }}</span>
              <span class="quick-desc">{{ q.desc }}</span>
            </span>
            <span class="quick-arrow">→</span>
          </button>
        </div>
      </a-card>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Empty } from 'ant-design-vue'
import {
  TeamOutlined,
  WalletOutlined,
  AccountBookOutlined,
  SkinOutlined,
  AuditOutlined,
  RiseOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons-vue'
import { agentApi } from '@/api/agent'
import { reviewApi, type PendingCounts } from '@/api/review'
import { walletApi } from '@/api/wallet'
import { pricingApi } from '@/api/pricing'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'

const router = useRouter()
const auth = useAuthStore()
const branding = useBrandingStore()

const emptyImage = Empty.PRESENTED_IMAGE_SIMPLE

const loadingCustomers = ref(false)
const loadingWallet = ref(false)
const loadingEarnings = ref(false)
const loadingPending = ref(false)
const pendingFailed = ref(false)

// 待审计数:认证/投放/自动任务(来自审核中心聚合接口)
const pending = reactive<PendingCounts>({ cert: 0, automation: 0, media: 0, total: 0 })

// 待办项配置:仅展示计数大于 0 的项,点击跳审核中心并带 tab
const pendingTodos = computed(() =>
  [
    { key: 'cert', label: '待审认证企业', count: pending.cert, tab: 'cert' },
    { key: 'media', label: '待审媒体投放', count: pending.media, tab: 'media' },
    { key: 'automation', label: '待审自动任务', count: pending.automation, tab: 'automation' },
  ].filter((t) => t.count > 0),
)

const stats = reactive({
  total: 0,
  newThisMonth: 0,
  disabled: 0,
  balanceCents: 0,
  credits: 0,
  withdrawableCents: 0,
})

// 欢迎语品牌名:代理自有品牌 > 租户显示名 > 中性回落
const welcomeTitle = computed(() => {
  const brand = branding.brandName || auth.me?.tenant?.display_name || '代理控制台'
  return `${brand} · 经营概览`
})

const balanceYuan = computed(() => stats.balanceCents / 100)
const withdrawableYuan = computed(() => stats.withdrawableCents / 100)

const quickLinks = [
  { name: 'customers', title: '企业管理', desc: '新建与维护客户企业', icon: TeamOutlined },
  { name: 'wallet', title: '钱包', desc: '余额、算力值与充值', icon: WalletOutlined },
  { name: 'pricing', title: '差价与收益', desc: '定价、分润与提现', icon: AccountBookOutlined },
  { name: 'branding', title: '品牌与域名', desc: '套牌品牌与访问域名', icon: SkinOutlined },
] as const

function goRoute(name: string) {
  router.push({ name })
}

// 跳转审核中心,可带 tab 参数(审核中心据此默认选中分类)
function goReview(tab?: string) {
  router.push({ name: 'review', query: tab ? { tab } : undefined })
}

// 是否落在当前自然月内
function isThisMonth(iso: string): boolean {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return false
  const now = new Date()
  return d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth()
}

// 企业聚合:一次性拉取上限 200 条,客户端计算各项指标
async function loadCustomers() {
  loadingCustomers.value = true
  try {
    const { data } = await agentApi.listCustomers({ page: 1, page_size: 200 })
    const items = data.items || []
    stats.total = data.total
    stats.newThisMonth = items.filter((c) => isThisMonth(c.created_at)).length
    stats.disabled = items.filter((c) => c.status === 0).length
  } catch (e) {
    console.error('[agent-dashboard] load customers failed', e)
  } finally {
    loadingCustomers.value = false
  }
}

async function loadWallet() {
  loadingWallet.value = true
  try {
    const { data } = await walletApi.summary()
    stats.balanceCents = data.balance_cents
    stats.credits = data.credits
  } catch (e) {
    console.error('[agent-dashboard] load wallet failed', e)
  } finally {
    loadingWallet.value = false
  }
}

async function loadPending() {
  loadingPending.value = true
  pendingFailed.value = false
  try {
    const { data } = await reviewApi.pendingCounts()
    pending.cert = data.cert
    pending.automation = data.automation
    pending.media = data.media
    pending.total = data.total
  } catch (e) {
    pendingFailed.value = true
    console.error('[agent-dashboard] load pending counts failed', e)
  } finally {
    loadingPending.value = false
  }
}

async function loadEarnings() {
  loadingEarnings.value = true
  try {
    const { data } = await pricingApi.earnings()
    stats.withdrawableCents = data.available_cents
  } catch (e) {
    console.error('[agent-dashboard] load earnings failed', e)
  } finally {
    loadingEarnings.value = false
  }
}

onMounted(() => {
  // 各块数据并行加载,各自独立 try/catch,互不阻塞
  loadCustomers()
  loadWallet()
  loadEarnings()
  loadPending()
})
</script>

<style scoped>
.page {
  padding: 0;
}
.page > * + * { margin-top: 20px; }
.business-hero {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 18px 28px;
  padding: 30px;
  overflow: hidden;
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-2xl);
  background: var(--g-tone-card);
  background:
    radial-gradient(circle at 88% 0, color-mix(in srgb, var(--g-primary) 10%, transparent), transparent 38%),
    var(--g-tone-card);
  box-shadow: var(--g-shadow-md);
}
.business-kicker {
  margin-bottom: 7px;
  color: var(--g-primary);
  font: 700 10px/1 var(--g-font-mono);
  letter-spacing: .14em;
}
.welcome-title {
  color: var(--g-tone-heading);
  font-family: Georgia, 'Songti SC', 'STSong', serif;
  font-size: 30px;
  line-height: 1.2;
  font-weight: 700;
  margin: 0;
}
.welcome-sub {
  max-width: 680px;
  color: var(--g-tone-muted);
  font-size: var(--g-fs-sm);
  margin: 8px 0 0;
}
.business-hero__actions { display: flex; align-items: center; gap: 10px; }
.business-hero__facts {
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  gap: 10px 24px;
  padding-top: 18px;
  color: var(--g-tone-muted);
  border-top: 1px solid var(--g-tone-border);
  font-size: var(--g-fs-sm);
  font-variant-numeric: tabular-nums;
}
.kpi-row {
  margin-bottom: 0;
}
.kpi-card {
  position: relative;
  min-height: 126px;
  overflow: hidden;
  border-radius: var(--g-radius-lg);
  background: var(--g-tone-card);
}
.kpi-card :deep(.ant-card-body) { position: relative; z-index: 1; }
.kpi-card :deep(.ant-statistic-title) { color: var(--g-tone-muted); font-size: var(--g-fs-sm); }
.kpi-card :deep(.ant-statistic-content) { color: var(--g-tone-heading); font: 700 30px/1.2 var(--g-font-mono); }
.kpi-watermark {
  position: absolute;
  right: 14px;
  bottom: 10px;
  z-index: 0;
  color: var(--g-primary);
  font-size: 46px;
  opacity: .08;
}
.kpi-card--earnings { background: linear-gradient(145deg, var(--g-tone-card), color-mix(in srgb, var(--g-success) 7%, var(--g-tone-card))) !important; }
.workspace-grid { display: grid; grid-template-columns: minmax(0, .9fr) minmax(0, 1.1fr); gap: 20px; }
.sec {
  margin-bottom: 0;
  border-radius: var(--g-radius-xl);
  background: var(--g-tone-card);
}
.section-title { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; }
.section-title span { color: var(--g-tone-heading); font-weight: var(--g-fw-bold); }
.section-title small { color: var(--g-tone-muted); font-size: var(--g-fs-xs); font-weight: var(--g-fw-normal); }
.quick-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.todo-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.todo-item {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 15px;
  color: inherit;
  font: inherit;
  text-align: left;
  background: var(--g-tone-surface);
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-md);
}
.todo-item--clickable {
  cursor: pointer;
  transition: transform var(--g-trans-base), border-color var(--g-trans-base);
}
.todo-item--clickable:hover {
  border-color: var(--g-primary-border);
  transform: translateY(-1px);
}
.todo-name {
  font-size: var(--g-fs-base);
  color: var(--g-tone-heading);
  display: inline-flex;
  align-items: center;
  gap: 8px;
}
.todo-go { color: var(--g-primary); font-size: var(--g-fs-xs); font-weight: var(--g-fw-semibold); }
.quick-card {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: center;
  gap: 12px;
  min-width: 0;
  min-height: 92px;
  padding: 15px;
  color: inherit;
  text-align: left;
  font: inherit;
  background: var(--g-tone-surface);
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-md);
  cursor: pointer;
  transition: transform var(--g-trans-base), border-color var(--g-trans-base), box-shadow var(--g-trans-base);
}
.quick-card:hover {
  border-color: var(--g-primary-border);
  box-shadow: var(--g-shadow-sm);
  transform: translateY(-2px);
}
.quick-icon {
  width: 38px;
  height: 38px;
  display: grid;
  place-items: center;
  color: var(--g-primary);
  font-size: 20px;
  background: var(--g-primary-bg-2);
  border-radius: var(--g-radius-md);
}
.quick-copy { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.quick-title {
  color: var(--g-tone-heading);
  font-size: var(--g-fs-base);
  font-weight: var(--g-fw-semibold);
}
.quick-desc {
  overflow: hidden;
  color: var(--g-tone-muted);
  font-size: var(--g-fs-xs);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.quick-arrow { color: var(--g-primary); font-weight: var(--g-fw-bold); }
.todo-item:focus-visible,
.quick-card:focus-visible { outline: 3px solid var(--g-primary-border); outline-offset: 2px; }

@media (max-width: 1050px) {
  .workspace-grid { grid-template-columns: 1fr; }
}
@media (max-width: 700px) {
  .business-hero { grid-template-columns: 1fr; padding: 22px 20px; }
  .business-hero__actions { justify-content: flex-start; }
  .welcome-title { font-size: 26px; }
  .quick-grid { grid-template-columns: 1fr; }
}
@media (prefers-reduced-motion: reduce) {
  .page *,
  .page *::before,
  .page *::after { animation: none !important; transition-duration: .01ms !important; }
}
</style>
