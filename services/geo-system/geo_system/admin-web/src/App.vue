<template>
  <a-config-provider :locale="zhCN" :theme="theme">
    <router-view />
  </a-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { useBrandingStore } from '@/stores/branding'
import { applyDocTitle } from '@/router'

// 白标:启动即按访问 host 运行期解析品牌(名称/Logo)与备案,供登录页/侧栏/标题/页脚展示。
// node 节点复用同一份 dist 时,此处解析到的是该节点自己的品牌(本机 systemsettings)。
const branding = useBrandingStore()
onMounted(async () => {
  await branding.loadPublic()
  // 品牌解析完成后按当前路由重算一次标题(afterEach 仅导航时触发,首屏解析滞后于首次导航)。
  applyDocTitle()
})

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
</script>
