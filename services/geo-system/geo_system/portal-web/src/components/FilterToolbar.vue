<template>
  <div class="g-filter-toolbar" :class="{ 'g-filter-toolbar--compact': compact }">
    <div v-if="$slots.default" class="g-filter-toolbar__filters">
      <slot />
    </div>
    <div v-if="$slots.summary" class="g-filter-toolbar__summary">
      <slot name="summary" />
    </div>
    <div v-if="$slots.actions" class="g-filter-toolbar__actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })
</script>

<style scoped>
.g-filter-toolbar {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  grid-template-areas: "filters actions" "summary summary";
  align-items: center;
  gap: var(--g-space-3) var(--g-space-4);
  padding: var(--g-space-4);
  margin-bottom: var(--g-space-4);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-md);
  background: var(--g-bg-subtle);
}
.g-filter-toolbar--compact { padding: var(--g-space-3); }
.g-filter-toolbar__filters {
  grid-area: filters;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--g-space-2);
  min-width: 0;
}
.g-filter-toolbar__summary {
  grid-area: summary;
  color: var(--g-text-3);
  font-size: var(--g-fs-sm);
}
.g-filter-toolbar__actions {
  grid-area: actions;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: var(--g-space-2);
}

@media (max-width: 768px) {
  .g-filter-toolbar {
    grid-template-columns: minmax(0, 1fr);
    grid-template-areas: "filters" "actions" "summary";
    align-items: stretch;
  }
  .g-filter-toolbar__actions { justify-content: flex-start; }
}

@media (max-width: 480px) {
  .g-filter-toolbar { padding: var(--g-space-3); }
  .g-filter-toolbar__filters,
  .g-filter-toolbar__actions { align-items: stretch; }
  .g-filter-toolbar__filters :deep(.ant-input-affix-wrapper),
  .g-filter-toolbar__filters :deep(.ant-select),
  .g-filter-toolbar__filters :deep(.ant-input-number) {
    width: 100% !important;
    min-width: 0;
  }
  .g-filter-toolbar__actions :deep(.ant-btn) { flex: 1 1 auto; }
}
</style>
