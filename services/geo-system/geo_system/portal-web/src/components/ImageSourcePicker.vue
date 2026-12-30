<template>
  <div class="img-source">
    <!-- 企业未开通 AI 生图(默认关闭)时:不渲染来源单选,只剩图库分类选择(来源被强制为 gallery) -->
    <a-radio-group v-if="aiAllowed" v-model:value="source" size="small" button-style="solid">
      <a-radio-button value="ai">AI 生成</a-radio-button>
      <a-radio-button value="gallery">图库选图</a-radio-button>
    </a-radio-group>
    <a-select
      v-if="source === 'gallery'"
      v-model:value="categoryId"
      size="small"
      class="img-source__cat"
      placeholder="选择图库分类"
    >
      <a-select-option v-for="cat in categories" :key="cat.id" :value="cat.id">
        {{ cat.name }}（{{ cat.image_count }} 张）
      </a-select-option>
    </a-select>
    <span v-if="source === 'gallery'" class="img-source__hint">
      按文章主题智能选图(已标注图片优先语义匹配),不足时随机;请先确保分类里已上传图片
    </span>
  </div>
</template>

<script setup lang="ts">
// 配图来源选择器:AI 生成 / 从某图库分类随机选图。封面与正文插图各用一个,可独立选择。
// 企业级「AI 生图」开关(image_gen_enabled,默认关闭)关闭时:隐藏「AI 生成」选项并把
// 当前值强制回落 'gallery',使所有生成表单(单篇/批量/自动任务)只剩图库选图。
import { computed, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import type { ImageCategory } from '@/api/gallery'

const source = defineModel<'ai' | 'gallery'>('source', { default: 'ai' })
const categoryId = defineModel<number>('categoryId', { default: 0 })
defineProps<{ categories: ImageCategory[] }>()

const authStore = useAuthStore()
const aiAllowed = computed(() => authStore.imageGenEnabled)

// 开关关闭时兜底纠偏:表单默认值/历史模板回填可能是 'ai',立即翻回 'gallery'。
watch(
  [aiAllowed, source],
  ([allowed, cur]) => {
    if (!allowed && cur === 'ai') source.value = 'gallery'
  },
  { immediate: true },
)
</script>

<style scoped>
.img-source {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 8px;
}
.img-source__cat { min-width: 200px; }
.img-source__hint { font-size: 12px; color: var(--g-text-3, #94a3b8); }
@media (max-width: 480px) {
  .img-source { align-items: stretch; flex-direction: column; }
  .img-source__cat { width: 100%; min-width: 0; }
}
</style>
