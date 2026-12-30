<template>
  <router-view />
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
