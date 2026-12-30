<template>
  <section class="g-section-card" :class="cardClasses">
    <header v-if="title || $slots.title || $slots.actions" class="g-section-card__header">
      <div class="g-section-card__title-wrap">
        <h2 v-if="title || $slots.title" class="g-section-card__title">
          <slot name="title">{{ title }}</slot>
          <span v-if="linkable" class="g-section-card__chevron">›</span>
        </h2>
        <div v-if="subtitle || $slots.subtitle" class="g-section-card__subtitle">
          <slot name="subtitle">{{ subtitle }}</slot>
        </div>
      </div>
      <div v-if="$slots.actions" class="g-section-card__actions">
        <slot name="actions" />
      </div>
    </header>
    <div class="g-section-card__body">
      <slot />
    </div>
    <footer v-if="$slots.footer" class="g-section-card__footer">
      <slot name="footer" />
    </footer>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  title?: string
  subtitle?: string
  /** 标题后是否显示 ›  暗示可点进详情 */
  linkable?: boolean
  /** 内边距设为 0(table 撑满卡片用) */
  flush?: boolean
  /** 极简模式:无背景无阴影,只保留 padding 和圆角 */
  bare?: boolean
  /** 玻璃态(半透明白底,适合放在渐变背景上) */
  glass?: boolean
  /** 重点区块:24px 圆角与更明确层级 */
  featured?: boolean
  /** 危险区块:用于不可逆配置,只增强边界而不改变按钮行为 */
  danger?: boolean
  /** 紧凑内边距 */
  compact?: boolean
}>()

const cardClasses = computed(() => ({
  'g-section-card--flush': props.flush,
  'g-section-card--bare': props.bare,
  'g-section-card--glass': props.glass,
  'g-section-card--featured': props.featured,
  'g-section-card--danger': props.danger,
  'g-section-card--compact': props.compact,
}))
</script>

<style scoped>
.g-section-card {
  background: var(--g-surface-card);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-lg);
  box-shadow: var(--g-shadow-sm);
  overflow: hidden;
  display: flex;
  flex-direction: column;
  transition: box-shadow var(--g-trans-base);
}
.g-section-card--bare {
  background: transparent;
  box-shadow: none;
}
.g-section-card--glass {
  background: var(--g-bg-card-soft);
  backdrop-filter: blur(20px);
  -webkit-backdrop-filter: blur(20px);
  box-shadow: var(--g-shadow-md);
}
.g-section-card--featured {
  border-radius: var(--g-radius-2xl);
  box-shadow: var(--g-shadow-md);
}
.g-section-card--danger {
  border-color: var(--g-danger-bg);
}
.g-section-card__header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: var(--g-space-4);
  padding: var(--g-space-5) var(--g-space-6) var(--g-space-1);
  flex-wrap: wrap;
}
.g-section-card__title-wrap {
  min-width: 0;
}
.g-section-card__title {
  font-size: var(--g-fs-lg);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  margin: 0;
  line-height: var(--g-line-tight);
  display: inline-flex;
  align-items: center;
  gap: 2px;
  letter-spacing: var(--g-letter-tight);
}
.g-section-card__chevron {
  color: var(--g-text-4);
  font-size: 20px;
  font-weight: var(--g-fw-normal);
  transform: translateY(-1px);
  margin-left: 2px;
}
.g-section-card__subtitle {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
  margin-top: 6px;
  line-height: var(--g-line-base);
}
.g-section-card__actions {
  display: flex;
  align-items: center;
  gap: var(--g-space-2);
  flex-shrink: 0;
}
.g-section-card__body {
  padding: var(--g-space-5) var(--g-space-6) var(--g-space-6);
  flex: 1;
}
.g-section-card--flush > .g-section-card__body {
  padding: 0;
}
.g-section-card--bare > .g-section-card__body {
  padding: var(--g-space-4) 0;
}
.g-section-card--compact > .g-section-card__header {
  padding: var(--g-space-4) var(--g-space-4) 0;
}
.g-section-card--compact > .g-section-card__body {
  padding: var(--g-space-4);
}
.g-section-card__footer {
  padding: var(--g-space-3) var(--g-space-6) var(--g-space-5);
  border-top: 1px solid var(--g-border-light);
}
@media (max-width: 700px) {
  .g-section-card__header { align-items: flex-start; padding: var(--g-space-4) var(--g-space-4) 0; }
  .g-section-card__actions { width: 100%; flex-wrap: wrap; }
  .g-section-card__body { padding: var(--g-space-4); }
  .g-section-card__footer { padding: var(--g-space-3) var(--g-space-4) var(--g-space-4); }
}
</style>
