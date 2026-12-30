<!--
  StageStacked 各平台 × 三阶段(评估/质疑/决策)堆叠柱(纯 CSS)。

  每个平台一行,3 个堆叠段表示三阶段的"品牌曝光数 / 该阶段总询问数"。
  设计:左侧标平台,中间宽 bar 各阶段段长按询问数比例,顶部 legend。
-->
<template>
  <div class="ss-wrap">
    <div class="legend">
      <span><i class="dot" style="background: #10b981"></i>评估期 · 品牌出现率</span>
      <span><i class="dot" style="background: #f59e0b"></i>质疑期 · 品牌出现率</span>
      <span><i class="dot" style="background: #7c3aed"></i>决策期 · 品牌出现率</span>
    </div>
    <div v-for="row in data" :key="row.platform" class="ss-row">
      <div class="ss-name"><PlatformChip :code="row.platform" /></div>
      <div class="ss-stack">
        <div
          v-for="s in row.stages"
          :key="s.stage"
          class="ss-seg"
          :class="`ss-seg--${s.stage}`"
          :style="{ flex: Math.max(1, s.total_queries) }"
          :title="`${stageLabel(s.stage)}:品牌出现 ${s.brand_hits} / ${s.total_queries} 次`"
        >
          <div
            class="ss-fill"
            :style="{
              width: s.total_queries > 0 ? `${(s.brand_hits / s.total_queries) * 100}%` : '0%',
            }"
          />
          <span class="ss-label">{{ stageLabel(s.stage) }} {{ s.brand_hits }}/{{ s.total_queries }}</span>
        </div>
      </div>
    </div>
    <a-empty v-if="data.length === 0" description="暂无阶段数据" />
  </div>
</template>

<script setup lang="ts">
import type { PlatformStageReport } from '@/api/metric'
import PlatformChip from '@/components/PlatformChip.vue'

defineProps<{ data: PlatformStageReport[] }>()

function stageLabel(stage: string) {
  return { evaluation: '评估', questioning: '质疑', decision: '决策' }[stage] || stage
}
</script>

<style scoped>
.ss-wrap {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.legend {
  display: flex;
  flex-wrap: wrap;
  gap: var(--g-space-4);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.dot {
  display: inline-block;
  width: 10px;
  height: 10px;
  border-radius: 50%;
  margin-right: 4px;
  vertical-align: middle;
}
.ss-row {
  display: grid;
  grid-template-columns: 110px 1fr;
  align-items: center;
  gap: var(--g-space-3);
}
.ss-name {
  font-weight: var(--g-fw-medium);
  font-size: var(--g-fs-sm);
}
.ss-stack {
  display: flex;
  gap: 4px;
  height: 38px;
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-md);
  overflow: hidden;
}
.ss-seg {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
}
.ss-seg--evaluation .ss-fill { background: #10b981; }
.ss-seg--questioning .ss-fill { background: #f59e0b; }
.ss-seg--decision .ss-fill { background: #7c3aed; }
.ss-fill {
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  opacity: 0.45;
  transition: width 0.4s ease;
}
.ss-label {
  position: relative;
  z-index: 1;
  color: #0f172a;
  font-size: 11px;
  font-weight: var(--g-fw-medium);
  padding: 0 6px;
  white-space: nowrap;
}
</style>
