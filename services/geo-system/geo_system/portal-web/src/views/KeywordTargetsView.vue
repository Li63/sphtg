<template>
  <div class="page-wrap">
    <PageHeader eyebrow="02 创作准备" title="关键词" subtitle="主词决定主线 · 副词扩展长尾,文章发布累计覆盖度" />
    <a-card>
      <FilterToolbar>
        <a-space wrap>
          <a-input v-model:value="keyword" placeholder="搜索关键词" allow-clear style="width: 220px" @press-enter="reload" />
          <a-select v-model:value="kindFilter" allow-clear placeholder="类型" style="width: 120px">
            <a-select-option value="main">主词</a-select-option>
            <a-select-option value="sub">副词</a-select-option>
          </a-select>
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
        <template v-if="authStore.canManage" #actions>
          <a-button @click="openGenerate">AI 生成关键词</a-button>
          <a-button type="primary" @click="onCreate">
            <template #icon><i class="i-mdi-plus" /></template>
            新增
          </a-button>
        </template>
      </FilterToolbar>

      <BatchDeleteBar
        v-if="authStore.canManage"
        v-model="selectedRowKeys"
        :loading="bulkDeleting"
        @confirm="onBulkDelete"
      />

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id"
        :row-selection="authStore.canManage ? {
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
        } : undefined"
        :pagination="{ current: page, pageSize, total, onChange: (p: number) => { page = p; reload() } }">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'kind'">
            <a-tag :color="record.kind === 'main' ? 'blue' : 'cyan'">
              {{ record.kind === 'main' ? '主词' : '副词' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'progress'">
            <a-progress :percent="percent(record)" size="small" />
            <span class="text-xs text-gray-400 ml-2">{{ record.published_count }}/{{ record.target_count }}</span>
          </template>
          <template v-else-if="column.key === 'actions' && authStore.canManage">
            <a-space>
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal v-if="authStore.canManage" v-model:open="editorOpen" :title="editing.id ? '编辑关键词' : '新增关键词'" @ok="onSave" :confirm-loading="saving">
      <a-form layout="vertical">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" />
        </a-form-item>
        <a-form-item label="类型">
          <a-radio-group v-model:value="editing.kind">
            <a-radio-button value="main">主词</a-radio-button>
            <a-radio-button value="sub">副词</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item label="覆盖目标(篇)">
          <a-input-number v-model:value="editing.target_count" :min="1" :max="100000" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal v-if="authStore.canManage" v-model:open="genOpen" title="AI 生成关键词" :footer="null" width="720px">
      <a-form layout="vertical">
        <a-form-item label="业务线索 / Hint">
          <a-textarea v-model:value="genHint" :rows="3" placeholder="说一句话告诉 AI 你的业务和目标客户" />
        </a-form-item>
        <a-row :gutter="16">
          <a-col :span="12">
            <a-form-item label="类型">
              <a-radio-group v-model:value="genKind">
                <a-radio-button value="main">主词</a-radio-button>
                <a-radio-button value="sub">副词(长尾)</a-radio-button>
              </a-radio-group>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="数量">
              <a-input-number v-model:value="genCount" :min="5" :max="80" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-button type="primary" :loading="generating" @click="doGenerate">让 AI 生成</a-button>
      </a-form>
      <div v-if="genResult" class="mt-3">
        <pre class="result">{{ genResult }}</pre>
        <a-button type="primary" :loading="batchAdding" @click="batchImport" class="mt-2">批量导入(去重)</a-button>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { keywordTargetsApi, type KeywordTarget } from '@/api/keywordTargets'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)

const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '类型', key: 'kind', width: 80 },
  { title: '覆盖进度', key: 'progress', width: 220 },
  { title: '操作', key: 'actions', width: 140 },
]

const rows = ref<KeywordTarget[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(50)
const keyword = ref('')
const kindFilter = ref<string | undefined>()
const loading = ref(false)

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<KeywordTarget>>({ kind: 'main', target_count: 1000 })

function percent(r: KeywordTarget) {
  if (!r.target_count) return 0
  return Math.min(100, Math.round((r.published_count / r.target_count) * 100))
}

async function reload() {
  loading.value = true
  try {
    const { data } = await keywordTargetsApi.list({
      keyword: keyword.value || undefined,
      kind: kindFilter.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

function onCreate() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  editing.kind = 'main'
  editing.target_count = 1000
  editorOpen.value = true
}
function onEdit(r: KeywordTarget) {
  Object.assign(editing, r)
  editorOpen.value = true
}
async function onSave() {
  if (!editing.name) { message.warning('名称必填'); return }
  saving.value = true
  try {
    if (editing.id) {
      await keywordTargetsApi.update(editing.id, {
        name: editing.name, kind: editing.kind, target_count: editing.target_count,
      })
    } else {
      await keywordTargetsApi.create({
        name: editing.name!, kind: editing.kind, target_count: editing.target_count,
      })
    }
    editorOpen.value = false
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}
async function onDelete(r: KeywordTarget) {
  await keywordTargetsApi.remove(r.id)
  message.success('已删除')
  reload()
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await keywordTargetsApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

const genOpen = ref(false)
const generating = ref(false)
const genHint = ref('')
const genKind = ref('main')
const genCount = ref(30)
const genResult = ref('')
const batchAdding = ref(false)

function openGenerate() {
  genOpen.value = true
  genResult.value = ''
}
async function doGenerate() {
  generating.value = true
  try {
    const { data } = await keywordTargetsApi.generate({ hint: genHint.value, kind: genKind.value, count: genCount.value })
    genResult.value = data.text
  } finally {
    generating.value = false
  }
}
async function batchImport() {
  let names: string[] = []
  try { names = JSON.parse(genResult.value) } catch {
    names = genResult.value.split(/[\n,]/).map((s) => s.trim()).filter(Boolean)
  }
  if (!names.length) { message.warning('未解析到候选'); return }
  batchAdding.value = true
  try {
    const { data } = await keywordTargetsApi.batchCreate({ names, kind: genKind.value })
    message.success(`新增 ${data.created} 条,跳过重复 ${data.skipped} 条`)
    genOpen.value = false
    reload()
  } finally {
    batchAdding.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.result {
  background: var(--g-bg-subtle);
  padding: 12px;
  border-radius: 8px;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 12px;
  color: var(--g-text-2);
  max-height: 280px;
  overflow-y: auto;
}
@media (max-width: 480px) {
  .result { max-height: 44vh; }
}
</style>
