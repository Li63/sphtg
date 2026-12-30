<template>
  <div class="page">
    <PageHeader title="客户用量" description="查看名下企业的真实用量、消费和差价收益；日期留空时统计全部。" eyebrow="CUSTOMER INSIGHTS" />

    <FilterToolbar>
      <a-range-picker
        v-model:value="range"
        value-format="YYYY-MM-DD"
        :placeholder="['开始日期', '结束日期']"
        allow-clear
        @change="onRangeChange"
      />
      <a-button :loading="loading" @click="load">刷新</a-button>
    </FilterToolbar>

    <a-row :gutter="16" class="stat-row">
      <a-col :xs="24" :sm="8">
        <StatCard label="总消费金额（元）" :value="totalGrossYuan.toFixed(2)" tone="primary" />
      </a-col>
      <a-col :xs="24" :sm="8">
        <StatCard label="总差价收益（元）" :value="totalProfitYuan.toFixed(2)" tone="success" />
      </a-col>
      <a-col :xs="24" :sm="8">
        <StatCard label="活跃企业数" :value="`${activeCount} 家`" />
      </a-col>
    </a-row>

    <SectionCard flush><a-table
      :columns="cols"
      :data-source="rows"
      :loading="loading"
      row-key="tenant_id"
      size="middle"
      :scroll="{ x: 1000 }"
      :pagination="pagination"
    >
      <template #emptyText>
        <a-empty description="所选范围内暂无用量数据" />
      </template>
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <a class="name-link" @click="goDetail(record)">{{ record.name }}</a>
        </template>
        <template v-else-if="column.key === 'gross_credits'">
          {{ Math.round(record.gross_credits) }}
        </template>
        <template v-else-if="column.key === 'gross_cents'">
          {{ yuan(record.gross_cents) }}
        </template>
        <template v-else-if="column.key === 'agent_profit_cents'">
          <span class="profit">{{ yuan(record.agent_profit_cents) }}</span>
        </template>
      </template>
    </a-table></SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { usageApi, type CustomerUsageRow } from '@/api/usage'
import PageHeader from '@/components/ui/PageHeader.vue'
import FilterToolbar from '@/components/ui/FilterToolbar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatCard from '@/components/ui/StatCard.vue'

const router = useRouter()

const rows = ref<CustomerUsageRow[]>([])
const loading = ref(false)
// a-range-picker 在 value-format 下用字符串数组承载,空=全部。
const range = ref<[string, string] | null>(null)

const pagination = reactive({
  pageSize: 20,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 家企业`,
})

// 分→元,保留两位。
function yuan(cents: number): string {
  return ((cents || 0) / 100).toFixed(2)
}

const numSorter = (k: keyof CustomerUsageRow) => (a: CustomerUsageRow, b: CustomerUsageRow) =>
  (Number(a[k]) || 0) - (Number(b[k]) || 0)

const cols = [
  {
    title: '企业名',
    key: 'name',
    dataIndex: 'name',
    fixed: 'left' as const,
    width: 180,
    sorter: (a: CustomerUsageRow, b: CustomerUsageRow) => (a.name || '').localeCompare(b.name || '', 'zh'),
  },
  { title: '文章数', key: 'articles', dataIndex: 'articles', width: 100, align: 'right' as const, sorter: numSorter('articles') },
  { title: '配图数', key: 'images', dataIndex: 'images', width: 100, align: 'right' as const, sorter: numSorter('images') },
  { title: '测评数', key: 'metrics', dataIndex: 'metrics', width: 100, align: 'right' as const, sorter: numSorter('metrics') },
  { title: '媒体投放数', key: 'media_publishes', dataIndex: 'media_publishes', width: 120, align: 'right' as const, sorter: numSorter('media_publishes') },
  { title: '消费算力', key: 'gross_credits', dataIndex: 'gross_credits', width: 120, align: 'right' as const, sorter: numSorter('gross_credits') },
  { title: '消费金额(元)', key: 'gross_cents', dataIndex: 'gross_cents', width: 140, align: 'right' as const, sorter: numSorter('gross_cents') },
  { title: '我的差价收益(元)', key: 'agent_profit_cents', dataIndex: 'agent_profit_cents', width: 160, align: 'right' as const, sorter: numSorter('agent_profit_cents') },
]

const totalGrossYuan = computed(() => rows.value.reduce((s, r) => s + (r.gross_cents || 0), 0) / 100)
const totalProfitYuan = computed(() => rows.value.reduce((s, r) => s + (r.agent_profit_cents || 0), 0) / 100)
// 活跃企业=有任意用量的行(文章/配图/测评/媒体投放/消费任一不为 0)。
const activeCount = computed(
  () =>
    rows.value.filter(
      (r) =>
        (r.articles || 0) > 0 ||
        (r.images || 0) > 0 ||
        (r.metrics || 0) > 0 ||
        (r.media_publishes || 0) > 0 ||
        (r.gross_cents || 0) > 0 ||
        (r.gross_credits || 0) > 0,
    ).length,
)

function goDetail(r: CustomerUsageRow) {
  router.push({ name: 'customer-detail', params: { id: r.tenant_id } })
}

async function load() {
  loading.value = true
  try {
    const params: { from?: string; to?: string } = {}
    if (range.value && range.value[0] && range.value[1]) {
      params.from = range.value[0]
      params.to = range.value[1]
    }
    const { data } = await usageApi.list(params)
    rows.value = data.items || []
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '加载用量数据失败')
  } finally {
    loading.value = false
  }
}

function onRangeChange() {
  load()
}

onMounted(load)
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
}
.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}
.stat-row {
  margin-bottom: 16px;
}
.stat-card {
  background: var(--g-tone-surface);
  border-radius: 8px;
}
.name-link {
  font-weight: 500;
}
.profit {
  color: #16a34a;
  font-weight: 500;
}
</style>
