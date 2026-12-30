<template>
  <div class="page">
    <PageHeader title="客户文章" description="集中查看名下企业已生成或发布的文章正文，内容保持只读。" eyebrow="CONTENT OPERATIONS" />

    <FilterToolbar>
      <a-space wrap>
        <a-input
          v-model:value="filter.keyword"
          allow-clear
          placeholder="标题关键字"
          style="width: 220px"
          @press-enter="onSearch"
        />
        <a-select v-model:value="filter.status" allow-clear placeholder="状态" style="width: 140px" @change="onSearch">
          <a-select-option value="draft">草稿</a-select-option>
          <a-select-option value="reviewing">审核中</a-select-option>
          <a-select-option value="approved">已审批</a-select-option>
          <a-select-option value="rejected">已驳回</a-select-option>
          <a-select-option value="published">已发布</a-select-option>
        </a-select>
        <a-button type="primary" :loading="loading" @click="onSearch">查询</a-button>
      </a-space>
    </FilterToolbar>

    <SectionCard flush><a-table
      :columns="columns"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :scroll="{ x: 760 }"
      :pagination="pagination"
      @change="onTableChange"
    >
      <template #emptyText><a-empty description="暂无文章" /></template>
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'org'">
          <span class="muted">{{ record.tenant_name || `企业 #${record.tenant_id}` }}（#{{ record.tenant_id }}）</span>
        </template>
        <template v-else-if="column.key === 'title'">
          <span class="name-link" :title="record.title">{{ record.title || '(无标题)' }}</span>
        </template>
        <template v-else-if="column.key === 'status'">
          <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
        </template>
        <template v-else-if="column.key === 'created_at'">
          <span class="muted">{{ formatDateTime(record.created_at) }}</span>
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-button type="link" size="small" @click="openPreview(record)">查看内容</a-button>
        </template>
      </template>
    </a-table></SectionCard>

    <!-- 正文预览:sandbox iframe 隔离渲染,即便正文含 <script> 也无法在已登录会话执行 -->
    <a-drawer v-model:open="previewOpen" :title="preview?.title || '文章内容'" width="720" placement="right">
      <a-spin :spinning="previewLoading">
        <div v-if="preview" class="preview-meta">
          字数约 <strong>{{ preview.word_count }}</strong> 字 · 文章 #{{ preview.article_id }}
        </div>
        <iframe v-if="preview" class="preview-frame" sandbox="" :srcdoc="previewSrcdoc"></iframe>
        <a-empty v-else-if="!previewLoading" description="暂无内容" />
      </a-spin>
    </a-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import type { TablePaginationConfig } from 'ant-design-vue'
import { agentArticleApi, type AgentArticleItem, type ArticlePreview } from '@/api/articles'
import PageHeader from '@/components/ui/PageHeader.vue'
import FilterToolbar from '@/components/ui/FilterToolbar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

const filter = reactive<{ keyword: string; status?: string }>({ keyword: '' })
const rows = ref<AgentArticleItem[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)

const columns = [
  { title: '企业', key: 'org', width: 220 },
  { title: '标题', key: 'title' },
  { title: '状态', key: 'status', width: 110 },
  { title: '创建时间', key: 'created_at', width: 180 },
  { title: '操作', key: 'actions', width: 110, fixed: 'right' },
]

const pagination = computed<TablePaginationConfig>(() => ({
  current: page.value,
  pageSize: pageSize.value,
  total: total.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 篇`,
}))

function statusColor(s: string) {
  return (
    ({ approved: 'green', published: 'blue', reviewing: 'orange', draft: 'default', rejected: 'red' } as Record<
      string,
      string
    >)[s] || 'default'
  )
}
function statusLabel(s: string) {
  return (
    ({ approved: '已审批', published: '已发布', reviewing: '审核中', draft: '草稿', rejected: '已驳回' } as Record<
      string,
      string
    >)[s] || s
  )
}
async function reload() {
  loading.value = true
  try {
    const { data } = await agentArticleApi.list({
      keyword: filter.keyword || undefined,
      status: filter.status,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items || []
    total.value = data.total || 0
  } finally {
    loading.value = false
  }
}

function onSearch() {
  page.value = 1
  reload()
}
function onTableChange(pag: TablePaginationConfig) {
  page.value = pag.current || 1
  pageSize.value = pag.pageSize || 20
  reload()
}

// ===== 正文预览(只读)=====
const previewOpen = ref(false)
const previewLoading = ref(false)
const preview = ref<ArticlePreview | null>(null)

const previewSrcdoc = computed(() => {
  const body = preview.value?.content_html || ''
  return `<!DOCTYPE html><html><head><meta charset="utf-8"><base target="_blank">
<style>
  body{font:14px/1.8 -apple-system,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif;color:#1a1a1a;margin:0;padding:16px;word-break:break-word;}
  img{max-width:100%;height:auto;}
  h1,h2,h3{margin:14px 0 8px;font-weight:700;line-height:1.4;}
  p{margin:8px 0;}
  a{color:#1e40af;}
</style></head><body>${body}</body></html>`
})

async function openPreview(r: AgentArticleItem) {
  previewOpen.value = true
  previewLoading.value = true
  preview.value = null
  try {
    const { data } = await agentArticleApi.preview(r.id)
    preview.value = data
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '加载正文失败')
    previewOpen.value = false
  } finally {
    previewLoading.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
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
.preview-meta {
  margin-bottom: 12px;
  font-size: 12px;
  color: var(--g-tone-text);
}
.preview-frame {
  width: 100%;
  height: calc(100vh - 160px);
  border: 1px solid var(--g-tone-border);
  border-radius: 8px;
  background: var(--g-tone-card);
}
</style>
