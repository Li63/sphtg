<template>
  <div class="ag">
    <div v-for="it in items" :key="it.query_id" class="ag-cell">
      <div class="ag-head">
        <span class="ag-platform">{{ platformName(it.platform) }}</span>
        <a-tag v-if="showMention && it.status === 'done'" :color="it.mentioned ? 'success' : 'default'" class="ag-tag">
          {{ it.mentioned ? '✓ 提及品牌' : '未提及' }}
        </a-tag>
        <template v-if="!showMention">
          <a-tag v-for="m in it.strong || []" :key="'s' + m" color="red" class="ag-tag">{{ m }}</a-tag>
          <a-tag v-for="m in it.mild || []" :key="'m' + m" color="orange" class="ag-tag">{{ m }}</a-tag>
          <a-tag v-if="it.status === 'done' && !(it.strong?.length || it.mild?.length)" color="green" class="ag-tag">未见负面</a-tag>
        </template>
        <a-tag v-if="it.status === 'failed'" color="red" class="ag-tag">抓取失败</a-tag>
        <a-tag v-else-if="it.status !== 'done'" color="blue" class="ag-tag">{{ it.status }}</a-tag>
      </div>

      <div v-if="it.screenshot_file" class="ag-shot">
        <a-image
          :src="shotURL(it)"
          :preview="{ maskClassName: 'ag-shot-mask' }"
          :fallback="FALLBACK_IMG"
          height="120px"
          width="100%"
        />
      </div>

      <!-- 回答正文:默认折叠 6 行,点展开;品牌名黄底高亮 -->
      <div v-if="it.response_text" class="ag-resp">
        <div class="ag-resp-body" :class="{ 'ag-resp-clamp': !expanded.has(it.query_id) }" v-html="respHTML(it)"></div>
        <div class="ag-resp-ops">
          <a v-if="overflows(it)" @click="toggle(it.query_id)">{{ expanded.has(it.query_id) ? '收起' : '展开全文' }}</a>
          <a v-if="it.share_url" :href="it.share_url" target="_blank" rel="noopener noreferrer">原对话 ↗</a>
        </div>
      </div>
      <div v-else-if="it.error" class="ag-err">{{ it.error }}</div>
      <div v-else-if="it.status !== 'done'" class="ag-err">等待执行…</div>
    </div>
  </div>
</template>

<script setup lang="ts">
// 两轨共用的「一问 × 各平台」对照网格:截图缩略(点开大图)+ 回答全文(折叠/展开)+
// 提及徽章(曝光轨)或负面标记(口碑轨)+ 原对话外链。截图经 metric-ops 端点 cookie 鉴权。
import { reactive } from 'vue'
import { highlightBrandBlocks } from './mdRender'

export interface AnswerItem {
  query_id: number
  platform: string
  status: string
  mentioned?: boolean
  strong?: string[]
  mild?: string[]
  response_text?: string
  screenshot_file?: string
  share_url?: string
  error?: string
}

const props = defineProps<{
  items: AnswerItem[]
  brand: string
  /** true=曝光轨(显示提及徽章);false=口碑轨(显示负面标记) */
  showMention: boolean
  /** 截图 URL 生成器(两轨任务 id 不同,由父组件闭包传入) */
  shotUrlOf: (it: AnswerItem) => string
  platformName: (code: string) => string
}>()

// 1x1 透明兜底,避免截图被清理后出裂图。
const FALLBACK_IMG =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII='

const expanded = reactive(new Set<number>())
function toggle(id: number) {
  if (expanded.has(id)) expanded.delete(id)
  else expanded.add(id)
}
// 粗略溢出判断:超过 ~160 字或 6 行才显示「展开全文」。
function overflows(it: AnswerItem): boolean {
  const t = it.response_text || ''
  return t.length > 160 || t.split('\n').length > 6
}
function respHTML(it: AnswerItem): string {
  return highlightBrandBlocks(it.response_text || '', props.brand)
}
function shotURL(it: AnswerItem): string {
  return props.shotUrlOf(it)
}
</script>

<style scoped>
.ag {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 12px;
}
.ag-cell {
  border: 1px solid var(--g-border-2, #eef1f6);
  border-radius: 10px;
  padding: 12px;
  background: var(--g-bg-1, #fff);
  min-width: 0;
}
.ag-head {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
  margin-bottom: 8px;
}
.ag-platform {
  font-weight: 600;
  color: var(--g-primary, #2f54eb);
  font-size: 13px;
  margin-right: 4px;
}
.ag-tag {
  margin-inline-end: 0;
}
.ag-shot {
  margin-bottom: 8px;
  border-radius: 6px;
  overflow: hidden;
  border: 1px solid var(--g-border-2, #eef1f6);
  background: var(--g-bg-2, #f8fafc);
}
.ag-shot :deep(.ant-image) {
  width: 100%;
}
.ag-shot :deep(.ant-image-img) {
  object-fit: cover;
  object-position: top;
}
.ag-resp-body {
  font-size: 12.5px;
  line-height: 1.7;
  color: var(--g-text-2, #64748b);
  word-break: break-word;
}
.ag-resp-body :deep(p) {
  margin: 0 0 6px;
}
.ag-resp-clamp {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 6;
  overflow: hidden;
}
.ag-resp-body :deep(mark.gc-hl) {
  background: #fef08a;
  color: #713f12;
  font-weight: 600;
  padding: 0 2px;
  border-radius: 2px;
}
.ag-resp-ops {
  margin-top: 6px;
  display: flex;
  gap: 14px;
  font-size: 12px;
}
.ag-err {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
</style>
