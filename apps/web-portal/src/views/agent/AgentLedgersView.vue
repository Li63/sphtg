<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>双方账户流水核对</h2>
        <div class="page-subtitle">严格分离“代理账户流水”与“下属客户算力消耗与退回流水”，便于按流水号与任务号交叉核账</div>
      </div>
      <div class="row">
        <button class="btn" :class="{ 'btn-soft': tab === 'self' }" @click="tab = 'self'">代理账户流水</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'merchants' }" @click="tab = 'merchants'">客户算力流水</button>
        <button class="btn" @click="loadAll">刷新</button>
      </div>
    </div>

    <div v-if="tab === 'self'" class="card">
      <div class="card-title">代理自身账户余额变动流水</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>流水号</th><th>类型</th><th>变动点数</th><th>变动后余额</th><th>关联客户 / 任务</th><th>原因</th><th>时间</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in selfLedgers" :key="r.id">
              <td class="mono">{{ r.ledger_no || r.id }}</td>
              <td><span class="badge badge-blue">{{ r.change_type || r.entry_type }}</span></td>
              <td class="mono" :style="{ color: Number(r.delta_points) < 0 ? 'var(--brand-red)' : 'var(--success)' }">{{ r.delta_points }}</td>
              <td class="mono">{{ r.balance_after }}</td>
              <td class="mono">{{ r.task_id || r.merchant_name || '-' }}</td>
              <td>{{ r.reason || '-' }}</td>
              <td class="mono">{{ String(r.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
            </tr>
            <tr v-if="!selfLedgers.length"><td colspan="7" class="empty-state">暂无代理账户流水</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="tab === 'merchants'" class="card">
      <div class="card-title">下属客户消费、划拨与退回流水</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>流水号</th><th>商家</th><th>变动类型</th><th>变动点数</th><th>变动后余额</th><th>任务号</th><th>场景 / 备注</th><th>时间</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in merchantLedgers" :key="r.id">
              <td class="mono">{{ r.ledger_no || r.id }}</td>
              <td>{{ r.merchant_name || r.merchant_id }}</td>
              <td><span class="badge badge-gray">{{ r.change_type || r.entry_type }}</span></td>
              <td class="mono" :style="{ color: Number(r.delta_points) < 0 ? 'var(--brand-red)' : 'var(--success)' }">{{ r.delta_points }}</td>
              <td class="mono">{{ r.balance_after }}</td>
              <td class="mono">{{ r.task_id || '-' }}</td>
              <td>{{ r.reason || r.scene || '-' }}</td>
              <td class="mono">{{ String(r.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
            </tr>
            <tr v-if="!merchantLedgers.length"><td colspan="8" class="empty-state">暂无客户算力流水</td></tr>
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

const tab = ref<'self' | 'merchants'>('self')
const selfLedgers = ref<any[]>([])
const merchantLedgers = ref<any[]>([])

async function loadAll() {
  try {
    const [s, m] = await Promise.all([
      api.get('/api/v1/agent/ledgers/self'),
      api.get('/api/v1/agent/ledgers/merchants'),
    ])
    selfLedgers.value = Array.isArray(s) ? s : s?.items || []
    merchantLedgers.value = Array.isArray(m) ? m : m?.items || []
  } catch (e: any) {
    pushToast(e.message || '加载流水失败', 'error')
  }
}

onMounted(loadAll)
</script>
