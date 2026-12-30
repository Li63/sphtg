<template>
  <section class="g-filter-toolbar" :aria-label="label">
    <div class="g-filter-toolbar__filters"><slot /></div>
    <div v-if="$slots.actions" class="g-filter-toolbar__actions"><slot name="actions" /></div>
    <div v-if="$slots.batch" class="g-filter-toolbar__batch"><slot name="batch" /></div>
    <details v-if="$slots.advanced" class="g-filter-toolbar__advanced">
      <summary>{{ advancedLabel }}</summary>
      <div class="g-filter-toolbar__advanced-body"><slot name="advanced" /></div>
    </details>
  </section>
</template>

<script setup lang="ts">
withDefaults(defineProps<{
  label?: string
  advancedLabel?: string
}>(), {
  label: '筛选工具栏',
  advancedLabel: '更多筛选',
})
</script>

<style scoped>
.g-filter-toolbar {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: center;
  gap: var(--g-space-3);
  padding: var(--g-space-3) var(--g-space-4);
  background: var(--g-surface-inset);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-md);
}
.g-filter-toolbar__filters,
.g-filter-toolbar__actions,
.g-filter-toolbar__batch,
.g-filter-toolbar__advanced-body {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--g-space-2);
  min-width: 0;
}
.g-filter-toolbar__actions { justify-content: flex-end; }
.g-filter-toolbar__batch,
.g-filter-toolbar__advanced { grid-column: 1 / -1; }
.g-filter-toolbar__batch {
  padding-top: var(--g-space-3);
  border-top: 1px solid var(--g-border);
}
.g-filter-toolbar__advanced summary {
  width: max-content;
  color: var(--g-primary);
  cursor: pointer;
  font-size: var(--g-fs-sm);
}
.g-filter-toolbar__advanced-body { padding-top: var(--g-space-3); }
@media (max-width: 700px) {
  .g-filter-toolbar { grid-template-columns: minmax(0, 1fr); }
  .g-filter-toolbar__actions { justify-content: flex-start; }
  .g-filter-toolbar__filters > :deep(*),
  .g-filter-toolbar__actions > :deep(*) { max-width: 100%; }
}
</style>
