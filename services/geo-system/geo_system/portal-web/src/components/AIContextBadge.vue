<template>
  <!-- AI 上下文徽章
       展示当前企业资料 / 知识库的准备度,作为所有 AI 入口的"上下文可见度"组件。
       - 全部就绪:绿色徽章,鼠标悬停看到「AI 已基于:行业=xxx · 企业 Logo · 知识库 N 条」
       - 部分缺失:橙色提醒,点开 popover 看到缺啥 + 跳转去补
       不向用户暴露 LLM / 模型 / token 等技术细节。 -->
  <a-popover :overlay-class-name="'ai-ctx-popover'" trigger="hover">
    <template #content>
      <div class="ai-ctx-popover__inner">
        <div class="ai-ctx-popover__title">AI 已基于以下信息生成</div>
        <ul v-if="store.readyList.length" class="ai-ctx-popover__ready">
          <li v-for="(t, i) in store.readyList" :key="'r' + i">
            <i class="i-mdi-check-circle" />
            {{ t }}
          </li>
        </ul>
        <div v-else class="ai-ctx-popover__empty">
          企业资料和知识库都还没填,AI 只能基于通用模板生成,
          强烈建议先去补全。
        </div>

        <template v-if="store.gapList.length">
          <div class="ai-ctx-popover__gap-title">建议补全(可显著提升效果)</div>
          <ul class="ai-ctx-popover__gap">
            <li v-for="(g, i) in store.gapList" :key="'g' + i">
              <i class="i-mdi-alert-circle-outline" />
              <a @click="goto(g.route)">{{ g.label }} →</a>
            </li>
          </ul>
        </template>

        <div v-if="hint" class="ai-ctx-popover__hint">{{ hint }}</div>
      </div>
    </template>
    <span class="ai-ctx-badge" :class="{ 'ai-ctx-badge--warn': store.hasAnyGap, 'ai-ctx-badge--ok': !store.hasAnyGap && store.data }">
      <i :class="store.hasAnyGap ? 'i-mdi-alert-circle-outline' : 'i-mdi-creation'" />
      <span class="ai-ctx-badge__text">{{ summaryText }}</span>
    </span>
  </a-popover>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useAIReadinessStore } from '@/stores/aiReadiness'

const props = defineProps<{
  // hint:可选,挂载场景特有的补充提示,如"插图不带 Logo 是为避免广告化"
  hint?: string
  // scene:用于摘要文案,'image' = 生图场景(强调 Logo / 行业),'text' = 文案场景(强调知识库)
  scene?: 'image' | 'text'
}>()

const router = useRouter()
const store = useAIReadinessStore()
onMounted(() => { void store.ensureLoaded() })

// 摘要文案:鼠标不悬停也能一眼看到核心状态。
const summaryText = computed(() => {
  if (store.loading && !store.data) return 'AI 上下文加载中…'
  if (!store.data) return 'AI 上下文'
  const tip: string[] = []
  if (props.scene === 'image') {
    tip.push(store.data.has_logo ? '已带企业 Logo' : '缺企业 Logo')
    if (store.data.has_industry) tip.push('行业 ' + store.data.industry)
  } else {
    if (store.data.has_industry) tip.push('行业 ' + store.data.industry)
    tip.push(store.data.knowledge_items > 0 ? `知识库 ${store.data.knowledge_items} 条` : '无知识库')
  }
  return tip.join(' · ')
})

function goto(path: string) {
  router.push(path)
}
</script>

<style scoped>
.ai-ctx-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 99px;
  font-size: 12px;
  line-height: 1.5;
  background: var(--g-bg-subtle, #f1f5f9);
  color: var(--g-text-3, #64748b);
  cursor: default;
  transition: background-color .15s;
}
.ai-ctx-badge--ok {
  background: linear-gradient(135deg, #ecfdf5 0%, #e0f2fe 100%);
  color: #047857;
}
.ai-ctx-badge--warn {
  background: linear-gradient(135deg, #fffbeb 0%, #fef3c7 100%);
  color: #b45309;
}
.ai-ctx-badge__text {
  font-weight: 500;
}
</style>

<style>
/* popover 用 :overlay-class-name 注入,这里必须非 scoped 才能命中 */
.ai-ctx-popover .ant-popover-inner-content {
  max-width: 320px;
  padding: 14px 16px;
}
.ai-ctx-popover__title {
  font-weight: 600;
  margin-bottom: 8px;
  font-size: 13px;
}
.ai-ctx-popover__ready {
  list-style: none;
  margin: 0 0 12px 0;
  padding: 0;
}
.ai-ctx-popover__ready li {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  color: #047857;
  margin: 4px 0;
}
.ai-ctx-popover__empty {
  font-size: 12.5px;
  color: #b45309;
  background: #fffbeb;
  padding: 8px 10px;
  border-radius: 6px;
  margin-bottom: 10px;
}
.ai-ctx-popover__gap-title {
  font-size: 12px;
  font-weight: 600;
  color: #b45309;
  margin: 6px 0;
}
.ai-ctx-popover__gap {
  list-style: none;
  margin: 0;
  padding: 0;
}
.ai-ctx-popover__gap li {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  margin: 4px 0;
}
.ai-ctx-popover__gap a {
  color: #b45309;
  cursor: pointer;
}
.ai-ctx-popover__gap a:hover {
  text-decoration: underline;
}
.ai-ctx-popover__hint {
  margin-top: 10px;
  padding-top: 8px;
  border-top: 1px dashed var(--g-border-light, #e2e8f0);
  font-size: 11.5px;
  color: var(--g-text-3, #64748b);
  line-height: 1.55;
}
</style>
