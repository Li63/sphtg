<template>
  <div v-if="address" class="website-link">
    <a :href="address" :title="address" target="_blank" rel="noopener noreferrer" class="website-url">
      {{ compact ? (preview ? '查看预览' : '访问原文') : address }}
    </a>
    <a-button type="link" size="small" @click="copyLinkText(address)">{{ preview ? '复制预览链接' : '复制发布链接' }}</a-button>
  </div>
  <span v-else-if="isWaiting(item)" class="website-note">发布中，完成后自动显示链接</span>
  <span v-else-if="item.status === 'success'" class="website-note">站点未返回可访问的链接</span>
  <span v-else class="website-note">发布失败</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ArticleWebsiteLink, CustomSiteRecord } from '@/api/customSites'
import { copyLinkText, isPreview, isWaiting, linkAddress } from './websiteLinks'

const props = defineProps<{ item: ArticleWebsiteLink | CustomSiteRecord; compact?: boolean }>()
const address = computed(() => linkAddress(props.item))
const preview = computed(() => isPreview(props.item))
</script>

<style scoped>
.website-link { display: flex; align-items: center; flex-wrap: wrap; gap: 2px 6px; font-size: 13px; }
.website-url { color: var(--ant-primary-color, #1677ff); text-decoration: underline; text-underline-offset: 3px; overflow-wrap: anywhere; min-width: 0; max-width: 100%; }
.website-note { color: var(--g-text-3, #666); font-size: 12px; }
</style>
