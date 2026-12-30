<!--
  MultiSelectWithAll · 带"全选/反选/清空"的多选下拉。

  封装意图:
    - ant-design-vue 的 a-select(mode='multiple') 缺省没有"全选"按钮,
      列表 > 10 项时挨个点鼠标累人;
    - 业务里关键词矩阵、提示词模板等多选场景频繁要"全选",所以做成共用组件;
    - 透传所有 a-select 原属性(:placeholder / :loading / :filter-option ...),
      调用方使用方式与 a-select 一致,只是组件名换一下。

  用法:
    <MultiSelectWithAll
      v-model:value="form.prompt_template_ids"
      :options="promptOpts"
      placeholder="..."
      :loading="dictLoading"
    />
-->
<template>
  <a-select
    v-bind="$attrs"
    :value="safeValue"
    mode="multiple"
    :options="options"
    show-search
    :filter-option="filterOption"
    @update:value="onUpdate"
  >
    <template #dropdownRender="{ menuNode }">
      <div class="msa-toolbar">
        <a-space :size="6">
          <a-button size="small" type="link" @mousedown.prevent @click="selectAll">
            全选({{ enabledCount }})
          </a-button>
          <a-button size="small" type="link" @mousedown.prevent @click="invert">反选</a-button>
          <a-button size="small" type="link" danger @mousedown.prevent @click="clearAll">
            清空
          </a-button>
        </a-space>
        <span v-if="safeValue.length" class="msa-toolbar__count">已选 {{ safeValue.length }}</span>
      </div>
      <a-divider class="msa-divider" />
      <component :is="menuNode" />
    </template>
  </a-select>
</template>

<script setup lang="ts">
import { computed } from 'vue'

type OptionValue = number | string

interface OptionItem {
  value: OptionValue
  label: string
  disabled?: boolean
}

const props = defineProps<{
  // 允许 undefined,便于绑定到 reactive 上的 Partial 字段(自动任务模板字段是 optional)
  value: OptionValue[] | undefined
  options: OptionItem[]
}>()
const emit = defineEmits<{ (e: 'update:value', v: OptionValue[]): void }>()

defineOptions({ inheritAttrs: false })

const safeValue = computed<OptionValue[]>(() => props.value || [])
const enabledCount = computed(() => props.options.filter((o) => !o.disabled).length)

function onUpdate(v: OptionValue[]) {
  emit('update:value', v)
}

function selectAll() {
  emit(
    'update:value',
    props.options.filter((o) => !o.disabled).map((o) => o.value),
  )
}

function clearAll() {
  emit('update:value', [])
}

function invert() {
  const cur = new Set(safeValue.value)
  const next: OptionValue[] = []
  for (const o of props.options) {
    if (o.disabled) {
      // disabled 项保持原状,避免全选误中
      if (cur.has(o.value)) next.push(o.value)
      continue
    }
    if (!cur.has(o.value)) next.push(o.value)
  }
  emit('update:value', next)
}

function filterOption(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}
</script>

<style scoped>
.msa-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 12px 2px;
}
.msa-toolbar__count {
  font-size: 12px;
  color: var(--g-text-4);
}
.msa-divider {
  margin: 4px 0;
}
</style>
