<template>
  <div class="home-page">
    <!-- 企业上下文 + 当前关键动作 -->
    <section class="hero-card">
      <div class="hero-tech-layer" aria-hidden="true">
        <div class="hero-grid" />
        <div class="hero-aurora hero-aurora--a" />
        <div class="hero-aurora hero-aurora--b" />
        <div class="hero-aurora hero-aurora--c" />
        <div class="hero-beam" />
        <div class="hero-beam hero-beam--2" />
        <div class="hero-wave-field">
          <span class="hero-wave hero-wave--a" />
          <span class="hero-wave hero-wave--b" />
          <span class="hero-wave hero-wave--c" />
          <span class="hero-wave hero-wave--d" />
        </div>
        <div class="hero-model-cloud">
          <span
            v-for="model in floatingModels"
            :key="model.code"
            class="hero-model"
            :style="model.style"
          >
            <span class="hero-model__glow" />
            <img :src="model.icon" alt="" draggable="false" />
          </span>
        </div>
      </div>

      <div class="hero-inner">
        <div class="hero-text">
          <div class="hero-eyebrow">
            <span class="hero-dot" />
            <span>{{ branding.displayName() }} · 企业工作台</span>
          </div>
          <h1 class="hero-title">
            <span class="hero-title-strong">{{ welcomeText }}</span>
            <span class="hero-title-sub">{{ tenantName }}</span>
          </h1>
          <p class="hero-subtitle">{{ heroSubtitleText }}</p>

          <div v-if="authStore.canManage" class="hero-actions">
            <button class="cta-primary" @click="$router.push('/articles/generate')">
              <EditOutlined />
              开始创作 AI 文章
              <span class="cta-arrow">→</span>
            </button>
            <button class="cta-ghost" @click="$router.push('/metric/new')">
              <LineChartOutlined />
              新建测效果
            </button>
          </div>
        </div>

        <div class="hero-side">
          <div class="hero-stat-ring">
            <svg viewBox="0 0 200 200" class="ring-svg">
              <defs>
                <linearGradient id="ringGrad" x1="0" y1="0" x2="1" y2="1">
                  <stop offset="0%" stop-color="#60a5fa" />
                  <stop offset="100%" stop-color="#1e40af" />
                </linearGradient>
              </defs>
              <circle cx="100" cy="100" r="78" fill="none" stroke="rgba(255,255,255,0.18)" stroke-width="10" />
              <circle
                cx="100" cy="100" r="78" fill="none"
                stroke="url(#ringGrad)" stroke-width="10" stroke-linecap="round"
                :stroke-dasharray="ringDasharray"
                :stroke-dashoffset="ringOffset"
                transform="rotate(-90 100 100)"
              />
            </svg>
            <div class="ring-inner">
              <div class="ring-label">综合分</div>
              <div class="ring-value">{{ animatedScore }}<small>/100</small></div>
              <div class="ring-hint">{{ scoreGradeLabel }}</div>
            </div>
          </div>

          <div class="hero-mini">
            <div class="mini-row">
              <span class="mini-dot mini-dot--pulse" />
              <span class="mini-label">套餐</span>
              <span class="mini-value">{{ planText }}</span>
            </div>
            <div class="mini-row">
              <span class="mini-dot" :style="{ background: expiryColor }" />
              <span class="mini-label">{{ daysLeftLabel }}</span>
              <span class="mini-value">{{ daysLeftValue }}</span>
            </div>
          </div>
        </div>
      </div>
    </section>

    <!-- 01—07 成长旅程:状态仅由真实租户能力与首页数据推导 -->
    <section class="pipeline-card g-fade-in">
      <div class="card-head">
        <div>
          <div class="section-kicker">GROWTH JOURNEY</div>
          <h2 class="card-title">01—07 GEO 成长旅程</h2>
          <div class="card-sub">从企业建档到内容增长与效果验证，按当前状态继续下一步</div>
        </div>
        <div class="card-head-tip">
          <span class="tip-dot" />
          {{ platformTipText }}
        </div>
      </div>
      <div class="pipeline g-stagger-in">
        <button
          v-for="(step, idx) in pipeline"
          :key="step.key"
          type="button"
          class="pipeline-step"
          :class="`pipeline-step--${step.status}`"
          :disabled="!step.target"
          @click="step.target && $router.push(step.target)"
          :style="{ '--accent': step.accent, '--accent-2': step.accent2 }"
        >
          <div class="pipeline-step__meta">
            <span class="pipeline-step__num">{{ String(idx + 1).padStart(2, '0') }}</span>
            <span class="pipeline-step__status">{{ step.statusLabel }}</span>
          </div>
          <div class="pipeline-step__icon"><component :is="step.icon" /></div>
          <div class="pipeline-step__title">{{ step.title }}</div>
          <div class="pipeline-step__desc">{{ step.desc }}</div>
          <div class="pipeline-step__arrow">→</div>
        </button>
      </div>
    </section>

    <!-- 真实经营指标 -->
    <div class="kpi-row g-stagger-in">
      <div class="kpi-card kpi-card--violet" role="button" tabindex="0" @click="$router.push('/knowledge')" @keydown.enter="$router.push('/knowledge')" @keydown.space.prevent="$router.push('/knowledge')">
        <div class="kpi-icon"><BookOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">知识库条目</div>
          <div class="kpi-value">{{ animatedKb }}</div>
          <div class="kpi-caption">{{ overview.knowledge_files || 0 }} 份文件已切片</div>
        </div>
        <div class="kpi-shine" />
      </div>
      <div class="kpi-card kpi-card--sky" role="button" tabindex="0" @click="$router.push('/articles')" @keydown.enter="$router.push('/articles')" @keydown.space.prevent="$router.push('/articles')">
        <div class="kpi-icon"><FileTextOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">文章累计</div>
          <div class="kpi-value">{{ animatedArticles }}</div>
          <div class="kpi-caption">近 7 天 {{ articles7dTotal }} 篇</div>
        </div>
        <div class="kpi-shine" />
      </div>
      <div class="kpi-card kpi-card--mint" role="button" tabindex="0" @click="$router.push('/media-orders')" @keydown.enter="$router.push('/media-orders')" @keydown.space.prevent="$router.push('/media-orders')">
        <div class="kpi-icon"><SendOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">已发布</div>
          <div class="kpi-value">{{ animatedPublished }}</div>
          <div class="kpi-caption">含自有平台 + 媒体广场</div>
        </div>
        <div class="kpi-shine" />
      </div>
      <div v-if="authStore.canManage" class="kpi-card kpi-card--amber" role="button" tabindex="0" @click="$router.push('/automation-templates')" @keydown.enter="$router.push('/automation-templates')" @keydown.space.prevent="$router.push('/automation-templates')">
        <div class="kpi-icon"><RobotOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">在线自动任务</div>
          <div class="kpi-value">{{ animatedAutomation }}</div>
          <div class="kpi-caption">共 {{ overview.automation_total || 0 }} 个模板</div>
        </div>
        <div class="kpi-shine" />
      </div>
      <div v-if="authStore.canManage" class="kpi-card kpi-card--rose" role="button" tabindex="0" @click="$router.push('/articles/batch')" @keydown.enter="$router.push('/articles/batch')" @keydown.space.prevent="$router.push('/articles/batch')">
        <div class="kpi-icon"><ThunderboltOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">批量任务</div>
          <div class="kpi-value">{{ animatedBatch }}</div>
          <div class="kpi-caption">{{ overview.batch_running ? '运行中' : '空闲中' }}</div>
        </div>
        <div class="kpi-shine" />
      </div>
      <div class="kpi-card kpi-card--ocean" role="button" tabindex="0" @click="$router.push('/metric-dashboard')" @keydown.enter="$router.push('/metric-dashboard')" @keydown.space.prevent="$router.push('/metric-dashboard')">
        <div class="kpi-icon"><LineChartOutlined /></div>
        <div class="kpi-meta">
          <div class="kpi-label">测效果任务</div>
          <div class="kpi-value">{{ animatedMetric }}</div>
          <div class="kpi-caption">已完成 {{ overview.metric_tasks_done || 0 }}</div>
        </div>
        <div class="kpi-shine" />
      </div>
    </div>

    <!-- ── 双栏:活动趋势 / 平台覆盖 ────────────────────────── -->
    <div class="bento-grid">
      <section class="bento bento--wide trend-card g-fade-in">
        <div class="card-head">
          <div>
            <h2 class="card-title">最近 7 天活跃度</h2>
            <div class="card-sub">每天 AI 生成的文章数</div>
          </div>
          <div class="trend-summary">
            <span class="trend-summary__num">{{ articles7dTotal }}</span>
            <span class="trend-summary__lbl">本周新增</span>
          </div>
        </div>
        <div class="trend-bars">
          <div
            v-for="(v, i) in articles7d"
            :key="i"
            class="trend-bar"
            :title="`${weekdayLabel(i)} · ${v} 篇`"
          >
            <div class="trend-bar__value">
              {{ Number(v) || 0 }}<span>篇</span>
            </div>
            <div class="trend-bar__col">
              <div
                class="trend-bar__fill"
                :style="{
                  height: barHeight(v),
                  animationDelay: `${i * 80 + 200}ms`,
                }"
              />
            </div>
            <div class="trend-bar__lbl">{{ weekdayLabel(i) }}</div>
          </div>
        </div>
      </section>

      <section class="bento platform-card g-fade-in">
        <div class="card-head">
          <h2 class="card-title">支持的 AI 平台</h2>
          <div class="card-sub">企业可绑定的 GEO 检索引擎</div>
        </div>
        <div v-if="platformsLoading && platforms.length === 0" class="platform-empty">
          加载中…
        </div>
        <div v-else-if="platforms.length === 0" class="platform-empty">
          暂未启用 AI 平台,请联系平台管理员
        </div>
        <div v-else class="platform-list">
          <div
            v-for="(p, idx) in platforms"
            :key="p.code"
            class="platform-row g-fade-in"
            :style="{ animationDelay: `${idx * 70 + 100}ms` }"
          >
            <div class="platform-dot" :style="{ background: p.color }" />
            <div class="platform-name">{{ p.name }}</div>
            <div class="platform-tag" :class="`platform-tag--${p.tagTone}`">{{ p.tag }}</div>
          </div>
        </div>
      </section>
    </div>

    <!-- ── 三栏 引导卡 ────────────────────────────────────── -->
    <div v-if="authStore.canManage" class="quick-grid g-stagger-in">
      <article class="quick-card" role="button" tabindex="0" @click="$router.push('/articles/batch')" @keydown.enter="$router.push('/articles/batch')" @keydown.space.prevent="$router.push('/articles/batch')">
        <div class="quick-card__bg quick-card__bg--mint" />
        <div class="quick-card__inner">
          <div class="quick-card__icon"><ThunderboltOutlined /></div>
          <h3>批量生成文章</h3>
          <p>多组关键词矩阵 × 多个提示词,后台异步跑,无需停留</p>
          <span class="quick-card__more">立即试试 →</span>
        </div>
      </article>
      <article class="quick-card" role="button" tabindex="0" @click="$router.push('/automation-templates')" @keydown.enter="$router.push('/automation-templates')" @keydown.space.prevent="$router.push('/automation-templates')">
        <div class="quick-card__bg quick-card__bg--violet" />
        <div class="quick-card__inner">
          <div class="quick-card__icon"><RobotOutlined /></div>
          <h3>自动任务模板</h3>
          <p>用 cron 串起"生成文章 + 多平台投放",平台审核通过即自动运行</p>
          <span class="quick-card__more">配置一个 →</span>
        </div>
      </article>
      <article class="quick-card" role="button" tabindex="0" @click="$router.push('/metric/new')" @keydown.enter="$router.push('/metric/new')" @keydown.space.prevent="$router.push('/metric/new')">
        <div class="quick-card__bg quick-card__bg--amber" />
        <div class="quick-card__inner">
          <div class="quick-card__icon"><LineChartOutlined /></div>
          <h3>测效果</h3>
          <p>{{ metricCardDesc }}</p>
          <span class="quick-card__more">跑一次 →</span>
        </div>
      </article>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  BookOutlined,
  FileTextOutlined,
  SendOutlined,
  RobotOutlined,
  ThunderboltOutlined,
  LineChartOutlined,
  IdcardOutlined,
  DatabaseOutlined,
  EditOutlined,
  GlobalOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import http from '@/api/client'
import { platformColor, platformIcon } from '@/utils/aiPlatform'

const authStore = useAuthStore()
const branding = useBrandingStore()

// 企业工作台 Hero 的装饰模型云：复用仓库内自托管的官方平台图标。
// 每次进入首页只生成一次轻微随机偏移，随后由 CSS 做低频、无交互的失重漂移。
const FLOATING_MODEL_BASES = [
  { code: 'deepseek', x: 56, y: 12, size: 58 },
  { code: 'doubao', x: 73, y: 8, size: 66 },
  { code: 'kimi', x: 88, y: 20, size: 54 },
  { code: 'qianwen', x: 64, y: 44, size: 60 },
  { code: 'yuanbao', x: 82, y: 46, size: 68 },
  { code: 'wenxin', x: 57, y: 76, size: 54 },
  { code: 'z_ai', x: 73, y: 76, size: 60 },
  { code: 'nano_ai', x: 91, y: 69, size: 56 },
] as const

function randomBetween(min: number, max: number): number {
  return min + Math.random() * (max - min)
}

const floatingModels = FLOATING_MODEL_BASES.map((model, index) => {
  const duration = randomBetween(12, 19)
  const rotation = randomBetween(4, 10) * (index % 2 === 0 ? 1 : -1)
  return {
    code: model.code,
    icon: platformIcon(model.code),
    style: {
      '--model-x': `${model.x + randomBetween(-2.5, 2.5)}%`,
      '--model-y': `${model.y + randomBetween(-3, 3)}%`,
      '--model-size': `${model.size + randomBetween(-4, 5)}px`,
      '--model-color': platformColor(model.code),
      '--model-duration': `${duration}s`,
      '--model-delay': `${-randomBetween(0, duration)}s`,
      '--model-dx-1': `${randomBetween(-24, 28)}px`,
      '--model-dy-1': `${randomBetween(-24, 18)}px`,
      '--model-dx-2': `${randomBetween(-30, 22)}px`,
      '--model-dy-2': `${randomBetween(-16, 30)}px`,
      '--model-rotate': `${rotation}deg`,
      '--model-rotate-back': `${rotation * -0.65}deg`,
    } as Record<string, string>,
  }
})

// ── 数据 ────────────────────────────────────────────────
interface HomeOverview {
  kb_chunks: number
  articles: number
  published: number
  knowledge_files: number
  automation_active: number
  automation_total: number
  batch_running: number
  metric_tasks: number
  metric_tasks_done: number
  // 所有已完成测效果任务按 question_count 加权的综合分
  overall_score: number
  articles_7d: number[]
}
const overview = reactive<HomeOverview>({
  kb_chunks: 0, articles: 0, published: 0,
  knowledge_files: 0,
  automation_active: 0, automation_total: 0,
  batch_running: 0,
  metric_tasks: 0, metric_tasks_done: 0,
  overall_score: 0,
  articles_7d: [0, 0, 0, 0, 0, 0, 0],
})

async function loadOverview() {
  try {
    const { data } = await http.get<HomeOverview>('/api/v1/portal/dashboard/home-overview', {
      headers: { 'X-Silent': '1' },
    })
    if (data) Object.assign(overview, data)
  } catch {
    // 接口失败时保留默认 0,不打扰用户
  }
}

// ── 数字 countUp 动画(轻量手写,无依赖) ─────────────────
function useCountUp(getter: () => number, duration = 900) {
  const out = ref(0)
  const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  if (reduceMotion) {
    watch(getter, (value) => { out.value = Math.max(0, Math.floor(value || 0)) }, { immediate: true })
    return out
  }
  let raf = 0
  let startVal = 0
  let endVal = 0
  let startTs = 0
  function tick(ts: number) {
    if (!startTs) startTs = ts
    const p = Math.min(1, (ts - startTs) / duration)
    const eased = 1 - Math.pow(1 - p, 3) // easeOutCubic
    out.value = Math.round(startVal + (endVal - startVal) * eased)
    if (p < 1) raf = requestAnimationFrame(tick)
  }
  watch(getter, (v) => {
    startVal = out.value
    endVal = Math.max(0, Math.floor(v || 0))
    startTs = 0
    cancelAnimationFrame(raf)
    raf = requestAnimationFrame(tick)
  }, { immediate: true })
  onBeforeUnmount(() => cancelAnimationFrame(raf))
  return out
}

const animatedKb         = useCountUp(() => overview.kb_chunks)
const animatedArticles   = useCountUp(() => overview.articles)
const animatedPublished  = useCountUp(() => overview.published)
const animatedAutomation = useCountUp(() => overview.automation_active)
const animatedBatch      = useCountUp(() => overview.batch_running)
const animatedMetric     = useCountUp(() => overview.metric_tasks)
const animatedScore      = useCountUp(() => overview.overall_score)

// ── 顶部问候 ─────────────────────────────────────────────
const welcomeText = computed(() => {
  const h = new Date().getHours()
  let greet = '你好'
  if (h < 6) greet = '凌晨好'
  else if (h < 12) greet = '早上好'
  else if (h < 14) greet = '中午好'
  else if (h < 18) greet = '下午好'
  else greet = '晚上好'
  const name = authStore.user?.display_name || authStore.user?.username || ''
  return `${greet}${name ? '，' + name : ''}`
})
const tenantName = computed(() => {
  const t = authStore.tenant
  if (!t) return `欢迎来到${branding.displayName()}`
  return t.display_name || t.name || '当前企业'
})

// ── 套餐 / 到期 ──────────────────────────────────────────
const daysLeftRaw = computed(() => authStore.tenant?.days_left ?? null)
const daysLeftValue = computed<number | string>(() => {
  const n = daysLeftRaw.value
  if (n === null || n === undefined) return '—'
  if (n < 0) return '∞'
  return n
})
const daysLeftLabel = computed(() => {
  const n = daysLeftRaw.value ?? -1
  if (n < 0) return '服务期'
  if (n === 0) return '已过期'
  return '剩余天数'
})
const planText = computed(() => authStore.tenant?.service_plan || 'trial')
const expiryColor = computed(() => {
  const n = daysLeftRaw.value
  if (n === null || n === undefined || n < 0) return '#fbbf24'
  if (n <= 7) return '#ef4444'
  if (n <= 30) return '#f59e0b'
  return '#10b981'
})

// ── 综合分环图 ───────────────────────────────────────────
const ringDasharray = computed(() => 2 * Math.PI * 78)
const ringOffset = computed(() => {
  const score = Math.max(0, Math.min(100, overview.overall_score || 0))
  return ringDasharray.value * (1 - score / 100)
})
const scoreGradeLabel = computed(() => {
  const s = overview.overall_score || 0
  if (s === 0) return '尚未跑过测效果'
  if (s >= 85) return '✦ 优秀'
  if (s >= 70) return '· 良好'
  if (s >= 50) return '· 一般'
  return '⚠ 需要提升'
})

// ── 文章 7 天趋势 ────────────────────────────────────────
const articles7d = computed(() => overview.articles_7d || [0, 0, 0, 0, 0, 0, 0])
const articles7dTotal = computed(() => articles7d.value.reduce((s, v) => s + (Number(v) || 0), 0))
const max7d = computed(() => Math.max(1, ...articles7d.value.map((v) => Number(v) || 0)))
function barHeight(v: number): string {
  const ratio = (Number(v) || 0) / max7d.value
  return `${Math.max(6, Math.round(ratio * 100))}%`
}
const WEEKDAYS = ['一', '二', '三', '四', '五', '六', '日']
function weekdayLabel(i: number): string {
  const today = (new Date()).getDay() // 0=Sun
  // articles_7d 是"6天前 → 今天"的顺序
  const offsetFromToday = 6 - i
  let d = today - offsetFromToday
  while (d < 0) d += 7
  const wIdx = d === 0 ? 6 : d - 1 // Sunday → 6, Monday → 0
  return WEEKDAYS[wIdx]
}

// ── 平台覆盖:从后端 /portal/metric/platforms 拉真实启用平台 + 本企业绑定/健康状态 ──
interface MetricPlatform {
  code: string
  name: string
  bound?: boolean
  health?: string // healthy / degraded / unbound / ...
  bindable_reason?: string
}
// 给图例选个稳定颜色:按 code 字符串哈希到 chart 调色板,避免新平台上线后颜色错乱
const PLATFORM_PALETTE = ['#3b82f6', '#0ea5e9', '#14b8a6', '#8b5cf6', '#f59e0b', '#f43f5e', '#10b981', '#6366f1']
function colorForCode(code: string): string {
  let h = 0
  for (let i = 0; i < code.length; i++) h = (h * 31 + code.charCodeAt(i)) >>> 0
  return PLATFORM_PALETTE[h % PLATFORM_PALETTE.length]
}
const platformsLoading = ref(false)
const platformsRaw = ref<MetricPlatform[]>([])
const platforms = computed(() => platformsRaw.value.map((p) => ({
  code: p.code,
  name: p.name || p.code,
  color: colorForCode(p.code),
  tag: p.bound && p.health === 'healthy'
    ? '已接入'
    : p.bound
      ? '需检查'
      : '待绑定',
  tagTone: p.bound && p.health === 'healthy'
    ? 'ok'
    : p.bound ? 'warn' : 'idle',
})))

async function loadPlatforms() {
  platformsLoading.value = true
  try {
    const { data } = await http.get<{ items: MetricPlatform[] }>('/api/v1/portal/metric/platforms', {
      headers: { 'X-Silent': '1' },
    })
    platformsRaw.value = data.items || []
  } catch {
    platformsRaw.value = []
  } finally {
    platformsLoading.value = false
  }
}

// 文案随真实平台数动态变化:数据未到位时给一个不带数字的兜底文案
const platformTipText = computed(() => {
  if (platformsLoading.value) return '正在加载 AI 平台清单'
  const n = platformsRaw.value.length
  return n > 0 ? `已对接 ${n} 个主流 AI 平台` : '暂未启用 AI 平台'
})

// Hero subtitle:有数据时秀真实数字,全 0 时换成更友好的引导文案
const heroSubtitleText = computed(() => {
  const br = overview.batch_running || 0
  const aa = overview.automation_active || 0
  if (br === 0 && aa === 0) {
    return '生成式 AI 引擎优化平台 · 配置自动任务、跑一次测效果,品牌就能被主流 AI 引擎检索到'
  }
  const parts: string[] = []
  if (br > 0) parts.push(`${br} 个批量任务在跑`)
  if (aa > 0) parts.push(`${aa} 个自动任务在线`)
  return `生成式 AI 引擎优化平台 · 当前 ${parts.join('、')}`
})
const metricCardDesc = computed(() => {
  const n = platformsRaw.value.length
  return n > 0
    ? `跨 ${n} 个主流 AI 引擎扫询问,看品牌曝光率、情感与竞品格局`
    : '跨主流 AI 引擎扫询问,看品牌曝光率、情感与竞品格局'
})

// ── 01—07 成长旅程 ───────────────────────────────────────
// 铺矩阵入口:开通自媒体发文的企业直达「自媒体账号管理」(配账号→一键发布);
// 未开通则落到「媒体广场」投放。(旧 /platform-accounts 路由已随体系A下线,曾是死链。)
const matrixTarget = computed(() => {
  if (authStore.readOnly) return authStore.tenant?.selfmedia_enabled === 1 ? '/selfmedia-accounts' : '/media-orders'
  return authStore.tenant?.selfmedia_enabled === 1 ? '/selfmedia-accounts' : '/media-square'
})
// title / desc 支持代理白标自定义(branding.navName/navDesc 按 section key 覆盖,缺失=内置默认)。
const pipeline = computed(() => [
  {
    key: 'archive', title: branding.navName('archive', '企业认证'), desc: branding.navDesc('archive', '完善企业信息、企业认证'),
    target: '/enterprise-cert',
    accent: '#60a5fa', accent2: '#1e40af',
    icon: IdcardOutlined,
    status: authStore.tenant?.cert_status === 'verified' ? 'done' : 'active',
    statusLabel: authStore.tenant?.cert_status === 'verified' ? '已完成' : '待完善',
  },
  {
    key: 'corpus', title: branding.navName('corpus', '创作准备'), desc: branding.navDesc('corpus', '上传知识库 + 维护提示词'),
    target: '/knowledge',
    accent: '#7dd3fc', accent2: '#0284c7',
    icon: DatabaseOutlined,
    status: overview.kb_chunks > 0 || overview.knowledge_files > 0 ? 'done' : 'active',
    statusLabel: overview.kb_chunks > 0 || overview.knowledge_files > 0 ? '已有语料' : '待添加',
  },
  {
    key: 'endorse', title: branding.navName('endorse', '文章创作'), desc: branding.navDesc('endorse', 'AI 流式生成 / 批量产文 / 一键发布'),
    target: authStore.readOnly ? '/articles' : '/articles/generate',
    accent: '#5eead4', accent2: '#0d9488',
    icon: EditOutlined,
    status: overview.articles > 0 ? 'done' : 'active',
    statusLabel: overview.articles > 0 ? '已有内容' : '待创作',
  },
  {
    key: 'matrix', title: branding.navName('matrix', '内容发布'), desc: branding.navDesc('matrix', '配账号 → 多平台投放'),
    target: matrixTarget.value,
    accent: '#fcd34d', accent2: '#b45309',
    icon: SendOutlined,
    status: overview.published > 0 ? 'done' : 'active',
    statusLabel: overview.published > 0 ? '已有发布' : '待发布',
  },
  {
    key: 'storefront', title: branding.navName('storefront', '官网与获客'), desc: branding.navDesc('storefront', '企业 AI 官网 + 文章集合'),
    target: authStore.tenant?.storefront_enabled === 1 ? '/sites' : undefined,
    accent: '#c4b5fd', accent2: '#6d28d9',
    icon: GlobalOutlined,
    status: authStore.tenant?.storefront_enabled === 1 ? 'ready' : 'locked',
    statusLabel: authStore.tenant?.storefront_enabled === 1 ? '已开通' : '未开通',
  },
  {
    key: 'metric', title: branding.navName('metric', '效果监测'), desc: branding.navDesc('metric', '效果看板 + AI 综合报告'),
    target: '/metric-dashboard',
    accent: '#94a3b8', accent2: '#475569',
    icon: LineChartOutlined,
    status: overview.metric_tasks_done > 0 ? 'done' : 'active',
    statusLabel: overview.metric_tasks_done > 0 ? '已有结果' : '待评测',
  },
  {
    key: 'short_video', title: branding.navName('short_video', '短视频制作'), desc: branding.navDesc('short_video', '用现有内容快速生成短视频'),
    target: authStore.canManage ? '/short-video' : undefined,
    accent: '#fb923c', accent2: '#c2410c',
    icon: VideoCameraOutlined,
    status: authStore.canManage ? 'ready' : 'locked',
    statusLabel: authStore.canManage ? '可使用' : '仅所有者',
  },
])

onMounted(() => {
  loadOverview()
  loadPlatforms()
})
</script>

<style scoped>
.home-page > * + * {
  margin-top: var(--g-space-5);
}

/* ─── Hero ─────────────────────────────────────────── */
.hero-card {
  position: relative;
  border-radius: 20px;
  overflow: hidden;
  background:
    radial-gradient(120% 80% at 0% 0%, #1e3a8a 0%, #0b1c4d 60%, #060f2c 100%);
  color: #fff;
  padding: 38px 40px 36px;
  isolation: isolate;
  box-shadow: 0 20px 50px -25px rgba(15, 23, 42, 0.55);
}
.hero-grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(rgba(255,255,255,0.08) 1px, transparent 1px),
    linear-gradient(90deg, rgba(255,255,255,0.08) 1px, transparent 1px);
  background-size: 28px 28px;
  mask-image: radial-gradient(100% 70% at 50% 30%, #000 30%, transparent 80%);
  -webkit-mask-image: radial-gradient(100% 70% at 50% 30%, #000 30%, transparent 80%);
  z-index: -1;
  opacity: 0.7;
  animation: grid-drift 28s linear infinite;
}
@keyframes grid-drift {
  0%   { background-position: 0 0, 0 0; }
  100% { background-position: 28px 28px, 28px 28px; }
}

.hero-aurora {
  position: absolute;
  width: 520px;
  height: 520px;
  border-radius: 50%;
  filter: blur(80px);
  opacity: 0.55;
  z-index: -1;
  animation: aurora-float 8s cubic-bezier(0.45, 0.05, 0.55, 0.95) infinite alternate;
  will-change: transform;
}
.hero-aurora--a { background: #60a5fa; top: -260px; left: -120px; }
.hero-aurora--b { background: #14b8a6; bottom: -240px; right: -80px; animation-duration: 10s; animation-delay: -3s; }
.hero-aurora--c { background: #8b5cf6; top: 30%; right: 20%; width: 280px; height: 280px; opacity: 0.45; animation-duration: 12s; animation-delay: -6s; }
@keyframes aurora-float {
  0%   { transform: translate3d(-40px, -20px, 0) scale(0.95); }
  50%  { transform: translate3d(30px, 20px, 0) scale(1.12); }
  100% { transform: translate3d(40px, 50px, 0) scale(1.05); }
}

/* 斜划流光:每隔一段时间从左下扫到右上,营造"AI 雷达扫描"的感觉 */
.hero-beam {
  position: absolute;
  top: -40%;
  left: -30%;
  width: 80%;
  height: 220%;
  background: linear-gradient(
    100deg,
    transparent 35%,
    rgba(120, 200, 255, 0.18) 48%,
    rgba(200, 230, 255, 0.32) 50%,
    rgba(120, 200, 255, 0.18) 52%,
    transparent 65%
  );
  filter: blur(2px);
  transform: translateX(-120%) rotate(8deg);
  pointer-events: none;
  z-index: -1;
  animation: beam-sweep 7s ease-in-out infinite;
}
.hero-beam--2 {
  animation-delay: 3.5s;
  opacity: 0.6;
  background: linear-gradient(
    100deg,
    transparent 35%,
    rgba(94, 234, 212, 0.16) 48%,
    rgba(165, 243, 252, 0.30) 50%,
    rgba(94, 234, 212, 0.16) 52%,
    transparent 65%
  );
}
@keyframes beam-sweep {
  0%   { transform: translateX(-120%) rotate(8deg); }
  60%  { transform: translateX(180%) rotate(8deg); }
  100% { transform: translateX(180%) rotate(8deg); }
}

/* 浮动光点:模拟数据节点;3 个不同尺寸 + 时长营造层次 */
.hero-orbit {
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: -1;
}
.hero-orbit__dot {
  position: absolute;
  border-radius: 50%;
  background: radial-gradient(circle at 30% 30%, #93c5fd, rgba(96,165,250,0.05) 70%);
  box-shadow: 0 0 16px rgba(147, 197, 253, 0.55);
  will-change: transform, opacity;
}
.hero-orbit__dot--a {
  width: 10px; height: 10px;
  top: 22%; left: 32%;
  animation: dot-bob 9s ease-in-out infinite;
}
.hero-orbit__dot--b {
  width: 6px; height: 6px;
  top: 65%; left: 18%;
  background: radial-gradient(circle at 30% 30%, #5eead4, rgba(94,234,212,0.05) 70%);
  box-shadow: 0 0 14px rgba(94, 234, 212, 0.55);
  animation: dot-bob 11s ease-in-out -3s infinite;
}
.hero-orbit__dot--c {
  width: 8px; height: 8px;
  top: 38%; right: 28%;
  background: radial-gradient(circle at 30% 30%, #c4b5fd, rgba(196,181,253,0.05) 70%);
  box-shadow: 0 0 14px rgba(196, 181, 253, 0.55);
  animation: dot-bob 13s ease-in-out -6s infinite;
}
@keyframes dot-bob {
  0%, 100% { transform: translate3d(0, 0, 0); opacity: 0.4; }
  25%      { transform: translate3d(20px, -16px, 0); opacity: 1; }
  50%      { transform: translate3d(40px, 10px, 0); opacity: 0.7; }
  75%      { transform: translate3d(10px, 28px, 0); opacity: 0.9; }
}

/* 用户系统开启"减少动效"时禁用主要动效,避免眩晕 */
@media (prefers-reduced-motion: reduce) {
  .hero-aurora,
  .hero-grid,
  .hero-beam,
  .hero-orbit__dot {
    animation: none !important;
  }
}

.hero-inner {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 32px;
  align-items: center;
}
@media (max-width: 880px) {
  .hero-inner { grid-template-columns: 1fr; }
}

.hero-text {
  min-width: 0;
}
.hero-eyebrow {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 12px;
  border-radius: 999px;
  background: rgba(255,255,255,0.1);
  border: 1px solid rgba(255,255,255,0.2);
  font-size: 12px;
  color: #cbd5e1;
  letter-spacing: 0.4px;
  backdrop-filter: blur(8px);
}
.hero-dot {
  width: 6px; height: 6px; border-radius: 50%;
  background: #5eead4;
  box-shadow: 0 0 0 3px rgba(94, 234, 212, 0.25);
  animation: hero-dot-pulse 1.8s ease-in-out infinite;
}
@keyframes hero-dot-pulse {
  0%, 100% { box-shadow: 0 0 0 3px rgba(94, 234, 212, 0.25); }
  50%      { box-shadow: 0 0 0 8px rgba(94, 234, 212, 0); }
}
.hero-title {
  margin: 14px 0 8px;
  font-size: 36px;
  line-height: 1.15;
  font-weight: 700;
  letter-spacing: -0.02em;
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 12px;
}
.hero-title-strong {
  background: linear-gradient(120deg, #fff 0%, #cbd5e1 60%, #93c5fd 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
.hero-title-sub {
  font-size: 18px;
  color: #93c5fd;
  font-weight: 500;
}
.hero-subtitle {
  margin: 0 0 22px;
  font-size: 14px;
  color: #cbd5e1;
  line-height: 1.7;
}
.hero-subtitle strong {
  color: #fde68a;
  font-weight: 700;
}

.hero-actions {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
}
.cta-primary,
.cta-ghost {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 11px 22px;
  border-radius: 999px;
  font-size: 14px;
  font-weight: 600;
  cursor: pointer;
  transition: transform .22s ease, box-shadow .22s ease, background .22s ease;
  border: none;
  font-family: inherit;
}
.cta-primary {
  background: linear-gradient(120deg, #5eead4, #38bdf8 50%, #818cf8);
  color: #0b1c4d;
  box-shadow: 0 10px 28px -10px rgba(94, 234, 212, 0.7);
}
.cta-primary:hover { transform: translateY(-2px); box-shadow: 0 14px 32px -8px rgba(94, 234, 212, 0.85); }
.cta-primary .cta-arrow { transition: transform .22s ease; }
.cta-primary:hover .cta-arrow { transform: translateX(4px); }

.cta-ghost {
  background: rgba(255,255,255,0.08);
  border: 1px solid rgba(255,255,255,0.2);
  color: #f1f5f9;
}
.cta-ghost:hover { background: rgba(255,255,255,0.16); transform: translateY(-2px); }

.hero-side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 16px;
}
.hero-stat-ring {
  position: relative;
  width: 180px;
  height: 180px;
}
.ring-svg {
  width: 100%;
  height: 100%;
  filter: drop-shadow(0 8px 20px rgba(96, 165, 250, 0.35));
}
.ring-svg circle:last-child {
  transition: stroke-dashoffset 1.4s cubic-bezier(0.22, 1, 0.36, 1);
}
.ring-inner {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
}
.ring-label { font-size: 11px; color: #94a3b8; letter-spacing: 0.4px; }
.ring-value {
  font-size: 38px;
  font-weight: 800;
  background: linear-gradient(120deg, #fff 0%, #93c5fd 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  line-height: 1.05;
  font-variant-numeric: tabular-nums;
}
.ring-value small {
  font-size: 14px;
  color: #94a3b8;
  font-weight: 500;
  margin-left: 2px;
}
.ring-hint { font-size: 12px; color: #5eead4; margin-top: 4px; }

.hero-mini {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
  color: #e2e8f0;
}
.mini-row {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.mini-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #fbbf24;
}
.mini-dot--pulse {
  background: #34d399;
  animation: hero-dot-pulse 2.4s ease-in-out infinite;
}
.mini-label { color: #94a3b8; }
.mini-value { font-weight: 600; color: #fff; }

/* ─── KPI ─────────────────────────────────────────── */
.kpi-row {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 14px;
}
@media (max-width: 1280px) { .kpi-row { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@media (max-width: 720px)  { .kpi-row { grid-template-columns: repeat(2, minmax(0, 1fr)); } }

.kpi-card {
  position: relative;
  overflow: hidden;
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 16px;
  border-radius: 14px;
  background: #fff;
  border: 1px solid var(--g-border-light);
  cursor: pointer;
  transition: transform .25s ease, box-shadow .25s ease, border-color .25s ease;
}
.kpi-card::before {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--accent-grad);
  opacity: 0.08;
  z-index: 0;
}
.kpi-card:hover {
  transform: translateY(-3px);
  box-shadow: 0 18px 40px -22px var(--accent-shadow);
  border-color: var(--accent-border);
}
.kpi-card:hover .kpi-shine {
  transform: translateX(120%);
}
.kpi-icon {
  position: relative;
  z-index: 1;
  width: 40px; height: 40px;
  border-radius: 10px;
  display: flex; align-items: center; justify-content: center;
  background: var(--accent-bg);
  color: var(--accent-fg);
  font-size: 19px;
  flex-shrink: 0;
}
.kpi-meta {
  position: relative;
  z-index: 1;
  flex: 1;
  min-width: 0;
}
.kpi-label { font-size: 12px; color: var(--g-text-3); font-weight: 500; letter-spacing: 0.2px; }
.kpi-value {
  font-size: 28px;
  font-weight: 800;
  color: var(--g-text-1);
  line-height: 1.1;
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
  margin-top: 2px;
}
.kpi-caption { font-size: 11px; color: var(--g-text-4); margin-top: 4px; }

.kpi-shine {
  position: absolute;
  top: 0;
  left: -40%;
  bottom: 0;
  width: 60%;
  background: linear-gradient(90deg, transparent, rgba(255,255,255,0.5), transparent);
  transform: translateX(-120%);
  transition: transform 1.1s ease;
  pointer-events: none;
  z-index: 2;
}

.kpi-card--violet { --accent-bg: #eef2ff; --accent-fg: #4f46e5; --accent-grad: linear-gradient(135deg,#a5b4fc,#4f46e5); --accent-border: #c7d2fe; --accent-shadow: rgba(79,70,229,0.45); }
.kpi-card--sky    { --accent-bg: #dbeafe; --accent-fg: #1d4ed8; --accent-grad: linear-gradient(135deg,#93c5fd,#1d4ed8); --accent-border: #bfdbfe; --accent-shadow: rgba(29,78,216,0.45); }
.kpi-card--mint   { --accent-bg: #ccfbf1; --accent-fg: #0d9488; --accent-grad: linear-gradient(135deg,#5eead4,#0d9488); --accent-border: #99f6e4; --accent-shadow: rgba(13,148,136,0.45); }
.kpi-card--amber  { --accent-bg: #fef3c7; --accent-fg: #b45309; --accent-grad: linear-gradient(135deg,#fcd34d,#b45309); --accent-border: #fde68a; --accent-shadow: rgba(180,83,9,0.45); }
.kpi-card--rose   { --accent-bg: #ffe4e6; --accent-fg: #be123c; --accent-grad: linear-gradient(135deg,#fda4af,#be123c); --accent-border: #fecdd3; --accent-shadow: rgba(190,18,60,0.45); }
.kpi-card--ocean  { --accent-bg: #cffafe; --accent-fg: #0e7490; --accent-grad: linear-gradient(135deg,#67e8f9,#0e7490); --accent-border: #a5f3fc; --accent-shadow: rgba(14,116,144,0.45); }

/* ─── pipeline ─────────────────────────────────────── */
.pipeline-card,
.bento,
.trend-card,
.platform-card {
  background: #fff;
  border-radius: 16px;
  border: 1px solid var(--g-border-light);
  padding: 22px 24px;
  box-shadow: 0 6px 18px -14px rgba(15, 23, 42, 0.25);
}
.card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 18px;
}
.card-title { margin: 0; font-size: 17px; font-weight: 700; color: var(--g-text-1); letter-spacing: -0.01em; }
.card-sub { font-size: 12px; color: var(--g-text-3); margin-top: 2px; }
.card-head-tip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--g-text-3);
  padding: 4px 10px;
  border-radius: 999px;
  background: var(--g-bg-subtle);
  border: 1px solid var(--g-border-light);
}
.tip-dot {
  width: 6px; height: 6px; border-radius: 50%;
  background: #10b981;
  box-shadow: 0 0 0 3px rgba(16,185,129,0.18);
  animation: hero-dot-pulse 2s ease-in-out infinite;
}

.pipeline {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 14px;
}
@media (max-width: 1200px) { .pipeline { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@media (max-width: 720px)  { .pipeline { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
.pipeline-step {
  position: relative;
  padding: 18px 14px 16px;
  border-radius: 14px;
  background: linear-gradient(180deg, var(--g-bg-card), #f8fbff);
  border: 1px solid var(--g-border-light);
  cursor: pointer;
  overflow: hidden;
  transition: transform .25s ease, border-color .25s ease, box-shadow .25s ease;
}
.pipeline-step::before {
  content: '';
  position: absolute;
  top: 0; left: 0; right: 0;
  height: 3px;
  background: linear-gradient(90deg, var(--accent), var(--accent-2));
  border-radius: 14px 14px 0 0;
  opacity: 0.9;
}
.pipeline-step:hover {
  transform: translateY(-4px);
  border-color: var(--accent);
  box-shadow: 0 14px 30px -18px var(--accent-2);
}
.pipeline-step__icon {
  width: 34px; height: 34px;
  border-radius: 10px;
  background: linear-gradient(135deg, var(--accent), var(--accent-2));
  color: #fff;
  display: flex; align-items: center; justify-content: center;
  font-size: 18px;
  margin-bottom: 10px;
  box-shadow: 0 8px 18px -8px var(--accent-2);
}
.pipeline-step__num {
  position: absolute;
  top: 14px;
  right: 16px;
  font-size: 24px;
  font-weight: 800;
  color: var(--accent-2);
  opacity: 0.18;
  letter-spacing: -0.04em;
}
/* 标题/描述支持代理自定义(名称≤40、描述≤120 字),这里夹紧行数,保证各步骤卡片高度一致不破网格。 */
.pipeline-step__title { font-size: 15px; font-weight: 700; color: var(--g-text-1); margin-bottom: 4px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pipeline-step__desc {
  font-size: 12px; color: var(--g-text-3); line-height: 1.55;
  display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden;
}
.pipeline-step__arrow {
  position: absolute;
  bottom: 12px;
  right: 14px;
  font-size: 16px;
  font-weight: 700;
  color: var(--accent-2);
  opacity: 0;
  transition: opacity .25s ease, transform .25s ease;
}
.pipeline-step:hover .pipeline-step__arrow {
  opacity: 0.85;
  transform: translateX(3px);
}
.pipeline-step__connector {
  display: none; /* 简化:不画连接线,只用色块呼应 */
}

/* ─── bento ─────────────────────────────────────────── */
.bento-grid {
  display: grid;
  grid-template-columns: 2fr 1fr;
  gap: 16px;
}
@media (max-width: 980px) { .bento-grid { grid-template-columns: 1fr; } }

.trend-summary {
  text-align: right;
  line-height: 1.1;
}
.trend-summary__num {
  font-size: 28px;
  font-weight: 800;
  color: var(--g-primary);
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
}
.trend-summary__lbl {
  display: block;
  font-size: 11px;
  color: var(--g-text-4);
  margin-top: 2px;
}

.trend-bars {
  display: grid;
  grid-template-columns: repeat(7, 1fr);
  gap: 10px;
  align-items: end;
  height: 168px;
}
.trend-bar {
  display: flex;
  flex-direction: column;
  align-items: center;
  height: 100%;
  gap: 6px;
}
.trend-bar__value {
  min-height: 20px;
  color: var(--g-text-2);
  font-size: 12px;
  font-weight: 700;
  line-height: 20px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.trend-bar__value span {
  margin-left: 2px;
  color: var(--g-text-4);
  font-size: 10px;
  font-weight: 500;
}
.trend-bar__col {
  flex: 1;
  width: 100%;
  display: flex;
  align-items: flex-end;
  background: linear-gradient(180deg, rgba(96,165,250,0.06), rgba(96,165,250,0.02));
  border-radius: 8px;
  overflow: hidden;
}
.trend-bar__fill {
  width: 100%;
  height: 0;
  background: linear-gradient(180deg, #60a5fa, #1e40af);
  border-radius: 8px 8px 0 0;
  animation: bar-grow 0.9s cubic-bezier(0.22, 1, 0.36, 1) both;
  box-shadow: 0 -4px 12px -4px rgba(30, 64, 175, 0.4);
}
@keyframes bar-grow {
  from { height: 0; }
}
.trend-bar__lbl {
  font-size: 11px;
  color: var(--g-text-4);
  font-weight: 500;
}

.platform-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.platform-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 10px;
  background: var(--g-bg-subtle);
  transition: transform .2s ease, background .2s ease;
}
.platform-row:hover {
  transform: translateX(4px);
  background: var(--g-bg-hover);
}
.platform-dot {
  width: 10px; height: 10px;
  border-radius: 50%;
  box-shadow: 0 0 0 3px rgba(15, 23, 42, 0.04);
}
.platform-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--g-text-1);
  flex: 1;
}
.platform-tag {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  font-weight: 600;
}
.platform-tag--ok   { color: #047857; background: #d1fae5; }
.platform-tag--warn { color: #b45309; background: #fef3c7; }
.platform-tag--idle { color: var(--g-text-3); background: var(--g-bg-subtle); }

.platform-empty {
  font-size: 12px;
  color: var(--g-text-4);
  padding: 18px 12px;
  text-align: center;
  background: var(--g-bg-subtle);
  border-radius: 10px;
}

/* ─── quick cards ─────────────────────────────────────── */
.quick-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
}
@media (max-width: 920px) { .quick-grid { grid-template-columns: 1fr; } }

.quick-card {
  position: relative;
  border-radius: 16px;
  overflow: hidden;
  cursor: pointer;
  background: #fff;
  border: 1px solid var(--g-border-light);
  transition: transform .26s ease, box-shadow .26s ease;
  isolation: isolate;
  min-height: 160px;
}
.quick-card:hover {
  transform: translateY(-4px);
  box-shadow: 0 20px 36px -22px rgba(15, 23, 42, 0.35);
}
.quick-card__bg {
  position: absolute;
  inset: -40%;
  z-index: -1;
  opacity: 0.45;
  filter: blur(60px);
  transition: opacity .3s ease, transform .3s ease;
}
.quick-card:hover .quick-card__bg {
  opacity: 0.7;
  transform: scale(1.05);
}
.quick-card__bg--mint   { background: radial-gradient(circle at 30% 30%, #5eead4, transparent 60%), radial-gradient(circle at 70% 70%, #38bdf8, transparent 60%); }
.quick-card__bg--violet { background: radial-gradient(circle at 30% 30%, #a78bfa, transparent 60%), radial-gradient(circle at 70% 70%, #6366f1, transparent 60%); }
.quick-card__bg--amber  { background: radial-gradient(circle at 30% 30%, #fcd34d, transparent 60%), radial-gradient(circle at 70% 70%, #f59e0b, transparent 60%); }

.quick-card__inner {
  position: relative;
  padding: 22px 22px 20px;
  background: linear-gradient(180deg, rgba(255,255,255,0.85), rgba(255,255,255,0.92));
  backdrop-filter: blur(8px);
  height: 100%;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.quick-card__icon {
  width: 38px; height: 38px;
  border-radius: 10px;
  display: flex; align-items: center; justify-content: center;
  font-size: 20px;
  background: linear-gradient(135deg, rgba(255,255,255,0.6), rgba(255,255,255,0.85));
  border: 1px solid rgba(255,255,255,0.8);
  color: var(--g-primary-active);
  box-shadow: 0 8px 20px -10px rgba(15, 23, 42, 0.18);
}
.quick-card h3 {
  margin: 4px 0 0;
  font-size: 16px;
  font-weight: 700;
  color: var(--g-text-1);
}
.quick-card p {
  margin: 0;
  font-size: 12.5px;
  color: var(--g-text-3);
  line-height: 1.6;
  flex: 1;
}
.quick-card__more {
  font-size: 12px;
  font-weight: 600;
  color: var(--g-primary);
  letter-spacing: 0.3px;
  margin-top: 4px;
}

/* ─── 方案 C 生产覆盖:温和层级 + 旅程优先 ─────────────── */
.hero-card {
  color: var(--g-tone-text);
  background: var(--g-tone-card);
  background:
    radial-gradient(circle at 88% 8%, color-mix(in srgb, var(--g-primary) 9%, transparent), transparent 34%),
    var(--g-tone-card);
  border: 1px solid var(--g-tone-border);
  border-radius: 24px;
  box-shadow: var(--g-shadow-md);
}
.hero-eyebrow {
  color: var(--g-tone-muted);
  background: var(--g-tone-surface);
  border-color: var(--g-tone-border);
  backdrop-filter: none;
}
.hero-dot { background: var(--g-primary); box-shadow: 0 0 0 3px var(--g-primary-bg); }
.hero-title { color: var(--g-tone-heading); font-family: Georgia, 'Songti SC', 'STSong', serif; }
.hero-title-strong {
  color: var(--g-tone-heading);
  background: none;
  -webkit-text-fill-color: currentColor;
}
.hero-title-sub,
.hero-subtitle { color: var(--g-tone-muted); }
.cta-primary { box-shadow: 0 10px 24px -14px var(--g-primary); }
.cta-ghost {
  color: var(--g-tone-text);
  background: var(--g-tone-surface);
  border-color: var(--g-tone-border);
}
.cta-ghost:hover { color: var(--g-primary); background: var(--g-tone-card); border-color: var(--g-primary-border); }
.hero-side {
  background: var(--g-tone-surface);
  background: color-mix(in srgb, var(--g-tone-surface) 78%, transparent);
  border: 1px solid var(--g-tone-border);
}
.ring-svg circle:first-of-type { stroke: var(--g-tone-border); }
.ring-label,
.ring-hint,
.mini-label { color: var(--g-tone-muted); }
.ring-value,
.mini-value { color: var(--g-tone-heading); }
.hero-mini { border-color: var(--g-tone-border); }

.section-kicker {
  margin-bottom: 5px;
  color: var(--g-primary);
  font: 700 10px/1 var(--g-font-mono);
  letter-spacing: .14em;
}
.pipeline-card,
.bento,
.trend-card,
.platform-card,
.quick-card,
.kpi-card {
  background: var(--g-tone-card);
  border-color: var(--g-tone-border);
}
.card-title,
.kpi-value,
.quick-card h3 { color: var(--g-tone-heading); }
.card-sub,
.kpi-label,
.kpi-caption,
.quick-card p { color: var(--g-tone-muted); }
.card-head-tip { background: var(--g-tone-surface); border-color: var(--g-tone-border); }

.pipeline { grid-template-columns: repeat(7, minmax(0, 1fr)); }
.pipeline-step {
  min-width: 0;
  min-height: 184px;
  padding: 16px 14px 18px;
  color: inherit;
  text-align: left;
  font: inherit;
  background: var(--g-tone-card);
  border-color: var(--g-tone-border);
}
.pipeline-step__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  margin-bottom: 14px;
}
.pipeline-step__num {
  position: static;
  color: var(--g-tone-muted);
  opacity: 1;
  font: 700 12px/1 var(--g-font-mono);
  letter-spacing: .08em;
}
.pipeline-step__status {
  max-width: 76px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 3px 7px;
  border-radius: var(--g-radius-pill);
  color: var(--g-tone-muted);
  background: var(--g-tone-surface);
  font-size: 10px;
}
.pipeline-step--done .pipeline-step__status { color: var(--g-success); background: var(--g-success-bg); }
.pipeline-step--active .pipeline-step__status { color: var(--g-primary); background: var(--g-primary-bg-2); }
.pipeline-step--locked { cursor: not-allowed; opacity: .66; }
.pipeline-step--locked::before { background: var(--g-tone-border); }
.pipeline-step:focus-visible { outline: 3px solid var(--g-primary-border); outline-offset: 2px; }
.kpi-card:focus-visible,
.quick-card:focus-visible { outline: 3px solid var(--g-primary-border); outline-offset: 2px; }
.pipeline-step:disabled:hover { transform: none; border-color: var(--g-tone-border); box-shadow: none; }
.pipeline-step__title { color: var(--g-tone-heading); }
.pipeline-step__desc { color: var(--g-tone-muted); }

.quick-card__inner {
  background: var(--g-tone-card);
  background: color-mix(in srgb, var(--g-tone-card) 88%, transparent);
}

/* ─── 企业工作台 Hero：流动波纹 + 失重模型云（仅此模块） ─── */
.hero-card {
  color: #f8fbff;
  background:
    radial-gradient(circle at 82% 28%, color-mix(in srgb, var(--g-primary) 38%, transparent), transparent 30%),
    radial-gradient(circle at 62% 110%, rgba(22, 211, 189, .22), transparent 42%),
    linear-gradient(112deg, #06122f 0%, #0a2050 54%, #073850 100%);
  border-color: color-mix(in srgb, var(--g-primary) 48%, rgba(148, 197, 255, .34));
  box-shadow:
    0 24px 60px -30px rgba(2, 12, 35, .88),
    inset 0 1px 0 rgba(255, 255, 255, .12);
}
.hero-tech-layer {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  pointer-events: none;
}
.hero-tech-layer::after {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(90deg, rgba(4, 14, 40, .64) 0%, rgba(4, 14, 40, .22) 47%, transparent 76%);
}
.hero-tech-layer .hero-grid,
.hero-tech-layer .hero-aurora,
.hero-tech-layer .hero-beam {
  z-index: auto;
}
.hero-inner {
  position: relative;
  z-index: 2;
}
.hero-eyebrow {
  color: #c7d7f0;
  background: rgba(10, 30, 72, .48);
  border-color: rgba(162, 204, 255, .24);
  backdrop-filter: blur(12px);
}
.hero-dot {
  background: #5eead4;
  box-shadow: 0 0 0 3px rgba(94, 234, 212, .22), 0 0 20px rgba(94, 234, 212, .72);
}
.hero-title,
.hero-title-strong {
  color: #f8fbff;
  -webkit-text-fill-color: currentColor;
  text-shadow: 0 8px 30px rgba(2, 10, 30, .34);
}
.hero-title-sub { color: #8fd8ff; }
.hero-subtitle { color: #c3d3ea; }
.cta-ghost {
  color: #f1f7ff;
  background: rgba(255, 255, 255, .08);
  border-color: rgba(197, 221, 255, .24);
  backdrop-filter: blur(10px);
}
.cta-ghost:hover {
  color: #fff;
  background: rgba(255, 255, 255, .16);
  border-color: rgba(197, 221, 255, .42);
}
.hero-side {
  position: relative;
  z-index: 3;
  padding: 16px;
  border-radius: 22px;
  background: rgba(7, 24, 59, .46);
  border-color: rgba(164, 207, 255, .20);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, .08), 0 18px 42px -28px rgba(0, 0, 0, .8);
  backdrop-filter: blur(14px);
}
.ring-svg circle:first-of-type { stroke: rgba(177, 208, 246, .18); }
.ring-label,
.mini-label { color: #9fb3d0; }
.ring-hint { color: #5eead4; }
.ring-value,
.mini-value { color: #f8fbff; }
.hero-mini { border-color: rgba(177, 208, 246, .18); }

.hero-wave-field {
  position: absolute;
  width: min(720px, 68vw);
  aspect-ratio: 1;
  right: -14%;
  top: 50%;
  transform: translateY(-50%) rotate(-10deg);
  opacity: .92;
  filter: drop-shadow(0 0 22px color-mix(in srgb, var(--g-primary) 42%, transparent));
}
.hero-wave {
  position: absolute;
  left: 50%;
  top: 50%;
  width: 23%;
  aspect-ratio: 1;
  border-radius: 50%;
  border: 1px solid color-mix(in srgb, var(--g-primary) 58%, rgba(143, 216, 255, .2));
  box-shadow:
    inset 0 0 26px color-mix(in srgb, var(--g-primary) 18%, transparent),
    0 0 18px color-mix(in srgb, var(--g-primary) 16%, transparent);
  transform: translate(-50%, -50%) scale(.25);
  opacity: 0;
  animation: hero-wave-pulse 12s cubic-bezier(.2, .58, .32, 1) infinite;
  will-change: transform, opacity;
}
.hero-wave--b { animation-delay: -3s; }
.hero-wave--c { animation-delay: -6s; }
.hero-wave--d { animation-delay: -9s; }
@keyframes hero-wave-pulse {
  0% { transform: translate(-50%, -50%) scale(.25); opacity: 0; }
  12% { opacity: .72; }
  72% { opacity: .22; }
  100% { transform: translate(-50%, -50%) scale(4.4); opacity: 0; }
}

.hero-model-cloud {
  position: absolute;
  inset: 0;
  z-index: 2;
  opacity: .94;
  mask-image: linear-gradient(90deg, transparent 22%, rgba(0, 0, 0, .35) 43%, #000 58%);
  -webkit-mask-image: linear-gradient(90deg, transparent 22%, rgba(0, 0, 0, .35) 43%, #000 58%);
}
.hero-model {
  position: absolute;
  left: var(--model-x);
  top: var(--model-y);
  width: var(--model-size);
  height: var(--model-size);
  display: grid;
  place-items: center;
  border-radius: 17px;
  border: 1px solid color-mix(in srgb, var(--model-color) 66%, rgba(255, 255, 255, .48));
  background:
    radial-gradient(circle at 30% 20%, rgba(255, 255, 255, .24), transparent 42%),
    color-mix(in srgb, var(--model-color) 58%, rgba(8, 26, 63, .84));
  box-shadow:
    0 16px 38px -18px color-mix(in srgb, var(--model-color) 88%, transparent),
    inset 0 1px 0 rgba(255, 255, 255, .24);
  backdrop-filter: blur(10px);
  animation: hero-model-weightless var(--model-duration) ease-in-out var(--model-delay) infinite;
  will-change: transform;
}
.hero-model::after {
  content: '';
  position: absolute;
  width: 44%;
  height: 1px;
  right: -38%;
  top: 50%;
  background: linear-gradient(90deg, color-mix(in srgb, var(--model-color) 62%, transparent), transparent);
  opacity: .52;
}
.hero-model__glow {
  position: absolute;
  inset: -9px;
  border-radius: 22px;
  border: 1px solid color-mix(in srgb, var(--model-color) 24%, transparent);
  opacity: .58;
  animation: hero-model-glow 4.8s ease-in-out infinite;
}
.hero-model img {
  position: relative;
  z-index: 1;
  width: 62%;
  height: 62%;
  object-fit: contain;
  user-select: none;
  filter: drop-shadow(0 5px 9px rgba(1, 8, 24, .34));
}
@keyframes hero-model-weightless {
  0%, 100% { transform: translate3d(0, 0, 0) rotate(0deg) scale(1); }
  32% { transform: translate3d(var(--model-dx-1), var(--model-dy-1), 0) rotate(var(--model-rotate)) scale(1.04); }
  67% { transform: translate3d(var(--model-dx-2), var(--model-dy-2), 0) rotate(var(--model-rotate-back)) scale(.97); }
}
@keyframes hero-model-glow {
  0%, 100% { transform: scale(.92); opacity: .24; }
  50% { transform: scale(1.08); opacity: .72; }
}

@media (max-width: 880px) {
  .hero-model-cloud {
    opacity: .46;
    mask-image: linear-gradient(180deg, #000 0%, rgba(0, 0, 0, .4) 62%, transparent 88%);
    -webkit-mask-image: linear-gradient(180deg, #000 0%, rgba(0, 0, 0, .4) 62%, transparent 88%);
  }
  .hero-model:nth-child(n + 6) { display: none; }
  .hero-wave-field { width: 680px; right: -72%; top: 25%; opacity: .62; }
  .hero-side { align-items: center; }
}
@media (max-width: 520px) {
  .hero-model { --model-size: 46px !important; opacity: .72; }
  .hero-model:nth-child(n + 5) { display: none; }
  .hero-tech-layer::after { background: linear-gradient(180deg, rgba(4, 14, 40, .18), rgba(4, 14, 40, .52)); }
}

@media (max-width: 1380px) {
  .pipeline { grid-template-columns: repeat(4, minmax(0, 1fr)); }
}
@media (max-width: 720px) {
  .hero-card { padding: 26px 20px; }
  .hero-title { font-size: 30px; }
  .pipeline { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .pipeline-step { min-height: 170px; }
  .card-head { align-items: flex-start; flex-direction: column; }
}
@media (max-width: 420px) {
  .pipeline { grid-template-columns: 1fr; }
}
@media (prefers-reduced-motion: reduce) {
  .home-page *,
  .home-page *::before,
  .home-page *::after {
    animation: none !important;
    transition-duration: .01ms !important;
  }
}
</style>
