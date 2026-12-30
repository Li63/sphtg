<template>
  <div>
    <a-alert v-if="failed" type="error" message="加载网站分类失败，请重新打开后重试。" />
    <a-spin v-else-if="loading" size="small" />
    <template v-else>
      <a-radio-group v-if="platform && sites.length" :value="mode" button-style="solid"
        style="margin-bottom: 12px" @change="switchMode($event.target.value)">
        <a-radio-button value="cluster">城市行业站群</a-radio-button>
        <a-radio-button value="own">自有网站</a-radio-button>
      </a-radio-group>
      <template v-if="platform && mode === 'cluster'">
        <a-select :value="value?.[0]" :options="categoryOptions" placeholder="选择网站分类或智能匹配"
          show-search option-filter-prop="label" allow-clear style="width: 100%"
          @change="chooseCategory" />
        <div class="cs-note">每篇只发一个站。选“智能匹配”可逐篇判断行业。{{ platform.environment === 'production' ? '提交后自动公开发布。' : '仅生成本地预览。' }}</div>
      </template>
      <a-select v-else-if="sites.length" :value="value" mode="multiple" :options="options"
        placeholder="选择自有网站（可多选）" style="width: 100%"
        @update:value="(v: number[]) => emit('update:value', v)" />
      <div v-else class="cs-note">暂无可用网站，请到「网站发布」配置。</div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { customSitesApi, type CustomSite, type ClusterPlatform } from '@/api/customSites'

const props = defineProps<{ value: number[]; manual?: boolean }>()
const emit = defineEmits<{ (e: 'update:value', v: number[]): void }>()
const sites = ref<CustomSite[]>([])
const platform = ref<ClusterPlatform>()
const mode = ref<'cluster' | 'own'>('cluster')
const loading = ref(true)
const failed = ref(false)
const options = computed(() => sites.value.map(s => ({ value: s.id, label: s.name + (s.enabled === 1 ? '' : '（已停用）') })))
const categoryOptions = computed(() => platform.value?.categories.map(c => ({value:c.id,label:c.name})) || [])

function chooseCategory(id?: number) {
  emit('update:value', id ? [id] : [])
}
function switchMode(next: 'cluster' | 'own') {
  mode.value = next
  chooseCategory(next === 'cluster' ? platform.value?.preference.category_id : undefined)
}
onMounted(async () => {
  try {
    const { data } = await customSitesApi.list()
    platform.value = data.cluster || undefined
    sites.value = (data.items || []).filter(s => !props.manual || s.enabled === 1)
    const current = props.value?.[0]
    if (current) {
      mode.value = categoryOptions.value.some(c => c.value === current) ? 'cluster' : 'own'
    } else if (platform.value) {
      chooseCategory(platform.value.preference.category_id)
    } else {
      mode.value = 'own'
    }
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
})
</script>

<style scoped>
.cs-note { margin-top: 6px; font-size: var(--g-fs-sm, 12px); color: var(--g-text-3, #666); }
</style>
