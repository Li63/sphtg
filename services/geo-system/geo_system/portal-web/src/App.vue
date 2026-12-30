<template>
  <a-config-provider :locale="zhCN" :theme="theme">
    <router-view />
  </a-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRoute } from 'vue-router'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { useBrandingStore, DEFAULT_PRIMARY } from '@/stores/branding'

// 套牌:按访问域名解析代理品牌,驱动全站主题色与浏览器标题。
const branding = useBrandingStore()
const route = useRoute()
onMounted(async () => {
  await branding.load()
  // 首屏路由在 branding 异步加载前已完成导航；加载后按当前路由重算一次标题，
  // 避免 App 仅写品牌名覆盖 router.afterEach 已设置的页面标题。
  if (typeof route.meta.title === 'string') {
    const title = typeof route.meta.portalNavKey === 'string'
      ? branding.navName(route.meta.portalNavKey, route.meta.title)
      : route.meta.title
    document.title = `${title} · ${branding.displayName()}`
  } else {
    document.title = branding.displayName()
  }
})

// AntDV 主题:主色取代理品牌色,未命中则用平台默认(深空商务蓝)。
const theme = computed(() => ({
  token: {
    colorPrimary: branding.primaryColor || DEFAULT_PRIMARY,
    colorInfo: '#0284c7',
    colorSuccess: '#0d9488',
    colorWarning: '#d97706',
    colorError: '#dc2626',
    borderRadius: 10,
    borderRadiusLG: 14,
    borderRadiusSM: 6,
    fontFamily:
      "'Inter', 'PingFang SC', 'HarmonyOS Sans', -apple-system, BlinkMacSystemFont, 'Segoe UI', 'Microsoft YaHei', sans-serif",
  },
}))
</script>
