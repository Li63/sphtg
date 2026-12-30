<template>
  <a-modal
    :open="open"
    :title="modalTitle"
    width="720px"
    :footer="null"
    :destroy-on-close="false"
    @update:open="(v: boolean) => $emit('update:open', v)"
  >
    <div v-if="block && schema">
      <!-- 顶部 · variant 切换 + AI 重写 -->
      <div class="bem-head">
        <div class="bem-head__variants" v-if="schema.variants && schema.variants.length > 1">
          <span class="bem-head__label">样式变体</span>
          <a-radio-group :value="block.variant || schema.variants[0]" size="small"
            @update:value="(v: string) => setVariant(v)">
            <a-radio-button v-for="v in schema.variants" :key="v" :value="v">{{ v }}</a-radio-button>
          </a-radio-group>
        </div>
        <div class="bem-head__ai">
          <AIContextBadge scene="text" />
          <a-button type="primary" size="small" :loading="aiBusy" @click="$emit('ai-rewrite')">
            <ThunderboltOutlined /> AI 基于企业资料重写
          </a-button>
        </div>
      </div>

      <!-- 字段按"内容 / 参数 / 数据" 三组 -->
      <a-tabs v-model:active-key="activeTab" class="bem-tabs">
        <a-tab-pane key="content" :tab="`内容(${groupedFields.content.length})`">
          <template v-if="groupedFields.content.length">
            <BlockPropEditor v-for="f in groupedFields.content" :key="f.key"
              :field="f"
              :value="getProp(f.key, f.default)"
              :binding="bindingOf(f.key)"
              :binding-supported="true"
              :ai-allowed="true"
              :ai-busy="aiBusyKey === f.key"
              :link-options="linkOptions"
              @change="(v: unknown) => setProp(f.key, v)"
              @toggle-binding="toggleBinding"
              @ai-write="onAIWrite"
              @pick-image="$emit('pick-image', f.key)"
              @pick-image-list="(payload: any) => $emit('pick-image-list', payload)"
            />
          </template>
          <a-empty v-else description="该区块无文本类字段" />
        </a-tab-pane>

        <a-tab-pane key="param" :tab="`参数(${groupedFields.param.length})`">
          <template v-if="groupedFields.param.length">
            <BlockPropEditor v-for="f in groupedFields.param" :key="f.key"
              :field="f"
              :value="getProp(f.key, f.default)"
              :binding="bindingOf(f.key)"
              :binding-supported="f.type === 'image'"
              :ai-allowed="false"
              :link-options="linkOptions"
              @change="(v: unknown) => setProp(f.key, v)"
              @toggle-binding="toggleBinding"
              @pick-image="$emit('pick-image', f.key)"
              @pick-image-list="(payload: any) => $emit('pick-image-list', payload)"
            />
          </template>
          <a-empty v-else description="该区块无布局/参数字段" />
        </a-tab-pane>

        <a-tab-pane key="data" :tab="`数据(${groupedFields.data.length})`">
          <template v-if="groupedFields.data.length">
            <BlockPropEditor v-for="f in groupedFields.data" :key="f.key"
              :field="f"
              :value="getProp(f.key, [])"
              :binding="'manual'"
              :binding-supported="false"
              :ai-allowed="false"
              :list-ai-allowed="true"
              :list-ai-busy="listAiBusyKey === f.key"
              :list-ai-count="defaultListCount(f.key)"
              :link-options="linkOptions"
              @change="(v: unknown) => setProp(f.key, v)"
              @ai-fill-list="(k: string) => $emit('ai-fill-list', k)"
              @pick-image-list="(payload: any) => $emit('pick-image-list', payload)"
            />
          </template>
          <a-empty v-else description="该区块无列表类字段" />
        </a-tab-pane>

        <a-tab-pane key="style" :tab="`配色(${groupedFields.style.length})`">
          <template v-if="groupedFields.style.length">
            <a-alert
              type="info"
              show-icon
              banner
              class="bem-style-hint"
              message="留空 = 继承站点主题;填了只影响当前区块,不动整站。可单独给本区块的按钮、标题、背景、边框等部位换色。"
            />
            <BlockPropEditor v-for="f in groupedFields.style" :key="f.key"
              :field="f"
              :value="getProp(f.key, f.default)"
              :binding="'manual'"
              :binding-supported="false"
              :ai-allowed="false"
              :link-options="linkOptions"
              @change="(v: unknown) => setProp(f.key, v)"
            />
          </template>
          <a-empty v-else description="该区块无可调配色" />
        </a-tab-pane>
      </a-tabs>

      <div class="bem-footer">
        <a-button type="primary" @click="$emit('update:open', false)">完成</a-button>
      </div>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { ThunderboltOutlined } from '@ant-design/icons-vue'
import BlockPropEditor from './BlockPropEditor.vue'
import AIContextBadge from '@/components/AIContextBadge.vue'
import type { BlockSchema, PropField } from '@/api/sites'

interface BlockNode {
  type: string
  props?: Record<string, unknown>
  variant?: string
  binding?: Record<string, string>
}

const props = defineProps<{
  open: boolean
  block: BlockNode | null
  schema: BlockSchema | null
  linkOptions?: { value: string; label: string }[]
  aiBusy?: boolean
  aiBusyKey?: string
  // listAiBusyKey:当前正在 AI 填充的 list 字段 key,用于按钮 loading
  // 注意:命名特意小写 i 避免 listAIBusyKey 与 kebab-case 的 list-aibusy-key 不匹配
  listAiBusyKey?: string
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'ai-rewrite'): void
  (e: 'ai-write', key: string): void
  (e: 'ai-fill-list', key: string): void
  (e: 'pick-image', key: string): void
  (e: 'pick-image-list', payload: { fieldKey: string; idx: number; subKey: string }): void
}>()

// defaultListCount 跟后端 aihelper.go 的同名 helper 保持一致;
// 列表上限 + 推荐填多少给用户的"AI 智能填充" tooltip 直观可见。
function defaultListCount(listKey: string): number {
  const t = props.schema?.type || ''
  const k = t + ':' + listKey
  const map: Record<string, number> = {
    'feature_grid:features': 6,
    'testimonial_list:items': 3,
    'faq:items': 5,
    'team_grid:members': 4,
    'process_steps:steps': 4,
    'case_gallery:items': 6,
    'product_grid:products': 8,
    'stats_counter:items': 4,
    'logo_cloud:logos': 8,
  }
  return map[k] ?? 4
}

const activeTab = computed({
  get() { return _activeTab.value },
  set(v) { _activeTab.value = v },
})
import { ref } from 'vue'
const _activeTab = ref('content')

const modalTitle = computed(() => {
  if (!props.schema) return '编辑区块'
  return `编辑「${props.schema.label}」`
})

// 字段按类型分组到四个 tab
// 内容: text / textarea / url
// 配色: 以 _override_ 开头的高级配色字段(按钮/标题/背景/边框…的局部覆盖)
// 参数: select / number / bool / 非配色 color / image
// 数据: list
function fieldGroup(f: PropField): 'content' | 'param' | 'data' | 'style' {
  if (f.key.startsWith('_override_')) return 'style'
  if (f.type === 'list') return 'data'
  if (f.type === 'select' || f.type === 'number' || f.type === 'bool' ||
      f.type === 'color' || f.type === 'image') return 'param'
  return 'content'
}

const groupedFields = computed(() => {
  const out: Record<string, PropField[]> = { content: [], param: [], data: [], style: [] }
  if (!props.schema) return out
  for (const f of props.schema.fields) {
    out[fieldGroup(f)].push(f)
  }
  return out
})

function getProp(key: string, def?: unknown): unknown {
  const v = props.block?.props?.[key]
  if (v === undefined || v === null) return def
  return v
}
function setProp(key: string, val: unknown) {
  if (!props.block) return
  if (!props.block.props) props.block.props = {}
  ;(props.block.props as Record<string, unknown>)[key] = val
}
function setVariant(v: string) {
  if (!props.block) return
  props.block.variant = v
}
function bindingOf(key: string): 'auto' | 'manual' {
  const b = props.block?.binding?.[key]
  return b === 'auto' ? 'auto' : 'manual'
}
function toggleBinding(key: string) {
  if (!props.block) return
  if (!props.block.binding) props.block.binding = {}
  props.block.binding[key] = bindingOf(key) === 'auto' ? 'manual' : 'auto'
}
function onAIWrite(key: string) {
  emit('ai-write', key)
}
</script>

<style scoped>
.bem-head {
  display: flex; align-items: center; justify-content: space-between;
  gap: 12px; flex-wrap: wrap;
  padding: 12px 14px;
  background: var(--g-bg-subtle, #f8fafc);
  border-radius: 8px; margin-bottom: 16px;
}
.bem-head__variants { display: flex; align-items: center; gap: 12px; }
.bem-head__ai { display: flex; align-items: center; gap: 10px; }
.bem-head__label { font-size: 12.5px; color: var(--g-text-3); }
.bem-tabs :deep(.ant-tabs-nav) { margin-bottom: 16px; }
.bem-footer { display: flex; justify-content: flex-end; padding-top: 12px; border-top: 1px solid var(--g-border-light); margin-top: 12px; }
.bem-style-hint { margin-bottom: 14px; border-radius: 8px; }
</style>
