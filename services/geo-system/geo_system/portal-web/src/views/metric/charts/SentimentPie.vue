<!--
  SentimentPie 品牌情感分布(纯 SVG donut)。

  设计要点:
    - 用 stroke-dasharray 画 donut 弧线,而不是 path + L → arc + Z 拼凑(性能更好,渲染更精准)
    - 颜色用 token (g-success / g-text-4 / g-danger),不再硬编码
    - 中心数字字号自适应:位数 ≤ 2 → 32px;3 位 → 26px;4+ → 22px;避免溢出
    - 图例:每行 [色块 · 标签 · 数字 · 百分比],等宽排列,数字 tabular-nums
    - 整体 viewBox 200x200,SVG width 160px,留出边距给图例
-->
<template>
  <div class="pie-wrap" v-if="total > 0">
    <div class="pie-visual">
      <svg viewBox="0 0 200 200" class="pie-svg">
        <!-- 背景环(浅灰) -->
        <circle
          cx="100"
          cy="100"
          r="70"
          fill="none"
          stroke="var(--g-border-light)"
          stroke-width="16"
        />
        <!-- 数据弧:每段独立 circle,dashoffset 控制起始角度,dasharray 通过 CSS var 动画化。
             dasharray 起始 0 → 目标 length,各段依次"画上去" — 看着像 AI 在实时计算 -->
        <circle
          v-for="(seg, idx) in segments"
          :key="seg.label"
          class="pie-seg"
          cx="100"
          cy="100"
          r="70"
          fill="none"
          :stroke="seg.color"
          stroke-width="16"
          stroke-linecap="butt"
          :stroke-dashoffset="-seg.offset"
          transform="rotate(-90 100 100)"
          :style="{
            '--seg-len': seg.length,
            '--seg-circ': circumference,
            '--seg-delay': `${idx * 200 + 250}ms`,
          }"
        />
        <!-- 中心数字(字号自适应) -->
        <text x="100" y="93" text-anchor="middle" class="pie-center-label">总询问</text>
        <text
          x="100"
          y="118"
          text-anchor="middle"
          class="pie-center-value"
          :style="{ fontSize: centerFontSize + 'px' }"
        >{{ total }}</text>
      </svg>
    </div>
    <div class="pie-legend">
      <div v-for="seg in segments" :key="seg.label" class="legend-row">
        <span class="legend-dot" :style="{ background: seg.color }" />
        <span class="legend-label">{{ seg.label }}</span>
        <span class="legend-value tabular-nums">{{ seg.value }}</span>
        <span class="legend-pct tabular-nums">{{ Math.round((seg.value / total) * 100) }}%</span>
      </div>
    </div>
  </div>
  <a-empty v-else description="暂无情感数据" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { BrandSentiment } from '@/api/metric'

const props = defineProps<{ data: BrandSentiment | undefined }>()

const total = computed(() => {
  if (!props.data) return 0
  return (props.data.positive || 0) + (props.data.neutral || 0) + (props.data.negative || 0)
})

const circumference = 2 * Math.PI * 70 // ≈ 439.82

interface Seg {
  label: string
  value: number
  color: string
  length: number
  offset: number
}

const segments = computed<Seg[]>(() => {
  if (!props.data || total.value === 0) return []
  const items = [
    { label: '正面', value: props.data.positive || 0, color: 'var(--g-success)' },
    { label: '中性', value: props.data.neutral || 0, color: 'var(--g-text-4)' },
    { label: '负面', value: props.data.negative || 0, color: 'var(--g-danger)' },
  ]
  let acc = 0
  return items.map((it) => {
    const length = (it.value / total.value) * circumference
    const seg = { ...it, length, offset: acc }
    acc += length
    return seg
  })
})

// 中心数字字号:位数越多越小,避免溢出 r=70 圆心
const centerFontSize = computed(() => {
  const digits = String(total.value).length
  if (digits <= 2) return 32
  if (digits === 3) return 26
  return 22
})
</script>

<style scoped>
.pie-wrap {
  display: grid;
  grid-template-columns: 180px 1fr;
  gap: var(--g-space-5);
  align-items: center;
}
.pie-visual {
  position: relative;
  width: 180px;
  height: 180px;
}
.pie-svg {
  width: 180px;
  height: 180px;
  display: block;
}
.pie-center-label {
  fill: var(--g-text-4);
  font-size: 11px;
  font-weight: var(--g-fw-medium);
  letter-spacing: 0;
}
.pie-center-value {
  fill: var(--g-text-1);
  font-weight: var(--g-fw-bold);
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
}

.pie-legend {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.legend-row {
  display: grid;
  grid-template-columns: 10px 1fr auto auto;
  align-items: center;
  gap: var(--g-space-3);
  font-size: var(--g-fs-sm);
}
.legend-dot {
  width: 10px;
  height: 10px;
  border-radius: 2px;
}
.legend-label {
  color: var(--g-text-2);
  font-weight: var(--g-fw-medium);
}
.legend-value {
  color: var(--g-text-1);
  font-weight: var(--g-fw-semibold);
}
.legend-pct {
  color: var(--g-text-4);
  font-size: var(--g-fs-xs);
  min-width: 38px;
  text-align: right;
}

/* ── 入场动画:每段弧 dasharray 从 0 → target,依次 200ms 错开 ─────── */
.pie-seg {
  stroke-dasharray: 0 calc(var(--seg-circ, 440) * 1px);
  animation: pie-seg-draw 0.7s cubic-bezier(0.4, 0, 0.2, 1) forwards;
  animation-delay: var(--seg-delay, 250ms);
}
@keyframes pie-seg-draw {
  to {
    stroke-dasharray: calc(var(--seg-len, 0) * 1px) calc(var(--seg-circ, 440) * 1px);
  }
}
/* 中心数字淡入 */
.pie-center-label,
.pie-center-value {
  opacity: 0;
  animation: pie-center-in 0.5s ease-out 0.6s forwards;
}
@keyframes pie-center-in {
  from { opacity: 0; transform: translateY(2px); }
  to   { opacity: 1; transform: translateY(0); }
}
@media (prefers-reduced-motion: reduce) {
  .pie-seg,
  .pie-center-label,
  .pie-center-value {
    animation: none;
    opacity: 1;
    stroke-dasharray: calc(var(--seg-len, 0) * 1px) calc(var(--seg-circ, 440) * 1px);
  }
}
@media (max-width: 600px) {
  .pie-wrap {
    grid-template-columns: 1fr;
    justify-items: center;
  }
}
</style>
