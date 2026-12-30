<template>
  <div class="page">
    <PageHeader title="媒体价目" description="浏览媒体资源，并核对真实进货成本与客户报价。" eyebrow="MEDIA CATALOG" />

    <FilterToolbar>
      <a-space :size="8" wrap>
        <a-input
          v-model:value="filter.keyword"
          placeholder="媒体名称"
          allow-clear
          style="width: 200px"
          @press-enter="onSearch"
        />
        <a-select v-model:value="filter.area" allow-clear placeholder="地区" style="width: 140px">
          <a-select-option v-for="v in facets.area" :key="v" :value="v">{{ v }}</a-select-option>
        </a-select>
        <a-select v-model:value="filter.category" allow-clear placeholder="分类" style="width: 140px">
          <a-select-option v-for="v in facets.category" :key="v" :value="v">{{ v }}</a-select-option>
        </a-select>
        <a-select v-model:value="filter.platform" allow-clear placeholder="平台" style="width: 140px">
          <a-select-option v-for="v in facets.platform" :key="v" :value="v">{{ v }}</a-select-option>
        </a-select>
        <a-select v-model:value="filter.industry" allow-clear placeholder="行业" style="width: 130px">
          <a-select-option v-for="v in facets.industry" :key="v" :value="v">{{ v }}</a-select-option>
        </a-select>
        <a-select v-model:value="filter.sort" allow-clear placeholder="排序" style="width: 150px">
          <a-select-option value="price_asc">进货价升序</a-select-option>
          <a-select-option value="price_desc">进货价降序</a-select-option>
          <a-select-option value="weight_desc">权重优先</a-select-option>
        </a-select>
        <a-checkbox v-model:checked="onlyAI">仅看 AI 收录</a-checkbox>
        <a-button type="primary" @click="onSearch">查询</a-button>
        <a-button @click="resetFilter">重置</a-button>
      </a-space>
    </FilterToolbar>

    <a-tabs v-model:active-key="modelId" @change="onModelChange">
      <a-tab-pane v-for="m in SUPPORTED_MODEL_OPTIONS" :key="m.id" :tab="m.label" />
    </a-tabs>

    <SectionCard flush><a-table
      :columns="columns"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :scroll="{ x: 760 }"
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
        <template v-else-if="column.key === 'weight'">{{ record.weight || 0 }}</template>
        <template v-else-if="column.key === 'cost'">¥{{ yuan(record.agent_cost_cents) }}</template>
        <template v-else-if="column.key === 'customer'">
          <span class="price-customer">¥{{ yuan(record.customer_cents) }}</span>
        </template>
      </template>
    </a-table></SectionCard>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import {
  mediaPricingApi,
  safeUrl,
  SUPPORTED_MODEL_OPTIONS,
  type AgentMediaResourceRow,
  type MediaFacets,
} from '@/api/mediaPricing'
import PageHeader from '@/components/ui/PageHeader.vue'
import FilterToolbar from '@/components/ui/FilterToolbar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'

const modelId = ref<number>(SUPPORTED_MODEL_OPTIONS[0]?.id ?? 1)
const filter = reactive<{
  keyword?: string
  sort?: string
  area?: string
  category?: string
  platform?: string
  industry?: string
}>({})
const onlyAI = ref(false)
const facets = reactive<MediaFacets>({ area: [], category: [], platform: [], industry: [] })
const rows = ref<AgentMediaResourceRow[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)

const columns = [
  { title: '媒体名称 / 属性', key: 'name' },
  { title: '权重', key: 'weight', width: 80 },
  { title: '进货价', key: 'cost', width: 120 },
  { title: '客户价', key: 'customer', width: 120 },
]

// 分(cents)转元字符串。
function yuan(cents?: number): string {
  return ((cents || 0) / 100).toFixed(2)
}

// 切换媒体类型:重置分页与筛选项,并重新拉取该类型的 facets 与列表。
function onModelChange() {
  page.value = 1
  filter.area = undefined
  filter.category = undefined
  filter.platform = undefined
  filter.industry = undefined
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

async function loadFacets() {
  try {
    const { data } = await mediaPricingApi.facets(modelId.value)
    facets.area = data.area || []
    facets.category = data.category || []
    facets.platform = data.platform || []
    facets.industry = data.industry || []
  } catch {
    // 忽略:下拉为空不影响列表查询
  }
}

async function reload() {
  loading.value = true
  try {
    const { data } = await mediaPricingApi.listResources({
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

onMounted(() => {
  loadFacets()
  reload()
})
</script>

<style scoped>
.page {
  padding: 16px;
}
.page-head {
  margin-bottom: 16px;
}
.page-title {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
}
.page-sub {
  margin: 6px 0 0;
  color: var(--g-tone-muted);
  font-size: 13px;
  max-width: 760px;
}
.toolbar {
  margin-bottom: 8px;
}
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
  border: 1px solid var(--g-tone-border);
}
.cell-medianame {
  display: inline-flex;
  align-items: center;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
  color: var(--g-tone-heading);
}
.cell-medianame:hover { color: var(--g-primary, #535bf2); }
.cell-attrs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-tone-text);
  align-items: center;
}
.cell-pair {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.cell-pair__k {
  color: var(--g-tone-muted);
  margin-right: 2px;
}
.cell-note {
  flex-basis: 100%;
  color: var(--g-tone-text);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.price-customer {
  color: var(--g-danger, #ef4444);
  font-weight: 600;
}
@media (max-width: 520px) { .cell-note { max-width: 220px; } }
</style>
