<template><span class="g-status-tag" :class="`g-status-tag--${tone}`"><i aria-hidden="true" /> <slot>{{ label }}</slot></span></template>

<script setup lang="ts">
withDefaults(defineProps<{ label?: string; tone?: 'neutral' | 'primary' | 'success' | 'warning' | 'danger' | 'info' }>(), {
  label: '',
  tone: 'neutral',
})
</script>

<style scoped>
.g-status-tag { --tag-fg: var(--g-tone-muted); --tag-bg: var(--g-tone-surface); display: inline-flex; align-items: center; gap: 6px; width: fit-content; padding: 3px 9px; color: var(--tag-fg); background: var(--tag-bg); border: 1px solid color-mix(in srgb, var(--tag-fg) 20%, transparent); border-radius: var(--g-radius-pill); font-size: var(--g-fs-xs); font-weight: var(--g-fw-medium); white-space: nowrap; }
.g-status-tag i { width: 6px; height: 6px; background: currentColor; border-radius: 50%; }
.g-status-tag--primary { --tag-fg: var(--g-primary); --tag-bg: var(--g-primary-bg-2); }
.g-status-tag--success { --tag-fg: var(--g-success); --tag-bg: var(--g-success-bg); }
.g-status-tag--warning { --tag-fg: var(--g-warning); --tag-bg: var(--g-warning-bg); }
.g-status-tag--danger { --tag-fg: var(--g-danger); --tag-bg: var(--g-danger-bg); }
.g-status-tag--info { --tag-fg: var(--g-info); --tag-bg: var(--g-info-bg); }
</style>
