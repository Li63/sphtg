<!--
  StatCard 数据卡(B 端仪表盘风格)。

  设计:白底为主体,tone 通过"顶部 3px 色条 + 右上 subtle 光晕"做精致标识,
  而不是占据整个卡片背景 — 既保留分类视觉,又避免 6 色花哨。

  影响:与 v4 token (深空商务蓝 + Teal) 主题对齐;hover 时卡片浮起带阴影,
  数字使用 tabular-nums 让多张并列卡片对齐。
-->
<template>
  <div class="g-stat-card" :class="cardClasses">
    <!-- tone glow: 右上角 subtle 径向光晕,只在 tone 非 plain 时显示 -->
    <div v-if="props.tone && props.tone !== 'plain'" class="g-stat-card__glow" />
    <div v-if="$slots.icon || icon" class="g-stat-card__icon">
      <slot name="icon">
        <span v-if="icon">{{ icon }}</span>
      </slot>
    </div>
    <div class="g-stat-card__head">
      <div class="g-stat-card__label">{{ label }}</div>
      <div v-if="sub" class="g-stat-card__sub">{{ sub }}</div>
    </div>
    <div class="g-stat-card__value tabular-nums">
      <!-- slot 优先 — 调用方传自定义内容时跳过 countup。
           value 是数字时启用 useCountUp 让数字平滑滚动入场,给"实时计算"感;
           value 是字符串(如"—")时直接显示,避免被 toNumber 吞掉 -->
      <slot>
        <template v-if="useCount">{{ displayValue }}</template>
        <template v-else>{{ value }}</template>
      </slot>
      <span v-if="suffix" class="g-stat-card__suffix">{{ suffix }}</span>
    </div>
    <div v-if="$slots.delta || delta" class="g-stat-card__delta" :class="deltaToneClass">
      <slot name="delta">
        <span v-if="deltaArrow" class="g-stat-card__arrow">{{ deltaArrow }}</span>
        <span class="tabular-nums">{{ delta }}</span>
      </slot>
    </div>
    <div v-if="caption" class="g-stat-card__caption">{{ caption }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useCountUp } from '@/composables/useCountUp'

const props = withDefaults(
  defineProps<{
    label: string
    /** 数据值(slot 优先) */
    value?: string | number
    suffix?: string
    /** 副标题(label 旁的辅助文字,如 'Facebook') */
    sub?: string
    /** 底部小字描述 */
    caption?: string
    /** 对比文本,例如 '↑ 3.50%' */
    delta?: string
    trend?: 'up' | 'down' | 'flat'
    /** Tone — 仅作为顶部色条 + 右上光晕标识(白底不变),不再大面积填充 */
    tone?: 'violet' | 'pink' | 'sky' | 'amber' | 'mint' | 'rose' | 'plain'
    /** Emoji 或图标字符 */
    icon?: string
    /** 数字滚动入场 — 仅对纯数字 value 生效 */
    animated?: boolean
    /** 数字精度(小数位数);默认 0 = 整数 */
    precision?: number
  }>(),
  { animated: true, precision: 0 },
)

const cardClasses = computed(() => ({
  [`g-stat-card--${props.tone || 'plain'}`]: true,
}))

// 仅在 value 是纯数字或可被转成数字、且 animated 为真时启用 countup。
// 字符串"—"或"N/A"等占位文本直接显示,不进入 countup 链路。
const useCount = computed(() => {
  if (!props.animated) return false
  if (props.value == null) return false
  return typeof props.value === 'number' || /^\d+(\.\d+)?$/.test(String(props.value))
})
const displayValue = useCountUp(() => (useCount.value ? Number(props.value) : 0), {
  duration: 900,
  precision: props.precision,
})
const deltaToneClass = computed(() => {
  if (props.trend === 'up') return 'g-stat-card__delta--up'
  if (props.trend === 'down') return 'g-stat-card__delta--down'
  return ''
})
const deltaArrow = computed(() => {
  if (props.trend === 'up') return '↑'
  if (props.trend === 'down') return '↓'
  return ''
})
</script>

<style scoped>
.g-stat-card {
  background: var(--g-bg-card);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-lg);
  padding: var(--g-space-5) var(--g-space-6);
  display: flex;
  flex-direction: column;
  gap: var(--g-space-2);
  position: relative;
  transition: all var(--g-trans-base);
  overflow: hidden;
  min-height: 124px;
}

.g-stat-card::before {
  /* 顶部 2px tone 色条,subtle 但能识别 */
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 2px;
  background: var(--tone-accent, transparent);
  opacity: 0.85;
}
.g-stat-card:hover {
  border-color: var(--g-border);
  transform: translateY(-2px);
  box-shadow: var(--g-shadow-md);
}
.g-stat-card:hover::before {
  opacity: 1;
}

/* 右上角 subtle 径向光晕 — 让卡片有"光感",不是平面色块 */
.g-stat-card__glow {
  position: absolute;
  top: -30%;
  right: -15%;
  width: 55%;
  height: 90%;
  background: radial-gradient(
    ellipse at center,
    var(--tone-glow, transparent) 0%,
    transparent 65%
  );
  pointer-events: none;
  opacity: 0.6;
  transition: opacity var(--g-trans-base);
}
.g-stat-card:hover .g-stat-card__glow {
  opacity: 0.85;
}

/* Tone 标识 — 仅用于色条 + 光晕,不再大面积填色 */
.g-stat-card--plain {
  --tone-accent: var(--g-border-strong);
}
.g-stat-card--violet {
  --tone-accent: #6366f1;       /* indigo-500 */
  --tone-glow: rgba(99, 102, 241, 0.12);
}
.g-stat-card--pink {
  --tone-accent: #ec4899;       /* pink-500 */
  --tone-glow: rgba(236, 72, 153, 0.12);
}
.g-stat-card--sky {
  --tone-accent: #0ea5e9;       /* sky-500 */
  --tone-glow: rgba(14, 165, 233, 0.14);
}
.g-stat-card--amber {
  --tone-accent: #f59e0b;       /* amber-500 */
  --tone-glow: rgba(245, 158, 11, 0.14);
}
.g-stat-card--mint {
  --tone-accent: var(--g-success);
  --tone-glow: rgba(13, 148, 136, 0.14);
}
.g-stat-card--rose {
  --tone-accent: #f43f5e;       /* rose-500 */
  --tone-glow: rgba(244, 63, 94, 0.12);
}

.g-stat-card__icon {
  position: absolute;
  top: var(--g-space-4);
  right: var(--g-space-5);
  width: 32px;
  height: 32px;
  border-radius: var(--g-radius-md);
  background: var(--g-bg-subtle);
  border: 1px solid var(--g-border-light);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 16px;
  color: var(--tone-accent, var(--g-text-3));
}

.g-stat-card__head {
  display: flex;
  align-items: baseline;
  gap: var(--g-space-2);
  position: relative;
  z-index: 1;
}
.g-stat-card__label {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
  font-weight: var(--g-fw-medium);
  letter-spacing: 0;
}
.g-stat-card__sub {
  font-size: var(--g-fs-xs);
  color: var(--g-text-4);
}

.g-stat-card__value {
  font-size: 32px;
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  line-height: var(--g-line-tight);
  display: flex;
  align-items: baseline;
  gap: 4px;
  letter-spacing: -0.025em;
  font-feature-settings: 'tnum', 'cv11';
  position: relative;
  z-index: 1;
  margin-top: 2px;
}
.g-stat-card__suffix {
  font-size: var(--g-fs-md);
  font-weight: var(--g-fw-medium);
  color: var(--g-text-4);
  letter-spacing: 0;
}

.g-stat-card__delta {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  align-self: flex-start;
  padding: 2px 8px;
  border-radius: var(--g-radius-sm);
  background: var(--g-bg-subtle);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  font-weight: var(--g-fw-medium);
  position: relative;
  z-index: 1;
}
.g-stat-card__delta--up {
  background: var(--g-success-bg);
  color: var(--g-success);
}
.g-stat-card__delta--down {
  background: var(--g-danger-bg);
  color: var(--g-danger);
}
.g-stat-card__arrow {
  font-weight: var(--g-fw-bold);
}
.g-stat-card__caption {
  font-size: var(--g-fs-xs);
  color: var(--g-text-4);
  position: relative;
  z-index: 1;
  margin-top: auto;
}

@media (max-width: 768px) {
  .g-stat-card { min-height: 112px; padding: var(--g-space-4); }
  .g-stat-card__value { font-size: 28px; }
  .g-stat-card__icon { top: var(--g-space-3); right: var(--g-space-3); }
}

@media (max-width: 480px) {
  .g-stat-card { border-radius: var(--g-radius-md); }
  .g-stat-card:hover { transform: none; }
}
</style>
