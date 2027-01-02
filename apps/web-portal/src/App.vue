<template>
  <!-- 团购切换商家时重建页面，清空上一家的购物车、预约表单和会员视图。 -->
  <router-view :key="$route.meta.h5Mode === 'group-buy' ? $route.path : undefined" />
  <div class="toast-stack">
    <div v-for="t in session.toasts" :key="t.id" class="toast-item" :class="t.kind">
      {{ t.message }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted } from 'vue'
import { loadBrandConfig, session } from '@/store/session'

onMounted(() => {
  loadBrandConfig()
})
</script>
