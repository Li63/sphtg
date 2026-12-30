<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="NODE FINANCE"
      title="差价配置"
      subtitle="设置卖给本节点旗下企业客户的价格。你赚取「客户价 − 你的进货价」的差价(分账在中心结算)。配置保存到中心并即时在本节点生效。"
    />

    <a-alert
      v-if="lastSynced === false"
      type="warning"
      show-icon
      class="mb-3"
      message="已保存到中心,但本地即时同步未完成;稍后会随周期同步自动生效,或刷新页面重试。"
    />

    <SectionCard>
      <a-tabs v-model:active-key="tab">
        <!-- 算力值差价 -->
        <a-tab-pane key="credit" tab="算力值差价">
          <a-table
            :columns="creditCols"
            :data-source="creditRows"
            :pagination="false"
            :loading="loading"
            row-key="action"
            size="middle"
          >
            <template #emptyText>
              <a-empty description="暂无可配置的算力值项目" />
            </template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'action'">{{ ACTION_LABEL[record.action] || record.action }}</template>
              <template v-else-if="column.key === 'cost'">{{ record.wholesale }} 算力值</template>
              <template v-else-if="column.key === 'sell'">
                <a-input-number v-model:value="sell[record.action]" :min="record.wholesale" :precision="0" />
              </template>
              <template v-else-if="column.key === 'profit'">
                {{ Math.max(0, (sell[record.action] || 0) - record.wholesale) }} 算力值
              </template>
            </template>
          </a-table>
          <div class="hint mt-2">卖给客户档需 ≥ 你的进货价;每次客户生成你赚取差额。</div>
        </a-tab-pane>

        <!-- 媒体差价 -->
        <a-tab-pane key="rules" tab="媒体差价">
          <a-alert
            class="mb-3"
            type="info"
            show-icon
            message="在「你的进货价」基础上,按区间阶梯加价卖给客户。命中:下限 ≤ 进货价 < 上限(上限 0=不限)。"
          />
          <a-table :columns="tierCols" :data-source="tiers" :pagination="false" row-key="_k" size="small">
            <template #emptyText>
              <a-empty description="暂无阶梯,点击下方「+ 加一档」新增(无阶梯 = 不加价)" />
            </template>
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'min'"><a-input-number v-model:value="record.minYuan" :min="0" /></template>
              <template v-else-if="column.key === 'max'"><a-input-number v-model:value="record.maxYuan" :min="0" /></template>
              <template v-else-if="column.key === 'type'">
                <a-select v-model:value="record.type" style="width: 110px" :options="typeOpts" />
              </template>
              <template v-else-if="column.key === 'val'">
                <a-input-number v-model:value="record.val" :min="0" :addon-after="record.type === 'percent' ? '%' : '元'" />
              </template>
              <template v-else-if="column.key === 'op'">
                <a-button type="link" danger size="small" @click="removeTier(record._k)">删除</a-button>
              </template>
            </template>
          </a-table>
          <a-space class="mt-2">
            <a-button size="small" @click="addTier">+ 加一档</a-button>
          </a-space>
        </a-tab-pane>
      </a-tabs>

      <a-button type="primary" class="mt-3" :loading="saving" @click="save">保存</a-button>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { nodeApi, type MediaTierDto } from '@/api/node'

interface TierRow {
  _k: number
  minYuan: number
  maxYuan: number
  type: string
  val: number
}

const tab = ref('credit')
const loading = ref(false)
const saving = ref(false)
// null=未保存过;true=已同步本地;false=中心已存但本地未同步(降级)。
const lastSynced = ref<boolean | null>(null)

// 算力值:四类可配置动作(与中心 ActionArticle/Image/ImageAnnotate/Metric 对齐;图片标注独立动作)
const CREDIT_ACTIONS = ['article', 'image', 'image_annotate', 'metric'] as const
const ACTION_LABEL: Record<string, string> = { article: '文章生成', image: '配图生成', image_annotate: '配图标注', metric: 'AI 测评' }
const creditRows = ref<{ action: string; wholesale: number }[]>([])
const sell = reactive<Record<string, number>>({})
const creditCols = [
  { title: '动作', key: 'action', width: 160 },
  { title: '你的进货价', key: 'cost', width: 140 },
  { title: '卖给客户(每次)', key: 'sell', width: 180 },
  { title: '你赚', key: 'profit', width: 140 },
]

// 媒体阶梯
const typeOpts = [
  { value: 'fixed', label: '固定(元)' },
  { value: 'percent', label: '百分比(%)' },
]
const tiers = ref<TierRow[]>([])
let seq = 1
const tierCols = [
  { title: '区间下限(元)', key: 'min', width: 150 },
  { title: '区间上限(元,0=不限)', key: 'max', width: 180 },
  { title: '加价方式', key: 'type', width: 140 },
  { title: '加价值', key: 'val', width: 170 },
  { title: '', key: 'op', width: 70 },
]

function addTier() {
  tiers.value.push({ _k: seq++, minYuan: 0, maxYuan: 0, type: 'fixed', val: 0 })
}
function removeTier(k: number) {
  tiers.value = tiers.value.filter((r) => r._k !== k)
}

async function load() {
  loading.value = true
  try {
    const { data } = await nodeApi.nodePricing()
    creditRows.value = (data.credit || []).map((c) => ({ action: c.action, wholesale: c.wholesale }))
    for (const c of data.credit || []) {
      // 未设客户价(0)时默认进货价(不赚),让输入框有合理初值且不低于进货价。
      sell[c.action] = c.customer_price > 0 ? c.customer_price : c.wholesale
    }
    tiers.value = (data.media_tiers || []).map((t) => ({
      _k: seq++,
      minYuan: t.min_cents / 100,
      maxYuan: t.max_cents / 100,
      type: t.type || 'fixed',
      val: t.type === 'percent' ? t.value : t.value / 100,
    }))
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '无法读取差价配置(检查与中心的连接)')
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    const wholesaleByAction: Record<string, number> = {}
    for (const r of creditRows.value) wholesaleByAction[r.action] = r.wholesale
    const credit = CREDIT_ACTIONS.map((a) => {
      const v = Math.round(sell[a] || 0)
      const w = wholesaleByAction[a] ?? 0
      // 卖价 ≤ 进货价(等于不加价)→ 发 0,令中心清除该档回落「未设」,而非写一条等于进货价的冗余客户档。
      return { action: a, amount: v <= w ? 0 : v }
    })
    const media_tiers: MediaTierDto[] = tiers.value.map((r) => ({
      min_cents: Math.round((r.minYuan || 0) * 100),
      max_cents: Math.round((r.maxYuan || 0) * 100),
      type: r.type === 'percent' ? 'percent' : 'fixed',
      value: r.type === 'percent' ? Math.round(r.val || 0) : Math.round((r.val || 0) * 100),
    }))
    const { data } = await nodeApi.saveNodePricing({ credit, media_tiers })
    lastSynced.value = data.synced
    message.success('已保存')
    await load() // 回读中心权威值,确保展示与落库一致
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.mb-3 {
  margin-bottom: 12px;
}
.mt-2 {
  margin-top: 8px;
}
.mt-3 {
  margin-top: 12px;
}
.hint {
  color: var(--g-text-3);
  font-size: 12px;
}
</style>
