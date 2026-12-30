<template>
  <span class="g-status-tag" :class="`g-status-tag--${tone || 'neutral'}`">
    <span v-if="dot" class="g-status-tag__dot" />
    <slot>{{ text }}</slot>
  </span>
</template>

<script setup lang="ts">
defineProps<{
  /** 主题色调 */
  tone?: 'primary' | 'success' | 'warning' | 'danger' | 'info' | 'neutral' | 'processing'
  text?: string
  /** 是否在文字前显示状态圆点(默认无,需要时显式开) */
  dot?: boolean
}>()
</script>

<style scoped>
.g-status-tag {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 8px;
  border-radius: var(--g-radius-sm);
  font-size: var(--g-fs-xs);
  font-weight: var(--g-fw-medium);
  line-height: 18px;
  white-space: nowrap;
  letter-spacing: 0;
}
.g-status-tag__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

/* tone 配色:浅背景 + 同色系文字,非高饱和 */
.g-status-tag--primary {
  color: var(--g-primary-active);
  background: var(--g-primary-bg);
}
.g-status-tag--success {
  color: var(--g-success);
  background: var(--g-success-bg);
}
.g-status-tag--warning {
  color: var(--g-warning);
  background: var(--g-warning-bg);
}
.g-status-tag--danger {
  color: var(--g-danger);
  background: var(--g-danger-bg);
}
.g-status-tag--info {
  color: var(--g-info);
  background: var(--g-info-bg);
}
.g-status-tag--neutral {
  color: var(--g-text-3);
  background: var(--g-bg-subtle);
}
.g-status-tag--processing {
  color: var(--g-primary);
  background: var(--g-primary-bg-2);
  box-shadow: inset 0 0 0 1px var(--g-primary-border);
}
.g-status-tag--processing .g-status-tag__dot { animation: g-status-pulse 1.5s ease-in-out infinite; }
@keyframes g-status-pulse { 50% { opacity: 0.35; transform: scale(0.8); } }
@media (prefers-reduced-motion: reduce) {
  .g-status-tag--processing .g-status-tag__dot { animation: none; }
}
</style>
