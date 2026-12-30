<template>
  <div>
    <!-- ═══════════ 报告视图(页面内切换,不弹窗不跳路由) ═══════════ -->
    <template v-if="selectedId">
      <div class="gc-report-bar">
        <a-button @click="backToWorkbench"><template #icon><ArrowLeftOutlined /></template>返回列表</a-button>
        <div class="gc-report-title">
          <span class="gc-report-brand">{{ detail?.checkup?.brand_name || '…' }}</span>
          <span v-if="detail?.checkup?.industry" class="gc-report-ind">{{ detail.checkup.industry }}</span>
          <a-tag v-if="statusTag" :color="statusTag.color">{{ statusTag.label }}</a-tag>
        </div>
        <a-space :size="8">
          <a-button :loading="detailLoading" @click="refreshDetail">刷新</a-button>
          <a-button
            v-if="canRegen"
            :loading="regenLoading"
            @click="onRegenerate"
          >重新生成报告</a-button>
          <a-button v-if="detail?.status === 'done'" type="primary" ghost :loading="exporting" @click="onExportPdf">
            导出报告 PDF
          </a-button>
        </a-space>
      </div>

      <a-spin :spinning="detailLoading && !detail">
        <CheckupReportPanel :detail="detail" :platform-map="platformMap" audience="admin" />
        <a-empty v-if="!detail && !detailLoading" description="记录加载失败,请刷新重试" />
      </a-spin>
    </template>

    <!-- ═══════════ 工作台视图 ═══════════ -->
    <template v-else>
      <PageHeader
        eyebrow="GEO WORKSPACE"
        title="GEO 体检报告"
        subtitle="售前工具:给还不是客户的公司做一次双轨 AI 体检 —— 曝光轨用「不含品牌名的求推荐搜索词」测 AI 会不会主动推荐;口碑轨用最不利的问法(怎么样/靠谱吗/是不是骗局)扫负面 → 三期定级;跑完出六维度综合报告,导出 PDF 拿去谈单"
      />

      <!-- 发起体检 -->
      <SectionCard class="gc-mb" featured>
        <div class="gc-launch">
          <a-input
            v-model:value="brandName"
            placeholder="体检对象:公司 / 品牌词(必填)"
            class="gc-launch-brand"
            :maxlength="120"
            @press-enter="tryRun"
          />
          <a-input
            v-model:value="industry"
            placeholder="行业(可空,AI 会自动识别)"
            class="gc-launch-ind"
            :maxlength="60"
          />
          <div class="gc-launch-kw">
            <span class="gc-launch-kw-label">搜索词数</span>
            <a-segmented v-model:value="keywordCount" :options="KW_OPTIONS" size="middle" />
          </div>
          <a-popconfirm
            :title="`确认发起 GEO 体检?将先由 AI 生成 ${keywordCount} 条求推荐搜索词(不含品牌名),再连同 5 道负面探针用您的自有 AI 账号执行;售前工具,不消耗任何企业算力。`"
            ok-text="发起体检"
            cancel-text="取消"
            :disabled="!brandName.trim()"
            @confirm="onRun"
          >
            <a-button type="primary" :disabled="!brandName.trim()" :loading="running">发起体检</a-button>
          </a-popconfirm>
        </div>
        <div class="gc-hint">
          体检对象是还没入驻的潜在客户:公司/品牌词手填即可,无需选企业。发起时 AI 出题约需十几秒,请耐心等待;
          前提:先在「测效果 → <router-link to="/metric-ops-accounts">AI 账号管理</router-link>」登录至少一个 AI 平台账号。
        </div>
      </SectionCard>

      <!-- 体检记录 -->
      <SectionCard flush>
        <a-table
          size="middle"
          row-key="rowKey"
          :columns="historyColumns"
          :data-source="historyRows"
          :loading="recordsLoading"
          :pagination="false"
          :custom-row="historyRowProps"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'brand'">
              <span class="gc-row-brand">{{ record.brand_name }}</span>
              <span v-if="record.legacy" class="gc-row-legacy">旧版单轨</span>
            </template>
            <template v-else-if="column.key === 'status'">
              <a-tag v-if="record.task_missing" color="default">任务已删</a-tag>
              <a-tag v-else-if="record.status === 'done'" color="green">已完成</a-tag>
              <a-tag v-else-if="record.status === 'failed'" color="red">失败</a-tag>
              <span v-else class="gc-row-progress">
                <a-progress :percent="record.progress || 0" :show-info="false" size="small" class="gc-row-progress-bar" />
                {{ record.progress || 0 }}%
              </span>
            </template>
            <template v-else-if="column.key === 'score'">
              <span v-if="record.score !== null" class="gc-row-score">{{ record.score }}</span>
              <span v-else class="gc-row-dash">—</span>
            </template>
            <template v-else-if="column.key === 'level'">
              <a-tag v-if="record.neg_level" :color="levelColor(record.neg_level)">
                {{ record.neg_level_label }}
              </a-tag>
              <span v-else class="gc-row-dash">—</span>
            </template>
            <template v-else-if="column.key === 'op'">
              <a-button type="link" size="small" @click.stop="openReport(record.recordId)">查看报告</a-button>
            </template>
          </template>
          <template #emptyText>
            <a-empty description="还没有体检记录:填好公司/品牌词,点「发起体检」开始第一次" />
          </template>
        </a-table>
      </SectionCard>
    </template>
  </div>
</template>

<script setup lang="ts">
// GEO 体检报告(admin 端:中心超管 / 节点代理)—— 售前模式,与 agent 端同构:
// 公司资料手填 + 运营方自有 AI 账号执行(走 /admin/metric-ops*)+ 不计费。
//
// 工作台(发起条 + 记录)⇄ 报告视图(页面内切换)两态;
// 报告视图为完整报告式布局(执行摘要/六维度/竞品/口碑定级/建议/两轨原始回答),
// PDF 走体检专属端点 /admin/geo-checkup/:id/export-pdf(不再用 metric 通用报告)。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { ArrowLeftOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import CheckupReportPanel from '@/components/geocheckup/CheckupReportPanel.vue'
import SectionCard from '@/components/SectionCard.vue'
import { geoCheckupApi, type GeoCheckupDetail, type GeoCheckupListItem, type GeoNegLevel } from '@/api/geoCheckup'
import { metricOpsApi } from '@/api/metricOps'
import { formatDateTimeMinute } from '@/utils/dateTime'

// ── 发起表单 ─────────────────────────────────────────────────
const brandName = ref('')
const industry = ref('')
const keywordCount = ref<number>(5)
const KW_OPTIONS = [1, 3, 5, 7, 10]
const running = ref(false)

function tryRun() {
  // 回车触发时仍走 popconfirm 的路径没有意义,直接提示用按钮(防误触双保险)。
  if (brandName.value.trim()) message.info('请点击「发起体检」按钮确认发起')
}

async function onRun() {
  const brand = brandName.value.trim()
  if (!brand) return
  running.value = true
  try {
    const { data } = await geoCheckupApi.run(brand, industry.value.trim(), keywordCount.value)
    message.success(`体检已发起:${(data.plan?.keywords || []).length} 条求推荐词 + 5 道负面探针,覆盖 ${(data.platforms || []).length} 个平台`)
    brandName.value = ''
    await loadRecords()
    if (data.checkup?.id) openReport(data.checkup.id)
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '发起体检失败')
  } finally {
    running.value = false
  }
}

// 报告的平台显示名称沿用运营方平台列表,账号管理已移到独立菜单。
const platformMap = ref<Record<string, string>>({})
async function loadPlatforms() {
  try {
    const { data } = await metricOpsApi.listPlatforms()
    platformMap.value = Object.fromEntries((data.items || []).map((p) => [p.code, p.name]))
  } catch {
    /* 平台列表加载失败不阻断报告:报告组件可回退平台编码。 */
  }
}

// ── 记录列表 ─────────────────────────────────────────────────
const LEVEL_COLOR: Record<GeoNegLevel, string> = { prevent: 'green', dilute: 'orange', counter: 'red' }
// 提成具名函数:模板插槽的 record 是 any,直接索引 Record 类型会 TS7053。
function levelColor(lv: unknown): string {
  return LEVEL_COLOR[lv as GeoNegLevel] || 'default'
}
const records = ref<GeoCheckupListItem[]>([])
const recordsLoading = ref(false)

const historyColumns = [
  { title: '时间', dataIndex: 'created_at', key: 'created_at', width: 150 },
  { title: '体检对象', key: 'brand', width: 220 },
  { title: '行业', dataIndex: 'industry', key: 'industry', width: 130 },
  { title: '状态', key: 'status', width: 150 },
  { title: '综合分', key: 'score', width: 90 },
  { title: '口碑定级', key: 'level', width: 110 },
  { title: '操作', key: 'op', width: 100 },
]
const historyRows = computed(() =>
  records.value.map((h) => ({
    rowKey: h.checkup.id,
    recordId: h.checkup.id,
    created_at: formatDateTimeMinute(h.checkup.created_at),
    brand_name: h.checkup.brand_name,
    industry: h.checkup.industry || '—',
    legacy: h.checkup.visibility_task_id === 0,
    status: h.status,
    progress: h.progress,
    task_missing: h.task_missing,
    // 综合分:优先体检综合报告的分(六维度加权);没有再落 metric 口碑任务分。
    score: h.status === 'done' ? (h.report_score ?? h.overall_score ?? null) : null,
    neg_level: h.neg_level,
    neg_level_label: h.neg_level_label || '',
  })),
)

type HistoryRow = { recordId: number }
function historyRowProps(r: HistoryRow) {
  return { onClick: () => openReport(r.recordId), style: 'cursor: pointer' }
}

async function loadRecords() {
  recordsLoading.value = true
  try {
    const { data } = await geoCheckupApi.list()
    records.value = data.items || []
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载体检记录失败')
  } finally {
    recordsLoading.value = false
  }
}

// ── 报告视图(选中记录 + 轮询) ─────────────────────────────────
const selectedId = ref<number | null>(null)
const detail = ref<GeoCheckupDetail | null>(null)
const detailLoading = ref(false)
let pollTimer: number | undefined

const statusTag = computed(() => {
  if (!detail.value) return null
  if (detail.value.task_missing) return { label: '任务已删', color: 'default' }
  switch (detail.value.status) {
    case 'done':
      return { label: '已完成', color: 'green' }
    case 'failed':
      return { label: '失败', color: 'red' }
    case 'running':
      return { label: '进行中', color: 'blue' }
    default:
      return detail.value.status ? { label: detail.value.status, color: 'blue' } : null
  }
})

// 重新生成:两轨终态 + 新版记录才可用(旧版单轨后端会 400)。
const canRegen = computed(() => {
  const d = detail.value
  if (!d?.checkup || d.checkup.visibility_task_id === 0) return false
  if (d.status !== 'done' && d.status !== 'failed') return false
  return d.report_status === 'done' || d.report_status === 'failed'
})

function stopPolling() {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer)
    pollTimer = undefined
  }
}

async function loadDetail(id: number) {
  detailLoading.value = true
  try {
    const { data } = await geoCheckupApi.get(id)
    // 轮询回包乱序防护:只接受当前选中记录的结果
    if (selectedId.value !== id) return
    detail.value = data
    stopPolling()
    const taskActive = data.checkup && !data.task_missing && data.status !== 'done' && data.status !== 'failed'
    const reportPending = data.status === 'done' && (data.report_status === 'generating' || data.report_status === '')
    if (taskActive || reportPending) {
      // 任务在跑或综合报告在后台生成:8s 轮询。
      pollTimer = window.setTimeout(() => void loadDetail(id), 8000)
    } else {
      // 到终态顺手刷新列表行的状态列
      void loadRecords()
    }
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载体检结果失败')
  } finally {
    detailLoading.value = false
  }
}

function openReport(id: number) {
  if (selectedId.value === id) return
  stopPolling()
  selectedId.value = id
  detail.value = null
  void loadDetail(id)
}

function backToWorkbench() {
  stopPolling()
  selectedId.value = null
  detail.value = null
  void loadRecords()
}

function refreshDetail() {
  if (selectedId.value) void loadDetail(selectedId.value)
}

// ── 重新生成综合报告 ─────────────────────────────────────────
const regenLoading = ref(false)
async function onRegenerate() {
  const rec = detail.value?.checkup
  if (!rec) return
  regenLoading.value = true
  try {
    await geoCheckupApi.regenerateReport(rec.id)
    message.success('已开始重新生成,约 1~2 分钟')
    refreshDetail()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '触发失败')
  } finally {
    regenLoading.value = false
  }
}

// ── 导出体检专属 PDF ─────────────────────────────────────────
const exporting = ref(false)
async function onExportPdf() {
  const rec = detail.value?.checkup
  if (!rec) return
  exporting.value = true
  try {
    const { data } = await geoCheckupApi.exportPdf(rec.id)
    const blob = new Blob([data], { type: 'application/pdf' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `GEO体检报告-${rec.brand_name}.pdf`
    a.click()
    URL.revokeObjectURL(url)
  } catch (e) {
    const err = e as { response?: { status?: number } }
    message.error(err.response?.status === 429 ? '导出过于频繁,请稍后再试' : '导出失败,请稍后再试')
  } finally {
    exporting.value = false
  }
}

onMounted(async () => {
  void loadPlatforms()
  await loadRecords()
})
onBeforeUnmount(stopPolling)
</script>

<style scoped>
.gc-mb {
  margin-bottom: 12px;
}
.gc-hint {
  margin-top: 8px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  line-height: 1.7;
}
/* 发起条 */
.gc-launch {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
  align-items: center;
}
.gc-launch-brand {
  max-width: 260px;
}
.gc-launch-ind {
  max-width: 200px;
}
.gc-launch-kw {
  display: flex;
  align-items: center;
  gap: 8px;
}
.gc-launch-kw-label {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  white-space: nowrap;
}

/* 记录表 */
.gc-row-brand {
  font-weight: 600;
}
.gc-row-legacy {
  margin-left: 6px;
  font-size: 11px;
  color: var(--g-text-3, #94a3b8);
  border: 1px solid var(--g-border-2, #eef1f6);
  border-radius: 4px;
  padding: 0 6px;
}
.gc-row-progress {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  min-width: 120px;
}
.gc-row-progress-bar {
  width: 72px;
  margin: 0;
}
.gc-row-score {
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.gc-row-dash {
  color: var(--g-text-3, #94a3b8);
}

/* 报告视图顶栏 */
.gc-report-bar {
  display: flex;
  align-items: center;
  gap: 14px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}
.gc-report-title {
  flex: 1;
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.gc-report-brand {
  font-size: 18px;
  font-weight: 700;
  color: var(--g-text-1, #0f172a);
}
.gc-report-ind {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
</style>
