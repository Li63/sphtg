<template>
  <div class="page-wrap">
    <PageHeader eyebrow="02 创作准备" title="企业知识库" subtitle="按企业隔离 · 本地向量化(零外部依赖) · 可按分类归档/筛选" />
    <a-card :body-style="{ padding: 0 }">
      <div class="kb-layout">
        <!-- 左侧分类导航 -->
        <aside class="cat-sidebar">
          <div class="cat-head">
            <span class="cat-head__title">知识分类</span>
            <a v-if="authStore.canManage" class="cat-head__manage" @click="catMgrOpen = true">管理</a>
          </div>
          <ul class="cat-list">
            <li class="cat-item" :class="{ active: activeCategoryId === undefined }" @click="selectCategory(undefined)">
              <span class="cat-name">全部</span>
              <span class="cat-count">{{ totalCount }}</span>
            </li>
            <li v-for="cat in categories" :key="cat.id" class="cat-item"
              :class="{ active: activeCategoryId === cat.id }" @click="selectCategory(cat.id)">
              <span class="cat-name" :title="cat.name">
                {{ cat.name }}
                <a-tag v-if="cat.is_default" class="cat-default-tag">默认</a-tag>
              </span>
              <span class="cat-count">{{ cat.item_count }}</span>
            </li>
          </ul>
        </aside>

        <!-- 右侧知识列表 -->
        <section class="kb-main">
          <!-- 默认模板待编辑提示:仅当列表中存在「模板且仍含 {{占位符}}」的条目时显示;关闭后本次会话不再出现 -->
          <a-alert
            v-if="showTemplateAlert"
            class="mb-3"
            type="warning"
            show-icon
            closable
            :message="`还有 ${pendingTemplateCount} 条默认知识库模板含未替换的 {{占位符}},请逐条编辑替换为你的真实企业信息(已替换的不计入此数)。`"
            @close="templateAlertDismissed = true"
          />
          <!-- 工具栏:搜索(输入框+查询恒为一体,不折行错位)在左,操作按钮组在右;
               宽度不足时按钮组整体换行、按钮间距一致,不再出现「查询」被挤到输入框下方的破版 -->
          <div class="kb-toolbar mb-3">
            <a-input-search
              v-model:value="keyword"
              placeholder="搜索标题/来源"
              allow-clear
              enter-button="查询"
              class="kb-toolbar__search"
              @search="query"
            />
            <div class="kb-toolbar__actions">
              <a-button @click="openSearch">
                <template #icon><i class="i-mdi-magnify" /></template>
                语义检索
              </a-button>
              <a-popconfirm
                v-if="authStore.canManage"
                title="重建会清空当前向量并重新切片入库,期间检索不可用。仅在切换了 Embedding 模型或检索报维度错误时使用。"
                ok-text="确认重建"
                cancel-text="取消"
                placement="bottomRight"
                :disabled="rebuilding"
                @confirm="onRebuild"
              >
                <a-button :loading="rebuilding" :disabled="rebuilding">
                  <template #icon><i class="i-mdi-database-refresh" /></template>
                  <template v-if="rebuilding && rebuildProgress">
                    重建中 {{ rebuildProgress.processed }}/{{ rebuildProgress.total || '?' }}
                  </template>
                  <template v-else>重建向量库</template>
                </a-button>
              </a-popconfirm>
              <a-upload
                v-if="authStore.canManage"
                multiple
                :show-upload-list="false"
                :before-upload="onBeforeUpload"
                :custom-request="onUpload"
                accept=".txt,.md,.markdown,.docx,.pdf"
              >
                <a-button :loading="uploading">
                  <template #icon><i class="i-mdi-upload" /></template>
                  上传文档
                </a-button>
              </a-upload>
              <a-button v-if="authStore.canManage" @click="urlImportOpen = true">
                <template #icon><i class="i-mdi-link-variant" /></template>
                网页导入
              </a-button>
              <!-- 问卷问答:像聊天一样回答问题,AI 自动整理成知识库(新客户建库首选入口) -->
              <a-button v-if="authStore.canManage" class="qnr-entry" @click="$router.push({ name: 'knowledge-questionnaire' })">
                <template #icon><i class="i-mdi-comment-question-outline" /></template>
                问卷问答
              </a-button>
              <a-popconfirm
                v-if="authStore.canManage"
                title="将插入 7 份默认知识库模板(企业介绍 / 产品与服务 / 联系方式 / 客户案例 / 企业背书 / 服务承诺 / 推荐理由),内含预留变量占位符,插入后请逐条编辑替换为真实信息。已存在的同名条目会自动跳过。"
                ok-text="插入"
                cancel-text="取消"
                @confirm="onSeedDefaults"
              >
                <a-button :loading="seeding">
                  <template #icon><i class="i-mdi-file-document-multiple-outline" /></template>
                  插入默认知识库
                </a-button>
              </a-popconfirm>
              <a-button v-if="authStore.canManage" type="primary" @click="onCreate">
                <template #icon><i class="i-mdi-plus" /></template>
                手动新建
              </a-button>
            </div>
          </div>

          <BatchDeleteBar
            v-if="authStore.canManage"
            v-model="selectedRowKeys"
            :loading="bulkDeleting"
            :confirm-tip="`确认删除选中的 ${selectedRowKeys.length} 条知识?向量索引会一并清除`"
            @confirm="onBulkDelete"
          />

          <!-- 选中后批量转移分类 -->
          <div v-if="authStore.canManage && selectedRowKeys.length" class="move-bar">
            <span class="move-bar__label">把选中 {{ selectedRowKeys.length }} 条移动到</span>
            <a-select v-model:value="moveTargetId" placeholder="选择分类" style="width: 180px">
              <a-select-option v-for="cat in categories" :key="cat.id" :value="cat.id">{{ cat.name }}</a-select-option>
            </a-select>
            <a-button type="primary" :disabled="moveTargetId === undefined" :loading="moving" @click="onMoveCategory">移动</a-button>
          </div>

          <a-table
            :columns="columns"
            :data-source="rows"
            :loading="loading"
            :row-selection="authStore.canManage ? {
              selectedRowKeys,
              onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
            } : undefined"
            :pagination="{
              current: page,
              pageSize,
              total,
              showSizeChanger: true,
            }"
            row-key="id"
            size="middle"
            class="compact"
            @change="onTableChange"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'category'">
                <a-tag>{{ categoryName(record.category_id) }}</a-tag>
              </template>
              <template v-else-if="column.key === 'source_type'">
                <a-tooltip :title="record.source">
                  <a-tag :color="sourceTypeMeta(record.source_type).color">
                    {{ sourceTypeMeta(record.source_type).label }}
                  </a-tag>
                </a-tooltip>
              </template>
              <template v-else-if="column.key === 'updated_at'">
                {{ formatDateTime(record.updated_at) }}
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space>
                  <a-button type="link" @click="onEdit(record)">{{ authStore.readOnly ? '查看' : '编辑' }}</a-button>
                  <a-popconfirm v-if="authStore.canManage" title="确认删除并清空向量？" @confirm="onDelete(record)">
                    <a-button type="link" danger>删除</a-button>
                  </a-popconfirm>
                </a-space>
              </template>
            </template>
          </a-table>
        </section>
      </div>
    </a-card>

    <!-- 网页导入(需求5) -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="urlImportOpen"
      title="网页导入"
      :confirm-loading="urlImporting"
      ok-text="抓取并入库"
      @ok="onImportUrl"
    >
      <div class="url-import">
        <div class="url-import__tip">
          填入网页地址,系统会抓取正文并入库到「{{ uploadCategoryName }}」。
          普通网页直接抓取;SPA / 微信公众号文章等动态页会自动用浏览器渲染后再抽正文(稍慢)。
          需登录 / 付费的页面仍可能抓不到,这类请改用「手动新建」粘贴正文。
        </div>
        <a-input
          v-model:value="urlImportForm.url"
          placeholder="https://example.com/article"
          allow-clear
          class="url-import__input"
        />
        <a-input
          v-model:value="urlImportForm.title"
          placeholder="标题(可选,留空自动取网页标题)"
          allow-clear
        />
      </div>
    </a-modal>

    <!-- 编辑/新建 -->
    <a-modal
      v-model:open="editorOpen"
      :title="authStore.readOnly ? '查看知识条目' : (editing.id ? '编辑知识条目' : '新建知识条目')"
      :footer="authStore.readOnly ? null : undefined"
      width="800px"
      @ok="onSave"
      :confirm-loading="saving"
    >
      <a-form layout="vertical" :disabled="authStore.readOnly">
        <a-form-item label="标题" required>
          <a-input v-model:value="editing.title" placeholder="给这段知识起个名字" :maxlength="200" show-count />
        </a-form-item>
        <a-row :gutter="16">
          <a-col :span="12">
            <a-form-item label="分类">
              <a-select v-model:value="editing.category_id" placeholder="选择分类">
                <a-select-option v-for="cat in categories" :key="cat.id" :value="cat.id">{{ cat.name }}</a-select-option>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="来源">
              <a-input v-model:value="editing.source" placeholder="URL / 文件名 / 备注" :maxlength="200" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-form-item label="正文" required>
          <a-textarea
            ref="contentTextareaRef"
            v-model:value="editing.content"
            :rows="14"
            placeholder="粘贴 / 输入企业资料,保存后自动切片入向量"
          />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 知识库分类管理 -->
    <a-modal v-if="authStore.canManage" v-model:open="catMgrOpen" title="知识库分类管理" :footer="null" width="520px">
      <div class="cat-mgr__add">
        <a-input v-model:value="newCatName" placeholder="新建分类名称(≤60 字)" :maxlength="60" @press-enter="onCreateCategory" />
        <a-button type="primary" :loading="catSaving" @click="onCreateCategory">新建</a-button>
      </div>
      <a-empty v-if="userCategories.length === 0" description="还没有自定义分类,新建一个吧" />
      <div v-for="item in userCategories" :key="item.id" class="cat-mgr__row">
        <template v-if="editingCatId === item.id">
          <a-input v-model:value="editingCatName" :maxlength="60" class="cat-mgr__edit" @press-enter="onSaveCategory(item)" />
          <a-button size="small" type="primary" @click="onSaveCategory(item)">保存</a-button>
          <a-button size="small" @click="confirmClose(cancelEditCat, { title: '确认取消重命名?', content: '未保存的修改将丢弃。', okText: '确认取消' })">取消</a-button>
        </template>
        <template v-else>
          <span class="cat-mgr__name">{{ item.name }} <span class="cat-mgr__count">{{ item.item_count }} 条</span></span>
          <a @click="startEditCat(item)">重命名</a>
          <a-popconfirm
            :title="`删除「${item.name}」?其下 ${item.item_count} 条知识将移动到默认分类`"
            @confirm="onDeleteCategory(item)"
          >
            <a class="text-danger">删除</a>
          </a-popconfirm>
        </template>
      </div>
      <p class="cat-mgr__hint">默认分类固定存在,不可删除或改名;删除其它分类时,其下知识条目会自动转移到默认分类。</p>
    </a-modal>

    <!-- 语义检索 -->
    <a-modal v-model:open="searchOpen" title="语义检索" width="800px" :footer="null">
      <a-form layout="inline" class="mb-3">
        <a-form-item>
          <a-input v-model:value="searchQ" placeholder="输入查询语句" style="width: 360px" @press-enter="doSearch" />
        </a-form-item>
        <a-form-item>
          <a-input-number v-model:value="searchK" :min="1" :max="20" />
        </a-form-item>
        <a-form-item>
          <a-button type="primary" :loading="searching" @click="doSearch">检索</a-button>
        </a-form-item>
      </a-form>
      <a-list :data-source="hits" :loading="searching">
        <template #renderItem="{ item }">
          <a-list-item>
            <template #actions>
              <a-button type="link" size="small" @click="onJumpToHit(item)">跳到原文</a-button>
            </template>
            <a-list-item-meta>
              <template #title>
                <span>{{ item.item_title || '(未命名条目)' }}</span>
                <a-tag color="blue" class="ml-2">相关度 {{ item.similarity.toFixed(3) }}</a-tag>
                <a-tag class="ml-1">片段 #{{ item.chunk_index + 1 }}</a-tag>
              </template>
              <template #description>
                <div class="text-gray-600" style="white-space: pre-wrap">{{ item.content }}</div>
              </template>
            </a-list-item-meta>
          </a-list-item>
        </template>
        <template #footer v-if="!searching && hits.length === 0 && searchQ">
          <a-empty description="未检索到匹配项" />
        </template>
      </a-list>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import type { AxiosError } from 'axios'
import PageHeader from '@/components/PageHeader.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { knowledgeApi, type KnowledgeItem, type KnowledgeSearchHit } from '@/api/knowledge'
import { knowledgeCategoriesApi, type KnowledgeCategory } from '@/api/knowledgeCategories'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/dateTime'

// 提取后端返回的友好错误文案。
function errMsg(err: unknown): string {
  return (err as { response?: { data?: { error?: string } } })?.response?.data?.error || ''
}

const authStore = useAuthStore()
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)

// sorter: true = 服务端排序(后端按白名单 ORDER BY,见 knowledge.List);点击表头在 升序→降序→取消 间循环。
const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 80, sorter: true },
  { title: '标题', dataIndex: 'title', key: 'title', sorter: true },
  { title: '分类', key: 'category', width: 130 },
  { title: '来源', key: 'source_type', width: 110 },
  { title: '分片数', dataIndex: 'chunk_count', key: 'chunk_count', width: 90, sorter: true },
  { title: '更新时间', dataIndex: 'updated_at', key: 'updated_at', width: 170, sorter: true },
  { title: '操作', key: 'actions', width: 150 },
]

const rows = ref<KnowledgeItem[]>([])
const total = ref(0)

// 默认模板待编辑提示:基于当前已加载列表计算「模板且未填写」的条数。
// 判定:source_type==='template'(或 source==='默认模板')且正文仍含 {{占位符}}。
// 关闭后本次会话内不再显示(纯前端 ref,不持久化)。
const templateAlertDismissed = ref(false)
const pendingTemplateCount = computed(
  () =>
    rows.value.filter(
      (it) =>
        (it.source_type === 'template' || it.source === '默认模板') &&
        (it.content || '').includes('{{'),
    ).length,
)
const showTemplateAlert = computed(() => !templateAlertDismissed.value && pendingTemplateCount.value > 0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const loading = ref(false)
// 服务端排序状态。空串=用后端默认(id DESC,最新优先)。排序跨「查询/切分类/翻页」保留。
const sortBy = ref<'title' | 'seq_no' | 'chunk_count' | 'updated_at' | ''>('')
const sortOrder = ref<'asc' | 'desc' | ''>('')

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<KnowledgeItem>>({})

const searchOpen = ref(false)
const searching = ref(false)
const seeding = ref(false) // 一键插入默认知识库进行中
const searchQ = ref('')
const searchK = ref(5)
const hits = ref<KnowledgeSearchHit[]>([])

// ── 分类导航 ────────────────────────────────────────────────────────────────
// activeCategoryId: undefined=全部(不过滤);0=默认分类;>0=用户分类。
const categories = ref<KnowledgeCategory[]>([])
const activeCategoryId = ref<number | undefined>(undefined)
const totalCount = computed(() => categories.value.reduce((s, c) => s + c.item_count, 0))
const userCategories = computed(() => categories.value.filter((c) => !c.is_default))
// 上传/新建落点:当前选中分类;选「全部」时落默认分类(0)。
const uploadCategoryId = computed(() => activeCategoryId.value ?? 0)
const uploadCategoryName = computed(
  () => categories.value.find((c) => c.id === uploadCategoryId.value)?.name || '默认分类',
)
function categoryName(id: number): string {
  return categories.value.find((c) => c.id === id)?.name || '默认分类'
}

async function loadCategories() {
  try {
    const { data } = await knowledgeCategoriesApi.list()
    categories.value = data.items
  } catch {
    // 静默,不影响知识列表
  }
}

// 一键插入默认知识库模板(白标 + 预留变量)。幂等:已存在同名条目后端会跳过。
async function onSeedDefaults() {
  seeding.value = true
  try {
    const { data } = await knowledgeApi.seedDefaults()
    if (data.created > 0) {
      message.success(`已插入 ${data.created} 份默认知识库模板,请逐条编辑把预留变量替换为真实信息`)
      if (data.embed_failed > 0) {
        message.warning(`其中 ${data.embed_failed} 条向量化失败,请稍后点「重建向量库」修复(否则 AI 检索用不到这些知识)`)
      }
    } else {
      message.info('默认知识库模板已存在,未重复插入')
    }
    await Promise.all([loadCategories(), reload()])
  } catch (err) {
    message.error(errMsg(err) || '插入失败')
  } finally {
    seeding.value = false
  }
}

function selectCategory(id: number | undefined) {
  activeCategoryId.value = id
  selectedRowKeys.value = []
  page.value = 1
  reload()
}

// query 用于筛选条件变化(搜索/查询按钮):重置到第 1 页再拉。
function query() {
  page.value = 1
  reload()
}

async function reload() {
  loading.value = true
  try {
    const { data } = await knowledgeApi.list({
      keyword: keyword.value || undefined,
      category_id: activeCategoryId.value,
      sort_by: sortBy.value || undefined,
      sort_order: sortOrder.value || undefined,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

// a-table 统一 change:同时处理翻页与表头排序。
// sorter.order: 'ascend' | 'descend' | undefined(取消排序→回退后端默认)。
// 排序条件变化时复位到第 1 页,避免停留在越界页码。
function onTableChange(
  pag: { current?: number; pageSize?: number },
  _filters: unknown,
  sorter: { field?: string | string[]; order?: 'ascend' | 'descend' },
) {
  const field = Array.isArray(sorter?.field) ? sorter.field.join('.') : sorter?.field
  const nextSortBy = sorter?.order && field ? (String(field) as typeof sortBy.value) : ''
  const nextSortOrder = sorter?.order === 'ascend' ? 'asc' : sorter?.order === 'descend' ? 'desc' : ''
  const sortChanged = nextSortBy !== sortBy.value || nextSortOrder !== sortOrder.value
  sortBy.value = nextSortBy
  sortOrder.value = nextSortOrder
  page.value = sortChanged ? 1 : pag?.current || 1
  pageSize.value = pag?.pageSize || pageSize.value
  reload()
}

// ── 批量转移分类 ─────────────────────────────────────────────────────────────
const moveTargetId = ref<number | undefined>(undefined)
const moving = ref(false)
async function onMoveCategory() {
  if (moveTargetId.value === undefined || !selectedRowKeys.value.length) return
  moving.value = true
  try {
    const { data } = await knowledgeApi.moveCategory(selectedRowKeys.value, moveTargetId.value)
    message.success(`已移动 ${data.moved} 条`)
    selectedRowKeys.value = []
    moveTargetId.value = undefined
    await Promise.all([reload(), loadCategories()])
  } catch (err) {
    message.error(errMsg(err) || '移动失败')
  } finally {
    moving.value = false
  }
}

// ── 分类管理(增删改) ────────────────────────────────────────────────────────
const catMgrOpen = ref(false)
const newCatName = ref('')
const catSaving = ref(false)
const editingCatId = ref<number | null>(null)
const editingCatName = ref('')

async function onCreateCategory() {
  const name = newCatName.value.trim()
  if (!name) {
    message.warning('请输入分类名称')
    return
  }
  catSaving.value = true
  try {
    await knowledgeCategoriesApi.create({ name })
    newCatName.value = ''
    message.success('已新建分类')
    await loadCategories()
  } catch (err) {
    message.error(errMsg(err) || '新建失败')
  } finally {
    catSaving.value = false
  }
}
function startEditCat(item: KnowledgeCategory) {
  editingCatId.value = item.id
  editingCatName.value = item.name
}
function cancelEditCat() {
  editingCatId.value = null
  editingCatName.value = ''
}
async function onSaveCategory(item: KnowledgeCategory) {
  const name = editingCatName.value.trim()
  if (!name) {
    message.warning('名称不能为空')
    return
  }
  try {
    await knowledgeCategoriesApi.update(item.id, { name })
    message.success('已保存')
    editingCatId.value = null
    await loadCategories()
  } catch (err) {
    message.error(errMsg(err) || '保存失败')
  }
}
async function onDeleteCategory(item: KnowledgeCategory) {
  try {
    await knowledgeCategoriesApi.remove(item.id)
    message.success('已删除,知识已转移到默认分类')
    if (activeCategoryId.value === item.id) activeCategoryId.value = undefined
    await Promise.all([loadCategories(), reload()])
  } catch (err) {
    message.error(errMsg(err) || '删除失败')
  }
}

// ── 文档上传(.txt / .md / .docx / .pdf),支持一次多选 ─────────────────────────
// a-upload multiple:选中多个文件时,会对每个文件分别调 before-upload + custom-request。
// 这里用 inFlight 计数维持 loading,用去抖 flush 在整批结束后只弹一次汇总提示 + 只刷新一次列表。
const uploading = ref(false)
let inFlight = 0
const uploadBatch = reactive({ ok: 0, fail: 0 })
let flushTimer: ReturnType<typeof setTimeout> | null = null
let unmounted = false

function onBeforeUpload(file: File) {
  const ok = /\.(txt|md|markdown|docx|pdf)$/i.test(file.name)
  if (!ok) {
    message.error(`「${file.name}」格式不支持,仅支持 .txt / .md / .docx / .pdf`)
    return false
  }
  if (file.size > 10 * 1024 * 1024) {
    message.error(`「${file.name}」超过 10 MB`)
    return false
  }
  return true
}

// ── 网页导入(需求5) ───────────────────────────────────────────────────────
const urlImportOpen = ref(false)
const urlImporting = ref(false)
const urlImportForm = reactive<{ url: string; title: string }>({ url: '', title: '' })
// 关闭弹窗(取消 / X / 遮罩 / 导入失败后手动关)即清空表单,重开不残留上次内容。
watch(urlImportOpen, (v) => {
  if (!v) {
    urlImportForm.url = ''
    urlImportForm.title = ''
  }
})

async function onImportUrl() {
  const url = urlImportForm.url.trim()
  if (!url) {
    message.warning('请填写网页地址')
    return
  }
  urlImporting.value = true
  try {
    const { data } = await knowledgeApi.importUrl({
      url,
      title: urlImportForm.title.trim() || undefined,
      category_id: uploadCategoryId.value,
    })
    message.success(data.warning ? `已导入(${data.warning})` : '网页已抓取并入库')
    urlImportOpen.value = false
    urlImportForm.url = ''
    urlImportForm.title = ''
    await reload()
  } catch (err) {
    message.error(errMsg(err) || '网页导入失败')
  } finally {
    urlImporting.value = false
  }
}

// 来源类型标签(需求5):manual/file/web/template → 中文 + 颜色。
function sourceTypeMeta(t?: string): { label: string; color: string } {
  switch (t) {
    case 'file':
      return { label: '文档', color: 'blue' }
    case 'web':
      return { label: '网页', color: 'green' }
    case 'template':
      return { label: '模板', color: 'purple' }
    case 'questionnaire':
      return { label: '问卷', color: 'gold' }
    default:
      return { label: '手动', color: 'default' }
  }
}

function scheduleUploadFlush() {
  if (flushTimer) clearTimeout(flushTimer)
  flushTimer = setTimeout(() => {
    flushTimer = null
    const { ok, fail } = uploadBatch
    uploadBatch.ok = 0
    uploadBatch.fail = 0
    if (unmounted) return // 卸载后到达的迟到上传:不再提示/刷新已弃用的组件
    if (ok) message.success(`已上传并入库 ${ok} 个文档${fail ? `,${fail} 个失败` : ''}`)
    else if (fail) message.error(`上传失败 ${fail} 个文档`)
    reload()
    loadCategories()
  }, 400)
}

async function onUpload(options: { file: File; onSuccess?: (r: unknown) => void; onError?: (e: Error) => void }) {
  inFlight++
  uploading.value = true
  const form = new FormData()
  form.append('file', options.file)
  form.append('category_id', String(uploadCategoryId.value))
  try {
    await knowledgeApi.upload(form)
    options.onSuccess?.({})
    uploadBatch.ok++
  } catch (e) {
    options.onError?.(e as Error)
    uploadBatch.fail++
  } finally {
    inFlight--
    // 整批结束才弹一次汇总 + 刷新一次(避免慢文件掉队导致拆条/多次刷新)。
    if (inFlight === 0) {
      uploading.value = false
      scheduleUploadFlush()
    }
  }
}

function resetEditing() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
}

function onCreate() {
  resetEditing()
  // 新建默认落到当前选中分类(选「全部」时为默认分类 0)。
  editing.category_id = uploadCategoryId.value
  editorOpen.value = true
}

function onEdit(r: KnowledgeItem) {
  Object.assign(editing, r)
  editorOpen.value = true
}

async function onSave() {
  if (!editing.title || !editing.content) {
    message.warning('标题与内容必填')
    return
  }
  saving.value = true
  try {
    const payload = {
      title: editing.title,
      content: editing.content,
      source: editing.source || '',
      category_id: editing.category_id ?? 0,
    }
    if (editing.id) {
      await knowledgeApi.update(editing.id, payload)
    } else {
      await knowledgeApi.create(payload)
    }
    editorOpen.value = false
    message.success('已保存,知识已入向量库')
    await Promise.all([reload(), loadCategories()])
  } finally {
    saving.value = false
  }
}

async function onDelete(r: KnowledgeItem) {
  await knowledgeApi.remove(r.id)
  message.success('已删除')
  await Promise.all([reload(), loadCategories()])
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await knowledgeApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    await Promise.all([reload(), loadCategories()])
  } finally {
    bulkDeleting.value = false
  }
}

function openSearch() {
  hits.value = []
  searchQ.value = ''
  searchOpen.value = true
}

async function doSearch() {
  if (!searchQ.value) return
  searching.value = true
  try {
    const { data } = await knowledgeApi.search(searchQ.value, searchK.value)
    hits.value = data.items
  } catch (e) {
    const ax = e as AxiosError<{ code?: string; error?: string }>
    if (ax.response?.status === 409 && ax.response.data?.code === 'dim_mismatch') {
      hits.value = []
      Modal.confirm({
        title: '知识库需要重建',
        content:
          ax.response.data.error ||
          '检测到本企业知识库的向量维度与当前 Embedding 模型不一致(常见于切换了模型/服务商后)。点击「立即重建」会清空旧向量并重新切片入库。',
        okText: '立即重建',
        cancelText: '稍后再说',
        onOk: () => onRebuild(),
      })
    }
  } finally {
    searching.value = false
  }
}

// 一键重建本企业向量库:接口异步,前端启动后每 2s 轮询 status 直到 done/failed。
// loading 期间按钮禁用、显示已处理 / 总数进度条。
const rebuilding = ref(false)
const rebuildProgress = ref<{ processed: number; total: number } | null>(null)
let rebuildPollTimer: number | null = null

function stopRebuildPolling() {
  if (rebuildPollTimer !== null) {
    clearTimeout(rebuildPollTimer)
    rebuildPollTimer = null
  }
}

async function pollRebuildOnce() {
  if (unmounted) return // 卸载后不再发起(入口守卫)
  try {
    const { data } = await knowledgeApi.rebuildStatus()
    if (unmounted) return // 在途请求 resolve 后再判一次:避免对已销毁组件重排 timer / 弹消息 / reload
    if ('tenant_id' in data) {
      rebuildProgress.value = { processed: data.processed, total: data.total }
      if (data.status === 'running') {
        rebuildPollTimer = window.setTimeout(pollRebuildOnce, 2000)
        return
      }
      // done / failed
      rebuilding.value = false
      rebuildProgress.value = null
      stopRebuildPolling()
      if (data.status === 'failed') {
        message.error(`重建失败:${data.error || '未知错误'}`)
        return
      }
      const failedCount = data.failed?.length || 0
      if (failedCount > 0) {
        message.warning(
          `已重建 ${data.rebuilt} 条,${failedCount} 条失败。前往列表查看 embedding_status=failed 的条目。`,
        )
      } else if (data.rebuilt === 0 && data.skipped === 0) {
        message.success('当前无可重建的知识条目')
      } else {
        message.success(`已重建 ${data.rebuilt} 条,跳过 ${data.skipped} 条空内容`)
      }
      reload()
    } else {
      // idle 不应在 onRebuild 后立即遇到,但兜底
      rebuilding.value = false
      rebuildProgress.value = null
      stopRebuildPolling()
    }
  } catch {
    if (unmounted) return // 卸载后不再重排,避免孤儿 timer 无限轮询
    rebuildPollTimer = window.setTimeout(pollRebuildOnce, 2000)
  }
}

async function onRebuild() {
  if (rebuilding.value) return
  rebuilding.value = true
  rebuildProgress.value = { processed: 0, total: 0 }
  try {
    await knowledgeApi.rebuild()
    pollRebuildOnce()
  } catch (e) {
    rebuilding.value = false
    rebuildProgress.value = null
    const ax = e as AxiosError<{ error?: string }>
    message.error(ax.response?.data?.error || '启动重建失败')
  }
}

onMounted(async () => {
  // 进入页面时若 server 上还有正在跑的重建任务,接力轮询;否则不发起。
  try {
    const { data } = await knowledgeApi.rebuildStatus()
    if ('tenant_id' in data && data.status === 'running') {
      rebuilding.value = true
      rebuildProgress.value = { processed: data.processed, total: data.total }
      pollRebuildOnce()
    }
  } catch {
    // 静默
  }
})

onBeforeUnmount(() => {
  unmounted = true
  stopRebuildPolling()
  if (flushTimer) clearTimeout(flushTimer)
})

const contentTextareaRef = ref<{ resizableTextArea?: { textArea?: HTMLTextAreaElement } } | null>(null)

// 跳到原文:加载该 item 详情 → 关检索 modal → 开编辑 modal
// → nextTick 后用片段内容前 40 字在 textarea 里定位并 setSelectionRange,
// 浏览器原生 selection 高亮就足够直观,不需要自己实现 mark.js。
async function onJumpToHit(hit: KnowledgeSearchHit) {
  try {
    const { data } = await knowledgeApi.get(hit.item_id)
    Object.assign(editing, data)
    searchOpen.value = false
    editorOpen.value = true
    await nextTick()
    const probe = (hit.content || '').slice(0, 40)
    if (!probe) return
    const el = contentTextareaRef.value?.resizableTextArea?.textArea
    if (!el) return
    const idx = el.value.indexOf(probe)
    if (idx < 0) return
    el.focus()
    el.setSelectionRange(idx, idx + probe.length)
    const linesBefore = el.value.slice(0, idx).split('\n').length
    const lineHeight = parseFloat(getComputedStyle(el).lineHeight || '20') || 20
    el.scrollTop = Math.max(0, (linesBefore - 3) * lineHeight)
  } catch {
    message.warning('跳转失败')
  }
}

onMounted(() => {
  reload()
  loadCategories()
})
</script>

<style scoped>
/* 两栏:左分类导航 + 右知识列表(与图库 GalleryView 一致的视觉) */
.kb-layout { display: flex; align-items: stretch; min-height: 420px; }
.cat-sidebar {
  flex: 0 0 200px;
  border-right: 1px solid var(--g-border-light);
  padding: 16px 8px;
}
.cat-head {
  display: flex; align-items: center; justify-content: space-between;
  padding: 0 8px 10px;
}
.cat-head__title { font-size: 13px; font-weight: 600; color: var(--g-text-2); }
.cat-head__manage { font-size: 12px; cursor: pointer; color: var(--g-primary); }
.cat-list { list-style: none; margin: 0; padding: 0; }
.cat-item {
  display: flex; align-items: center; justify-content: space-between;
  padding: 8px 10px; border-radius: var(--g-radius-md); cursor: pointer;
  font-size: 13px; color: var(--g-text-1); transition: background var(--g-trans-base);
}
.cat-item:hover { background: var(--g-fill-1, #f5f7fa); }
.cat-item.active { background: var(--g-primary-bg-2, #e8f0ff); color: var(--g-primary); font-weight: 600; }
.cat-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; display: inline-flex; align-items: center; gap: 4px; }
.cat-default-tag { transform: scale(0.85); margin: 0; }
.cat-count { font-size: 12px; color: var(--g-text-3); flex: 0 0 auto; margin-left: 6px; }
.kb-main { flex: 1; min-width: 0; padding: 16px; }

/* 工具栏:搜索固定宽在左,按钮组靠右;空间不够时按钮组整体折行(gap 恒定),搜索框与查询按钮永不拆散 */
.kb-toolbar {
  display: flex;
  align-items: flex-start;
  flex-wrap: wrap;
  gap: 8px 12px;
}
.kb-toolbar__search {
  flex: 0 0 auto;
  width: 260px;
}
.kb-toolbar__actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  justify-content: flex-end;
  margin-left: auto;
  flex: 1 1 auto;
  min-width: 0;
}

.move-bar {
  display: flex; align-items: center; gap: 10px;
  margin-bottom: 12px; padding: 8px 12px;
  background: var(--g-fill-1, #f5f7fa); border-radius: var(--g-radius-md);
}
.move-bar__label { font-size: 13px; color: var(--g-text-2); }

/* 分类管理弹窗 */
.cat-mgr__add { display: flex; gap: 8px; margin-bottom: 14px; }
.cat-mgr__row {
  display: flex; align-items: center; gap: 10px;
  padding: 8px 4px; border-bottom: 1px solid var(--g-border-light);
}
.cat-mgr__name { flex: 1; font-size: 13px; color: var(--g-text-1); }
.cat-mgr__count { font-size: 12px; color: var(--g-text-3); margin-left: 6px; }
.cat-mgr__edit { flex: 1; }
.cat-mgr__row a { cursor: pointer; font-size: 12px; }
.cat-mgr__hint { margin: 12px 0 0; font-size: 12px; color: var(--g-text-3); }
.text-danger { color: var(--g-danger); }

@media (max-width: 720px) {
  .kb-layout { flex-direction: column; }
  .cat-sidebar { flex-basis: auto; border-right: none; border-bottom: 1px solid var(--g-border-light); }
  .cat-list { display: flex; flex-wrap: wrap; gap: 6px; }
  .cat-item { flex: 0 0 auto; }
}
.url-import__tip {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.7;
  margin-bottom: 14px;
}
.url-import__input {
  margin-bottom: 10px;
}
</style>
