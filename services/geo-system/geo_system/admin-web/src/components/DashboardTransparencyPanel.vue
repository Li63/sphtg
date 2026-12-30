<!--
  DashboardTransparencyPanel.vue 「AI 数据看板·真假参半」后台透明视图(诉求2)。
  仅运营可见:展开后逐指标列【真实值 vs 展示值】+ 各面板真假归类,让运营一眼看清
  对外报告里哪些是真的、哪些被美化/虚构。绝不出现在面向客户的公开报告里。
  通用组件:由父级传入 loader(返回 DashboardTransparency),admin / agent 复用同一套渲染。
-->
<template>
  <div class="trans-panel">
    <button class="trans-toggle" type="button" @click="toggle">
      <span class="trans-toggle__caret" :class="{ open }">▸</span>
      数据透明对照<span class="trans-toggle__sub">(仅运营可见,不对外)</span>
    </button>

    <div v-if="open" class="trans-body">
      <div v-if="loading" class="trans-state">读取对照数据…</div>
      <div v-else-if="errMsg" class="trans-state err">{{ errMsg }}</div>
      <template v-else-if="data">
        <div class="trans-ratio">
          当前生效真假比例:<b>{{ data.ratio }}%</b>
          <span class="trans-legend">
            <i class="dot real"></i>纯真
            <i class="dot beautified"></i>美化
            <i class="dot fabricated"></i>虚构
            <i class="dot empty"></i>空
          </span>
        </div>

        <table class="trans-table">
          <thead>
            <tr><th>核心指标</th><th class="num">真实值</th><th class="num">展示值</th><th>类型</th></tr>
          </thead>
          <tbody>
            <tr v-for="m in data.metrics" :key="m.key">
              <td>{{ m.label }}</td>
              <td class="num">{{ fmtMetric(m, 'real') }}</td>
              <td class="num" :class="{ changed: m.type !== 'real' }">{{ fmtMetric(m, 'displayed') }}</td>
              <td><span class="tag" :class="m.type">{{ typeLabel(m.type) }}</span></td>
            </tr>
          </tbody>
        </table>

        <div class="trans-panels-title">各面板</div>
        <div class="trans-panels">
          <div v-for="p in data.panels" :key="p.key" class="trans-pcard">
            <div class="trans-pcard__h">
              <span class="trans-pcard__name">{{ p.label }}</span>
              <span class="tag" :class="p.type">{{ typeLabel(p.type) }}</span>
            </div>
            <div class="trans-pcard__note">{{ p.note }}</div>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import type { DashboardTransparency, TransparencyMetric } from '@/api/orgs'

const props = defineProps<{ loader: () => Promise<DashboardTransparency> }>()

const open = ref(false)
const loading = ref(false)
const errMsg = ref('')
const data = ref<DashboardTransparency | null>(null)
const COVERAGE_DISPLAY_MULTIPLIER = 50

async function toggle() {
  open.value = !open.value
  if (open.value && !data.value && !loading.value) await load()
}
async function load() {
  loading.value = true
  errMsg.value = ''
  try {
    data.value = await props.loader()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    errMsg.value = err?.response?.data?.error || '读取失败'
  } finally {
    loading.value = false
  }
}

function fmt(v: number, unit: string): string {
  if (unit === '%') return `${v}%`
  return Number.isInteger(v) ? String(v) : v.toFixed(2)
}
function scaledCoveredWords(v: number): number {
  if (!Number.isFinite(v) || v <= 0) return 0
  return Math.round(v * COVERAGE_DISPLAY_MULTIPLIER)
}
function fmtMetric(m: TransparencyMetric, field: 'real' | 'displayed'): string {
  const value = m.key === 'keywords_covered' ? scaledCoveredWords(m[field]) : m[field]
  return fmt(value, m.unit)
}
function typeLabel(t: string): string {
  return { real: '纯真', beautified: '美化', fabricated: '虚构', empty: '空' }[t] || t
}
</script>

<style scoped>
.trans-panel { margin-top: 8px; }
.trans-toggle {
  background: none; border: none; padding: 0; cursor: pointer;
  font-size: 13px; color: var(--g-text-2); display: inline-flex; align-items: center; gap: 6px;
}
.trans-toggle__caret { transition: transform 0.2s; display: inline-block; }
.trans-toggle__caret.open { transform: rotate(90deg); }
.trans-toggle__sub { color: var(--g-text-3); font-size: 12px; }
.trans-body { margin-top: 8px; border: 1px solid var(--g-border); border-radius: 8px; padding: 12px; background: var(--g-surface-inset); }
.trans-state { color: var(--g-text-3); font-size: 13px; }
.trans-state.err { color: #dc2626; }
.trans-ratio { font-size: 13px; color: var(--g-text-2); margin-bottom: 8px; display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.trans-legend { display: inline-flex; align-items: center; gap: 8px; color: var(--g-text-3); font-size: 12px; }
.trans-legend .dot { width: 9px; height: 9px; border-radius: 50%; display: inline-block; margin-right: 2px; }
.dot.real { background: #16a34a; }
.dot.beautified { background: #f59e0b; }
.dot.fabricated { background: #dc2626; }
.dot.empty { background: var(--g-text-5); }
.trans-table { width: 100%; border-collapse: collapse; font-size: 13px; }
.trans-table th, .trans-table td { padding: 5px 8px; border-bottom: 1px solid #eef0f3; text-align: left; }
.trans-table th { color: var(--g-text-3); font-weight: 500; }
.trans-table .num { text-align: right; font-variant-numeric: tabular-nums; }
.trans-table td.changed { color: #b45309; font-weight: 600; }
.tag { display: inline-block; padding: 0 7px; border-radius: 10px; font-size: 12px; line-height: 18px; }
.tag.real { background: #dcfce7; color: #15803d; }
.tag.beautified { background: #fef3c7; color: #b45309; }
.tag.fabricated { background: #fee2e2; color: #b91c1c; }
.tag.empty { background: var(--g-surface-inset); color: var(--g-text-3); }
.trans-panels-title { margin: 12px 0 6px; font-size: 12px; color: var(--g-text-3); }
.trans-panels { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.trans-pcard { border: 1px solid var(--g-border-light); border-radius: 6px; padding: 7px 9px; background: var(--g-surface-card); }
.trans-pcard__h { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.trans-pcard__name { font-size: 13px; color: var(--g-text-2); }
.trans-pcard__note { font-size: 12px; color: var(--g-text-3); margin-top: 3px; line-height: 1.4; }
@media (max-width: 640px) { .trans-panels { grid-template-columns: 1fr; } }
</style>
