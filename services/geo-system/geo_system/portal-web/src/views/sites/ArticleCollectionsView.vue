<template>
  <div class="page-wrap">
    <PageHeader eyebrow="05 官网与获客" title="内容专题" subtitle="给 ArticleList 区块绑定文章过滤规则" />

    <!-- 未开通「立门面」:展示友好空态,不去拉受 StorefrontGate 保护的 /sites(否则 403) -->
    <a-result v-if="storefrontDisabled" status="info" title="「官网与获客」功能未开通"
      sub-title="请联系平台运营开通后再使用企业 AI 官网、文章集合、AI 客服与留资功能。">
      <template #icon>
        <i class="i-mdi-storefront-outline text-5xl text-gray-400"></i>
      </template>
    </a-result>

    <a-card v-else>
      <div class="flex-between mb-3">
        <span class="text-gray-500" v-if="currentSiteName">当前站点:<strong>{{ currentSiteName }}</strong></span>
        <a-button v-if="authStore.canManage" type="primary" @click="onCreate" :disabled="!activeSiteId">
          <template #icon><i class="i-mdi-plus" /></template>
          新建集合
        </a-button>
      </div>

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id" :pagination="false">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'filter'">
            <a-tag v-if="record.filter && record.filter.category_id" color="blue">
              分类:{{ categoryNameOf(record.filter.category_id) }}
            </a-tag>
            <span v-else class="text-gray-400">不限分类</span>
          </template>
          <template v-else-if="column.key === 'manual'">
            <a-tag v-if="record.manual_ids && record.manual_ids.length">手动 {{ record.manual_ids.length }} 篇置顶</a-tag>
            <span v-else class="text-gray-400">-</span>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="onEdit(record)">{{ authStore.readOnly ? '查看' : '编辑' }}</a-button>
              <a-popconfirm v-if="authStore.canManage" title="删除集合?" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal v-model:open="editorOpen" :title="authStore.readOnly ? '查看内容专题' : (editing.id ? '编辑集合' : '新建集合')" :footer="authStore.readOnly ? null : undefined" @ok="onSave" :confirm-loading="saving">
      <a-form layout="vertical" :disabled="authStore.readOnly">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" placeholder="例如:行业洞察" />
        </a-form-item>
        <a-form-item label="描述">
          <a-input v-model:value="editing.description" />
        </a-form-item>
        <a-form-item label="排序">
          <a-radio-group v-model:value="editing.sort">
            <a-radio-button value="newest">最新</a-radio-button>
            <a-radio-button value="oldest">最旧</a-radio-button>
            <a-radio-button value="manual">手动</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item label="按文章分类筛选(可空 = 不限分类)">
          <a-select
            v-model:value="filterCategoryId"
            allow-clear
            :options="categoryOptions"
            placeholder="不选则展示所有文章"
            style="width: 100%"
          />
          <div class="text-xs text-gray-400 mt-1">
            分类在 <a class="link-blue" @click="$router.push('/article-categories')">「文章分类」</a> 页管理。
          </div>
        </a-form-item>
        <a-form-item label="手动置顶文章 ID(逗号分隔,可空)">
          <a-input v-model:value="manualIDsCSV" placeholder="如 12,34,56" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { sitesApi, type ArticleCollection, type Site } from '@/api/sites'
import { articleCategoriesApi } from '@/api/articleCategories'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '排序', dataIndex: 'sort', key: 'sort', width: 100 },
  { title: '过滤', key: 'filter' },
  { title: '手动置顶', key: 'manual', width: 140 },
  { title: '操作', key: 'actions', width: 160 },
]

const sites = ref<Site[]>([])
const activeSiteId = ref<number | undefined>()
const currentSiteName = ref('')
const rows = ref<ArticleCollection[]>([])
const loading = ref(false)
const storefrontDisabled = ref(false)

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<ArticleCollection>>({ sort: 'newest' })
const filterCategoryId = ref<number | undefined>()
const manualIDsCSV = ref('')
const categoryOptions = ref<{ value: number; label: string }[]>([])

// 单 site 结构,自动选当前唯一 site
async function loadSites() {
  const { data } = await sitesApi.list({ page_size: 1 })
  sites.value = data.items
  if (sites.value.length) {
    activeSiteId.value = sites.value[0].id
    currentSiteName.value = sites.value[0].name
  }
}

async function reload() {
  if (!activeSiteId.value) { rows.value = []; return }
  loading.value = true
  try {
    const { data } = await sitesApi.listCollections(activeSiteId.value)
    rows.value = data.items
  } finally {
    loading.value = false
  }
}

function onCreate() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  editing.sort = 'newest'
  filterCategoryId.value = undefined
  manualIDsCSV.value = ''
  editorOpen.value = true
}

function onEdit(r: ArticleCollection) {
  Object.assign(editing, r)
  const f = (r.filter || {}) as Record<string, unknown>
  filterCategoryId.value = typeof f.category_id === 'number' ? f.category_id : undefined
  manualIDsCSV.value = (r.manual_ids || []).join(',')
  editorOpen.value = true
}

async function onSave() {
  if (!editing.name) { message.warning('名称必填'); return }
  if (!activeSiteId.value) { message.warning('请先选站点'); return }
  let filter: Record<string, unknown> | undefined
  if (filterCategoryId.value) {
    filter = { category_id: filterCategoryId.value }
  }
  const manualIDs = manualIDsCSV.value.split(',').map((s) => parseInt(s.trim(), 10)).filter((n) => !isNaN(n))
  saving.value = true
  try {
    const payload: Partial<ArticleCollection> = {
      name: editing.name,
      description: editing.description || '',
      sort: editing.sort,
      filter,
      manual_ids: manualIDs.length ? manualIDs : undefined,
    }
    if (editing.id) {
      await sitesApi.updateCollection(editing.id, payload)
    } else {
      await sitesApi.createCollection(activeSiteId.value, payload)
    }
    message.success('已保存')
    editorOpen.value = false
    reload()
  } finally {
    saving.value = false
  }
}

async function onDelete(r: ArticleCollection) {
  await sitesApi.removeCollection(r.id)
  message.success('已删除')
  reload()
}

async function loadCategories() {
  try {
    const { data } = await articleCategoriesApi.list()
    categoryOptions.value = (data.items || []).map((c) => ({ value: c.id, label: c.name }))
  } catch { categoryOptions.value = [] }
}
function categoryNameOf(id: number): string {
  return categoryOptions.value.find((o) => o.value === id)?.label || `#${id}`
}

onMounted(async () => {
  // 先探测「立门面」是否开通(此接口挂在 StorefrontGate 之外,关闭时也能查):
  // 未开通则展示空态、绝不去拉受保护的 /sites 等接口(否则 403 会让本页加载失败)。
  try {
    const { data } = await sitesApi.storefrontStatus()
    storefrontDisabled.value = !data.enabled
  } catch {
    storefrontDisabled.value = false
  }
  if (storefrontDisabled.value) return
  await loadSites()
  await loadCategories()
  reload()
})
</script>

<style scoped>
@media (max-width: 480px) {
  .page-wrap :deep(.flex-between) { align-items: stretch; flex-direction: column; }
}
</style>
