<!--
  CitationBars 信源溯源(纯 CSS 横向条)。

  AI 答复里被引用的来源(百度百科/知乎/官网…) → 引用次数 + 在全部引用中的占比。
  条宽按占比相对最大值归一(突出排名);右侧显示次数 + 占比%。口径同租户级 AI 数据看板。
-->
<template>
  <div v-if="rows.length > 0" class="ct">
    <div
      v-for="(c, i) in rows"
      :key="c.source"
      class="ct-row"
      :style="{ animationDelay: `${i * 45}ms` }"
    >
      <div class="ct-name" :title="c.source">{{ c.source }}</div>
      <div class="ct-bar">
        <div class="ct-bar__fill" :style="{ width: barW(c.share) }" />
      </div>
      <div class="ct-count tabular-nums">{{ c.count }}</div>
      <div class="ct-share tabular-nums">{{ Math.round(c.share * 100) }}%</div>
    </div>
  </div>
  <a-empty v-else description="暂无信源数据" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { CitationStat } from '@/api/metric'

const props = defineProps<{ data?: CitationStat[] | null }>()

const rows = computed(() => props.data ?? [])
const maxShare = computed(() => Math.max(0.0001, ...rows.value.map((c) => c.share)))
function barW(share: number) {
  return `${Math.round((share / maxShare.value) * 100)}%`
}
</script>

<style scoped>
.ct {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.ct-row {
  display: grid;
  grid-template-columns: 130px 1fr 44px 44px;
  align-items: center;
  gap: var(--g-space-3);
  animation: ctRowIn 0.4s ease both;
}
.ct-name {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-medium);
  color: var(--g-text-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.ct-bar {
  position: relative;
  background: var(--g-border-light);
  border-radius: var(--g-radius-pill);
  height: 6px;
  overflow: hidden;
}
.ct-bar__fill {
  height: 100%;
  background: var(--g-primary);
  opacity: 0.78;
  border-radius: var(--g-radius-pill);
  transition: width 0.5s cubic-bezier(0.4, 0, 0.2, 1);
}
.ct-row:first-child .ct-bar__fill {
  opacity: 1;
}
.ct-count {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  text-align: right;
}
.ct-share {
  font-size: var(--g-fs-sm);
  color: var(--g-primary);
  font-weight: var(--g-fw-medium);
  text-align: right;
}
@keyframes ctRowIn {
  from {
    opacity: 0;
    transform: translateY(4px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .ct-row {
    animation: none;
  }
}
@media (max-width: 600px) {
  .ct-row {
    grid-template-columns: 92px 1fr 40px 40px;
  }
}
</style>
