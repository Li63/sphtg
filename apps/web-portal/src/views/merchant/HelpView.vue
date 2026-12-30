<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>帮助中心与快速排查清单</h2>
        <div class="page-subtitle">覆盖首次开户发布流程、素材匹配排查、实景直播开播检查与算力退回对账说明</div>
      </div>
    </div>

    <div class="grid-2">
      <div v-for="art in articles" :key="art.id" class="card">
        <div class="card-title">
          <span>{{ art.title }}</span>
          <span class="badge badge-red">{{ art.category }}</span>
        </div>
        <div style="white-space: pre-line; font-size: 13px; color: var(--text-secondary)">{{ art.content }}</div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '@/api/client'

const articles = ref<any[]>([])

onMounted(async () => {
  try {
    const res = await api.get('/api/v1/merchant/help/articles')
    articles.value = Array.isArray(res) ? res : res?.items || []
  } catch {
    articles.value = []
  }
})
</script>
