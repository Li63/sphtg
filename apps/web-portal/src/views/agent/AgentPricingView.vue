<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>项目定价、试算与差价结算</h2>
        <div class="page-subtitle">支持按规格跟随平台或按比例加价；示例：底价每秒 10 点加价 20% 后 12 点，5 秒向客户收 60 点，差额 10 点</div>
      </div>
      <div class="row">
        <button class="btn" :class="{ 'btn-soft': tab === 'pricing' }" @click="tab = 'pricing'">规格定价与试算</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'settlement' }" @click="tab = 'settlement'">差价结算汇总与明细</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'logs' }" @click="tab = 'logs'">变更记录</button>
      </div>
    </div>

    <div v-if="tab === 'pricing'" class="stack">
      <div class="card">
        <div class="toolbar">
          <input v-model="search" class="input" style="width: 240px" placeholder="搜索应用、服务或模型" />
          <input v-model="batchMarkup" class="input mono" style="width: 150px" placeholder="批量加价比例 %" />
          <button class="btn" @click="applyBatchMarkup">应用至已选规格</button>
          <div class="spacer"></div>
          <button class="btn btn-primary" @click="savePricing">保存项目配置</button>
        </div>

        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>选</th>
                <th>项目 / 规格</th>
                <th>单位</th>
                <th>平台底价</th>
                <th>定价模式</th>
                <th>加价比例(%)</th>
                <th>商家售价</th>
                <th>试算</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="s in filteredSpecs" :key="s.id">
                <td><input type="checkbox" v-model="s._checked" /></td>
                <td>
                  <strong>{{ s.spec_label }}</strong>
                  <div class="field-hint mono">{{ s.app_code }} · {{ s.service_type }} · {{ s.model_code }}</div>
                </td>
                <td><span class="badge badge-blue">{{ s.billing_unit }}</span></td>
                <td class="mono">
                  <span v-if="s.base_price_points">{{ s.base_price_points }}</span>
                  <span v-else class="badge badge-amber">未定价</span>
                </td>
                <td>
                  <select v-model="s.pricing_mode" class="select" style="width: 120px">
                    <option value="follow">跟随平台</option>
                    <option value="markup_pct">按比例加价</option>
                  </select>
                </td>
                <td style="width: 110px">
                  <input v-model="s.markup_pct" class="input mono" :disabled="s.pricing_mode !== 'markup_pct'" />
                </td>
                <td class="mono"><strong>{{ calcSalePrice(s) }}</strong></td>
                <td>
                  <button class="btn btn-sm" :disabled="!s.base_price_points" @click="openQuote(s)">试算差价</button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-if="quoteSpec" class="card">
        <div class="card-title">
          <span>差价试算器 · {{ quoteSpec.spec_label }}（单位：{{ quoteSpec.billing_unit }}）</span>
          <button class="btn btn-sm" @click="quoteSpec = null">关闭</button>
        </div>
        <div class="row">
          <div class="form-field" style="width: 160px">
            <label>试算数量</label>
            <input v-model.number="quoteQty" type="number" min="1" class="input mono" />
          </div>
          <button class="btn btn-primary" style="margin-top: 18px" @click="runQuote">立即试算</button>
        </div>
        <div v-if="quoteResult" class="grid-4" style="margin-top: 12px">
          <div class="stat-card">
            <div class="stat-label">底价单价 / 售价单价</div>
            <div class="stat-value mono" style="font-size: 18px">{{ quoteResult.base_unit_price }} → {{ quoteResult.sale_unit_price }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">底价总成本</div>
            <div class="stat-value mono" style="font-size: 18px">{{ quoteResult.base_total }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">商家预计消耗</div>
            <div class="stat-value mono" style="font-size: 18px">{{ quoteResult.sale_total }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">预计差额收益</div>
            <div class="stat-value mono" style="font-size: 18px; color: var(--success)">{{ quoteResult.estimated_commission }}</div>
          </div>
        </div>
      </div>
    </div>

    <div v-if="tab === 'settlement'" class="stack">
      <div class="grid-4" v-if="summary">
        <div class="stat-card">
          <div class="stat-label">待结算差价</div>
          <div class="stat-value mono">{{ summary.pending_points }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">已入账净额</div>
          <div class="stat-value mono" style="color: var(--success)">{{ summary.settled_net_points }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">待冲回差价</div>
          <div class="stat-value mono" style="color: var(--warning)">{{ summary.pending_clawback_points }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">已冲回差价</div>
          <div class="stat-value mono" style="color: var(--brand-red)">{{ summary.clawed_back_points }}</div>
        </div>
      </div>

      <div class="card">
        <div class="card-title">按任务号差价与自有接口返还明细</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>任务编号</th>
                <th>商家</th>
                <th>服务来源</th>
                <th>客户扣费 / 退回</th>
                <th>差价 / 返还点数</th>
                <th>已冲回</th>
                <th>状态</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in details" :key="d.id">
                <td class="mono">{{ d.task_id }}</td>
                <td>{{ d.merchant_name || d.merchant_id }}</td>
                <td>
                  <span class="badge" :class="d.service_source === 'oem_own' ? 'badge-red' : 'badge-blue'">
                    {{ d.service_source === 'oem_own' ? '贴牌自有百炼返还' : '平台服务差价' }}
                  </span>
                </td>
                <td class="mono">{{ d.charged_points }} / 退 {{ d.refunded_points ?? '0.00' }}</td>
                <td class="mono">{{ d.commission_points }}</td>
                <td class="mono">{{ d.clawed_back_points ?? '0.00' }}</td>
                <td><span class="badge badge-gray">{{ d.status }}</span></td>
              </tr>
              <tr v-if="!details.length">
                <td colspan="7" class="empty-state">暂无差价结算明细</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'logs'" class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>时间</th><th>操作人</th><th>规格</th><th>变更前</th><th>变更后</th></tr></thead>
          <tbody>
            <tr v-for="l in logs" :key="l.id">
              <td class="mono">{{ String(l.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td>{{ l.operator_name || l.operator_username || '-' }}</td>
              <td class="mono">{{ l.app_code }} · {{ l.spec_key || l.target_key }}</td>
              <td class="mono">{{ l.old_value ?? '-' }}</td>
              <td class="mono">{{ l.new_value ?? '-' }}</td>
            </tr>
            <tr v-if="!logs.length"><td colspan="5" class="empty-state">暂无变更记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'pricing' | 'settlement' | 'logs'>('pricing')
const specs = ref<any[]>([])
const summary = ref<any>(null)
const details = ref<any[]>([])
const logs = ref<any[]>([])
const search = ref('')
const batchMarkup = ref('20.00')

const quoteSpec = ref<any>(null)
const quoteQty = ref(5)
const quoteResult = ref<any>(null)

const filteredSpecs = computed(() => {
  const q = search.value.trim().toLowerCase()
  if (!q) return specs.value
  return specs.value.filter((s) => `${s.app_code} ${s.service_type} ${s.model_code} ${s.spec_label}`.toLowerCase().includes(q))
})

function parseDecimalScaled(raw: string | number, scale: number): bigint | null {
  const s = String(raw ?? '').trim()
  if (!/^-?\d+(?:\.\d+)?$/.test(s)) return null
  const neg = s.startsWith('-')
  const body = neg ? s.slice(1) : s
  const [intPart, fracRaw = ''] = body.split('.')
  const fracPadded = (fracRaw + '0'.repeat(scale)).slice(0, scale)
  const val = BigInt(intPart + fracPadded)
  return neg ? -val : val
}

function calcSalePrice(s: any) {
  if (!s.base_price_points) return '未定价'
  // 与后端 Decimal ROUND_HALF_UP 完全一致的纯整数定点计算（避免浮点 10.00 * 1.2005 = 12.00 误差）
  const baseCents = parseDecimalScaled(s.base_price_points, 2)
  if (baseCents === null) return '未定价'
  if (s.pricing_mode !== 'markup_pct') {
    return `${baseCents / 100n}.${String(baseCents % 100n).padStart(2, '0')}`
  }
  const pctScaled = parseDecimalScaled(s.markup_pct || '0', 4) ?? 0n // 1% = 10000
  const factor = 1_000_000n + pctScaled // 100% = 1_000_000
  const raw = baseCents * factor
  const divisor = 1_000_000n
  const roundedCents = (raw + divisor / 2n) / divisor
  return `${roundedCents / 100n}.${String(roundedCents % 100n).padStart(2, '0')}`
}

function applyBatchMarkup() {
  let count = 0
  specs.value.forEach((s) => {
    if (s._checked && s.base_price_points) {
      s.pricing_mode = 'markup_pct'
      s.markup_pct = batchMarkup.value
      count++
    }
  })
  pushToast(count ? `已将加价 ${batchMarkup.value}% 应用到 ${count} 条规格（请点击保存生效）` : '请先勾选已定价规格', count ? 'info' : 'warn')
}

async function savePricing() {
  try {
    await api.put('/api/v1/agent/pricing/specs/batch', {
      items: specs.value.map((s) => ({
        spec_id: s.id,
        pricing_mode: s.pricing_mode,
        markup_pct: s.pricing_mode === 'markup_pct' ? String(s.markup_pct || '0.00') : '0.00',
      })),
    })
    pushToast('代理售价配置已保存', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存失败', 'error')
  }
}

function openQuote(s: any) {
  quoteSpec.value = s
  quoteQty.value = 5
  quoteResult.value = null
  runQuote()
}

async function runQuote() {
  if (!quoteSpec.value) return
  try {
    quoteResult.value = await api.post('/api/v1/agent/pricing/quote', {
      spec_id: quoteSpec.value.id,
      quantity: quoteQty.value,
    })
  } catch (e: any) {
    pushToast(e.message || '试算失败', 'error')
  }
}

async function loadAll() {
  const [sRes, sumRes, detRes, logRes] = await Promise.all([
    api.get('/api/v1/agent/pricing/specs'),
    api.get('/api/v1/agent/settlement/summary'),
    api.get('/api/v1/agent/settlement/details'),
    api.get('/api/v1/agent/pricing/logs'),
  ])
  specs.value = (Array.isArray(sRes) ? sRes : sRes?.items || []).map((x: any) => ({
    ...x,
    pricing_mode: x.pricing_mode || 'follow',
    markup_pct: x.markup_pct ?? '0.00',
    _checked: false,
  }))
  summary.value = sumRes
  details.value = Array.isArray(detRes) ? detRes : detRes?.items || []
  logs.value = Array.isArray(logRes) ? logRes : logRes?.items || []
}

onMounted(loadAll)
</script>
