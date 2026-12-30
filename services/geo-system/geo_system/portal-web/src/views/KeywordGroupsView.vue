<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="02 创作准备"
      title="关键词"
      subtitle="给 AI 的『提问词』 · 按地区→前缀→产品/服务→商家类型→后缀组成自然搜索词 · 文章生成时按分发策略挑一个词作为标题方向"
    />

    <a-card>
      <div v-if="authStore.canManage" class="flex-between mb-3">
        <a-space>
          <a-button @click="openAI">
            <template #icon><i class="i-mdi-creation" /></template>
            AI 生成矩阵
          </a-button>
        </a-space>
        <a-button type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建矩阵
        </a-button>
      </div>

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
        row-key="id"
        :row-selection="authStore.canManage ? {
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
        } : undefined"
        :pagination="false"
        :scroll="{ x: TABLE_X }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'core'">
            <a-tag v-for="w in coreWords(record).slice(0, 3)" :key="w" color="blue">{{ w }}</a-tag>
            <span v-if="coreWords(record).length > 3" class="text-xs text-gray-400">… 共 {{ coreWords(record).length }}</span>
          </template>
          <template v-else-if="column.key === 'industry'">
            <a-tag v-for="w in industryWords(record).slice(0, 3)" :key="w">{{ w }}</a-tag>
            <span v-if="industryWords(record).length > 3" class="text-xs text-gray-400">… 共 {{ industryWords(record).length }}</span>
          </template>
          <template v-else-if="column.key === 'target_customer'">
            <template v-if="record.target_customer?.category || record.target_customer?.industries?.length">
              <a-tag v-if="record.target_customer?.category" color="geekblue">{{ record.target_customer.category }}</a-tag>
              <a-tag v-for="w in (record.target_customer?.industries || []).slice(0, 3)" :key="w" color="green">{{ w }}</a-tag>
              <span v-if="(record.target_customer?.industries?.length || 0) > 3" class="text-xs text-gray-400">…</span>
            </template>
            <span v-else class="text-xs text-gray-400">未设</span>
          </template>
          <template v-else-if="column.key === 'extras'">
            <a-tag v-if="record.dimensions?.region?.length" color="cyan">地区 {{ record.dimensions.region.length }}</a-tag>
            <a-tag v-if="record.dimensions?.prefix?.length" color="orange">前缀 {{ record.dimensions.prefix.length }}</a-tag>
            <a-tag v-if="record.dimensions?.suffix?.length" color="purple">后缀 {{ record.dimensions.suffix.length }}</a-tag>
            <span v-if="extrasCount(record) === 0" class="text-xs text-gray-400">无</span>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="onPreview(record)">查看拓词</a-button>
              <a-button v-if="authStore.canManage" type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm v-if="authStore.canManage" title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <!-- 新建 / 编辑 -->
    <a-modal v-if="authStore.canManage" v-model:open="editorOpen" :title="editing.id ? '编辑矩阵' : '新建矩阵 · 5 维'"
             width="780px" @ok="onSave" :confirm-loading="saving" :destroy-on-close="true">
      <a-form layout="vertical">
        <a-form-item label="名称" required>
          <a-input v-model:value="editing.name" placeholder="例如:智能制造矩阵 / 行业种草矩阵" />
        </a-form-item>
        <a-form-item label="描述">
          <a-textarea
            v-model:value="editing.description"
            placeholder="对内说明此矩阵覆盖的业务(可粘贴较长的业务介绍)"
            :auto-size="{ minRows: 2, maxRows: 6 }"
            :maxlength="2000"
            show-count
          />
        </a-form-item>

        <a-form-item label="面向客户(大类 + 细分行业)">
          <a-input v-model:value="tc.category" placeholder="大类,如:制造企业 / 本地商户" style="margin-bottom: 8px" />
          <a-select v-model:value="tc.industries" mode="tags"
            placeholder="细分行业,如:玻璃钢、纺织、燃气(回车/逗号添加)"
            :token-separators="[',', '，', '\n']" style="width: 100%" />
          <div class="hint">不参与笛卡尔展开,仅作 AI 写作/提问的人设语境:让 AI 站在具体细分行业客户视角发问</div>
        </a-form-item>

        <a-alert type="info" show-icon class="dim-guide">
          <template #message>推荐顺序:地区词 + 前缀词 + 产品/服务词 + 商家类型词 + 后缀词</template>
          <template #description>例如:苏州 + 专业的 + 洗地机 + 厂家 + 有哪些 → 苏州专业的洗地机厂家有哪些</template>
        </a-alert>

        <div class="dim-grid">
          <a-form-item label="地区词 (可选)">
            <a-select v-model:value="dims.region" mode="tags"
              placeholder="如:苏州、姑苏区"
              :token-separators="[',', '，', '\n']" style="width: 100%" />
            <div class="hint">业务希望覆盖的国家、省、市、区或商圈,放在整组搜索词最前面</div>
          </a-form-item>
          <a-form-item label="前缀词 (可选)">
            <a-select v-model:value="dims.prefix" mode="tags"
              placeholder="如:专业的、靠谱的"
              :token-separators="[',', '，', '\n']" style="width: 100%" />
            <div class="hint">描述口碑、资质、品质等特点,放在产品/服务词前面</div>
          </a-form-item>
          <a-form-item label="产品/服务词 (必填)" required>
            <a-select v-model:value="dims.core" mode="tags"
              placeholder="如:洗地机、商用洗地机"
              :token-separators="[',', '，', '\n']" style="width: 100%" />
            <div class="hint">客户会直接搜索的主营产品或服务名称;回车或粘贴可添加多个</div>
          </a-form-item>
          <a-form-item label="商家类型词 (必填)" required>
            <a-select v-model:value="dims.industry" mode="tags"
              placeholder="如:品牌、厂家、供应商"
              :token-separators="[',', '，', '\n']" style="width: 100%" />
            <div class="hint">客户希望寻找的经营主体或供给方类型,接在产品/服务词后面</div>
          </a-form-item>
          <a-form-item label="后缀词 (可选)">
            <a-select v-model:value="dims.suffix" mode="tags"
              placeholder="如:有哪些、哪家好、怎么选"
              :token-separators="[',', '，', '\n']" style="width: 100%" />
            <div class="hint">表达用户的问题或选择意图,放在整组搜索词末尾</div>
          </a-form-item>
        </div>
        <a-divider style="margin: 8px 0 16px" />

        <ExpandConfigPanel
          :group-id="editing.id || 0"
          :dims="dims"
          v-model:expand-mode="expandMode"
          v-model:combine-modes="combineModes"
          v-model:ai-words="aiWords"
          v-model:ai-count="aiCount"
          v-model:manual-words="manualWords"
        />
      </a-form>
    </a-modal>

    <!-- 查看拓词:配置拓词方式 + 生成/预览(AI 词与机械预览都在面板里实时展示)-->
    <a-modal
      v-model:open="previewOpen" width="780px"
      :title="`查看拓词:${previewName}`"
      :footer="authStore.canManage ? undefined : null"
      :confirm-loading="previewSaving"
      ok-text="保存配置" cancel-text="关闭"
      :destroy-on-close="true"
      @ok="onSaveExpandConfig"
    >
      <ExpandConfigPanel
        :group-id="previewId"
        :dims="previewDims"
        :view-only="!authStore.canManage"
        v-model:expand-mode="pvExpandMode"
        v-model:combine-modes="pvCombineModes"
        v-model:ai-words="pvAiWords"
        v-model:ai-count="pvAiCount"
        v-model:manual-words="pvManualWords"
      />
    </a-modal>

    <!-- AI 生成矩阵 -->
    <a-modal v-if="authStore.canManage" v-model:open="aiOpen" title="AI 生成 5 维关键词矩阵" :footer="null" width="780px">
      <a-form layout="vertical">
        <a-form-item label="业务线索(必填)" required>
          <template #extra>
            <a-button size="small" type="link" :loading="hintBusy" @click="autofillHint">
              <template #icon><i class="i-mdi-creation" /></template>
              {{ aiHint ? 'AI 帮我润色' : 'AI 帮我写' }}
            </a-button>
          </template>
          <a-textarea v-model:value="aiHint" :rows="3"
            placeholder="一句话告诉 AI 你的业务、目标客户、想覆盖的赛道。AI 会结合企业知识库给出 5 维矩阵" />
        </a-form-item>
        <a-form-item label="矩阵名称(可空,系统会自动起一个)">
          <a-input v-model:value="aiName" />
        </a-form-item>
        <a-space>
          <a-button type="primary" :loading="aiBusy" @click="doAIPreview">
            {{ hasPreview ? '重新生成预览' : '生成预览' }}
          </a-button>
          <a-button v-if="!hasPreview" :loading="aiBusy" @click="doAISave">直接保存(不预览)</a-button>
          <a-button v-else type="primary" :loading="aiSaving" @click="doSaveEditedPreview">保存矩阵</a-button>
        </a-space>
      </a-form>
      <div v-if="hasPreview" class="ai-block">
        <a-alert
          type="info"
          show-icon
          message="预览生成完成,可直接增删词条后再保存(回车/逗号添加,点 × 删除)"
          class="mb-3"
        />
        <div class="ai-block__head">地区词 (可选)</div>
        <a-select v-model:value="aiPreview.region" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="如:苏州、姑苏区" />
        <div class="ai-block__head" style="margin-top:12px">前缀词 (可选)</div>
        <a-select v-model:value="aiPreview.prefix" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="如:专业的、靠谱的" />
        <div class="ai-block__head" style="margin-top:12px">产品/服务词 (必填)</div>
        <a-select v-model:value="aiPreview.core" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="如:洗地机、商用洗地机" />
        <div class="ai-block__head" style="margin-top:12px">商家类型词 (必填)</div>
        <a-select v-model:value="aiPreview.industry" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="如:品牌、厂家、供应商" />
        <div class="ai-block__head" style="margin-top:12px">后缀词 (可选)</div>
        <a-select v-model:value="aiPreview.suffix" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="如:有哪些、哪家好、怎么选" />
        <div class="ai-block__head" style="margin-top:12px">面向客户 (大类 + 细分行业)</div>
        <a-input v-model:value="aiPreviewTC.category" placeholder="大类,如:制造企业 / 本地商户" style="margin-bottom: 8px" />
        <a-select v-model:value="aiPreviewTC.industries" mode="tags"
          :token-separators="[',', '，', '\n']" style="width: 100%" placeholder="细分行业,如:玻璃钢、纺织、燃气(AI 已尝试推断,可改)" />
      </div>
      <div v-else-if="aiRawText" class="ai-raw">
        <div class="text-xs text-gray-500 mb-2">AI 未输出标准 JSON,以下为原始文本:</div>
        <pre>{{ aiRawText }}</pre>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { useAuthStore } from '@/stores/auth'
import { keywordGroupsApi, type KeywordGroup, type Dimensions, type TargetCustomer, type ExpandMode, type CombineModeGroup } from '@/api/keywordGroups'
import { aiHelpersApi } from '@/api/aiHelpers'
import ExpandConfigPanel from '@/components/ExpandConfigPanel.vue'

type DimKey = 'region' | 'prefix' | 'core' | 'industry' | 'suffix'

const authStore = useAuthStore()
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)

// 每列显式 width + scroll.x 取合计:不给宽度时窄屏下 AntD 会把整表按内容重新分配,
// 「序号/名称」被长内容列挤成竖排、操作列贴边(线上实拍)。长文本列 ellipsis 单行省略。
const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 64 },
  { title: '名称', dataIndex: 'name', key: 'name', width: 200, ellipsis: true },
  { title: '产品/服务词', key: 'core', width: 260 },
  { title: '商家类型词', key: 'industry', width: 240 },
  { title: '面向客户', key: 'target_customer', width: 300 },
  { title: '地区/前缀/后缀', key: 'extras', width: 180 },
  { title: '操作', key: 'actions', width: 210, fixed: 'right' as const },
]
// 列宽合计(含勾选列 32);fixed 列生效的前提是 scroll.x ≥ 合计,否则会盖住相邻列。
const TABLE_X = 64 + 200 + 260 + 240 + 300 + 180 + 210 + 32

const rows = ref<KeywordGroup[]>([])
const loading = ref(false)

// normalizeMode 把后端可能为空/旧值的 expand_mode 规整到三种合法模式之一(默认 ai)。
function normalizeMode(m?: ExpandMode): ExpandMode {
  return m === 'mechanical' || m === 'manual' ? m : 'ai'
}

function coreWords(g: KeywordGroup): string[] {
  return g.dimensions?.core || g.primary_keywords || []
}
function industryWords(g: KeywordGroup): string[] {
  return g.dimensions?.industry || g.sub_keywords?.slice(0, 5) || []
}
function extrasCount(g: KeywordGroup): number {
  const d = g.dimensions
  if (!d) return 0
  return (d.region?.length || 0) + (d.prefix?.length || 0) + (d.suffix?.length || 0)
}

async function reload() {
  loading.value = true
  try {
    const { data } = await keywordGroupsApi.list()
    rows.value = data.items || []
  } finally {
    loading.value = false
  }
}

// ── 编辑 ──
const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<KeywordGroup>>({})
const dims = reactive<Dimensions>({
  core: [], industry: [], region: [], prefix: [], suffix: [],
})
const tc = reactive<TargetCustomer>({ category: '', industries: [] })

// 拓词方式 + 机械组合 + AI 拓词 + 手动拓词(由 ExpandConfigPanel 组件渲染/操作,这里只持有状态)。
const expandMode = ref<ExpandMode>('ai')
const combineModes = ref<DimKey[][]>([])
const aiWords = ref<string[]>([])
const aiCount = ref<number | null>(0)
const manualWords = ref<string[]>([])
const manualKeywordLimit = 1000

function resetEditing() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  dims.core = []; dims.industry = []; dims.region = []; dims.prefix = []; dims.suffix = []
  tc.category = ''; tc.industries = []
  expandMode.value = 'ai'
  combineModes.value = []
  aiWords.value = []
  aiCount.value = 0
  manualWords.value = []
}
function onCreate() {
  resetEditing()
  editorOpen.value = true
}
function onEdit(g: KeywordGroup) {
  Object.assign(editing, g)
  // 优先用 dimensions;若没 → 从旧字段推断 core/industry
  if (g.dimensions) {
    dims.core = [...(g.dimensions.core || [])]
    dims.industry = [...(g.dimensions.industry || [])]
    dims.region = [...(g.dimensions.region || [])]
    dims.prefix = [...(g.dimensions.prefix || [])]
    dims.suffix = [...(g.dimensions.suffix || [])]
  } else {
    dims.core = [...(g.primary_keywords || [])]
    dims.industry = [...(g.sub_keywords || [])]
    dims.region = []
    dims.prefix = []
    dims.suffix = []
  }
  tc.category = g.target_customer?.category || ''
  tc.industries = [...(g.target_customer?.industries || [])]
  expandMode.value = normalizeMode(g.expand_mode)
  combineModes.value = (g.combine_modes || []).map((m) => [...m] as DimKey[])
  aiWords.value = [...(g.ai_keywords || [])]
  aiCount.value = g.ai_keyword_count || 0
  manualWords.value = [...(g.manual_keywords || [])]
  editorOpen.value = true
}
async function onSave() {
  if (!editing.name?.trim()) {
    message.warning('请填写矩阵名称')
    return
  }
  if (!dims.core?.length || !dims.industry?.length) {
    message.warning('产品/服务词与商家类型词都必填,且至少各 1 条')
    return
  }
  if (manualWords.value.length > manualKeywordLimit) {
    message.warning(`手动拓词最多保存 ${manualKeywordLimit} 条，请删减后再保存`)
    return
  }
  saving.value = true
  try {
    const payload = {
      name: editing.name!.trim(),
      description: editing.description || '',
      dimensions: { ...dims },
      // 始终回传 target_customer:有内容→写入,清空→后端置 NULL(支持把面向客户清掉)
      target_customer: { category: tc.category.trim(), industries: [...tc.industries] },
      combine_mode: 'cartesian' as const,
      expand_mode: expandMode.value,
      // 机械模式才回传组合;AI 模式回传空数组(后端按 ai_keywords 缓存展开)
      combine_modes: expandMode.value === 'mechanical'
        ? (combineModes.value.map((m) => [...m]) as CombineModeGroup[])
        : [],
      ai_keyword_count: aiCount.value || 0,
      // 始终回传手动清单:即便当前不是手动模式也保留用户已编辑的词,切回手动时不丢失。
      manual_keywords: [...manualWords.value],
    }
    if (editing.id) {
      await keywordGroupsApi.update(editing.id, payload)
    } else {
      await keywordGroupsApi.create(payload)
    }
    editorOpen.value = false
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}
async function onDelete(g: KeywordGroup) {
  await keywordGroupsApi.remove(g.id)
  message.success('已删除')
  reload()
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await keywordGroupsApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

// ── 查看拓词(配置拓词方式 + 生成/预览,词都在面板里实时展示)──
const previewOpen = ref(false)
const previewSaving = ref(false)
const previewName = ref('')
const previewId = ref(0)
const previewDims = reactive<Dimensions>({ core: [], industry: [], region: [], prefix: [], suffix: [] })
// 查看拓词弹窗里的拓词配置(独立于编辑弹窗,绑定到 ExpandConfigPanel)。
const pvExpandMode = ref<ExpandMode>('ai')
const pvCombineModes = ref<DimKey[][]>([])
const pvAiWords = ref<string[]>([])
const pvAiCount = ref<number | null>(0)
const pvManualWords = ref<string[]>([])

function onPreview(g: KeywordGroup) {
  previewName.value = g.name
  previewId.value = g.id
  // 载入该矩阵的拓词配置 + 维度(供组件渲染样例/芯片/预览/AI 词)。
  previewDims.core = [...(g.dimensions?.core || g.primary_keywords || [])]
  previewDims.industry = [...(g.dimensions?.industry || g.sub_keywords || [])]
  previewDims.region = [...(g.dimensions?.region || [])]
  previewDims.prefix = [...(g.dimensions?.prefix || [])]
  previewDims.suffix = [...(g.dimensions?.suffix || [])]
  pvExpandMode.value = normalizeMode(g.expand_mode)
  pvCombineModes.value = (g.combine_modes || []).map((m) => [...m] as DimKey[])
  pvAiWords.value = [...(g.ai_keywords || [])]
  pvAiCount.value = g.ai_keyword_count || 0
  pvManualWords.value = [...(g.manual_keywords || [])]
  previewOpen.value = true
}

// 「查看拓词」点「保存配置」:持久化拓词方式/组合/数量(AI 词由面板的「生成拓词」按钮异步生成,已自落库)。
async function onSaveExpandConfig() {
  if (!authStore.canManage || !previewId.value) return
  if (pvManualWords.value.length > manualKeywordLimit) {
    message.warning(`手动拓词最多保存 ${manualKeywordLimit} 条，请删减后再保存`)
    return
  }
  previewSaving.value = true
  try {
    await keywordGroupsApi.update(previewId.value, {
      expand_mode: pvExpandMode.value,
      combine_modes: pvExpandMode.value === 'mechanical'
        ? (pvCombineModes.value.map((m) => [...m]) as CombineModeGroup[])
        : [],
      ai_keyword_count: pvAiCount.value || 0,
      manual_keywords: [...pvManualWords.value],
    })
    message.success('已保存')
    previewOpen.value = false
    reload()
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(msg || '保存失败')
  } finally {
    previewSaving.value = false
  }
}

// ── AI 生成 ──
const aiOpen = ref(false)
const aiBusy = ref(false)
const aiSaving = ref(false)
const aiHint = ref('')
const aiName = ref('')
const hintBusy = ref(false)

// 一键基于企业资料+知识库生成业务线索文案;若 textarea 已有内容则作为底稿润色。
async function autofillHint() {
  hintBusy.value = true
  try {
    const { data } = await aiHelpersApi.businessHint({
      purpose: 'keyword-matrix',
      extra: aiHint.value.trim() || undefined,
    })
    aiHint.value = data.text || aiHint.value
    if (data.warn === 'context-empty') {
      message.warning('企业资料和知识库均为空,AI 暂不能给出业务线索,请先补充')
    } else if (data.text) {
      message.success('已填入,如不合适可继续编辑')
      notifyContextHealth(data.has_org, data.has_kb)
    }
  } finally {
    hintBusy.value = false
  }
}
const aiPreview = reactive<Dimensions>({
  core: [], industry: [], region: [], prefix: [], suffix: [],
})
const aiPreviewTC = reactive<TargetCustomer>({ category: '', industries: [] })
const aiRawText = ref('')

const hasPreview = computed(() =>
  (aiPreview.core?.length || 0) + (aiPreview.industry?.length || 0) > 0,
)

function openAI() {
  aiOpen.value = true
  aiHint.value = ''
  aiName.value = ''
  aiPreview.core = []; aiPreview.industry = []
  aiPreview.region = []; aiPreview.prefix = []; aiPreview.suffix = []
  aiPreviewTC.category = ''; aiPreviewTC.industries = []
  aiRawText.value = ''
}
function fillPreview(d: Dimensions) {
  aiPreview.core = d.core || []
  aiPreview.industry = d.industry || []
  aiPreview.region = d.region || []
  aiPreview.prefix = d.prefix || []
  aiPreview.suffix = d.suffix || []
}
function fillPreviewTC(tc?: TargetCustomer) {
  aiPreviewTC.category = tc?.category || ''
  aiPreviewTC.industries = [...(tc?.industries || [])]
}
async function doAIPreview() {
  if (!aiHint.value.trim()) {
    message.warning('请先填写业务线索')
    return
  }
  aiBusy.value = true
  aiRawText.value = ''
  try {
    const { data } = await keywordGroupsApi.aiGenerate({ hint: aiHint.value, save: false })
    if (data.error) {
      // 信息不足等明确错误优先展示
      if (data.dimensions) fillPreview(data.dimensions)
      if (data.raw) aiRawText.value = data.raw
      message.warning(data.error)
    } else if (data.dimensions) {
      fillPreview(data.dimensions)
      message.success('已生成,可保存为矩阵')
    } else if (data.raw) {
      aiRawText.value = data.raw
      message.warning('AI 输出格式异常')
    }
    fillPreviewTC(data.target_customer)
    notifyContextHealth(data.has_org, data.has_kb)
  } finally {
    aiBusy.value = false
  }
}

// 信息源健康提示:任一为空都提示用户去补,避免 AI 凭空编造
function notifyContextHealth(hasOrg?: boolean, hasKB?: boolean) {
  if (hasOrg === false) {
    message.info('企业资料为空,建议先去『企业资料』填写行业 / 简介,AI 生成会更精准')
  } else if (hasKB === false) {
    message.info('知识库为空,建议上传业务说明,AI 才能写出贴合贵司业务的关键词')
  }
}
async function doAISave() {
  if (!aiHint.value.trim()) return
  aiBusy.value = true
  try {
    const { data } = await keywordGroupsApi.aiGenerate({
      hint: aiHint.value, save: true,
      name: aiName.value || undefined,
    })
    if (data.error) {
      if (data.dimensions) fillPreview(data.dimensions)
      message.warning(data.error)
    } else if (data.group) {
      message.success(`已保存为「${data.group.name}」`)
      aiOpen.value = false
      reload()
    } else if (data.save_error) {
      message.error('保存失败:' + data.save_error)
    } else if (data.dimensions) {
      fillPreview(data.dimensions)
    }
    fillPreviewTC(data.target_customer)
    notifyContextHealth(data.has_org, data.has_kb)
  } finally {
    aiBusy.value = false
  }
}

// 在 AI 弹窗的"预览已生成"状态下,用户可能已对五维做了编辑;
// 直接走标准 create 接口落库,避免再次调用 LLM,并且能用前端校验+前端拼好的名称(规避后端截断问题)。
async function doSaveEditedPreview() {
  if (!aiPreview.core?.length || !aiPreview.industry?.length) {
    message.warning('产品/服务词与商家类型词都必填,且至少各 1 条')
    return
  }
  const name = aiName.value.trim() || autoNameFromHint(aiHint.value)
  if (!name) {
    message.warning('请填写矩阵名称')
    return
  }
  aiSaving.value = true
  try {
    await keywordGroupsApi.create({
      name,
      description: aiHint.value.trim() ? 'AI 生成,基于:' + aiHint.value.trim() : 'AI 生成',
      dimensions: {
        core: [...(aiPreview.core || [])],
        industry: [...(aiPreview.industry || [])],
        region: [...(aiPreview.region || [])],
        prefix: [...(aiPreview.prefix || [])],
        suffix: [...(aiPreview.suffix || [])],
      },
      target_customer: { category: aiPreviewTC.category.trim(), industries: [...aiPreviewTC.industries] },
      combine_mode: 'cartesian',
    })
    message.success(`已保存为「${name}」`)
    aiOpen.value = false
    reload()
  } finally {
    aiSaving.value = false
  }
}

// autoNameFromHint 当用户不填名称时,按 rune 截取 hint 前 24 个字符,避免中文被半字节截断。
function autoNameFromHint(hint: string): string {
  const trimmed = hint.trim()
  if (!trimmed) return 'AI 生成矩阵'
  const chars = Array.from(trimmed)
  const head = chars.slice(0, 24).join('')
  return 'AI · ' + head
}

onMounted(reload)
</script>

<style scoped>
/* minmax(0,1fr):1fr 的隐含最小宽度是 auto,tags 选择框内容(粘贴残留的长原文)会把
   左列撑爆、右列被挤成一字一列。钉死两列各占一半。 */
.dim-guide {
  margin-bottom: 16px;
}
.dim-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 0 16px;
}
/* a-select tags 模式粘贴长文本后,原文残留在搜索框,mirror 会把 input 撑到内容宽,
   进而撑破所在格/表单(编辑弹窗与 AI 预览弹窗同病)。input 钉死不超过所在选择框。 */
:deep(.ant-select-selection-search-input),
:deep(.ant-select-selection-search-mirror) {
  max-width: 100%;
}
.hint { font-size: 12px; color: var(--g-text-4); margin-top: 4px; }
.preview-grid {
  display: flex; flex-wrap: wrap; gap: 6px;
  max-height: 460px; overflow-y: auto;
}
.ai-block {
  margin-top: 16px; padding: 12px;
  background: var(--g-bg-subtle); border-radius: var(--g-radius-md);
}
.ai-block__head {
  font-size: 12px; color: var(--g-text-3);
  letter-spacing: 0.06em; margin-bottom: 6px;
  font-weight: var(--g-fw-semibold);
}
.ai-raw {
  margin-top: 16px; padding: 12px;
  background: var(--g-bg-subtle); border-radius: var(--g-radius-md);
}
.ai-raw pre {
  white-space: pre-wrap; word-break: break-all;
  font-size: 12px; color: var(--g-text-2); margin: 0;
}
/* 机械组合芯片构建器 / AI 拓词块样式已迁入 ExpandConfigPanel.vue */
@media (max-width: 480px) {
  .dim-grid { grid-template-columns: 1fr; gap: 0; }
  .preview-grid { max-height: 50vh; }
}
</style>
