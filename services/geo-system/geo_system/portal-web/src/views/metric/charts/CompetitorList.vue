<!--
  CompetitorList 竞品列表 + 占比条 + 正负面占比。
  分页:竞品数多时整页会被撑得很长(用户报障"竞品格局缺少翻页")。默认每页 PAGE_SIZE 条,
  超出则显示页码控制 + 计数,把报告页高度控制在固定一屏内。
-->
<template>
  <div v-if="sorted.length > 0" class="comp-wrap">
    <div class="comp-list">
      <div v-for="(c, i) in pageRows" :key="c.name" class="comp-row">
        <div class="comp-rank">#{{ pageStart + i + 1 }}</div>
        <div class="comp-name" :title="c.name">{{ c.name }}</div>
        <div class="comp-share">
          <div class="share-bar">
            <div class="share-fill" :style="{ width: `${Math.round(c.share * 100)}%` }" />
          </div>
          <span class="share-num">{{ Math.round(c.share * 100) }}%</span>
        </div>
        <div class="comp-meta">
          <a-tag color="green" v-if="c.positive > 0">正面 {{ c.positive }}</a-tag>
          <a-tag color="red" v-if="c.negative > 0">负面 {{ c.negative }}</a-tag>
          <span class="text-gray-400">提及 {{ c.mention_count }} 次</span>
        </div>
      </div>
    </div>
    <div v-if="totalPages > 1" class="comp-pager">
      <button class="pager-btn" :disabled="page === 0" @click="prev" aria-label="上一页">‹</button>
      <span class="pager-info">{{ page + 1 }} / {{ totalPages }}　·　共 {{ sorted.length }} 个竞品</span>
      <button class="pager-btn" :disabled="page >= totalPages - 1" @click="next" aria-label="下一页">›</button>
    </div>
  </div>
  <a-empty v-else description="未识别到明显竞品" />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { CompetitorView } from '@/api/metric'

const PAGE_SIZE = 6

const props = defineProps<{ data: CompetitorView[] }>()
const sorted = computed(() =>
  props.data.slice().sort((a, b) => b.mention_count - a.mention_count),
)

const page = ref(0)
const totalPages = computed(() => Math.max(1, Math.ceil(sorted.value.length / PAGE_SIZE)))
const pageStart = computed(() => page.value * PAGE_SIZE)
const pageRows = computed(() => sorted.value.slice(pageStart.value, pageStart.value + PAGE_SIZE))

// 数据更新(切换任务)后无条件重置到第一页。监听 props.data 引用而非 .length ——
// 否则新旧任务竞品数恰好相同时 watch 不触发,会停在上一任务的「第 2 页」展示错位数据。
watch(
  () => props.data,
  () => { page.value = 0 },
)

function prev() {
  if (page.value > 0) page.value -= 1
}
function next() {
  if (page.value < totalPages.value - 1) page.value += 1
}
</script>

<style scoped>
.comp-wrap {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.comp-list {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-3);
}
.comp-row {
  display: grid;
  grid-template-columns: 40px 160px 1fr auto;
  align-items: center;
  gap: var(--g-space-3);
  padding: var(--g-space-2) 0;
  border-bottom: 1px dashed var(--g-border-light);
}
.comp-row:last-child {
  border-bottom: none;
}
.comp-rank {
  color: var(--g-text-3);
  font-weight: var(--g-fw-bold);
  font-variant-numeric: tabular-nums;
}
.comp-name {
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.comp-share {
  display: flex;
  align-items: center;
  gap: var(--g-space-2);
}
.share-bar {
  flex: 1;
  height: 8px;
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-pill);
  overflow: hidden;
}
.share-fill {
  height: 100%;
  background: linear-gradient(90deg, #fb923c 0%, #ea580c 100%);
}
.share-num {
  font-variant-numeric: tabular-nums;
  color: var(--g-text-2);
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-semibold);
}
.comp-meta {
  display: inline-flex;
  align-items: center;
  gap: var(--g-space-2);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.comp-pager {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--g-space-3);
  padding-top: var(--g-space-2);
  border-top: 1px solid var(--g-border-light);
}
.pager-btn {
  width: 28px;
  height: 28px;
  border: 1px solid var(--g-border);
  border-radius: var(--g-radius-md);
  background: var(--g-bg-card);
  color: var(--g-text-2);
  font-size: var(--g-fs-md);
  line-height: 1;
  cursor: pointer;
  transition: all var(--g-trans-fast);
}
.pager-btn:hover:not(:disabled) {
  border-color: var(--g-primary);
  color: var(--g-primary);
}
.pager-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
.pager-info {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  font-variant-numeric: tabular-nums;
}
</style>
