<template>
  <div v-if="detail && detail.checkup" class="crp">
    <!-- ═ 任务全被删 ═ -->
    <a-card v-if="detail.task_missing" :bordered="false">
      <a-alert
        type="warning"
        show-icon
        message="体检任务已被删除"
        description="本次体检的执行任务不存在了(可能被清理);记录仍保留,可重新发起体检。"
      />
    </a-card>

    <!-- ═ 进行中:双轨进度 ═ -->
    <a-card v-else-if="isActive" :bordered="false">
      <div class="crp-running">
        <a-progress type="circle" :percent="detail.progress || 0" :size="72" />
        <div class="crp-running-main">
          <div class="crp-running-title">体检进行中 · {{ detail.checkup.brand_name }}</div>
          <div class="crp-tracks">
            <div v-if="detail.visibility" class="crp-track">
              <span class="crp-track-tag crp-track-tag--vis">曝光轨</span>
              <a-progress :percent="detail.visibility.progress" :show-info="false" size="small" class="crp-track-bar" />
              <span class="crp-track-note">{{ trackNote(detail.visibility) }}</span>
            </div>
            <div v-if="detail.reputation" class="crp-track">
              <span class="crp-track-tag crp-track-tag--rep">口碑轨</span>
              <a-progress :percent="detail.reputation.progress" :show-info="false" size="small" class="crp-track-bar" status="active" />
              <span class="crp-track-note">{{ trackNote(detail.reputation) }}</span>
            </div>
          </div>
          <div class="crp-hint">
            正在向各 AI 平台提问(曝光轨:求推荐搜索词;口碑轨:负面探针);可离开本页,回来自动刷新。
          </div>
        </div>
      </div>
    </a-card>

    <!-- ═ 全轨失败 ═ -->
    <a-card v-else-if="detail.status !== 'done'" :bordered="false">
      <a-alert
        type="warning"
        show-icon
        message="本次体检没有完成"
        description="两轨任务均未成功,结果不可用;可重新发起体检。若反复失败,请在「AI 账号管理」检查账号登录状态(活性检测)。"
      />
    </a-card>

    <!-- ═ 报告本体 ═ -->
    <template v-else>
      <!-- 执行摘要 -->
      <a-card :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">执行摘要</span></template>
        <template #extra>
          <span v-if="report" class="crp-gen-at">生成于 {{ formatDateTimeMinute(report.generated_at) }}</span>
        </template>

        <!-- 旧版单轨记录 -->
        <a-alert
          v-if="isLegacy"
          type="info"
          show-icon
          class="crp-mb"
          message="这是旧版单轨体检记录(仅口碑负面探针)"
          description="重新发起一次体检即可获得完整报告:曝光轨求推荐测试 + 六维度评分 + 竞品识别 + 综合分析。"
        />

        <div v-if="report" class="crp-exec">
          <div class="crp-score">
            <div class="crp-score-num">{{ report.overall_score }}<small>/100</small></div>
            <div class="crp-score-cap">AI 搜索综合得分</div>
            <span class="crp-lvl" :class="`crp-lvl--${report.neg_level}`">口碑 · {{ report.neg_level_label }}</span>
          </div>
          <div class="crp-exec-right">
            <div class="crp-headline">{{ report.summary.headline }}</div>
            <div v-if="report.summary.exposure_summary" class="crp-track-sum">
              <span class="crp-track-tag crp-track-tag--vis">曝光轨</span>
              <span>{{ report.summary.exposure_summary }}</span>
            </div>
            <div v-if="report.summary.reputation_summary" class="crp-track-sum">
              <span class="crp-track-tag crp-track-tag--rep">口碑轨</span>
              <span>{{ report.summary.reputation_summary }}</span>
            </div>
          </div>
        </div>
        <div v-if="report" class="crp-stats">
          <div v-for="s in statCards" :key="s.label" class="crp-stat">
            <div class="crp-stat-lb">{{ s.label }}</div>
            <div class="crp-stat-vl">{{ s.value }}</div>
          </div>
        </div>

        <!-- 报告生成态 -->
        <div v-if="!report && !isLegacy">
          <a-alert
            v-if="detail.report_status === 'failed'"
            type="error"
            show-icon
            message="综合报告生成失败"
            :description="(detail.report_error || '未知原因') + ';可点右上角「重新生成报告」重试。'"
          />
          <div v-else class="crp-generating">
            <a-spin />
            <div>
              <div class="crp-generating-title">综合报告生成中…</div>
              <div class="crp-hint">AI 正在综合两轨全部回答做六维度评估与竞品识别,通常 1~2 分钟,本页会自动刷新。</div>
            </div>
          </div>
        </div>
      </a-card>

      <!-- 行业与搜索意图 -->
      <a-card v-if="plan && (plan.industry_analysis || plan.search_patterns?.length)" :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">行业与搜索意图</span></template>
        <p v-if="plan.industry_analysis" class="crp-p">{{ plan.industry_analysis }}</p>
        <div v-if="plan.search_patterns?.length" class="crp-patterns">
          <a-tag v-for="p in plan.search_patterns" :key="p" color="blue">{{ p }}</a-tag>
        </div>
      </a-card>

      <!-- 综合表现评估 -->
      <a-card v-if="report?.dimensions?.length" :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">综合表现评估 · 六维度</span></template>
        <div v-for="d in report.dimensions" :key="d.name" class="crp-dim">
          <div class="crp-dim-row">
            <span class="crp-dim-name">{{ d.name }}</span>
            <div class="crp-dim-bar"><i :style="{ width: d.score + '%' }" :class="barClass(d.score)"></i></div>
            <span class="crp-dim-score">{{ d.score }}</span>
          </div>
          <div v-if="d.notes" class="crp-dim-notes">{{ d.notes }}</div>
        </div>
      </a-card>

      <!-- 竞品 -->
      <a-card v-if="report?.competitors?.length" :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">AI 回答中识别到的同业 / 竞品</span></template>
        <a-table
          size="small"
          :columns="competitorColumns"
          :data-source="report.competitors"
          :pagination="false"
          row-key="name"
        />
      </a-card>

      <!-- 口碑负面体检(三期定级) -->
      <a-card :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">口碑负面体检 · 三期定级</span></template>
        <div class="crp-grade" :class="`crp-grade--${detail.neg_level}`">
          <div class="crp-grade-lv">
            <div class="crp-grade-cap">负面等级</div>
            <div class="crp-grade-name">{{ detail.neg_level_label }}</div>
            <div class="crp-grade-sub">已答复 {{ detail.answered || 0 }} 条 · 严重 {{ negStrongCount }} / 轻 {{ negMildCount }}</div>
          </div>
          <div class="crp-grade-ad">
            <div class="crp-grade-cap">怎么打</div>
            <div>{{ detail.advice }}</div>
          </div>
        </div>
        <div class="crp-hint crp-mt">
          负面标记为机器扫描结果(宁可误报),{{ audience === 'agent' ? '谈单前' : '对外使用前' }}建议在下方「口碑轨原始回答」逐条人工复核。
        </div>
      </a-card>

      <!-- GEO 优化建议 -->
      <a-card v-if="report?.suggestions?.length" :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">GEO 优化建议</span></template>
        <ol class="crp-sugs">
          <li v-for="(s, i) in report.suggestions" :key="i">{{ s }}</li>
        </ol>
      </a-card>

      <!-- 综合分析正文 -->
      <a-card v-if="report?.summary_md" :bordered="false" class="crp-card">
        <template #title><span class="crp-sec">综合分析</span></template>
        <div class="crp-md" v-html="summaryHTML"></div>
      </a-card>

      <!-- 曝光轨逐词对照 -->
      <a-card v-if="detail.keywords?.length" :bordered="false" class="crp-card">
        <template #title>
          <span class="crp-sec">曝光轨 · 各平台原始回答</span>
        </template>
        <template #extra>
          <span class="crp-gen-at">求推荐搜索词(不含品牌名),测 AI 是否主动推荐</span>
        </template>
        <div v-for="kw in detail.keywords" :key="kw.keyword" class="crp-qa">
          <div class="crp-qa-title">
            「{{ kw.keyword }}」
            <a-tag :color="kw.mentioned ? 'success' : 'default'" class="crp-qa-tag">
              {{ kw.mentioned ? '✓ 有平台提及品牌' : '未提及品牌' }}
            </a-tag>
          </div>
          <AnswerGrid
            :items="kw.items"
            :brand="detail.checkup.brand_name"
            :show-mention="true"
            :shot-url-of="(it) => visShotURL(it)"
            :platform-name="platformName"
          />
        </div>
      </a-card>

      <!-- 口碑轨逐探针对照 -->
      <a-card v-if="detail.probes?.length" :bordered="false" class="crp-card">
        <template #title>
          <span class="crp-sec">口碑轨 · 各平台原始回答</span>
        </template>
        <template #extra>
          <span class="crp-gen-at">严格负面探针(带品牌名),测负面风险</span>
        </template>
        <div v-for="pb in detail.probes" :key="pb.question" class="crp-qa">
          <div class="crp-qa-title">「{{ pb.question }}」</div>
          <AnswerGrid
            :items="pb.items"
            :brand="detail.checkup.brand_name"
            :show-mention="false"
            :shot-url-of="(it) => repShotURL(it)"
            :platform-name="platformName"
          />
        </div>
      </a-card>
    </template>
  </div>
</template>

<script setup lang="ts">
// 体检报告面板:一份「售前可念」的报告式布局 —— 执行摘要(综合分大数字+定级+双轨结论
// +关键数字) → 行业意图 → 六维度 → 竞品 → 口碑定级 → 建议 → 综合分析 → 两轨原始回答。
// 数据全部来自 GET /geo-checkup/:id;进行中/失败/旧版单轨/报告生成中各有降级形态。
import { computed } from 'vue'
import type { GeoCheckupDetail, GeoTrack } from '@/api/geoCheckup'
import { geoCheckupApi } from '@/api/geoCheckup'
import { formatDateTimeMinute } from '@/utils/dateTime'
import AnswerGrid, { type AnswerItem } from './AnswerGrid.vue'
import { renderMd } from './mdRender'

const props = defineProps<{
  detail: GeoCheckupDetail | null
  platformMap: Record<string, string>
  audience: 'admin' | 'agent'
}>()

const detail = computed(() => props.detail)
const report = computed(() => props.detail?.report || null)
const plan = computed(() => props.detail?.plan || null)
const isActive = computed(() => {
  const s = props.detail?.status
  return s === 'running' || s === 'pending' || s === 'queued' || s === 'waiting_account' || s === 'analyzing'
})
const isLegacy = computed(() => !!props.detail?.checkup && !props.detail?.visibility && props.detail?.checkup.visibility_task_id === 0)

const negStrongCount = computed(() => (props.detail?.hits || []).filter((h) => h.strong?.length).length)
const negMildCount = computed(() => (props.detail?.hits || []).filter((h) => !h.strong?.length && h.mild?.length).length)

const statCards = computed(() => {
  const n = report.value?.key_numbers
  if (!n) return []
  return [
    { label: '覆盖 AI 平台', value: `${n.platforms} 个` },
    { label: '求推荐搜索词', value: `${n.keywords} 条` },
    { label: '曝光提及率', value: `${Math.round(n.mention_rate * 100)}%(${n.vis_mentioned}/${n.vis_answered})` },
    { label: '识别竞品', value: `${n.competitor_count} 个` },
    { label: '严重负面命中', value: `${n.neg_strong_count} 条` },
    { label: '轻负面命中', value: `${n.neg_mild_count} 条` },
  ]
})

const competitorColumns = [
  { title: '竞品 / 同业', dataIndex: 'name', key: 'name', width: 220 },
  { title: '提及次数', dataIndex: 'mentions_count', key: 'mentions_count', width: 100 },
  { title: '备注(在哪些搜索词下被提到、强弱)', dataIndex: 'notes', key: 'notes' },
]

const summaryHTML = computed(() =>
  report.value ? renderMd(report.value.summary_md, props.detail?.checkup?.brand_name || '') : '',
)

function trackNote(t: GeoTrack): string {
  if (t.missing) return '任务已删'
  const st: Record<string, string> = {
    pending: '待启动',
    queued: '排队中',
    waiting_account: '等待账号',
    running: '执行中',
    analyzing: '分析中',
    done: '已完成',
    failed: '已失败',
    cancelled: '已取消',
  }
  return `${st[t.status] || t.status} · 已答 ${t.answered}/${t.total || '?'}`
}

function barClass(score: number): string {
  if (score >= 70) return 'crp-bar--good'
  if (score >= 40) return 'crp-bar--mid'
  return 'crp-bar--low'
}

function platformName(code: string): string {
  return props.platformMap[code] || code
}

function visShotURL(it: AnswerItem): string {
  const taskId = props.detail?.visibility?.task_id || props.detail?.checkup?.visibility_task_id || 0
  return it.screenshot_file ? geoCheckupApi.screenshotURL(taskId, it.screenshot_file) : ''
}
function repShotURL(it: AnswerItem): string {
  const taskId = props.detail?.reputation?.task_id || props.detail?.checkup?.task_id || 0
  return it.screenshot_file ? geoCheckupApi.screenshotURL(taskId, it.screenshot_file) : ''
}

</script>

<style scoped>
.crp-card {
  margin-bottom: 12px;
}
.crp-sec {
  font-weight: 700;
}
.crp-mb {
  margin-bottom: 12px;
}
.crp-mt {
  margin-top: 10px;
}
.crp-p {
  margin: 0 0 8px;
  color: var(--g-text-2, #475569);
  line-height: 1.8;
}
.crp-hint {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  line-height: 1.7;
}
.crp-gen-at {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  font-weight: 400;
}

/* 进行中 */
.crp-running {
  display: flex;
  gap: 20px;
  align-items: center;
}
.crp-running-main {
  flex: 1;
  min-width: 0;
}
.crp-running-title {
  font-weight: 600;
  font-size: 15px;
  margin-bottom: 8px;
}
.crp-tracks {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 8px;
  max-width: 560px;
}
.crp-track {
  display: flex;
  align-items: center;
  gap: 10px;
}
.crp-track-bar {
  flex: 1;
  margin: 0;
}
.crp-track-note {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  white-space: nowrap;
}
.crp-track-tag {
  flex-shrink: 0;
  font-size: 11px;
  font-weight: 700;
  padding: 0 8px;
  border-radius: 4px;
  line-height: 20px;
}
.crp-track-tag--vis {
  background: #eff6ff;
  color: #1d4ed8;
  border: 1px solid #bfdbfe;
}
.crp-track-tag--rep {
  background: #fef2f2;
  color: #b91c1c;
  border: 1px solid #fecaca;
}

/* 执行摘要 */
.crp-exec {
  display: flex;
  gap: 24px;
  align-items: center;
}
.crp-score {
  min-width: 150px;
  text-align: center;
  flex-shrink: 0;
}
.crp-score-num {
  font-size: 46px;
  font-weight: 800;
  line-height: 1.1;
  color: var(--g-primary, #2f54eb);
  font-variant-numeric: tabular-nums;
}
.crp-score-num small {
  font-size: 15px;
  color: var(--g-text-3, #94a3b8);
  font-weight: 400;
}
.crp-score-cap {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  margin: 2px 0 8px;
}
.crp-lvl {
  display: inline-block;
  padding: 1px 12px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 700;
}
.crp-lvl--prevent {
  background: #f6ffed;
  color: #389e0d;
  border: 1px solid #b7eb8f;
}
.crp-lvl--dilute {
  background: #fff7e6;
  color: #d46b08;
  border: 1px solid #ffd591;
}
.crp-lvl--counter {
  background: #fff1f0;
  color: #cf1322;
  border: 1px solid #ffa39e;
}
.crp-exec-right {
  flex: 1;
  min-width: 0;
}
.crp-headline {
  font-size: 16px;
  font-weight: 700;
  line-height: 1.6;
  color: var(--g-text-1, #0f172a);
  margin-bottom: 10px;
}
.crp-track-sum {
  display: flex;
  gap: 10px;
  align-items: flex-start;
  margin-top: 6px;
  font-size: 13px;
  color: var(--g-text-2, #475569);
  line-height: 1.7;
}
.crp-track-sum .crp-track-tag {
  margin-top: 1px;
}
.crp-stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 8px;
  margin-top: 16px;
}
.crp-stat {
  border: 1px solid var(--g-border-2, #eef1f6);
  border-radius: 8px;
  padding: 8px 12px;
  background: var(--g-bg-2, #f8fafc);
}
.crp-stat-lb {
  font-size: 11px;
  color: var(--g-text-3, #94a3b8);
}
.crp-stat-vl {
  font-size: 15px;
  font-weight: 700;
  color: var(--g-text-1, #0f172a);
  margin-top: 2px;
  font-variant-numeric: tabular-nums;
}
.crp-generating {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 8px 0;
}
.crp-generating-title {
  font-weight: 600;
  margin-bottom: 2px;
}

/* 维度条 */
.crp-dim {
  margin-bottom: 10px;
}
.crp-dim-row {
  display: flex;
  align-items: center;
  gap: 12px;
}
.crp-dim-name {
  width: 100px;
  flex-shrink: 0;
  font-weight: 600;
  font-size: 13px;
  color: var(--g-text-1, #1e293b);
}
.crp-dim-bar {
  flex: 1;
  height: 10px;
  border-radius: 999px;
  background: var(--g-bg-3, #eef1f6);
  overflow: hidden;
}
.crp-dim-bar i {
  display: block;
  height: 100%;
  border-radius: 999px;
  transition: width 0.5s ease;
}
.crp-bar--good {
  background: #52c41a;
}
.crp-bar--mid {
  background: #faad14;
}
.crp-bar--low {
  background: #ff4d4f;
}
.crp-dim-score {
  width: 34px;
  text-align: right;
  font-weight: 700;
  color: var(--g-text-1, #0f172a);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.crp-dim-notes {
  margin: 3px 0 0 112px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  line-height: 1.6;
}

/* 口碑定级卡(沿用三期配色) */
.crp-grade {
  display: grid;
  grid-template-columns: 220px 1fr;
  gap: 16px;
  border-radius: 10px;
  padding: 16px;
  border: 1px solid transparent;
}
.crp-grade--prevent {
  background: #f6ffed;
  border-color: #d9f7be;
}
.crp-grade--dilute {
  background: #fff7e6;
  border-color: #ffd591;
}
.crp-grade--counter {
  background: #fff1f0;
  border-color: #ffa39e;
}
.crp-grade-cap {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  margin-bottom: 4px;
}
.crp-grade-name {
  font-size: 28px;
  font-weight: 700;
  line-height: 1.2;
}
.crp-grade--prevent .crp-grade-name {
  color: #389e0d;
}
.crp-grade--dilute .crp-grade-name {
  color: #d46b08;
}
.crp-grade--counter .crp-grade-name {
  color: #cf1322;
}
.crp-grade-sub {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-2, #64748b);
}
.crp-grade-ad {
  font-size: 13px;
  line-height: 1.7;
  color: var(--g-text-1, #1e293b);
}

/* 建议 */
.crp-sugs {
  margin: 0;
  padding-left: 20px;
}
.crp-sugs li {
  margin: 6px 0;
  color: var(--g-text-2, #475569);
  line-height: 1.7;
}

/* 综合分析 markdown */
.crp-md {
  color: var(--g-text-2, #475569);
  line-height: 1.8;
  font-size: 13px;
}
.crp-md :deep(h4) {
  font-size: 14px;
  margin: 12px 0 6px;
  color: var(--g-text-1, #0f172a);
}
.crp-md :deep(h5) {
  font-size: 13px;
  margin: 10px 0 4px;
  color: var(--g-text-1, #1e293b);
}
.crp-md :deep(p) {
  margin: 6px 0;
}
.crp-md :deep(ul),
.crp-md :deep(ol) {
  margin: 6px 0;
  padding-left: 20px;
}
.crp-md :deep(li) {
  margin: 3px 0;
}
.crp-md :deep(mark.gc-hl) {
  background: #fef08a;
  color: #713f12;
  font-weight: 600;
  padding: 0 2px;
  border-radius: 2px;
}

/* 逐问对照 */
.crp-qa {
  margin-bottom: 16px;
}
.crp-qa:last-child {
  margin-bottom: 0;
}
.crp-qa-title {
  font-weight: 700;
  font-size: 14px;
  color: var(--g-text-1, #0f172a);
  margin-bottom: 8px;
}
.crp-qa-tag {
  margin-left: 6px;
  font-weight: 400;
}

@media (max-width: 760px) {
  .crp-exec {
    flex-direction: column;
    align-items: stretch;
  }
  .crp-grade {
    grid-template-columns: 1fr;
  }
  .crp-dim-notes {
    margin-left: 0;
  }
}
</style>
