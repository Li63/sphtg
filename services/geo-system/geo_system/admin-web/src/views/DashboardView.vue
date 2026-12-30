<template>
  <div class="dashboard-page">
    <section class="ops-hero">
      <PageHeader
        eyebrow="GOVERNANCE WORKSPACE"
        :title="srv.isNode ? '节点经营与服务总览' : '平台运营与治理总览'"
        :subtitle="dashboardSubtitle"
      >
        <template #actions>
          <span class="mode-badge" :class="{ 'mode-badge--node': srv.isNode }">
            <span class="mode-badge__dot" />{{ srv.isNode ? '独立节点' : '中心平台' }}
          </span>
        </template>
      </PageHeader>
      <div class="ops-hero__summary">
        <span>{{ srv.isNode ? '本地客户' : '平台企业' }} {{ stats.orgs }}</span>
        <span>活跃 AI 平台 {{ stats.platforms_active }}</span>
        <span>待处理 {{ review.counts.total }}</span>
      </div>
    </section>

    <!-- 待我审核:有积压才显示,点击直达对应审核页 -->
    <SectionCard
      v-if="review.counts.total > 0"
      title="待我审核"
      :subtitle="`共 ${review.counts.total} 项待处理`"
    >
      <div class="todo-grid">
        <button
          v-for="t in todoCards"
          :key="t.key"
          type="button"
          class="todo-card"
          @click="$router.push(t.target)"
        >
          <div class="todo-card__count">{{ t.count }}</div>
          <div class="todo-card__label">{{ t.label }}</div>
          <div class="todo-card__hint">点击处理 →</div>
        </button>
      </div>
    </SectionCard>

    <!-- KPI 卡:白底为主,数字字号 34px -->
    <a-row :gutter="[16, 16]" class="g-stagger-in">
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--primary"><BankOutlined /></div>
            <span class="kpi-label">{{ srv.isNode ? '客户数' : '企业数' }}</span>
          </div>
          <div class="kpi-value">{{ aOrgs }}</div>
          <div class="kpi-caption">已注册租户</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--sky"><TeamOutlined /></div>
            <span class="kpi-label">用户数</span>
          </div>
          <div class="kpi-value">{{ aUsers }}</div>
          <div class="kpi-caption">含超管 + 企业用户</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--mint"><FileTextOutlined /></div>
            <span class="kpi-label">文章数</span>
          </div>
          <div class="kpi-value">{{ aArticles }}</div>
          <div class="kpi-caption">累计创作</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--amber"><SendOutlined /></div>
            <span class="kpi-label">发布数</span>
          </div>
          <div class="kpi-value">{{ aPublishes }}</div>
          <div class="kpi-caption">含自有平台 + 媒体广场</div>
        </div>
      </a-col>
    </a-row>

    <!-- 第二排 KPI:测效果业务指标(任务数 / 询问次数 / 命中率 / 平台数) -->
    <a-row :gutter="[16, 16]" class="g-stagger-in">
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--rose"><ExperimentOutlined /></div>
            <span class="kpi-label">测效果任务</span>
          </div>
          <div class="kpi-value">{{ aMetricTasks }}</div>
          <div class="kpi-caption">已完成 {{ stats.metric_tasks_done }}</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--sky"><MessageOutlined /></div>
            <span class="kpi-label">累计询问</span>
          </div>
          <div class="kpi-value">{{ aMetricQueries }}</div>
          <div class="kpi-caption">已完成的 AI 询问次数</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card kpi-card--hero">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--hero"><AimOutlined /></div>
            <span class="kpi-label">品牌曝光率</span>
          </div>
          <div class="kpi-value">{{ exposureLabel }}</div>
          <div class="kpi-caption">命中 {{ aBrandHits }} / {{ aMetricQueries }} 次</div>
        </div>
      </a-col>
      <a-col :xs="12" :sm="12" :md="6">
        <div class="kpi-card">
          <div class="kpi-head">
            <div class="kpi-icon kpi-icon--primary"><CloudServerOutlined /></div>
            <span class="kpi-label">激活 AI 平台</span>
          </div>
          <div class="kpi-value">{{ aPlatformsActive }}</div>
          <div class="kpi-caption">有实际询问数据的平台数</div>
        </div>
      </a-col>
    </a-row>

    <SectionCard title="快速上手" subtitle="让企业用户能用起来需要的 4 步">
      <div class="quick-grid">
        <button
          v-for="(step, idx) in steps"
          :key="step.key"
          type="button"
          class="quick-card"
          :class="{ 'quick-card--readonly': srv.isNode && step.key === 'providers' }"
          :disabled="srv.isNode && step.key === 'providers'"
          @click="(srv.isNode && step.key === 'providers') ? undefined : $router.push(step.target)"
        >
          <div class="quick-accent" :style="{ background: step.accentBar }" />
          <div class="quick-num" :style="{ color: step.accent }">0{{ idx + 1 }}</div>
          <template v-if="srv.isNode && step.key === 'providers'">
            <div class="quick-title">AI 由中心统一提供</div>
            <div class="quick-desc">无需配置 LLM Provider,中心已统一接入</div>
          </template>
          <template v-else>
            <div class="quick-title">{{ step.title }}</div>
            <div class="quick-desc">{{ step.desc }}</div>
            <div class="quick-arrow" :style="{ color: step.accent }">→</div>
          </template>
        </button>
      </div>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive } from 'vue'
import {
  BankOutlined,
  TeamOutlined,
  FileTextOutlined,
  SendOutlined,
  ExperimentOutlined,
  MessageOutlined,
  AimOutlined,
  CloudServerOutlined,
} from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { dashboardApi } from '@/api/dashboard'
import { useCountUp } from '@/composables/useCountUp'
import { useReviewStore } from '@/stores/review'
import { useServerStore } from '@/stores/server'

const srv = useServerStore()
const review = useReviewStore()
const dashboardSubtitle = computed(() => srv.isNode
  ? '聚焦本节点客户、内容生产、效果评测与本地服务状态'
  : '汇总企业、用户、内容生产、审核积压与 GEO 效果数据')

// 待我审核:有积压才显示,点击直达对应审核页
const todoCards = computed(() =>
  [
    { key: 'automation', label: '自动任务审核', count: review.counts.automation, target: '/automation-review' },
    { key: 'media', label: '媒体广场审核', count: review.counts.media_square, target: '/media-square-review' },
    { key: 'metric', label: '自动评测审核', count: review.counts.metric, target: '/metric-automation-review' },
  ].filter((t) => t.count > 0),
)

const stats = reactive({
  orgs: 0,
  users: 0,
  articles: 0,
  publishes: 0,
  metric_tasks: 0,
  metric_tasks_done: 0,
  metric_queries: 0,
  brand_hits: 0,
  exposure_rate: 0,
  platforms_active: 0,
})

// 每个 KPI 数字 countup 滚动入场 — 给"实时计算"的智能感。
// 注意:reactive 内字段需用 () => 函数取最新值,直接传 stats.orgs 会丢响应性。
const aOrgs = useCountUp(() => stats.orgs)
const aUsers = useCountUp(() => stats.users)
const aArticles = useCountUp(() => stats.articles)
const aPublishes = useCountUp(() => stats.publishes)
const aMetricTasks = useCountUp(() => stats.metric_tasks)
const aMetricQueries = useCountUp(() => stats.metric_queries)
const aBrandHits = useCountUp(() => stats.brand_hits)
const aPlatformsActive = useCountUp(() => stats.platforms_active)
// 曝光率单独 countup,精度 1 位小数,显示 38.5%
const aExposurePct = useCountUp(() => (stats.exposure_rate || 0) * 100, { precision: 1 })

const exposureLabel = computed(() => {
  if (!stats.exposure_rate || stats.exposure_rate <= 0) return '0%'
  return aExposurePct.value.toFixed(1) + '%'
})

// 首屏拉一次实时聚合数据;接口失败时静默(KPI 保持 0,/sys/status 还能继续展示)
async function loadStats() {
  try {
    const { data } = await dashboardApi.summary()
    Object.assign(stats, data)
  } catch (e) {
    console.error('[admin-dashboard] load summary failed', e)
  }
}

onMounted(() => {
  loadStats()
  review.refresh()
})

const steps = [
  {
    key: 'providers', title: '配 LLM Provider', desc: '未配 LLM,文章生成无法工作',
    target: '/providers',
    accent: '#1e40af',
    accentBar: 'linear-gradient(90deg, #60a5fa, #1e40af)',
  },
  {
    key: 'embed', title: '配 Embedding(可选)', desc: '不配也能用本地兜底向量',
    target: '/providers',
    accent: '#1d4ed8',
    accentBar: 'linear-gradient(90deg, #93c5fd, #1d4ed8)',
  },
  {
    key: 'orgs', title: '新建企业', desc: '在「企业管理」建一个 organization',
    target: '/orgs',
    accent: '#047857',
    accentBar: 'linear-gradient(90deg, #6ee7b7, #047857)',
  },
  {
    key: 'users', title: '建 org_admin', desc: '把账号给企业方,/portal/login 登录',
    target: '/users',
    accent: '#b45309',
    accentBar: 'linear-gradient(90deg, #fcd34d, #b45309)',
  },
]
</script>

<style scoped>
.dashboard-page > * + * {
  margin-top: var(--g-space-6);
}

.ops-hero {
  padding: 28px 30px;
  overflow: hidden;
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-2xl);
  background: var(--g-tone-card);
  background:
    radial-gradient(circle at 90% 0, color-mix(in srgb, var(--g-primary) 10%, transparent), transparent 38%),
    var(--g-tone-card);
  box-shadow: var(--g-shadow-md);
}
.ops-hero :deep(.g-page-header__eyebrow) { color: var(--g-primary); font: 700 10px/1 var(--g-font-mono); letter-spacing: .14em; }
.ops-hero :deep(.g-page-header__title) { color: var(--g-tone-heading); font-family: Georgia, 'Songti SC', 'STSong', serif; font-size: 30px; }
.ops-hero :deep(.g-page-header__subtitle) { color: var(--g-tone-muted); }
.ops-hero__summary {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 24px;
  margin-top: 24px;
  padding-top: 18px;
  border-top: 1px solid var(--g-tone-border);
  color: var(--g-tone-muted);
  font-size: var(--g-fs-sm);
  font-variant-numeric: tabular-nums;
}
.mode-badge {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 7px 12px;
  color: var(--g-primary);
  background: var(--g-primary-bg-2);
  border: 1px solid var(--g-primary-border);
  border-radius: var(--g-radius-pill);
  font-size: var(--g-fs-xs);
  font-weight: var(--g-fw-semibold);
}
.mode-badge--node { color: var(--g-success); background: var(--g-success-bg); border-color: color-mix(in srgb, var(--g-success) 24%, transparent); }
.mode-badge__dot { width: 7px; height: 7px; border-radius: 50%; background: currentColor; }

.kpi-card {
  background: var(--g-tone-card);
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-lg);
  padding: var(--g-space-5);
  transition: all var(--g-trans-base);
  min-height: 124px;
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.kpi-card:hover {
  border-color: var(--g-primary-border);
  transform: translateY(-1px);
  box-shadow: var(--g-shadow-md);
}

/* 主次:品牌曝光率为北极星指标,深底白字强调,打破 8 卡均匀网格 */
.kpi-card--hero {
  background: var(--g-primary-gradient);
  border-color: transparent;
}
.kpi-card--hero .kpi-label,
.kpi-card--hero .kpi-caption {
  color: rgba(255, 255, 255, 0.78);
}
.kpi-card--hero .kpi-value {
  color: #fff;
  font-size: 40px;
}
.kpi-icon--hero {
  background: rgba(255, 255, 255, 0.16);
  color: #fff;
}
.kpi-card--hero:hover {
  border-color: transparent;
  box-shadow: var(--g-shadow-pop);
}

/* 待我审核卡 */
.todo-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: var(--g-space-4);
}
.todo-card {
  border: 1px solid var(--g-danger-bg);
  background: var(--g-tone-card);
  border-radius: var(--g-radius-lg);
  padding: var(--g-space-4) var(--g-space-5);
  cursor: pointer;
  transition: all var(--g-trans-base);
  color: inherit;
  text-align: left;
  font: inherit;
}
.todo-card:hover {
  transform: translateY(-2px);
  box-shadow: var(--g-shadow-md);
  border-color: var(--g-danger);
}
.todo-card__count {
  font-size: 28px;
  font-weight: var(--g-fw-bold);
  color: var(--g-danger);
  line-height: 1.1;
  font-variant-numeric: tabular-nums;
}
.todo-card__label {
  font-size: var(--g-fs-base);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  margin-top: 4px;
}
.todo-card__hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 2px;
}
.kpi-head {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
}
.kpi-icon {
  width: 36px;
  height: 36px;
  border-radius: var(--g-radius-md);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 18px;
}
.kpi-icon--primary { background: var(--g-primary-bg);  color: var(--g-primary-active); }
.kpi-icon--sky    { background: #dbeafe;              color: #1d4ed8; }
.kpi-icon--mint   { background: #d1fae5;              color: #047857; }
.kpi-icon--amber  { background: #fef3c7;              color: #b45309; }
.kpi-icon--rose   { background: #ffe4e6;              color: #be123c; }
.kpi-label {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
  font-weight: var(--g-fw-medium);
}
.kpi-value {
  font-size: 34px;
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  line-height: 1.1;
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
}
.kpi-caption {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}

.quick-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: var(--g-space-4);
}
.quick-card {
  background: var(--g-tone-card);
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-lg);
  padding: var(--g-space-5);
  padding-top: var(--g-space-6);
  position: relative;
  cursor: pointer;
  transition: all var(--g-trans-base);
  min-height: 148px;
  overflow: hidden;
  color: inherit;
  text-align: left;
  font: inherit;
}
.quick-card:hover {
  transform: translateY(-2px);
  border-color: var(--g-primary-border);
  box-shadow: var(--g-shadow-md);
}
.quick-accent {
  position: absolute;
  top: 0; left: 0; right: 0;
  height: 4px;
}
.quick-num {
  font-size: 28px;
  font-weight: var(--g-fw-bold);
  letter-spacing: -0.04em;
  line-height: 1;
  margin-bottom: var(--g-space-3);
  font-variant-numeric: tabular-nums;
}
.quick-title {
  font-size: var(--g-fs-lg);
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  margin-bottom: 4px;
}
.quick-desc {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
}
.quick-arrow {
  position: absolute;
  bottom: var(--g-space-3);
  right: var(--g-space-4);
  font-size: 18px;
  opacity: 0;
  transition: all var(--g-trans-base);
  font-weight: var(--g-fw-bold);
}
.quick-card:hover .quick-arrow {
  opacity: 1;
  transform: translateX(2px);
}

/* node 模式:AI 由中心统一提供,该步只读,去掉点击手势与抬升反馈 */
.quick-card--readonly {
  cursor: not-allowed;
  opacity: .72;
}
.quick-card--readonly:hover {
  transform: none;
  border-color: var(--g-border-light);
  box-shadow: none;
}
.todo-card:focus-visible,
.quick-card:focus-visible { outline: 3px solid var(--g-primary-border); outline-offset: 2px; }

@media (max-width: 700px) {
  .ops-hero { padding: 22px 20px; }
  .ops-hero :deep(.g-page-header__title) { font-size: 26px; }
  .ops-hero__summary { gap: 8px 16px; }
}

@media (prefers-reduced-motion: reduce) {
  .dashboard-page *,
  .dashboard-page *::before,
  .dashboard-page *::after { animation: none !important; transition-duration: .01ms !important; }
}
</style>
