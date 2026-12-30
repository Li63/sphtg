<template>
  <!-- 单字段渲染:按 type 分发到合适的控件;list 类型递归渲染子字段 -->
  <div class="bp" :class="{ 'bp--list': field.type === 'list' }">
    <!-- 普通字段:标签 + AI 按钮 + binding 切换 + 控件 -->
    <div v-if="field.type !== 'list'" class="bp__label">
      <span class="bp__name">{{ field.label || field.key }}</span>
      <span v-if="field.required" class="bp__req">*</span>
      <a-tooltip v-if="aiAllowed" title="AI 帮我写">
        <a-button type="link" size="small" :loading="aiBusy" @click="onAIWrite">
          <ThunderboltOutlined />
        </a-button>
      </a-tooltip>
      <a-tooltip v-if="bindingSupported"
        :title="binding === 'auto' ? '自动跟随企业资料,点击切手动' : '手动填写,点击切自动跟随'">
        <a-tag :color="binding === 'auto' ? 'blue' : 'default'"
          style="cursor: pointer; margin-left: 8px; user-select: none"
          @click="$emit('toggle-binding', field.key)">
          {{ binding === 'auto' ? 'auto' : 'manual' }}
        </a-tag>
      </a-tooltip>
    </div>

    <!-- 控件按 type 分发 -->
    <template v-if="field.type === 'text'">
      <a-input :value="strVal" :placeholder="field.help || ''" @update:value="(v: string) => $emit('change', v)" />
    </template>

    <template v-else-if="field.type === 'textarea'">
      <a-textarea :value="strVal" :rows="3" :placeholder="field.help || ''" @update:value="(v: string) => $emit('change', v)" />
    </template>

    <template v-else-if="field.type === 'url'">
      <a-auto-complete :value="strVal" :options="linkOptions" :filter-option="filterLink"
        style="width: 100%" @update:value="(v: string) => $emit('change', v)" placeholder="如 /about、#contact、https://...">
        <template #default>
          <a-input />
        </template>
      </a-auto-complete>
    </template>

    <template v-else-if="field.type === 'image'">
      <a-input :value="strVal" :placeholder="field.help || '粘贴 URL 或点下方从图库选'"
        @update:value="(v: string) => $emit('change', v)" />
      <a-button size="small" block style="margin-top: 6px" @click="$emit('pick-image')">选择图片 / 上传</a-button>
      <div v-if="strVal" class="bp__img-preview"><img :src="strVal" alt="" /></div>
    </template>

    <template v-else-if="field.type === 'color'">
      <a-input :value="strVal" placeholder="#3b82f6" @update:value="(v: string) => $emit('change', v)">
        <template #addonAfter>
          <input type="color" :value="strVal || '#3b82f6'"
            @input="(e) => $emit('change', (e.target as HTMLInputElement).value)"
            style="width: 28px; height: 22px; border: 0; padding: 0; cursor: pointer; background: transparent" />
        </template>
      </a-input>
    </template>

    <template v-else-if="field.type === 'number'">
      <a-input-number :value="numVal" style="width: 100%" @update:value="(v: number | string) => $emit('change', Number(v) || 0)" />
    </template>

    <template v-else-if="field.type === 'select'">
      <a-select :value="strVal" :options="(field.options || []).map((o) => ({ value: o, label: o }))"
        style="width: 100%" @update:value="(v: string) => $emit('change', v)" />
    </template>

    <template v-else-if="field.type === 'bool'">
      <a-switch :checked="!!value" @change="(v: boolean) => $emit('change', v)" />
    </template>

    <!-- 列表型:渲染所有 item + 增删 + AI 一键填 N 条 -->
    <template v-else-if="field.type === 'list'">
      <div class="bp-list">
        <div class="bp-list__head">
          <span class="bp-list__title">{{ field.label || field.key }}</span>
          <span class="bp-list__count">{{ (listVal || []).length }}/{{ field.max || 99 }}</span>
          <a-tooltip
            v-if="listAiAllowed"
            :title="`AI 基于企业资料 + 知识库生成 ${listAiCount} 条`"
          >
            <a-button
              type="link"
              size="small"
              :loading="listAiBusy"
              class="bp-list__ai"
              @click="onAIFillList"
            >
              <ThunderboltOutlined /> AI 智能填充
            </a-button>
          </a-tooltip>
        </div>
        <div v-for="(item, idx) in listVal" :key="idx" class="bp-list__item">
          <div class="bp-list__item-head">
            <span>第 {{ idx + 1 }} 项</span>
            <a-space size="small">
              <a-button size="small" type="text" :disabled="idx === 0" @click="moveItem(idx, -1)">↑</a-button>
              <a-button size="small" type="text" :disabled="idx === (listVal.length - 1)" @click="moveItem(idx, 1)">↓</a-button>
              <a-button size="small" type="text" danger @click="removeItem(idx)">
                <DeleteOutlined />
              </a-button>
            </a-space>
          </div>
          <BlockPropEditor v-for="sub in field.item_fields || []" :key="sub.key"
            :field="sub"
            :value="(item || {})[sub.key]"
            :link-options="linkOptions"
            :binding="'manual'"
            :binding-supported="false"
            :ai-allowed="false"
            @change="(v: unknown) => updateItemField(idx, sub.key, v)"
            @pick-image="$emit('pick-image-list', { fieldKey: field.key, idx, subKey: sub.key })"
          />
        </div>
        <a-button block size="small" :disabled="field.max ? listVal.length >= field.max : false" @click="addItem">
          <PlusOutlined /> 添加一项
        </a-button>
      </div>
    </template>

    <div v-if="field.help && field.type !== 'image' && field.type !== 'text' && field.type !== 'url' && field.type !== 'textarea'" class="bp__help">{{ field.help }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { ThunderboltOutlined, DeleteOutlined, PlusOutlined } from '@ant-design/icons-vue'
import type { PropField } from '@/api/sites'

const props = defineProps<{
  field: PropField
  value: unknown
  binding?: 'auto' | 'manual'
  bindingSupported?: boolean
  aiAllowed?: boolean
  aiBusy?: boolean
  // list 类型的"AI 智能填充"独立开关 — 默认 false,父层显式打开后才显示按钮。
  // 单独存在是因为 list 与单字段的 ai 行为不同(整体填 N 条 vs 润色一条文案)。
  listAiAllowed?: boolean
  listAiBusy?: boolean
  listAiCount?: number
  linkOptions?: { value: string; label: string }[]
}>()

const emit = defineEmits<{
  (e: 'change', value: unknown): void
  (e: 'toggle-binding', key: string): void
  (e: 'ai-write', key: string): void
  (e: 'ai-fill-list', key: string): void
  (e: 'pick-image'): void
  (e: 'pick-image-list', payload: { fieldKey: string; idx: number; subKey: string }): void
}>()

const strVal = computed(() => (props.value == null ? '' : String(props.value)))
const numVal = computed(() => (typeof props.value === 'number' ? props.value : Number(props.value) || 0))
const listVal = computed<Record<string, unknown>[]>({
  get() { return Array.isArray(props.value) ? (props.value as Record<string, unknown>[]) : [] },
  set(v) { emit('change', v) },
})

const linkOptions = computed(() => props.linkOptions || [])

function filterLink(input: string, opt: { value?: string; label?: string }) {
  const kw = input.toLowerCase()
  return (opt.value || '').toLowerCase().includes(kw) || (opt.label || '').toLowerCase().includes(kw)
}

function onAIWrite() { emit('ai-write', props.field.key) }
function onAIFillList() { emit('ai-fill-list', props.field.key) }

function addItem() {
  const init: Record<string, unknown> = {}
  for (const sub of props.field.item_fields || []) {
    init[sub.key] = sub.default ?? (sub.type === 'list' ? [] : '')
  }
  listVal.value = [...listVal.value, init]
}
function removeItem(i: number) {
  const arr = [...listVal.value]
  arr.splice(i, 1)
  listVal.value = arr
}
function moveItem(i: number, delta: number) {
  const j = i + delta
  if (j < 0 || j >= listVal.value.length) return
  const arr = [...listVal.value]
  ;[arr[i], arr[j]] = [arr[j], arr[i]]
  listVal.value = arr
}
function updateItemField(idx: number, key: string, v: unknown) {
  const arr = [...listVal.value]
  arr[idx] = { ...arr[idx], [key]: v }
  listVal.value = arr
}
</script>

<style scoped>
.bp { margin-bottom: 14px; }
.bp__label { display: flex; align-items: center; margin-bottom: 4px; font-size: 12.5px; color: var(--g-text-2); }
.bp__name { font-weight: 500; }
.bp__req { color: #ef4444; margin-left: 2px; }
.bp__help { font-size: 11px; color: var(--g-text-4); margin-top: 4px; line-height: 1.5; }
.bp__img-preview { margin-top: 6px; }
.bp__img-preview img { max-width: 100%; max-height: 80px; border-radius: 6px; }

.bp-list { background: var(--g-bg-subtle); border: 1px solid var(--g-border-light); border-radius: 8px; padding: 10px; margin-bottom: 10px; }
.bp-list__head { display: flex; justify-content: space-between; font-size: 12px; color: var(--g-text-3); margin-bottom: 8px; }
.bp-list__title { font-weight: 600; }
.bp-list__count { font-family: ui-monospace, monospace; }
.bp-list__ai { margin-left: auto; padding: 0 6px; }
.bp-list__item { background: var(--g-bg-card); border: 1px solid var(--g-border-light); border-radius: 6px; padding: 10px; margin-bottom: 6px; }
.bp-list__item-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 6px; font-size: 11px; color: var(--g-text-4); }
.bp--list { margin-bottom: 18px; }
</style>
