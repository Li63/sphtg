<template>
  <div class="page-wrap">
    <PageHeader eyebrow="02 创作准备" title="图片素材" subtitle="企业图片素材统一存放 · 仅图片(上传 / 外链 / AI 生成)" />
    <a-card :body-style="{ padding: 0 }">
      <div class="gallery-layout">
        <!-- 左侧分类导航 -->
        <aside class="cat-sidebar">
          <div class="cat-head">
            <span class="cat-head__title">图片分类</span>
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
              <span class="cat-count">{{ cat.image_count }}</span>
            </li>
          </ul>
        </aside>

        <!-- 右侧图片区 -->
        <section class="gallery-main">
          <div class="gallery-toolbar mb-3">
            <!-- 主操作行:左=新增图片的三种方式(唯一主按钮 上传图片,外链/AI 生成为次级);右=查找(搜索 + 来源)。
                 单一主按钮 + 左右分组,消除原来"双蓝主按钮抢焦点 / 五控件平铺无层级"的拥挤。 -->
            <div class="gtb-row gtb-row--main">
              <div v-if="authStore.canManage" class="gtb-add">
                <a-upload
                  multiple
                  :show-upload-list="false"
                  :before-upload="onBeforeUpload"
                  :custom-request="onUpload"
                  accept="image/*"
                >
                  <a-button type="primary" :loading="uploading">
                    <template #icon><UploadOutlined /></template>
                    上传图片
                  </a-button>
                </a-upload>
                <a-button @click="urlOpen = true">
                  <template #icon><LinkOutlined /></template>
                  登记外链
                </a-button>
                <!-- 企业未开通 AI 生图(默认关闭)时整个入口不渲染 -->
                <a-button v-if="authStore.imageGenEnabled" @click="aiOpen = true">
                  <template #icon><ThunderboltOutlined /></template>
                  AI 生成图片
                </a-button>
              </div>
              <div class="gtb-find">
                <a-input-search
                  v-model:value="keyword"
                  placeholder="搜索图片名称"
                  allow-clear
                  class="gtb-search"
                  @search="query"
                />
                <a-select v-model:value="sourceFilter" allow-clear placeholder="来源" class="gtb-source" @change="query">
                  <a-select-option value="upload">上传</a-select-option>
                  <!-- 未开通 AI 生图的企业隐藏该来源筛选(历史 AI 图仍正常展示,只是不提供按此来源筛) -->
                  <a-select-option v-if="authStore.imageGenEnabled" value="ai_generated">AI 生成</a-select-option>
                  <a-select-option value="import">外链</a-select-option>
                </a-select>
              </div>
            </div>
            <!-- 工具行:左=上传落点提示,右=设置/维护(自动标注开关 + 重建向量)。
                 顶部细分隔线 + 整体视觉降级,把低频的设置/维护与高频操作拉开层级。 -->
            <div v-if="authStore.canManage" class="gtb-row gtb-row--utility">
              <span class="gtb-hint">新增图片将存入「{{ uploadCategoryName }}」</span>
              <div class="gtb-tools">
                <a-tooltip title="开启后,上传图片会自动用多模态模型标注(按「图片标注」计费),供「按标注智能选图」">
                  <span class="gtb-switch">
                    <a-switch :checked="autoAnnotate" :loading="autoAnnotateBusy" size="small" @change="onToggleAutoAnnotate" />
                    <span class="gtb-switch__label">上传后自动标注</span>
                  </span>
                </a-tooltip>
                <span class="gtb-divider" aria-hidden="true"></span>
                <a-popconfirm
                  :title="rebuildConfirmTitle"
                  ok-text="开始重建"
                  cancel-text="取消"
                  @confirm="onRebuildEmbeddings"
                >
                  <a-button type="text" size="small" class="gtb-rebuild" :loading="rebuilding">
                    <template #icon><ReloadOutlined /></template>
                    重建智能选图向量{{ activeCategoryId === undefined ? '（全部分类）' : '（本分类）' }}
                  </a-button>
                </a-popconfirm>
              </div>
            </div>
          </div>

          <BatchDeleteBar
            v-if="authStore.canManage"
            v-model="selectedRowKeys"
            :loading="bulkDeleting"
            :confirm-tip="`确认删除选中的 ${selectedRowKeys.length} 张图片?在文章/官网中引用这些图的位置会显示破图`"
            @confirm="onBulkDelete"
          />

          <!-- 选中后批量转移分类 -->
          <div v-if="authStore.canManage && selectedRowKeys.length" class="move-bar">
            <span class="move-bar__label">把选中 {{ selectedRowKeys.length }} 张移动到</span>
            <a-select v-model:value="moveTargetId" placeholder="选择分类" style="width: 180px">
              <a-select-option v-for="cat in categories" :key="cat.id" :value="cat.id">{{ cat.name }}</a-select-option>
            </a-select>
            <a-button type="primary" :disabled="moveTargetId === undefined" :loading="moving" @click="onMoveCategory">移动</a-button>
          </div>

          <a-spin :spinning="loading">
            <a-empty v-if="rows.length === 0" :description="authStore.imageGenEnabled ? '该分类下还没有图片,上传或让 AI 生成一张吧' : '该分类下还没有图片,上传一张吧'" />
            <div v-else class="grid grid--paged">
              <div v-for="r in rows" :key="r.id" class="grid-item"
                :class="{ 'grid-item--selected': selectedRowKeys.includes(r.id) }">
                <a-checkbox v-if="authStore.canManage" class="grid-item__check"
                  :checked="selectedRowKeys.includes(r.id)"
                  @change="(e: any) => toggleSelect(r.id, e.target.checked)"
                />
                <div class="thumb">
                  <img :src="r.url" :alt="r.name" loading="lazy" />
                </div>
                <div class="meta">
                  <div class="title" :title="r.name">{{ r.name }}</div>
                  <a-tag v-if="r.source === 'ai_generated'" color="purple">AI</a-tag>
                  <a-tag v-else-if="r.source === 'import'" color="cyan">外链</a-tag>
                  <a-tag v-else color="default">上传</a-tag>
                </div>
                <div v-if="r.description" class="annot" :title="r.description" @click="authStore.canManage && openAnnot(r)">{{ r.description }}</div>
                <div class="actions">
                  <a :href="r.url" target="_blank">查看</a>
                  <a v-if="authStore.canManage" @click="onRename(r)">重命名</a>
                  <a v-if="authStore.canManage" :title="r.annotation_status === 'done' ? '重新用多模态模型标注' : '用多模态模型自动标注(供智能选图)'" @click="onAnnotate(r)">
                    {{ annotatingId === r.id ? '标注中…' : r.annotation_status === 'done' ? '重标注' : 'AI 标注' }}
                  </a>
                  <a v-if="authStore.canManage" title="查看完整标注并手动改写描述/标签" @click="openAnnot(r)">改写标注</a>
                  <a @click="copy(absUrl(r.url))">复制 URL</a>
                  <a-popconfirm v-if="authStore.canManage" title="确认删除？" @confirm="onDelete(r)">
                    <a class="text-danger">删除</a>
                  </a-popconfirm>
                </div>
              </div>
            </div>
            <div v-if="total > pageSize" class="gallery-pager">
              <a-pagination
                :current="page"
                :page-size="pageSize"
                :total="total"
                :show-size-changer="false"
                show-less-items
                :show-total="(t: number) => `共 ${t} 张`"
                @change="onPageChange"
              />
            </div>
          </a-spin>
        </section>
      </div>
    </a-card>

    <!-- 图库分类管理 -->
    <a-modal v-if="authStore.canManage" v-model:open="catMgrOpen" title="图库分类管理" :footer="null" width="520px">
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
          <span class="cat-mgr__name">{{ item.name }} <span class="cat-mgr__count">{{ item.image_count }} 张</span></span>
          <a @click="startEditCat(item)">重命名</a>
          <a-popconfirm
            :title="`删除「${item.name}」?其下 ${item.image_count} 张图片将移动到默认分类`"
            @confirm="onDeleteCategory(item)"
          >
            <a class="text-danger">删除</a>
          </a-popconfirm>
        </template>
      </div>
      <p class="cat-mgr__hint">默认分类固定存在,不可删除或改名;删除其它分类时,其下图片会自动转移到默认分类。</p>
    </a-modal>

    <!-- 查看 / 改写图片标注:展示完整标注 + 人工编辑描述与标签(供「按标注智能选图」) -->
    <a-modal v-if="authStore.canManage" v-model:open="annotOpen" title="查看 / 改写图片标注" width="560px"
      :confirm-loading="annotSaving" ok-text="保存" @ok="saveAnnot">
      <div v-if="annotItem" class="annot-modal">
        <div class="annot-modal__head">
          <img :src="annotItem.url" :alt="annotItem.name" class="annot-modal__thumb" />
          <div class="annot-modal__info">
            <div class="annot-modal__name" :title="annotItem.name">{{ annotItem.name }}</div>
            <a-tag :color="ANNOT_STATUS[annotItem.annotation_status || 'none'].color">
              {{ ANNOT_STATUS[annotItem.annotation_status || 'none'].label }}
            </a-tag>
          </div>
        </div>
        <a-alert
          type="info" show-icon banner style="margin: 4px 0 12px; border-radius: 8px"
          message="描述与标签会用于「按标注智能选图」。可直接修改后保存,或点「AI 重新标注」让多模态模型重新生成。"
        />
        <a-form layout="vertical">
          <a-form-item label="图片描述(自然语言,智能选图按它匹配文章主题)">
            <a-textarea v-model:value="annotForm.description" :rows="4" :maxlength="500" show-count
              placeholder="如:现代化牙科诊室,医生正在为患者检查牙齿,环境整洁明亮" :disabled="annotSaving" />
          </a-form-item>
          <a-form-item label="检索标签(回车添加,辅助智能选图召回)">
            <a-select v-model:value="annotForm.tags" mode="tags" :token-separators="[',', '，', ' ']"
              placeholder="如:牙科、诊室、口腔、医生" style="width: 100%" :disabled="annotSaving" />
          </a-form-item>
        </a-form>
        <a-button type="link" size="small" style="padding: 0" :loading="annotReAnnotating"
          @click="reAnnotateInModal">
          <template #icon><ThunderboltOutlined /></template>
          AI 重新标注(覆盖上方内容,待保存)
        </a-button>
      </div>
    </a-modal>

    <a-modal v-if="authStore.canManage" v-model:open="urlOpen" title="登记外链图片" @ok="onRegisterURL" :confirm-loading="urlSaving">
      <a-form layout="vertical">
        <a-form-item label="图片 URL" required>
          <a-input v-model:value="urlForm.url" placeholder="https://example.com/foo.png" />
        </a-form-item>
        <a-form-item label="名称(可空,默认取文件名)">
          <a-input v-model:value="urlForm.name" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal v-if="authStore.canManage" v-model:open="aiOpen" title="AI 生成图片" :footer="null" width="640px">
      <a-form layout="vertical">
        <a-form-item label="描述 / 提示词" required>
          <a-textarea v-model:value="aiForm.prompt" :rows="3" placeholder="想要一张什么样的图?可写场景、风格、色调等" :disabled="aiBusy" />
        </a-form-item>
        <a-form-item>
          <a-checkbox v-model:checked="aiForm.auto_save" :disabled="aiBusy">生成完自动入库</a-checkbox>
        </a-form-item>
        <a-button type="primary" :loading="aiBusy" @click="doAI">
          {{ aiBusy ? 'AI 生图中…' : '让 AI 生成' }}
        </a-button>
      </a-form>
      <a-alert v-if="aiBusy" type="info" show-icon class="mt-3"
        message="AI 生图通常 1-3 分钟,可关闭弹窗去做其他事,完成后图片会自动入库" />
      <div v-if="aiResult.url" class="mt-3">
        <img :src="aiResult.url" class="ai-preview" />
        <div class="mt-2 text-sm text-gray-500">优化后的提示词:{{ aiResult.prompt }}</div>
      </div>
    </a-modal>

    <a-modal v-model:open="renameOpen" title="重命名图片" @ok="doRename" :confirm-loading="renaming">
      <a-input v-model:value="renameValue" />
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { isInsufficientCreditsError } from '@/api/client'
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import { ThunderboltOutlined, UploadOutlined, LinkOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { galleryApi, isJobTerminal, type GalleryItem, type ImageCategory, type ImageJob } from '@/api/gallery'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()

// 提取后端返回的友好错误文案。
function errMsg(err: unknown): string {
  return (err as { response?: { data?: { error?: string } } })?.response?.data?.error || ''
}

const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)
function toggleSelect(id: number, checked: boolean) {
  const set = new Set(selectedRowKeys.value)
  if (checked) set.add(id); else set.delete(id)
  selectedRowKeys.value = Array.from(set)
}
async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await galleryApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 张`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

const rows = ref<GalleryItem[]>([])
const loading = ref(false)
const keyword = ref('')
const sourceFilter = ref<string | undefined>()

// 分页:后端 /portal/gallery 支持 page + page_size 并回传 total。此前前端只取 page_size=60 且无翻页 UI →
// 超过 60 张的图被静默丢弃看不到,且整页被撑长。改为真正的服务端分页 + 底部页码控件。
const PAGE_SIZE = 30
const pageSize = PAGE_SIZE
const page = ref(1)
const total = ref(0)

// ── 分类导航 ────────────────────────────────────────────────────────────────
// activeCategoryId: undefined=全部(不过滤);0=默认分类;>0=用户分类。
const categories = ref<ImageCategory[]>([])
const activeCategoryId = ref<number | undefined>(undefined)
const totalCount = computed(() => categories.value.reduce((s, c) => s + c.image_count, 0))
const userCategories = computed(() => categories.value.filter((c) => !c.is_default))
// 上传落点:当前选中分类;选「全部」时落默认分类(0)。
const uploadCategoryId = computed(() => activeCategoryId.value ?? 0)
const uploadCategoryName = computed(
  () => categories.value.find((c) => c.id === uploadCategoryId.value)?.name || '默认分类',
)

async function loadCategories() {
  try {
    const { data } = await galleryApi.listCategories()
    categories.value = data.items
  } catch {
    // 静默,不影响图片列表
  }
}

function selectCategory(id: number | undefined) {
  activeCategoryId.value = id
  selectedRowKeys.value = []
  page.value = 1
  reload()
}

// query 用于筛选条件变化(搜索/来源/查询按钮):重置到第 1 页再拉。
function query() {
  page.value = 1
  reload()
}

// onPageChange 翻页:换页后清空选中(避免跨页批量误操作),保留筛选条件。
function onPageChange(p: number) {
  page.value = p
  selectedRowKeys.value = []
  reload()
}

async function reload() {
  loading.value = true
  try {
    const { data } = await galleryApi.list({
      keyword: keyword.value || undefined,
      source: sourceFilter.value,
      category_id: activeCategoryId.value,
      page: page.value,
      page_size: pageSize,
    })
    rows.value = data.items
    total.value = data.total ?? data.items.length
    // 删除最后一页最后一张后该页变空:回退一页重拉,避免停在空页。
    if (rows.value.length === 0 && page.value > 1) {
      page.value -= 1
      await reload()
    }
  } finally {
    loading.value = false
  }
}

// ── 批量转移分类 ─────────────────────────────────────────────────────────────
const moveTargetId = ref<number | undefined>(undefined)
const moving = ref(false)
async function onMoveCategory() {
  if (moveTargetId.value === undefined || !selectedRowKeys.value.length) return
  moving.value = true
  try {
    const { data } = await galleryApi.moveCategory(selectedRowKeys.value, moveTargetId.value)
    message.success(`已移动 ${data.moved} 张`)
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
    await galleryApi.createCategory({ name })
    newCatName.value = ''
    message.success('已新建分类')
    await loadCategories()
  } catch (err) {
    message.error(errMsg(err) || '新建失败')
  } finally {
    catSaving.value = false
  }
}
function startEditCat(item: ImageCategory) {
  editingCatId.value = item.id
  editingCatName.value = item.name
}
function cancelEditCat() {
  editingCatId.value = null
  editingCatName.value = ''
}
async function onSaveCategory(item: ImageCategory) {
  const name = editingCatName.value.trim()
  if (!name) {
    message.warning('名称不能为空')
    return
  }
  try {
    await galleryApi.updateCategory(item.id, { name })
    message.success('已保存')
    editingCatId.value = null
    await loadCategories()
  } catch (err) {
    message.error(errMsg(err) || '保存失败')
  }
}
async function onDeleteCategory(item: ImageCategory) {
  try {
    await galleryApi.removeCategory(item.id)
    message.success('已删除,图片已转移到默认分类')
    if (activeCategoryId.value === item.id) activeCategoryId.value = undefined
    await Promise.all([loadCategories(), reload()])
  } catch (err) {
    message.error(errMsg(err) || '删除失败')
  }
}

function onBeforeUpload(file: File) {
  if (!file.type.startsWith('image/')) {
    message.error(`「${file.name}」不是图片,已跳过`)
    return false
  }
  if (file.size > 20 * 1024 * 1024) {
    message.error(`「${file.name}」超过 20 MB,已跳过`)
    return false
  }
  return true
}

// 多选上传:a-upload multiple 会对每个文件分别调 before-upload + custom-request。
// 用 inFlight 计数维持按钮 loading,用去抖 flush 在整批结束后只弹一次汇总 + 只刷新一次。
const uploading = ref(false)
let uploadInFlight = 0
const uploadBatch = reactive({ ok: 0, fail: 0 })
let uploadFlushTimer: ReturnType<typeof setTimeout> | null = null
let galleryUnmounted = false

function scheduleUploadFlush(catName: string) {
  if (uploadFlushTimer) clearTimeout(uploadFlushTimer)
  uploadFlushTimer = setTimeout(() => {
    uploadFlushTimer = null
    const { ok, fail } = uploadBatch
    uploadBatch.ok = 0
    uploadBatch.fail = 0
    if (galleryUnmounted) return // 卸载后到达的迟到上传:不再提示/刷新
    if (ok) message.success(`已上传 ${ok} 张到「${catName}」${fail ? `,${fail} 张失败` : ''}`)
    else if (fail) message.error(`上传失败 ${fail} 张`)
    Promise.all([reload(), loadCategories()])
  }, 400)
}

async function onUpload(options: { file: File; onSuccess?: (r: unknown) => void; onError?: (e: Error) => void }) {
  const catName = uploadCategoryName.value
  uploadInFlight++
  uploading.value = true
  const form = new FormData()
  form.append('file', options.file)
  form.append('name', options.file.name)
  form.append('category_id', String(uploadCategoryId.value))
  try {
    await galleryApi.upload(form)
    options.onSuccess?.({})
    uploadBatch.ok++
  } catch (e) {
    options.onError?.(e as Error)
    uploadBatch.fail++
  } finally {
    uploadInFlight--
    // 整批结束才弹一次汇总 + 刷新一次(避免慢文件/并发上限导致拆条、多次刷新)。
    if (uploadInFlight === 0) {
      uploading.value = false
      scheduleUploadFlush(catName)
    }
  }
}

async function onDelete(r: GalleryItem) {
  await galleryApi.remove(r.id)
  message.success('已删除')
  reload()
}

// 上传后自动标注开关(企业级,默认开)。
const autoAnnotate = computed(() => (authStore.tenant?.image_auto_annotate ?? 1) === 1)
const autoAnnotateBusy = ref(false)
async function onToggleAutoAnnotate(checked: boolean) {
  const enabled = checked ? 1 : 0
  autoAnnotateBusy.value = true
  try {
    await galleryApi.setAutoAnnotate(enabled)
    if (authStore.tenant) authStore.tenant.image_auto_annotate = enabled
    message.success(enabled ? '已开启上传后自动标注' : '已关闭上传后自动标注')
  } catch (err) {
    message.error(errMsg(err) || '设置失败')
  } finally {
    autoAnnotateBusy.value = false
  }
}

// 重建智能选图向量(R8):未标注图标注并计费,已标注图免费重建向量。可按当前分类或全部。
const rebuilding = ref(false)
const rebuildConfirmTitle = computed(
  () =>
    `将为${activeCategoryId.value === undefined ? '全部分类' : '本分类'}重建智能选图向量。未标注图片会用多模态模型标注并按「图片标注」计费;已标注图片仅免费重建向量。确定开始?`,
)
async function onRebuildEmbeddings() {
  rebuilding.value = true
  try {
    const { data } = await galleryApi.rebuildEmbeddings(activeCategoryId.value)
    if (!data.started) {
      message.info(data.message || '该范围内没有可重建的图片')
      return
    }
    if (data.to_annotate > 0) {
      message.success(
        `已开始:共 ${data.total} 张;其中 ${data.to_annotate} 张未标注将标注并计费(约 ${data.est_credits} 算力),${data.to_embed} 张已标注免费重建向量。可在图库观察标注状态更新。`,
      )
    } else {
      message.success(`已开始为 ${data.total} 张已标注图片免费重建向量(无未标注图片,不计费)。`)
    }
  } catch (e) {
    if (!isInsufficientCreditsError(e)) {
      message.error(errMsg(e) || '重建失败')
    }
  } finally {
    rebuilding.value = false
  }
}

// 标注状态中文映射(查看/改写弹窗用)。
const ANNOT_STATUS: Record<string, { label: string; color: string }> = {
  none: { label: '未标注', color: 'default' },
  pending: { label: '标注中', color: 'processing' },
  done: { label: '已标注', color: 'success' },
  failed: { label: '标注失败', color: 'error' },
}

// 把 tags(后端 json.RawMessage,前端 unknown)安全解析成 string[]:可能是数组/JSON 串/null/非法。
function parseTags(raw: unknown): string[] {
  if (Array.isArray(raw)) return raw.filter((t) => typeof t === 'string' && t.trim()).map((t) => String(t).trim())
  if (typeof raw === 'string' && raw.trim()) {
    try {
      const arr = JSON.parse(raw)
      if (Array.isArray(arr)) return arr.filter((t) => typeof t === 'string' && t.trim()).map((t) => String(t).trim())
    } catch {
      // 非 JSON 串:按分隔符兜底切词
      return raw.split(/[,，\s]+/).map((t) => t.trim()).filter(Boolean)
    }
  }
  return []
}

// ── 查看 / 改写标注弹窗(R2:人工查看并改写图片标注) ─────────────────────────
const annotOpen = ref(false)
const annotSaving = ref(false)
const annotReAnnotating = ref(false)
const annotItem = ref<GalleryItem | null>(null)
const annotForm = reactive<{ description: string; tags: string[] }>({ description: '', tags: [] })

function openAnnot(r: GalleryItem) {
  annotItem.value = r
  annotForm.description = r.description || ''
  annotForm.tags = parseTags(r.tags)
  annotOpen.value = true
}

// 弹窗内「AI 重新标注」:覆盖表单内容(待用户确认后保存),不直接落库。
async function reAnnotateInModal() {
  if (!annotItem.value) return
  annotReAnnotating.value = true
  try {
    const { data } = await galleryApi.annotate(annotItem.value.id)
    annotForm.description = data.description || ''
    annotForm.tags = parseTags(data.tags)
    // annotate 已落库并置 done;同步回卡片现值。
    annotItem.value.description = data.description
    annotItem.value.annotation_status = 'done'
    message.success('已重新标注,可继续修改后保存')
  } catch (e) {
    if (!isInsufficientCreditsError(e)) message.error(errMsg(e) || '标注失败,请确认平台已配置多模态模型')
  } finally {
    annotReAnnotating.value = false
  }
}

async function saveAnnot() {
  if (!annotItem.value) return
  const desc = annotForm.description.trim()
  if (!desc) { message.warning('描述不能为空'); return }
  annotSaving.value = true
  try {
    await galleryApi.setAnnotation(annotItem.value.id, desc, annotForm.tags)
    // 回写卡片现值(setAnnotation 后端会把状态置 done)。
    annotItem.value.description = desc
    annotItem.value.tags = annotForm.tags
    annotItem.value.annotation_status = 'done'
    annotOpen.value = false
    message.success('标注已保存')
  } catch (e) {
    message.error(errMsg(e) || '保存失败')
  } finally {
    annotSaving.value = false
  }
}

// 用多模态模型给图片自动标注(供「按标注智能选图」);可重复触发=重新标注。
const annotatingId = ref<number | null>(null)
async function onAnnotate(r: GalleryItem) {
  annotatingId.value = r.id
  try {
    const { data } = await galleryApi.annotate(r.id)
    if (!data.description) {
      // 并发去重:该图正被其它路径标注中(后端返回空),不覆盖现值,提示稍后刷新。
      message.info('该图片正在标注中,请稍后刷新查看')
      return
    }
    r.description = data.description
    r.annotation_status = 'done'
    message.success('已自动标注')
  } catch (e) {
    if (!isInsufficientCreditsError(e)) message.error(errMsg(e) || '标注失败,请确认平台已配置多模态模型')
  } finally {
    annotatingId.value = null
  }
}

function copy(text: string) {
  navigator.clipboard?.writeText(text).then(() => message.success('已复制'))
}

// 把库里的相对路径(/uploads/...) 拼成完整 URL,绝对 URL 直接返回。
// 后端 MediaHandler 当前用 PublicBase="/uploads" 入库,所以前端复制时按当前域名补齐。
function absUrl(url: string): string {
  if (!url) return url
  if (/^https?:\/\//i.test(url)) return url
  if (url.startsWith('//')) return window.location.protocol + url
  if (url.startsWith('/')) return window.location.origin + url
  return url
}

const urlOpen = ref(false)
const urlSaving = ref(false)
const urlForm = reactive({ url: '', name: '' })
async function onRegisterURL() {
  if (!urlForm.url) { message.warning('URL 必填'); return }
  urlSaving.value = true
  try {
    await galleryApi.registerURL({ url: urlForm.url, name: urlForm.name || undefined, category_id: uploadCategoryId.value })
    urlOpen.value = false
    urlForm.url = ''; urlForm.name = ''
    message.success(`已登记到「${uploadCategoryName.value}」`)
    await Promise.all([reload(), loadCategories()])
  } finally {
    urlSaving.value = false
  }
}

// AI 生图(异步任务模式):
// 1. 提交任务立即返回 job_id,启动 2s 轮询
// 2. 任务进终态后,成功则把 result_url 显示出来 + 刷新图库列表
// 3. 用户关闭弹窗 / 离开图库页 timer 会被清,但后端 worker 继续跑 — 下次回来
//    onMounted resumeRunningJob 会按 scene=gallery 找到那条 running 任务接上
const POLL_INTERVAL_MS = 2000
const aiOpen = ref(false)
const aiBusy = ref(false)
const aiForm = reactive({ prompt: '', auto_save: true })
const aiResult = reactive<{ url: string; prompt: string }>({ url: '', prompt: '' })
const activeJob = ref<ImageJob | null>(null)
let pollTimer: ReturnType<typeof setTimeout> | null = null

function clearPollTimer() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

async function pollJobOnce() {
  if (!activeJob.value) {
    aiBusy.value = false
    return
  }
  try {
    const { data } = await galleryApi.getImageJob(activeJob.value.id)
    activeJob.value = data
    if (!isJobTerminal(data.status)) {
      pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS)
      return
    }
    aiBusy.value = false
    if (data.status === 'succeeded' && data.result_url) {
      aiResult.url = data.result_url
      aiResult.prompt = data.prompt_enhanced || data.prompt_raw
      if (data.media_id > 0) {
        message.success('已生成并入库')
        Promise.all([reload(), loadCategories()])
      } else {
        message.success('生图成功')
      }
    } else if (data.status === 'failed') {
      message.error(data.error_message || 'AI 生图失败,请重试')
    } else if (data.status === 'cancelled') {
      message.info('AI 生图已取消')
    }
    activeJob.value = null
  } catch {
    // 单次轮询失败:任务在后端还在跑,加长间隔继续轮询
    pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS * 2)
  }
}

function startPolling(job: ImageJob) {
  activeJob.value = job
  aiBusy.value = true
  clearPollTimer()
  pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS)
}

async function doAI() {
  if (!aiForm.prompt) { message.warning('请输入提示词'); return }
  if (aiBusy.value) return
  aiBusy.value = true
  aiResult.url = ''
  aiResult.prompt = ''
  try {
    const { data } = await galleryApi.submitImageJob({
      prompt: aiForm.prompt,
      scene: 'gallery',
      auto_save: aiForm.auto_save,
      save_category_id: uploadCategoryId.value,
    })
    message.info('AI 生图任务已提交')
    startPolling(data)
  } catch (err) {
    aiBusy.value = false
    const e = err as { response?: { data?: { error?: string } } }
    if (!isInsufficientCreditsError(err)) message.error(e?.response?.data?.error || 'AI 生图提交失败')
  }
}

// 原地恢复:进入页面时拉一遍是否有正在跑的图库生图任务,有就直接接上轮询。
// 不自动打开弹窗,只把 aiBusy 维持为 true(用户再次点开弹窗时能看到 loading + 提示)
async function resumeRunningJob() {
  try {
    const { data } = await galleryApi.findRunningJob('gallery')
    const running = data.items?.[0]
    if (running) startPolling(running)
  } catch {
    // 静默,不影响主流程
  }
}

const renameOpen = ref(false)
const renaming = ref(false)
const renameValue = ref('')
const renameTarget = ref<GalleryItem | null>(null)
function onRename(r: GalleryItem) {
  renameTarget.value = r
  renameValue.value = r.name
  renameOpen.value = true
}
async function doRename() {
  if (!renameTarget.value || !renameValue.value.trim()) {
    message.warning('名称不能为空')
    return
  }
  renaming.value = true
  try {
    await galleryApi.rename(renameTarget.value.id, renameValue.value.trim())
    renameOpen.value = false
    message.success('已重命名')
    reload()
  } finally {
    renaming.value = false
  }
}

onMounted(async () => {
  await Promise.all([reload(), loadCategories()])
  await resumeRunningJob()
})

onBeforeUnmount(() => {
  galleryUnmounted = true
  clearPollTimer()
  if (uploadFlushTimer) clearTimeout(uploadFlushTimer)
})
</script>

<style scoped>
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 16px;
}
.gallery-pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 18px;
}
.grid-item {
  position: relative;
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-md);
  background: var(--g-bg-card);
  overflow: hidden;
  transition: all var(--g-trans-base);
}
.grid-item:hover { border-color: var(--g-primary-border); box-shadow: var(--g-shadow-md); }
.grid-item--selected { border-color: var(--g-primary); box-shadow: 0 0 0 2px var(--g-primary-bg-2); }
.grid-item__check {
  position: absolute; top: 6px; left: 6px; z-index: 2;
  background: rgba(255, 255, 255, 0.9); border-radius: 4px; padding: 2px;
}
.thumb {
  aspect-ratio: 1 / 1;
  background: var(--g-bg-subtle);
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
.thumb img { width: 100%; height: 100%; object-fit: cover; }
.meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 10px 4px;
}
.title {
  font-size: 13px;
  color: var(--g-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  margin-right: 6px;
}
.annot {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  padding: 0 8px 4px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
.annot:hover { color: var(--g-primary); }
.annot-modal__head {
  display: flex;
  gap: 12px;
  align-items: center;
  margin-bottom: 8px;
}
.annot-modal__thumb {
  width: 88px;
  height: 88px;
  object-fit: cover;
  border-radius: 8px;
  flex: 0 0 auto;
  background: var(--g-fill-2, #f1f5f9);
}
.annot-modal__info { min-width: 0; }
.annot-modal__name {
  font-weight: 600;
  margin-bottom: 6px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.actions {
  display: flex;
  gap: 12px;
  padding: 6px 10px 10px;
  font-size: 12px;
  color: var(--g-text-3);
  flex-wrap: wrap;
}
.actions a { cursor: pointer; }
.actions a:hover { color: var(--g-primary); }
.text-danger { color: var(--g-danger); }
.ai-preview { max-width: 100%; border-radius: 8px; border: 1px solid var(--g-border-light); }

/* 两栏:左分类导航 + 右图片区 */
.gallery-layout { display: flex; align-items: stretch; min-height: 420px; }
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
.gallery-main { flex: 1; min-width: 0; padding: 16px; }
/* 顶部工具栏:两层信息架构
   - 主操作行(gtb-row--main):左=新增图片动作组(唯一主按钮 上传图片),右=查找组(搜索+来源),
     space-between 让两组贴两端;放不下时整组换行,各自左对齐,无中缝空隙。
   - 工具行(gtb-row--utility):落点提示 + 设置/维护(自动标注开关、重建向量),顶部细分隔线 +
     整体降级(更小字号、更淡颜色),与高频操作拉开层级。
   旧的"两行都是按钮平铺、双蓝主按钮抢焦点、超长按钮压垮整行、勾选框混在按钮里"已重做。 */
.gallery-toolbar { display: flex; flex-direction: column; gap: var(--g-space-3); }
.gtb-row { display: flex; align-items: center; gap: var(--g-space-3); flex-wrap: wrap; }
.gtb-row--main { justify-content: space-between; }
.gtb-add { display: flex; align-items: center; gap: var(--g-space-2); flex-wrap: wrap; }
.gtb-find { display: flex; align-items: center; gap: var(--g-space-2); flex-wrap: wrap; }
.gtb-search { width: 220px; }
.gtb-source { width: 128px; }

.gtb-row--utility {
  justify-content: space-between;
  padding-top: var(--g-space-3);
  border-top: 1px solid var(--g-border-light);
}
.gtb-hint { font-size: var(--g-fs-xs); color: var(--g-text-3); white-space: nowrap; }
.gtb-tools { display: flex; align-items: center; gap: var(--g-space-3); flex-wrap: wrap; }
.gtb-switch { display: inline-flex; align-items: center; gap: var(--g-space-2); white-space: nowrap; }
.gtb-switch__label { font-size: var(--g-fs-sm); color: var(--g-text-2); }
.gtb-divider { width: 1px; height: 16px; background: var(--g-border); }
.gtb-rebuild { color: var(--g-text-3) !important; }
.gtb-rebuild:hover { color: var(--g-primary) !important; }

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

@media (max-width: 720px) {
  .gallery-layout { flex-direction: column; }
  .cat-sidebar { flex-basis: auto; border-right: none; border-bottom: 1px solid var(--g-border-light); }
  .cat-list { display: flex; flex-wrap: wrap; gap: 6px; }
  .cat-item { flex: 0 0 auto; }
  /* 窄屏:查找组占满整行,搜索框自适应拉伸,避免固定 220px 溢出 */
  .gtb-find { width: 100%; }
  .gtb-search { flex: 1; width: auto; min-width: 140px; }
  .gtb-source { flex: 0 0 auto; }
}
</style>
