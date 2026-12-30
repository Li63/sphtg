<template>
  <div class="g-stat-card" :class="cardClasses">
    <div v-if="$slots.icon || icon" class="g-stat-card__icon">
      <slot name="icon">
        <span v-if="icon">{{ icon }}</span>
      </slot>
    </div>
    <div class="g-stat-card__row">
      <div class="g-stat-card__label">{{ label }}</div>
      <div v-if="sub" class="g-stat-card__sub">{{ sub }}</div>
    </div>
    <div class="g-stat-card__value tabular-nums">
      <slot>{{ value }}</slot>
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

const props = defineProps<{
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
  /** Pastel 色调:violet/pink/sky/amber/mint/rose */
  tone?: 'violet' | 'pink' | 'sky' | 'amber' | 'mint' | 'rose' | 'plain'
  /** Emoji 或图标字符 */
  icon?: string
}>()

const cardClasses = computed(() => ({
  [`g-stat-card--${props.tone || 'plain'}`]: true,
}))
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
  border-radius: var(--g-radius-2xl);
  padding: var(--g-space-6);
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
  position: relative;
  transition: all var(--g-trans-base);
  overflow: hidden;
  min-height: 130px;
}
.g-stat-card:hover {
  transform: translateY(-2px);
  box-shadow: var(--g-shadow-md);
}

/* Tone variants:中性卡片 + 语义强调,避免固定渐变压过五色背景。 */
.g-stat-card {
  --g-stat-accent: var(--g-primary);
  background: var(--g-surface-card);
  border: 1px solid var(--g-border-light);
  box-shadow: var(--g-shadow-sm);
}
.g-stat-card::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 4px;
  background: var(--g-stat-accent);
}
.g-stat-card--violet { --g-stat-accent: var(--g-chart-1); }
.g-stat-card--pink { --g-stat-accent: var(--g-chart-6); }
.g-stat-card--sky { --g-stat-accent: var(--g-info); }
.g-stat-card--amber { --g-stat-accent: var(--g-warning); }
.g-stat-card--mint { --g-stat-accent: var(--g-success); }
.g-stat-card--rose { --g-stat-accent: var(--g-danger); }

.g-stat-card__icon {
  position: absolute;
  top: var(--g-space-5);
  right: var(--g-space-5);
  width: 40px;
  height: 40px;
  border-radius: var(--g-radius-pill);
  background: var(--g-bg-subtle);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 20px;
  backdrop-filter: blur(8px);
}
.g-stat-card__row {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.g-stat-card__label {
  font-size: var(--g-fs-sm);
  color: var(--g-text-2);
  font-weight: var(--g-fw-semibold);
}
.g-stat-card__sub {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.g-stat-card__value {
  font-size: var(--g-fs-2xl);
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  line-height: var(--g-line-tight);
  display: flex;
  align-items: baseline;
  gap: 4px;
  letter-spacing: var(--g-letter-tight);
}
.g-stat-card__suffix {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-normal);
  color: var(--g-text-3);
}
.g-stat-card__delta {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  display: inline-flex;
  align-items: center;
  gap: 2px;
  align-self: flex-start;
  padding: 2px 8px;
  border-radius: var(--g-radius-sm);
  background: var(--g-bg-subtle);
}
.g-stat-card__delta--up {
  color: var(--g-success);
}
.g-stat-card__delta--down {
  color: var(--g-danger);
}
.g-stat-card__arrow {
  font-weight: var(--g-fw-bold);
}
.g-stat-card__caption {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
@media (max-width: 700px) {
  .g-stat-card { min-height: 112px; padding: var(--g-space-5); }
}
</style>
