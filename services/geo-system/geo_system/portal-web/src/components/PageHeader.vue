<template>
  <header class="g-page-header">
    <div class="g-page-header__main">
      <div v-if="$slots.back" class="g-page-header__back">
        <slot name="back" />
      </div>
      <div class="g-page-header__title-wrap">
        <div v-if="eyebrow" class="g-page-header__eyebrow">{{ eyebrow }}</div>
        <h1 class="g-page-header__title">
          <slot name="title">{{ title }}</slot>
        </h1>
        <div v-if="$slots.subtitle || subtitle" class="g-page-header__subtitle">
          <slot name="subtitle">{{ subtitle }}</slot>
        </div>
      </div>
    </div>
    <div v-if="$slots.actions" class="g-page-header__actions">
      <slot name="actions" />
    </div>
  </header>
</template>

<script setup lang="ts">
defineProps<{
  title?: string
  subtitle?: string
  /** 小标(灰色,在主标题上方,作为分类提示) */
  eyebrow?: string
}>()
</script>

<style scoped>
.g-page-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-end;
  gap: var(--g-space-4);
  flex-wrap: wrap;
  padding: var(--g-space-1) 0;
  min-width: 0;
}
.g-page-header__main {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
  min-width: 0;
}
.g-page-header__back {
  display: flex;
  align-items: center;
}
.g-page-header__title-wrap {
  min-width: 0;
}
.g-page-header__eyebrow {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  font-weight: var(--g-fw-medium);
  letter-spacing: 0.04em;
  text-transform: uppercase;
  margin-bottom: 4px;
}
.g-page-header__title {
  font-size: var(--g-fs-xl);
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  margin: 0;
  line-height: var(--g-line-tight);
  letter-spacing: var(--g-letter-tight);
}
.g-page-header__subtitle {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
  margin-top: 6px;
  line-height: var(--g-line-base);
  max-width: 720px;
}
.g-page-header__actions {
  display: flex;
  align-items: center;
  gap: var(--g-space-2);
  flex-wrap: wrap;
  flex-shrink: 0;
}

@media (max-width: 768px) {
  .g-page-header { align-items: flex-start; }
  .g-page-header__title { font-size: 20px; }
  .g-page-header__subtitle { max-width: min(100%, 640px); }
}

@media (max-width: 480px) {
  .g-page-header { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--g-space-3); }
  .g-page-header__main { align-items: flex-start; }
  .g-page-header__actions { width: 100%; }
  .g-page-header__actions :deep(.ant-space) { width: 100%; flex-wrap: wrap; }
  .g-page-header__actions :deep(.ant-btn) { flex: 1 1 auto; }
}
</style>
