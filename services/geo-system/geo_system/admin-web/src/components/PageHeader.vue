<template>
  <div class="g-page-header">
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
    <div v-if="$slots.status || $slots.actions" class="g-page-header__aside">
      <div v-if="$slots.status" class="g-page-header__status"><slot name="status" /></div>
      <div v-if="$slots.actions" class="g-page-header__actions"><slot name="actions" /></div>
    </div>
  </div>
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
  align-items: center;
  gap: var(--g-space-4);
  flex-wrap: wrap;
  padding: var(--g-space-1) 0;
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
  font: var(--g-fw-bold) 10px/1 var(--g-font-mono);
  color: var(--g-primary);
  letter-spacing: 0.14em;
  text-transform: uppercase;
  margin-bottom: 4px;
}
.g-page-header__title {
  font-family: Georgia, 'Songti SC', 'STSong', serif;
  font-size: clamp(24px, 2.2vw, 32px);
  font-weight: var(--g-fw-bold);
  color: var(--g-tone-heading);
  margin: 0;
  line-height: var(--g-line-tight);
  letter-spacing: var(--g-letter-tight);
}
.g-page-header__subtitle {
  font-size: var(--g-fs-sm);
  color: var(--g-tone-muted);
  margin-top: 6px;
  line-height: var(--g-line-base);
  max-width: 720px;
}
.g-page-header__aside,
.g-page-header__actions,
.g-page-header__status {
  display: flex;
  align-items: center;
  gap: var(--g-space-2);
  flex-wrap: wrap;
}
.g-page-header__aside {
  justify-content: flex-end;
  flex-shrink: 0;
}
@media (max-width: 700px) {
  .g-page-header { align-items: flex-start; }
  .g-page-header__main,
  .g-page-header__aside { width: 100%; }
  .g-page-header__aside,
  .g-page-header__actions { justify-content: flex-start; }
  .g-page-header__actions > :deep(*) { max-width: 100%; }
  .g-page-header__title { font-size: 26px; }
}
</style>
