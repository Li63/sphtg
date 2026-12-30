<template>
  <a-config-provider :locale="zhCN" :theme="theme">
    <router-view />
  </a-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { useBrandingStore } from '@/stores/branding'

// 主色支持白标:套牌代理在自有域名下看到自己的主色;取不到回落中性默认色(非品牌)。
const branding = useBrandingStore()

const theme = computed(() => ({
  token: {
    colorPrimary: branding.themePrimary,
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

// 按当前 host 解析品牌(登录页与整体主题基线);登录后 MainLayout 会再拉代理自有品牌覆盖。
onMounted(() => branding.loadPublic())
</script>
