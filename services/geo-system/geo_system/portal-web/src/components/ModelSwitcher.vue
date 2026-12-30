<template>
  <!-- 企业 LLM 模型切换器(顶栏公告按钮旁)。仅作用于内容生成类 AI(文章/标题/AI 客服等);
       AI 测评抓真站,不受此影响。取不到模型列表(如节点暂连不上中心)时整体隐藏。 -->
  <a-dropdown v-if="models.length > 0" placement="bottomRight" trigger="click">
    <a-tooltip title="切换内容生成使用的 AI 模型">
      <a-button type="text" class="model-btn" :loading="switching">
        <RobotOutlined />
        <span class="model-name">{{ currentLabel }}</span>
        <DownOutlined class="model-caret" />
      </a-button>
    </a-tooltip>
    <template #overlay>
      <a-menu :selected-keys="[String(currentId)]" @click="onSelect">
        <a-menu-item key="0">
          <span class="mi-name">平台默认</span>
          <span class="mi-sub">按优先级自动</span>
        </a-menu-item>
        <a-menu-divider />
        <!-- 门户(企业客户)端绝不展示底层模型技术 id(m.model),只展示平台中性友好名 m.name。
             见 [[feedback_no_model_token_exposure]]:portal-web 任何页面不得露出 LLM 内部技术细节。 -->
        <a-menu-item v-for="m in models" :key="String(m.id)">
          <span class="mi-name">{{ m.name }}</span>
        </a-menu-item>
      </a-menu>
    </template>
  </a-dropdown>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { RobotOutlined, DownOutlined } from '@ant-design/icons-vue'
import { orgApi, type LLMModelOption } from '@/api/org'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const models = ref<LLMModelOption[]>([])
const switching = ref(false)

const currentId = computed(() => authStore.tenant?.llm_provider_id ?? 0)
const currentLabel = computed(() => {
  if (currentId.value === 0) return '默认模型'
  return models.value.find((m) => m.id === currentId.value)?.name || '默认模型'
})

onMounted(async () => {
  try {
    const { data } = await orgApi.llmModels()
    models.value = data.items || []
  } catch {
    // 静默:取不到模型列表(如节点暂连不上中心)时隐藏切换器,不打扰用户
  }
})

async function onSelect({ key }: { key: string }) {
  const id = Number(key)
  if (id === currentId.value) return
  switching.value = true
  try {
    await orgApi.setLLMModel(id)
    if (authStore.tenant) authStore.tenant.llm_provider_id = id
    const name = id === 0 ? '平台默认' : models.value.find((m) => m.id === id)?.name || ''
    message.success(`已切换 AI 模型:${name}`)
  } catch {
    message.error('切换模型失败,请重试')
  } finally {
    switching.value = false
  }
}
</script>

<style scoped>
.model-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.model-name {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.model-caret {
  font-size: 10px;
  opacity: 0.6;
}
.mi-name {
  font-weight: 500;
}
.mi-sub {
  margin-left: 8px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
</style>
