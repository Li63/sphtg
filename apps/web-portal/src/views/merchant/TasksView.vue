<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>统一任务中心（任务状态与退回状态分离）</h2>
        <div class="page-subtitle">支持按应用、状态与完整任务编号检索，单笔任务关联原扣款、部分/全部退回与净消耗对账</div>
      </div>
      <button class="btn" @click="loadTasks">刷新任务</button>
    </div>

    <div class="card">
      <div class="toolbar">
        <select v-model="appCode" class="select" style="width: 160px" @change="loadTasks">
          <option value="">全部应用</option>
          <option value="matrix">短视频矩阵</option>
          <option value="live">实景无人直播</option>
        </select>
        <select v-model="status" class="select" style="width: 150px" @change="loadTasks">
          <option value="">全部状态</option>
          <option value="pending">处理中</option>
          <option value="completed">已完成</option>
          <option value="failed">失败</option>
        </select>
        <input v-model="taskIdQuery" class="input mono" style="width: 240px" placeholder="按完整任务编号检索" @keyup.enter="loadTasks" />
        <button class="btn" @click="loadTasks">查询</button>
      </div>

      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>任务编号</th>
              <th>应用 / 类型</th>
              <th>任务名称</th>
              <th>状态</th>
              <th>服务来源</th>
              <th>原扣 / 退回 / 净耗</th>
              <th>创建时间</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="t in tasks" :key="t.task_id">
              <td class="mono">{{ t.task_id }}</td>
              <td>
                <span class="badge badge-blue">{{ t.app_code }}</span>
                <div class="field-hint">{{ t.task_type }}</div>
              </td>
              <td>{{ t.title }}</td>
              <td>
                <span class="badge" :class="t.status === 'completed' ? 'badge-green' : t.status === 'failed' ? 'badge-red' : 'badge-amber'">
                  {{ t.status }}
                </span>
              </td>
              <td>
                <span class="badge" :class="t.service_source === 'oem_own' ? 'badge-red' : 'badge-gray'">
                  {{ t.service_source === 'oem_own' ? '贴牌自有百炼' : '平台服务' }}
                </span>
              </td>
              <td class="mono">
                扣 {{ t.charged_points }} / <span style="color: var(--success)">退 {{ t.refunded_points }}</span> / <strong>净 {{ t.net_points }}</strong>
              </td>
              <td class="mono">{{ String(t.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td>
                <button class="btn btn-sm" @click="openDetail(t.task_id)">任务详情</button>
              </td>
            </tr>
            <tr v-if="!tasks.length">
              <td colspan="8" class="empty-state">暂无任务记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="detail" class="modal-mask" @click.self="detail = null">
      <div class="modal-box">
        <div class="modal-header">
          <h3>任务详情 · <span class="mono">{{ detail.task_id }}</span></h3>
          <button class="btn btn-sm" @click="detail = null">关闭</button>
        </div>
        <div class="grid-3" style="margin-bottom: 14px">
          <div class="stat-card">
            <div class="stat-label">原始扣除</div>
            <div class="stat-value mono" style="font-size: 18px">{{ detail.charged_points }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">累计退回</div>
            <div class="stat-value mono" style="font-size: 18px; color: var(--success)">{{ detail.refunded_points }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">当前净消耗</div>
            <div class="stat-value mono" style="font-size: 18px; color: var(--brand-red)">{{ detail.net_points }}</div>
          </div>
        </div>

        <div class="alert alert-info" v-if="detail.result_url">
          产物链接：<a :href="detail.result_url" target="_blank">{{ detail.result_url }}</a>
        </div>
        <div class="alert alert-red" v-if="detail.error_message">失败说明：{{ detail.error_message }}</div>

        <div class="card" style="background: var(--bg-subtle); margin-bottom: 12px">
          <div class="card-title" style="margin-bottom: 8px">验收演示：模拟部分退回 / 失败全退（幂等联动代理差价冲回）</div>
          <div class="row">
            <input v-model="simRefundPoints" class="input mono" style="width: 140px" placeholder="退回点数" />
            <input v-model="simRefundReason" class="input" style="flex: 1" placeholder="退回原因" />
            <button class="btn btn-sm btn-primary" :disabled="refundSubmitting" @click="simulateRefund">
              {{ refundSubmitting ? '退回入账中...' : '触发退回入账' }}
            </button>
          </div>
        </div>

        <div class="card-title">该任务关联的全部算力流水</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>流水号</th><th>类型</th><th>变动</th><th>变动后余额</th><th>备注</th></tr></thead>
            <tbody>
              <tr v-for="l in detail.ledgers || []" :key="l.id">
                <td class="mono">{{ l.ledger_no || l.id }}</td>
                <td>{{ l.change_type || l.entry_type }}</td>
                <td class="mono">{{ l.delta_points }}</td>
                <td class="mono">{{ l.balance_after }}</td>
                <td>{{ l.reason || '-' }}</td>
              </tr>
              <tr v-if="!(detail.ledgers || []).length"><td colspan="5" class="empty-state">无扣费记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const tasks = ref<any[]>([])
const appCode = ref('')
const status = ref('')
const taskIdQuery = ref('')
const detail = ref<any>(null)
const simRefundPoints = ref('10.00')
const simRefundReason = ref('验收测试部分退回')
const refundSubmitting = ref(false)
const refundIdemKey = ref('')

watch([simRefundPoints, simRefundReason], () => {
  refundIdemKey.value = makeIdempotencyKey('sim_refund')
})

async function loadTasks() {
  try {
    const res = await api.get('/api/v1/merchant/tasks', {
      app_code: appCode.value,
      status: status.value,
      task_id: taskIdQuery.value.trim(),
    })
    tasks.value = Array.isArray(res) ? res : res?.items || []
  } catch (e: any) {
    pushToast(e.message || '加载任务列表失败', 'error')
  }
}

async function openDetail(tid: string) {
  try {
    detail.value = await api.get(`/api/v1/merchant/tasks/${tid}`)
    refundIdemKey.value = makeIdempotencyKey('sim_refund')
  } catch (e: any) {
    pushToast(e.message || '加载任务详情失败', 'error')
  }
}

async function simulateRefund() {
  if (!detail.value || refundSubmitting.value) return
  refundSubmitting.value = true
  try {
    await api.post(
      `/api/v1/merchant/tasks/${detail.value.task_id}/refund-simulate`,
      { refund_points: simRefundPoints.value, reason: simRefundReason.value },
      { idempotencyKey: refundIdemKey.value || makeIdempotencyKey('sim_refund') },
    )
    pushToast('任务退回已入账，余额与代理差价冲回已联动更新', 'success')
    refundIdemKey.value = makeIdempotencyKey('sim_refund')
    await openDetail(detail.value.task_id)
    await loadTasks()
    await refreshMerchantSummary()
  } catch (e: any) {
    pushToast(e.message || '模拟退回失败', 'error')
  } finally {
    refundSubmitting.value = false
  }
}

onMounted(loadTasks)
</script>
