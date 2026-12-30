<!--
  MetricAutomationReviewView 自动评测任务模板审核(超管端)。

  企业用户在 portal 建模板 → review_status=pending → 这里审核 →
  approved 后用户才能 enabled=1 → scheduler 按 cron 自动跑测效果任务。
-->
<template>
  <div>
    <PageHeader
      eyebrow="REVIEW QUEUE"
      title="自动评测任务审核"
      subtitle="审核企业提交的自动评测任务模板。通过后才能启用执行"
    />

    <SectionCard flush>
      <template #actions>
        <ReviewScopeSelect v-model="owner" @change="onScopeChange" />
        <a-segmented v-model:value="filter" :options="filterOpts" @change="onFilterChange" />
      </template>

      <!-- 批量操作条:仅在待审核 tab 勾选了行时出现 -->
      <div v-if="selectedRowKeys.length > 0" class="batch-bar">
        <span class="batch-count">已选 {{ selectedRowKeys.length }} 项</span>
        <a-space>
          <a-button type="primary" size="small" :loading="batching" @click="onBatchApprove">批量通过</a-button>
          <a-button danger size="small" :disabled="batching" @click="openBatchReject">批量驳回</a-button>
          <a-button type="text" size="small" :disabled="batching" @click="clearSelection">清空选择</a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="rowSelection"
        :pagination="pagination"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'meta'">
            <div><strong>{{ record.name }}</strong></div>
            <div class="muted">
              {{ record.brand_name }} · {{ record.product_description || '—' }}
              <span v-if="record.region"> · {{ record.region }}</span>
            </div>
            <div v-if="record.description" class="muted">{{ record.description }}</div>
          </template>
          <template v-else-if="column.key === 'tenant'">
            <a-tag>租户 #{{ record.tenant_id }}</a-tag>
            <a-tag v-if="!srv.isNode && owners[record.tenant_id]" color="purple" :bordered="false" style="margin-top: 4px">
              代理:{{ owners[record.tenant_id].agent_name }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'cron'">
            <code class="cron">{{ record.schedule_cron }}</code>
            <div class="muted">问题数:{{ record.question_count }}</div>
          </template>
          <template v-else-if="column.key === 'review'">
            <a-tag :color="reviewColor[record.review_status as ReviewStatus]">
              {{ reviewLabel[record.review_status as ReviewStatus] }}
            </a-tag>
            <div v-if="record.review_note" class="muted">{{ record.review_note }}</div>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="primary" size="small" :disabled="record.review_status === 'approved'" @click="onReview(record, true)">通过</a-button>
              <a-button danger size="small" :disabled="record.review_status === 'rejected'" @click="onReview(record, false)">驳回</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="reviewOpen" :title="approving ? '通过审核' : '驳回审核'" @ok="confirmReview" :confirm-loading="submitting">
      <a-form layout="vertical">
        <a-form-item :label="approving ? '通过说明(可选,会展示给企业)' : '驳回原因(展示给企业)'">
          <a-textarea v-model:value="reviewNote" :rows="3" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 批量驳回弹窗:驳回理由必填(媒体广场后端要求 note 非空) -->
    <a-modal
      v-model:open="batchRejectOpen"
      :title="`批量驳回(${selectedRowKeys.length} 项)`"
      :confirm-loading="batching"
      @ok="confirmBatchReject"
    >
      <a-form layout="vertical">
        <a-form-item label="驳回原因(必填,展示给企业)">
          <a-textarea v-model:value="batchNote" :rows="3" placeholder="请填写统一的驳回原因" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Modal, message } from 'ant-design-vue'
import type { TableProps } from 'ant-design-vue'
import type { Key } from 'ant-design-vue/es/table/interface'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import ReviewScopeSelect from '@/components/ReviewScopeSelect.vue'
import { useReviewStore } from '@/stores/review'
import { useServerStore } from '@/stores/server'
import {
  adminMetricApi,
  reviewColor,
  reviewLabel,
  type MetricAutomationTemplate,
  type ReviewStatus,
} from '@/api/metric'

// 审核待办 store:审核成功后调 refresh() 让侧栏角标即时更新
const reviewStore = useReviewStore()
// 节点为单一代理,旗下企业归属恒为本节点代理 → 节点端隐藏「归属代理」标签(同媒体广场审核)。
const srv = useServerStore()

const rows = ref<MetricAutomationTemplate[]>([])
const loading = ref(false)
const filter = ref<ReviewStatus | ''>('pending')
// 审核范围:默认看超管直属客户,可切到具体代理代为审核
const owner = ref<string>('direct')
// 企业 tenant_id → 归属代理信息
const owners = ref<Record<number, { agent_id: number; agent_name: string }>>({})

const reviewOpen = ref(false)
const approving = ref(true)
const reviewNote = ref('')
const submitting = ref(false)
const targetTpl = ref<MetricAutomationTemplate | null>(null)

// ── 批量审核状态 ─────────────────────────
const selectedRowKeys = ref<Key[]>([])
const batching = ref(false)
const batchRejectOpen = ref(false)
const batchNote = ref('')

// 客户端分页(#13:后端无服务端分页,只返回 {items})
const pagination = {
  pageSize: 20,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条`,
}

// 行选择:仅「待审核」状态(record + 当前 tab 均为 pending)允许勾选
const rowSelection = computed<TableProps<MetricAutomationTemplate>['rowSelection']>(() => ({
  selectedRowKeys: selectedRowKeys.value,
  onChange: (keys: Key[]) => {
    selectedRowKeys.value = keys
  },
  getCheckboxProps: (record: MetricAutomationTemplate) => ({
    disabled: record.review_status !== 'pending',
  }),
}))

function clearSelection() {
  selectedRowKeys.value = []
}

const filterOpts = [
  { label: '待审核', value: 'pending' },
  { label: '全部', value: '' },
  { label: '已通过', value: 'approved' },
  { label: '已驳回', value: 'rejected' },
]

const columns = [
  { title: '模板', key: 'meta' },
  { title: '租户', key: 'tenant', width: 100 },
  { title: '调度', key: 'cron', width: 200 },
  { title: '审核', key: 'review', width: 200 },
  { title: '操作', key: 'actions', width: 200 },
]

async function reload() {
  loading.value = true
  try {
    const { data } = await adminMetricApi.listAutomationTemplates(
      filter.value ? (filter.value as ReviewStatus) : undefined,
      owner.value,
    )
    rows.value = data.items || []
    owners.value = data.owners || {}
  } catch (e) {
    console.error(e)
  } finally {
    loading.value = false
  }
}

// 切换审核范围:清空已选行后重载
function onScopeChange() {
  clearSelection()
  reload()
}

function onReview(t: MetricAutomationTemplate, approve: boolean) {
  targetTpl.value = t
  approving.value = approve
  reviewNote.value = ''
  reviewOpen.value = true
}

async function confirmReview() {
  if (!targetTpl.value) return
  if (!approving.value && !reviewNote.value.trim()) {
    message.warning('请填写驳回原因')
    return
  }
  submitting.value = true
  try {
    await adminMetricApi.reviewAutomationTemplate(
      targetTpl.value.id,
      approving.value,
      reviewNote.value,
    )
    message.success(approving.value ? '已通过' : '已驳回')
    reviewOpen.value = false
    reload()
    reviewStore.refresh() // 单条审核成功后刷新侧栏角标
  } catch (e) {
    console.error(e)
  } finally {
    submitting.value = false
  }
}

// 切换状态 tab:清空已选行后再加载,避免跨状态残留勾选
function onFilterChange() {
  clearSelection()
  reload()
}

// 批量通过:二次确认 → batchReview(approved=true) → 反馈/清空/刷新
function onBatchApprove() {
  const ids = selectedRowKeys.value.map(Number)
  if (ids.length === 0) return
  Modal.confirm({
    title: '批量通过',
    content: `确认通过选中的 ${ids.length} 个模板?`,
    okText: '确认通过',
    cancelText: '取消',
    onOk: () => runBatch(ids, true, ''),
  })
}

// 批量驳回:打开理由弹窗(理由必填)
function openBatchReject() {
  if (selectedRowKeys.value.length === 0) return
  batchNote.value = ''
  batchRejectOpen.value = true
}

async function confirmBatchReject() {
  const note = batchNote.value.trim()
  if (!note) {
    message.warning('请填写驳回原因')
    return
  }
  const ids = selectedRowKeys.value.map(Number)
  if (ids.length === 0) return
  const ok = await runBatch(ids, false, note)
  if (ok) batchRejectOpen.value = false
}

// 批量请求统一收尾:成功后反馈 + 清空选择 + reload + 刷新角标
async function runBatch(ids: number[], approved: boolean, note: string): Promise<boolean> {
  batching.value = true
  try {
    const { data } = await adminMetricApi.batchReviewAutomationTemplates(ids, approved, note)
    message.success(`已${approved ? '通过' : '驳回'} ${data.updated} 项`)
    clearSelection()
    reload()
    reviewStore.refresh()
    return true
  } catch (e) {
    console.error(e)
    return false
  } finally {
    batching.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.muted {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 2px;
}
.cron {
  font-family: var(--g-font-mono);
  font-size: var(--g-fs-xs);
  background: var(--g-bg-subtle);
  padding: 2px 6px;
  border-radius: 4px;
}
/* 批量操作条 */
.batch-bar {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 8px 12px;
  margin-bottom: 8px;
  background: var(--g-bg-subtle);
  border-radius: 6px;
}
.batch-count {
  font-size: var(--g-fs-sm);
  color: var(--g-text-2);
}
</style>
