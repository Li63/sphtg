<template>
  <div class="quote-summary" role="status" aria-live="polite">
    <div class="quote-amounts">
      <strong>预计消耗 {{ quote?.estimated_total ?? estimate ?? '—' }} 积分</strong>
      <span v-if="quote">单价 {{ quote.sale_unit_price }} 积分/{{ { second: '秒', image: '张', call: '次' }[quote.billing_unit as 'second' | 'image' | 'call'] || quote.billing_unit }} × {{ quote.billable_quantity }}</span>
      <span>当前余额 {{ quote?.balance ?? '—' }}</span>
      <span>扣后剩余 {{ quote?.remaining_balance ?? '—' }}</span>
    </div>
    <div class="quote-status"><span>{{ message }}</span><button v-if="!loading" class="btn btn-sm" @click="$emit('refresh')">重新确认报价</button></div>
  </div>
</template>
<script setup lang="ts">
import type { CreativeQuote } from '@/utils/creativePricing'
defineProps<{ quote: CreativeQuote | null; message: string; loading: boolean; estimate?: string }>()
defineEmits<{ refresh: [] }>()
</script>
<style scoped>
.quote-summary { padding: 14px 16px; border: 1px solid var(--border-color); border-radius: 12px; background: var(--bg-subtle); }
.quote-amounts, .quote-status { display: flex; gap: 12px 20px; align-items: center; flex-wrap: wrap; }
.quote-amounts strong { color: var(--text-primary); }.quote-amounts span, .quote-status { font-size: 13px; color: var(--text-secondary); }.quote-status { margin-top: 8px; justify-content: space-between; }
</style>
