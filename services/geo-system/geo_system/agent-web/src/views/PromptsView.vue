<template>
  <div class="page">
    <PageHeader title="提示词模板中心" description="自建模板供旗下企业拉取；平台公共提示词由平台统一维护并自动共享。" eyebrow="PROMPT LIBRARY">
      <template #actions><a-space wrap>
        <a-button v-if="tab === 'mine'" @click="openCatMgr">
          <template #icon><TagsOutlined /></template>
          分类管理
        </a-button>
        <a-button v-if="tab === 'mine'" @click="openAI">
          <template #icon><ThunderboltOutlined /></template>
          AI 生成模板
        </a-button>
        <a-button v-if="tab === 'mine'" type="primary" @click="openCreate">
          <template #icon><PlusOutlined /></template>
          新建模板
        </a-button>
      </a-space></template>
    </PageHeader>

    <a-alert v-if="platformSettingSupported" type="info" show-icon class="mb-3">
      <template #message>
        向旗下企业开放平台公共提示词
        <a-switch :checked="platformPromptsEnabled" :loading="platformSettingBusy" style="margin-left: 12px" @change="onPlatformSettingChange" />
      </template>
    </a-alert>

    <a-tabs v-model:active-key="tab" @change="onTabChange">
      <a-tab-pane key="mine" tab="我的模板" />
      <a-tab-pane key="platform" tab="平台模板" />
    </a-tabs>

    <FilterToolbar>
      <a-space>
        <a-input-search
          v-model:value="keyword"
          placeholder="搜索名称 / 描述"
          style="width: 320px"
          allow-clear
          @search="onSearch"
        />
        <!-- 分类筛选:我的=字典+未分类哨兵;平台=平台在用分类名(marketplaceCategories) -->
        <a-select
          v-if="tab === 'mine'"
          v-model:value="filterCategory"
          :options="filterCatOpts"
          placeholder="全部分类"
          allow-clear
          style="width: 160px"
          @change="() => { page = 1; void reload() }"
        />
        <a-select
          v-else
          v-model:value="mpCategory"
          :options="mpCatOpts"
          placeholder="全部分类"
          allow-clear
          style="width: 160px"
          @change="() => { page = 1; void reload() }"
        />
      </a-space>
    </FilterToolbar>

    <SectionCard flush><a-table
      :columns="tab === 'mine' ? mineColumns : platformColumns"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :scroll="{ x: tableScrollX }"
      :pagination="{
        current: page,
        pageSize,
        total,
        showSizeChanger: true,
        showTotal: (t: number) => `共 ${t} 条`,
        onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
      }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <span class="tpl-name">{{ record.name }}</span>
        </template>
        <template v-else-if="column.key === 'category'">
          <a-tag v-if="record.category">{{ record.category }}</a-tag>
          <span v-else class="cat-none">未分类</span>
        </template>
        <template v-else-if="column.key === 'source'">
          <a-tooltip v-if="(record.source_system_id || 0) > 0" title="历史上游副本，正文受保护">
            <a-tag color="orange">上游</a-tag>
          </a-tooltip>
          <a-tag v-else>自建</a-tag>
        </template>
        <template v-else-if="column.key === 'meta'">
          <a-tag v-if="record.article_type">{{ record.article_type }}</a-tag>
          <a-tag v-if="record.industry" color="blue">{{ record.industry }}</a-tag>
          <span v-if="!record.article_type && !record.industry" class="muted">—</span>
        </template>
        <template v-else-if="column.key === 'enabled'">
          <a-switch
            v-if="tab === 'mine'"
            :checked="record.enabled === 1"
            checked-children="上架"
            un-checked-children="下架"
            @change="(v: boolean) => onToggle(record, v)"
          />
          <a-tag v-else :color="record.enabled === 1 ? 'green' : 'default'">
            {{ record.enabled === 1 ? '可用' : '已停用' }}
          </a-tag>
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space v-if="tab === 'mine'">
            <a-button type="link" size="small" @click="openEdit(record)">编辑</a-button>
            <a-popconfirm
              title="确认删除该模板?客户已拉取的副本不受影响,但模板中心将不再展示。"
              ok-text="删除"
              cancel-text="再想想"
              @confirm="onDelete(record)"
            >
              <a-button type="link" size="small" danger>删除</a-button>
            </a-popconfirm>
          </a-space>
          <a-button v-else-if="nodePromptMode" type="link" size="small" :loading="pullingId === record.id" @click="onPull(record)">拉取</a-button>
        </template>
      </template>
    </a-table></SectionCard>

    <!-- 新建 / 编辑(自建与拉取的上游副本正文均可编辑;仅存量旧版加密副本正文只读提示) -->
    <a-modal
      v-model:open="editorOpen"
      :title="editing.id ? '编辑模板' : '新建模板'"
      width="760px"
      :confirm-loading="saving"
      :destroy-on-close="true"
      @ok="onSave"
    >
      <a-form layout="vertical">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" :maxlength="120" placeholder="如:本地生活种草文模板" />
        </a-form-item>
        <div class="grid-2">
          <a-form-item label="文章类型">
            <a-select
              v-model:value="editing.article_type"
              :options="ARTICLE_TYPE_OPTS"
              placeholder="排行榜 / 对比测评 / 问答 / 指南 / 场景体验 / 通用"
              allow-clear
            />
          </a-form-item>
          <a-form-item label="面向行业">
            <a-input v-model:value="editing.industry" :maxlength="60" placeholder="如:口腔医疗(留空=通用)" />
          </a-form-item>
        </div>
        <a-form-item label="描述">
          <a-input v-model:value="editing.description" :maxlength="500" placeholder="给客户看的一句话说明(模板中心展示)" />
        </a-form-item>
        <a-form-item label="分类">
          <a-select
            v-model:value="editing.category"
            :options="editorCatOpts"
            placeholder="未分类"
            allow-clear
            style="width: 260px"
          />
        </a-form-item>
        <!-- 从平台拉取的副本固定锁定:正文保留在服务端供生成使用,接口和页面均不展示。 -->
        <a-form-item v-if="editing.content_locked === 1" label="模板正文">
          <a-alert
            type="info"
            show-icon
            message="🔒 此模板来自平台模板中心,正文受保护,不能查看或修改,但不影响生成。名称、类型、行业、描述和上下架仍可调整。"
          />
        </a-form-item>
        <a-form-item v-else label="模板正文" required>
          <a-textarea
            v-model:value="editing.content"
            :auto-size="{ minRows: 10, maxRows: 24 }"
            placeholder="给生成文章的 AI 看的指令;动态字段用 {{variable_name}} 占位,如 {{topic}}、{{keywords}}、{{word_count_range}}"
          />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- AI 生成(对齐节点:可选已有模板作范文 + 生成预览 / 生成并直接保存 / 填入编辑器) -->
    <a-modal
      v-model:open="aiOpen"
      title="AI 生成模板"
      width="760px"
      :destroy-on-close="true"
      :footer="null"
    >
      <a-form layout="vertical">
        <a-form-item label="模板用途" required>
          <a-textarea
            v-model:value="ai.purpose"
            :auto-size="{ minRows: 2, maxRows: 4 }"
            :maxlength="300"
            placeholder="如:为本地口腔门诊客户生成种草型科普文章"
          />
        </a-form-item>
        <div class="grid-2">
          <a-form-item label="文章类型">
            <a-select v-model:value="ai.article_type" :options="ARTICLE_TYPE_OPTS" placeholder="排行榜 / 对比测评 / 问答 / 指南 / 场景体验 / 通用" allow-clear />
          </a-form-item>
          <a-form-item label="面向行业">
            <a-input v-model:value="ai.industry" :maxlength="60" placeholder="留空=通用" />
          </a-form-item>
        </div>
        <a-form-item label="分类">
          <a-select v-model:value="ai.category" :options="editorCatOpts" placeholder="未分类" allow-clear style="width: 260px" />
        </a-form-item>
        <a-form-item label="模板名称(可空,留空自动起名)">
          <a-input v-model:value="ai.name" :maxlength="120" placeholder="保存后展示给客户的名称" />
        </a-form-item>
        <a-form-item label="从已有模板选范文(可选)">
          <a-select
            v-model:value="refTemplateId"
            :options="refTemplateOpts"
            :loading="refLoading"
            placeholder="选一个已有模板,自动把其正文填入下方参考范文"
            allow-clear
            show-search
            option-filter-prop="label"
            @change="onPickRefTemplate"
          />
        </a-form-item>
        <a-form-item label="参考范文(可选,AI 会模仿其语气结构)">
          <a-textarea
            v-model:value="ai.reference"
            :auto-size="{ minRows: 3, maxRows: 8 }"
            placeholder="粘贴一篇希望模仿语气/结构的范文(可空)"
          />
        </a-form-item>
        <a-space>
          <a-button type="primary" :loading="aiGenerating" @click="doAIGenerate(false)">生成预览</a-button>
          <a-button :loading="aiGenerating" @click="doAIGenerate(true)">生成并直接保存</a-button>
          <span class="muted">直接保存会立即出现在「我的模板」;预览则可修改后再保存</span>
        </a-space>
      </a-form>
      <template v-if="ai.preview">
        <a-divider style="margin: 12px 0" />
        <a-form layout="vertical">
          <a-form-item label="生成结果(可编辑)">
            <a-textarea v-model:value="ai.preview" :auto-size="{ minRows: 8, maxRows: 20 }" />
          </a-form-item>
        </a-form>
        <a-space>
          <a-button type="primary" :loading="aiSaving" @click="saveFromPreview">保存为我的模板</a-button>
          <a-button :loading="aiGenerating" @click="doAIGenerate(false)">重新生成</a-button>
          <a-button type="link" @click="copyToEditor">填入「新建模板」编辑器</a-button>
        </a-space>
      </template>
    </a-modal>

    <!-- 分类管理(0170):字典行可改名/删除;「模板携带」名可一键纳入管理 -->
    <a-modal v-model:open="catMgrOpen" title="分类管理" width="560px" :footer="null">
      <div class="cat-mgr-head">
        <a-input
          v-model:value="newCatName"
          placeholder="新分类名称(20 字以内)"
          style="width: 300px"
          @press-enter="onCreateCategory"
        />
        <a-button type="primary" :loading="catBusy" @click="onCreateCategory">新增分类</a-button>
      </div>
      <a-table
        :columns="catColumns"
        :data-source="catList"
        :loading="catLoading"
        :pagination="false"
        row-key="name"
        size="small"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'cat_name'">
            <span>{{ record.name }}</span>
            <a-tag v-if="!record.id" color="orange" style="margin-left: 6px">模板携带</a-tag>
          </template>
          <template v-else-if="column.key === 'cat_actions'">
            <a-space>
              <template v-if="record.id">
                <a-button type="link" size="small" @click="openRenameCat(record)">重命名</a-button>
                <a-popconfirm title="确认删除该分类?" @confirm="onDeleteCategory(record)">
                  <a-button type="link" size="small" danger>删除</a-button>
                </a-popconfirm>
              </template>
              <a-button v-else type="link" size="small" :loading="catBusy" @click="onAdoptCategory(record)">
                纳入管理
              </a-button>
            </a-space>
          </template>
        </template>
      </a-table>
      <div class="hint mt-2">
        「模板携带」= 模板使用但尚未纳入分类字典的名称；「纳入管理」建同名分类后即可重命名/删除。重命名会同步更新本代理该分类下的模板。
      </div>
    </a-modal>

    <a-modal v-model:open="renameCatOpen" title="重命名分类" :confirm-loading="catBusy" @ok="onRenameCategory">
      <a-input v-model:value="renameCatName" placeholder="新名称(20 字以内)" @press-enter="onRenameCategory" />
      <div class="hint mt-1">重命名会把本代理该分类下模板的分类一并改名。</div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
// 代理自建模板供旗下企业拉取；平台模板在中心直接共享给企业。
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined, TagsOutlined, ThunderboltOutlined } from '@ant-design/icons-vue'
import { promptsApi, UNCATEGORIZED, type PromptCategory, type PromptTemplate } from '@/api/prompts'
import { agentApi } from '@/api/agent'
import PageHeader from '@/components/ui/PageHeader.vue'
import FilterToolbar from '@/components/ui/FilterToolbar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'

// 文章类型字典(与节点模板中心同款下拉,替代自由输入,防口径漂移)。
const ARTICLE_TYPE_OPTS = [
  { value: '排行榜', label: '排行榜' },
  { value: '对比测评', label: '对比测评' },
  { value: '问答', label: '问答' },
  { value: '指南', label: '指南' },
  { value: '场景体验', label: '场景体验' },
  { value: '通用', label: '通用' },
]

const tab = ref<'mine' | 'platform'>('mine')
const keyword = ref('')
const rows = ref<PromptTemplate[]>([])
const loading = ref(false)
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)
const platformSettingSupported = ref(false)
const nodePromptMode = ref(false)
const platformPromptsEnabled = ref(true)
const platformSettingBusy = ref(false)

async function loadPlatformSetting() {
  try {
    const { data } = await agentApi.getPlatformPromptsSetting()
    platformSettingSupported.value = data.available !== false
    nodePromptMode.value = data.available === false
    platformPromptsEnabled.value = data.enabled === 1
  } catch { platformSettingSupported.value = false }
}

async function onPlatformSettingChange(enabled: boolean) {
  platformSettingBusy.value = true
  try {
    await agentApi.savePlatformPromptsSetting(enabled ? 1 : 0)
    platformPromptsEnabled.value = enabled
    message.success(enabled ? '旗下企业已可使用平台公共提示词' : '已关闭旗下企业的平台公共提示词')
  } finally { platformSettingBusy.value = false }
}

// 分类筛选(0170):两 tab 各自独立——「我的」支持未分类哨兵;「平台」选项来自平台在用分类名。
const filterCategory = ref<string | undefined>()
const mpCategory = ref<string | undefined>()
const mpCatOpts = ref<{ value: string; label: string }[]>([])
const mpCatsLoaded = ref(false)

function loadMpCategories() {
  promptsApi
    .marketplaceCategories()
    .then(({ data }) => {
      mpCatOpts.value = (data.items || []).map((n) => ({ value: n, label: n }))
      mpCatsLoaded.value = true
    })
    .catch(() => {
      // 加载失败不阻塞平台模板浏览,下次进 tab 再试
    })
}

// 列宽 + scroll.x 合计(全局表格规约:不给宽度窄屏会挤压竖排)。
const mineColumns = [
  { title: '名称', key: 'name', width: 220, ellipsis: true },
  { title: '来源', key: 'source', width: 80 },
  { title: '分类', key: 'category', width: 120 },
  { title: '类型 / 行业', key: 'meta', width: 180 },
  { title: '描述', dataIndex: 'description', width: 260, ellipsis: true },
  { title: '版本', dataIndex: 'version', width: 70 },
  { title: '状态', key: 'enabled', width: 110 },
  { title: '操作', key: 'actions', width: 140, fixed: 'right' as const },
]
const platformColumns = [
  { title: '名称', key: 'name', width: 240, ellipsis: true },
  { title: '分类', key: 'category', width: 120 },
  { title: '类型 / 行业', key: 'meta', width: 200 },
  { title: '描述', dataIndex: 'description', width: 300, ellipsis: true },
  { title: '状态', key: 'enabled', width: 100 },
  { title: '操作', key: 'actions', width: 100 },
]

// scroll.x 恒取当前列集的宽度合计,不再手写数字(0161 实测修:写死数字与列宽合计漂移
// 会造成幽灵横向滚动条 + 固定列分隔线常亮;scroll.x 必须等于列宽合计的项目规约)。
const tableScrollX = computed(() =>
  (tab.value === 'mine' ? mineColumns : platformColumns).reduce((sum, c) => sum + (c.width ?? 0), 0),
)

async function reload() {
  loading.value = true
  try {
    const params = {
      keyword: keyword.value || undefined,
      category: (tab.value === 'mine' ? filterCategory.value : mpCategory.value) || undefined,
      page: page.value,
      page_size: pageSize.value,
    }
    const { data } = tab.value === 'mine' ? await promptsApi.list(params) : await promptsApi.marketplace(params)
    rows.value = data.items || []
    total.value = data.total || 0
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

function onSearch() {
  page.value = 1
  void reload()
}

// 切 tab:回第 1 页;首次进「平台」tab 时加载其分类筛选项。
function onTabChange() {
  page.value = 1
  if (tab.value === 'platform' && !mpCatsLoaded.value) loadMpCategories()
  void reload()
}

const pullingId = ref(0)
async function onPull(r: PromptTemplate) {
  pullingId.value = r.id
  try {
    await promptsApi.pull(r.id)
    message.success(`已拉取「${r.name}」到我的模板`)
  } finally { pullingId.value = 0 }
}

// ── 新建 / 编辑 ─────────────────────────────────────────────
const editorOpen = ref(false)
const saving = ref(false)
const emptyEditing = () => ({
  id: 0,
  name: '',
  category: undefined as string | undefined,
  article_type: undefined as string | undefined,
  industry: '',
  description: '',
  content: '',
  content_locked: 0,
})
const editing = reactive(emptyEditing())

function openCreate() {
  Object.assign(editing, emptyEditing())
  editorOpen.value = true
}

function openEdit(r: PromptTemplate) {
  Object.assign(editing, {
    id: r.id,
    name: r.name,
    category: r.category || undefined,
    article_type: r.article_type || undefined,
    industry: r.industry || '',
    description: r.description || '',
    content: r.content || '',
    content_locked: r.content_locked || 0,
  })
  editorOpen.value = true
}

async function onSave() {
  const locked = editing.content_locked === 1
  if (!editing.name.trim() || (!locked && !editing.content.trim())) {
    message.warning(locked ? '名称必填' : '名称与模板正文必填')
    return
  }
  saving.value = true
  try {
    const payload = {
      name: editing.name,
      // 分类取表单所选(0170);空 = 未分类(此前误硬编码 'article',已废)。
      category: editing.category || '',
      article_type: editing.article_type || '',
      industry: editing.industry,
      description: editing.description,
      // 存量旧版加密副本(locked)正文由后端强制保留,这里不回传(也拿不到);其余模板照常提交正文。
      content: locked ? '' : editing.content,
      enabled: 1,
    }
    if (editing.id) {
      await promptsApi.update(editing.id, payload)
    } else {
      await promptsApi.create(payload)
    }
    message.success('已保存')
    editorOpen.value = false
    void reload()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

async function onToggle(r: PromptTemplate, checked: boolean) {
  try {
    await promptsApi.setEnabled(r.id, checked ? 1 : 0)
    r.enabled = checked ? 1 : 0
    message.success(checked ? '已上架:客户模板中心可见' : '已下架:客户模板中心不再展示')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '操作失败')
  }
}

async function onDelete(r: PromptTemplate) {
  try {
    await promptsApi.remove(r.id)
    message.success('已删除')
    void reload()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '删除失败')
  }
}

// ── 分类管理(0170,中心代理作用域):字典 + 在用名称;改名级联本代理模板 ─────────
const catList = ref<PromptCategory[]>([])
const catLoading = ref(false)
const catMgrOpen = ref(false)
const catBusy = ref(false)
const newCatName = ref('')
const renameCatOpen = ref(false)
const renameCatName = ref('')
const renameCatTarget = ref<PromptCategory | null>(null)

const catColumns = [
  { title: '分类', key: 'cat_name' },
  { title: '模板数', dataIndex: 'count', key: 'cat_count', width: 90 },
  { title: '操作', key: 'cat_actions', width: 180 },
]

const filterCatOpts = computed(() => [
  { value: UNCATEGORIZED, label: '未分类' },
  ...catList.value.map((c) => ({ value: c.name, label: c.count ? `${c.name}(${c.count})` : c.name })),
])

// 编辑器/AI 表单的分类选项:字典+在用名称;当前值不在其中时补上(避免展示丢值)。
const editorCatOpts = computed(() => {
  const opts = catList.value.map((c) => ({ value: c.name, label: c.name }))
  const cur = editing.category
  if (cur && !opts.some((o) => o.value === cur)) opts.push({ value: cur, label: cur })
  return opts
})

async function loadCategories() {
  catLoading.value = true
  try {
    const { data } = await promptsApi.listCategories()
    catList.value = data.items
  } finally {
    catLoading.value = false
  }
}

function openCatMgr() {
  catMgrOpen.value = true
  newCatName.value = ''
  loadCategories()
}

async function onCreateCategory() {
  const name = newCatName.value.trim()
  if (!name) {
    message.warning('请填写分类名称')
    return
  }
  catBusy.value = true
  try {
    await promptsApi.createCategory(name)
    message.success('已新增分类')
    newCatName.value = ''
    loadCategories()
  } finally {
    catBusy.value = false
  }
}

// 「模板携带」名一键建同名字典行,纳入可管理范围。
async function onAdoptCategory(r: PromptCategory) {
  catBusy.value = true
  try {
    await promptsApi.createCategory(r.name)
    message.success(`已把「${r.name}」纳入管理`)
    loadCategories()
  } finally {
    catBusy.value = false
  }
}

function openRenameCat(r: PromptCategory) {
  renameCatTarget.value = r
  renameCatName.value = r.name
  renameCatOpen.value = true
}

async function onRenameCategory() {
  const t = renameCatTarget.value
  const name = renameCatName.value.trim()
  if (!t) return
  if (!name) {
    message.warning('请填写新名称')
    return
  }
  catBusy.value = true
  try {
    await promptsApi.renameCategory(t.id, name)
    message.success('已重命名(该分类下模板已同步)')
    renameCatOpen.value = false
    if (filterCategory.value === t.name) filterCategory.value = name
    loadCategories()
    void reload()
  } finally {
    catBusy.value = false
  }
}

async function onDeleteCategory(r: PromptCategory) {
  await promptsApi.removeCategory(r.id)
  message.success('已删除分类')
  if (filterCategory.value === r.name) filterCategory.value = undefined
  loadCategories()
}

// ── AI 生成(对齐节点:范文选择 + 预览/直存 + 填入编辑器) ───────
const aiOpen = ref(false)
const aiGenerating = ref(false)
const aiSaving = ref(false)
const ai = reactive({ purpose: '', category: undefined as string | undefined, article_type: undefined as string | undefined, industry: '', reference: '', preview: '', name: '' })

// 从已有模板选范文:候选=有正文的模板(存量旧版加密副本正文接口不下发,选了也拿不到,故剔除)。
const refTemplateId = ref<number | undefined>(undefined)
const refTemplateOpts = ref<{ value: number; label: string }[]>([])
const refLoading = ref(false)
const refContents = new Map<number, string>()

async function loadRefTemplates() {
  refLoading.value = true
  try {
    const { data } = await promptsApi.list({ page: 1, page_size: 200 })
    refContents.clear()
    refTemplateOpts.value = (data.items || [])
      .filter((t) => t.content_locked !== 1 && (t.content || '').trim())
      .map((t) => {
        refContents.set(t.id, t.content)
        return { value: t.id, label: t.name }
      })
  } catch {
    // 加载失败不阻塞 AI 生成流程,可手动粘贴范文
  } finally {
    refLoading.value = false
  }
}

function onPickRefTemplate(id: number | undefined) {
  if (!id) return
  ai.reference = refContents.get(id) || ''
  if (!ai.reference) message.warning('该模板正文获取失败,可手动粘贴范文')
}

function openAI() {
  Object.assign(ai, { purpose: '', category: undefined, article_type: undefined, industry: '', reference: '', preview: '', name: '' })
  refTemplateId.value = undefined
  aiOpen.value = true
  void loadRefTemplates()
}

// saveDirect=false 生成预览;=true 生成并直接落为「我的模板」(与节点同款两按钮)。
async function doAIGenerate(saveDirect: boolean) {
  if (!ai.purpose.trim()) {
    message.warning('请先填写模板用途')
    return
  }
  aiGenerating.value = true
  try {
    const { data } = await promptsApi.aiGenerate({
      purpose: ai.purpose,
      category: ai.category || undefined,
      article_type: ai.article_type || undefined,
      industry: ai.industry || undefined,
      reference: ai.reference || undefined,
      save: saveDirect,
      name: saveDirect ? ai.name || undefined : undefined,
    })
    ai.preview = data.content || ''
    if (saveDirect) {
      if (data.template) {
        message.success(`已保存为我的模板「${data.template.name}」`)
        aiOpen.value = false
        tab.value = 'mine'
        void reload()
      } else {
        message.error('生成成功,但保存失败:' + (data.save_error || '未知原因'))
      }
      return
    }
    if (!ai.name) ai.name = 'AI 生成 · ' + ai.purpose.slice(0, 30)
    message.success('已生成,请预览修改后保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || 'AI 生成失败')
  } finally {
    aiGenerating.value = false
  }
}

async function saveFromPreview() {
  if (!ai.preview.trim()) {
    message.warning('模板正文必填')
    return
  }
  aiSaving.value = true
  try {
    await promptsApi.create({
      name: ai.name.trim() || 'AI 生成 · ' + ai.purpose.slice(0, 30),
      // 分类取表单所选(0170);空 = 未分类(此前误硬编码 'article',已废)。
      category: ai.category || '',
      article_type: ai.article_type || '',
      industry: ai.industry,
      description: '由 AI 生成,目的:' + ai.purpose.slice(0, 200),
      content: ai.preview,
      enabled: 1,
    })
    message.success('已保存为我的模板')
    aiOpen.value = false
    tab.value = 'mine'
    void reload()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    aiSaving.value = false
  }
}

// 生成结果填入「新建模板」编辑器继续手工打磨(与节点同款)。
function copyToEditor() {
  Object.assign(editing, emptyEditing(), {
    name: ai.name.trim() || 'AI 生成 · ' + ai.purpose.slice(0, 30),
    category: ai.category,
    article_type: ai.article_type,
    industry: ai.industry,
    description: '由 AI 生成,目的:' + ai.purpose.slice(0, 200),
    content: ai.preview,
  })
  aiOpen.value = false
  editorOpen.value = true
}

onMounted(() => {
  void reload()
  void loadPlatformSetting()
  loadCategories() // 编辑器/筛选的分类选项开页即备好
})
</script>

<style scoped>
/* 与站内其它页统一的内容区留白(工作台/客户文章等均为 16px):此前写 0 导致标题顶死顶栏 */
.page { padding: 16px; }
.head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 8px;
}
.head h2 { margin: 0 0 4px; font-size: 20px; }
.sub { margin: 0; color: var(--g-tone-muted); font-size: 13px; }
.toolbar { margin: 4px 0 12px; }
.tpl-name { font-weight: 600; }
.muted { color: var(--g-tone-muted); font-size: 12px; }
.cat-none { color: var(--g-tone-muted); font-size: 12px; }
.cat-mgr-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
}
.hint { color: var(--g-tone-muted); font-size: 12px; }
.mt-1 { margin-top: 4px; }
.mt-2 { margin-top: 8px; }
.grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
}
</style>
