<template>
  <div v-if="open" class="model-picker-backdrop" @click.self="emit('close')" @keydown.esc.stop="emit('close')">
    <section ref="panel" class="model-picker" role="dialog" aria-modal="true" aria-labelledby="model-picker-title" tabindex="-1" @keydown.tab="trapFocus">
      <header class="picker-heading"><div><h3 id="model-picker-title">选择生成模型</h3><p>按家族或通道查找，选择后自动适配可用规格</p></div><button class="btn btn-sm" aria-label="关闭模型选择" @click="emit('close')">关闭</button></header>
      <input ref="searchInput" v-model="search" type="search" class="input" aria-label="搜索模型或通道" placeholder="搜索模型名称、版本或通道…" />
      <div class="picker-tabs" aria-label="模型家族筛选"><button v-for="family in families" :key="family" class="btn btn-sm" :class="{ 'btn-primary': activeFamily === family }" :aria-pressed="activeFamily === family" @click="activeFamily = family">{{ family }}</button></div>
      <div v-if="channels.length > 1" class="picker-tabs" aria-label="模型通道筛选"><button class="btn btn-sm" :aria-pressed="activeChannel === ''" @click="activeChannel = ''">所有通道</button><button v-for="channel in channels" :key="channel.key" class="btn btn-sm" :class="{ 'btn-primary': activeChannel === channel.key }" :aria-pressed="activeChannel === channel.key" @click="activeChannel = channel.key">{{ channel.name }}</button></div>
      <p class="picker-count" aria-live="polite">{{ filteredModels.length }} 个可用模型</p>
      <div class="picker-grid">
        <button v-for="model in filteredModels" :key="keyFor(model)" class="picker-model" :class="{ selected: selectedKey === keyFor(model) }" :aria-pressed="selectedKey === keyFor(model)" :title="model.label || model.model_code" @click="choose(model)">
          <span class="picker-model-top"><strong>{{ model.short_label || model.label || model.model_code }}</strong><span v-if="model.is_default || model.default" class="badge badge-red">默认</span></span>
          <span class="picker-source">{{ model.channel_name || model.provider_label || '默认通道' }}</span>
          <span class="picker-price">{{ modelEstimate(model, durationSec ?? 15, imageQuantity ?? 1).label }}</span>
          <span class="picker-badges"><span v-for="res in model.resolutions || []" :key="res" class="badge badge-gray">{{ res }}</span><span v-if="model.duration_range" class="badge badge-blue">{{ model.duration_range }}</span><span v-if="!model.resolutions?.length && !model.duration_range" class="field-hint">{{ model.family || '通用生成' }}</span></span>
          <span v-if="selectedKey === keyFor(model)" class="picker-selected">✓ 当前选择</span>
        </button>
      </div>
      <div v-if="!filteredModels.length" class="empty-state">没有匹配的模型，试试其他关键词或选择「全部」。<button class="btn btn-sm" @click="search = ''; activeFamily = '全部'; activeChannel = ''">查看全部模型</button></div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { modelEstimate, type PricedModel } from '@/utils/creativePricing'
type Model = PricedModel & { model_code: string; channel_id?: number | null; label?: string; short_label?: string; family?: string; duration_range?: string; channel_name?: string; provider_label?: string; resolutions?: string[]; is_default?: boolean; default?: boolean }
const props = defineProps<{ open: boolean; models: Model[]; selectedKey: string; durationSec?: number; imageQuantity?: number }>()
const emit = defineEmits<{ select: [key: string]; close: [] }>()
const search = ref(''), activeFamily = ref('精选推荐'), activeChannel = ref('')
const panel = ref<HTMLElement | null>(null), searchInput = ref<HTMLInputElement | null>(null)
const families = ['精选推荐', 'Seedance', '可灵', '万相', '千里马', '即梦', '全部']
const keyFor = (model: Model) => `${model.channel_id ?? 'legacy'}:${model.model_code}`
const channels = computed(() => Array.from(new Map(props.models.map(m => [String(m.channel_id ?? 'legacy'), { key: String(m.channel_id ?? 'legacy'), name: m.channel_name || m.provider_label || '默认通道' }])).values()))
const filteredModels = computed(() => {
  const term = search.value.trim().toLowerCase()
  const candidates = props.models.filter(m => (!activeChannel.value || String(m.channel_id ?? 'legacy') === activeChannel.value)
    && (activeFamily.value === '全部' || activeFamily.value === '精选推荐' || (m.family || '').includes(activeFamily.value))
    && (!term || [m.short_label, m.label, m.model_code, m.channel_name, m.provider_label, m.family].join(' ').toLowerCase().includes(term)))
  if (activeFamily.value !== '精选推荐') return candidates
  const selected: Model[] = [], keys = new Set<string>(), seenFamilies = new Set<string>(), seenChannels = new Set<string>()
  function add(model: Model) {
    if (selected.length >= 6 || keys.has(keyFor(model))) return
    selected.push(model); keys.add(keyFor(model))
    seenFamilies.add(model.family || ''); seenChannels.add(String(model.channel_id ?? 'legacy'))
  }
  candidates.filter(m => m.is_default || m.default).forEach(add)
  candidates.forEach(m => { if (!seenFamilies.has(m.family || '')) add(m) })
  candidates.forEach(m => { if (!seenChannels.has(String(m.channel_id ?? 'legacy'))) add(m) })
  candidates.forEach(add)
  return selected
})
function choose(model: Model) { emit('select', keyFor(model)); emit('close') }
let previousFocus: HTMLElement | null = null
watch(() => props.open, async open => {
  if (open) { previousFocus = document.activeElement as HTMLElement; search.value = ''; activeFamily.value = '精选推荐'; activeChannel.value = ''; await nextTick(); searchInput.value?.focus() }
  else previousFocus?.focus()
})
function trapFocus(event: KeyboardEvent) {
  const nodes = panel.value?.querySelectorAll<HTMLElement>('button:not(:disabled), input, [tabindex="0"]')
  if (!nodes?.length) return
  const first = nodes[0], last = nodes[nodes.length - 1]
  if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus() }
  else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus() }
}
onUnmounted(() => { if (props.open) previousFocus?.focus() })
</script>

<style scoped>
.model-picker-backdrop { position: fixed; inset: 0; z-index: 1200; background: #17203380; display: grid; place-items: center; padding: 20px; }
.model-picker { width: min(960px, 100%); max-height: 88vh; overflow: auto; background: var(--bg-card, white); border-radius: 20px; padding: 24px; box-shadow: 0 20px 70px #17203330; }
.picker-heading { display: flex; justify-content: space-between; align-items: start; gap: 16px; margin-bottom: 20px; }
.picker-heading h3 { margin: 0 0 6px; font-size: 20px; }.picker-heading p, .picker-count { margin: 0; color: var(--text-secondary, #64748b); font-size: 13px; }
.picker-tabs { display: flex; flex-wrap: wrap; gap: 8px; margin: 14px 0; }.picker-count { margin: 16px 0 10px; }
.picker-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
.picker-model { text-align: left; background: white; border: 1px solid var(--border-color, #e2e8f0); border-radius: 14px; padding: 16px; display: flex; flex-direction: column; gap: 12px; cursor: pointer; color: inherit; font: inherit; min-height: 145px; }
.picker-model:hover, .picker-model:focus-visible { border-color: var(--brand-red); outline: 2px solid #c62d3320; }.picker-model.selected { background: #fff7f7; border-color: var(--brand-red); }
.picker-model-top { display: flex; gap: 8px; align-items: start; justify-content: space-between; }.picker-model strong { font-size: 15px; overflow-wrap: anywhere; }.picker-source { font-size: 12px; color: #64748b; overflow-wrap: anywhere; }
.picker-price { font-size: 13px; line-height: 1.6; color: var(--text-primary, #172033); font-weight: 600; }
.picker-badges { display: flex; gap: 6px; flex-wrap: wrap; }.picker-selected { color: var(--brand-red); font-size: 12px; margin-top: auto; }
@media (max-width: 760px) { .picker-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 480px) { .model-picker-backdrop { padding: 10px; }.model-picker { padding: 16px; }.picker-grid { grid-template-columns: 1fr; }.picker-model { min-height: auto; } }
</style>
