<!-- PlatformChip.vue 统一的「AI 平台」小标:品牌色图标徽标 + 显示名。看板报告与 AI 测评各视图复用。
     传 code(后端 platform_code)即可;图标/品牌色/显示名来自 @/utils/aiPlatform。无图标的平台回退为品牌色块。 -->
<template>
  <span class="pchip">
    <span class="pchip-ic" :style="{ background: platformColor(code) }">
      <img v-if="platformIcon(code)" :src="platformIcon(code)" :alt="platformName(code)" />
    </span>
    <span v-if="!iconOnly" class="pchip-n">{{ label || platformName(code) }}</span>
  </span>
</template>

<script setup lang="ts">
import { platformIcon, platformColor, platformName } from '@/utils/aiPlatform'
defineProps<{ code: string; label?: string; iconOnly?: boolean }>()
</script>

<style scoped>
.pchip { display: inline-flex; align-items: center; gap: 6px; font-size: 12px; vertical-align: middle; }
.pchip-ic { width: 18px; height: 18px; border-radius: 5px; display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; box-shadow: inset 0 0 0 1px rgba(0, 0, 0, 0.1); }
.pchip-ic img { width: 12px; height: 12px; object-fit: contain; }
.pchip-n { white-space: nowrap; }
</style>
