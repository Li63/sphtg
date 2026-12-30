<template>
  <div class="page-wrap">
    <PageHeader eyebrow="03 文章创作" title="文章分类" subtitle="企业自定义 · 生成文章时选 · 文章集合按它过滤" />

    <a-card>
      <div class="flex-between mb-3">
        <span class="text-gray-500">共 {{ rows.length }} 个分类</span>
        <a-button v-if="authStore.canManage" type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建分类
        </a-button>
      </div>

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id" :pagination="false">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'actions' && authStore.canManage">
            <a-space>
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm
                :title="`删除分类「${record.name}」?该分类下的文章会被设为「未分类」(文章本身不会被删)`"
                @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal v-if="authStore.canManage" v-model:open="editorOpen" :title="editing.id ? '编辑分类' : '新建分类'"
      @ok="onSave" :confirm-loading="saving">
      <a-form layout="vertical">
        <a-form-item label="分类名" required>
          <a-input v-model:value="editing.name" placeholder="例如:新闻动态 / 产品评测 / 行业洞察" maxlength="60" />
        </a-form-item>
        <a-form-item label="说明(可空)">
          <a-textarea v-model:value="editing.description" :rows="2" maxlength="200" />
        </a-form-item>
        <a-form-item label="排序">
          <a-input-number v-model:value="editing.sort_order" :min="0" :max="9999" />
          <span class="text-xs text-gray-400 ml-2">值越小越靠前</span>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { articleCategoriesApi, type ArticleCategory } from '@/api/articleCategories'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '说明', dataIndex: 'description', key: 'description' },
  { title: '文章数', dataIndex: 'article_count', key: 'article_count', width: 100 },
  { title: '排序', dataIndex: 'sort_order', key: 'sort_order', width: 90 },
  { title: '操作', key: 'actions', width: 150 },
]

const rows = ref<ArticleCategory[]>([])
const loading = ref(false)

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<ArticleCategory>>({ sort_order: 0 })

async function reload() {
  loading.value = true
  try {
    const { data } = await articleCategoriesApi.list()
    rows.value = data.items
  } finally {
    loading.value = false
  }
}

function onCreate() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  editing.sort_order = rows.value.length
  editorOpen.value = true
}

function onEdit(r: ArticleCategory) {
  Object.assign(editing, r)
  editorOpen.value = true
}

async function onSave() {
  if (!editing.name?.trim()) { message.warning('请填写分类名'); return }
  saving.value = true
  try {
    if (editing.id) {
      await articleCategoriesApi.update(editing.id, {
        name: editing.name,
        description: editing.description,
        sort_order: editing.sort_order,
      })
    } else {
      await articleCategoriesApi.create({
        name: editing.name!,
        description: editing.description || '',
        sort_order: editing.sort_order || 0,
      })
    }
    message.success('已保存')
    editorOpen.value = false
    reload()
  } finally {
    saving.value = false
  }
}

async function onDelete(r: ArticleCategory) {
  await articleCategoriesApi.remove(r.id)
  message.success('已删除,该分类下的文章已设为「未分类」')
  reload()
}

onMounted(reload)
</script>

<style scoped>
@media (max-width: 480px) {
  .page-wrap :deep(.flex-between) { align-items: stretch; flex-direction: column; }
}
</style>
