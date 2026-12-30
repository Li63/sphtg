<template>
  <div class="page">
    <PageHeader title="审核中心" description="处理名下企业提交的认证、投放与自动任务；平台管理员仍可代审。" eyebrow="REVIEW QUEUE" />

    <SectionCard flush><a-tabs v-model:activeKey="activeTab" class="review-tabs" @change="onTabChange">
      <!-- 1) 企业认证 -->
      <a-tab-pane key="cert">
        <template #tab>
          <a-badge :count="counts.cert" :offset="[8, -2]">
            <span>企业认证</span>
          </a-badge>
        </template>

        <a-table
          :columns="certCols"
          :data-source="certRows"
          :loading="certLoading"
          row-key="id"
          size="middle"
          :scroll="{ x: 720 }"
          :pagination="certPagination"
        >
          <template #emptyText><a-empty description="暂无待审认证" /></template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <span class="name-link">{{ record.display_name || record.name }}</span>
            </template>
            <template v-else-if="column.key === 'submitted_at'">
              <span class="muted">{{ formatDateTime(record.cert_submitted_at || record.created_at) }}</span>
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-space :size="4">
                <a-button type="link" size="small" @click="openCertMaterial(record)">查看材料</a-button>
                <a-button type="link" size="small" @click="approveCert(record)">通过</a-button>
                <a-button type="link" size="small" danger @click="openRejectCert(record)">驳回</a-button>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-tab-pane>

      <!-- 2) 媒体广场投放 -->
      <a-tab-pane key="media">
        <template #tab>
          <a-badge :count="counts.media" :offset="[8, -2]">
            <span>媒体广场投放</span>
          </a-badge>
        </template>

        <div class="toolbar">
          <a-space>
            <a-button :disabled="!mediaSelected.length" @click="batchMedia('approved')">
              批量通过{{ mediaSelected.length ? `(${mediaSelected.length})` : '' }}
            </a-button>
            <a-button :disabled="!mediaSelected.length" danger @click="openBatchReject('media')">
              批量驳回{{ mediaSelected.length ? `(${mediaSelected.length})` : '' }}
            </a-button>
          </a-space>
        </div>

        <a-table
          :columns="mediaCols"
          :data-source="mediaRows"
          :loading="mediaLoading"
          row-key="id"
          size="middle"
          :scroll="{ x: 760 }"
          :row-selection="mediaRowSelection"
          :pagination="mediaPagination"
          @change="onMediaTableChange"
        >
          <template #emptyText><a-empty description="暂无待审投放" /></template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'article'">
              <span class="name-link">{{ record.article_title || `文章 #${record.article_id}` }}</span>
            </template>
            <template v-else-if="column.key === 'tenant_id'">
              <span class="muted">企业 #{{ record.tenant_id }}</span>
            </template>
            <template v-else-if="column.key === 'created_at'">
              <span class="muted">{{ formatDateTime(record.created_at) }}</span>
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-space :size="4">
                <a-button type="link" size="small" @click="approveMedia(record)">通过</a-button>
                <a-button type="link" size="small" danger @click="openRejectMedia(record)">驳回</a-button>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-tab-pane>

      <!-- 3) 自动任务模板 -->
      <a-tab-pane key="automation">
        <template #tab>
          <a-badge :count="counts.automation" :offset="[8, -2]">
            <span>自动任务模板</span>
          </a-badge>
        </template>

        <div class="toolbar">
          <a-space>
            <a-button :disabled="!autoSelected.length" @click="batchAuto('approved')">
              批量通过{{ autoSelected.length ? `(${autoSelected.length})` : '' }}
            </a-button>
            <a-button :disabled="!autoSelected.length" danger @click="openBatchReject('automation')">
              批量驳回{{ autoSelected.length ? `(${autoSelected.length})` : '' }}
            </a-button>
          </a-space>
        </div>

        <a-table
          :columns="autoCols"
          :data-source="autoRows"
          :loading="autoLoading"
          row-key="id"
          size="middle"
          :scroll="{ x: 880 }"
          :row-selection="autoRowSelection"
          :pagination="autoPagination"
          @change="onAutoTableChange"
        >
          <template #emptyText><a-empty description="暂无待审模板" /></template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <span class="name-link">{{ record.name }}</span>
            </template>
            <template v-else-if="column.key === 'description'">
              <span class="muted">{{ record.description || '—' }}</span>
            </template>
            <template v-else-if="column.key === 'schedule_cron'">
              <a-tag v-if="record.schedule_cron">{{ record.schedule_cron }}</a-tag>
              <span v-else class="muted">—</span>
            </template>
            <template v-else-if="column.key === 'org'">
              <span class="muted">{{ orgLabel(record.tenant_id) }}</span>
            </template>
            <template v-else-if="column.key === 'created_at'">
              <span class="muted">{{ formatDateTime(record.created_at) }}</span>
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-space :size="4">
                <a-button type="link" size="small" @click="openAutoDetail(record)">任务内容</a-button>
                <a-button type="link" size="small" @click="approveAuto(record)">通过</a-button>
                <a-button type="link" size="small" danger @click="openRejectAuto(record)">驳回</a-button>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-tab-pane>
    </a-tabs></SectionCard>

    <!-- 查看认证材料 -->
    <a-modal v-model:open="materialOpen" :title="`认证材料 ·「${materialTitle}」`" :footer="null" width="640px">
      <a-spin :spinning="materialLoading">
        <a-descriptions v-if="materialItems.length" bordered :column="1" size="small">
          <a-descriptions-item v-for="item in materialItems" :key="item.label" :label="item.label">
            {{ item.value }}
          </a-descriptions-item>
        </a-descriptions>
        <a-empty v-else-if="!materialLoading" description="未提交认证材料" />
      </a-spin>
    </a-modal>

    <!-- 查看任务内容(只读) -->
    <a-modal v-model:open="autoDetailOpen" title="任务内容" :footer="null" width="720px">
      <a-descriptions v-if="autoDetailTarget" :column="2" size="small" bordered>
        <a-descriptions-item
          v-for="it in taskConfigItems(autoDetailTarget)"
          :key="it.label"
          :label="it.label"
          :span="it.span || 1">
          {{ it.value }}
        </a-descriptions-item>
      </a-descriptions>
    </a-modal>

    <!-- 驳回(必填理由) -->
    <a-modal
      v-model:open="rejectOpen"
      :title="rejectTitle"
      :confirm-loading="rejectSubmitting"
      ok-text="确认驳回"
      ok-type="danger"
      @ok="doReject"
    >
      <a-form layout="vertical">
        <a-form-item label="驳回原因(必填)" required>
          <a-textarea
            v-model:value="rejectNote"
            :rows="4"
            :maxlength="300"
            show-count
            placeholder="请填写驳回原因,提交方将看到该说明"
          />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import type { TablePaginationConfig } from 'ant-design-vue'
import { reviewApi, type ReviewTemplate, type MediaOrder, type PendingCounts } from '@/api/review'
import { agentApi, type Customer } from '@/api/agent'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

type Decision = 'approved' | 'rejected'
type RejectKind = 'cert' | 'media' | 'automation'

const activeTab = ref<'cert' | 'media' | 'automation'>('cert')
const counts = reactive<PendingCounts>({ cert: 0, automation: 0, media: 0, total: 0 })

function errMsg(e: unknown, fallback: string): string {
  return (e as { response?: { data?: { error?: string } } }).response?.data?.error || fallback
}

async function loadCounts() {
  try {
    const { data } = await reviewApi.pendingCounts()
    Object.assign(counts, data)
  } catch {
    /* 角标拉取失败不阻塞页面 */
  }
}

// ── 1) 企业认证(客户端过滤 pending)──────────────────────────
const certRows = ref<Customer[]>([])
const certLoading = ref(false)
const certCols = [
  { title: '企业名称', dataIndex: 'name', key: 'name' },
  { title: '提交时间', dataIndex: 'submitted_at', key: 'submitted_at', width: 200 },
  { title: '操作', key: 'actions', width: 220, fixed: 'right' },
]
const certPagination = computed<TablePaginationConfig>(() => ({
  pageSize: 20,
  showTotal: (t: number) => `共 ${t} 家待审`,
}))

async function loadCert() {
  certLoading.value = true
  try {
    const { data } = await agentApi.listCustomers({ page_size: 200 })
    certRows.value = (data.items || []).filter((c) => c.cert_status === 'pending')
  } finally {
    certLoading.value = false
  }
}

async function approveCert(r: Customer) {
  try {
    await agentApi.reviewCustomerCert(r.id, 'approved', '')
    message.success('认证已通过')
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  }
}

// 查看材料
const materialOpen = ref(false)
const materialLoading = ref(false)
const materialTitle = ref('')
const materialItems = ref<{ label: string; value: string }[]>([])

function stringifyVal(v: unknown): string {
  if (v === null || v === undefined || v === '') return '—'
  if (typeof v === 'object') {
    try {
      return JSON.stringify(v)
    } catch {
      return String(v)
    }
  }
  return String(v)
}

async function openCertMaterial(r: Customer) {
  materialTitle.value = r.display_name || r.name
  materialItems.value = []
  materialLoading.value = true
  materialOpen.value = true
  try {
    const { data } = await agentApi.getCustomer(r.id)
    const payload = data.cert_payload
    if (payload && typeof payload === 'object') {
      materialItems.value = Object.entries(payload).map(([k, v]) => ({ label: k, value: stringifyVal(v) }))
    }
  } catch (e) {
    message.error(errMsg(e, '材料加载失败'))
  } finally {
    materialLoading.value = false
  }
}

// ── 2) 媒体广场投放(真分页 + 多选)──────────────────────────
const mediaRows = ref<MediaOrder[]>([])
const mediaLoading = ref(false)
const mediaPage = ref(1)
const mediaPageSize = ref(20)
const mediaTotal = ref(0)
const mediaSelected = ref<number[]>([])
const mediaCols = [
  { title: '文章标题', dataIndex: 'article', key: 'article' },
  { title: '企业', dataIndex: 'tenant_id', key: 'tenant_id', width: 140 },
  { title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 180 },
  { title: '操作', key: 'actions', width: 160, fixed: 'right' },
]
const mediaPagination = computed<TablePaginationConfig>(() => ({
  current: mediaPage.value,
  pageSize: mediaPageSize.value,
  total: mediaTotal.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条待审`,
}))
const mediaRowSelection = computed(() => ({
  selectedRowKeys: mediaSelected.value,
  onChange: (keys: (string | number)[]) => {
    mediaSelected.value = keys.map((k) => Number(k))
  },
}))

async function loadMedia() {
  mediaLoading.value = true
  try {
    const { data } = await reviewApi.listMedia({
      review_status: 'pending',
      page: mediaPage.value,
      page_size: mediaPageSize.value,
    })
    mediaRows.value = data.items || []
    mediaTotal.value = data.total || 0
  } finally {
    mediaLoading.value = false
  }
}
function onMediaTableChange(pag: TablePaginationConfig) {
  mediaPage.value = pag.current || 1
  mediaPageSize.value = pag.pageSize || 20
  loadMedia()
}

async function approveMedia(r: MediaOrder) {
  try {
    await reviewApi.reviewMedia(r.id, 'approved', '')
    message.success('投放已通过')
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  }
}
async function batchMedia(decision: Decision) {
  if (!mediaSelected.value.length) return
  try {
    await reviewApi.batchMedia([...mediaSelected.value], decision, '')
    message.success(`已批量${decision === 'approved' ? '通过' : '驳回'} ${mediaSelected.value.length} 条`)
    mediaSelected.value = []
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '批量操作失败'))
  }
}

// ── 3) 自动任务模板(真分页 + 多选)──────────────────────────
const autoRows = ref<ReviewTemplate[]>([])
const autoLoading = ref(false)
const autoPage = ref(1)
const autoPageSize = ref(20)
const autoTotal = ref(0)
const autoSelected = ref<number[]>([])
const autoCols = [
  { title: '模板名称', dataIndex: 'name', key: 'name' },
  { title: '描述', dataIndex: 'description', key: 'description' },
  { title: '执行周期', dataIndex: 'schedule_cron', key: 'schedule_cron', width: 160 },
  { title: '企业', key: 'org', width: 200 },
  { title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 180 },
  { title: '操作', key: 'actions', width: 220, fixed: 'right' },
]
// 企业 tenant_id → 企业展示名;命中显示企业名(#ID),未命中只显示 企业 #ID
const autoTenantNames = ref<Record<number, string>>({})
function orgLabel(tenantId: number): string {
  const name = autoTenantNames.value[tenantId]
  return name ? `${name}（#${tenantId}）` : `企业 #${tenantId}`
}
const autoPagination = computed<TablePaginationConfig>(() => ({
  current: autoPage.value,
  pageSize: autoPageSize.value,
  total: autoTotal.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条待审`,
}))
const autoRowSelection = computed(() => ({
  selectedRowKeys: autoSelected.value,
  onChange: (keys: (string | number)[]) => {
    autoSelected.value = keys.map((k) => Number(k))
  },
}))

async function loadAuto() {
  autoLoading.value = true
  try {
    const { data } = await reviewApi.listAutomation({
      review_status: 'pending',
      page: autoPage.value,
      page_size: autoPageSize.value,
    })
    autoRows.value = data.items || []
    autoTotal.value = data.total || 0
    autoTenantNames.value = data.tenant_names || {}
  } finally {
    autoLoading.value = false
  }
}
function onAutoTableChange(pag: TablePaginationConfig) {
  autoPage.value = pag.current || 1
  autoPageSize.value = pag.pageSize || 20
  loadAuto()
}

// 查看任务内容(只读结构化面板)
const autoDetailOpen = ref(false)
const autoDetailTarget = ref<ReviewTemplate | null>(null)
function openAutoDetail(r: ReviewTemplate) {
  autoDetailTarget.value = r
  autoDetailOpen.value = true
}
function formatMediaSquare(ms: ReviewTemplate['media_square']): string {
  if (!ms || !ms.enabled) return '未启用'
  const kind = ms.media_kind === 'news' ? '新闻媒体' : '自媒体'
  return `${kind} · 已选 ${(ms.resource_ids || []).length} 个媒体`
}
function formatSelfmedia(sm: ReviewTemplate['selfmedia']): string {
  if (!sm || !sm.enabled) return '未启用'
  return `已选 ${(sm.account_ids || []).length} 个自有账号（免单条审核、不扣费）`
}
function taskConfigItems(t: ReviewTemplate): { label: string; value: string; span?: number }[] {
  return [
    { label: '企业', value: orgLabel(t.tenant_id) },
    { label: '任务名称', value: t.name || '—' },
    { label: '描述', value: t.description || '—', span: 2 },
    { label: '发布模式', value: t.publish_mode === 'auto' ? '自动发布' : '人工发布' },
    { label: '执行周期(cron)', value: t.schedule_cron || '—' },
    { label: '目标平台', value: (t.target_platforms || []).join('、') || '—', span: 2 },
    { label: '平台策略', value: t.platform_strategy || '—' },
    { label: '关键词组', value: t.keyword_group_id ? `#${t.keyword_group_id}` : '—' },
    { label: '提示词策略', value: t.prompt_strategy || '—' },
    { label: '字数范围', value: t.word_count_range || '系统默认(1500-2000)' },
    { label: '自动封面', value: t.auto_cover ? '开' : '关' },
    { label: '自动插图', value: t.auto_inline_images ? '开' : '关' },
    { label: '含联系方式', value: t.include_contact_info ? '是' : '否' },
    { label: 'AI 生成摘要', value: t.generate_summary ? '是' : '否' },
    { label: '分析面向客户', value: t.analyze_target_customer ? '是' : '否' },
    { label: '媒体广场渠道', value: formatMediaSquare(t.media_square), span: 2 },
    { label: '自媒体通道', value: formatSelfmedia(t.selfmedia), span: 2 },
    { label: '审核备注', value: t.review_note || '—', span: 2 },
  ]
}

async function approveAuto(r: ReviewTemplate) {
  try {
    await reviewApi.reviewAutomation(r.id, 'approved', '')
    message.success('模板已通过')
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  }
}
async function batchAuto(decision: Decision) {
  if (!autoSelected.value.length) return
  try {
    await reviewApi.batchAutomation([...autoSelected.value], decision, '')
    message.success(`已批量${decision === 'approved' ? '通过' : '驳回'} ${autoSelected.value.length} 条`)
    autoSelected.value = []
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '批量操作失败'))
  }
}

// ── 驳回弹窗(单条 / 批量复用)────────────────────────────────
const rejectOpen = ref(false)
const rejectSubmitting = ref(false)
const rejectNote = ref('')
const rejectKind = ref<RejectKind>('cert')
const rejectTargetId = ref<number | null>(null) // null 表示批量
const rejectTitle = computed(() => {
  const label = rejectTargetId.value === null ? '批量驳回' : '驳回'
  const scope = rejectKind.value === 'cert' ? '企业认证' : rejectKind.value === 'media' ? '投放' : '自动任务'
  return `${label} · ${scope}`
})

function openRejectCert(r: Customer) {
  rejectKind.value = 'cert'
  rejectTargetId.value = r.id
  rejectNote.value = ''
  rejectOpen.value = true
}
function openRejectMedia(r: MediaOrder) {
  rejectKind.value = 'media'
  rejectTargetId.value = r.id
  rejectNote.value = ''
  rejectOpen.value = true
}
function openRejectAuto(r: ReviewTemplate) {
  rejectKind.value = 'automation'
  rejectTargetId.value = r.id
  rejectNote.value = ''
  rejectOpen.value = true
}
function openBatchReject(kind: Exclude<RejectKind, 'cert'>) {
  rejectKind.value = kind
  rejectTargetId.value = null
  rejectNote.value = ''
  rejectOpen.value = true
}

async function doReject() {
  const note = rejectNote.value.trim()
  if (!note) {
    message.warning('驳回时必须填写原因')
    return
  }
  rejectSubmitting.value = true
  try {
    const id = rejectTargetId.value
    if (rejectKind.value === 'cert') {
      if (id === null) return
      await agentApi.reviewCustomerCert(id, 'rejected', note)
    } else if (rejectKind.value === 'media') {
      if (id === null) {
        if (!mediaSelected.value.length) return
        await reviewApi.batchMedia([...mediaSelected.value], 'rejected', note)
        mediaSelected.value = []
      } else {
        await reviewApi.reviewMedia(id, 'rejected', note)
      }
    } else {
      if (id === null) {
        if (!autoSelected.value.length) return
        await reviewApi.batchAutomation([...autoSelected.value], 'rejected', note)
        autoSelected.value = []
      } else {
        await reviewApi.reviewAutomation(id, 'rejected', note)
      }
    }
    message.success('已驳回')
    rejectOpen.value = false
    await refreshCurrent()
  } catch (e) {
    message.error(errMsg(e, '驳回失败'))
  } finally {
    rejectSubmitting.value = false
  }
}

// ── 刷新调度 ──────────────────────────────────────────────
async function refreshCurrent() {
  if (activeTab.value === 'cert') await loadCert()
  else if (activeTab.value === 'media') await loadMedia()
  else await loadAuto()
  await loadCounts()
}

function onTabChange() {
  refreshCurrent()
}

onMounted(() => {
  loadCounts()
  loadCert()
})
</script>

<style scoped>
.review-tabs { padding: 0 var(--g-space-5) var(--g-space-5); }
@media (max-width: 520px) { .review-tabs { padding: 0 var(--g-space-3) var(--g-space-3); } }
.page {
  padding: 16px;
}
.page-head {
  margin-bottom: 8px;
}
.page-title {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
}
.page-sub {
  margin: 6px 0 0;
  color: var(--g-tone-muted);
  font-size: 13px;
}
.toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
}
.name-link {
  font-weight: 500;
}
.muted {
  color: var(--g-tone-muted);
}
</style>
