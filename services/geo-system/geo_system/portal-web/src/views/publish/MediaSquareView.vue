<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="04 内容发布"
      title="媒体投放"
      :subtitle="reviewRequired
        ? '挑选媒体资源投放稿件,稿件需经平台审核后才会真正下单,避免误投扣费'
        : '挑选媒体资源投放稿件,提交后直接下单扣费并对外投放(贵企业已免审)'"
    />

    <a-card v-if="providers.length" class="mb-3" :body-style="{ paddingBottom: '0' }">
      <div class="ms-provider-label">选择媒体平台</div>
      <a-tabs v-model:active-key="providerId" @change="onProviderChange">
        <a-tab-pane v-for="p in providers" :key="p.id">
          <template #tab>
            <span class="ms-provider-tab">
              <img v-if="safeUrl(p.logo_url)" :src="safeUrl(p.logo_url)" alt="" />
              {{ p.name }}
            </span>
          </template>
        </a-tab-pane>
      </a-tabs>
    </a-card>

    <a-empty
      v-else-if="providersLoaded"
      class="ms-provider-empty"
      description="暂无可用媒体平台，请联系平台运营方"
    />

    <template v-if="providerId > 0">
    <a-card class="mb-3" :body-style="{ paddingBottom: '8px' }">
      <!-- 媒体类型 -->
      <a-tabs v-model:active-key="modelId" @change="onModelChange" class="ms-tabs">
        <a-tab-pane v-for="m in MODEL_TYPES" :key="m.id" :tab="m.label" />
      </a-tabs>

      <!-- 筛选 -->
      <a-form layout="inline" :model="filter" class="ms-filter">
        <a-form-item>
          <a-input
            v-model:value="filter.keyword"
            placeholder="媒体名称"
            allow-clear
            style="width: 180px"
            @press-enter="reload"
          >
            <template #prefix><i class="i-mdi-magnify text-gray-400" /></template>
          </a-input>
        </a-form-item>
        <a-form-item v-if="facets.area.length">
          <a-select v-model:value="filter.area" allow-clear placeholder="区域" style="width: 130px" show-search>
            <a-select-option v-for="v in facets.area" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item v-if="facets.category.length">
          <a-select v-model:value="filter.category" allow-clear placeholder="分类" style="width: 140px" show-search>
            <a-select-option v-for="v in facets.category" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item v-if="facets.platform.length">
          <a-select v-model:value="filter.platform" allow-clear placeholder="平台/门户" style="width: 140px" show-search>
            <a-select-option v-for="v in facets.platform" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item v-if="facets.industry.length">
          <a-select v-model:value="filter.industry" allow-clear placeholder="行业" style="width: 130px" show-search>
            <a-select-option v-for="v in facets.industry" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item>
          <a-input-number v-model:value="filter.price_min" :min="0" placeholder="价格≥" style="width: 100px" />
        </a-form-item>
        <a-form-item>
          <a-input-number v-model:value="filter.price_max" :min="0" placeholder="价格≤" style="width: 100px" />
        </a-form-item>
        <a-form-item>
          <a-select v-model:value="filter.sort" allow-clear placeholder="排序" style="width: 120px">
            <a-select-option value="price_asc">价格升序</a-select-option>
            <a-select-option value="price_desc">价格降序</a-select-option>
            <a-select-option value="weight_desc">权重优先</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item>
          <a-checkbox v-model:checked="onlyAI">仅看 <strong>AI 收录</strong></a-checkbox>
        </a-form-item>
        <a-form-item>
          <a-space :size="6">
            <a-button type="primary" @click="reload">查询</a-button>
            <a-button @click="resetFilter">重置</a-button>
          </a-space>
        </a-form-item>
      </a-form>
    </a-card>

    <a-card>
      <div class="flex-between mb-3">
        <div>
          已选择 <strong>{{ selectedRowKeys.length }}</strong> 个媒体
          <span v-if="selectedRowKeys.length > 0" class="ml-2 text-gray-500">
            预估金额 ¥{{ totalEstimate.toFixed(2) }}（按列表显示价估算,实际以下单为准）
          </span>
        </div>
        <a-space>
          <a-button v-if="selectedRowKeys.length > 0" @click="selectedRowKeys = []">清空</a-button>
          <a-button type="primary" :disabled="selectedRowKeys.length === 0" @click="openPlaceModal">
            分发选中媒体
          </a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="resource_id"
        :scroll="{ x: 920 }"
        :row-selection="{
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
          preserveSelectedRowKeys: true,
        }"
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
            <div class="ms-name-cell">
              <img v-if="safeUrl(record.logo)" :src="safeUrl(record.logo)" class="ms-logo" alt="" referrerpolicy="no-referrer" />
              <a
                v-if="safeUrl(record.case_link)"
                :href="safeUrl(record.case_link)"
                target="_blank"
                rel="noopener"
                class="media-name"
                :title="record.name"
              >{{ record.name || '—' }}<i class="i-mdi-open-in-new ml-1 text-xs opacity-60" /></a>
              <span v-else class="media-name" :title="record.name">{{ record.name || '—' }}</span>
            </div>
          </template>

          <template v-else-if="column.key === 'price'">
            <span class="font-bold text-red-500">¥{{ Number(record.price).toFixed(2) }}</span>
            <div v-if="priceLabels(record).length" class="ms-subprice">
              <span v-for="p in priceLabels(record)" :key="p.label">{{ p.label }} ¥{{ p.value.toFixed(2) }}</span>
            </div>
          </template>

          <template v-else-if="column.key === 'ai'">
            <a-tooltip v-if="record.ai_include" :title="`AI 收录:${record.ai_include}`">
              <a-tag color="green" :bordered="false" class="ms-ai-tag">
                <i class="i-mdi-robot-happy-outline mr-1" />AI收录
              </a-tag>
            </a-tooltip>
            <span v-else class="text-gray-300">—</span>
          </template>

          <template v-else-if="column.key === 'attrs'">
            <div class="cell-remark">
              <a-tag v-if="record.area" :bordered="false">{{ record.area }}</a-tag>
              <a-tag v-if="record.category" color="blue" :bordered="false">{{ record.category }}</a-tag>
              <a-tag v-if="record.platform" color="geekblue" :bordered="false">{{ record.platform }}</a-tag>
              <a-tag v-if="record.industry" color="orange" :bordered="false">{{ record.industry }}</a-tag>
              <span v-if="record.fans" class="cell-remark__pair"><span class="cell-remark__label">粉丝</span>{{ record.fans }}</span>
              <span v-if="record.speed" class="cell-remark__pair"><span class="cell-remark__label">出稿</span>{{ record.speed }}</span>
              <span v-if="record.weight" class="cell-remark__pair"><span class="cell-remark__label">权重</span>{{ record.weight }}</span>
              <div v-if="record.remark" class="cell-remark__note" :title="record.remark">{{ record.remark }}</div>
            </div>
          </template>
        </template>
      </a-table>
    </a-card>

    <PlaceOrderModal
      v-model:open="placeOpen"
      :provider-id="providerId"
      :model-id="modelId"
      :resources="selectedResources"
      @submitted="onPlaceSubmitted"
    />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import { useAuthStore } from '@/stores/auth'
import { promptCertIfBlocked } from '@/utils/certGate'
import PlaceOrderModal from './PlaceOrderModal.vue'
import {
  mediaSquareApi,
  MODEL_TYPES,
  safeUrl,
  type MediaResource,
  type MediaProvider,
  type ListResourcesParams,
  type ResourceFacets,
} from '@/api/mediaSquare'

const router = useRouter()
const authStore = useAuthStore()
const reviewRequired = computed(() => authStore.tenant?.article_review_required !== 0)

const providers = ref<MediaProvider[]>([])
const providersLoaded = ref(false)
const providerId = ref(0)

const modelId = ref<number>(1)
const onlyAI = ref(false)

const filter = reactive<{
  keyword?: string
  area?: string
  category?: string
  platform?: string
  industry?: string
  price_min?: number
  price_max?: number
  sort?: 'price_asc' | 'price_desc' | 'weight_desc'
}>({})

const facets = ref<ResourceFacets>({ area: [], category: [], platform: [], industry: [] })
const rows = ref<MediaResource[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
let reloadSeq = 0
let facetsSeq = 0
const selectedRowKeys = ref<number[]>([])
const placeOpen = ref(false)

const selectedResources = computed(() =>
  rows.value.filter((r) => selectedRowKeys.value.includes(r.resource_id)),
)

// 预估成本固定按主价(price_assign);微信/微博实际价由下单时选的价格档决定。
const totalEstimate = computed(() =>
  selectedResources.value.reduce((s, r) => s + (r.price || 0), 0),
)

// priceLabels 微信/微博展示次价/三价。
function priceLabels(r: MediaResource): { label: string; value: number }[] {
  const out: { label: string; value: number }[] = []
  if (r.model_id === 3 && r.price2 > 0) out.push({ label: '普条', value: r.price2 })
  if (r.model_id === 4) {
    if (r.price3 > 0) out.push({ label: '任务', value: r.price3 })
    if (r.price2 > 0) out.push({ label: '转发', value: r.price2 })
  }
  return out
}

const columns = [
  { title: '媒体名称', key: 'name', width: 240, fixed: 'left' as const },
  { title: '价格（元）', key: 'price', width: 130 },
  { title: 'AI收录', key: 'ai', width: 90 },
  { title: '属性', key: 'attrs' },
]

function onModelChange() {
  page.value = 1
  selectedRowKeys.value = []
  loadFacets()
  reload()
}

function onProviderChange() {
  page.value = 1
  selectedRowKeys.value = []
  resetFilter()
  loadFacets()
}

function resetFilter() {
  filter.keyword = undefined
  filter.area = undefined
  filter.category = undefined
  filter.platform = undefined
  filter.industry = undefined
  filter.price_min = undefined
  filter.price_max = undefined
  filter.sort = undefined
  onlyAI.value = false
  page.value = 1
  reload()
}

async function loadFacets() {
  const seq = ++facetsSeq
  try {
    if (!providerId.value) return
    const { data } = await mediaSquareApi.facets(providerId.value, modelId.value)
    if (seq !== facetsSeq) return
    facets.value = {
      area: data.area || [],
      category: data.category || [],
      platform: data.platform || [],
      industry: data.industry || [],
    }
  } catch {
    facets.value = { area: [], category: [], platform: [], industry: [] }
  }
}

async function reload() {
  const seq = ++reloadSeq
  loading.value = true
  try {
    const params: ListResourcesParams = {
      provider_id: providerId.value,
      model_id: modelId.value,
      keyword: filter.keyword,
      area: filter.area,
      category: filter.category,
      platform: filter.platform,
      industry: filter.industry,
      ai_include: onlyAI.value ? 'any' : undefined,
      price_min: filter.price_min,
      price_max: filter.price_max,
      sort: filter.sort,
      page: page.value,
      page_size: pageSize.value,
    }
    const { data } = await mediaSquareApi.listResources(params)
    if (seq !== reloadSeq) return
    rows.value = data.items
    total.value = data.total
  } finally {
    if (seq === reloadSeq) loading.value = false
  }
}

function openPlaceModal() {
  if (selectedResources.value.length === 0) return
  // 事前门控:未认证企业投放必被后端拦,这里先弹"去认证"引导,避免填完下单表单才在提交时撞墙。
  if (promptCertIfBlocked(authStore.tenant?.cert_status, router)) return
  placeOpen.value = true
}

function onPlaceSubmitted() {
  selectedRowKeys.value = []
  placeOpen.value = false
}

onMounted(async () => {
  try {
    const { data } = await mediaSquareApi.listProviders()
    providers.value = data.items || []
    providerId.value = providers.value[0]?.id || 0
  } finally {
    providersLoaded.value = true
  }
  if (providerId.value) await Promise.all([loadFacets(), reload()])
})
</script>

<style scoped>
.ms-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 8px;
}
.ms-provider-label { font-size: 12px; color: var(--g-text-4, #8c8c8c); margin-bottom: 2px; }
.ms-provider-tab { display: inline-flex; align-items: center; gap: 7px; }
.ms-provider-tab img { width: 22px; height: 22px; border-radius: 4px; object-fit: cover; }
.ms-provider-empty { margin: 56px 0; }
.ms-filter {
  row-gap: 8px;
  margin-bottom: 4px;
}
.ms-filter :deep(.ant-form-item) {
  margin-bottom: 8px;
}
.ms-name-cell {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ms-logo {
  width: 28px;
  height: 28px;
  border-radius: 5px;
  object-fit: cover;
  flex-shrink: 0;
  border: 1px solid var(--g-border-light, #eef0f3);
}
.media-name {
  font-weight: 500;
  color: var(--g-text-1, #1f1f1f);
  display: inline-flex;
  align-items: center;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.media-name:hover {
  color: var(--g-primary, #535bf2);
}
.ms-subprice {
  font-size: 11px;
  color: var(--g-text-4, #8c8c8c);
  display: flex;
  flex-wrap: wrap;
  gap: 0 8px;
}
.ms-ai-tag {
  font-weight: 500;
}
.cell-remark {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  font-size: 12px;
  color: var(--g-text-2, #595959);
  line-height: 1.6;
  align-items: center;
}
.cell-remark__pair {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.cell-remark__label {
  color: var(--g-text-4, #8c8c8c);
  margin-right: 2px;
}
.cell-remark__note {
  flex-basis: 100%;
  color: var(--g-text-3, #595959);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
@media (max-width: 768px) {
  .ms-provider-tab { max-width: 180px; }
  .ms-filter { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .ms-filter :deep(.ant-form-item) { width: 100%; margin-inline-end: 0; }
  .ms-filter :deep(.ant-input-affix-wrapper),
  .ms-filter :deep(.ant-select),
  .ms-filter :deep(.ant-input-number) { width: 100% !important; }
}
@media (max-width: 480px) {
  .ms-filter { grid-template-columns: 1fr; }
  .ms-provider-tab { max-width: 132px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
}
</style>
