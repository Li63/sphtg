<template>
  <main class="sg-page g-page-stack" aria-labelledby="sg-title">
    <header class="page-head">
      <div>
        <h1 id="sg-title">站群发布</h1>
        <p>每个子站独立生成地域化文章。任务在后台持续执行，离开页面不会中断。</p>
      </div>
      <a-button :loading="refreshing" @click="refreshAll">
        <template #icon><ReloadOutlined /></template>
        刷新状态
      </a-button>
    </header>

    <div class="sr-live" role="status" aria-live="polite" aria-atomic="true">{{ liveMessage }}</div>

    <a-alert
      v-if="pageError"
      type="error"
      show-icon
      closable
      class="state-alert"
      :message="pageError"
      description="请检查网络后重试；已填写的发布内容不会丢失。"
      @close="pageError = ''"
    >
      <template #action><a-button size="small" @click="refreshAll">重新加载</a-button></template>
    </a-alert>

    <section class="ops-strip" aria-label="站群运行概览">
      <div class="ops-stat">
        <span>可用子站</span>
        <strong>{{ enabledSubsiteCount }}</strong>
      </div>
      <div class="ops-stat">
        <span>累计任务</span>
        <strong>{{ taskTotal }}</strong>
      </div>
      <div class="ops-stat">
        <span>执行中任务</span>
        <strong>{{ statValue('active_tasks') }}</strong>
      </div>
      <div class="ops-stat ops-stat--wide">
        <span>失败任务</span>
        <strong>{{ statValue('failed_tasks') }}</strong>
        <span class="ops-note">可打开任务详情定位失败阶段并重试</span>
      </div>
    </section>

    <section class="workspace" aria-label="发布任务工作区">
      <a-card :bordered="false" class="compose-card">
        <template #title>
          <span class="section-title">创建发布任务</span>
        </template>
        <template #extra>
          <span class="selection-count" aria-live="polite">已选 {{ selectedIds.length }} / {{ enabledSubsiteCount }}</span>
        </template>

        <a-form layout="vertical" class="publish-form" @submit.prevent="doPublish">
          <a-form-item label="核心关键词" required :validate-status="formErrors.keyword ? 'error' : ''" :help="formErrors.keyword">
            <a-input
              ref="keywordInputRef"
              v-model:value="form.keyword"
              maxlength="100"
              show-count
              placeholder="输入本次文章聚焦的关键词"
              @input="formErrors.keyword = ''"
            />
          </a-form-item>
          <a-form-item label="文章标题" extra="留空时按关键词和子站地域分别生成。">
            <a-input v-model:value="form.title" maxlength="200" placeholder="可选" />
          </a-form-item>
          <div class="form-grid">
            <a-form-item label="提示词模板" required :validate-status="formErrors.template ? 'error' : ''" :help="formErrors.template">
              <a-select
                v-model:value="form.prompt_template_id"
                :options="templateOpts"
                :loading="templatesLoading"
                placeholder="选择模板"
                @change="formErrors.template = ''"
              />
            </a-form-item>
            <a-form-item label="字数范围">
              <a-select v-model:value="form.word_count_range" :options="wordOpts" />
            </a-form-item>
          </div>
          <a-form-item label="分发策略">
            <a-radio-group v-model:value="form.strategy" class="strategy-group">
              <a-radio-button value="each">全部发布</a-radio-button>
              <a-radio-button value="round_robin">轮询一个</a-radio-button>
              <a-radio-button value="random">随机一个</a-radio-button>
            </a-radio-group>
            <p class="field-hint">{{ strategyHint }}</p>
          </a-form-item>

          <div class="subsite-picker">
            <div class="subsite-toolbar">
              <div>
                <span class="field-label">目标子站</span>
                <span class="field-helper">停用子站不可选择</span>
              </div>
              <a-space wrap>
                <a-input-search
                  v-model:value="subsiteKeyword"
                  allow-clear
                  size="small"
                  placeholder="筛选域名、地域或主站"
                  class="subsite-search"
                  aria-label="筛选目标子站"
                />
                <a-button size="small" :disabled="!enabledFilteredSubsites.length" @click="selectAllEnabled">全选当前筛选</a-button>
                <a-button size="small" :disabled="!selectedIds.length" @click="selectedIds = []">清空</a-button>
              </a-space>
            </div>
            <a-skeleton v-if="subsitesLoading" active :paragraph="{ rows: 3 }" />
            <a-empty
              v-else-if="subsites.length === 0"
              :image="simpleEmptyImg"
              description="尚未分配站群子站，请联系管理员分配并开通。"
              class="compact-empty"
            />
            <a-table
              v-else
              :columns="subCols"
              :data-source="filteredSubsites"
              :pagination="filteredSubsites.length > 8 ? { pageSize: 8, size: 'small', hideOnSinglePage: true } : false"
              :row-selection="rowSelection"
              :scroll="{ x: 620, y: 260 }"
              row-key="id"
              size="small"
              class="subsite-table"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'url'">
                  <a :href="externalUrl(record.subsite_url)" target="_blank" rel="noopener noreferrer" class="external-link">
                    {{ record.subsite_url }} <ExportOutlined aria-hidden="true" />
                  </a>
                </template>
                <template v-else-if="column.key === 'status'">
                  <a-badge :status="record.status === 1 ? 'success' : 'default'" :text="record.status === 1 ? '可用' : '停用'" />
                </template>
              </template>
            </a-table>
            <p v-if="formErrors.subsites" class="field-error" role="alert">{{ formErrors.subsites }}</p>
          </div>

          <div class="submit-row">
            <div class="submit-summary">
              <strong>{{ publishBtnText }}</strong>
              <span>创建后可在右侧查看每个子站的生成与推送阶段。</span>
            </div>
            <a-button type="primary" html-type="submit" :loading="publishing" :disabled="!enabledSubsiteCount">
              <template #icon><SendOutlined /></template>
              创建任务
            </a-button>
          </div>
        </a-form>
      </a-card>

      <a-card :bordered="false" class="task-card">
        <template #title>
          <span class="section-title">发布任务</span>
        </template>
        <template #extra>
          <a-select
            v-model:value="taskFilter"
            :options="taskFilterOpts"
            size="small"
            class="task-filter"
            aria-label="筛选任务状态"
            @change="onTaskFilterChange"
          />
        </template>

        <a-skeleton v-if="tasksLoading && !tasks.length" active :paragraph="{ rows: 6 }" />
        <a-result
          v-else-if="tasksError && !tasks.length"
          status="error"
          title="任务列表加载失败"
          :sub-title="tasksError"
          class="compact-result"
        >
          <template #extra><a-button @click="loadTasks">重新加载</a-button></template>
        </a-result>
        <a-empty
          v-else-if="filteredTasks.length === 0"
          :image="simpleEmptyImg"
          :description="taskFilter === 'all' ? '还没有发布任务' : '当前筛选条件下没有任务'"
          class="compact-empty task-empty"
        />
        <div v-else class="task-list" :aria-busy="tasksLoading">
          <button
            v-for="task in filteredTasks"
            :key="task.id"
            type="button"
            class="task-row"
            :class="{ 'task-row--active': selectedTaskId === task.id }"
            :aria-pressed="selectedTaskId === task.id"
            @click="selectTask(task.id)"
          >
            <div class="task-row-main">
              <div class="task-row-title">
                <span class="task-seq">{{ taskLabel(task) }}</span>
                <a-tag :color="statusMeta(task.status).color">{{ statusMeta(task.status).label }}</a-tag>
              </div>
              <strong>{{ task.keyword || '未命名关键词' }}</strong>
              <span class="task-time">{{ formatTime(task.created_at) }}</span>
            </div>
            <div class="task-progress" :aria-label="progressLabel(task)">
              <a-progress
                :percent="taskProgress(task)"
                :status="progressStatus(task.status)"
                :show-info="false"
                size="small"
              />
              <span>{{ task.success_count || 0 }} 成功 / {{ task.failed_count || 0 }} 失败 / {{ task.total_count || 0 }} 目标</span>
            </div>
          </button>
          <a-pagination
            v-if="taskTotal > taskPageSize"
            v-model:current="taskPage"
            :total="taskTotal"
            :page-size="taskPageSize"
            size="small"
            show-less-items
            class="task-pagination"
            @change="loadTasks"
          />
        </div>
      </a-card>
    </section>

    <a-card v-if="selectedTaskId" :bordered="false" class="detail-card" aria-labelledby="detail-title">
      <template #title>
        <div class="detail-title-wrap">
          <span id="detail-title" class="section-title">任务详情</span>
          <span v-if="selectedTask" class="detail-id">{{ taskLabel(selectedTask) }}</span>
        </div>
      </template>
      <template #extra>
        <a-space v-if="selectedTask">
          <a-popconfirm
            v-if="isActiveStatus(selectedTask.status)"
            title="确认取消该任务？正在生成或已发布的项目不会回滚。"
            ok-text="取消任务"
            cancel-text="继续执行"
            @confirm="cancelSelectedTask"
          >
            <a-button size="small" danger :loading="taskAction === 'cancel'">取消任务</a-button>
          </a-popconfirm>
          <a-button
            v-if="canRetryTask(selectedTask)"
            size="small"
            :loading="taskAction === 'retry'"
            @click="retrySelectedTask"
          >
            重试失败项
          </a-button>
          <a-button size="small" :loading="detailLoading" @click="loadTaskDetail">刷新详情</a-button>
        </a-space>
      </template>

      <a-skeleton v-if="detailLoading && !selectedTask" active :paragraph="{ rows: 5 }" />
      <a-result v-else-if="detailError && !selectedTask" status="error" title="任务详情加载失败" :sub-title="detailError">
        <template #extra><a-button @click="loadTaskDetail">重新加载</a-button></template>
      </a-result>
      <template v-else-if="selectedTask">
        <div class="detail-summary">
          <div><span>任务状态</span><strong>{{ statusMeta(selectedTask.status).label }}</strong></div>
          <div><span>分发策略</span><strong>{{ strategyLabel(selectedTask.strategy) }}</strong></div>
          <div><span>执行进度</span><strong>{{ taskProgress(selectedTask) }}%</strong></div>
          <div><span>创建时间</span><strong>{{ formatTime(selectedTask.created_at) }}</strong></div>
        </div>
        <a-alert
          v-if="taskFailure(selectedTask)"
          type="error"
          show-icon
          class="detail-error"
          message="任务执行遇到错误"
          :description="taskFailure(selectedTask)"
        />
        <a-alert
          v-if="detailError"
          type="warning"
          show-icon
          class="detail-error"
          message="详情刷新失败，当前显示上次成功加载的数据。"
          :description="detailError"
        />

        <a-table
          :columns="itemCols"
          :data-source="taskItems"
          :loading="detailLoading"
          :pagination="false"
          :scroll="{ x: 1120 }"
          row-key="id"
          size="small"
          class="item-table"
        >
          <template #emptyText>
            <a-empty :image="simpleEmptyImg" description="任务项目尚未创建" />
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'subsite'">
              <a :href="externalUrl(record.subsite_url)" target="_blank" rel="noopener noreferrer" class="external-link">
                {{ record.subsite_url }} <ExportOutlined aria-hidden="true" />
              </a>
              <span v-if="record.region_name" class="cell-sub">{{ record.region_name }}</span>
            </template>
            <template v-else-if="column.key === 'status'">
              <a-tag :color="statusMeta(record.status).color">{{ statusMeta(record.status).label }}</a-tag>
              <span class="cell-sub">{{ stageLabel(record.stage) }}</span>
            </template>
            <template v-else-if="column.key === 'attempts'">
              <span class="attempt-count" :title="`生成 ${record.generation_attempts || 0} 次，推送 ${record.publish_attempts || 0} 次`">
                {{ (record.generation_attempts || 0) + (record.publish_attempts || 0) }}
              </span>
            </template>
            <template v-else-if="column.key === 'error'">
              <span v-if="itemFailure(record)" class="failure-text" :title="itemFailure(record)">{{ itemFailure(record) }}</span>
              <span v-else class="muted">无</span>
            </template>
            <template v-else-if="column.key === 'links'">
              <a-space>
                <RouterLink v-if="record.article_id" :to="{ name: 'article-detail', params: { id: record.article_id } }">本地文章</RouterLink>
                <a
                  v-if="record.remote_page_url"
                  :href="externalUrl(record.remote_page_url)"
                  target="_blank"
                  rel="noopener noreferrer"
                >远端页面</a>
                <span v-if="!record.article_id && !record.remote_page_url" class="muted">待生成</span>
              </a-space>
            </template>
            <template v-else-if="column.key === 'action'">
              <a-button
                v-if="canRetryItem(record)"
                type="link"
                size="small"
                :loading="retryingItemId === record.id"
                @click="retryItem(record)"
              >重试</a-button>
              <span v-else class="muted">-</span>
            </template>
          </template>
        </a-table>
        <a-pagination
          v-if="itemTotal > itemPageSize"
          v-model:current="itemPage"
          :total="itemTotal"
          :page-size="itemPageSize"
          size="small"
          show-less-items
          class="item-pagination"
          @change="loadTaskDetail"
        />
      </template>
    </a-card>
  </main>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { Empty, message } from 'ant-design-vue'
import {
  ExportOutlined,
  ReloadOutlined,
  SendOutlined,
} from '@ant-design/icons-vue'
import {
  stationGroupApi,
  type PublishTask,
  type PublishTaskItem,
  type StationGroupStats,
  type Subsite,
} from '@/api/stationGroup'
import { promptsApi, promptOriginLabel } from '@/api/prompts'
import { formatDateTime } from '@/utils/dateTime'

const simpleEmptyImg = Empty.PRESENTED_IMAGE_SIMPLE
const ACTIVE_STATUSES = new Set(['pending', 'running', 'canceling'])
const TERMINAL_RETRY_STATUSES = new Set(['failed', 'partial_failed', 'canceled'])
const POLL_INTERVAL_MS = 6000

const subsites = ref<Subsite[]>([])
const selectedIds = ref<number[]>([])
const subsiteKeyword = ref('')
const stats = ref<StationGroupStats | null>(null)
const tasks = ref<PublishTask[]>([])
const taskItems = ref<PublishTaskItem[]>([])
const selectedTask = ref<PublishTask | null>(null)
const selectedTaskId = ref<number | null>(null)
const taskTotal = ref(0)
const taskPage = ref(1)
const taskPageSize = 10
const itemTotal = ref(0)
const itemPage = ref(1)
const itemPageSize = 20
const taskFilter = ref('all')

const subsitesLoading = ref(false)
const templatesLoading = ref(false)
const tasksLoading = ref(false)
const detailLoading = ref(false)
const refreshing = ref(false)
const publishing = ref(false)
const taskAction = ref<'' | 'cancel' | 'retry'>('')
const retryingItemId = ref<number | null>(null)
const pageError = ref('')
const tasksError = ref('')
const detailError = ref('')
const liveMessage = ref('')
const keywordInputRef = ref<{ focus?: () => void } | null>(null)
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollBusy = false

const templateOpts = ref<{ label: string; value: number }[]>([])
const wordOpts = [
  { label: '800-1200 字', value: '800-1200' },
  { label: '1200-1800 字', value: '1200-1800' },
  { label: '1800-2500 字', value: '1800-2500' },
]
const taskFilterOpts = [
  { label: '全部任务', value: 'all' },
  { label: '待执行', value: 'pending' },
  { label: '执行中', value: 'running' },
  { label: '取消中', value: 'canceling' },
  { label: '已成功', value: 'succeeded' },
  { label: '部分失败', value: 'partial_failed' },
  { label: '已失败', value: 'failed' },
  { label: '已取消', value: 'canceled' },
]

const form = reactive({
  keyword: '',
  title: '',
  prompt_template_id: undefined as number | undefined,
  word_count_range: '1200-1800',
  strategy: 'each' as 'each' | 'random' | 'round_robin',
})
const formErrors = reactive({ keyword: '', template: '', subsites: '' })

const subCols = [
  { title: '子站域名', key: 'url', dataIndex: 'subsite_url', width: 250, ellipsis: true },
  { title: '地域', dataIndex: 'region_name', width: 110 },
  { title: '主站', dataIndex: 'master_domain', width: 170, ellipsis: true },
  { title: '状态', key: 'status', width: 90 },
]
const itemCols = [
  { title: '目标子站', key: 'subsite', width: 250 },
  { title: '状态 / 阶段', key: 'status', width: 150 },
  { title: '尝试次数', key: 'attempts', width: 90, align: 'center' as const },
  { title: '失败原因', key: 'error', width: 310 },
  { title: '产物', key: 'links', width: 180 },
  { title: '操作', key: 'action', width: 90, fixed: 'right' as const },
]

const enabledSubsiteCount = computed(() => subsites.value.filter((s) => s.status === 1).length)
const filteredSubsites = computed(() => {
  const keyword = subsiteKeyword.value.trim().toLowerCase()
  if (!keyword) return subsites.value
  return subsites.value.filter((subsite) => [subsite.subsite_url, subsite.region_name, subsite.master_domain]
    .some((value) => value.toLowerCase().includes(keyword)))
})
const enabledFilteredSubsites = computed(() => filteredSubsites.value.filter((subsite) => subsite.status === 1))
const filteredTasks = computed(() => tasks.value)
const rowSelection = computed(() => ({
  selectedRowKeys: selectedIds.value,
  preserveSelectedRowKeys: true,
  onChange: (keys: (string | number)[]) => {
    selectedIds.value = keys.map(Number)
    formErrors.subsites = ''
  },
  getCheckboxProps: (record: Subsite) => ({ disabled: record.status !== 1, name: `subsite-${record.id}` }),
}))
const strategyHint = computed(() => {
  if (form.strategy === 'each') return '为每个已选子站分别生成并发布一篇地域化文章。'
  if (form.strategy === 'round_robin') return '从已选子站中按持久游标选择一个，连续任务会轮换目标。'
  return '从已选且可用的子站中随机选择一个。'
})
const publishBtnText = computed(() => {
  if (form.strategy === 'each') return `计划发布 ${selectedIds.value.length} 个子站`
  return `计划从 ${selectedIds.value.length} 个子站中选择 1 个`
})

function errorText(error: unknown, fallback: string): string {
  const err = error as { response?: { data?: { error?: string } }; message?: string }
  return err.response?.data?.error || err.message || fallback
}
function statValue(key: keyof StationGroupStats): number | string {
  const value = stats.value?.[key]
  return typeof value === 'number' ? value : '未提供'
}
const formatTime = (value?: string | null) => formatDateTime(value)
function externalUrl(value?: string): string {
  if (!value) return '#'
  const candidate = /^https?:\/\//i.test(value) ? value : `https://${value}`
  try {
    const parsed = new URL(candidate)
    return ['http:', 'https:'].includes(parsed.protocol) ? parsed.href : '#'
  } catch {
    return '#'
  }
}
function statusMeta(status?: string): { label: string; color: string } {
  const map: Record<string, { label: string; color: string }> = {
    pending: { label: '待执行', color: 'default' },
    running: { label: '执行中', color: 'processing' },
    retry: { label: '等待重试', color: 'orange' },
    canceling: { label: '取消中', color: 'orange' },
    succeeded: { label: '已成功', color: 'green' },
    partial_failed: { label: '部分失败', color: 'orange' },
    failed: { label: '已失败', color: 'red' },
    canceled: { label: '已取消', color: 'default' },
  }
  return map[status || ''] || { label: status || '未知', color: 'default' }
}
function stageLabel(stage?: string): string {
  const labels: Record<string, string> = {
    validate: '校验目标',
    generate: '生成文章',
    bill: '确认计费',
    ingest: '推送子站',
    finalize: '完成收口',
  }
  return labels[stage || ''] || stage || '等待处理'
}
function strategyLabel(strategy?: string): string {
  return strategy === 'each' ? '全部发布' : strategy === 'random' ? '随机一个' : strategy === 'round_robin' ? '轮询一个' : strategy || '-'
}
function isActiveStatus(status?: string): boolean {
  return ACTIVE_STATUSES.has(status || '')
}
function canRetryTask(task: PublishTask): boolean {
  return TERMINAL_RETRY_STATUSES.has(task.status) && (task.failed_count || 0) > 0
}
function canRetryItem(item: PublishTaskItem): boolean {
  return item.status === 'failed'
}
function taskLabel(task: PublishTask): string {
  return task.seq_no ? `任务 ${task.seq_no}` : `任务 #${task.id}`
}
function taskProgress(task: PublishTask): number {
  const target = task.total_count || 0
  if (!target) return task.status === 'succeeded' ? 100 : 0
  const processed = (task.success_count || 0) + (task.failed_count || 0) + (task.canceled_count || 0)
  return Math.max(0, Math.min(100, Math.round((processed / target) * 100)))
}
function progressLabel(task: PublishTask): string {
  return `${statusMeta(task.status).label}，完成 ${taskProgress(task)}%`
}
function progressStatus(status: string): 'normal' | 'active' | 'success' | 'exception' {
  if (status === 'succeeded') return 'success'
  if (status === 'failed') return 'exception'
  return isActiveStatus(status) ? 'active' : 'normal'
}
function taskFailure(task: PublishTask): string {
  if ((task.failed_count || 0) === 0) return ''
  return `${task.failed_count} 个目标执行失败，请查看下方明细并按需重试。`
}
function itemFailure(item: PublishTaskItem): string {
  const detail = item.error || ''
  return item.error_code && detail ? `${item.error_code}：${detail}` : detail || item.error_code || ''
}
function selectAllEnabled() {
  selectedIds.value = enabledFilteredSubsites.value.map((s) => s.id)
  formErrors.subsites = ''
}

let pendingCreateFingerprint = ''
let pendingCreateKey = ''
function createIdempotencyKey(): string {
  const fingerprint = JSON.stringify({
    subsite_ids: [...selectedIds.value].sort((a, b) => a - b),
    keyword: form.keyword.trim(),
    title: form.title.trim(),
    prompt_template_id: form.prompt_template_id || 0,
    word_count_range: form.word_count_range,
    strategy: form.strategy,
  })
  if (pendingCreateKey && pendingCreateFingerprint === fingerprint) return pendingCreateKey
  const uuid = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`
  pendingCreateFingerprint = fingerprint
  pendingCreateKey = `portal-station-task-${uuid}`
  return pendingCreateKey
}

async function loadSubsites() {
  subsitesLoading.value = true
  try {
    const { data } = await stationGroupApi.subsites()
    subsites.value = data.subsites || []
    const enabled = new Set(subsites.value.filter((s) => s.status === 1).map((s) => s.id))
    const kept = selectedIds.value.filter((id) => enabled.has(id))
    selectedIds.value = kept.length ? kept : [...enabled]
  } catch (error) {
    pageError.value = errorText(error, '子站列表加载失败')
  } finally {
    subsitesLoading.value = false
  }
}
async function loadTemplates() {
  templatesLoading.value = true
  try {
    const { data } = await promptsApi.list({ page_size: 200 })
    templateOpts.value = (data.items || [])
      .filter((template) => template.enabled === 1)
      .map((template) => ({ label: `${promptOriginLabel(template)} · ${template.name}`, value: template.id }))
    if (templateOpts.value.length && !form.prompt_template_id) form.prompt_template_id = templateOpts.value[0].value
  } catch (error) {
    pageError.value = errorText(error, '提示词模板加载失败')
  } finally {
    templatesLoading.value = false
  }
}
async function loadStats() {
  try {
    const { data } = await stationGroupApi.stats()
    stats.value = data.task_stats || null
  } catch {
    // stats 是辅助诊断，失败时保留子站与任务数据推导值，不阻断发布。
  }
}
function taskStatusQuery(): PublishTask['status'] | undefined {
  return taskFilter.value === 'all' ? undefined : taskFilter.value as PublishTask['status']
}
function onTaskFilterChange() {
  taskPage.value = 1
  loadTasks()
}
async function loadTasks(options: { silent?: boolean } = {}) {
  if (tasksLoading.value) return
  tasksLoading.value = true
  if (!options.silent) tasksError.value = ''
  try {
    const { data } = await stationGroupApi.tasks({ status: taskStatusQuery(), page: taskPage.value, page_size: taskPageSize })
    tasks.value = data.items || []
    taskTotal.value = data.total || 0
    tasksError.value = ''
    if (selectedTaskId.value) {
      const updated = tasks.value.find((task) => task.id === selectedTaskId.value)
      if (updated) selectedTask.value = { ...selectedTask.value, ...updated } as PublishTask
    }
  } catch (error) {
    tasksError.value = errorText(error, '任务列表加载失败')
  } finally {
    tasksLoading.value = false
  }
}
async function loadTaskDetail(options: { silent?: boolean } = {}) {
  if (!selectedTaskId.value || detailLoading.value) return
  detailLoading.value = true
  if (!options.silent) detailError.value = ''
  try {
    const { data } = await stationGroupApi.task(selectedTaskId.value, { page: itemPage.value, page_size: itemPageSize })
    selectedTask.value = data.task
    taskItems.value = data.items || []
    itemTotal.value = data.items_total || 0
    detailError.value = ''
  } catch (error) {
    detailError.value = errorText(error, '任务详情加载失败')
  } finally {
    detailLoading.value = false
  }
}
function selectTask(id: number) {
  if (selectedTaskId.value === id) return
  selectedTaskId.value = id
  selectedTask.value = tasks.value.find((task) => task.id === id) || null
  taskItems.value = []
  itemPage.value = 1
  loadTaskDetail()
}
function validateForm(): boolean {
  formErrors.keyword = form.keyword.trim() ? '' : '请填写核心关键词'
  formErrors.template = form.prompt_template_id ? '' : '请选择提示词模板'
  formErrors.subsites = selectedIds.value.length ? '' : '请至少选择一个可用子站'
  if (formErrors.keyword) keywordInputRef.value?.focus?.()
  return !formErrors.keyword && !formErrors.template && !formErrors.subsites
}
async function doPublish() {
  if (!validateForm()) return
  publishing.value = true
  try {
    const idempotencyKey = createIdempotencyKey()
    const { data } = await stationGroupApi.createTask({
      subsite_ids: selectedIds.value,
      strategy: form.strategy,
      prompt_template_id: form.prompt_template_id || 0,
      keyword: form.keyword.trim(),
      title: form.title.trim(),
      word_count_range: form.word_count_range,
    }, idempotencyKey)
    const task = data.task
    pendingCreateFingerprint = ''
    pendingCreateKey = ''
    message.success(data.reused ? '已返回同一发布任务' : '发布任务已创建，将在后台继续执行')
    liveMessage.value = `${taskLabel(task)}已创建，当前状态${statusMeta(task.status).label}`
    form.keyword = ''
    form.title = ''
    taskPage.value = 1
    await loadTasks({ silent: true })
    selectTask(task.id)
    schedulePoll(true)
  } catch (error) {
    pageError.value = errorText(error, '发布任务创建失败')
  } finally {
    publishing.value = false
  }
}
async function cancelSelectedTask() {
  if (!selectedTaskId.value) return
  taskAction.value = 'cancel'
  try {
    await stationGroupApi.cancelTask(selectedTaskId.value)
    message.success('已提交取消请求')
    liveMessage.value = '任务取消请求已提交'
    await Promise.all([loadTasks({ silent: true }), loadTaskDetail({ silent: true })])
    schedulePoll(true)
  } catch (error) {
    detailError.value = errorText(error, '取消任务失败，请稍后重试。')
  } finally {
    taskAction.value = ''
  }
}
async function retrySelectedTask() {
  if (!selectedTaskId.value) return
  taskAction.value = 'retry'
  try {
    await stationGroupApi.retryTask(selectedTaskId.value)
    message.success('失败项目已重新入队')
    liveMessage.value = '任务失败项目已重新入队'
    await Promise.all([loadTasks({ silent: true }), loadTaskDetail({ silent: true })])
    schedulePoll(true)
  } catch (error) {
    detailError.value = errorText(error, '重试任务失败，请稍后再试。')
  } finally {
    taskAction.value = ''
  }
}
async function retryItem(item: PublishTaskItem) {
  if (!selectedTaskId.value) return
  retryingItemId.value = item.id
  try {
    await stationGroupApi.retryItem(selectedTaskId.value, item.id)
    message.success('该子站已重新入队')
    liveMessage.value = `${item.subsite_url}已重新入队`
    await Promise.all([loadTasks({ silent: true }), loadTaskDetail({ silent: true })])
    schedulePoll(true)
  } catch (error) {
    detailError.value = errorText(error, '该子站重新入队失败，请稍后再试。')
  } finally {
    retryingItemId.value = null
  }
}
async function refreshAll() {
  refreshing.value = true
  pageError.value = ''
  try {
    await Promise.all([loadSubsites(), loadTemplates(), loadStats(), loadTasks()])
    if (selectedTaskId.value) await loadTaskDetail()
  } finally {
    refreshing.value = false
    schedulePoll()
  }
}

function shouldPoll(): boolean {
  return tasks.value.some((task) => isActiveStatus(task.status)) || !!(selectedTask.value && isActiveStatus(selectedTask.value.status))
}
function schedulePoll(force = false) {
  if (pollTimer) clearTimeout(pollTimer)
  pollTimer = null
  if (!force && !shouldPoll()) return
  pollTimer = setTimeout(runPoll, POLL_INTERVAL_MS)
}
async function runPoll() {
  if (pollBusy || document.hidden) {
    schedulePoll(true)
    return
  }
  pollBusy = true
  try {
    await Promise.all([
      loadTasks({ silent: true }),
      selectedTaskId.value ? loadTaskDetail({ silent: true }) : Promise.resolve(),
      loadStats(),
    ])
  } finally {
    pollBusy = false
    schedulePoll()
  }
}
function onVisibilityChange() {
  if (!document.hidden && shouldPoll()) {
    if (pollTimer) clearTimeout(pollTimer)
    pollTimer = setTimeout(runPoll, 150)
  }
}

onMounted(async () => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  await Promise.allSettled([loadSubsites(), loadTemplates(), loadStats(), loadTasks()])
  schedulePoll()
})
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (pollTimer) clearTimeout(pollTimer)
})
</script>

<style scoped>
.sg-page { display: flex; flex-direction: column; gap: var(--g-space-4, 16px); padding: 4px; color: var(--g-text-1, #0f172a); }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; }
.page-head h1 { margin: 0; font-size: var(--g-fs-xl, 22px); line-height: 1.3; }
.page-head p { max-width: 720px; margin: 5px 0 0; color: var(--g-text-3, #64748b); font-size: var(--g-fs-sm, 13px); line-height: 1.55; }
.sr-live { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
.state-alert { border-radius: var(--g-radius-md, 10px); }
.ops-strip { display: grid; grid-template-columns: repeat(3, minmax(120px, 0.7fr)) minmax(210px, 1.5fr); background: var(--g-bg-card, #fff); border: 1px solid var(--g-border, #e2e8f0); border-radius: var(--g-radius-lg, 14px); box-shadow: var(--g-shadow-xs, 0 1px 2px rgba(15, 23, 42, 0.04)); }
.ops-stat { min-width: 0; display: flex; align-items: baseline; gap: 10px; padding: 13px 16px; border-right: 1px solid var(--g-border-light, #f1f5f9); }
.ops-stat:last-child { border-right: 0; }
.ops-stat span { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); white-space: nowrap; }
.ops-stat strong { font-size: 18px; font-variant-numeric: tabular-nums; }
.ops-note { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.workspace { display: grid; grid-template-columns: minmax(0, 1.55fr) minmax(340px, 0.85fr); gap: var(--g-space-4, 16px); align-items: start; }
.compose-card, .task-card, .detail-card { min-width: 0; }
.section-title { font-size: var(--g-fs-md, 15px); font-weight: 600; }
.selection-count, .detail-id { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); font-variant-numeric: tabular-nums; }
.publish-form { max-width: none; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.strategy-group { display: flex; flex-wrap: wrap; }
.field-hint, .field-helper { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.field-hint { margin: 7px 0 0; }
.subsite-picker { margin-top: 2px; border: 1px solid var(--g-border, #e2e8f0); border-radius: var(--g-radius-md, 10px); overflow: hidden; }
.subsite-toolbar { min-height: 48px; display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 8px 12px; background: var(--g-bg-subtle, #f8fafc); border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
.field-label { margin-right: 8px; font-weight: 600; }
.subsite-search { width: 220px; }
.subsite-table :deep(.ant-table-container) { border-radius: 0; }
.external-link { color: var(--g-primary, #1e40af); }
.external-link:hover { color: var(--g-primary-hover, #2563eb); text-decoration: underline; }
.field-error { margin: 0; padding: 8px 12px; color: var(--g-danger, #dc2626); font-size: var(--g-fs-xs, 12px); background: var(--g-danger-bg, #fee2e2); }
.submit-row { display: flex; align-items: center; justify-content: space-between; gap: 16px; margin-top: 16px; }
.submit-summary { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.submit-summary strong { font-size: var(--g-fs-sm, 13px); }
.submit-summary span { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.task-filter { width: 112px; }
.task-list { display: flex; flex-direction: column; gap: 6px; }
.task-row { width: 100%; display: grid; grid-template-columns: minmax(0, 1fr) 145px; gap: 12px; padding: 10px 11px; color: inherit; text-align: left; background: transparent; border: 1px solid transparent; border-radius: var(--g-radius-md, 10px); cursor: pointer; transition: background var(--g-trans-fast, 0.12s), border-color var(--g-trans-fast, 0.12s); }
.task-row:hover { background: var(--g-bg-hover, #f1f5f9); }
.task-row:focus-visible { outline: 2px solid var(--g-primary, #1e40af); outline-offset: 2px; }
.task-row--active { background: var(--g-primary-bg-2, #eff6ff); border-color: var(--g-primary-border, #bfdbfe); }
.task-row-main { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.task-row-title { display: flex; align-items: center; gap: 6px; }
.task-row-title :deep(.ant-tag) { margin: 0; }
.task-seq, .task-time { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); font-variant-numeric: tabular-nums; }
.task-row-main > strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--g-fs-sm, 13px); }
.task-progress { align-self: center; min-width: 0; }
.task-progress span { display: block; margin-top: 3px; color: var(--g-text-3, #64748b); font-size: 11px; text-align: right; font-variant-numeric: tabular-nums; }
.task-pagination, .item-pagination { display: flex; justify-content: flex-end; margin-top: 12px; }
.compact-empty { margin: 0; padding: 24px 12px; }
.task-empty { padding: 48px 12px; }
.compact-result { padding: 24px 8px; }
.detail-title-wrap { display: flex; align-items: baseline; gap: 10px; }
.detail-summary { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); margin-bottom: 14px; border: 1px solid var(--g-border, #e2e8f0); border-radius: var(--g-radius-md, 10px); }
.detail-summary > div { min-width: 0; display: flex; flex-direction: column; gap: 3px; padding: 10px 12px; border-right: 1px solid var(--g-border-light, #f1f5f9); }
.detail-summary > div:last-child { border-right: 0; }
.detail-summary span { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.detail-summary strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--g-fs-sm, 13px); font-variant-numeric: tabular-nums; }
.detail-error { margin-bottom: 12px; }
.cell-sub { display: block; margin-top: 3px; color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.attempt-count { font-variant-numeric: tabular-nums; }
.failure-text { display: -webkit-box; overflow: hidden; color: var(--g-danger, #dc2626); font-size: var(--g-fs-xs, 12px); line-height: 1.45; -webkit-box-orient: vertical; -webkit-line-clamp: 2; }
.muted { color: var(--g-text-3, #64748b); }

@media (max-width: 1080px) {
  .workspace { grid-template-columns: 1fr; }
  .task-row { grid-template-columns: minmax(0, 1fr) minmax(150px, 0.45fr); }
}
@media (max-width: 760px) {
  .sg-page { padding: 0; }
  .page-head { align-items: stretch; flex-direction: column; }
  .page-head > .ant-btn { align-self: flex-start; min-height: 44px; }
  .ops-strip { grid-template-columns: 1fr 1fr; }
  .ops-stat { min-height: 54px; border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
  .ops-stat:nth-child(2) { border-right: 0; }
  .ops-stat:nth-child(3), .ops-stat:nth-child(4) { border-bottom: 0; }
  .ops-stat--wide { flex-wrap: wrap; }
  .form-grid { grid-template-columns: 1fr; gap: 0; }
  .subsite-toolbar, .submit-row { align-items: stretch; flex-direction: column; }
  .subsite-search { width: 100%; }
  .submit-row > .ant-btn { min-height: 44px; }
  .task-row { grid-template-columns: 1fr; }
  .task-progress span { text-align: left; }
  .detail-summary { grid-template-columns: 1fr 1fr; }
  .detail-summary > div:nth-child(2) { border-right: 0; }
  .detail-summary > div:nth-child(-n+2) { border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
}
@media (max-width: 480px) {
  .ops-strip, .detail-summary { grid-template-columns: 1fr; }
  .ops-stat, .ops-stat:nth-child(2), .ops-stat:nth-child(3), .ops-stat:nth-child(4), .detail-summary > div, .detail-summary > div:nth-child(2) { border-right: 0; border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
  .ops-stat:last-child, .detail-summary > div:last-child { border-bottom: 0; }
  .strategy-group { display: grid; grid-template-columns: 1fr; width: 100%; }
  .strategy-group :deep(.ant-radio-button-wrapper) { min-height: 44px; display: flex; align-items: center; justify-content: center; border-left-width: 1px; border-radius: 0; }
  .strategy-group :deep(.ant-radio-button-wrapper:first-child) { border-radius: var(--g-radius-sm, 6px) var(--g-radius-sm, 6px) 0 0; }
  .strategy-group :deep(.ant-radio-button-wrapper:last-child) { border-radius: 0 0 var(--g-radius-sm, 6px) var(--g-radius-sm, 6px); }
}
@media (prefers-reduced-motion: reduce) {
  .task-row, .external-link { transition: none; }
}
</style>
