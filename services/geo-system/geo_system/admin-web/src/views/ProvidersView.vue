<template>
  <div class="page-wrap">
    <PageHeader eyebrow="AI INFRASTRUCTURE" title="AI Provider" subtitle="平台默认池(所有企业共用)">
      <template #actions>
        <a-button v-if="!srv.isNode" type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建 Provider
        </a-button>
      </template>
    </PageHeader>

    <a-alert v-if="srv.isNode" type="info" show-icon class="mb-3"
      message="AI 模型由中心统一提供"
      description="AI 模型由中心统一提供,本节点无需也无法在此配置;以下为只读展示。" />

    <a-alert type="info" show-icon class="mb-3"
      message="选 provider 的规则"
      description="文章生成、AI 生图等会按 kind 选当前 enabled 且优先级最高的 provider。所有企业共用此处配置,不再按企业分池。" />

    <SectionCard>
      <div class="mb-3">
        <a-space>
          <a-select v-model:value="kindFilter" allow-clear placeholder="kind" style="width: 140px">
            <a-select-option value="llm">llm</a-select-option>
            <a-select-option value="image">image</a-select-option>
          </a-select>
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
      </div>

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id" :pagination="false">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'kind'">
            <a-tag :color="kindColor(record.kind)">{{ record.kind }}</a-tag>
          </template>
          <template v-else-if="column.key === 'max_tokens'">
            <span v-if="record.kind === 'llm'">{{ record.max_tokens ? record.max_tokens.toLocaleString() : '不限' }}</span>
            <span v-else class="text-gray-400">—</span>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch :checked="record.enabled === 1" :disabled="srv.isNode" @change="(c: boolean) => onToggle(record, c)" />
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space v-if="!srv.isNode">
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
            <span v-else class="text-gray-400">—</span>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal
      v-if="!srv.isNode"
      v-model:open="editorOpen"
      :title="form.id ? '编辑 Provider' : '新建 Provider'"
      width="640px"
      @ok="onSave"
      :confirm-loading="saving"
    >
      <a-form layout="vertical">
        <!-- tenant_id 不再暴露给超管手填:统一走平台默认池 tenant_id=0,任何企业按需 fallback -->
        <a-form-item label="kind" required>
          <a-select v-model:value="form.kind" @change="onKindChange">
            <a-select-option value="llm">llm</a-select-option>
            <a-select-option value="image">image</a-select-option>
          </a-select>
        </a-form-item>

        <a-form-item label="预设(快速填)">
          <a-space wrap>
            <a-button v-for="p in presets[form.kind] || []" :key="p.label" size="small" @click="applyPreset(p)">
              {{ p.label }}
            </a-button>
          </a-space>
        </a-form-item>

        <a-form-item label="显示名" required>
          <a-input v-model:value="form.name" placeholder="如:DeepSeek 主模型" />
        </a-form-item>

        <a-row :gutter="16">
          <!-- 双列布局补响应式:窄屏(xs)单列占满,≥sm 恢复两列 -->
          <a-col :xs="24" :sm="12" :span="12">
            <a-form-item label="driver" required tooltip="protocol:openai 兼容协议适用绝大多数厂商">
              <a-select v-model:value="form.driver">
                <a-select-option value="openai">openai(OpenAI 兼容,用于 llm)</a-select-option>
                <a-select-option value="duomi">duomi(多米异步生图,用于 image)</a-select-option>
                <a-select-option value="anthropic">anthropic(预留,未实现)</a-select-option>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col :xs="24" :sm="12" :span="12">
            <a-form-item label="优先级" tooltip="数字越小越先选,默认 100">
              <a-input-number v-model:value="form.priority" :min="1" :max="999" style="width: 100%" />
            </a-form-item>
          </a-col>
        </a-row>

        <a-form-item label="Base URL" required>
          <a-input v-model:value="form.base_url" placeholder="https://api.deepseek.com" />
        </a-form-item>
        <a-form-item label="Model" required>
          <a-input v-model:value="form.model" placeholder="deepseek-chat" />
        </a-form-item>
        <a-form-item v-if="form.kind === 'llm'" label="多模态" tooltip="勾选=该模型可看图(用于图库图片自动标注 / 智能选图)">
          <a-checkbox
            :checked="form.multimodal === 1"
            @change="(e: any) => { form.multimodal = e.target.checked ? 1 : 0; if (!e.target.checked) form.captcha_recognition = 0 }"
          >
            支持图片输入(多模态),可用于图片标注
          </a-checkbox>
        </a-form-item>
        <a-form-item
          v-if="form.kind === 'llm' && form.multimodal === 1"
          label="验证码识别"
          tooltip="勾选=用该多模态模型识别测评/发文撞到的「按描述多选」九宫格验证码(如豆包/字节 semantic_reasoning)。只做识别,点选/拖拽由执行器负责。多个模型只需勾一个。"
        >
          <a-checkbox
            :checked="form.captcha_recognition === 1"
            @change="(e: any) => (form.captcha_recognition = e.target.checked ? 1 : 0)"
          >
            用于验证码识别(看九宫格图判哪些格子匹配)
          </a-checkbox>
        </a-form-item>
        <a-form-item
          v-if="form.kind === 'llm'"
          label="单次输出上限 max_tokens"
          tooltip="该模型单次最多生成多少 token(是「输出上限」,不是上下文窗口)。所有 AI 调用(文章生成 / 测评 / 客服 / 拓词等)都按此封顶,从源头防止超模型真实上限被供应商整单拒绝。0 = 不限,使用模型自身默认上限。"
        >
          <a-input-number
            v-model:value="form.max_tokens"
            :min="0"
            :max="1000000"
            :step="1000"
            style="width: 100%"
            placeholder="按该模型真实输出上限填,如 8192 / 16384;0=用模型默认"
          />
        </a-form-item>
        <a-form-item :label="form.id ? 'API Key(留空 = 不修改)' : 'API Key'" :required="!form.id">
          <a-input-password v-model:value="form.api_key" placeholder="sk-..." />
        </a-form-item>

        <!-- image kind 才显示异步生图的超时/轮询配置;落库到 provider.extra JSON 字段 -->
        <template v-if="form.kind === 'image'">
          <a-divider style="margin: 12px 0">异步生图配置</a-divider>
          <a-alert type="info" show-icon class="mb-3"
            message="多米 gpt-image-2 等高质量模型实测 3-8 分钟,默认总等待 600s(10 分钟)"
            description="超时按需上调,轮询间隔太短会加重对端负载,2000ms 是经验值。" />
          <a-row :gutter="16">
            <!-- 三列布局补响应式:xs 单列、sm 两列、≥md 恢复三列,避免窄屏挤压数字输入框 -->
            <a-col :xs="24" :sm="12" :md="8" :span="8">
              <a-form-item label="总等待超时(秒)" tooltip="提交任务后,最多等多久,超时返回失败。默认 600s">
                <a-input-number v-model:value="form.poll_timeout_sec" :min="30" :max="1800" :step="30" style="width: 100%" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12" :md="8" :span="8">
              <a-form-item label="轮询间隔(毫秒)" tooltip="每次查任务状态的间隔。默认 2000ms">
                <a-input-number v-model:value="form.poll_interval_ms" :min="500" :max="10000" :step="500" style="width: 100%" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12" :md="8" :span="8">
              <a-form-item label="单请求超时(秒)" tooltip="单次 HTTP 请求(提交 / 查询)的网络层超时。默认 30s">
                <a-input-number v-model:value="form.request_timeout_sec" :min="5" :max="120" :step="5" style="width: 100%" />
              </a-form-item>
            </a-col>
          </a-row>
        </template>

        <a-form-item>
          <a-checkbox v-model:checked="enabledChecked">启用</a-checkbox>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { providersApi, type Provider, type ProviderKind } from '@/api/providers'
import { useServerStore } from '@/stores/server'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'

const srv = useServerStore()

interface Preset {
  label: string
  driver: string
  base_url: string
  model: string
  max_tokens?: number // 该模型单次输出上限(仅 llm 预设填);0/缺省=不预填
}

// 国内最常用厂商的 BaseURL / 默认 model 预设(填表用,不强制)。
const presets: Record<ProviderKind, Preset[]> = {
  llm: [
    // max_tokens 为各模型常见「单次输出上限」参考值,点预设会一并填入,可按实际开通版本再调。
    { label: 'DeepSeek', driver: 'openai', base_url: 'https://api.deepseek.com', model: 'deepseek-chat', max_tokens: 8192 },
    { label: '通义千问', driver: 'openai', base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus', max_tokens: 8192 },
    { label: '智谱 GLM', driver: 'openai', base_url: 'https://open.bigmodel.cn/api/paas/v4', model: 'glm-4-plus', max_tokens: 4096 },
    { label: '月之暗面', driver: 'openai', base_url: 'https://api.moonshot.cn/v1', model: 'moonshot-v1-8k', max_tokens: 4096 },
    { label: 'SiliconFlow', driver: 'openai', base_url: 'https://api.siliconflow.cn/v1', model: 'deepseek-ai/DeepSeek-V3', max_tokens: 8192 },
    { label: 'OpenAI', driver: 'openai', base_url: 'https://api.openai.com/v1', model: 'gpt-4o-mini', max_tokens: 16384 },
  ],
  // image 走 duomi(https://duomiapi.com),POST /v1/images/generations?async=true + GET /v1/tasks/{id}
  image: [
    { label: '多米 gpt-image-2', driver: 'duomi', base_url: 'https://duomiapi.com', model: 'gpt-image-2' },
    { label: '多米 nano-banana(待官方上线)', driver: 'duomi', base_url: 'https://duomiapi.com', model: 'nano-banana' },
  ],
}

const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: 'kind', key: 'kind', width: 100 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: 'driver', dataIndex: 'driver', key: 'driver', width: 100 },
  { title: 'model', dataIndex: 'model', key: 'model' },
  { title: '输出上限', key: 'max_tokens', width: 100 },
  { title: '优先级', dataIndex: 'priority', key: 'priority', width: 80 },
  { title: '启用', key: 'enabled', width: 80 },
  { title: '操作', key: 'actions', width: 160 },
]

const rows = ref<Provider[]>([])
const loading = ref(false)
const kindFilter = ref<string | undefined>()
// tenantFilter 已废弃:统一只看平台默认池(tenant_id=0),不再暴露给超管手动切换

const editorOpen = ref(false)
const saving = ref(false)
const form = reactive({
  id: 0,
  tenant_id: 0,
  kind: 'llm' as ProviderKind,
  name: '',
  driver: 'openai',
  base_url: '',
  api_key: '',
  model: '',
  enabled: 1,
  multimodal: 0, // 是否多模态模型(可看图,用于图片标注/智能选图);仅 llm kind 有意义
  captcha_recognition: 0, // 是否用于验证码识别;仅多模态可勾
  max_tokens: 0, // 单次输出上限;0=不限(用模型默认)。仅 llm kind 有意义
  priority: 100,
  // image kind 才用,落到 provider.extra JSON 字段
  poll_timeout_sec: 600,
  poll_interval_ms: 2000,
  request_timeout_sec: 30,
})

const enabledChecked = computed({
  get: () => form.enabled === 1,
  set: (v: boolean) => { form.enabled = v ? 1 : 0 },
})

function kindColor(k: string): string {
  switch (k) {
    case 'llm': return 'blue'
    case 'image': return 'orange'
  }
  return 'default'
}

async function reload() {
  loading.value = true
  try {
    // tenant_id 不再筛选(都是平台默认池);后端 list 也只看 tenant_id=0
    const { data } = await providersApi.list({
      kind: kindFilter.value,
      tenant_id: 0,
    })
    rows.value = data.items
  } finally {
    loading.value = false
  }
}

function resetForm() {
  form.id = 0
  form.tenant_id = 0 // 统一平台默认池
  form.kind = 'llm'
  form.name = ''
  form.driver = 'openai'
  form.base_url = ''
  form.api_key = ''
  form.model = ''
  form.enabled = 1
  form.multimodal = 0
  form.captcha_recognition = 0
  form.max_tokens = 0
  form.priority = 100
  form.poll_timeout_sec = 600
  form.poll_interval_ms = 2000
  form.request_timeout_sec = 30
}

function onCreate() {
  resetForm()
  editorOpen.value = true
}

function onEdit(r: Provider) {
  form.id = r.id
  form.tenant_id = r.tenant_id
  form.kind = r.kind
  form.name = r.name
  form.driver = r.driver
  form.base_url = r.base_url
  form.api_key = '' // 留空 = 不修改
  form.model = r.model
  form.enabled = r.enabled
  form.multimodal = r.multimodal ?? 0
  form.captcha_recognition = r.captcha_recognition ?? 0
  form.max_tokens = r.max_tokens ?? 0
  form.priority = r.priority
  // 解析已有 extra JSON,缺字段就回退到默认
  const ex = (r.extra && typeof r.extra === 'object') ? r.extra as Record<string, unknown> : {}
  form.poll_timeout_sec = Number(ex.poll_timeout_sec) || 600
  form.poll_interval_ms = Number(ex.poll_interval_ms) || 2000
  form.request_timeout_sec = Number(ex.request_timeout_sec) || 30
  editorOpen.value = true
}

function onKindChange() {
  // 切 kind 时清掉 base_url / model 让用户重新选预设
  if (!form.id) {
    form.base_url = ''
    form.model = ''
  }
}

function applyPreset(p: Preset) {
  form.driver = p.driver
  form.base_url = p.base_url
  form.model = p.model
  if (p.max_tokens !== undefined) form.max_tokens = p.max_tokens
  if (!form.name) form.name = p.label
}

async function onSave() {
  if (!form.name || !form.base_url || !form.model) {
    message.warning('名称 / Base URL / Model 必填')
    return
  }
  if (!form.id && !form.api_key) {
    message.warning('新建时 API Key 必填')
    return
  }
  saving.value = true
  // image kind 才注入 extra:imagegen 域只看 poll_*/request_* 三个字段
  // llm kind 不需要 extra,留 undefined,后端不动它
  const extra = form.kind === 'image' ? {
    poll_timeout_sec: form.poll_timeout_sec,
    poll_interval_ms: form.poll_interval_ms,
    request_timeout_sec: form.request_timeout_sec,
  } : undefined
  try {
    await providersApi.save(
      {
        id: form.id || undefined,
        kind: form.kind,
        name: form.name,
        driver: form.driver,
        base_url: form.base_url,
        api_key: form.api_key || undefined,
        model: form.model,
        enabled: form.enabled,
        multimodal: form.multimodal,
        captcha_recognition: form.multimodal === 1 ? form.captcha_recognition : 0,
        max_tokens: form.max_tokens,
        priority: form.priority,
        extra,
      },
      form.tenant_id,
    )
    editorOpen.value = false
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}

async function onToggle(r: Provider, on: boolean) {
  await providersApi.save(
    {
      id: r.id,
      kind: r.kind,
      name: r.name,
      driver: r.driver,
      base_url: r.base_url,
      model: r.model,
      enabled: on ? 1 : 0,
      multimodal: r.multimodal, // 必带:后端整行 Save,省略会被零值覆盖,静默清掉多模态标志
      captcha_recognition: r.captcha_recognition, // 同理必带:省略会静默清掉验证码识别标志
      max_tokens: r.max_tokens, // 同理必带:省略会把已配置的输出上限清成 0(不限)
      priority: r.priority,
    },
    r.tenant_id,
  )
  r.enabled = on ? 1 : 0
}

async function onDelete(r: Provider) {
  await providersApi.remove(r.id)
  message.success('已删除')
  reload()
}

onMounted(reload)
</script>
