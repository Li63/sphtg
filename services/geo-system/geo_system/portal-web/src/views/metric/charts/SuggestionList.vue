<!--
  SuggestionList 改进建议列表(按优先级排序)。
-->
<template>
  <div v-if="sorted.length > 0" class="sug-list">
    <div v-for="(s, i) in sorted" :key="i" class="sug-row" :class="`sug-row--${s.priority}`">
      <div class="sug-tag">
        <a-tag :color="prioColor(s.priority)">{{ prioLabel(s.priority) }}</a-tag>
      </div>
      <div class="sug-content">
        <div class="sug-title">{{ s.title }}</div>
        <div class="sug-detail">{{ s.detail }}</div>
      </div>
    </div>
  </div>
  <a-empty v-else description="暂无改进建议" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { Suggestion } from '@/api/metric'

const props = defineProps<{ data: Suggestion[] }>()

const ORDER: Record<string, number> = { high: 0, medium: 1, low: 2 }
const sorted = computed(() =>
  props.data.slice().sort((a, b) => (ORDER[a.priority] ?? 9) - (ORDER[b.priority] ?? 9)),
)

function prioColor(p: string) {
  return ({ high: 'red', medium: 'gold', low: 'default' } as Record<string, string>)[p] || 'default'
}
function prioLabel(p: string) {
  return ({ high: '高优先级', medium: '中优先级', low: '可选' } as Record<string, string>)[p] || p
}
</script>

<style scoped>
.sug-list {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.sug-row {
  display: grid;
  grid-template-columns: 100px 1fr;
  gap: var(--g-space-3);
  padding: var(--g-space-3);
  border-radius: var(--g-radius-md);
  background: #fafafa;
}
.sug-row--high {
  background: #fef2f2;
}
.sug-row--medium {
  background: #fffbeb;
}
.sug-content {
  min-width: 0;
}
.sug-title {
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  margin-bottom: 4px;
}
.sug-detail {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
  line-height: var(--g-line-relaxed);
}
</style>
