<!--
  MetricTaskCreateView 新建测效果任务向导。

  三步:
    1. 提取意图:手动填表 或 AI 一键自动生成(读知识库+关键词矩阵+企业信息)
    2. AI 智能生成提问词 → 用户编辑/确认
    3. 启动:跳到任务详情看进度

  AI 账号管理入口:右上角"AI 账号管理"按钮 → 跳转 metric-accounts 账号管理页(登录/重新登录/活性检测/删除)。
-->
<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="06 效果监测"
      :title="isEditingDraft ? '编辑监测任务' : '新建监测'"
      subtitle="靠 关键词矩阵(面向客户)+ 知识库 + 文章标题 智能生成提问;只需告诉系统测哪个品牌"
    >
      <template #actions>
        <a-button @click="goAccounts">
          <template #icon><UserOutlined /></template>
          AI 账号
        </a-button>
      </template>
    </PageHeader>

    <a-result
      v-if="metricDisabled"
      status="info"
      title="「AI 测评」功能未开通"
      sub-title="请联系平台运营开通后再使用 AI 测评功能。"
    />

    <a-result
      v-else-if="certBlocked"
      status="warning"
      title="完成企业认证后才能使用 AI 测评"
      sub-title="AI 测评会调度服务器实跑各 AI 平台,需企业认证通过后开放。请先完成企业认证。"
    >
      <template #extra>
        <a-button type="primary" @click="goCert">去企业认证</a-button>
      </template>
    </a-result>

    <template v-else>
    <a-alert
      v-if="desktopMonitorOnly"
      type="info"
      show-icon
      class="mb-3"
      message="当前监测将由本地桌面客户端自动执行，评分仍由服务器自动完成"
      :description="desktopOnlyReason || '所属代理商未开启平台代理 IP 池或未分配可用 IP。请在本地桌面客户端登录 AI 平台账号并开启「AI 自动监测」，监测结果将自动回传服务器完成评分与报告生成。'"
    />
    <a-steps :current="step" class="my-3" size="small">
      <a-step title="配置语料" description="选关键词矩阵 / 知识库" />
      <a-step title="确认提问词" description="审视 AI 生成的问题" />
      <a-step title="开始监测" description="进入任务详情" />
    </a-steps>

    <!-- Step 1: 配置语料(提问来源) -->
    <SectionCard v-if="step === 0" title="第一步:配置提问来源" subtitle="提问由 关键词矩阵(面向客户)+ 知识库 + 已发文章标题 智能生成;品牌名仅用于测曝光,不会出现在提问里">
      <template v-if="authStore.canManage" #actions>
        <a-button
          type="primary"
          :loading="aiFilling"
          @click="onAIPrefill"
        >
          <template #icon><ThunderboltOutlined /></template>
          AI 一键自动生成
        </a-button>
      </template>

      <a-form layout="vertical" :disabled="authStore.readOnly">
        <a-row :gutter="16">
          <a-col :span="24">
            <a-form-item label="品牌名称" required>
              <a-input v-model:value="form.brand_name" placeholder="请输入品牌名称" />
            </a-form-item>
          </a-col>
          <a-col :span="24">
            <a-form-item label="品牌别名(产品名 / 英文名 / 简称)">
              <a-select
                v-model:value="form.brand_aliases"
                mode="tags"
                placeholder="支持多个别名,用回车分隔"
              />
              <div class="hint">
                <template v-if="form.eval_kind === 'branded'">口碑测评:这些别名与品牌名一样,可出现在提问里</template>
                <template v-else>问 AI 时这些词都不会出现,确保答复是 AI 主动提到</template>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="24">
            <a-form-item label="测评类型" required>
              <a-radio-group v-model:value="form.eval_kind" button-style="solid">
                <a-radio-button value="unbranded">可见度测评</a-radio-button>
                <a-radio-button value="branded">口碑 / 品牌词测评</a-radio-button>
              </a-radio-group>
              <div class="hint">
                <template v-if="form.eval_kind === 'branded'">
                  直接问 AI 对 <b>「{{ form.brand_name || '本品牌' }}」</b> 的评价(怎么样 / 靠谱吗 / 和竞品比),提问<b>会带品牌名</b>,测口碑情感(正面 / 中性 / 负面)。适合拓词本就含品牌名、想看 AI 怎么评价自己的场景。
                </template>
                <template v-else>
                  默认。模拟不知道你品牌的用户问泛需求问题(提问<b>不带品牌名</b>),测 AI 会不会<b>主动推荐</b>你 —— 衡量 AI 可见度 / 曝光率。
                </template>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="任务名称" required>
              <a-input v-model:value="form.name" placeholder="例如:5 月 GEO 周报" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="检测平台" required>
              <a-checkbox-group v-model:value="form.platforms" class="plat-group">
                <div v-for="p in platforms" :key="p.code" class="plat-row">
                  <a-tooltip
                    :title="platformHint(p)"
                    placement="top"
                  >
                    <a-checkbox :value="p.code" :disabled="!isPlatformSelectable(p)">
                      {{ p.name }}
                      <span v-if="platformManaged && !isPlatformAvailable(p)" class="plat-unbound">·暂无可用账号（本轮省略）</span>
                      <span v-else-if="!isPlatformSelectable(p)" class="plat-unbound">·未登录</span>
                    </a-checkbox>
                  </a-tooltip>
                </div>
              </a-checkbox-group>
              <div v-if="platforms.length > 0" class="hint">
                启动时只问询有可用账号的已选平台；缺号平台本轮省略，其他平台继续执行。
              </div>
              <div v-if="platforms.length === 0" class="hint">暂无已启用平台,请联系超管</div>
              <div v-else-if="platformManaged && platforms.every((p) => !isPlatformAvailable(p))" class="hint">
                当前所有平台都暂无可用账号；可以先选择平台保存任务。若启动时仍全部不可用，任务不会入队。
              </div>
              <div v-else-if="!platformManaged && platforms.every((p) => !isPlatformSelectable(p))" class="hint">
                所有平台均未登录,请先点页面右上"AI 账号管理"按钮绑定账号
              </div>
              <!-- 任务执行使用的出口 IP:让企业用户知道任务跑的时候是从哪个 IP 出去的,
                   跟扫码 modal 显示的同源(sticky 复用) -->
              <div v-if="!platformManaged && currentProxy" class="proxy-hint">
                <span class="proxy-label">出口 IP</span>
                <span class="proxy-value">{{ currentProxy.ip }}</span>
                <span v-if="currentProxy.location" class="proxy-loc">· {{ currentProxy.location }}</span>
              </div>
            </a-form-item>
          </a-col>

          <a-col :span="12">
            <a-form-item label="关联企业知识库(可选)">
              <div style="display: flex; gap: 8px; margin-bottom: 8px">
                <a-select
                  v-model:value="kbCatFilter"
                  allow-clear
                  :options="kbCatOpts"
                  placeholder="先按分类筛选(可选,留空=全部分类)"
                  style="flex: 1"
                  @change="reloadKbOpts"
                />
                <a-button :disabled="authStore.readOnly || !kbOpts.length" @click="selectAllKbInCategory">全选本分类</a-button>
              </div>
              <a-select
                v-model:value="form.knowledge_base_ids"
                mode="multiple"
                :options="kbOpts"
                placeholder="不选 = 从全部知识库 RAG"
                :filter-option="filterByLabel"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item :label="`关键词矩阵(可多选,最多 ${MAX_MATRICES} 个;不选=用全部)`">
              <a-select
                v-model:value="form.keyword_group_ids"
                mode="multiple"
                :options="kwOpts"
                placeholder="不选 = 用本企业全部矩阵"
                :filter-option="filterByLabel"
              />
              <div class="hint">
                <span class="pool-badge">本词池共 <b>{{ poolCapped ? '≥' : '' }}{{ poolTotal }}</b> 个词</span>
                所选矩阵的「地区 × 服务内容 × 行业 × 前后缀」笛卡尔展开 + 去重后的关键词总量;每个词由 AI 改写成 1 条自然提问(不出现品牌名)。
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="选词方式 + 本次条数">
              <a-radio-group v-model:value="form.keyword_strategy">
                <a-radio-button value="rotate">轮询·推荐</a-radio-button>
                <a-radio-button value="random">随机</a-radio-button>
                <a-radio-button value="all">顺序</a-radio-button>
              </a-radio-group>
              <a-input-number
                v-model:value="form.question_count"
                :min="1"
                :max="QUESTION_CAP"
                class="ml-2"
                addon-before="本次"
                addon-after="条"
              />
              <a-button
                v-if="poolTotal > 0"
                size="small"
                class="ml-2"
                @click="form.question_count = Math.min(poolTotal, QUESTION_CAP)"
              >全选词池(≤{{ QUESTION_CAP }})</a-button>
              <div class="hint">
                <template v-if="form.keyword_strategy === 'rotate'">取「最久没做 / 从没做过」的 N 个词;多跑几次自动<b>覆盖全池</b> + 周期复测(持续监测推荐)。</template>
                <template v-else-if="form.keyword_strategy === 'random'">从词池随机取 N 个词(抽样)。</template>
                <template v-else>取词池<b>前 N 个</b>词(矩阵靠前=优先,确定性)。</template>
                <span class="eff-badge">本次生成 <b>{{ effectiveQuestions }}</b> 条 = 覆盖 {{ effectiveQuestions }} 个词</span>
                <span
                  v-if="form.keyword_strategy === 'rotate' && poolTotal > effectiveQuestions"
                  class="pool-badge"
                >词池 {{ poolCapped ? '≥' : '' }}{{ poolTotal }} 词 · 约 {{ Math.ceil(poolTotal / Math.max(1, effectiveQuestions)) }} 次覆盖一遍</span>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="出题方式">
              <a-radio-group v-model:value="form.question_mode">
                <a-radio-button value="ai">AI 改写提问</a-radio-button>
                <a-radio-button value="direct">直接用拓词</a-radio-button>
              </a-radio-group>
              <div class="hint">
                <template v-if="form.question_mode === 'ai'">把每个拓词交 AI 改写成一条自然口吻的提问(默认)。</template>
                <template v-else>直接把每个拓词原文当作提问去问各 AI 平台,不经 AI 二次改写 —— 更贴你配的词(需有关键词矩阵;无矩阵时回落 AI 出题)。</template>
              </div>
            </a-form-item>
          </a-col>
          <!-- 调试模式:勾上后任务跑起来时 Ask worker 会在五个关键节点写中间快照,
               任务详情页能看到完整时间线。普通客户跑任务不勾;遇到失败或答复为空
               这类情况时勾上重跑一次,从快照里定位卡在哪一步。 -->
          <a-col :span="24">
            <a-form-item label="调试模式">
              <a-checkbox v-model:checked="form.debug">
                启用 → 任务详情页显示每个询问的中间画面时间线(用于诊断失败原因)
              </a-checkbox>
            </a-form-item>
          </a-col>
        </a-row>
      </a-form>

      <div v-if="authStore.canManage" class="text-right mt-3">
        <a-space>
          <a-button @click="confirmClose(() => $router.back(), { title: '确认取消创建?', content: '已填写的任务配置不会保存。', okText: '确认取消' })">取消</a-button>
          <a-button type="primary" :loading="creating" :disabled="!canSubmit" @click="onExtractIntent">
            提取意图
            <template #icon><ArrowRightOutlined /></template>
          </a-button>
        </a-space>
      </div>
    </SectionCard>

    <!-- Step 2: 提问词编辑 -->
    <SectionCard v-if="step === 1" title="AI 已经生成提问词" subtitle="可逐条编辑或删除;确认后开始测效果">
      <template v-if="authStore.canManage" #actions>
        <a-button :loading="regenerating" @click="onRegenerate">
          <template #icon><ReloadOutlined /></template>
          重新生成
        </a-button>
      </template>
      <a-table
        :columns="questionCols"
        :data-source="questions"
        row-key="id"
        :pagination="false"
        size="small"
      >
        <template #bodyCell="{ column, record, index }">
          <template v-if="column.key === 'dimension'">
            <a-input v-model:value="record.dimension" size="small" :disabled="authStore.readOnly" />
          </template>
          <template v-else-if="column.key === 'question'">
            <a-input v-model:value="record.question" size="small" :disabled="authStore.readOnly" />
          </template>
          <template v-else-if="column.key === 'intent'">
            <a-input v-model:value="record.intent" size="small" placeholder="提问意图" :disabled="authStore.readOnly" />
          </template>
          <template v-else-if="column.key === 'actions' && authStore.canManage">
            <a-button type="link" danger @click="questions.splice(index, 1)">删除</a-button>
          </template>
        </template>
      </a-table>
      <a-button v-if="authStore.canManage" class="mt-2" block dashed @click="addEmptyQuestion">
        <template #icon><PlusOutlined /></template>
        加一个问题
      </a-button>
      <div v-if="authStore.canManage" class="text-right mt-3">
        <a-space>
          <a-button @click="step = 0">返回修改资料</a-button>
          <a-button type="primary" :loading="starting" :disabled="questions.length === 0" @click="onStart">
            开始监测
            <template #icon><PlayCircleOutlined /></template>
          </a-button>
        </a-space>
      </div>
    </SectionCard>

    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { confirmClose } from '@/plugins/guardClose'
import { message } from 'ant-design-vue'
import {
  PlusOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
  UserOutlined,
  PlayCircleOutlined,
  ArrowRightOutlined,
} from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import {
  metricApi,
  type CreateTaskInput,
  type MetricQuestion,
  type PlatformInfo,
  type ProxyDisplay,
} from '@/api/metric'
import { knowledgeApi } from '@/api/knowledge'
import { knowledgeCategoriesApi } from '@/api/knowledgeCategories'
import { keywordGroupsApi } from '@/api/keywordGroups'
import { useAuthStore } from '@/stores/auth'
import {
  managedPlatformAvailable,
  metricAccountSource,
  platformSelectable,
  type MetricAccountSource,
} from '@/utils/metricAccountSource'

const router = useRouter()
const route = useRoute()
// 路由带 :id = 续编草稿任务(/metric/:id/edit),仅影响标题展示
const isEditingDraft = computed(() => !!route.params.id)

// AI 测评开关:企业被关停测评时,本页展示"未开通"空态并跳过初始化请求。
const authStore = useAuthStore()
const metricDisabled = computed(() => authStore.tenant?.metric_enabled === 0)
// 未认证企业:测评占服务器性能,后端已拦,前端展示"去认证"空态并跳过初始化请求。
const certBlocked = computed(() => authStore.certBlocked)
function goCert() { router.push({ name: 'enterprise-cert' }) }

const form = reactive({
  name: '',
  brand_name: '',
  brand_aliases: [] as string[],
  platforms: [] as string[],
  knowledge_base_ids: [] as number[],
  // 选词配置(词驱动 0092):候选矩阵(空=全选本企业全部)+ 策略 all/random/rotate;
  // 策略作用在【词】层:all=整池都做(封顶20)/ random=池中随机 N 词 / rotate=轮询取最久未做的 N 词。
  keyword_group_ids: [] as number[],
  // 选词方式默认轮询(推荐):跨次覆盖全池 + 周期复测,最贴 AI 测评「持续监测」场景。
  keyword_strategy: 'rotate' as 'all' | 'random' | 'rotate',
  // 本次条数 N(0106 redesign):三种选词方式都用它 = 取多少词(每词 1 题),夹到 [1,20]。
  question_count: 5,
  // 出题方式(0106):ai=每个拓词交 AI 改写成自然提问(默认);direct=直接用拓词原文当提问(跳过 AI)。
  question_mode: 'ai' as 'ai' | 'direct',
  // 测评类型(0113 双轨):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)。
  eval_kind: 'unbranded' as 'unbranded' | 'branded',
  debug: false,
})

const step = ref(0)
const aiFilling = ref(false)
const creating = ref(false)
const regenerating = ref(false)
const starting = ref(false)
const taskId = ref<number | null>(null)
const questions = ref<MetricQuestion[]>([])
// 续编时携带"编辑器不暴露但后端仍保留"的字段(产品说明/品牌描述/地域/网址/转化目标/extra),
// 随 updateTask 回传,避免被清空(经向导新建的任务这些本就为空,自动模板任务可能有值)。
const carryOver = ref<Partial<CreateTaskInput>>({})

const platforms = ref<PlatformInfo[]>([])
const accountSource = ref<MetricAccountSource>('tenant')
const desktopMonitorOnly = ref(false)
const desktopOnlyReason = ref('')
const platformManaged = computed(() => accountSource.value === 'platform')
// 当前 tenant 被分配的出口代理 IP(展示给企业用户看)
const currentProxy = ref<ProxyDisplay | null>(null)
async function reloadProxy() {
  try {
    const { data } = await metricApi.myProxy()
    currentProxy.value = data?.proxy ?? null
  } catch (e) {
    console.error('[metric] load my-proxy failed', e)
    currentProxy.value = null
  }
}
const kbOpts = ref<{ value: number; label: string }[]>([])
// 知识库分类筛选:undefined=全部;0=默认分类;>0=用户分类。用于缩小候选范围。
const kbCatFilter = ref<number | undefined>(undefined)
const kbCatOpts = ref<{ value: number; label: string }[]>([])
async function reloadKbOpts() {
  try {
    const { data } = await knowledgeApi.list({ page_size: 200, category_id: kbCatFilter.value })
    kbOpts.value = (data.items || []).map((k) => ({ value: k.id, label: k.title }))
  } catch {
    kbOpts.value = []
  }
}
// 一键全选「当前分类」下的全部知识库(并入已选)。
function selectAllKbInCategory() {
  const ids = kbOpts.value.map((o) => o.value)
  form.knowledge_base_ids = Array.from(new Set([...form.knowledge_base_ids, ...ids]))
}
const kwOpts = ref<{ value: number; label: string }[]>([])

// 矩阵多选上限:与后端 MaxMatricesPerTask 一致(防词池/prompt 爆炸)。
const MAX_MATRICES = 5
watch(() => form.keyword_group_ids.length, (n) => {
  if (n > MAX_MATRICES) {
    form.keyword_group_ids = form.keyword_group_ids.slice(0, MAX_MATRICES)
    message.warning(`最多选择 ${MAX_MATRICES} 个关键词矩阵`)
  }
})

// 词池大小(诉求5):选好矩阵后实时拉取去重词数,展示"涉及多少词"并推导本次将做几词。
const QUESTION_CAP = 20 // 与后端 maxWordQuestionsPerTask 一致
const poolTotal = ref(0)
const poolCapped = ref(false)
let poolReqSeq = 0
async function reloadPoolSize() {
  const seq = ++poolReqSeq
  try {
    const { data } = await metricApi.keywordPoolSize(form.keyword_group_ids)
    if (seq !== poolReqSeq) return // 丢弃过期响应(连点矩阵时只认最后一次)
    poolTotal.value = data.total || 0
    poolCapped.value = !!data.capped
  } catch {
    if (seq === poolReqSeq) { poolTotal.value = 0; poolCapped.value = false }
  }
}
// 矩阵选择变化即刷新词池(含"不选=全部"→空数组也拉全部)。
watch(() => form.keyword_group_ids.slice(), reloadPoolSize)

// 本次实际生成的提问数(=覆盖词数):三种选词方式统一 = min(本次条数 N, 词池大小);
// 无矩阵兜底走品牌模式 = N。口径与后端 selectWorkingWords(want=clampQuestionCount(N)) 完全一致。
const effectiveQuestions = computed(() => {
  if (poolTotal.value <= 0) return form.question_count // 无矩阵兜底:品牌模式提问数
  return Math.min(form.question_count, poolTotal.value)
})
// 本次提问数夹到 [1, 20]。
watch(() => form.question_count, (n) => {
  if (n > QUESTION_CAP) form.question_count = QUESTION_CAP
  else if (!n || n < 1) form.question_count = 1
})

// 企业自有账号仅允许选择当前判定可用的平台；平台托管模式允许保留暂无账号的平台，
// 后端在启动时按最新账号状态只执行可用平台。
function isPlatformSelectable(p: PlatformInfo): boolean {
  return platformSelectable(p, accountSource.value)
}
function isPlatformAvailable(p: PlatformInfo): boolean {
  return managedPlatformAvailable(p)
}
function platformHint(p: PlatformInfo): string {
  if (platformManaged.value && !isPlatformAvailable(p)) {
    return `${p.bindable_reason ? `${p.bindable_reason}；` : ''}启动时若仍无可用账号，本轮省略该平台，其他平台继续执行`
  }
  return !isPlatformSelectable(p) ? p.bindable_reason || '未绑定该平台账号' : ''
}

const questionCols = computed(() => [
  { title: '#', dataIndex: 'position', key: 'position', width: 50 },
  { title: '维度', key: 'dimension', width: 110 },
  { title: '提问词', key: 'question' },
  { title: '意图', key: 'intent', width: 200 },
  ...(authStore.canManage ? [{ title: '操作', key: 'actions', width: 70 }] : []),
])

const canSubmit = computed(() => {
  if (authStore.readOnly) return false
  if (form.platforms.length === 0) return false
  if (!form.name.trim()) return false
  return !!form.brand_name.trim()
})

// AI 一键自动生成:读 keyword_groups + knowledge + tenant 信息,LLM 填好表单返回
async function onAIPrefill() {
  if (authStore.readOnly) return
  aiFilling.value = true
  try {
    const { data } = await metricApi.aiPrefill('')
    // 把后端返回的字段 fill 到表单(仅覆盖**空**字段,避免覆盖用户已填的内容)
    if (data.name && !form.name) form.name = data.name
    if (data.brand_name && !form.brand_name) form.brand_name = data.brand_name
    if (data.brand_aliases?.length && form.brand_aliases.length === 0) {
      form.brand_aliases = data.brand_aliases
    }
    if (data.suggested_platforms?.length && form.platforms.length === 0) {
      // 只勾上仍在已启用列表 + 已绑定且健康的平台
      // 避免 AI 建议了一堆,结果用户根本没登录,任务跑挂
      const selectable = new Set(
        platforms.value.filter(isPlatformSelectable).map((p) => p.code),
      )
      form.platforms = data.suggested_platforms.filter((c) => selectable.has(c))
    }
    message.success('AI 已自动填写,请审视后调整')
  } catch (e) {
    console.error('[metric] ai prefill failed', e)
  } finally {
    aiFilling.value = false
  }
}

function filterByLabel(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}

function goAccounts() {
  router.push({ name: 'metric-accounts' })
}

function addEmptyQuestion() {
  if (authStore.readOnly) return
  questions.value.push({
    id: -Date.now(), // 临时 id,后端会重新分配
    task_id: taskId.value || 0,
    tenant_id: 0,
    dimension: '',
    question: '',
    intent: '',
    position: questions.value.length,
    dimension_signature: '',
    created_at: '',
  })
}

async function onExtractIntent() {
  if (authStore.readOnly) return
  creating.value = true
  try {
    const payload: CreateTaskInput = {
      // carryOver 在前:续编时保留编辑器不暴露的字段;新建时为空对象无影响。表单字段在后,不会被覆盖。
      ...carryOver.value,
      name: form.name,
      brand_name: form.brand_name,
      brand_aliases: form.brand_aliases,
      platforms: form.platforms,
      knowledge_base_ids: form.knowledge_base_ids,
      keyword_group_ids: form.keyword_group_ids,
      keyword_strategy: form.keyword_strategy,
      question_count: form.question_count,
      question_mode: form.question_mode,
      eval_kind: form.eval_kind,
      debug: form.debug,
    }
    // 已有 taskId(续编草稿,或本次已提取过又"返回修改资料"):更新这同一个 pending 任务,
    // 不再每次新建 → 避免 pending 草稿堆积;否则才创建新任务。
    if (taskId.value) {
      await metricApi.updateTask(taskId.value, payload)
    } else {
      const { data } = await metricApi.createTask(payload)
      taskId.value = data.id
    }
    // 配置可能已变,重新生成提问词(generateQuestions 内部整批替换旧问题)
    const qs = await metricApi.generateQuestions(taskId.value)
    questions.value = qs.data.items || []
    step.value = 1
  } catch (e) {
    console.error('[metric] extract intent failed', e)
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err?.response?.data?.error || '生成提问词失败,请检查配置')
  } finally {
    creating.value = false
  }
}

async function onRegenerate() {
  if (authStore.readOnly) return
  if (!taskId.value) return
  regenerating.value = true
  try {
    const qs = await metricApi.generateQuestions(taskId.value)
    questions.value = qs.data.items || []
    message.success('已重新生成')
  } catch (e) {
    console.error('[metric] regenerate failed', e)
  } finally {
    regenerating.value = false
  }
}

async function onStart() {
  if (authStore.readOnly) return
  if (!taskId.value) return
  starting.value = true
  try {
    // 先保存提问词编辑结果
    await metricApi.updateQuestions(taskId.value, questions.value)
    // 然后启动任务
    await metricApi.startTask(taskId.value)
    message.success('任务已加入排队,可在效果总览查看进度')
    step.value = 2
    setTimeout(() => router.push(`/metric/${taskId.value}`), 600)
  } catch (e) {
    console.error('[metric] start task failed', e)
  } finally {
    starting.value = false
  }
}

// 续编草稿(pending)任务:路由带 :id 时,加载该任务 + 已生成的提问词,回填表单并跳到
// "确认提问词"步骤(step=1)。非 pending(已开跑/完成)不允许在此编辑,直接转详情页。
async function resumeIfEditing() {
  const rawId = route.params.id
  const id = rawId ? Number(rawId) : 0
  if (!id) return
  try {
    const { data } = await metricApi.getTask(id)
    if (data.task.status !== 'pending') {
      router.replace(`/metric/${id}`)
      return
    }
    const t = data.task
    taskId.value = id
    // 保留编辑器不暴露的字段,updateTask 时原样回传,不清空
    carryOver.value = {
      product_description: t.product_description,
      brand_description: t.brand_description,
      region: t.region,
      source_url: t.source_url,
      conversion_goal_id: t.conversion_goal_id,
      extra_params: t.extra_params,
    }
    form.name = t.name || ''
    form.brand_name = t.brand_name || ''
    form.brand_aliases = t.brand_aliases || []
    form.platforms = (t.platforms || '').split(',').map((s) => s.trim()).filter(Boolean)
    form.knowledge_base_ids = t.knowledge_base_ids || []
    form.keyword_group_ids = t.keyword_group_ids || []
    form.keyword_strategy = t.keyword_strategy === 'random' || t.keyword_strategy === 'rotate' ? t.keyword_strategy : 'all'
    form.question_count = t.question_count || 5
    form.question_mode = t.question_mode === 'direct' ? 'direct' : 'ai'
    form.eval_kind = t.eval_kind === 'branded' ? 'branded' : 'unbranded'
    form.debug = t.debug_enabled === 1
    questions.value = data.questions || []
    step.value = 1 // 直接进"确认提问词"步骤
  } catch (e) {
    console.error('[metric] resume editing failed', e)
    message.error('加载草稿任务失败')
    router.replace('/metric-dashboard')
  }
}

onMounted(async () => {
  if (metricDisabled.value || certBlocked.value) return // 未开通 / 未认证:不做初始化请求,直接展示空态
  try {
    const [platRes, accountRes, kbRes, kwRes, kbCatRes] = await Promise.all([
      metricApi.listPlatforms(),
      metricApi.listAccounts().catch(() => ({
        data: { items: [], platforms: {}, account_source: 'tenant' as const },
      })),
      knowledgeApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
      keywordGroupsApi.list().catch(() => ({ data: { items: [] } })),
      knowledgeCategoriesApi.list().catch(() => ({ data: { items: [] } })),
    ])
    accountSource.value = metricAccountSource(accountRes.data)
    if (metricAccountSource(platRes.data) === 'platform') accountSource.value = 'platform'
    desktopMonitorOnly.value = platRes.data.execution_channel === 'desktop'
    desktopOnlyReason.value = platRes.data.desktop_only_reason || ''
    // 平台托管模式不展示任何出口信息；企业自有模式保留原来的出口提示。
    if (!platformManaged.value) reloadProxy()
    platforms.value = platRes.data.items || []
    // knowledge_items 的标题字段叫 title 而非 name
    kbOpts.value = (kbRes.data.items || []).map((k: { id: number; title: string }) => ({
      value: k.id,
      label: k.title,
    }))
    kbCatOpts.value = (kbCatRes.data.items || []).map((c: { id: number; name: string; item_count: number }) => ({
      value: c.id,
      label: `${c.name}(${c.item_count})`,
    }))
    kwOpts.value = (kwRes.data.items || []).map((g: { id: number; name: string }) => ({
      value: g.id,
      label: g.name,
    }))
    // 选项就绪后再回填,保证矩阵/知识库多选能正确显示标签
    await resumeIfEditing()
    // 初始化词池大小(默认"不选=全部"也展示总词数)
    reloadPoolSize()
  } catch (e) {
    console.error('[metric] load options failed', e)
  }
})
</script>

<style scoped>
.hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 4px;
}
.hint .pool-badge,
.hint .eff-badge {
  display: inline-block;
  padding: 1px 7px;
  margin-right: 6px;
  border-radius: 4px;
  background: var(--g-bg-2, #eef2fb);
  color: var(--g-text-2, #475569);
}
.hint .eff-badge {
  margin-right: 0;
  margin-left: 6px;
  background: color-mix(in srgb, #1e40af 10%, transparent);
  color: #1e40af;
}
.hint .pool-badge b,
.hint .eff-badge b { color: #1e40af; }
/* 不再 override 按钮颜色 - 用项目主色 #1e40af (App.vue ConfigProvider 配的)
   跟"+新增平台"等其它 primary 按钮风格完全一致 */
.plat-group {
  display: flex;
  flex-wrap: wrap;
  gap: var(--g-space-3);
}
/* plat-row:把 checkbox 跟"检测"按钮放一行,中间间距小一点 */
.plat-row {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.plat-unbound {
  margin-left: 4px;
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
/* 出口 IP 提示:跟 hint 同级风格但更显眼一点(让企业用户能注意到) */
.proxy-hint {
  margin-top: 4px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  background: var(--g-bg-2, #f4f6fa);
  border-radius: 4px;
  font-size: var(--g-fs-xs);
}
.proxy-hint .proxy-label {
  color: var(--g-text-3);
}
.proxy-hint .proxy-value {
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  color: var(--g-text-1);
  font-weight: 500;
}
.proxy-hint .proxy-loc {
  color: var(--g-text-2);
}
.w-full {
  width: 100%;
}
@media (max-width: 480px) {
  .plat-row { align-items: flex-start; flex-direction: column; }
  .proxy-hint { align-items: flex-start; flex-wrap: wrap; }
}
</style>
