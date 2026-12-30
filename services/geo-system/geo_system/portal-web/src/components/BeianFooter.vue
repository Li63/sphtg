<!-- BeianFooter 备案号页脚:ICP + 公安网备(带警徽图标)。
     号文字 + 链接由调用方(来自 branding store 的 host 解析结果)传入;
     两个号都空时整块不渲染。链接为空(号缺数字)时降级为纯文字。 -->
<template>
  <div v-if="icp || gongan" class="beian-footer">
    <template v-if="icp">
      <a v-if="icpLink" class="beian-item" :href="icpLink" target="_blank" rel="noopener nofollow">{{ icp }}</a>
      <span v-else class="beian-item">{{ icp }}</span>
    </template>
    <template v-if="gongan">
      <a v-if="gonganLink" class="beian-item beian-gongan" :href="gonganLink" target="_blank" rel="noopener nofollow">
        <img class="beian-badge" :src="ghsUrl" width="14" height="14" alt="公安备案" loading="lazy" decoding="async" />
        <span>{{ gongan }}</span>
      </a>
      <span v-else class="beian-item beian-gongan">
        <img class="beian-badge" :src="ghsUrl" width="14" height="14" alt="公安备案" loading="lazy" decoding="async" />
        <span>{{ gongan }}</span>
      </span>
    </template>
  </div>
</template>

<script setup lang="ts">
import ghsUrl from '@/assets/ghs.png'

defineProps<{
  icp?: string
  icpLink?: string
  gongan?: string
  gonganLink?: string
}>()
</script>

<style scoped>
.beian-footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 6px 18px;
  font-size: 12px;
  color: var(--g-text-4, #94a3b8);
  line-height: 1.6;
}
.beian-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--g-text-4, #94a3b8);
  text-decoration: none;
}
a.beian-item:hover {
  color: var(--g-primary, var(--ant-color-primary, #1e40af));
}
.beian-badge {
  flex-shrink: 0;
  vertical-align: middle;
}
</style>
