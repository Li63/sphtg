<!--
  AttributeCloud 品牌属性词云(纯 CSS)。

  AI 答复里用来描述本品牌的关键词 → 词频。字号随词频连续缩放,色彩分三档(频次越高越主色),
  按频次降序铺排。口径同租户级 AI 数据看板的品牌属性词。
-->
<template>
  <div v-if="rows.length > 0" class="ac">
    <span
      v-for="(a, i) in rows"
      :key="a.word"
      class="ac-tag"
      :class="`ac-tag--${tier(a.weight)}`"
      :style="{ fontSize: fontSize(a.weight), animationDelay: `${i * 35}ms` }"
      :title="`出现 ${a.weight} 次`"
    >
      {{ a.word }}
    </span>
  </div>
  <a-empty v-else description="暂无品牌属性词" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { AttributeStat } from '@/api/metric'

const props = defineProps<{ data?: AttributeStat[] | null }>()

const rows = computed(() =>
  (props.data ?? []).slice().sort((a, b) => b.weight - a.weight),
)
const minW = computed(() => Math.min(...rows.value.map((a) => a.weight), 1))
const maxW = computed(() => Math.max(...rows.value.map((a) => a.weight), 1))

function ratio(weight: number) {
  const lo = minW.value
  const hi = maxW.value
  if (hi <= lo) return 1
  return (weight - lo) / (hi - lo)
}
function fontSize(weight: number) {
  return `${(13 + ratio(weight) * 13).toFixed(1)}px` // 13–26px
}
function tier(weight: number): 'strong' | 'mid' | 'soft' {
  const r = ratio(weight)
  if (r >= 0.66) return 'strong'
  if (r >= 0.33) return 'mid'
  return 'soft'
}
</script>

<style scoped>
.ac {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--g-space-2) var(--g-space-3);
}
.ac-tag {
  display: inline-flex;
  align-items: center;
  line-height: 1.1;
  padding: 4px 10px;
  border-radius: var(--g-radius-pill);
  font-weight: var(--g-fw-medium);
  white-space: nowrap;
  animation: acTagIn 0.36s ease both;
}
.ac-tag--strong {
  color: #fff;
  background: var(--g-primary);
  font-weight: var(--g-fw-semibold);
}
.ac-tag--mid {
  color: var(--g-primary);
  background: var(--g-primary-bg-2);
}
.ac-tag--soft {
  color: var(--g-text-2);
  background: var(--g-fill-2, var(--g-border-light));
}
@keyframes acTagIn {
  from {
    opacity: 0;
    transform: scale(0.9);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .ac-tag {
    animation: none;
  }
}
</style>
