<template>
  <div class="ms-picker">
    <a-tabs v-model:active-key="innerModel" size="small" @change="onModelChange" class="ms-picker__tabs">
      <a-tab-pane v-for="m in MODEL_TYPES" :key="m.id" :tab="m.label" />
    </a-tabs>

    <div class="ms-picker__filter">
      <a-row :gutter="[8, 8]" align="middle">
        <a-col :flex="'1 1 160px'">
          <a-input
            v-model:value="filter.keyword"
            placeholder="媒体名称"
            allow-clear
            size="small"
            @press-enter="reload"
          >
            <template #prefix><i class="i-mdi-magnify text-gray-400" /></template>
          </a-input>
        </a-col>
        <a-col v-if="facets.area.length" :flex="'0 0 120px'">
          <a-select v-model:value="filter.area" placeholder="区域" allow-clear size="small" style="width: 100%" show-search>
            <a-select-option v-for="v in facets.area" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-col>
        <a-col v-if="facets.category.length" :flex="'0 0 130px'">
          <a-select v-model:value="filter.category" placeholder="分类" allow-clear size="small" style="width: 100%" show-search>
            <a-select-option v-for="v in facets.category" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-col>
        <a-col v-if="facets.platform.length" :flex="'0 0 130px'">
          <a-select v-model:value="filter.platform" placeholder="平台/门户" allow-clear size="small" style="width: 100%" show-search>
            <a-select-option v-for="v in facets.platform" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-col>
        <a-col v-if="facets.industry.length" :flex="'0 0 120px'">
          <a-select v-model:value="filter.industry" placeholder="行业" allow-clear size="small" style="width: 100%" show-search>
            <a-select-option v-for="v in facets.industry" :key="v" :value="v">{{ v }}</a-select-option>
          </a-select>
        </a-col>
        <a-col :flex="'0 0 92px'">
          <a-input-number v-model:value="filter.price_min" placeholder="价格≥" size="small" :min="0" style="width: 100%" />
        </a-col>
        <a-col :flex="'0 0 92px'">
          <a-input-number v-model:value="filter.price_max" placeholder="价格≤" size="small" :min="0" style="width: 100%" />
        </a-col>
        <a-col :flex="'0 0 116px'">
          <a-select v-model:value="filter.sort" placeholder="排序" allow-clear size="small" style="width: 100%">
            <a-select-option value="price_asc">价格升序</a-select-option>
            <a-select-option value="price_desc">价格降序</a-select-option>
            <a-select-option value="weight_desc">权重优先</a-select-option>
          </a-select>
        </a-col>
        <a-col :flex="'0 0 auto'">
          <a-checkbox v-model:checked="onlyAI">仅看 AI 收录</a-checkbox>
        </a-col>
        <a-col :flex="'0 0 auto'">
          <a-space :size="6">
            <a-button size="small" type="primary" @click="reload">查询</a-button>
            <a-button size="small" type="text" @click="onReset">重置</a-button>
          </a-space>
        </a-col>
      </a-row>
    </div>

    <a-table
      :columns="columns"
      :data-source="rows"
      :loading="loading"
      row-key="resource_id"
      size="small"
      :scroll="{ x: 760, y: 360 }"
      :row-selection="{
        selectedRowKeys: selectedIds,
        onChange: handleSelect,
        preserveSelectedRowKeys: true,
      }"
      :pagination="{
        current: page,
        pageSize,
        total,
        showSizeChanger: false,
        size: 'small',
        showTotal: (n: number) => `共 ${n} 条`,
        onChange: (p: number) => { page = p; reload() },
      }"
      class="ms-picker__table"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <div class="ms-picker__name-cell">
            <img v-if="safeUrl(record.logo)" :src="safeUrl(record.logo)" class="ms-picker__logo" alt="" referrerpolicy="no-referrer" />
            <a
              v-if="safeUrl(record.case_link)"
              :href="safeUrl(record.case_link)"
              target="_blank"
              rel="noopener"
              class="ms-picker__name"
              :title="record.name"
            >{{ record.name || '—' }}<i class="i-mdi-open-in-new ml-1 text-xs opacity-60" /></a>
            <span v-else class="ms-picker__name" :title="record.name">{{ record.name || '—' }}</span>
          </div>
        </template>
        <template v-else-if="column.key === 'price'">
          <span class="ms-picker__price">¥{{ Number(record.price).toFixed(2) }}</span>
          <div v-if="priceLabels(record).length" class="ms-picker__subprice">
            <span v-for="p in priceLabels(record)" :key="p.label">{{ p.label }} ¥{{ p.value.toFixed(2) }}</span>
          </div>
        </template>
        <template v-else-if="column.key === 'ai'">
          <a-tooltip v-if="record.ai_include" :title="`AI 收录:${record.ai_include}`">
            <a-tag color="green" :bordered="false"><i class="i-mdi-robot-happy-outline mr-1" />AI收录</a-tag>
          </a-tooltip>
          <span v-else class="text-gray-300">—</span>
        </template>
        <template v-else-if="column.key === 'attrs'">
          <div class="ms-picker__attrs">
            <a-tag v-if="record.area" :bordered="false">{{ record.area }}</a-tag>
            <a-tag v-if="record.category" color="blue" :bordered="false">{{ record.category }}</a-tag>
            <a-tag v-if="record.platform" color="geekblue" :bordered="false">{{ record.platform }}</a-tag>
            <a-tag v-if="record.industry" color="orange" :bordered="false">{{ record.industry }}</a-tag>
            <span v-if="record.fans" class="ms-picker__pair"><span class="ms-picker__label">粉丝</span>{{ record.fans }}</span>
            <span v-if="record.speed" class="ms-picker__pair"><span class="ms-picker__label">出稿</span>{{ record.speed }}</span>
            <span v-if="record.weight" class="ms-picker__pair"><span class="ms-picker__label">权重</span>{{ record.weight }}</span>
            <div v-if="record.remark" class="ms-picker__note" :title="record.remark">{{ record.remark }}</div>
          </div>
        </template>
      </template>
    </a-table>

    <div v-if="selectedIds.length" class="ms-picker__selected">
      已选 <strong>{{ selectedIds.length }}</strong> 个媒体
      <a-button size="small" type="link" danger @click="selectedIds = []">清空</a-button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, reactive, watch } from 'vue'
import {
  mediaSquareApi,
  MODEL_TYPES,
  safeUrl,
  type MediaResource,
  type ResourceFacets,
} from '@/api/mediaSquare'

const props = defineProps<{
  providerId: number
  modelId: number
  modelValue: number[]
}>()
const emit = defineEmits<{
  (e: 'update:modelId', v: number): void
  (e: 'update:modelValue', v: number[]): void
  (e: 'cache', v: Record<number, MediaResource>): void
}>()

const innerModel = ref<number>(props.modelId || 1)
watch(() => props.modelId, (v) => { if (v && v !== innerModel.value) innerModel.value = v })

const selectedIds = computed({
  get: () => props.modelValue || [],
  set: (v) => emit('update:modelValue', v),
})

// 与媒体广场(MediaSquareView)同口径的筛选项,保证选媒体时信息一致。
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
const onlyAI = ref(false)
const facets = ref<ResourceFacets>({ area: [], category: [], platform: [], industry: [] })
const rows = ref<MediaResource[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(15)
const loading = ref(false)
let reloadSeq = 0
let facetsSeq = 0

// 与媒体广场列表一致:名称(含 LOGO/案例链接)、价格、AI 收录、属性(区域/分类/平台/行业/粉丝/出稿/权重/备注)。
const columns = [
  { title: '媒体名称', key: 'name', width: 200, fixed: 'left' as const },
  { title: '价格', key: 'price', width: 100 },
  { title: 'AI收录', key: 'ai', width: 80 },
  { title: '属性', key: 'attrs' },
]

// priceLabels 微信/微博展示次价/三价;本期对接的网络媒体/自媒体/问答均无多档价,故恒为空,保留以与媒体广场口径一致。
function priceLabels(r: MediaResource): { label: string; value: number }[] {
  const out: { label: string; value: number }[] = []
  if (r.model_id === 3 && r.price2 > 0) out.push({ label: '普条', value: r.price2 })
  if (r.model_id === 4) {
    if (r.price3 > 0) out.push({ label: '任务', value: r.price3 })
    if (r.price2 > 0) out.push({ label: '转发', value: r.price2 })
  }
  return out
}

function handleSelect(keys: (string | number)[]) {
  selectedIds.value = keys as number[]
}

function onModelChange() {
  emit('update:modelId', innerModel.value)
  page.value = 1
  loadFacets()
  reload()
}

function onReset() {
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
  if (props.providerId <= 0) {
    facets.value = { area: [], category: [], platform: [], industry: [] }
    return
  }
  try {
    const { data } = await mediaSquareApi.facets(props.providerId, innerModel.value)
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
  if (props.providerId <= 0) {
    rows.value = []
    total.value = 0
    loading.value = false
    return
  }
  loading.value = true
  try {
    const { data } = await mediaSquareApi.listResources({
      provider_id: props.providerId,
      model_id: innerModel.value,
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
    })
    if (seq !== reloadSeq) return
    rows.value = data.items
    total.value = data.total
    const snapshot: Record<number, MediaResource> = {}
    for (const r of data.items) snapshot[r.resource_id] = r
    emit('cache', snapshot)
  } finally {
    if (seq === reloadSeq) loading.value = false
  }
}

watch(() => props.providerId, () => {
  selectedIds.value = []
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
  loadFacets()
  reload()
})

loadFacets()
reload()
</script>

<style scoped>
.ms-picker { width: 100%; }
.ms-picker__tabs { margin-bottom: 6px; }
.ms-picker__filter {
  margin-bottom: 10px;
  padding: 10px 12px;
  background: var(--g-bg-subtle, #f7f8fa);
  border: 1px solid var(--g-border-light, #eef0f3);
  border-radius: 6px;
}
.ms-picker__table :deep(.ant-table) { font-size: 13px; }
.ms-picker__name-cell {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ms-picker__logo {
  width: 26px;
  height: 26px;
  border-radius: 5px;
  object-fit: cover;
  flex-shrink: 0;
  border: 1px solid var(--g-border-light, #eef0f3);
}
.ms-picker__name {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--g-text-1, #1f1f1f);
  font-weight: 500;
}
.ms-picker__name:hover { color: var(--g-primary, #535bf2); }
.ms-picker__price { color: #e63946; font-weight: 600; }
.ms-picker__subprice {
  font-size: 11px;
  color: var(--g-text-4, #8c8c8c);
  display: flex;
  flex-wrap: wrap;
  gap: 0 8px;
}
.ms-picker__attrs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  font-size: 12px;
  color: var(--g-text-2, #595959);
  line-height: 1.6;
  align-items: center;
}
.ms-picker__pair {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.ms-picker__label {
  color: var(--g-text-4, #8c8c8c);
  margin-right: 2px;
}
.ms-picker__note {
  flex-basis: 100%;
  color: var(--g-text-3, #595959);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.ms-picker__selected {
  margin-top: 10px;
  padding: 8px 12px;
  border: 1px dashed var(--g-border, #d9d9d9);
  border-radius: 6px;
  background: #fafbff;
  font-size: 12px;
  color: var(--g-text-3, #595959);
}
</style>
