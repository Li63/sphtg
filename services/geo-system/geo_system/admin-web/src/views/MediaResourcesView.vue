<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="COMMERCIAL CATALOG"
      title="媒体资源价目"
      :subtitle="
        srv.isNode
          ? '查看媒体资源,以及你作为代理的进货价(成本)与对客户的报价'
          : '查看当前已同步的媒体资源,以及不同角色对应的价格(平台成本 / 直客价 / 代理进货价)'
      "
    />

    <SectionCard>
      <template #actions>
        <a-select
          v-if="!srv.isNode"
          v-model:value="providerId"
          placeholder="媒体平台"
          style="width: 150px"
          :options="providers.map((p) => ({ value: p.id, label: p.name }))"
          @change="onProviderChange"
        />
        <a-input
          v-model:value="filter.keyword"
          placeholder="媒体名称"
          allow-clear
          style="width: 200px"
          @press-enter="onSearch"
        />
        <a-select
          v-model:value="filter.area"
          allow-clear
          placeholder="地区"
          style="width: 130px"
          :options="facetOptions.area"
        />
        <a-select
          v-model:value="filter.category"
          allow-clear
          placeholder="分类"
          style="width: 130px"
          :options="facetOptions.category"
        />
        <a-select
          v-model:value="filter.platform"
          allow-clear
          placeholder="平台"
          style="width: 130px"
          :options="facetOptions.platform"
        />
        <a-select
          v-model:value="filter.industry"
          allow-clear
          placeholder="行业"
          style="width: 130px"
          :options="facetOptions.industry"
        />
        <a-select v-model:value="filter.sort" allow-clear placeholder="排序" style="width: 150px">
          <a-select-option value="price_asc">成本价升序</a-select-option>
          <a-select-option value="price_desc">成本价降序</a-select-option>
          <a-select-option value="weight_desc">权重优先</a-select-option>
        </a-select>
        <a-checkbox v-model:checked="onlyAI">仅看 AI 收录</a-checkbox>
        <a-button type="primary" @click="onSearch">查询</a-button>
        <a-button @click="resetFilter">重置</a-button>
      </template>

      <a-tabs v-model:active-key="modelId" @change="onModelChange">
        <a-tab-pane v-for="m in SUPPORTED_MODEL_OPTIONS" :key="m.id" :tab="m.label" />
      </a-tabs>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :scroll="{ x: 880 }"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (n: number) => `共 ${n} 条`,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <div class="cell-name">
              <img v-if="safeUrl(record.logo)" :src="safeUrl(record.logo)" class="cell-logo" alt="" referrerpolicy="no-referrer" />
              <a
                v-if="safeUrl(record.case_link)"
                :href="safeUrl(record.case_link)"
                target="_blank"
                rel="noopener"
                class="cell-medianame"
                :title="record.name"
              >{{ record.name || '—' }}<i class="i-mdi-open-in-new ml-1 text-xs opacity-60" /></a>
              <strong v-else class="cell-medianame" :title="record.name">{{ record.name || '—' }}</strong>
            </div>
            <div class="cell-attrs">
              <a-tag v-if="record.area" :bordered="false">{{ record.area }}</a-tag>
              <a-tag v-if="record.category" color="blue" :bordered="false">{{ record.category }}</a-tag>
              <a-tag v-if="record.platform" color="geekblue" :bordered="false">{{ record.platform }}</a-tag>
              <a-tag v-if="record.industry" color="orange" :bordered="false">{{ record.industry }}</a-tag>
              <a-tooltip v-if="record.ai_include" :title="`AI 收录:${record.ai_include}`">
                <a-tag color="green" :bordered="false">AI收录</a-tag>
              </a-tooltip>
              <span v-if="record.fans" class="cell-pair"><span class="cell-pair__k">粉丝</span>{{ record.fans }}</span>
              <span v-if="record.speed" class="cell-pair"><span class="cell-pair__k">出稿</span>{{ record.speed }}</span>
              <span v-if="record.remark" class="cell-note" :title="record.remark">{{ record.remark }}</span>
            </div>
          </template>
          <template v-else-if="column.key === 'provider'">{{ providerName(record.provider_id) }}</template>
          <template v-else-if="column.key === 'weight'">{{ record.weight || 0 }}</template>
          <template v-else-if="column.key === 'cost'">¥{{ yuan(record.prices?.cost_cents) }}</template>
          <template v-else-if="column.key === 'direct'">
            <span class="price-direct">¥{{ yuan(record.prices?.direct_cents) }}</span>
          </template>
          <template v-else-if="column.key === 'agent'">¥{{ yuan(record.prices?.agent_wholesale_cents) }}</template>
          <template v-else-if="column.key === 'agentCost'">¥{{ yuan(record.node_prices?.agent_cost_cents) }}</template>
          <template v-else-if="column.key === 'customer'">
            <span class="price-direct">¥{{ yuan(record.node_prices?.customer_cents) }}</span>
          </template>
        </template>
      </a-table>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { useServerStore } from '@/stores/server'
import {
  mediaSquareAdminApi,
  safeUrl,
  SUPPORTED_MODEL_OPTIONS,
  type MediaSquareCredentials,
  type MediaResourceRow,
} from '@/api/mediaSquare'

const srv = useServerStore()

const modelId = ref<number>(SUPPORTED_MODEL_OPTIONS[0]?.id ?? 1)
const providerId = ref(0)
const providers = ref<MediaSquareCredentials[]>([])
const filter = reactive<{
  keyword?: string
  sort?: string
  area?: string
  category?: string
  platform?: string
  industry?: string
}>({})
const onlyAI = ref(false)
const rows = ref<MediaResourceRow[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)

// 筛选下拉选项(来自 facets 端点),按当前 tab 拉取。
const facetOptions = reactive<{
  area: { value: string; label: string }[]
  category: { value: string; label: string }[]
  platform: { value: string; label: string }[]
  industry: { value: string; label: string }[]
}>({ area: [], category: [], platform: [], industry: [] })

// 列定义按是否独立节点切换:
//   中心:成本价 / 直客价 / 代理进货价(三档);
//   节点:代理成本价 / 客户价(两档)。
const columns = computed(() => {
  const base = [
    ...(!srv.isNode ? [{ title: '媒体平台', key: 'provider', width: 140 }] : []),
    { title: '媒体名称 / 属性', key: 'name' },
    { title: '权重', key: 'weight', width: 80 },
  ]
  if (srv.isNode) {
    return [
      ...base,
      { title: '代理成本价', key: 'agentCost', width: 120 },
      { title: '客户价', key: 'customer', width: 120 },
    ]
  }
  return [
    ...base,
    { title: '成本价', key: 'cost', width: 110 },
    { title: '直客价', key: 'direct', width: 120 },
    { title: '代理进货价', key: 'agent', width: 120 },
  ]
})

function providerName(id: number) {
  return providers.value.find((p) => p.id === id)?.name || '默认平台'
}

function onProviderChange() {
  page.value = 1
  resetFilter()
  loadFacets()
}

// 分(cents)转元字符串。
function yuan(cents?: number): string {
  return ((cents || 0) / 100).toFixed(2)
}

function onModelChange() {
  page.value = 1
  loadFacets()
  reload()
}

function onSearch() {
  page.value = 1
  reload()
}

function resetFilter() {
  filter.keyword = undefined
  filter.sort = undefined
  filter.area = undefined
  filter.category = undefined
  filter.platform = undefined
  filter.industry = undefined
  onlyAI.value = false
  page.value = 1
  reload()
}

// 拉取当前 tab 的筛选下拉选项。
async function loadFacets() {
  try {
    const { data } = await mediaSquareAdminApi.adminFacets(providerId.value, modelId.value)
    const toOptions = (list?: string[]) =>
      (list || []).map((v) => ({ value: v, label: v }))
    facetOptions.area = toOptions(data.area)
    facetOptions.category = toOptions(data.category)
    facetOptions.platform = toOptions(data.platform)
    facetOptions.industry = toOptions(data.industry)
  } catch {
    // 下拉拉取失败不阻断列表展示。
  }
}

async function reload() {
  loading.value = true
  try {
    const { data } = await mediaSquareAdminApi.listResources({
      provider_id: providerId.value || undefined,
      model_id: modelId.value,
      keyword: filter.keyword,
      sort: filter.sort,
      area: filter.area,
      category: filter.category,
      platform: filter.platform,
      industry: filter.industry,
      ai_include: onlyAI.value ? 'any' : undefined,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items || []
    total.value = data.total
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  await srv.load() // 兜底确保 isNode 已就绪,列定义/副标题正确
  if (!srv.isNode) {
    const { data } = await mediaSquareAdminApi.listProviders()
    providers.value = data.items || []
    providerId.value = providers.value[0]?.id || 0
  }
  await Promise.all([loadFacets(), reload()])
})
</script>

<style scoped>
.cell-name {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.cell-logo {
  width: 28px;
  height: 28px;
  border-radius: 5px;
  object-fit: cover;
  flex-shrink: 0;
  border: 1px solid #eef0f3;
}
.cell-medianame {
  display: inline-flex;
  align-items: center;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
  color: var(--g-text-1);
}
.cell-medianame:hover { color: var(--g-primary, #535bf2); }
.cell-attrs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-text-2);
  align-items: center;
}
.cell-pair {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.cell-pair__k {
  color: var(--g-text-3);
  margin-right: 2px;
}
.cell-note {
  flex-basis: 100%;
  color: var(--g-text-2);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.price-direct {
  color: var(--g-danger);
  font-weight: 600;
}
</style>
