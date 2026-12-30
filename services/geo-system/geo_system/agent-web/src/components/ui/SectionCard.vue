<template>
  <section class="g-section-card" :class="{ 'g-section-card--flush': flush }">
    <header v-if="title || description || $slots.extra" class="g-section-card__head">
      <div>
        <h2 v-if="title">{{ title }}</h2>
        <p v-if="description">{{ description }}</p>
      </div>
      <div v-if="$slots.extra" class="g-section-card__extra"><slot name="extra" /></div>
    </header>
    <div class="g-section-card__body"><slot /></div>
  </section>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ title?: string; description?: string; flush?: boolean }>(), {
  title: '',
  description: '',
  flush: false,
})
</script>

<style scoped>
.g-section-card { min-width: 0; overflow: hidden; background: var(--g-tone-card); border: 1px solid var(--g-tone-border); border-radius: var(--g-radius-lg); box-shadow: var(--g-shadow-sm); }
.g-section-card__head { display: flex; align-items: center; justify-content: space-between; gap: 18px; min-height: 58px; padding: 15px 22px; border-bottom: 1px solid var(--g-tone-border); }
.g-section-card__head h2 { margin: 0; color: var(--g-tone-heading); font-size: var(--g-fs-md); font-weight: var(--g-fw-bold); }
.g-section-card__head p { margin: 3px 0 0; color: var(--g-tone-muted); font-size: var(--g-fs-xs); }
.g-section-card__extra { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.g-section-card__body { min-width: 0; padding: 22px; }
.g-section-card--flush .g-section-card__body { padding: 0; }
@media (max-width: 700px) {
  .g-section-card__head { align-items: flex-start; flex-direction: column; padding: 14px 16px; }
  .g-section-card__body { padding: 16px; }
}
</style>
