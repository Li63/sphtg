<!--
  VisibilityBar 平台可见度横向柱状(纯 CSS)。

  设计要点:
    - 柱体 6px 高(原 24px 偏粗),用主色实色填充(去掉紫色渐变)
    - 数据 N/M 标签放柱体右侧,不再压在柱体上(原"label 居中"在窄柱时被裁)
    - all 平台用主色 dot + "总览" pill 标签做精致区分
    - 各列宽度固定,数字 tabular-nums 对齐
    - 字号节奏:平台名 13px / 命中数 13px bold / 百分比 12px 弱
-->
<template>
  <div class="vis-list">
    <div v-for="row in sortedData" :key="row.platform" class="vis-row">
      <div class="vis-name">
        <template v-if="row.platform === 'all'">
          <span class="vis-dot vis-dot--all" />所有平台<span class="vis-flag">总览</span>
        </template>
        <PlatformChip v-else :code="row.platform" />
      </div>
      <div class="vis-bar">
        <div
          class="vis-bar__fill"
          :class="{ 'vis-bar__fill--all': row.platform === 'all' }"
          :style="{ width: `${Math.round(row.rate * 100)}%` }"
        />
      </div>
      <div class="vis-count tabular-nums">
        <span class="vis-count__hit">{{ row.brand_hits }}</span>
        <span class="vis-count__sep">/</span>
        <span class="vis-count__total">{{ row.total_queries }}</span>
      </div>
      <div class="vis-rate tabular-nums">{{ Math.round(row.rate * 100) }}%</div>
    </div>
    <a-empty v-if="data.length === 0" description="暂无数据" />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { VisibilityBucket } from '@/api/metric'
import PlatformChip from '@/components/PlatformChip.vue'

const props = defineProps<{ data: VisibilityBucket[] }>()
const sortedData = computed(() => {
  // all 永远在最前,其余按 rate desc
  const all = props.data.filter((d) => d.platform === 'all')
  const rest = props.data
    .filter((d) => d.platform !== 'all')
    .slice()
    .sort((a, b) => b.rate - a.rate)
  return [...all, ...rest]
})
</script>

<style scoped>
.vis-list {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.vis-row {
  display: grid;
  grid-template-columns: 130px 1fr 88px 52px;
  align-items: center;
  gap: var(--g-space-3);
}
.vis-name {
  font-weight: var(--g-fw-medium);
  color: var(--g-text-2);
  font-size: var(--g-fs-sm);
  display: flex;
  align-items: center;
  gap: 8px;
}
.vis-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--g-text-4);
}
.vis-dot--all {
  background: var(--g-primary);
  box-shadow: 0 0 0 3px var(--g-primary-bg-2);
}
.vis-flag {
  font-size: 10px;
  color: var(--g-primary);
  background: var(--g-primary-bg-2);
  padding: 1px 6px;
  border-radius: var(--g-radius-pill);
  font-weight: var(--g-fw-medium);
  letter-spacing: 0;
}

.vis-bar {
  position: relative;
  background: var(--g-border-light);
  border-radius: var(--g-radius-pill);
  height: 6px;
  overflow: hidden;
}
.vis-bar__fill {
  height: 100%;
  background: var(--g-text-5);  /* 非主行:中性灰 */
  border-radius: var(--g-radius-pill);
  transition: width 0.5s cubic-bezier(0.4, 0, 0.2, 1);
}
.vis-bar__fill--all {
  /* 总览行:主色实色,作为视觉锚点 */
  background: var(--g-primary);
}
.vis-row:not(:first-child) .vis-bar__fill {
  /* 非 all 行也用主色,但稍浅 — 把"总览"和"具体平台"在视觉密度上拉开 */
  background: var(--g-primary-hover);
  opacity: 0.7;
}

.vis-count {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
  font-size: var(--g-fs-sm);
  justify-content: flex-end;
}
.vis-count__hit {
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
}
.vis-count__sep {
  color: var(--g-text-5);
  margin: 0 1px;
}
.vis-count__total {
  color: var(--g-text-3);
}
.vis-rate {
  font-weight: var(--g-fw-semibold);
  color: var(--g-primary);
  text-align: right;
  font-size: var(--g-fs-sm);
}
@media (max-width: 600px) {
  .vis-row {
    grid-template-columns: 90px 1fr 70px 44px;
  }
}
</style>
