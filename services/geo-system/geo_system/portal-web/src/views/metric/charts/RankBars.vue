<!--
  RankBars 竞争名次分布(纯 CSS)。

  本品牌在"列举多品牌"的答复里排第几(Top1..Top5),Top1 占比作为锚点高亮在左上。
  口径:分母 = 被提及的答复数(mentioned),与租户级 AI 数据看板一致。
  条宽按各名次计数 / 最大计数归一;Top1 行用主色实色作视觉锚点,其余主色淡化。
-->
<template>
  <div v-if="data && data.mentioned > 0" class="rk">
    <div class="rk-hero">
      <div class="rk-hero__val tabular-nums">
        {{ top1Pct }}<span class="rk-hero__pct">%</span>
      </div>
      <div class="rk-hero__cap">Top1 占比 · 被 AI 列为首选的比例</div>
    </div>
    <div class="rk-list">
      <div
        v-for="(b, i) in buckets"
        :key="b.label"
        class="rk-row"
        :class="{ 'rk-row--top1': i === 0 }"
        :style="{ animationDelay: `${i * 55}ms` }"
      >
        <div class="rk-label">{{ b.label }}</div>
        <div class="rk-bar">
          <div class="rk-bar__fill" :style="{ width: barW(b.count) }" />
        </div>
        <div class="rk-count tabular-nums">{{ b.count }}</div>
      </div>
      <div
        v-if="data.beyond5 > 0"
        class="rk-row rk-row--rest"
        :style="{ animationDelay: `${buckets.length * 55}ms` }"
      >
        <div class="rk-label">5 名外</div>
        <div class="rk-bar"><div class="rk-bar__fill" :style="{ width: barW(data.beyond5) }" /></div>
        <div class="rk-count tabular-nums">{{ data.beyond5 }}</div>
      </div>
    </div>
  </div>
  <a-empty v-else description="暂无名次数据" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { RankDist } from '@/api/metric'

const props = defineProps<{ data?: RankDist | null }>()

const buckets = computed(() => props.data?.buckets ?? [])
const top1Pct = computed(() => Math.round((props.data?.top1_rate ?? 0) * 100))
const maxCount = computed(() => {
  const counts = buckets.value.map((b) => b.count)
  counts.push(props.data?.beyond5 ?? 0)
  return Math.max(1, ...counts)
})
function barW(c: number) {
  return `${Math.round((c / maxCount.value) * 100)}%`
}
</script>

<style scoped>
.rk {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-4);
}
.rk-hero {
  display: flex;
  align-items: baseline;
  gap: var(--g-space-3);
}
.rk-hero__val {
  font-size: 30px;
  line-height: 1;
  font-weight: var(--g-fw-semibold);
  color: var(--g-primary);
}
.rk-hero__pct {
  font-size: 16px;
  margin-left: 1px;
}
.rk-hero__cap {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.rk-list {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.rk-row {
  display: grid;
  grid-template-columns: 56px 1fr 40px;
  align-items: center;
  gap: var(--g-space-3);
  animation: rkRowIn 0.4s ease both;
}
.rk-label {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-medium);
  color: var(--g-text-2);
}
.rk-row--top1 .rk-label {
  color: var(--g-primary);
}
.rk-bar {
  position: relative;
  background: var(--g-border-light);
  border-radius: var(--g-radius-pill);
  height: 6px;
  overflow: hidden;
}
.rk-bar__fill {
  height: 100%;
  background: var(--g-primary-hover);
  opacity: 0.7;
  border-radius: var(--g-radius-pill);
  transition: width 0.5s cubic-bezier(0.4, 0, 0.2, 1);
}
.rk-row--top1 .rk-bar__fill {
  background: var(--g-primary);
  opacity: 1;
}
.rk-row--rest .rk-bar__fill {
  background: var(--g-text-5);
  opacity: 0.6;
}
.rk-count {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  text-align: right;
}
@keyframes rkRowIn {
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
  .rk-row {
    animation: none;
  }
}
</style>
