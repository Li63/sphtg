<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="SECURITY & COMPLIANCE"
      title="操作审计"
      subtitle="汇总全部代理在代理端的关键写操作(创建/调整/审核等),含归属代理、操作内容、来源 IP 与时间,便于追溯与合规核查。"
    >
      <template #actions>
        <a-button :loading="loading" @click="reload">刷新</a-button>
      </template>
    </PageHeader>

    <SectionCard flush>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        size="middle"
        :scroll="{ x: 980 }"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t: number) => `共 ${t} 条`,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
        :locale="{ emptyText: '暂无操作记录' }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'created_at'">
            <span class="text-muted">{{ formatDateTime(record.created_at) }}</span>
          </template>
          <template v-else-if="column.key === 'agent'">
            <span class="agent-name">{{ agentName(record.agent_tenant_id) }}</span>
          </template>
          <template v-else-if="column.key === 'op'">
            <div class="op-cell">
              <a-tag :color="methodColor(record.action)">{{ methodLabel(record.action) }}</a-tag>
              <span class="op-cell__text">{{ pathLabel(record.path) }}</span>
            </div>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)">{{ record.status }}</a-tag>
          </template>
          <template v-else-if="column.key === 'ip'">
            <span class="mono">{{ record.ip || '—' }}</span>
          </template>
        </template>
      </a-table>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { auditApi, type AuditLog } from '@/api/audit'
import { formatDateTime } from '@/utils/dateTime'

const columns = [
  { title: '时间', key: 'created_at', width: 180 },
  { title: '归属代理', key: 'agent', width: 200 },
  { title: '操作', key: 'op', width: 360 },
  { title: '状态码', key: 'status', width: 100, align: 'center' as const },
  { title: '来源 IP', key: 'ip', width: 160 },
]

const rows = ref<AuditLog[]>([])
const agents = ref<Record<number, string>>({})
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)

// 归属代理:在 agents 映射查名,查不到回落 #id。
function agentName(id: number): string {
  if (!id) return '—'
  return agents.value[id] || `#${id}`
}

// 操作友好化:HTTP 方法 → 中文动作(同代理端思路)。
const METHOD_LABEL: Record<string, string> = {
  POST: '创建',
  PUT: '更新',
  PATCH: '修改',
  DELETE: '删除',
  GET: '查看',
}
function methodLabel(m: string): string {
  return METHOD_LABEL[(m || '').toUpperCase()] || m || '操作'
}
function methodColor(m: string): string {
  switch ((m || '').toUpperCase()) {
    case 'POST':
      return 'green'
    case 'PUT':
    case 'PATCH':
      return 'blue'
    case 'DELETE':
      return 'red'
    default:
      return 'default'
  }
}

// 路由模式 → 业务名称友好化。按从具体到宽泛匹配,命中即返回。
// 仅展示业务字段,不暴露任何技术细节。
const PATH_RULES: { test: RegExp; label: string }[] = [
  { test: /\/customers\/[^/]+\/cert/i, label: '客户认证审核' },
  { test: /\/customers\/[^/]+\/wallet/i, label: '客户钱包调账' },
  { test: /\/customers\/[^/]+\/reset-password/i, label: '客户重置密码' },
  { test: /\/customers\/[^/]+\/status/i, label: '客户启停' },
  { test: /\/customers/i, label: '客户管理' },
  { test: /\/team\/[^/]+\/reset-password/i, label: '团队成员重置密码' },
  { test: /\/team/i, label: '团队管理' },
  { test: /\/branding/i, label: '品牌白标设置' },
  { test: /\/pricing|\/markup|\/tiers/i, label: '差价与定价' },
  { test: /\/wallet\/adjust/i, label: '钱包调账' },
  { test: /\/wallet/i, label: '钱包操作' },
  { test: /\/automation/i, label: '自动任务' },
  { test: /\/media/i, label: '媒体广场' },
  { test: /\/deploy/i, label: '独立部署' },
  { test: /\/articles/i, label: '文章管理' },
  { test: /\/profile|\/me/i, label: '账户资料' },
]
function pathLabel(p: string): string {
  const path = p || ''
  for (const r of PATH_RULES) {
    if (r.test.test(path)) return r.label
  }
  // 兜底:取路由模式最后一段中文化失败时,展示去掉前缀的简洁路径。
  const tail = path.replace(/^\/api\/v\d+\/agent\/?/i, '').replace(/^\//, '')
  return tail || path || '其它操作'
}

// 状态码配色:2xx 绿、3xx 蓝、4xx 橙、5xx 红。
function statusColor(s: number): string {
  if (s >= 200 && s < 300) return 'green'
  if (s >= 300 && s < 400) return 'blue'
  if (s >= 400 && s < 500) return 'orange'
  if (s >= 500) return 'red'
  return 'default'
}

async function reload() {
  loading.value = true
  try {
    const { data } = await auditApi.list({ page: page.value, page_size: pageSize.value })
    rows.value = data.items || []
    total.value = data.total || 0
    agents.value = data.agents || {}
  } finally {
    loading.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.text-muted {
  color: var(--g-text-4);
  font-size: 12px;
}
.agent-name {
  font-weight: 600;
}
.op-cell {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.op-cell__text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mono {
  font-variant-numeric: tabular-nums;
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  color: var(--g-text-3);
}
</style>
