<template>
  <div class="page-wrap">
    <PageHeader eyebrow="REVIEW QUEUE" title="自动任务审核"
                subtitle="企业提交的『生成+发布』自动任务,审核通过后,后续基于该任务的发布默认 auto_approved" />

    <SectionCard>
      <template #actions>
        <span class="text-xs text-gray-400">审核范围</span>
        <ReviewScopeSelect v-model="owner" @change="onScopeChange" />
      </template>
      <a-tabs v-model:activeKey="tab" @change="onTabChange">
        <a-tab-pane key="pending" tab="待审核" />
        <a-tab-pane key="approved" tab="已通过" />
        <a-tab-pane key="rejected" tab="已驳回" />
      </a-tabs>

      <!-- 批量操作条:仅在待审核 tab 且有勾选时显示 -->
      <div v-if="selectedRowKeys.length > 0" class="batch-bar mb-3">
        <span class="mr-3">已选 <strong>{{ selectedRowKeys.length }}</strong> 项</span>
        <a-space>
          <a-button type="primary" :loading="batching" @click="confirmBatchApprove">批量通过</a-button>
          <a-button danger :loading="batching" @click="openBatchReject">批量驳回</a-button>
          <a-button type="text" :disabled="batching" @click="clearSelection">清空选择</a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="rowSelection"
        :pagination="{ current: page, pageSize: PAGE_SIZE, total, showTotal: (t: number) => `共 ${t} 条` }"
        @change="onTableChange">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'org'">
            <span>{{ orgLabel(record.tenant_id) }}</span>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record.review_status)">{{ statusLabel(record.review_status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'mode'">
            <a-tag>{{ record.publish_mode === 'auto' ? '自动发布' : '人工发布' }}</a-tag>
            <a-tag v-if="record.schedule_cron" color="cyan">cron</a-tag>
          </template>
          <template v-else-if="column.key === 'owner'">
            <a-tag v-if="owners[record.tenant_id]" color="blue">{{ owners[record.tenant_id].agent_name }}</a-tag>
            <span v-else class="text-gray-400">直客</span>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-tag :color="record.enabled ? 'green' : 'default'">{{ record.enabled ? '已启用' : '未启用' }}</a-tag>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="openDetail(record)">任务内容</a-button>
              <a-button v-if="record.review_status === 'pending'" type="link" @click="openReview(record)">审核</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="reviewOpen" title="审核自动任务" width="640px" :footer="null">
      <template v-if="reviewTarget">
        <a-descriptions :column="2" size="small" bordered class="mb-3">
          <a-descriptions-item label="任务">{{ reviewTarget.name }}</a-descriptions-item>
          <a-descriptions-item label="企业">{{ orgLabel(reviewTarget.tenant_id) }}</a-descriptions-item>
          <a-descriptions-item label="模式">{{ reviewTarget.publish_mode === 'auto' ? '自动发布' : '人工发布' }}</a-descriptions-item>
          <a-descriptions-item label="cron">{{ reviewTarget.schedule_cron || '-' }}</a-descriptions-item>
          <a-descriptions-item label="目标平台" :span="2">
            {{ (reviewTarget.target_platforms || []).join('、') || '-' }}
          </a-descriptions-item>
          <a-descriptions-item label="媒体广场渠道" :span="2">
            <template v-if="reviewTarget.media_square && reviewTarget.media_square.enabled">
              <a-tag color="blue">
                {{ reviewTarget.media_square.media_kind === 'news' ? '新闻媒体' : '自媒体' }}
              </a-tag>
              已选 <strong>{{ (reviewTarget.media_square.resource_ids || []).length }}</strong> 个媒体
              <span class="ml-2 text-xs text-gray-500">
                每次任务跑完后会按这些媒体逐条产生待审订单(每条仍需单独审核)
              </span>
            </template>
            <span v-else class="text-gray-400">未启用</span>
          </a-descriptions-item>
          <a-descriptions-item label="自媒体通道" :span="2">
            <template v-if="reviewTarget.selfmedia && reviewTarget.selfmedia.enabled">
              <a-tag color="purple">自有账号</a-tag>
              已选 <strong>{{ (reviewTarget.selfmedia.account_ids || []).length }}</strong> 个自媒体账号
              <span class="ml-2 text-xs text-gray-500">
                发企业自己登录的账号,免单条审核、不扣费
              </span>
            </template>
            <span v-else class="text-gray-400">未启用</span>
          </a-descriptions-item>
          <a-descriptions-item label="描述" :span="2">{{ reviewTarget.description || '-' }}</a-descriptions-item>
        </a-descriptions>
        <a-form layout="vertical">
          <a-form-item label="审核备注(驳回时必填)">
            <a-textarea v-model:value="reviewNote" :rows="3" />
          </a-form-item>
        </a-form>
        <div class="text-right">
          <a-space>
            <a-button danger :loading="reviewing" @click="doReview('rejected')">驳回</a-button>
            <a-button type="primary" :loading="reviewing" @click="doReview('approved')">通过</a-button>
          </a-space>
        </div>
      </template>
    </a-modal>

    <a-modal v-model:open="detailOpen" title="任务内容" width="760px" :footer="null">
      <template v-if="detailTarget">
        <a-descriptions :column="2" size="small" bordered>
          <a-descriptions-item
            v-for="it in taskConfigItems(detailTarget)"
            :key="it.label"
            :label="it.label"
            :span="it.span || 1">
            {{ it.value }}
          </a-descriptions-item>
        </a-descriptions>
      </template>
    </a-modal>

    <!-- 批量驳回:理由必填(媒体广场后端要求 note 非空) -->
    <a-modal
      v-model:open="batchRejectOpen"
      title="批量驳回"
      :confirm-loading="batching"
      :ok-button-props="{ danger: true }"
      ok-text="确认驳回"
      @ok="doBatchReject"
    >
      <p class="mb-2">将驳回已选 <strong>{{ selectedRowKeys.length }}</strong> 个待审核任务。</p>
      <a-form layout="vertical">
        <a-form-item label="驳回理由(必填)" required>
          <a-textarea v-model:value="batchNote" :rows="3" placeholder="请填写驳回理由" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { Key } from 'ant-design-vue/es/_util/type'
import type { TableProps } from 'ant-design-vue'
import { message, Modal } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import ReviewScopeSelect from '@/components/ReviewScopeSelect.vue'
import { automationAdminApi, type AutomationTemplate, type OwnerInfo, type ReviewStatus } from '@/api/automation'
import { useReviewStore } from '@/stores/review'
import { useServerStore } from '@/stores/server'

const reviewStore = useReviewStore()
// 节点为单一代理,旗下企业归属恒为本节点代理,「归属代理」列无信息量 → 仅中心形态展示(同媒体广场审核)。
const srv = useServerStore()

const columns = computed(() => [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '企业', key: 'org', width: 200 },
  ...(srv.isNode ? [] : [{ title: '归属代理', key: 'owner', width: 140 }]),
  { title: '模式', key: 'mode', width: 140 },
  { title: '状态', key: 'status', width: 110 },
  { title: '启用', key: 'enabled', width: 90 },
  { title: '操作', key: 'actions', width: 180 },
])

// 企业名展示:有名显示「企业名 + #ID」,无名(未返回/被删)只显示 #ID
function orgLabel(tenantId: number): string {
  const name = tenantNames.value[tenantId]
  return name ? `${name}（#${tenantId}）` : `#${tenantId}`
}

function statusColor(s: string) {
  switch (s) {
    case 'approved': return 'green'
    case 'pending': return 'blue'
    case 'rejected': return 'red'
  }
  return 'default'
}
function statusLabel(s: string) {
  return ({ approved: '已通过', pending: '待审核', rejected: '已驳回' } as Record<string, string>)[s] || s
}

const tab = ref<ReviewStatus>('pending')
// 审核范围:默认看超管直属客户,可切到具体代理代为审核(direct/all/代理ID)
const owner = ref<string>('direct')
const rows = ref<AutomationTemplate[]>([])
// 企业 tenant_id → 归属代理信息;命中显示代理名,未命中视为超管直客
const owners = ref<Record<number, OwnerInfo>>({})
// 企业 tenant_id → 企业展示名;命中显示企业名,未命中只显示 #ID
const tenantNames = ref<Record<number, string>>({})
const loading = ref(false)
// 服务端分页:旧实现固定 page_size:100,超过 100 个待审模板时后面的永远审不到。
const page = ref(1)
const total = ref(0)
const PAGE_SIZE = 20

async function reload() {
  loading.value = true
  try {
    const { data } = await automationAdminApi.list({ review_status: tab.value, owner: owner.value, page: page.value, page_size: PAGE_SIZE })
    rows.value = data.items || []
    total.value = data.total || 0
    owners.value = data.owners || {}
    tenantNames.value = data.tenant_names || {}
  } finally {
    loading.value = false
  }
}

function onTableChange(p: { current?: number }) {
  page.value = p.current || 1
  void reload()
}

// 媒体广场渠道摘要(只读展示用)。
// 媒体种类据 model_id 判定(1=网络媒体、2=自媒体):真实存储只有 model_id,portal 从不下发 media_kind,
// 旧实现读 ms.media_kind 恒 undefined → 永远显示"自媒体"(展示失真)。仍留 media_kind 作老数据兜底。
function formatMediaSquare(ms: AutomationTemplate['media_square']): string {
  if (!ms || !ms.enabled) return '未启用'
  let kind = '自媒体'
  if (ms.model_id === 1 || ms.media_kind === 'news') kind = '网络媒体'
  else if (ms.model_id === 2 || ms.media_kind === 'wemedia') kind = '自媒体'
  else if (ms.model_id && ms.model_id > 2) kind = `媒体类型 #${ms.model_id}`
  return `${kind} · 已选 ${(ms.resource_ids || []).length} 个媒体（每次任务跑完按媒体逐条产生待审订单）`
}

// 自媒体通道摘要(只读展示用)
function formatSelfmedia(sm: AutomationTemplate['selfmedia']): string {
  if (!sm || !sm.enabled) return '未启用'
  return `已选 ${(sm.account_ids || []).length} 个自有账号（免单条审核、不扣费）`
}

// 自定义站点通道摘要
function formatCustomSites(cs: AutomationTemplate['custom_sites']): string {
  if (!cs || !cs.enabled) return '未启用'
  return `已选 ${(cs.site_ids || []).length} 个自有站点（HTTP 直发、不扣费）`
}

// 数组计数摘要:审核只需知道"配了几项",不解析每个 id 的名字。
function countLabel(ids: number[] | undefined, unit: string): string {
  const n = (ids || []).length
  return n > 0 ? `已选 ${n} ${unit}` : '未配置'
}

// taskConfigItems 把模板渲染成只读「任务内容」描述项(审核够用,不解析每个 ID 的名字)。
// 补齐此前审核视图缺失的字段:多选矩阵/转化目标/知识条目/敏感模板/标题三开关/自定义站点等 ——
// 否则超管在没看到「这些配置」的情况下就批准,配置里若引用了失效资源也无从发现。
function taskConfigItems(t: AutomationTemplate): { label: string; value: string; span?: number }[] {
  const groupIds = (t.keyword_group_ids && t.keyword_group_ids.length ? t.keyword_group_ids : (t.keyword_group_id ? [t.keyword_group_id] : []))
  return [
    { label: '企业', value: orgLabel(t.tenant_id) },
    { label: '任务名称', value: t.name || '—' },
    { label: '描述', value: t.description || '—', span: 2 },
    { label: '发布模式', value: t.publish_mode === 'auto' ? '自动发布' : '人工发布' },
    { label: '执行周期(cron)', value: t.schedule_cron || '—(仅手动)' },
    { label: '关键词矩阵', value: countLabel(groupIds, '组') + `(策略:${t.keyword_group_strategy || 'random'})`, span: 2 },
    { label: '提示词模板', value: countLabel(t.prompt_template_ids, '个') + `(策略:${t.prompt_strategy || 'random'})`, span: 2 },
    { label: '转化目标', value: countLabel(t.conversion_goal_ids, '个') },
    { label: '知识条目', value: (t.knowledge_item_ids && t.knowledge_item_ids.length) ? countLabel(t.knowledge_item_ids, '条') : '自动检索全部' },
    { label: '敏感话术模板', value: countLabel(t.sensitive_template_ids, '个') },
    { label: '字数范围', value: t.word_count_range || '系统默认(1500-2000)' },
    { label: '标题时间标签', value: t.title_add_time_label ? '开' : '关' },
    { label: '标题二次优化', value: t.title_optimize ? '开' : '关' },
    { label: '标题带品牌词', value: t.include_brand_in_title ? '开' : '关' },
    { label: '自动封面', value: t.auto_cover ? `开(来源:${t.cover_image_source === 'ai' ? 'AI 生图' : '图库'})` : '关' },
    { label: '自动插图', value: t.auto_inline_images ? `开(来源:${t.inline_image_source === 'ai' ? 'AI 生图' : '图库'})` : '关' },
    { label: '含联系方式', value: t.include_contact_info ? '是' : '否' },
    { label: 'AI 生成摘要', value: t.generate_summary ? '是' : '否' },
    { label: '分析面向客户', value: t.analyze_target_customer ? '是' : '否' },
    { label: '媒体广场渠道', value: formatMediaSquare(t.media_square), span: 2 },
    { label: '自媒体通道', value: formatSelfmedia(t.selfmedia), span: 2 },
    { label: '自定义站点', value: formatCustomSites(t.custom_sites), span: 2 },
    { label: '审核状态', value: statusLabel(t.review_status) },
    { label: '启用', value: t.enabled ? '已启用' : '未启用' },
    { label: '审核备注', value: t.review_note || '—', span: 2 },
  ]
}

// 切换审核范围:清空已勾选 + 回第 1 页再重载(避免跨范围误操作/页码错位)
function onScopeChange() {
  selectedRowKeys.value = []
  page.value = 1
  reload()
}

// ===== 批量审核 =====
const selectedRowKeys = ref<Key[]>([])
const batching = ref(false)

// 切换状态 tab 时清空已勾选 + 回第 1 页,再重新拉取列表
function onTabChange() {
  selectedRowKeys.value = []
  page.value = 1
  reload()
}

function clearSelection() {
  selectedRowKeys.value = []
}

// 仅「待审核」tab 开启整列勾选;其它状态返回 undefined 关闭勾选列
const rowSelection = computed<TableProps['rowSelection']>(() => {
  if (tab.value !== 'pending') return undefined
  return {
    selectedRowKeys: selectedRowKeys.value,
    onChange: (keys: Key[]) => {
      selectedRowKeys.value = keys
    },
    // 仅 pending 行可勾选,其余行 disabled
    getCheckboxProps: (record: AutomationTemplate) => ({
      disabled: record.review_status !== 'pending',
    }),
  }
})

// 批量通过:二次确认 → batchReview(approved) → 反馈 + 收尾
function confirmBatchApprove() {
  const ids = selectedRowKeys.value.map(Number)
  Modal.confirm({
    title: '批量通过',
    content: `确认通过已选 ${ids.length} 个待审核任务?`,
    okText: '确认通过',
    onOk: async () => {
      batching.value = true
      try {
        // 批量通过无需驳回理由,note 传通用备注即可
        const { data } = await automationAdminApi.batchReview(ids, 'approved', '批量通过')
        message.success(`已通过 ${data.updated} 项`)
        await afterBatch()
      } finally {
        batching.value = false
      }
    },
  })
}

const batchRejectOpen = ref(false)
const batchNote = ref('')
function openBatchReject() {
  batchNote.value = ''
  batchRejectOpen.value = true
}

// 批量驳回:理由必填 → batchReview(rejected) → 反馈 + 收尾
async function doBatchReject() {
  if (!batchNote.value.trim()) {
    message.warning('请填写驳回理由')
    return
  }
  const ids = selectedRowKeys.value.map(Number)
  batching.value = true
  try {
    const { data } = await automationAdminApi.batchReview(ids, 'rejected', batchNote.value.trim())
    message.success(`已驳回 ${data.updated} 项`)
    batchRejectOpen.value = false
    await afterBatch()
  } finally {
    batching.value = false
  }
}

// 批量收尾:清空选择 + 重载列表 + 刷新侧栏角标
async function afterBatch() {
  selectedRowKeys.value = []
  await reload()
  reviewStore.refresh()
}

const reviewOpen = ref(false)
const reviewTarget = ref<AutomationTemplate | null>(null)
const reviewNote = ref('')
const reviewing = ref(false)
function openReview(r: AutomationTemplate) {
  reviewTarget.value = r
  reviewNote.value = ''
  reviewOpen.value = true
}
async function doReview(decision: 'approved' | 'rejected') {
  if (!reviewTarget.value) return
  if (decision === 'rejected' && !reviewNote.value.trim()) {
    message.warning('驳回时请填写备注')
    return
  }
  reviewing.value = true
  try {
    await automationAdminApi.review(reviewTarget.value.id, decision, reviewNote.value)
    message.success(decision === 'approved' ? '已通过' : '已驳回')
    reviewOpen.value = false
    await reload()
    // 单条审核成功后同步刷新侧栏角标
    reviewStore.refresh()
  } finally {
    reviewing.value = false
  }
}

const detailOpen = ref(false)
const detailTarget = ref<AutomationTemplate | null>(null)
function openDetail(r: AutomationTemplate) {
  detailTarget.value = r
  detailOpen.value = true
}

onMounted(reload)
</script>

<style scoped>
/* 批量操作条 */
.batch-bar {
  display: flex;
  align-items: center;
  padding: 8px 12px;
  border-radius: 8px;
  background: var(--g-bg-subtle);
}
</style>
