<template>
  <div v-if="modelValue.length" class="batch-bar" :class="{ 'batch-bar--danger': danger }">
    <span class="batch-bar__count">已选 {{ modelValue.length }} 条</span>
    <a-popconfirm
      :title="confirmTitle"
      :disabled="disabled || loading"
      ok-text="确认删除"
      cancel-text="取消"
      @confirm="$emit('confirm')"
    >
      <a-button danger :loading="loading" :disabled="disabled">
        <template #icon><DeleteOutlined /></template>
        {{ buttonText }}
      </a-button>
    </a-popconfirm>
    <a-button :disabled="disabled || loading" @click="$emit('update:modelValue', [])">取消选择</a-button>
    <slot />
  </div>
</template>

<script setup lang="ts">
// 列表页批量操作条:统一样式与文案,所有 portal 列表共用。
// modelValue = selectedRowKeys 数组,父组件用 v-model 双向绑定。
import { computed } from 'vue'
import { DeleteOutlined } from '@ant-design/icons-vue'

const props = withDefaults(defineProps<{
  modelValue: number[]
  loading?: boolean
  disabled?: boolean
  danger?: boolean
  /** 自定义确认文案;不传则用"确认删除选中的 N 项?" */
  confirmTip?: string
  /** 自定义按钮文案;默认"批量删除" */
  buttonText?: string
}>(), {
  loading: false,
  disabled: false,
  danger: false,
  buttonText: '批量删除',
})

defineEmits<{
  (e: 'update:modelValue', v: number[]): void
  (e: 'confirm'): void
}>()

const confirmTitle = computed(() => {
  if (props.confirmTip) return props.confirmTip
  return `确认删除选中的 ${props.modelValue.length} 项?该操作不可撤销`
})
</script>

<style scoped>
.batch-bar {
  display: flex; align-items: center; gap: 10px;
  padding: 10px 14px; margin-bottom: 12px;
  background: #fef3c7; border: 1px solid #fde68a; border-radius: 8px;
}
.batch-bar--danger { background: #fee2e2; border-color: #fecaca; }
.batch-bar__count { font-size: 13px; color: #92400e; font-weight: 500; flex: 0 0 auto; }
.batch-bar--danger .batch-bar__count { color: #991b1b; }
</style>
