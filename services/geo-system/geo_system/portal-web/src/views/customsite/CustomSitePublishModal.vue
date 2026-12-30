<!--
  CustomSitePublishModal — 单篇 / 批量文章网站发布(手动入口)。

  选站点 → dispatch 建 pending 发布记录(免审免费)→ 对账循环异步 HTTP 直发;
  提交结果就地展示(新建 n 条 / 跳过原因),进度在「网站发布 → 发布记录」查看。
-->
<template>
  <a-modal
    :open="open"
    :title="isBatch ? '批量网站发布' : '网站发布'"
    width="560px"
    :confirm-loading="submitting"
    ok-text="发布"
    cancel-text="取消"
    @ok="onSubmit"
    @update:open="(v: boolean) => emit('update:open', v)"
  >
    <a-alert
      v-if="isBatch"
      type="info"
      show-icon
      class="mb-3"
      :message="`已选 ${batchIds.length} 篇文章，每篇在站群内仅匹配一个站点`"
    />

    <a-form layout="vertical">
      <a-form-item label="网站分类或自有网站" required>
        <CustomSiteSelect v-if="open" v-model:value="siteIds" manual @update:value="lastResult = null" />
      </a-form-item>
    </a-form>

    <a-alert
      v-if="lastResult"
      :type="lastResult.createdCount > 0 ? 'success' : 'warning'"
      show-icon
      class="mt-2"
      :message="`已加入发布队列 ${lastResult.createdCount} 条${lastResult.skipped.length ? `，跳过 ${lastResult.skipped.length} 条` : ''}`"
    >
      <template v-if="lastResult.skipped.length" #description>
        <div
          v-for="(sk, idx) in lastResult.skipped"
          :key="`${sk.article_id ?? 0}-${sk.site_id}-${idx}`"
          class="skip-line"
        >
          <template v-if="skipArticleLabel(sk)">《{{ skipArticleLabel(sk) }}》 · </template>
          {{ sk.site_name || `站点 #${sk.site_id}` }}：{{ (sk.reasons || []).join('；') }}
        </div>
      </template>
    </a-alert>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import CustomSiteSelect from './CustomSiteSelect.vue'
import { message } from 'ant-design-vue'
import { customSitesApi, type CustomSiteDispatchResult } from '@/api/customSites'

const props = defineProps<{
  open: boolean
  articleId?: number
  articleIds?: number[]
  articleTitles?: Record<number, string>
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'submitted'): void
}>()

const siteIds = ref<number[]>([])
const submitting = ref(false)
const lastResult = ref<{ createdCount: number; skipped: CustomSiteDispatchResult['skipped'] } | null>(null)

const isBatch = computed(() => (props.articleIds?.length ?? 0) > 0)
const batchIds = computed(() => props.articleIds ?? [])

function skipArticleLabel(sk: CustomSiteDispatchResult['skipped'][number]): string {
  if (sk.article_title) return sk.article_title
  if (sk.article_id && props.articleTitles?.[sk.article_id]) return props.articleTitles[sk.article_id]
  if (sk.article_id) return `文章 #${sk.article_id}`
  return ''
}

watch(() => props.open, () => {
  lastResult.value = null
  siteIds.value = []
})

async function onSubmit() {
  if (!siteIds.value.length) {
    message.warning('请选择网站分类或自有网站')
    return
  }
  if (!isBatch.value && !props.articleId) {
    message.warning('未选择要发布的文章')
    return
  }
  submitting.value = true
  try {
    const payload = isBatch.value
      ? { article_ids: batchIds.value, site_ids: siteIds.value }
      : { article_id: props.articleId, site_ids: siteIds.value }
    const { data } = await customSitesApi.dispatch(payload)
    lastResult.value = { createdCount: (data.created || []).length, skipped: data.skipped || [] }
    if (lastResult.value.createdCount > 0) {
      message.success(`已加入发布队列 ${lastResult.value.createdCount} 条，进度在「网站发布 → 发布记录」查看`)
      emit('submitted')
      // 全部成功且无跳过 → 直接收窗;有跳过则留窗展示原因。
      if (!lastResult.value.skipped.length) {
        emit('update:open', false)
      }
    }
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(msg || '提交失败')
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }
.mt-2 { margin-top: 8px; }
.hint { font-size: 12px; color: var(--g-text-4); margin-top: 4px; }
.empty-sites {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: 4px;
}
.go-sites-btn { padding: 0 4px; height: auto; }
.skip-line { font-size: 12px; }
</style>
