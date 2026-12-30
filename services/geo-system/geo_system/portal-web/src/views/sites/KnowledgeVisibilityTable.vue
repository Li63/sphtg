<template>
  <div>
    <a-spin :spinning="loading">
      <a-empty v-if="!items.length" description="还没有知识库内容。先在「02 创作准备 → 企业知识库」上传文档" />
      <a-table v-else :columns="columns" :data-source="items" :pagination="kPagination" row-key="id" size="small">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'visibility'">
            <a-switch
              :checked="!!localFlags[record.id]"
              :loading="!!busy[record.id]"
              @change="(v: boolean) => toggle(record.id, v)"
            />
            <span class="text-xs text-gray-400 ml-2">{{ localFlags[record.id] ? 'AI 客服可引用' : '仅内部使用' }}</span>
          </template>
        </template>
      </a-table>
    </a-spin>
    <div class="text-xs text-gray-400 mt-2">
      切换为「允许引用」后,AI 客服会把该文档全部 chunk 标为 site_public,可被检索并放进回答上下文。
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import http from '@/api/client'

defineProps<{ tenantId: number }>()

interface KItem { id: number; seq_no?: number; title: string; status?: string; visibility?: 'site_public' | 'internal_only' }

const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '文档名', dataIndex: 'title', key: 'title' },
  { title: '允许客服引用', key: 'visibility', width: 220 },
]

const items = ref<KItem[]>([])
const loading = ref(false)
const localFlags = reactive<Record<number, boolean>>({}) // 本地记忆每个 item 的开关状态
const busy = reactive<Record<number, boolean>>({})
// 知识文档可见性列表服务端分页:此前 :pagination="false" 写死 page_size:100 → 文档超 100 的企业
// 无法管理其余文档的可见性(直接影响 AI 客服检索范围)。后端 /portal/knowledge 已回传 total。
const K_PAGE_SIZE = 20
const kPage = ref(1)
const kTotal = ref(0)
const kPagination = computed(() => ({
  current: kPage.value,
  pageSize: K_PAGE_SIZE,
  total: kTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 篇`,
  onChange: (p: number) => { kPage.value = p; reload() },
}))

async function reload() {
  loading.value = true
  try {
    const { data } = await http.get<{ items: KItem[]; total?: number }>('/api/v1/portal/knowledge', {
      params: { page: kPage.value, page_size: K_PAGE_SIZE },
    })
    items.value = data.items || []
    kTotal.value = data.total ?? items.value.length
    // 用后端聚合的 visibility 回显开关状态,避免刷新页面后丢失已开启的选项。
    for (const it of items.value) {
      localFlags[it.id] = it.visibility === 'site_public'
    }
    if (items.value.length === 0 && kPage.value > 1) {
      kPage.value -= 1
      await reload()
    }
  } finally {
    loading.value = false
  }
}

async function toggle(id: number, v: boolean) {
  busy[id] = true
  try {
    await http.patch(`/api/v1/portal/knowledge/${id}/visibility`, {
      visibility: v ? 'site_public' : 'internal_only',
    })
    localFlags[id] = v
    message.success(v ? '已允许 AI 客服引用' : '已设为仅内部使用')
  } finally {
    busy[id] = false
  }
}

onMounted(reload)
</script>
