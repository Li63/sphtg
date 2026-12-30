<!--
  ReviewScopeSelect 超管审核页通用「审核范围」选择器。
  值语义(透传给后端 owner 参数):
    'direct' → 我的直属客户(默认);'all' → 全部;数字字符串 → 指定代理(代为审核)。
  挂载时拉取代理列表填充下拉。各审核页 v-model 绑定 owner,@change 触发重新加载。

  独立节点(node)形态:节点没有下级代理体系,旗下企业一律锚定到本节点所属代理
  (parent_agent_id = nodeAgentID,非 0),故 owner='direct'(过滤 parent_agent_id=0)会查空。
  因此节点上不拉代理列表(/admin/agents 中心专属,节点 404)、不显示下拉,统一用 owner='all'
  (节点本地只有本节点的企业,'all' 即本节点全部客户)。
-->
<template>
  <a-select
    v-if="!srv.isNode"
    :value="modelValue"
    :options="options"
    :loading="loading"
    show-search
    option-filter-prop="label"
    style="min-width: 220px"
    @change="onChange"
  />
  <a-tag v-else color="default">本节点全部客户</a-tag>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { agentsApi, type Agent } from '@/api/agents'
import { useServerStore } from '@/stores/server'

const props = defineProps<{ modelValue: string }>()
const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
  (e: 'change', v: string): void
}>()

const srv = useServerStore()
const agents = ref<Agent[]>([])
const loading = ref(false)

const options = computed(() => [
  { label: '我的直属客户', value: 'direct' },
  { label: '全部(含代理客户)', value: 'all' },
  ...agents.value.map((a) => ({ label: `代理:${a.display_name || a.name}`, value: String(a.id) })),
])

function onChange(v: string) {
  emit('update:modelValue', v)
  emit('change', v)
}

async function load() {
  loading.value = true
  try {
    const { data } = await agentsApi.list({ page_size: 200 })
    agents.value = data.items || []
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  if (srv.isNode) {
    // 节点:统一用 'all'。仅在挂载时同步默认值给父级(只 update:modelValue,不触发 change,
    // 由父级自身 onMounted 的首次 reload 直接用 'all',避免重复请求)。子组件先于父组件 mounted,
    // 故父级 reload 时 owner 已是 'all'。
    if (props.modelValue !== 'all') emit('update:modelValue', 'all')
    return
  }
  load()
})
</script>
