<!--
  RadarChart 维度评分雷达图(纯 SVG)。

  设计要点:
    - viewBox 扩到 460x380,让 4 字中文标签("价格区间")在外圈不会被裁
    - 标签分两行:维度名(slate-700, 13px)在上, 分数(主蓝, 14px bold)在下,避免重叠
    - 同心多边形和轴线用 #f1f5f9(border-light)极淡灰,不抢注意力
    - 数据多边形用主色 + 8% 填充透明度,顶点用 6px 主色圆 + 白色外环(精致细节)
    - 颜色全部走 token,不再硬编码 #7c3aed
-->
<template>
  <div class="radar" v-if="(data?.length ?? 0) > 0">
    <svg :viewBox="`0 0 ${vw} ${vh}`" class="radar-svg" preserveAspectRatio="xMidYMid meet">
      <!-- 背景同心多边形(5 层) -->
      <polygon
        v-for="(_, i) in 5"
        :key="`r${i}`"
        :points="ringPoints(i + 1)"
        fill="none"
        :stroke="i === 4 ? 'var(--g-border)' : 'var(--g-border-light)'"
        stroke-width="1"
      />
      <!-- 轴线 -->
      <line
        v-for="(_, i) in data"
        :key="`a${i}`"
        :x1="cx"
        :y1="cy"
        :x2="axisEndX(i)"
        :y2="axisEndY(i)"
        stroke="var(--g-border-light)"
        stroke-width="1"
      />
      <!-- 数据多边形:挂载时 dasharray=0 完全藏,描边沿轮廓"画出来",画完后填充淡入。
           智能感:像 AI 实时勾勒数据轮廓,而不是死板的静态图 -->
      <polygon
        class="radar-data"
        :points="dataPoints"
        fill="rgba(30, 64, 175, 0.10)"
        stroke="var(--g-primary)"
        stroke-width="1.5"
        stroke-linejoin="round"
        :stroke-dasharray="perimeter"
        :stroke-dashoffset="perimeter"
      />
      <!-- 顶点:白圆环 + 主色实心 + subtle 脉冲 -->
      <g v-for="(pt, i) in dataXY" :key="`p${i}`" class="radar-vertex" :style="{ '--vertex-delay': `${i * 60 + 600}ms` }">
        <!-- 呼吸光晕:绝对克制的 4-6s 慢脉冲,体现"在监测中" -->
        <circle class="radar-vertex__pulse" :cx="pt.x" :cy="pt.y" r="5" fill="var(--g-primary)" />
        <circle :cx="pt.x" :cy="pt.y" r="5" fill="#fff" stroke="var(--g-primary)" stroke-width="1.5" />
        <circle :cx="pt.x" :cy="pt.y" r="2" fill="var(--g-primary)" />
      </g>
      <!-- 标签:维度名在上,分数在下,均居中 -->
      <g v-for="(d, i) in data" :key="`l${i}`">
        <text
          :x="labelX(i)"
          :y="labelY(i) - 7"
          text-anchor="middle"
          dominant-baseline="middle"
          class="radar-dim"
        >{{ d.dimension }}</text>
        <text
          :x="labelX(i)"
          :y="labelY(i) + 9"
          text-anchor="middle"
          dominant-baseline="middle"
          class="radar-score"
        >{{ (d.count ?? 1) > 0 ? d.score : '—' }}</text>
      </g>
    </svg>
  </div>
  <a-empty v-else description="暂无维度数据" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { DimensionScore } from '@/api/metric'

const props = defineProps<{ data: DimensionScore[] }>()

// viewBox 比正方形稍宽 — 中文 4-5 字标签需要左右更多 padding
const vw = 460
const vh = 380
const cx = vw / 2
const cy = vh / 2
const radius = 118       // 多边形半径
const labelGap = 30      // 标签距外圈的距离

function angleOf(i: number) {
  // -90°(顶点朝上)起,顺时针
  return -Math.PI / 2 + (Math.PI * 2 * i) / props.data.length
}
function ringPoints(level: number) {
  const r = (radius * level) / 5
  return props.data
    .map((_, i) => {
      const a = angleOf(i)
      return `${cx + Math.cos(a) * r},${cy + Math.sin(a) * r}`
    })
    .join(' ')
}
function axisEndX(i: number) {
  return cx + Math.cos(angleOf(i)) * radius
}
function axisEndY(i: number) {
  return cy + Math.sin(angleOf(i)) * radius
}
const dataXY = computed(() =>
  props.data.map((d, i) => {
    const r = (radius * Math.min(100, Math.max(0, d.score))) / 100
    const a = angleOf(i)
    return { x: cx + Math.cos(a) * r, y: cy + Math.sin(a) * r }
  }),
)
const dataPoints = computed(() => dataXY.value.map((p) => `${p.x},${p.y}`).join(' '))

// 多边形周长 — 用于 stroke-dasharray 动画描边入场
const perimeter = computed(() => {
  const pts = dataXY.value
  if (pts.length < 2) return 0
  let sum = 0
  for (let i = 0; i < pts.length; i++) {
    const a = pts[i]
    const b = pts[(i + 1) % pts.length]
    sum += Math.hypot(a.x - b.x, a.y - b.y)
  }
  return sum
})

function labelX(i: number) {
  return cx + Math.cos(angleOf(i)) * (radius + labelGap)
}
function labelY(i: number) {
  return cy + Math.sin(angleOf(i)) * (radius + labelGap)
}
</script>

<style scoped>
.radar {
  display: flex;
  justify-content: center;
  align-items: center;
  padding: var(--g-space-2) 0;
}
.radar-svg {
  width: 100%;
  max-width: 460px;
  height: auto;
}
/* 维度名:中性色 + 中等字重,克制不抢眼 */
.radar-dim {
  fill: var(--g-text-2);
  font-size: 12px;
  font-weight: var(--g-fw-medium);
  letter-spacing: 0;
}
/* 分数:主色 + bold + tabular-nums,作为关键数据高亮 */
.radar-score {
  fill: var(--g-primary);
  font-size: 14px;
  font-weight: var(--g-fw-bold);
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.01em;
}

/* ── 入场动画 ────────────────────────────────────
   数据多边形:挂载后 dasharray 从 perimeter → 0 描出轮廓(1.2s);
   同时 fill-opacity 从 0 → 1 淡入填充。给"AI 实时勾勒"的智能感 */
.radar-data {
  animation: radar-draw 1.2s cubic-bezier(0.4, 0, 0.2, 1) forwards,
             radar-fill 0.6s ease-out 0.9s forwards;
  fill-opacity: 0;
}
@keyframes radar-draw {
  to { stroke-dashoffset: 0; }
}
@keyframes radar-fill {
  to { fill-opacity: 1; }
}

/* 顶点:延迟出现 + 缩放入场,延迟跟随 i 递增让顶点"逐个就位" */
.radar-vertex {
  opacity: 0;
  transform-origin: center;
  animation: radar-vertex-in 0.4s cubic-bezier(0.34, 1.56, 0.64, 1) forwards;
  animation-delay: var(--vertex-delay, 600ms);
}
@keyframes radar-vertex-in {
  from { opacity: 0; transform: scale(0); }
  to   { opacity: 1; transform: scale(1); }
}

/* 顶点呼吸光晕:absolute 克制的 3s 慢脉冲,让数据"在监测中" */
.radar-vertex__pulse {
  transform-origin: center;
  transform-box: fill-box;
  animation: radar-pulse 3.2s ease-in-out infinite;
  animation-delay: calc(var(--vertex-delay, 600ms) + 800ms);
  opacity: 0;
}
@keyframes radar-pulse {
  0%   { transform: scale(1);   opacity: 0.5; }
  70%  { transform: scale(2.4); opacity: 0;   }
  100% { transform: scale(2.4); opacity: 0;   }
}

/* prefer-reduced-motion:用户系统层关动效就直接跳过 */
@media (prefers-reduced-motion: reduce) {
  .radar-data,
  .radar-vertex,
  .radar-vertex__pulse {
    animation: none;
    opacity: 1;
    fill-opacity: 1;
    stroke-dashoffset: 0;
  }
}
</style>
