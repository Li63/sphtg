<template>
  <div class="page-wrap">
    <PageHeader eyebrow="CONTENT GOVERNANCE" title="全部文章" subtitle="跨企业管理已生成/已发布的文章" />

    <SectionCard flush>
      <template #actions>
        <ReviewScopeSelect v-model="owner" @change="onScopeChange" />
        <a-input v-model:value="filter.keyword" allow-clear placeholder="标题关键字" style="width: 220px" @press-enter="reload" />
        <a-select
          v-model:value="filter.tenant_id"
          allow-clear
          show-search
          placeholder="所属企业"
          :options="orgOptions"
          :filter-option="filterOrg"
          style="width: 220px"
        />
        <a-select v-model:value="filter.status" allow-clear placeholder="状态" style="width: 140px">
          <a-select-option value="draft">草稿</a-select-option>
          <a-select-option value="reviewing">审核中</a-select-option>
          <a-select-option value="approved">已审批</a-select-option>
          <a-select-option value="rejected">已驳回</a-select-option>
          <a-select-option value="published">已发布</a-select-option>
        </a-select>
        <a-button type="primary" :loading="loading" @click="reload">查询</a-button>
      </template>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        :pagination="{ current: page, pageSize, total, showSizeChanger: true,
                       onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() } }"
        row-key="id"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'tenant'">
            <div class="cell-strong">{{ record.tenant_name || `企业 #${record.tenant_id}` }}</div>
            <div class="cell-sub">
              ID {{ record.tenant_id }}
              <a-tag v-if="!srv.isNode && owners[record.tenant_id]" color="purple" :bordered="false" style="margin-left: 4px">
                代理:{{ owners[record.tenant_id].agent_name }}
              </a-tag>
            </div>
          </template>

          <template v-else-if="column.key === 'title'">
            <div class="cell-strong" :title="record.title">{{ record.title || '(无标题)' }}</div>
            <div class="cell-sub">#{{ record.id }} · 创建 {{ formatDateTime(record.created_at) }}</div>
          </template>

          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)" :bordered="false">
              {{ statusLabel(record.status) }}
            </a-tag>
          </template>

          <template v-else-if="column.key === 'actions'">
            <a-space :size="4">
              <a-button type="link" size="small" @click="openPreview(record)">查看内容</a-button>
              <a-popconfirm title="确认删除该文章?该操作不可恢复" @confirm="doDelete(record)">
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <!-- 正文预览:sandbox iframe 隔离渲染(与媒体广场审核同款),即便正文含 <script> 也无法在已登录会话执行 -->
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
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import ReviewScopeSelect from '@/components/ReviewScopeSelect.vue'
import { adminArticleApi, type AdminArticleItem, type ArticlePreview, type OwnerInfo } from '@/api/articles'
import { orgsApi, type Organization } from '@/api/orgs'
import { useServerStore } from '@/stores/server'
import { formatDateTime } from '@/utils/dateTime'

// 节点为单一代理,旗下企业归属恒为本节点代理 → 节点端隐藏「归属代理」标签(同媒体广场审核)。
const srv = useServerStore()

const filter = reactive<{ keyword: string; tenant_id?: number; status?: string }>({ keyword: '' })
// 审核范围:默认看超管直属客户,可切到具体代理代为审核
const owner = ref<string>('direct')
// 企业 tenant_id → 归属代理信息
const owners = ref<Record<number, OwnerInfo>>({})

// 企业下拉数据:超管选择具体租户;少量企业,一把取全。
const orgOptions = ref<{ value: number; label: string }[]>([])
function filterOrg(input: string, opt: { label?: string }) {
  return (opt?.label ?? '').toLowerCase().includes(input.toLowerCase())
}
async function loadOrgs() {
  try {
    const { data } = await orgsApi.list({ page: 1, page_size: 200 })
    orgOptions.value = (data.items as Organization[]).map((o) => ({
      value: o.id,
      label: `${o.display_name || o.name}(#${o.id})`,
    }))
  } catch { /* 忽略,过滤器不可用不影响主流程 */ }
}

const rows = ref<AdminArticleItem[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(30)
const loading = ref(false)

const columns = [
  { title: '企业', key: 'tenant', width: 200 },
  { title: '文章', key: 'title', ellipsis: true },
  { title: '状态', key: 'status', width: 110 },
  { title: '操作', key: 'actions', width: 150 },
]

function statusColor(s: string) {
  return ({ approved: 'green', published: 'blue', reviewing: 'orange', draft: 'default', rejected: 'red' } as Record<string, string>)[s] || 'default'
}

function statusLabel(s: string) {
  return ({ approved: '已审批', published: '已发布', reviewing: '审核中', draft: '草稿', rejected: '已驳回' } as Record<string, string>)[s] || s
}

async function reload() {
  loading.value = true
  try {
    const { data } = await adminArticleApi.list({
      keyword: filter.keyword || undefined,
      tenant_id: filter.tenant_id || undefined,
      status: filter.status,
      owner: owner.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items || []
    total.value = data.total
    owners.value = data.owners || {}
  } finally {
    loading.value = false
  }
}

// 切换审核范围:回到第一页再重载
function onScopeChange() {
  page.value = 1
  reload()
}

async function doDelete(r: AdminArticleItem) {
  try {
    await adminArticleApi.del(r.id)
    message.success('已删除')
    reload()
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '删除失败')
  }
}

// ===== 正文预览(只读)=====
const previewOpen = ref(false)
const previewLoading = ref(false)
const preview = ref<ArticlePreview | null>(null)

// 把后端渲染好的正文 HTML 包进最小文档(基础排版),交给 sandbox iframe 渲染。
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

async function openPreview(r: AdminArticleItem) {
  previewOpen.value = true
  previewLoading.value = true
  preview.value = null
  try {
    const { data } = await adminArticleApi.preview(r.id)
    preview.value = data
  } catch (e: unknown) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '加载正文失败')
    previewOpen.value = false
  } finally {
    previewLoading.value = false
  }
}

onMounted(() => {
  loadOrgs()
  reload()
})
</script>

<style scoped>
.cell-strong { font-weight: 500; color: var(--g-text-1, #1f1f1f); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cell-sub { font-size: 12px; color: var(--g-text-4, #8c8c8c); margin-top: 2px; }
.preview-meta { margin-bottom: 12px; font-size: 12px; color: var(--g-text-3, #595959); }
.preview-frame { width: 100%; height: calc(100vh - 160px); border: 1px solid var(--g-border, #f0f0f0); border-radius: 8px; background: var(--g-surface-card); }
</style>
