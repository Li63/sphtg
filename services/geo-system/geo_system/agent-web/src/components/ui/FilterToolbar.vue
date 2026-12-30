<template>
  <div class="g-filter-toolbar">
    <div class="g-filter-toolbar__filters"><slot /></div>
    <div v-if="$slots.actions" class="g-filter-toolbar__actions"><slot name="actions" /></div>
  </div>
</template>

<style scoped>
.g-filter-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-width: 0; margin-bottom: 16px; padding: 12px; background: var(--g-tone-surface); border: 1px solid var(--g-tone-border); border-radius: var(--g-radius-md); }
.g-filter-toolbar__filters, .g-filter-toolbar__actions { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; min-width: 0; }
.g-filter-toolbar :deep(.ant-input-search), .g-filter-toolbar :deep(.ant-input-affix-wrapper), .g-filter-toolbar :deep(.ant-select) { min-width: 140px; }
@media (max-width: 700px) {
  .g-filter-toolbar { align-items: stretch; flex-direction: column; padding: 10px; }
  .g-filter-toolbar__filters, .g-filter-toolbar__actions { align-items: stretch; }
  .g-filter-toolbar :deep(.ant-input-search), .g-filter-toolbar :deep(.ant-select) { width: 100% !important; flex: 1 1 100%; }
}
</style>
