<template>
  <article class="g-stat-card" :class="`g-stat-card--${tone}`">
    <div class="g-stat-card__main">
      <span class="g-stat-card__label">{{ label }}</span>
      <strong class="g-stat-card__value"><slot>{{ value }}</slot></strong>
      <span v-if="hint" class="g-stat-card__hint">{{ hint }}</span>
    </div>
    <span v-if="$slots.icon" class="g-stat-card__icon"><slot name="icon" /></span>
  </article>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ label: string; value?: string | number; hint?: string; tone?: 'neutral' | 'primary' | 'success' | 'warning' | 'danger' }>(), {
  value: '—',
  hint: '',
  tone: 'neutral',
})
</script>

<style scoped>
.g-stat-card { position: relative; display: flex; align-items: center; justify-content: space-between; gap: 12px; min-width: 0; min-height: 116px; padding: 20px; overflow: hidden; background: var(--g-tone-card); border: 1px solid var(--g-tone-border); border-radius: var(--g-radius-lg); box-shadow: var(--g-shadow-sm); }
.g-stat-card::before { position: absolute; inset: 0 auto 0 0; width: 3px; background: var(--g-tone-border); content: ''; }
.g-stat-card--primary::before { background: var(--g-primary); }
.g-stat-card--success::before { background: var(--g-success); }
.g-stat-card--warning::before { background: var(--g-warning); }
.g-stat-card--danger::before { background: var(--g-danger); }
.g-stat-card__main { display: flex; min-width: 0; flex-direction: column; gap: 7px; }
.g-stat-card__label, .g-stat-card__hint { color: var(--g-tone-muted); font-size: var(--g-fs-xs); }
.g-stat-card__value { overflow: hidden; color: var(--g-tone-heading); font: var(--g-fw-bold) clamp(24px, 2.4vw, 32px)/1.1 var(--g-font-mono); text-overflow: ellipsis; }
.g-stat-card__icon { display: grid; flex: 0 0 auto; place-items: center; width: 42px; height: 42px; color: var(--g-primary); background: var(--g-primary-bg-2); border-radius: var(--g-radius-md); font-size: 20px; }
</style>
