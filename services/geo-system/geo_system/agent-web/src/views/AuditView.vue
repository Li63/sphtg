<template>
  <div class="page">
    <PageHeader title="操作日志" description="记录你与团队成员在控制台的写操作，便于安全追溯。" eyebrow="AUDIT TRAIL" />

    <SectionCard flush><a-table
      :columns="cols"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :scroll="{ x: 760 }"
      :pagination="pagination"
      @change="onTableChange"
    >
      <template #emptyText>
        <a-empty description="暂无操作记录" />
      </template>
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'created_at'">
          <span class="muted">{{ formatDateTime(record.created_at) }}</span>
        </template>
        <template v-else-if="column.key === 'action'">
          <a-tag :color="methodColor(record.action)">{{ record.action }}</a-tag>
          <span class="action-text">{{ actionLabel(record.action, record.path) }}</span>
        </template>
        <template v-else-if="column.key === 'status'">
          <a-tag :color="statusColor(record.status)">{{ record.status }}</a-tag>
        </template>
        <template v-else-if="column.key === 'ip'">
          <span class="muted">{{ record.ip || '—' }}</span>
        </template>
      </template>
    </a-table></SectionCard>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { auditApi, type AuditLog } from '@/api/audit'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

const rows = ref<AuditLog[]>([])
const loading = ref(false)
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)

const pagination = reactive({
  current: page,
  pageSize: pageSize,
  total: total,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 条记录`,
})

const cols = [
  { title: '时间', key: 'created_at', width: 180 },
  { title: '操作', key: 'action' },
  { title: '状态码', key: 'status', width: 100, align: 'center' as const },
  { title: '来源 IP', key: 'ip', width: 180 },
]

// HTTP 方法 → 颜色
const METHOD_COLOR: Record<string, string> = {
  GET: 'default',
  POST: 'green',
  PUT: 'blue',
  PATCH: 'orange',
  DELETE: 'red',
}
function methodColor(m: string): string {
  return METHOD_COLOR[(m || '').toUpperCase()] || 'default'
}

// 2xx 绿,3xx 蓝,4xx 橙,5xx 红
function statusColor(s: number): string {
  if (s >= 200 && s < 300) return 'green'
  if (s >= 300 && s < 400) return 'blue'
  if (s >= 400 && s < 500) return 'orange'
  if (s >= 500) return 'red'
  return 'default'
}

// 把 (方法 + 路由模式) 映射成中文友好动作。
// 规则按从具体到宽泛排列,命中第一条即返回;匹配不到则显示路径原文。
interface ActionRule {
  method: string
  test: RegExp
  label: string
}
// 规则按"具体→宽泛"排序;test 匹配后端 c.FullPath()(路由模式,占位段为 :id 等字面量)。
const ACTION_RULES: ActionRule[] = [
  // 审核(认证 / 自动任务 / 媒体投放)
  { method: 'POST', test: /\/customers\/[^/]+\/cert\/review$/, label: '企业认证审核' },
  { method: 'POST', test: /\/review\/automation\/batch$/, label: '批量审核自动任务' },
  { method: 'POST', test: /\/review\/automation-templates\/[^/]+\/review$/, label: '审核自动任务' },
  { method: 'POST', test: /\/review\/media-square\/batch$/, label: '批量审核媒体投放' },
  { method: 'POST', test: /\/review\/media-square\/orders\/[^/]+\/review$/, label: '审核媒体投放' },
  // 企业账号(子账号)
  { method: 'POST', test: /\/customers\/[^/]+\/users\/[^/]+\/reset-password$/, label: '重置企业账号密码' },
  { method: 'PATCH', test: /\/customers\/[^/]+\/users\/[^/]+\/status$/, label: '启停企业账号' },
  { method: 'POST', test: /\/customers\/[^/]+\/users$/, label: '新增企业账号' },
  // 企业
  { method: 'POST', test: /\/customers\/[^/]+\/reset-password$/, label: '重置企业管理员密码' },
  { method: 'POST', test: /\/customers\/[^/]+\/topup$/, label: '客户充值' },
  { method: 'PATCH', test: /\/customers\/[^/]+\/status$/, label: '启停企业' },
  { method: 'PATCH', test: /\/customers\/[^/]+\/(storefront|metric|article-review|automation-review)$/, label: '切换企业功能开关' },
  { method: 'PUT', test: /\/customers\/[^/]+$/, label: '编辑企业资料' },
  { method: 'POST', test: /\/customers$/, label: '新建企业' },
  // 团队成员
  { method: 'POST', test: /\/team\/[^/]+\/reset-password$/, label: '重置成员密码' },
  { method: 'PATCH', test: /\/team\/[^/]+\/status$/, label: '启停成员' },
  { method: 'POST', test: /\/team$/, label: '新增成员' },
  // 钱包 / 提现
  { method: 'POST', test: /\/wallet\/recharge$/, label: '钱包充值' },
  { method: 'POST', test: /\/wallet\/buy-credits$/, label: '购买算力值' },
  { method: 'POST', test: /\/withdrawals$/, label: '申请提现' },
  // 品牌 / 域名 / 定价
  { method: 'POST', test: /\/branding\/logo$/, label: '上传品牌 Logo' },
  { method: 'POST', test: /\/branding\/custom-domain\/verify$/, label: '验证自有域名' },
  { method: 'PUT', test: /\/branding/, label: '更新品牌/域名' },
  { method: 'PUT', test: /\/pricing\//, label: '更新定价差价' },
]

// 兜底:按方法给一个通用中文动词,仍带上路径以便追溯。
const METHOD_VERB: Record<string, string> = {
  POST: '新增',
  PUT: '更新',
  PATCH: '修改',
  DELETE: '删除',
  GET: '查看',
}

function actionLabel(action: string, path: string): string {
  const m = (action || '').toUpperCase()
  const p = path || ''
  for (const r of ACTION_RULES) {
    if (r.method === m && r.test.test(p)) return r.label
  }
  // 匹配不到则显示路径原文(可选带上通用动词前缀,提升可读性)
  const verb = METHOD_VERB[m]
  return verb ? `${verb} ${p}` : p
}

async function load() {
  loading.value = true
  try {
    const { data } = await auditApi.list({ page: page.value, page_size: pageSize.value })
    rows.value = data.items || []
    total.value = data.total || 0
  } finally {
    loading.value = false
  }
}

function onTableChange(pg: { current?: number; pageSize?: number }) {
  page.value = pg.current || 1
  pageSize.value = pg.pageSize || 20
  load()
}

onMounted(load)
</script>

<style scoped>
.page {
  padding: 16px;
}
.page-head {
  margin-bottom: 16px;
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
.action-text {
  margin-left: 4px;
}
.muted {
  color: var(--g-tone-muted);
}
</style>
