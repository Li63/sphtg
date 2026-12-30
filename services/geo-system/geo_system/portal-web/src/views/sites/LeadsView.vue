<template>
  <div class="page-wrap">
    <PageHeader eyebrow="05 官网与获客" title="客户线索" subtitle="ContactForm / AI 客服提交的客户信息" />

    <!-- 未开通「立门面」:展示友好空态,不去拉受 StorefrontGate 保护的 /leads(否则 403) -->
    <a-result v-if="storefrontDisabled" status="info" title="「官网与获客」功能未开通"
      sub-title="请联系平台运营开通后再使用企业 AI 官网、文章集合、AI 客服与留资功能。">
      <template #icon>
        <i class="i-mdi-storefront-outline text-5xl text-gray-400"></i>
      </template>
    </a-result>

    <template v-else>
    <a-card>
      <FilterToolbar>
        <a-space wrap>
          <a-input v-model:value="keyword" placeholder="搜索姓名/电话/邮箱/留言" allow-clear style="width: 280px" @press-enter="reload" />
          <a-select v-model:value="statusFilter" placeholder="状态" allow-clear style="width: 120px" @change="reload">
            <a-select-option value="new">新</a-select-option>
            <a-select-option value="contacted">已联系</a-select-option>
            <a-select-option value="closed">已关闭</a-select-option>
            <a-select-option value="invalid">无效</a-select-option>
          </a-select>
          <a-select v-model:value="sourceFilter" placeholder="来源" allow-clear style="width: 150px" @change="reload">
            <a-select-option value="form">表单</a-select-option>
            <a-select-option value="chat">AI 客服(留资)</a-select-option>
            <a-select-option value="chat_auto">AI 客服(自动识别)</a-select-option>
            <a-select-option value="api">API</a-select-option>
          </a-select>
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
        <template #actions>
          <a-button @click="exportCSV">导出 CSV</a-button>
        </template>
      </FilterToolbar>

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id"
        :pagination="{ current: page, pageSize, total, onChange: (p: number) => { page = p; reload() } }">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'source'">
            <a-tag :color="record.source === 'chat_auto' ? 'blue' : 'default'">{{ sourceLabel(record.source) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'created_at'">
            {{ formatDateTimeMinute(record.created_at, '') }}
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-button type="link" @click="onView(record)">详情</a-button>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-drawer v-model:open="detailOpen" title="留资详情" width="520px">
      <template v-if="detail">
        <a-descriptions :column="1" size="small">
          <a-descriptions-item label="姓名">{{ detail.name || '-' }}</a-descriptions-item>
          <a-descriptions-item label="电话">{{ detail.phone || '-' }}</a-descriptions-item>
          <a-descriptions-item label="邮箱">{{ detail.email || '-' }}</a-descriptions-item>
          <a-descriptions-item label="留言">
            <pre style="white-space: pre-wrap; margin: 0">{{ detail.message }}</pre>
          </a-descriptions-item>
          <a-descriptions-item label="来源">{{ detail.source }}</a-descriptions-item>
          <a-descriptions-item label="页面">{{ detail.page_path || '-' }}</a-descriptions-item>
          <a-descriptions-item label="UTM">{{ utmSummary(detail) || '-' }}</a-descriptions-item>
          <a-descriptions-item label="IP">{{ detail.source_ip }}</a-descriptions-item>
          <a-descriptions-item label="时间">{{ formatDateTime(detail.created_at) }}</a-descriptions-item>
        </a-descriptions>

        <a-divider />

        <a-form layout="vertical" :disabled="authStore.readOnly">
          <a-form-item label="状态">
            <a-select v-model:value="detail.status">
              <a-select-option value="new">新</a-select-option>
              <a-select-option value="contacted">已联系</a-select-option>
              <a-select-option value="closed">已关闭</a-select-option>
              <a-select-option value="invalid">无效</a-select-option>
            </a-select>
          </a-form-item>
          <a-form-item label="跟进备注">
            <a-textarea v-model:value="detail.note" :rows="4" placeholder="本次跟进的情况、下一步动作" />
          </a-form-item>
          <a-button v-if="authStore.canManage" type="primary" :loading="saving" @click="saveDetail">保存</a-button>
        </a-form>
      </template>
    </a-drawer>
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import { leadsApi, sitesApi, type Lead } from '@/api/sites'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime, formatDateTimeMinute } from '@/utils/dateTime'

const authStore = useAuthStore()
const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '时间', key: 'created_at', width: 160 },
  { title: '姓名', dataIndex: 'name', key: 'name', width: 120 },
  { title: '电话', dataIndex: 'phone', key: 'phone', width: 140 },
  { title: '邮箱', dataIndex: 'email', key: 'email' },
  { title: '来源', key: 'source', width: 90 },
  { title: '状态', key: 'status', width: 100 },
  { title: '操作', key: 'actions', width: 90 },
]

const rows = ref<Lead[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const statusFilter = ref<string | undefined>()
const sourceFilter = ref<string | undefined>()
const loading = ref(false)

const detailOpen = ref(false)
const detail = ref<Lead | null>(null)
const saving = ref(false)
const storefrontDisabled = ref(false)

async function reload() {
  loading.value = true
  try {
    const { data } = await leadsApi.list({
      keyword: keyword.value || undefined,
      status: statusFilter.value,
      source: sourceFilter.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

function statusColor(s: string) { return ({ new: 'blue', contacted: 'orange', closed: 'green', invalid: 'default' } as any)[s] || 'default' }
function statusLabel(s: string) { return ({ new: '新', contacted: '已联系', closed: '已关闭', invalid: '无效' } as any)[s] || s }
function sourceLabel(s: string) { return ({ form: '表单', chat: 'AI客服', chat_auto: 'AI客服(自动)', api: 'API' } as Record<string, string>)[s] || s }
function utmSummary(l: Lead) {
  const parts = []
  if (l.utm_source) parts.push('source=' + l.utm_source)
  if (l.utm_medium) parts.push('medium=' + l.utm_medium)
  if (l.utm_campaign) parts.push('campaign=' + l.utm_campaign)
  return parts.join(' / ')
}

function onView(r: Lead) {
  detail.value = JSON.parse(JSON.stringify(r))
  detailOpen.value = true
}

async function saveDetail() {
  if (!detail.value) return
  saving.value = true
  try {
    await leadsApi.update(detail.value.id, {
      status: detail.value.status,
      note: detail.value.note || '',
    })
    message.success('已保存')
    detailOpen.value = false
    reload()
  } finally {
    saving.value = false
  }
}

function exportCSV() {
  const head = ['id', '时间', '姓名', '电话', '邮箱', '来源', '页面', '状态', '留言', 'utm_source', 'utm_medium', 'utm_campaign']
  const lines = [head.join(',')]
  for (const r of rows.value) {
    const row = [r.id, formatDateTime(r.created_at, ''), r.name, r.phone, r.email, r.source, r.page_path, r.status,
      `"${(r.message || '').replace(/"/g, '""')}"`, r.utm_source, r.utm_medium, r.utm_campaign]
    lines.push(row.join(','))
  }
  const blob = new Blob(['﻿' + lines.join('\n')], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `leads-${Date.now()}.csv`
  a.click()
  URL.revokeObjectURL(url)
}

onMounted(async () => {
  // 先探测「立门面」是否开通(接口挂在 StorefrontGate 之外):未开通则展示空态,
  // 不去拉受保护的 /leads(否则 403 会让本页加载失败)。
  try {
    const { data } = await sitesApi.storefrontStatus()
    storefrontDisabled.value = !data.enabled
  } catch {
    storefrontDisabled.value = false
  }
  if (storefrontDisabled.value) return
  reload()
})
</script>

<style scoped>
@media (max-width: 480px) {
  .page-wrap :deep(.ant-drawer-body) { padding: 16px; }
}
</style>
