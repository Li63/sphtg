<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>总后台 · 平台经营概览</h2>
        <div class="page-subtitle">直属客户、普通代理与贴牌代理全局经营、配额及流水对账</div>
      </div>
      <button class="btn" @click="loadAll">刷新数据</button>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card">
        <div class="stat-label">代理总数</div>
        <div class="stat-value">{{ overview.agent_count ?? overview.total_agents ?? 0 }}</div>
        <div class="stat-sub">普通代理 {{ overview.normal_agent_count ?? 0 }} · 贴牌代理 {{ overview.oem_agent_count ?? 0 }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">终端商家总数</div>
        <div class="stat-value">{{ overview.merchant_count ?? overview.total_merchants ?? 0 }}</div>
        <div class="stat-sub">直属 {{ overview.direct_merchant_count ?? 0 }} · 代理归属 {{ overview.agent_merchant_count ?? 0 }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">平台累计任务消耗</div>
        <div class="stat-value mono">{{ overview.total_charged_points ?? '0.00' }}</div>
        <div class="stat-sub">累计退回 {{ overview.total_refunded_points ?? '0.00' }} 点</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">平台净消耗算力</div>
        <div class="stat-value mono" style="color: var(--brand-red)">{{ overview.total_net_points ?? '0.00' }}</div>
        <div class="stat-sub">支持按任务编号核对扣除、退回与代理差价</div>
      </div>
    </div>

    <div class="card">
      <div class="card-title">
        <span>平台全局账户流水（客户账本 / 代理账本分开核对）</span>
        <div class="row">
          <button class="btn btn-sm" :class="{ 'btn-soft': ledgerType === 'merchant' }" @click="switchLedger('merchant')">客户算力流水</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': ledgerType === 'agent' }" @click="switchLedger('agent')">代理账户流水</button>
        </div>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>流水号</th>
              <th>账户</th>
              <th>变动类型</th>
              <th>变动点数</th>
              <th>变动后余额</th>
              <th>关联任务号</th>
              <th>原因 / 备注</th>
              <th>时间</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in ledgers" :key="row.id">
              <td class="mono">{{ row.ledger_no || row.id }}</td>
              <td>{{ row.account_name || row.merchant_name || row.agent_name || row.merchant_id || row.agent_id }}</td>
              <td><span class="badge badge-gray">{{ row.change_type || row.entry_type }}</span></td>
              <td class="mono" :style="{ color: Number(row.delta_points) < 0 ? 'var(--brand-red)' : 'var(--success)' }">
                {{ row.delta_points }}
              </td>
              <td class="mono">{{ row.balance_after }}</td>
              <td class="mono">{{ row.task_id || '-' }}</td>
              <td>{{ row.reason || row.remark || '-' }}</td>
              <td class="mono">{{ String(row.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
            </tr>
            <tr v-if="!ledgers.length">
              <td colspan="8" class="empty-state">暂无流水记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const overview = ref<any>(null)
const ledgers = ref<any[]>([])
const ledgerType = ref<'merchant' | 'agent'>('merchant')

async function loadAll() {
  try {
    overview.value = await api.get('/api/v1/admin/overview')
    await loadLedgers()
  } catch (e: any) {
    pushToast(e.message || '加载平台概览失败', 'error')
  }
}

async function loadLedgers() {
  const res = await api.get('/api/v1/admin/ledgers', { ledger_type: ledgerType.value })
  ledgers.value = Array.isArray(res) ? res : res?.items || res?.[ledgerType.value + '_ledgers'] || []
}

function switchLedger(t: 'merchant' | 'agent') {
  ledgerType.value = t
  loadLedgers()
}

onMounted(loadAll)
</script>
