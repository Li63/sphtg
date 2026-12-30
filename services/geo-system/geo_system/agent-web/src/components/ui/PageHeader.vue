<template>
  <header class="g-page-header">
    <div class="g-page-header__copy">
      <button v-if="back" type="button" class="g-page-header__back" aria-label="返回" @click="$emit('back')">
        <ArrowLeftOutlined />
      </button>
      <div>
        <p v-if="eyebrow" class="g-page-header__eyebrow">{{ eyebrow }}</p>
        <h1 :id="titleId || undefined" class="g-page-header__title">{{ title }}</h1>
        <p v-if="description" class="g-page-header__description">{{ description }}</p>
      </div>
    </div>
    <div v-if="$slots.actions" class="g-page-header__actions"><slot name="actions" /></div>
  </header>
</template>

<script setup lang="ts">
import { ArrowLeftOutlined } from '@ant-design/icons-vue'

withDefaults(defineProps<{ title: string; titleId?: string; description?: string; eyebrow?: string; back?: boolean }>(), {
  titleId: '',
  description: '',
  eyebrow: '',
  back: false,
})
defineEmits<{ back: [] }>()
</script>

<style scoped>
.g-page-header { display: flex; align-items: flex-end; justify-content: space-between; gap: 24px; margin-bottom: var(--g-space-5); }
.g-page-header__copy { min-width: 0; display: flex; align-items: flex-start; gap: 12px; }
.g-page-header__eyebrow { margin: 0 0 6px; color: var(--g-primary); font: var(--g-fw-bold) 10px/1 var(--g-font-mono); letter-spacing: .13em; }
.g-page-header__title { margin: 0; color: var(--g-tone-heading); font: var(--g-fw-bold) clamp(24px, 2vw, 30px)/1.2 Georgia, 'Songti SC', serif; }
.g-page-header__description { max-width: 760px; margin: 7px 0 0; color: var(--g-tone-muted); font-size: var(--g-fs-sm); line-height: 1.65; }
.g-page-header__actions { display: flex; align-items: center; justify-content: flex-end; gap: 10px; flex-wrap: wrap; }
.g-page-header__back { display: grid; flex: 0 0 auto; place-items: center; width: 40px; height: 40px; padding: 0; color: var(--g-tone-text); background: var(--g-tone-card); border: 1px solid var(--g-tone-border); border-radius: var(--g-radius-md); cursor: pointer; }
.g-page-header__back:hover { color: var(--g-primary); border-color: var(--g-primary-border); }
.g-page-header__back:focus-visible { outline: 3px solid var(--g-primary-border); outline-offset: 2px; }
@media (max-width: 700px) {
  .g-page-header { align-items: stretch; flex-direction: column; gap: 14px; }
  .g-page-header__actions { justify-content: flex-start; }
  .g-page-header__actions :deep(.ant-btn) { flex: 0 0 auto; }
}
</style>
