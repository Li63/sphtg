<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>财务中心（算力消耗与退回对账）</h2>
        <div class="page-subtitle">算力账务与未来团购实收货款严格分开核算，支持按任务号筛选并导出 CSV 对账明细</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" :class="{ 'btn-soft': range === 'today' }" @click="setRange('today')">今天</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': range === '7d' }" @click="setRange('7d')">近 7 天</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': range === '30d' }" @click="setRange('30d')">近 30 天</button>
        <button class="btn btn-primary btn-sm" @click="exportCsv">导出对账 CSV</button>
      </div>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card">
        <div class="stat-label">当前可用算力</div>
        <div class="stat-value mono">{{ overview.credit_balance }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">本期原始扣除</div>
        <div class="stat-value mono" style="color: var(--brand-red)">{{ overview.charged_points }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">本期任务退回</div>
        <div class="stat-value mono" style="color: var(--success)">{{ overview.refunded_points }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">本期净消耗（{{ overview.charge_count ?? 0 }} 笔）</div>
        <div class="stat-value mono">{{ overview.net_points }}</div>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <input v-model="taskId" class="input mono" style="width: 240px" placeholder="按业务号 / 任务号查账" @keyup.enter="applyFilter" />
        <select v-model="scene" class="select" style="width: 170px" @change="applyFilter">
          <option value="">全部业务场景</option>
          <option value="matrix">短视频矩阵</option>
          <option value="live">实景无人直播</option>
          <option value="adjust">算力划拨/调整</option>
        </select>
        <button class="btn" @click="applyFilter">查询</button>
        <span v-if="taskId.trim()" class="badge badge-amber">单任务对账模式：顶部汇总与 CSV 导出已同步按任务 {{ taskId.trim() }} 过滤</span>
      </div>

      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>流水号</th><th>业务场景</th><th>类型</th><th>变动点数</th><th>变动后余额</th><th>任务原扣 / 退回 / 净耗</th><th>关联任务号</th><th>说明</th><th>时间</th></tr>
          </thead>
          <tbody>
            <tr v-for="l in ledgers" :key="l.id">
              <td class="mono">{{ l.ledger_no || l.id }}</td>
              <td><span class="badge badge-blue">{{ l.app_code || l.scene || '-' }}</span></td>
              <td><span class="badge badge-gray">{{ l.change_type || l.entry_type }}</span></td>
              <td class="mono" :style="{ color: Number(l.delta_points) < 0 ? 'var(--brand-red)' : 'var(--success)' }">{{ l.delta_points }}</td>
              <td class="mono">{{ l.balance_after }}</td>
              <td class="mono">
                <span v-if="l.charged_points !== undefined">扣 {{ l.charged_points }} / 退 {{ l.refunded_points ?? '0.00' }} / 净 {{ l.net_points ?? '0.00' }}</span>
                <span v-else>-</span>
              </td>
              <td class="mono">{{ l.task_id || '-' }}</td>
              <td>{{ l.reason || '-' }}</td>
              <td class="mono">{{ String(l.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
            </tr>
            <tr v-if="!ledgers.length"><td colspan="9" class="empty-state">暂无算力流水记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api, getStoredToken } from '@/api/client'
import { pushToast } from '@/store/session'

const range = ref<'today' | '7d' | '30d'>('30d')
const overview = ref<any>(null)
const ledgers = ref<any[]>([])
const taskId = ref('')
const scene = ref('')

async function loadOverview() {
  const tid = taskId.value.trim()
  overview.value = await api.get('/api/v1/merchant/finance/overview', {
    range: tid ? '' : range.value,
    task_id: tid,
    app_code: scene.value,
  })
}

async function loadLedgers() {
  const res = await api.get('/api/v1/merchant/finance/ledgers', {
    task_id: taskId.value.trim(),
    app_code: scene.value,
    range: taskId.value.trim() ? '' : range.value,
  })
  ledgers.value = Array.isArray(res) ? res : res?.items || []
}

async function applyFilter() {
  await Promise.all([loadOverview(), loadLedgers()])
}

async function setRange(r: 'today' | '7d' | '30d') {
  range.value = r
  await applyFilter()
}

async function exportCsv() {
  try {
    const sp = new URLSearchParams()
    if (taskId.value.trim()) sp.set('task_id', taskId.value.trim())
    if (scene.value) sp.set('app_code', scene.value)
    if (!taskId.value.trim()) sp.set('range', range.value)
    const q = sp.toString()
    const resp = await fetch(`/api/v1/merchant/finance/ledgers/export${q ? '?' + q : ''}`, {
      headers: { Authorization: `Bearer ${getStoredToken()}` },
    })
    if (!resp.ok) throw new Error('导出失败')
    const blob = await resp.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `算力对账明细_${taskId.value.trim() || range.value}_${new Date().toISOString().slice(0, 10)}.csv`
    a.click()
    URL.revokeObjectURL(url)
    pushToast('CSV 对账明细已按当前筛选条件导出', 'success')
  } catch (e: any) {
    pushToast(e.message || '导出失败', 'error')
  }
}

onMounted(async () => {
  await Promise.all([loadOverview(), loadLedgers()])
})
</script>
