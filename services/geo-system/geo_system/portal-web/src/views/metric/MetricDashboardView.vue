<!--
  MetricDashboardView 效果看板首页(登录态,真实数据)。

  v4 亮面科技风(与公开大屏 AIReportView「两皮一骨」对齐):
    · 白标渐变从门户主色 --g-primary 派生(色相旋转,非 hex 安全回退);
    · ECharts 全套图表(按需树摇):综合分 gauge / 平台曝光 bar / 占比环 / 情感环 / 多平台趋势线;
    · KPI 浅底品牌色线性图标 + CountUp 数字递增;空面板自动隐藏;尊重 reduce-motion。
  数据全部走真实 API:看板聚合走 /dashboard/summary + /platform-trend,搜索报告独立走
  /dashboard/search-report,最近任务仍走 /tasks。不暴露模型/token。
-->
<template>
  <div class="page-wrap metric-v4" :style="rootStyle">
    <PageHeader
      eyebrow="06 效果监测"
      title="效果总览"
      subtitle="实时查看品牌在主流 AI 平台的曝光与口碑趋势"
    >
      <template v-if="authStore.canManage" #actions>
        <a-space>
          <a-button @click="$router.push('/metric/automation')">
            <template #icon><ClockCircleOutlined /></template>
            自动监测
          </a-button>
          <a-button :loading="aiReportLoading" @click="openAIReportModal">
            <template #icon><FileTextOutlined /></template>
            AI 总报告
          </a-button>
          <a-button type="primary" @click="$router.push('/metric/new')">
            <template #icon><PlusOutlined /></template>
            新建监测
          </a-button>
        </a-space>
      </template>
    </PageHeader>

    <a-result
      v-if="metricDisabled"
      status="info"
      title="「AI 测评」功能未开通"
      sub-title="请联系平台运营开通后再使用 AI 测评功能。"
    />

    <a-result
      v-else-if="certBlocked"
      status="warning"
      title="完成企业认证后才能使用 AI 测评"
      sub-title="AI 测评会调度服务器实跑各 AI 平台,需企业认证通过后开放。请先完成企业认证。"
    >
      <template #extra>
        <a-button type="primary" @click="goCert">去企业认证</a-button>
      </template>
    </a-result>

    <template v-else>
      <!-- ── KPI ── -->
      <div class="grid kpi-grid">
        <div v-for="k in kpis" :key="k.label" class="card kpi">
          <div class="kpi-h">
            <span class="kpi-ic" :style="{ background: k.color + '18', color: k.color }" v-html="ic(k.ic)"></span>
            <div>
              <div class="kpi-v num"><span>{{ k.value }}</span><small v-if="k.suffix">{{ k.suffix }}</small></div>
              <div class="kpi-l">{{ k.label }}</div>
            </div>
          </div>
          <div v-if="k.caption" class="kpi-cap">{{ k.caption }}</div>
        </div>
      </div>

      <!-- ── 平台效果趋势 + 综合分 ── -->
      <div class="sl mt"><span class="bar"></span>平台效果趋势<small>· 各 AI 平台随时间变化</small></div>
      <div class="grid g3">
        <div class="card s2">
          <div class="ct">AI 平台效果趋势
            <div class="trend-ctl">
              <a-segmented v-model:value="trendMetric" :options="trendMetricOpts" size="small" @change="onTrendParamChange" />
              <a-segmented v-model:value="trendBucket" :options="trendBucketOpts" size="small" @change="onTrendParamChange" />
            </div>
          </div>
          <div class="cs">{{ trendSubtitle }}</div>
          <div v-if="trendLoading" class="chart-empty"><a-spin /></div>
          <div v-else-if="!hasTrendData" class="chart-empty"><a-empty :description="`暂无${trendMetricLabel}数据`" /></div>
          <div v-else ref="elTrend" class="ec" style="height:288px"></div>
        </div>
        <div class="card">
          <div class="ct">AI 可见度综合分</div><div class="cs">{{ overallScoreCaption }}</div>
          <div v-if="hasScore" ref="elScore" class="ec" style="height:288px"></div>
          <div v-else class="chart-empty"><a-empty description="暂无成功询问数据" /></div>
        </div>
      </div>

      <!-- ── 平台曝光与口碑 ── -->
      <div class="sl mt"><span class="bar"></span>平台曝光与口碑<small>· 哪个 AI 提得多 · 情感如何</small></div>
      <div class="grid g3">
        <div class="card">
          <div class="ct">各 AI 平台曝光</div><div class="cs">{{ platformExposureCaption }}</div>
          <div v-if="hasPlatformData" ref="elPlat" class="ec" style="height:240px"></div>
          <div v-else class="chart-empty"><a-empty :description="platformExposureEmptyText" /></div>
        </div>
        <div class="card">
          <div class="ct">平台曝光占比</div><div class="cs">品牌命中数在各平台的分布</div>
          <div v-if="donutData.length" ref="elShare" class="ec" style="height:240px"></div>
          <div v-else class="chart-empty"><a-empty description="尚无命中数据" /></div>
        </div>
        <div class="card">
          <div class="ct">品牌情感分布</div><div class="cs">所有完成任务的累计情感</div>
          <div v-if="totalSentiment > 0" ref="elSenti" class="ec" style="height:240px"></div>
          <div v-else class="chart-empty"><a-empty description="尚无情感数据(等任务完成后会自动汇总)" /></div>
        </div>
      </div>

      <!-- ── 搜索报告:按最终询问结果展示。引导结果只允许进入系统快照。 ── -->
      <div class="sl mt"><span class="bar"></span>搜索报告<small>· 逐条查看搜索词、平台结果与可信凭证</small></div>
      <div class="card flush">
        <div class="report-filters">
          <a-input-search
            v-model:value="reportKeyword"
            allow-clear
            placeholder="搜索关键词或问题"
            style="width: 240px"
            @search="onReportFilterChange"
          />
          <a-select
            v-model:value="reportPlatform"
            allow-clear
            placeholder="全部平台"
            style="width: 150px"
            @change="onReportFilterChange"
          >
            <a-select-option v-for="p in platforms" :key="p.code" :value="p.code">{{ p.name }}</a-select-option>
          </a-select>
          <a-select v-model:value="reportMentioned" style="width: 130px" @change="onReportFilterChange">
            <a-select-option value="">全部结果</a-select-option>
            <a-select-option :value="1">已收录</a-select-option>
            <a-select-option :value="0">未收录</a-select-option>
          </a-select>
        </div>
        <a-alert
          v-if="reportError"
          type="warning"
          show-icon
          :message="reportError"
          class="report-error"
        >
          <template #action>
            <a-button size="small" :loading="reportLoading" @click="loadSearchReport">重试</a-button>
          </template>
        </a-alert>
        <a-table
          :columns="reportCols"
          :data-source="reportItems"
          :loading="reportLoading"
          row-key="query_id"
          :pagination="reportPagination"
          :scroll="{ x: 1220 }"
          class="metric-table report-table"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'keyword'">
              <span class="report-keyword">{{ record.keyword || record.question || '—' }}</span>
            </template>
            <template v-else-if="column.key === 'question'">
              <span class="report-question" :title="record.question">{{ record.question || '—' }}</span>
            </template>
            <template v-else-if="column.key === 'platform'">
              <a-tag :color="colorFor(record.platform_code)">{{ record.platform_name || platformLabel(record.platform_code) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'completed_at'">
              {{ formatDateTime(record.completed_at) }}
            </template>
            <template v-else-if="column.key === 'mentioned'">
              <a-tag :color="record.mentioned ? 'green' : 'default'">{{ record.mentioned ? '已收录' : '未收录' }}</a-tag>
            </template>
            <template v-else-if="column.key === 'rank'">
              <span v-if="record.mentioned && record.rank > 0">第 {{ record.rank }} 位</span>
              <span v-else>—</span>
            </template>
            <template v-else-if="column.key === 'sentiment'">
              <a-tag v-if="record.mentioned" :color="reportSentiment(record.sentiment).color">
                {{ reportSentiment(record.sentiment).label }}
              </a-tag>
              <span v-else>—</span>
            </template>
            <template v-else-if="column.key === 'recommend'">
              <a-tag v-if="record.mentioned" :color="reportRecommend(record.recommend).color">
                {{ reportRecommend(record.recommend).label }}
              </a-tag>
              <span v-else>—</span>
            </template>
            <template v-else-if="column.key === 'citation_count'">
              {{ record.citation_count || 0 }}
            </template>
            <template v-else-if="column.key === 'actions'">
              <a :href="voucherHref(record.query_id)" target="_blank" rel="noopener noreferrer">查看凭证</a>
            </template>
          </template>
        </a-table>
      </div>

      <!-- ── 最近任务（企业普通用户不可见） ── -->
      <div v-if="!isOrgUser" class="sl mt"><span class="bar"></span>最近任务<small>· 点击任务可查看截图、文本与多维分析报告</small></div>
      <div v-if="!isOrgUser" class="card flush">
        <div class="card-head">
          <a-segmented v-model:value="taskArchiveView" :options="taskArchiveOpts" @change="onArchiveViewChange" />
          <a-segmented v-model:value="statusFilter" :options="statusOpts" @change="onStatusChange" />
        </div>
        <a-table
          :columns="taskCols"
          :data-source="tasks"
          :loading="taskLoading"
          row-key="id"
          :pagination="taskPagination"
          class="metric-table"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <a class="task-link" @click="$router.push(`/metric/${record.id}`)">{{ record.name }}</a>
              <div class="task-sub">
                <span v-if="record.brand_name">{{ record.brand_name }}</span>
                <span v-if="record.region"> · {{ record.region }}</span>
              </div>
            </template>
            <template v-else-if="column.key === 'status'">
              <a-tag :color="taskStatusColor[record.status as TaskStatus]">
                {{ taskStatusLabel[record.status as TaskStatus] }}
              </a-tag>
              <a-progress
                v-if="record.status === 'running' || record.status === 'analyzing' || record.status === 'waiting_account'"
                :percent="record.progress"
                size="small"
                :show-info="false"
                class="task-progress"
              />
            </template>
            <template v-else-if="column.key === 'platforms'">
              <a-tag v-for="p in splitPlatforms(record.platforms)" :key="p" :color="colorFor(p)">{{ platformLabel(p) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'overall'">
              <span v-if="record.status === 'done'" class="score" :class="scoreClass(record.overall_score)">
                {{ record.overall_score }}
              </span>
              <span v-else class="text-gray-400">—</span>
            </template>
            <template v-else-if="column.key === 'created_at'">
              {{ formatDateTime(record.created_at) }}
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-space>
                <a-button type="link" @click="$router.push(`/metric/${record.id}`)">查看</a-button>
                <a-popconfirm
                  v-if="authStore.canManage && record.archived_at"
                  title="恢复后会重新出现在最近任务中，确认恢复?"
                  @confirm="onSetArchived(record, false)"
                >
                  <a-button type="link" :loading="taskActionBusy === record.id">恢复</a-button>
                </a-popconfirm>
                <a-popconfirm
                  v-else-if="authStore.canManage && record.status === 'pending'"
                  title="确认删除这个尚未执行的任务?"
                  @confirm="onDelete(record)"
                >
                  <a-button type="link" danger :loading="taskActionBusy === record.id">删除</a-button>
                </a-popconfirm>
                <a-popconfirm
                  v-else-if="authStore.canManage"
                  title="归档只会从最近任务中隐藏，不会停止正在执行的任务，结果仍参与总览。确认归档?"
                  @confirm="onSetArchived(record, true)"
                >
                  <a-button type="link" :loading="taskActionBusy === record.id">归档</a-button>
                </a-popconfirm>
              </a-space>
            </template>
          </template>
        </a-table>

        <a-empty v-if="!taskLoading && tasks.length === 0" description="还没有任务" class="py-6">
          <a-button v-if="authStore.canManage" type="primary" @click="$router.push('/metric/new')">立即创建第一个测效果任务</a-button>
        </a-empty>
      </div>
    </template>

    <!-- AI 总报告生成 + 导出 PDF Modal -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="aiReportModalOpen"
      title="AI 生成效果总报告"
      :footer="null"
      width="600px"
      :mask-closable="!aiReportLoading"
    >
      <div class="ai-report-modal">
        <a-alert
          type="info"
          show-icon
          message="说明"
          description="根据当前看板的累计数据(任务总览、平台曝光、品牌情感、月度趋势)生成一份图文并茂的 PDF 报告,附带企业 logo 和版权信息。生成有频次限制,请勿频繁点击。"
          class="mb-3"
        />
        <a-form layout="vertical">
          <a-form-item label="报告范围">
            <a-radio-group v-model:value="aiReportScope">
              <a-radio value="recent">最近 30 天</a-radio>
              <a-radio value="all">全部历史</a-radio>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="重点关注">
            <a-checkbox-group v-model:value="aiReportFocus">
              <a-checkbox value="exposure">品牌曝光</a-checkbox>
              <a-checkbox value="sentiment">舆情倾向</a-checkbox>
              <a-checkbox value="platform">平台分布</a-checkbox>
              <a-checkbox value="trend">趋势变化</a-checkbox>
            </a-checkbox-group>
          </a-form-item>
          <a-form-item label="附加说明 (可选)">
            <a-textarea
              v-model:value="aiReportNote"
              :rows="3"
              placeholder="如有特别想分析的角度或受众,可在此说明"
              :maxlength="200"
              show-count
            />
          </a-form-item>
        </a-form>
        <div class="modal-actions">
          <a-button @click="confirmClose(() => (aiReportModalOpen = false))" :disabled="aiReportLoading">取消</a-button>
          <a-button type="primary" :loading="aiReportLoading" @click="generateAndDownloadAIReport">
            生成并下载 PDF
          </a-button>
        </div>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { confirmClose } from '@/plugins/guardClose'
import { message } from 'ant-design-vue'
import { PlusOutlined, ClockCircleOutlined, FileTextOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import { useCountUp } from '@/composables/useCountUp'
import { useAuthStore } from '@/stores/auth'
import * as echarts from 'echarts/core'
import { GaugeChart, BarChart, PieChart, LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import {
  metricApi,
  taskStatusLabel,
  taskStatusColor,
  splitPlatforms,
  type MetricTask,
  type TaskStatus,
  type PlatformInfo,
  type DashboardSummary,
  type DashboardPlatformBucket,
  type MetricSearchReportItem,
  type PlatformTrend,
  type PlatformTrendMetric,
  type PlatformTrendBucket,
} from '@/api/metric'
import { scaleCoveredWords } from '@/utils/coverageDisplay'
import { formatDateTime } from '@/utils/dateTime'
import {
  createMetricDashboardRequestController,
  hasInProgressMetricTasks,
} from '@/utils/metricDashboardRequestController'

echarts.use([GaugeChart, BarChart, PieChart, LineChart, GridComponent, TooltipComponent, LegendComponent, CanvasRenderer])

// AI 测评开关:企业被关停测评时,看板展示"未开通"空态并跳过所有数据请求。
const router = useRouter()
const authStore = useAuthStore()
const metricDisabled = computed(() => authStore.tenant?.metric_enabled === 0)
// 未认证企业:测评占服务器性能,后端已拦,前端展示"去认证"空态并同样跳过数据请求。
const certBlocked = computed(() => authStore.certBlocked)
const isOrgUser = computed(() => authStore.user?.role === 'org_user')
function goCert() { router.push({ name: 'enterprise-cert' }) }

const reduceMotion = typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches

// ── 白标主色 + 派生渐变(取门户 --g-primary,色相旋转出 v4 信号渐变;非 hex 安全回退) ──
function safeColor(c?: string | null): string {
  const v = (c || '').trim()
  if (/^#([0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})$/i.test(v)) return v
  if (/^(rgb|hsl)a?\([0-9.,%/\s]+\)$/i.test(v)) return v
  return '#5258ff'
}
const primary = ref('#1e40af')
function resolvePrimary() {
  try {
    const v = getComputedStyle(document.documentElement).getPropertyValue('--g-primary').trim()
    if (v) primary.value = safeColor(v)
  } catch { /* SSR/无 DOM:用默认 */ }
}
function hexToHsl(hex: string): [number, number, number] | null {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return null
  const n = parseInt(m[1], 16)
  const r = ((n >> 16) & 255) / 255, g = ((n >> 8) & 255) / 255, b = (n & 255) / 255
  const mx = Math.max(r, g, b), mn = Math.min(r, g, b), dd = mx - mn
  const l = (mx + mn) / 2
  const s = dd === 0 ? 0 : dd / (1 - Math.abs(2 * l - 1))
  let hh = 0
  if (dd !== 0) {
    if (mx === r) hh = ((g - b) / dd) % 6
    else if (mx === g) hh = (b - r) / dd + 2
    else hh = (r - g) / dd + 4
    hh *= 60
    if (hh < 0) hh += 360
  }
  return [hh, s, l]
}
function hslToHex(h: number, s: number, l: number): string {
  h = ((h % 360) + 360) % 360; s = Math.min(1, Math.max(0, s)); l = Math.min(1, Math.max(0, l))
  const c = (1 - Math.abs(2 * l - 1)) * s, x = c * (1 - Math.abs(((h / 60) % 2) - 1)), m = l - c / 2
  let r = 0, g = 0, b = 0
  if (h < 60) { r = c; g = x } else if (h < 120) { r = x; g = c } else if (h < 180) { g = c; b = x }
  else if (h < 240) { g = x; b = c } else if (h < 300) { r = x; b = c } else { r = c; b = x }
  const to = (v: number) => Math.round((v + m) * 255).toString(16).padStart(2, '0')
  return '#' + to(r) + to(g) + to(b)
}
const gradStops = computed(() => {
  const hsl = hexToHsl(primary.value)
  if (!hsl) return { c0: primary.value, c1: primary.value, c2: primary.value, light: primary.value, num: primary.value }
  const [h, s, l] = hsl
  return {
    c0: primary.value,
    c1: hslToHex(h + 22, Math.min(1, s * 0.98), Math.min(0.62, l + 0.04)),
    c2: hslToHex(h + 46, Math.min(1, s * 0.92), Math.min(0.66, l + 0.08)),
    light: hslToHex(h, s < 0.08 ? 0 : Math.max(0.35, s * 0.7), Math.min(0.78, l + 0.2)),
    num: hslToHex(h, s, Math.min(0.5, l)),
  }
})
const rootStyle = computed(() => ({
  '--ai-primary': primary.value,
  '--ai-accent': gradStops.value.c2,
  '--ai-grad': `linear-gradient(96deg, ${gradStops.value.c0} 0%, ${gradStops.value.c1} 52%, ${gradStops.value.c2} 100%)`,
} as Record<string, string>))
function gH(a: string, b: string) { return new echarts.graphic.LinearGradient(0, 0, 1, 0, [{ offset: 0, color: a }, { offset: 1, color: b }]) }
const FONT = 'Oxanium,"Noto Sans SC",system-ui,sans-serif'
const TIP = { backgroundColor: 'rgba(255,255,255,.97)', borderColor: '#e6e6f5', borderWidth: 1, textStyle: { color: '#1c2030' }, extraCssText: 'box-shadow:0 8px 24px -8px rgba(54,46,140,.3);border-radius:9px;' }

// ── Lucide 内联描边图标 ──
const ICP: Record<string, string> = {
  gauge: '<path d="m12 14l4-4M3.34 19a10 10 0 1 1 17.32 0"/>',
  eye: '<path d="M2.06 12.35a1 1 0 0 1 0-.7a10.75 10.75 0 0 1 19.88 0a1 1 0 0 1 0 .7a10.75 10.75 0 0 1-19.88 0"/><circle cx="12" cy="12" r="3"/>',
  quote: '<path d="M16 8h-2v4a2 2 0 0 0 2 2"/><path d="M22 17a2 2 0 0 1-2 2H6.83a2 2 0 0 0-1.42.59l-2.2 2.2A.71.71 0 0 1 2 21.29V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/><path d="M10 8H8v4a2 2 0 0 0 2 2"/>',
  words: '<path d="M4 9h16M4 15h16M10 3L8 21m8-18l-2 18"/>',
  layers: '<path d="M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"/><path d="M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"/><path d="M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"/>',
  check: '<path d="M21.801 10A10 10 0 1 1 17 3.335"/><path d="m9 11 3 3L22 4"/>',
  grid: '<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>',
}
function ic(n: string, sz = 21): string {
  return `<svg class="ic-svg" width="${sz}" height="${sz}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${ICP[n] || ''}</svg>`
}

// ── 数据状态 ────────────────────────────────
const summary = ref<DashboardSummary | null>(null)
const tasks = ref<MetricTask[]>([])
const taskLoading = ref(false)
const statusFilter = ref<TaskStatus | ''>('')
const taskArchiveView = ref<'active' | 'archived'>('active')
const taskActionBusy = ref(0)
const platforms = ref<PlatformInfo[]>([])

const platformsMap = computed(() => {
  const m: Record<string, string> = {}
  platforms.value.forEach((p) => (m[p.code] = p.name))
  return m
})

// 内置平台品牌色(参考各平台标识色),未知平台 hash 兜底。
const PLATFORM_COLORS: Record<string, string> = {
  doubao: '#FF7F00', deepseek: '#4F46E5', tencent_yuanbao: '#0086FF', wenxin: '#E54D2E',
  qianwen: '#7B61FF', kimi: '#1F1F1F', baidu_ai: '#3370FF', douyin_ai: '#000000',
  quark_ai: '#22A6F1', nano_ai: '#00B4D8', xunfei_xinghuo: '#FF6B35',
}
const FALLBACK_COLORS = ['#7c3aed', '#06b6d4', '#f59e0b', '#10b981', '#ef4444', '#8b5cf6', '#ec4899']
function colorFor(code: string): string {
  if (PLATFORM_COLORS[code]) return PLATFORM_COLORS[code]
  let h = 0
  for (let i = 0; i < code.length; i++) h = (h << 5) - h + code.charCodeAt(i)
  return FALLBACK_COLORS[Math.abs(h) % FALLBACK_COLORS.length]
}
function platformLabel(code: string) {
  return platformsMap.value[code] || code
}

// ── KPI(口径与后端 summary 1:1,不前端 reduce;CountUp 异步补间) ──
const totalHits = computed(() => (summary.value?.platform_mentions ?? []).reduce((s, b) => s + b.brand_hits, 0))
const exposurePct = computed(() => Math.round((summary.value?.kpi_brand_exposure_rate ?? 0) * 100))
const kpiScope = computed(() => summary.value?.kpi_scope)
const hasScore = computed(() => (kpiScope.value?.sample_queries ?? 0) > 0)

const overallScoreCaption = computed(() => {
  const scope = kpiScope.value
  if (!scope || scope.mode === 'empty') return '暂无成功询问数据'
  if (scope.mode === 'latest_query') return `近 7 天无数据，采用 ${scope.latest_query_date} 最近一次`
  return `近 7 天 · ${scope.sample_queries} 次有效询问`
})
const exposureCaption = computed(() => {
  const scope = kpiScope.value
  const base = overallScoreCaption.value
  if (!scope || scope.mode === 'empty' || scope.relevant_queries <= 0) return base
  return `${base} · 推荐场景 ${scope.relevant_queries} 次`
})
const platformExposureCaption = computed(() => exposureCaption.value)
const platformExposureEmptyText = computed(() =>
  kpiScope.value?.mode === 'empty' ? '暂无成功询问数据' : '当前数据范围内暂无平台曝光数据',
)

// CountUp 动画值(useCountUp 响应式补间;数据异步加载后自动滚动到位)。
const cTotalTasks = useCountUp(() => summary.value?.total_tasks ?? 0)
const cDone = useCountUp(() => summary.value?.done_tasks ?? 0)
const cScore = useCountUp(() => summary.value?.kpi_visibility_score ?? 0)
const cExposure = useCountUp(exposurePct)
const cOptimized = useCountUp(() => summary.value?.optimized_keywords_total ?? 0)
const cPlatforms = useCountUp(() => summary.value?.platform_count ?? 0)
const cHits = useCountUp(totalHits)
const cCoveredWords = useCountUp(() => scaleCoveredWords(summary.value?.keywords_covered ?? 0))

const kpis = computed(() => [
  { ic: 'layers', color: '#5258ff', value: cTotalTasks.value, suffix: '', label: '累计任务', caption: '所有测效果任务' },
  { ic: 'check', color: '#0d9488', value: cDone.value, suffix: '', label: '已完成', caption: `运行中 ${summary.value?.running_tasks ?? 0}` },
  ...(isOrgUser.value
    ? [{ ic: 'words', color: '#7c3aed', value: cOptimized.value, suffix: '', label: '优化词总计', caption: '关键词矩阵展开后总词量' }]
    : [
        { ic: 'gauge', color: primary.value, value: cScore.value, suffix: ' / 100', label: 'AI 可见度综合分', caption: overallScoreCaption.value },
        { ic: 'eye', color: '#0b63f6', value: cExposure.value, suffix: '%', label: '品牌曝光率', caption: exposureCaption.value },
      ]),
  { ic: 'grid', color: '#f5a623', value: cPlatforms.value, suffix: '', label: '覆盖平台', caption: '有曝光数据的 AI 平台数' },
  { ic: 'quote', color: '#b95cff', value: cHits.value, suffix: '', label: '品牌命中', caption: '累计被提及次数' },
  { ic: 'words', color: '#4a90e2', value: cCoveredWords.value, suffix: '', label: '累计覆盖词', caption: '关键词覆盖台账' },
])

// 平台曝光柱(按推荐场景比例倒序)。
const sortedPlatforms = computed<DashboardPlatformBucket[]>(() =>
  (summary.value?.kpi_platform_mentions ?? []).slice().sort((a, b) => b.relevant_queries - a.relevant_queries),
)
const hasPlatformData = computed(() => sortedPlatforms.value.length > 0)
// 占比环:仅含有命中的平台,按命中降序。
const donutData = computed(() =>
  (summary.value?.platform_mentions ?? []).filter((b) => b.brand_hits > 0).slice().sort((a, b) => b.brand_hits - a.brand_hits),
)
const totalSentiment = computed(() => {
  const s = summary.value?.sentiment
  if (!s) return 0
  return (s.positive || 0) + (s.neutral || 0) + (s.negative || 0)
})

// ── ECharts 实例管理 ────────────────────────
const elTrend = ref<HTMLElement>(); const elScore = ref<HTMLElement>()
const elPlat = ref<HTMLElement>(); const elShare = ref<HTMLElement>(); const elSenti = ref<HTMLElement>()
const charts: Record<string, ReturnType<typeof echarts.init> | null> = {}
let ro: ResizeObserver | null = null
// paint:容器被 v-if 重建时(如趋势切档),旧实例绑的是已移除 DOM → 检测到 DOM 变更则 dispose 重建。
function paint(key: string, el: HTMLElement | undefined, opt: echarts.EChartsCoreOption) {
  if (!el) return
  let c = charts[key]
  if (c && c.getDom() !== el) { c.dispose(); c = null }
  if (!c) { c = echarts.init(el); charts[key] = c }
  c.setOption({ animationDuration: reduceMotion ? 0 : 900, animationDurationUpdate: reduceMotion ? 0 : 300, animationEasing: 'cubicOut', textStyle: { fontFamily: FONT }, ...opt }, { notMerge: true })
}

function renderScore() {
  if (!hasScore.value) return
  const gaugeLabel = kpiScope.value?.mode === 'latest_query'
    ? '最近一次询问'
    : `${kpiScope.value?.sample_queries ?? 0} 次有效询问`
  paint('score', elScore.value, { series: [{ type: 'gauge', startAngle: 210, endAngle: -30, radius: '82%', center: ['50%', '58%'], progress: { show: true, width: 14, roundCap: true, itemStyle: { color: gH(gradStops.value.c0, gradStops.value.c2) } }, axisLine: { lineStyle: { width: 14, color: [[1, '#ecebf8']] } }, pointer: { show: false }, axisTick: { show: false }, splitLine: { show: false }, axisLabel: { show: false }, title: { show: true, offsetCenter: [0, '36%'], fontSize: 11, color: '#7a8194' }, detail: { valueAnimation: true, offsetCenter: [0, '-2%'], fontSize: 40, fontWeight: 800, fontFamily: FONT, color: gradStops.value.num, formatter: '{value}' }, data: [{ value: Math.round(summary.value!.kpi_visibility_score || 0), name: gaugeLabel }], min: 0, max: 100 }] })
}
function renderPlatBar() {
  const ps = sortedPlatforms.value.slice(0, 8).reverse()
  if (!ps.length) return
  paint('plat', elPlat.value, {
    grid: { left: 84, right: 40, top: 8, bottom: 8 },
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' }, ...TIP, formatter: (p: { dataIndex: number }[]) => { const b = ps[p[0].dataIndex]; return `${platformLabel(b.platform_code)}<br/>曝光率 ${Math.round(b.rate * 100)}%<br/>命中 ${b.brand_hits} / 推荐场景 ${b.relevant_queries}` } },
    xAxis: { max: 100, splitLine: { lineStyle: { color: '#f0eff8' } }, axisLabel: { show: false }, axisLine: { show: false }, axisTick: { show: false } },
    yAxis: { type: 'category', data: ps.map((b) => platformLabel(b.platform_code)), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: '#3b4151', fontSize: 11 } },
    series: [{ type: 'bar', barWidth: 9, label: { show: true, position: 'right', formatter: (p: { dataIndex: number }) => `${Math.round(ps[p.dataIndex].rate * 100)}%`, color: '#3b4151', fontFamily: FONT, fontWeight: 700 }, itemStyle: { borderRadius: 5, color: gH(gradStops.value.c0, gradStops.value.light) }, data: ps.map((b) => Math.round(b.rate * 100)) }],
  })
}
function renderShare() {
  const items = donutData.value
  if (!items.length) return
  const total = items.reduce((s, b) => s + b.brand_hits, 0)
  paint('share', elShare.value, {
    tooltip: { trigger: 'item', ...TIP, formatter: '{b}: {c} ({d}%)' },
    legend: { type: 'scroll', orient: 'vertical', right: 0, top: 'center', itemWidth: 9, itemHeight: 9, textStyle: { fontSize: 11, color: '#3b4151' } },
    series: [{ type: 'pie', radius: ['54%', '76%'], center: ['36%', '50%'], label: { show: true, position: 'center', formatter: `{a|${total}}\n{b|命中总数}`, rich: { a: { fontSize: 24, fontWeight: 800, fontFamily: FONT, color: '#1c2030' }, b: { fontSize: 11, color: '#7a8194', padding: [3, 0, 0, 0] } } }, emphasis: { scale: true, scaleSize: 5 }, itemStyle: { borderColor: '#fff', borderWidth: 2 }, data: items.map((b) => ({ value: b.brand_hits, name: platformLabel(b.platform_code), itemStyle: { color: colorFor(b.platform_code) } })) }],
  })
}
function renderSenti() {
  const s = summary.value?.sentiment
  if (!s || totalSentiment.value <= 0) return
  const posPct = Math.round((s.positive / totalSentiment.value) * 100)
  paint('senti', elSenti.value, {
    tooltip: { trigger: 'item', ...TIP, formatter: '{b}: {c} ({d}%)' },
    legend: { orient: 'vertical', right: 4, top: 'center', itemWidth: 9, itemHeight: 9, textStyle: { fontSize: 11, color: '#3b4151' } },
    series: [{ type: 'pie', radius: ['54%', '76%'], center: ['36%', '50%'], label: { show: true, position: 'center', formatter: `{a|${posPct}%}\n{b|正向率}`, rich: { a: { fontSize: 24, fontWeight: 800, fontFamily: FONT, color: '#1c2030' }, b: { fontSize: 11, color: '#7a8194', padding: [3, 0, 0, 0] } } }, emphasis: { scale: true, scaleSize: 5 }, itemStyle: { borderColor: '#fff', borderWidth: 2 }, data: [{ value: s.positive, name: '正面', itemStyle: { color: gH('#14b8a6', '#5cdcc6') } }, { value: s.neutral, name: '中性', itemStyle: { color: '#f5a623' } }, { value: s.negative, name: '负面', itemStyle: { color: '#f56c6c' } }] }],
  })
}
async function renderSummaryCharts() {
  await nextTick()
  renderScore(); renderPlatBar(); renderShare(); renderSenti()
}

// ── AI 平台效果趋势(多平台时间线;ECharts 折线 + 图例选平台) ──
const trendMetric = ref<PlatformTrendMetric>('exposure_rate')
const trendBucket = ref<PlatformTrendBucket>('month')
const platformTrend = ref<PlatformTrend | null>(null)
const trendLoading = ref(false)
const TREND_DEFAULT_TOP = 6

const trendMetricOpts: { label: string; value: PlatformTrendMetric }[] = [
  { label: '曝光率', value: 'exposure_rate' },
  { label: '被提及次数', value: 'brand_hits' },
  { label: '询问总数', value: 'total_queries' },
  { label: '正面情感', value: 'positive_ratio' },
]
const trendBucketOpts: { label: string; value: PlatformTrendBucket }[] = [
  { label: '按月', value: 'month' },
  { label: '按周', value: 'week' },
  { label: '按日', value: 'day' },
]
const trendMetricLabel = computed(() => trendMetricOpts.find((o) => o.value === trendMetric.value)?.label ?? '')
const trendSubtitle = computed(() => {
  const span = trendBucket.value === 'day'
    ? '最近 30 天'
    : trendBucket.value === 'week'
      ? '最近 12 周'
      : '最近 12 月'
  return `${span} · 各 AI 平台${trendMetricLabel.value}随时间变化(点击图例切换平台)`
})
const hasTrendData = computed(() => (platformTrend.value?.series.length ?? 0) > 0)
const isPctMetric = computed(() => trendMetric.value === 'exposure_rate' || trendMetric.value === 'positive_ratio')

function formatBucketLabel(b: string) {
  if (trendBucket.value === 'week') {
    const i = b.indexOf('W')
    return i >= 0 ? b.slice(i) : b
  }
  return b.slice(5) // month:2026-05 → 05;day:2026-07-27 → 07-27
}
function renderTrend() {
  const pt = platformTrend.value
  if (!pt || !pt.series.length) return
  const pct = isPctMetric.value
  const top = new Set(pt.series.slice(0, TREND_DEFAULT_TOP).map((s) => s.platform_code))
  const selected: Record<string, boolean> = {}
  for (const s of pt.series) selected[platformLabel(s.platform_code)] = top.has(s.platform_code)
  paint('trend', elTrend.value, {
    grid: { left: 46, right: 20, top: 16, bottom: 54 },
    tooltip: { trigger: 'axis', ...TIP, valueFormatter: (v: number) => (pct ? `${Math.round(Number(v) * 10) / 10}%` : String(Math.round(Number(v)))) },
    legend: { type: 'scroll', bottom: 0, icon: 'roundRect', itemWidth: 11, itemHeight: 7, textStyle: { fontSize: 11, color: '#6b7280' }, selected },
    xAxis: { type: 'category', boundaryGap: false, data: pt.buckets.map(formatBucketLabel), axisLine: { lineStyle: { color: '#e2e1f0' } }, axisTick: { show: false }, axisLabel: { color: '#7a8194', fontSize: 10, interval: trendBucket.value === 'day' ? 4 : 0 } },
    yAxis: { type: 'value', splitLine: { lineStyle: { color: '#f0eff8' } }, axisLabel: { color: '#7a8194', fontSize: 10, formatter: pct ? '{value}%' : '{value}' } },
    series: pt.series.map((s) => ({ name: platformLabel(s.platform_code), type: 'line', smooth: true, symbol: 'circle', symbolSize: 5, data: s.points, lineStyle: { width: 2, color: colorFor(s.platform_code) }, itemStyle: { color: colorFor(s.platform_code) } })),
  })
}
async function loadPlatformTrend() {
  trendLoading.value = true
  try {
    const { data } = await metricApi.platformTrend({ metric: trendMetric.value, bucket: trendBucket.value })
    platformTrend.value = data
    trendLoading.value = false
    await nextTick()
    renderTrend()
  } catch (e) {
    console.error('[metric] load platform trend failed', e)
    trendLoading.value = false
  }
}
function onTrendParamChange() {
  loadPlatformTrend()
}
// 趋势是命令式 setOption,平台名映射(listPlatforms)可能晚于趋势数据到达;platformsMap 就绪后补渲一次,
// 避免图例/系列名显示成原始平台 code(豆包→doubao)。reload 与 loadPlatformTrend 并发,任一先后都收敛。
watch(platformsMap, () => { if (hasTrendData.value) renderTrend() })

// ── 搜索报告(最终 query 结果;不参与最近任务的数据源) ────────────────
const REPORT_PAGE_SIZE = 10
const reportItems = ref<MetricSearchReportItem[]>([])
const reportLoading = ref(false)
const reportError = ref('')
const reportPage = ref(1)
const reportTotal = ref(0)
const reportKeyword = ref('')
const reportPlatform = ref<string | undefined>()
const reportMentioned = ref<'' | 0 | 1>('')

const reportCols = [
  { title: '关键词', dataIndex: 'keyword', key: 'keyword', width: 160 },
  { title: '搜索问题', dataIndex: 'question', key: 'question', width: 250 },
  { title: '平台', key: 'platform', width: 130 },
  { title: '采集时间', key: 'completed_at', width: 170 },
  { title: '收录', key: 'mentioned', width: 90 },
  { title: '排名', key: 'rank', width: 90 },
  { title: '情感', key: 'sentiment', width: 90 },
  { title: '推荐', key: 'recommend', width: 90 },
  { title: '引用', key: 'citation_count', width: 70 },
  { title: '操作', key: 'actions', width: 120, fixed: 'right' as const },
]
const reportPagination = computed(() => ({
  current: reportPage.value,
  pageSize: REPORT_PAGE_SIZE,
  total: reportTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 条结果`,
  onChange: onReportPageChange,
}))

function reportSentiment(value: string) {
  return {
    positive: { label: '正面', color: 'green' },
    neutral: { label: '中性', color: 'default' },
    negative: { label: '负面', color: 'red' },
  }[value] || { label: '未分析', color: 'default' }
}

function reportRecommend(value: string) {
  return {
    strong: { label: '强推荐', color: 'green' },
    weak: { label: '弱推荐', color: 'gold' },
    none: { label: '未推荐', color: 'default' },
    negative: { label: '不推荐', color: 'red' },
  }[value] || { label: '未分析', color: 'default' }
}

function loadSearchReport() {
  return dashboardRequests.loadReport()
}

function onReportFilterChange() {
  return dashboardRequests.changeReportFilter()
}

function onReportPageChange(page: number) {
  return dashboardRequests.changeReportPage(page)
}

function voucherHref(queryId: number) {
  return router.resolve({ name: 'metric-voucher', params: { id: queryId } }).href
}

// ── 任务列表 ────────────────────────────────
const TASK_PAGE_SIZE = 20
const taskPage = ref(1)
const taskTotal = ref(0)
const taskPagination = computed(() => ({
  current: taskPage.value,
  pageSize: TASK_PAGE_SIZE,
  total: taskTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 个任务`,
  onChange: onTaskPageChange,
}))
function onStatusChange() {
  return dashboardRequests.changeTaskFilter()
}
function onArchiveViewChange() {
  return dashboardRequests.changeTaskFilter()
}
function onTaskPageChange(page: number) {
  return dashboardRequests.changeTaskPage(page)
}
const taskArchiveOpts = [
  { label: '最近任务', value: 'active' },
  { label: '已归档', value: 'archived' },
]
// 每项 1:1 对应后端真实状态(listTasks 按 status 精确匹配)。旧「排队/检测」只映射 running,会隐藏
// queued/analyzing 的任务,让用户误判没有进行中的任务 → 拆成各自独立选项,不再合并丢数据。
const statusOpts = [
  { label: '全部', value: '' },
  { label: '编辑中', value: 'pending' },
  { label: '排队中', value: 'queued' },
  { label: '排队等待', value: 'waiting_account' },
  { label: '检测中', value: 'running' },
  { label: '分析中', value: 'analyzing' },
  { label: '已完成', value: 'done' },
  { label: '失败', value: 'failed' },
]
const taskCols = [
  { title: '任务', dataIndex: 'name', key: 'name' },
  { title: '状态', key: 'status', width: 200 },
  { title: '平台', key: 'platforms', width: 200 },
  { title: '综合分', key: 'overall', width: 110 },
  { title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: '操作', key: 'actions', width: 140 },
]
function scoreClass(s: number) {
  if (s >= 75) return 'score--good'
  if (s >= 50) return 'score--mid'
  return 'score--bad'
}
const dashboardRequests = createMetricDashboardRequestController({
  requestReport: async () => {
    const { data } = await metricApi.searchReport({
      page: reportPage.value,
      page_size: REPORT_PAGE_SIZE,
      platform_code: reportPlatform.value,
      keyword: reportKeyword.value.trim() || undefined,
      mentioned: reportMentioned.value === '' ? undefined : reportMentioned.value,
    })
    return data
  },
  applyReport: (data) => {
    reportItems.value = data.items || []
    reportTotal.value = data.total ?? reportItems.value.length
    reportError.value = ''
    if (reportItems.value.length === 0 && reportPage.value > 1) {
      reportPage.value -= 1
      return true
    }
    return false
  },
  failReport: (error) => {
    console.error('[metric] load search report failed', error)
    reportError.value = '搜索报告加载失败，请重试。总览和最近任务不受影响。'
    reportItems.value = []
    reportTotal.value = 0
  },
  setReportLoading: (loading) => { reportLoading.value = loading },
  setReportPage: (page) => { reportPage.value = page },
  requestTasks: async () => {
    const { data } = await metricApi.listTasks({
      status: statusFilter.value || undefined,
      archived: taskArchiveView.value === 'archived',
      page: taskPage.value,
      size: TASK_PAGE_SIZE,
    })
    return data
  },
  applyTasks: (data) => {
    tasks.value = data.items || []
    taskTotal.value = data.total ?? tasks.value.length
    if (tasks.value.length === 0 && taskPage.value > 1) {
      taskPage.value -= 1
      return true
    }
    return false
  },
  failTasks: (error) => { console.error('[metric] load tasks failed', error) },
  setTasksLoading: (loading) => { taskLoading.value = loading },
  setTaskPage: (page) => { taskPage.value = page },
})

function reloadTasks(silent = false) {
  return dashboardRequests.loadTasks(silent ? { silent: true } : undefined)
}

const TASK_POLL_INTERVAL_MS = 15_000
let taskPollTimer: ReturnType<typeof setInterval> | null = null

function stopTaskPolling() {
  if (taskPollTimer !== null) {
    clearInterval(taskPollTimer)
    taskPollTimer = null
  }
}

function syncTaskPolling() {
  const shouldPoll = !metricDisabled.value
    && !certBlocked.value
    && !isOrgUser.value
    && hasInProgressMetricTasks(tasks.value)
  if (!shouldPoll) {
    stopTaskPolling()
    return
  }
  if (taskPollTimer !== null) return
  taskPollTimer = setInterval(() => {
    if (typeof document !== 'undefined' && document.hidden) return
    void reloadTasks(true)
  }, TASK_POLL_INTERVAL_MS)
}

function onVisibilityChange() {
  if (typeof document === 'undefined' || document.hidden) return
  if (!metricDisabled.value && !certBlocked.value && !isOrgUser.value && hasInProgressMetricTasks(tasks.value)) {
    void reloadTasks(true)
  }
}

watch(tasks, () => { syncTaskPolling() })
async function onDelete(t: MetricTask) {
  if (!authStore.canManage || t.status !== 'pending' || taskActionBusy.value) return
  taskActionBusy.value = t.id
  try {
    await metricApi.deleteTask(t.id)
    message.success('已删除')
    await reloadTasks()
    // 物理删除 pending 草稿会改变累计任务数;归档/恢复则不重拉总览。
    await reload()
  } catch (e) {
    console.error('[metric] delete failed', e)
  } finally {
    taskActionBusy.value = 0
  }
}

async function onSetArchived(t: MetricTask, archived: boolean) {
  if (!authStore.canManage || taskActionBusy.value) return
  taskActionBusy.value = t.id
  try {
    await metricApi.setTaskArchived(t.id, archived)
    message.success(archived ? '已归档' : '已恢复')
    await reloadTasks()
  } catch (e) {
    console.error('[metric] update task archive failed', e)
  } finally {
    taskActionBusy.value = 0
  }
}

async function reload() {
  try {
    const [summaryRes, platRes] = await Promise.all([
      metricApi.dashboardSummary(),
      metricApi.listPlatforms().catch(() => ({ data: { items: [] as PlatformInfo[] } })),
    ])
    summary.value = summaryRes.data
    platforms.value = platRes.data.items || []
    await renderSummaryCharts()
  } catch (e) {
    console.error('[metric] load dashboard failed', e)
  }
}

// ── AI 总报告(导出 PDF) ──────────────────────
const aiReportModalOpen = ref(false)
const aiReportLoading = ref(false)
const aiReportScope = ref<'recent' | 'all'>('recent')
const aiReportFocus = ref<string[]>(['exposure', 'sentiment'])
const aiReportNote = ref('')

function openAIReportModal() {
  if (aiReportLoading.value) return
  aiReportModalOpen.value = true
}
// axios responseType=arraybuffer 时错误体也是 arraybuffer,需手动解 JSON
function decodeErrorPayload(data: unknown): { error?: string; retry_after?: number } | null {
  if (!data) return null
  if (data instanceof ArrayBuffer) {
    try { return JSON.parse(new TextDecoder('utf-8').decode(data)) } catch { return null }
  }
  if (typeof data === 'string') {
    try { return JSON.parse(data) } catch { return null }
  }
  return data as { error?: string; retry_after?: number }
}
async function generateAndDownloadAIReport() {
  if (aiReportLoading.value) return
  aiReportLoading.value = true
  try {
    const resp = await metricApi.exportDashboardPDF({
      scope: aiReportScope.value,
      focus: aiReportFocus.value,
      note: aiReportNote.value.trim() || undefined,
    })
    const blob = new Blob([resp.data as unknown as ArrayBuffer], { type: 'application/pdf' })
    const link = document.createElement('a')
    link.href = URL.createObjectURL(blob)
    const stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14)
    // 白标铁律2:文件名不硬编码产品品牌词「GEO」(PDF 内容已由后端 ResolvePublisher 白标);用中性品类词。
    link.download = `AI可见度效果总报告_${stamp}.pdf`
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(link.href)
    message.success('报告已生成')
    aiReportModalOpen.value = false
  } catch (e: any) {
    const code = e?.response?.status
    const payload = decodeErrorPayload(e?.response?.data)
    if (code === 429) {
      const wait = payload?.retry_after || 60
      message.warning(`操作过于频繁,请 ${wait} 秒后再试`)
    } else if (code === 404) {
      message.warning('暂无可分析的任务数据,请先完成至少一次测效果')
    } else {
      message.error(payload?.error || '生成报告失败,请稍后重试')
    }
  } finally {
    aiReportLoading.value = false
  }
}

onMounted(async () => {
  if (metricDisabled.value || certBlocked.value) return // 未开通 / 未认证:不拉任何数据,直接展示空态
  resolvePrimary()
  const initialRequests = [reload(), loadPlatformTrend(), loadSearchReport()]
  if (!isOrgUser.value) initialRequests.push(reloadTasks())
  await Promise.all(initialRequests)
  ro = new ResizeObserver(() => Object.values(charts).forEach((c) => c?.resize()))
  if (typeof document !== 'undefined') {
    ro.observe(document.body)
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  syncTaskPolling()
})
onUnmounted(() => {
  stopTaskPolling()
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
  ro?.disconnect()
  Object.values(charts).forEach((c) => c?.dispose())
})
</script>

<style scoped>
.metric-v4 {
  --ai-primary: #1e40af; --num: 'Oxanium', ui-monospace, system-ui, sans-serif;
  --line: var(--g-border); --line-soft: var(--g-border-light); --shadow: var(--g-shadow-sm);
  color: var(--g-text-1); font-variant-numeric: tabular-nums;
}
.metric-v4 > * + * { margin-top: 16px; }
.num { font-family: var(--num); }
:deep(.ic-svg) { flex-shrink: 0; vertical-align: -.18em; }

/* 区块标题 */
.sl { display: flex; align-items: center; gap: 8px; margin: 0 2px 12px; font-weight: 800; font-size: 15px; }
.sl .bar { width: 4px; height: 15px; border-radius: 2px; background: var(--ai-grad); }
.sl small { font-weight: 500; font-size: 12px; color: var(--g-text-3); }
.mt { margin-top: 22px; }

.grid { display: grid; gap: 14px; }
/* auto-fit 按内容区实际宽度自适应列数(内部页带侧栏,比视口窄;不用视口断点避免过挤) */
.kpi-grid { grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); }
.g3 { grid-template-columns: 1fr 1fr 1fr; }
.s2 { grid-column: span 2; }

.card { background: var(--g-bg-card); border: 1px solid var(--line); border-radius: var(--g-radius-lg); padding: 16px; box-shadow: var(--shadow); }
.card.flush { padding: 0; }
.card-head { display: flex; justify-content: space-between; gap: 12px; padding: 14px 16px 0; flex-wrap: wrap; }
.ct { font-size: 13px; font-weight: 700; color: var(--g-text-2); display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.cs { font-size: 11.5px; color: var(--g-text-3); margin: 3px 0 10px; }
.ec { width: 100%; }
.chart-empty { display: flex; align-items: center; justify-content: center; min-height: 200px; flex: 1; }

/* KPI */
.kpi { padding: 15px 16px; display: flex; flex-direction: column; }
.kpi-h { display: flex; align-items: center; gap: 11px; }
.kpi-ic { width: 42px; height: 42px; border-radius: 12px; display: grid; place-items: center; flex-shrink: 0; }
.kpi-v { font-family: var(--num); font-weight: 800; font-size: 27px; line-height: 1; }
.kpi-v small { font-size: 14px; color: var(--g-text-3); font-weight: 600; }
.kpi-l { font-size: 12px; color: var(--g-text-3); margin-top: 3px; }
.kpi-cap { margin-top: 10px; padding-top: 9px; border-top: 1px dashed var(--line-soft); font-size: 11px; color: var(--g-text-4); }

/* 趋势卡头部控件 */
.trend-ctl { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; }

/* 最终询问结果表 */
.report-filters { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; padding: 14px 16px 4px; }
.report-error { margin: 10px 16px 4px; }
.report-keyword { color: var(--g-text-1); font-weight: 650; }
.report-question { display: block; max-width: 240px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.report-table :deep(.ant-btn-link) { padding-inline: 0; }

/* 任务表(沿用原配色,贴合 v4 卡片) */
.task-link { font-weight: 600; color: var(--g-text-1); }
.task-link:hover { color: var(--ai-primary); }
.task-sub { font-size: 11.5px; color: var(--g-text-3); margin-top: 2px; }
.task-progress { width: 120px; margin-top: 4px; }
.score { display: inline-block; min-width: 36px; padding: 2px 10px; border-radius: 8px; font-weight: 800; font-variant-numeric: tabular-nums; }
.score--good { background: #d1fae5; color: #047857; }
.score--mid { background: #fef3c7; color: #b45309; }
.score--bad { background: #fee2e2; color: #b91c1c; }
.metric-table { padding: 4px 16px 12px; }
.metric-table :deep(.ant-table-thead > tr > th) { background: var(--g-bg-subtle); }
.py-6 { padding: 28px 0; }

/* AI 报告 modal */
.ai-report-modal { padding-top: 4px; }
.ai-report-modal .modal-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px; }
.ai-report-modal .mb-3 { margin-bottom: 16px; }

@media (max-width: 1080px) { .g3 { grid-template-columns: 1fr; } .s2 { grid-column: span 1; } }
@media (max-width: 768px) {
  .metric-v4 > * + * { margin-top: 14px; }
  .kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .card-head { justify-content: flex-start; }
  .report-filters { align-items: stretch; }
  .report-filters :deep(.ant-input-search),
  .report-filters :deep(.ant-select) { width: 100% !important; }
  .metric-table { padding: 0 12px 12px; overflow-x: auto; }
}
@media (max-width: 390px) {
  .kpi-grid { grid-template-columns: 1fr; }
  .trend-ctl { align-items: stretch; flex-direction: column; }
}
@media (prefers-reduced-motion: reduce) { * { animation: none !important; transition: none !important; } }
</style>
