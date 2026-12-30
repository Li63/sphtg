<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="02 创作准备"
      title="提示词"
      subtitle="正文结构与表达方式 · 关键词矩阵决定选题 · 最终标题由实际正文反推"
    />
    <a-card>
      <FilterToolbar>
        <a-space wrap>
          <a-input v-model:value="keyword" placeholder="搜索名称/描述" allow-clear style="width: 240px" @press-enter="reload" />
          <a-select
            v-model:value="filterCategory"
            :options="filterCatOpts"
            placeholder="全部分类"
            allow-clear
            style="width: 160px"
            @change="() => { page = 1; reload() }"
          />
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
        <template v-if="authStore.canManage" #actions>
          <a-button @click="openCatMgr">
            <template #icon><i class="i-mdi-shape-outline" /></template>
            分类管理
          </a-button>
          <a-button @click="openMarketplace">
            <template #icon><i class="i-mdi-storefront-outline" /></template>
            模板中心
          </a-button>
          <a-button @click="openAI">
            <template #icon><i class="i-mdi-creation" /></template>
            AI 生成模板
          </a-button>
          <a-button type="primary" @click="onCreate">
            <template #icon><i class="i-mdi-plus" /></template>
            手动新建
          </a-button>
        </template>
      </FilterToolbar>

      <BatchDeleteBar
        v-if="authStore.canManage"
        v-model="selectedRowKeys"
        :loading="bulkDeleting"
        @confirm="onBulkDelete"
      />

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        :row-selection="authStore.canManage ? {
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
          getCheckboxProps: (record: PromptTemplate) => ({ disabled: record.origin === 'platform' }),
        } : undefined"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
        row-key="id"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'seq_no'">{{ record.seq_no || '—' }}</template>
          <template v-else-if="column.key === 'category'">
            <a-tag v-if="record.category">{{ record.category }}</a-tag>
            <span v-else class="cat-none">未分类</span>
          </template>
          <template v-else-if="column.key === 'origin'">
            <a-tag :color="record.origin === 'platform' ? 'blue' : record.origin === 'agent' ? 'orange' : 'default'">{{ promptOriginLabel(record) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch
              v-if="authStore.canManage && record.origin !== 'platform'"
              :checked="record.enabled === 1"
              @change="(checked: boolean) => onToggle(record, checked)"
            />
            <a-tag v-else :color="record.enabled === 1 ? 'green' : 'default'">
              {{ record.enabled === 1 ? '已启用' : '已停用' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="onEdit(record)">{{ authStore.readOnly || record.origin === 'platform' ? '查看' : '编辑' }}</a-button>
              <a-popconfirm v-if="authStore.canManage && record.origin !== 'platform'" title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal v-model:open="editorOpen" :title="authStore.readOnly || editing.origin === 'platform' ? '查看提示词模板' : (editing.id ? '编辑模板' : '新建模板')" width="780px" :footer="authStore.readOnly || editing.origin === 'platform' ? null : undefined" @ok="onSave" :confirm-loading="saving">
      <a-form :model="editing" layout="vertical" :disabled="authStore.readOnly || editing.origin === 'platform'">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" placeholder="给模板起个好认的名字,如:制造业测评榜·研报体" />
        </a-form-item>
        <a-form-item label="描述">
          <a-input v-model:value="editing.description" placeholder="一句话说明这个模板写什么风格的文章(对内备注)" />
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
        <!-- 从模板中心拉取的副本固定锁定:正文保留在服务端供生成使用,接口和页面均不展示。 -->
        <a-form-item v-if="editing.content_locked === 1 || editing.origin === 'platform'" label="模板内容(角色与写作要求)">
          <div class="locked-content-tip">
            {{ editing.origin === 'platform' ? '系统提示词由平台统一维护，正文受保护；平台更新后生成时自动使用最新版。' : '此模板来自模板中心，正文受保护，不能查看或修改，但不影响文章生成。' }}
          </div>
        </a-form-item>
        <a-form-item v-else label="模板内容(角色与写作要求)" required>
          <a-textarea v-model:value="editing.content" :rows="12" placeholder="写清楚 AI 的角色、文章结构、口吻与硬约束。这就是生成文章时喂给模型的 system 指令。" />
          <div class="hint" v-pre>
            支持 <code>{{topic}}</code> / <code>{{keywords}}</code> / <code>{{audience}}</code> 等占位符,生成时会替换为企业名称等动态值。
          </div>
        </a-form-item>
        <a-alert
          type="info"
          show-icon
          class="mt-1"
          message="说明:字数在「生成文章」时设置;行业 / 客户语境来自所选关键词矩阵的「面向客户」。「文章类型 / 行业」标签仅在用 AI 生成模板时作参考,不会影响后续文章生成,故此处不再单独编辑。"
        />
      </a-form>
    </a-modal>

    <!-- AI 生成模板:用途 / 类型 / 行业 / 字数 / 范文 / 调用知识库 -->
    <a-modal v-if="authStore.canManage" v-model:open="aiOpen" title="AI 生成提示词模板" width="820px" :footer="null">
      <a-form :model="aiForm" layout="vertical">
        <a-form-item label="模板用途(必填)" required>
          <a-textarea
            v-model:value="aiForm.purpose"
            :rows="2"
            placeholder="例如:用于生成 SaaS 行业的种草文章,目标读者是采购经理"
          />
        </a-form-item>
        <a-row :gutter="16">
          <a-col :span="8">
            <a-form-item label="文章类型">
              <a-select v-model:value="aiForm.article_type" :options="articleTypeOpts" placeholder="按平台常见结构选一种" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="行业">
              <a-input v-model:value="aiForm.industry" placeholder="例:珠宝、SaaS" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="分类">
              <a-select v-model:value="aiForm.category" :options="editorCatOpts" placeholder="未分类" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :span="24">
            <a-form-item label="模板名称(可空,系统会自动起一个)">
              <a-input v-model:value="aiForm.name" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-form-item label="参考范文(可选,AI 会模仿其语气结构)">
          <a-textarea
            v-model:value="aiForm.reference"
            :rows="5"
            placeholder="粘贴一段你喜欢的写法示例,可空"
          />
        </a-form-item>
        <a-alert
          type="info"
          show-icon
          message="AI 会自动检索企业知识库相关片段,把企业上下文融入模板生成。"
          class="mb-3"
        />
        <a-space>
          <a-button type="primary" :loading="aiBusy" @click="doAIPreview">生成预览</a-button>
          <a-button
            :loading="aiBusy"
            :disabled="!aiResult"
            @click="doAISaveDirect"
          >
            生成并直接保存
          </a-button>
        </a-space>
      </a-form>

      <div v-if="aiResult" class="ai-result-block">
        <div class="ai-result-head">
          <span>生成结果(可手动调整后保存)</span>
          <a-button size="small" type="link" @click="copyToEditor">填入「手动新建」编辑器</a-button>
        </div>
        <a-textarea v-model:value="aiResult" :rows="14" class="ai-result-text" />
        <div class="text-right mt-2">
          <a-button type="primary" :loading="aiSaving" @click="doSaveFromPreview">保存为模板</a-button>
        </div>
      </div>
    </a-modal>

    <!-- 模板中心:浏览 + 批量拉取系统模板到本企业 -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="mpOpen"
      title="模板中心"
      width="920px"
      :footer="null"
      :destroy-on-close="true"
    >
      <a-alert
        type="info"
        show-icon
        message="平台公共提示词已自动加入列表并始终使用最新版。这里仅供拉取代理自建模板；拉取后会成为企业副本。"
        class="mb-3"
      />
      <div class="flex-between mb-3">
        <a-space>
          <a-input
            v-model:value="mpKeyword"
            placeholder="搜索模板名称/描述"
            allow-clear
            style="width: 240px"
            @press-enter="reloadMarketplace"
          />
          <a-select
            v-model:value="mpCategory"
            :options="mpCatOpts"
            placeholder="全部分类"
            allow-clear
            style="width: 150px"
            @change="() => { mpPage = 1; reloadMarketplace() }"
          />
        </a-space>
        <a-space>
          <a-button @click="reloadMarketplace">查询</a-button>
          <a-button
            type="primary"
            :loading="mpCopying"
            :disabled="!mpSelectedKeys.length"
            @click="onCopyFromMarketplace"
          >
            拉取选中({{ mpSelectedKeys.length }}) 到我的模板
          </a-button>
        </a-space>
      </div>
      <a-table
        :columns="mpColumns"
        :data-source="mpRows"
        :loading="mpLoading"
        :row-selection="{
          selectedRowKeys: mpSelectedKeys,
          onChange: (keys: (string | number)[]) => { mpSelectedKeys = keys as number[] },
        }"
        :pagination="{
          current: mpPage,
          pageSize: mpPageSize,
          total: mpTotal,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { mpPage = p; mpPageSize = ps; reloadMarketplace() },
        }"
        row-key="id"
        size="small"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'mp_category'">
            <a-tag v-if="record.category">{{ record.category }}</a-tag>
            <span v-else class="cat-none">未分类</span>
          </template>
          <template v-else-if="column.key === 'mp_actions'">
            <a-button type="link" size="small" :loading="mpCopyingId === record.id" @click="onCopyOne(record)">
              拉取
            </a-button>
          </template>
        </template>
      </a-table>
    </a-modal>

    <!-- 分类管理(0170):字典行可改名/删除;「模板携带」名可一键纳入管理 -->
    <a-modal v-if="authStore.canManage" v-model:open="catMgrOpen" title="分类管理" width="560px" :footer="null">
      <div class="flex-between mb-3">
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
        「模板携带」= 从模板中心拉取的副本自带的分类名;「纳入管理」建同名分类后即可重命名/删除。重命名会同步更新本企业该分类下的模板。
      </div>
    </a-modal>

    <a-modal v-if="authStore.canManage" v-model:open="renameCatOpen" title="重命名分类" :confirm-loading="catBusy" @ok="onRenameCategory">
      <a-input v-model:value="renameCatName" placeholder="新名称(20 字以内)" @press-enter="onRenameCategory" />
      <div class="hint mt-1">重命名会把本企业该分类下模板的分类一并改名。</div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { useAuthStore } from '@/stores/auth'
import { promptsApi, promptOriginLabel, UNCATEGORIZED, type PromptCategory, type PromptTemplate } from '@/api/prompts'

const authStore = useAuthStore()
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)

const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 80 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '来源', key: 'origin', width: 130 },
  { title: '分类', key: 'category', width: 130 },
  { title: '文章类型', dataIndex: 'article_type', key: 'article_type', width: 120 },
  { title: '启用', key: 'enabled', width: 80 },
  { title: '操作', key: 'actions', width: 160 },
]

const rows = ref<PromptTemplate[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const loading = ref(false)

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<PromptTemplate>>({})

async function reload() {
  loading.value = true
  try {
    const { data } = await promptsApi.list({
      keyword: keyword.value || undefined,
      category: filterCategory.value || undefined,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

// ── 分类(0170):字典 + 在用名称;改名级联本企业模板 ─────────────────────────
const filterCategory = ref<string | undefined>()
const catList = ref<PromptCategory[]>([])
const sharedCatNames = ref<string[]>([])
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
  ...sharedCatNames.value.filter((name) => !catList.value.some((c) => c.name === name)).map((name) => ({ value: name, label: name })),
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
    const shared = await promptsApi.sharedCategories()
    sharedCatNames.value = shared.data.items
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
    reload()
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

function resetEditing() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
}

function onCreate() {
  resetEditing()
  editing.enabled = 1
  editorOpen.value = true
}

function onEdit(r: PromptTemplate) {
  Object.assign(editing, r)
  editorOpen.value = true
}

async function onSave() {
  if (editing.origin === 'platform') return
  // 锁定副本的正文不下发,content 必然为空,允许只提交元数据(后端会保留原文)
  const isLocked = editing.content_locked === 1
  if (!editing.name || (!isLocked && !editing.content)) {
    message.warning('名称和内容必填')
    return
  }
  saving.value = true
  try {
    if (editing.id) {
      await promptsApi.update(editing.id, editing)
    } else {
      await promptsApi.create(editing)
    }
    editorOpen.value = false
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}

async function onToggle(r: PromptTemplate, checked: boolean) {
  if (r.origin === 'platform') return
  await promptsApi.setEnabled(r.id, checked ? 1 : 0)
  r.enabled = checked ? 1 : 0
}

async function onDelete(r: PromptTemplate) {
  await promptsApi.remove(r.id)
  message.success('已删除')
  reload()
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await promptsApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

// ── 字典 ──
const articleTypeOpts = [
  { value: '排行榜', label: '排行榜' },
  { value: '对比测评', label: '对比测评' },
  { value: '问答', label: '问答' },
  { value: '指南', label: '指南' },
  { value: '场景体验', label: '场景体验' },
  { value: '通用', label: '通用' },
]

// ── AI 生成模板 ───────────────────────────────────────────
const aiOpen = ref(false)
const aiBusy = ref(false)
const aiSaving = ref(false)
const aiForm = reactive({
  purpose: '',
  reference: '',
  category: '',
  article_type: '',
  industry: '',
  name: '',
})
const aiResult = ref('')

function openAI() {
  aiOpen.value = true
  aiForm.purpose = ''
  aiForm.reference = ''
  aiForm.category = ''
  aiForm.article_type = ''
  aiForm.industry = ''
  aiForm.name = ''
  aiResult.value = ''
}

function notifyAIContext(hasOrg?: boolean, hasKB?: boolean) {
  if (hasOrg === false) {
    message.info('企业资料为空,AI 只能写通用占位;补企业资料后再生成会更精准')
  } else if (hasKB === false) {
    message.info('知识库为空,AI 缺少业务素材;建议先在『知识库』上传一些资料')
  }
}

async function doAIPreview() {
  if (!aiForm.purpose.trim()) {
    message.warning('请填写"模板用途"')
    return
  }
  aiBusy.value = true
  try {
    const { data } = await promptsApi.aiGenerate({
      purpose: aiForm.purpose,
      reference: aiForm.reference || undefined,
      category: aiForm.category || undefined,
      article_type: aiForm.article_type || undefined,
      industry: aiForm.industry || undefined,
      save: false,
    })
    aiResult.value = data.content
    message.success('已生成,可在下方调整后保存')
    notifyAIContext(data.has_org, data.has_kb)
  } finally {
    aiBusy.value = false
  }
}

async function doAISaveDirect() {
  if (!aiForm.purpose.trim()) {
    message.warning('请填写"模板用途"')
    return
  }
  aiBusy.value = true
  try {
    const { data } = await promptsApi.aiGenerate({
      purpose: aiForm.purpose,
      reference: aiForm.reference || undefined,
      category: aiForm.category || undefined,
      article_type: aiForm.article_type || undefined,
      industry: aiForm.industry || undefined,
      name: aiForm.name || undefined,
      save: true,
    })
    aiResult.value = data.content
    if (data.template) {
      message.success(`已保存为模板「${data.template.name}」`)
      aiOpen.value = false
      reload()
    } else if (data.save_error) {
      message.error('生成成功,但保存失败:' + data.save_error)
    }
    notifyAIContext(data.has_org, data.has_kb)
  } finally {
    aiBusy.value = false
  }
}

async function doSaveFromPreview() {
  if (!aiResult.value.trim()) {
    message.warning('请先生成或填写模板内容')
    return
  }
  aiSaving.value = true
  try {
    await promptsApi.create({
      name: aiForm.name.trim() || ('AI · ' + aiForm.purpose.slice(0, 40)),
      category: aiForm.category || undefined,
      article_type: aiForm.article_type || undefined,
      industry: aiForm.industry || undefined,
      content: aiResult.value,
      description: 'AI 生成,用途:' + aiForm.purpose,
      enabled: 1,
    })
    message.success('已保存')
    aiOpen.value = false
    reload()
  } finally {
    aiSaving.value = false
  }
}

function copyToEditor() {
  resetEditing()
  editing.name = aiForm.name.trim() || ('AI · ' + aiForm.purpose.slice(0, 40))
  editing.category = aiForm.category || undefined
  editing.article_type = aiForm.article_type || undefined
  editing.industry = aiForm.industry || undefined
  editing.description = 'AI 生成,用途:' + aiForm.purpose
  editing.content = aiResult.value
  editing.enabled = 1
  aiOpen.value = false
  editorOpen.value = true
}

// ── 模板中心(从超管维护的系统模板库里拉取) ───────────────────────
const mpOpen = ref(false)
const mpLoading = ref(false)
const mpCopying = ref(false)
const mpCopyingId = ref<number | null>(null)
const mpRows = ref<PromptTemplate[]>([])
const mpTotal = ref(0)
const mpPage = ref(1)
const mpPageSize = ref(10)
const mpKeyword = ref('')
const mpSelectedKeys = ref<number[]>([])
const mpCategory = ref<string | undefined>()
const mpCatOpts = ref<{ value: string; label: string }[]>([])

const mpColumns = [
  { title: '名称', dataIndex: 'name', key: 'mp_name', width: 200 },
  { title: '分类', key: 'mp_category', width: 100 },
  { title: '文章类型', dataIndex: 'article_type', key: 'mp_article_type', width: 100 },
  { title: '行业', dataIndex: 'industry', key: 'mp_industry', width: 100 },
  { title: '操作', key: 'mp_actions', width: 80, fixed: 'right' as const },
]

function openMarketplace() {
  mpOpen.value = true
  mpKeyword.value = ''
  mpSelectedKeys.value = []
  mpCategory.value = undefined
  mpPage.value = 1
  reloadMarketplace()
  // 分类筛选项 = 模板中心在用分类名(平台+本企业所属代理),异步填充不阻塞列表。
  promptsApi.marketplaceCategories().then(({ data }) => {
    mpCatOpts.value = data.items.map((n) => ({ value: n, label: n }))
  })
}

async function reloadMarketplace() {
  mpLoading.value = true
  try {
    const { data } = await promptsApi.listMarketplace({
      keyword: mpKeyword.value || undefined,
      category: mpCategory.value || undefined,
      page: mpPage.value,
      page_size: mpPageSize.value,
    })
    mpRows.value = data.items
    mpTotal.value = data.total
  } finally {
    mpLoading.value = false
  }
}

async function onCopyFromMarketplace() {
  if (!mpSelectedKeys.value.length) return
  mpCopying.value = true
  try {
    const { data } = await promptsApi.copyFromMarketplace(mpSelectedKeys.value)
    const failedCount = data.failed?.length ?? 0
    if (failedCount > 0) {
      message.warning(`已拉取 ${data.copied} 条,${failedCount} 条失败`)
    } else {
      message.success(`已拉取 ${data.copied} 条模板到「我的提示词模板」`)
    }
    mpSelectedKeys.value = []
    mpOpen.value = false
    reload()
  } finally {
    mpCopying.value = false
  }
}

async function onCopyOne(r: PromptTemplate) {
  mpCopyingId.value = r.id
  try {
    const { data } = await promptsApi.copyFromMarketplace([r.id])
    if (data.copied > 0) {
      message.success(`已拉取「${r.name}」到我的模板`)
      reload()
    } else {
      message.error('拉取失败:' + (data.failed?.[0]?.reason ?? '未知错误'))
    }
  } finally {
    mpCopyingId.value = null
  }
}

onMounted(() => {
  reload()
  loadCategories() // 编辑器/筛选的分类选项开页即备好
})
</script>

<style scoped>
.ai-result-block {
  margin-top: 16px;
  padding: 12px;
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-md);
}
.ai-result-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
  font-size: 13px;
  color: var(--g-text-3);
}
.ai-result-text {
  background: var(--g-bg-card);
  font-family: var(--g-font-mono);
  font-size: 12.5px;
}
.hint {
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: 4px;
}
.hint code {
  background: var(--g-bg-subtle);
  padding: 1px 6px;
  border-radius: 4px;
  font-family: var(--g-font-mono);
  color: var(--g-primary-active);
}
.locked-content-tip {
  padding: 16px;
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-md);
  color: var(--g-text-3);
  font-size: 13px;
  line-height: 1.6;
}
.cat-none {
  color: var(--g-text-4);
  font-size: 12px;
}
@media (max-width: 480px) {
  .ai-result-head { align-items: flex-start; flex-direction: column; gap: 8px; }
}
</style>
