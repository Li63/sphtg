<template>
  <div class="page-wrap">
    <PageHeader eyebrow="AI GOVERNANCE" title="提示词模板" :subtitle="subtitle">
      <template #actions>
        <a-input-search
          v-model:value="keyword"
          placeholder="搜索名称/描述"
          allow-clear
          style="width: 240px"
          @search="reload"
          @press-enter="reload"
        />
        <a-select
          v-model:value="filterCategory"
          :options="filterCatOpts"
          placeholder="全部分类"
          allow-clear
          style="width: 160px"
          @change="() => { page = 1; reload() }"
        />
        <a-button @click="openCatMgr">
          <template #icon><i class="i-mdi-shape-outline" /></template>
          分类管理
        </a-button>
        <a-button v-if="srv.isNode" :loading="pulling" @click="onPullFromCentral">
          <template #icon><i class="i-mdi-cloud-download-outline" /></template>
          从中心拉取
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
    </PageHeader>
    <SectionCard flush>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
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
          <template v-if="column.key === 'category'">
            <a-tag v-if="record.category">{{ record.category }}</a-tag>
            <span v-else class="cat-none">未分类</span>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch
              :checked="record.enabled === 1"
              @change="(checked: boolean) => onToggle(record, checked)"
            />
          </template>
          <template v-else-if="column.key === 'is_system'">
            <!-- 「上游」按来源标记判断;上游副本同时应保持 content_locked=1。 -->
            <a-tag v-if="(record.source_system_id || 0) > 0" color="orange">上游</a-tag>
            <a-tag v-else-if="record.is_system === 1" color="blue">系统</a-tag>
            <a-tag v-else>用户</a-tag>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger :disabled="record.is_system === 1">删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="editorOpen" :title="editing.id ? '编辑模板' : '新建模板'" width="720px" @ok="onSave" :confirm-loading="saving">
      <a-form :model="editing" layout="vertical">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" />
        </a-form-item>
        <a-form-item label="Code（系统模板稳定标识，留空则不暴露给业务代码引用）">
          <a-input v-model:value="editing.code" placeholder="如 article_main_v1" />
        </a-form-item>
        <a-form-item label="描述">
          <a-input v-model:value="editing.description" />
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
        <a-row :gutter="16">
          <a-col :span="12">
            <a-form-item label="文章类型">
              <a-select v-model:value="editing.article_type" :options="articleTypeOpts" placeholder="排行榜 / 对比测评 / 问答 / 指南 / 场景体验 / 通用" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="行业">
              <a-input v-model:value="editing.industry" placeholder="留空表示通用,不限行业" />
            </a-form-item>
          </a-col>
        </a-row>
        <!-- 节点从中心拉取的上游副本固定锁定:正文保留在服务端供生成使用,接口和页面均不展示。 -->
        <a-form-item v-if="editing.content_locked === 1" label="模板内容">
          <a-alert
            type="info"
            show-icon
            message="🔒 此模板来自中心模板库,正文受保护,不能查看或修改,但不影响生成。名称、类型、行业、描述和启用状态仍可调整。"
          />
        </a-form-item>
        <a-form-item v-else label="模板内容" required>
          <a-textarea v-model:value="editing.content" :rows="10" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- AI 生成系统级模板:不读企业知识库,产出可复用通用模板 -->
    <a-modal v-model:open="aiOpen" title="AI 生成系统级提示词模板" width="820px" :footer="null">
      <a-form :model="aiForm" layout="vertical">
        <a-form-item label="模板用途(必填)" required>
          <a-textarea
            v-model:value="aiForm.purpose"
            :rows="2"
            placeholder="例如:用于生成各行业种草文章,适合中长文场景"
          />
        </a-form-item>
        <a-row :gutter="16">
          <a-col :span="8">
            <a-form-item label="文章类型">
              <a-select v-model:value="aiForm.article_type" :options="articleTypeOpts" placeholder="排行榜 / 对比测评 / 问答 / 指南 / 场景体验" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="行业">
              <a-input v-model:value="aiForm.industry" placeholder="留空表示通用,不限行业" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="分类">
              <a-select v-model:value="aiForm.category" :options="editorCatOpts" placeholder="未分类" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="Code(可空)">
              <a-input v-model:value="aiForm.code" placeholder="如 article_main_v1,系统业务代码引用用" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="模板名称(可空,系统会自动起一个)">
              <a-input v-model:value="aiForm.name" />
            </a-form-item>
          </a-col>
        </a-row>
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
            v-model:value="aiForm.reference"
            :rows="5"
            placeholder="粘贴一段你喜欢的写法示例,可空"
          />
        </a-form-item>
        <a-alert
          type="info"
          show-icon
          message="系统级模板要求通用性优先 · AI 会避免绑定具体企业/品牌,改用 {{brand}} {{industry}} {{topic}} 等占位符"
          class="mb-3"
        />
        <a-space>
          <a-button type="primary" :loading="aiBusy" @click="doAIPreview">生成预览</a-button>
          <a-button :loading="aiBusy" :disabled="!aiResult" @click="doAISaveDirect">生成并直接保存</a-button>
        </a-space>
      </a-form>

      <div v-if="aiResult" class="ai-result-block">
        <div class="ai-result-head">
          <span>生成结果(可手动调整后保存)</span>
          <a-button size="small" type="link" @click="copyToEditor">填入「手动新建」编辑器</a-button>
        </div>
        <a-textarea v-model:value="aiResult" :rows="14" class="ai-result-text" />
        <div class="text-right mt-2">
          <a-button type="primary" :loading="aiSaving" @click="doSaveFromPreview">保存为系统模板</a-button>
        </div>
      </div>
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
        「模板携带」= 模板上在用但未入字典的分类名;「纳入管理」建同名分类后即可重命名/删除。重命名会同步更新该分类下的模板。
      </div>
    </a-modal>

    <a-modal v-model:open="renameCatOpen" title="重命名分类" :confirm-loading="catBusy" @ok="onRenameCategory">
      <a-input v-model:value="renameCatName" placeholder="新名称(20 字以内)" @press-enter="onRenameCategory" />
      <div class="hint mt-1">重命名会把该分类下模板的分类一并改名。</div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { promptsApi, UNCATEGORIZED, type PromptCategory, type PromptTemplate } from '@/api/prompts'
import { useServerStore } from '@/stores/server'
import { formatDateTime } from '@/utils/dateTime'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'

// 中心/节点形态:节点上本页是「本节点代理的模板中心」(自建正文可编辑;中心拉取副本正文固定锁定)。
const srv = useServerStore()
const subtitle = computed(() =>
  srv.isNode
    ? '本节点模板中心：自建模板可编辑，中心拉取模板正文受保护'
    : '系统级共享模板（tenant_id=0）',
)
const pulling = ref(false)

const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '分类', key: 'category', width: 130 },
  { title: 'Code', dataIndex: 'code', key: 'code', width: 160 },
  { title: '类型', key: 'is_system', width: 80 },
  { title: '启用', key: 'enabled', width: 80 },
  {
    title: '最后修改时间',
    dataIndex: 'updated_at',
    key: 'updated_at',
    width: 180,
    customRender: ({ text }: { text?: string | null }) => formatDateTime(text),
  },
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

// ── 分类(0170,平台作用域):字典 + 在用名称;改名级联该分类下模板 ──────────────
const filterCategory = ref<string | undefined>()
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

// 节点专属:从中心模板中心拉取系统模板到本地(幂等刷新)。上游副本正文后端屏蔽,本页只显示元数据。
async function onPullFromCentral() {
  pulling.value = true
  try {
    const { data } = await promptsApi.pullFromCentral()
    message.success(`已从中心拉取 ${data.pulled} 个模板`)
    await reload()
  } finally {
    pulling.value = false
  }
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
  // 锁定上游副本正文由后端保留,前端不回填:只校验名称;其余模板要求名称+内容。
  const locked = editing.content_locked === 1
  if (!editing.name || (!locked && !editing.content)) {
    message.warning(locked ? '名称必填' : '名称和内容必填')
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
  await promptsApi.setEnabled(r.id, checked ? 1 : 0)
  r.enabled = checked ? 1 : 0
}

async function onDelete(r: PromptTemplate) {
  await promptsApi.remove(r.id)
  message.success('已删除')
  reload()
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

// ── AI 生成系统级模板 ──────────────────────────────────────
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
  code: '',
})
const aiResult = ref('')

// 从已有模板选范文(可选):选项来自模板列表,选中后拉取正文填入参考范文
const refTemplateId = ref<number | undefined>(undefined)
const refTemplateOpts = ref<{ value: number; label: string }[]>([])
const refLoading = ref(false)

async function loadRefTemplates() {
  refLoading.value = true
  try {
    const { data } = await promptsApi.list({ page_size: 200 })
    // 锁定上游副本正文后端不下发,选作范文也拿不到内容,故从范文候选里剔除。
    refTemplateOpts.value = data.items
      .filter((t) => t.content_locked !== 1)
      .map((t) => ({ value: t.id, label: t.name }))
  } catch {
    // 加载失败不阻塞 AI 生成流程
  } finally {
    refLoading.value = false
  }
}

async function onPickRefTemplate(id: number | undefined) {
  if (!id) return
  try {
    const { data } = await promptsApi.get(id)
    aiForm.reference = data.content || ''
  } catch {
    message.warning('该模板正文获取失败,可手动粘贴范文')
  }
}

function openAI() {
  aiOpen.value = true
  aiForm.purpose = ''
  aiForm.reference = ''
  aiForm.category = ''
  aiForm.article_type = ''
  aiForm.industry = ''
  aiForm.name = ''
  aiForm.code = ''
  aiResult.value = ''
  refTemplateId.value = undefined
  loadRefTemplates()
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
      code: aiForm.code || undefined,
      save: true,
    })
    aiResult.value = data.content
    if (data.template) {
      message.success(`已保存为系统模板「${data.template.name}」`)
      aiOpen.value = false
      reload()
    } else if (data.save_error) {
      message.error('生成成功,但保存失败:' + data.save_error)
    }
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
      code: aiForm.code.trim() || undefined,
      category: aiForm.category || undefined,
      article_type: aiForm.article_type || undefined,
      industry: aiForm.industry || undefined,
      content: aiResult.value,
      description: 'AI 生成,用途:' + aiForm.purpose,
      // 中心=系统模板(不可删);节点=代理自建模板(可删,与后端 AdminCreate 节点强制一致)。
      is_system: srv.isNode ? 0 : 1,
      enabled: 1,
    } as Partial<PromptTemplate>)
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
  editing.code = aiForm.code.trim() || undefined
  editing.category = aiForm.category || undefined
  editing.description = 'AI 生成,用途:' + aiForm.purpose
  editing.content = aiResult.value
  // 中心=系统模板;节点=代理自建模板(可删,与后端 AdminCreate 节点强制一致)。
  editing.is_system = srv.isNode ? 0 : 1
  editing.enabled = 1
  aiOpen.value = false
  editorOpen.value = true
}

onMounted(() => {
  srv.load() // 取中心/节点形态,决定是否显示「从中心拉取」+ 副标题
  reload()
  loadCategories() // 编辑器/筛选的分类选项开页即备好
})
</script>

<style scoped>
.ai-result-block {
  margin-top: 16px;
  padding: 12px;
  background: var(--g-bg-subtle, #f8fafc);
  border-radius: 8px;
}
.ai-result-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
  font-size: 13px;
  color: var(--g-text-3, #475569);
}
.ai-result-text {
  background: var(--g-surface-card);
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12.5px;
}
.cat-mgr-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
}
.hint {
  font-size: 12px;
  color: var(--g-text-4, #94a3b8);
}
.mt-1 {
  margin-top: 4px;
}
.mt-2 {
  margin-top: 8px;
}
.cat-none {
  color: var(--g-text-4, #94a3b8);
  font-size: 12px;
}
</style>
