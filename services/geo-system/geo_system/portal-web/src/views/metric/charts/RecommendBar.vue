<!--
  RecommendBar 推荐强度分布(纯 CSS 分段条)。

  本品牌被 AI 提及的答复里,推荐力度的占比:强推 / 弱推 / 仅提及 / 负面。
  一条分段条按占比铺满 + 图例(色点 + 标签 + 计数 + 百分比)。口径同租户级 AI 数据看板。
-->
<template>
  <div v-if="data && data.total > 0" class="rc">
    <div class="rc-bar">
      <div
        v-for="seg in segments"
        v-show="seg.count > 0"
        :key="seg.key"
        class="rc-seg"
        :class="`rc-seg--${seg.key}`"
        :style="{ width: `${(seg.count / data.total) * 100}%` }"
        :title="`${seg.label}:${seg.count} / ${data.total}`"
      />
    </div>
    <div class="rc-legend">
      <div v-for="seg in segments" :key="seg.key" class="rc-item">
        <i class="rc-dot" :class="`rc-dot--${seg.key}`" />
        <span class="rc-item__label">{{ seg.label }}</span>
        <span class="rc-item__num tabular-nums">{{ seg.count }}</span>
        <span class="rc-item__pct tabular-nums">{{ pct(seg.count) }}%</span>
      </div>
    </div>
    <div class="rc-cap">共 {{ data.total }} 条提及本品牌的答复</div>
  </div>
  <a-empty v-else description="暂无推荐强度数据" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { RecommendationDist } from '@/api/metric'

const props = defineProps<{ data?: RecommendationDist | null }>()

const segments = computed(() => [
  { key: 'strong', label: '强烈推荐', count: props.data?.strong ?? 0 },
  { key: 'weak', label: '一般推荐', count: props.data?.weak ?? 0 },
  { key: 'none', label: '仅提及', count: props.data?.none ?? 0 },
  { key: 'negative', label: '负面', count: props.data?.negative ?? 0 },
])
function pct(c: number) {
  const t = props.data?.total ?? 0
  return t > 0 ? Math.round((c / t) * 100) : 0
}
</script>

<style scoped>
.rc {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-4);
}
.rc-bar {
  display: flex;
  height: 14px;
  border-radius: var(--g-radius-pill);
  overflow: hidden;
  background: var(--g-border-light);
}
.rc-seg {
  height: 100%;
  transition: width 0.5s cubic-bezier(0.4, 0, 0.2, 1);
}
.rc-seg--strong { background: #10b981; }
.rc-seg--weak { background: #f59e0b; }
.rc-seg--none { background: #94a3b8; }
.rc-seg--negative { background: #ef4444; }
.rc-legend {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--g-space-2) var(--g-space-4);
}
.rc-item {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--g-fs-sm);
}
.rc-dot {
  width: 10px;
  height: 10px;
  border-radius: 3px;
  flex: none;
}
.rc-dot--strong { background: #10b981; }
.rc-dot--weak { background: #f59e0b; }
.rc-dot--none { background: #94a3b8; }
.rc-dot--negative { background: #ef4444; }
.rc-item__label {
  color: var(--g-text-2);
}
.rc-item__num {
  margin-left: auto;
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
}
.rc-item__pct {
  color: var(--g-text-3);
  min-width: 38px;
  text-align: right;
}
.rc-cap {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
</style>
