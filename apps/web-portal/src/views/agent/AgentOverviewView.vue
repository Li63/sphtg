<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>{{ session.user?.agent_type === 'oem' ? '贴牌代理工作台' : '普通代理工作台' }}</h2>
        <div class="page-subtitle">实时核对可分配算力、剩余客户名额、存储配额、获批应用与待跟进客户提醒</div>
      </div>
      <button class="btn" @click="loadData">刷新数据</button>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card">
        <div class="stat-label">可分配算力余额</div>
        <div class="stat-value mono" style="color: var(--brand-red)">{{ overview.credit_balance }}</div>
        <div class="stat-sub">划拨给客户时从此处扣减，收回时退回</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">剩余客户名额</div>
        <div class="stat-value mono">{{ overview.remaining_merchants }} / {{ overview.max_merchants }}</div>
        <div class="stat-sub">已开通 {{ overview.used_merchants }} 家终端商家</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">可分配存储空间</div>
        <div class="stat-value mono">{{ overview.remaining_storage_mb }} MB</div>
        <div class="stat-sub">总额 {{ overview.total_storage_mb }} MB · 单客上限 {{ overview.max_single_merchant_storage_mb }} MB</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">已获批可售应用</div>
        <div class="stat-value">{{ (overview.allowed_app_codes || []).length }} 项</div>
        <div class="stat-sub">{{ (overview.allowed_app_codes || []).join('、') || '暂无' }}</div>
      </div>
    </div>

    <div class="grid-2" v-if="overview">
      <div class="card">
        <div class="card-title">
          <span>7 天内到期客户提醒</span>
          <span class="badge badge-amber">{{ (overview.expiring_soon_merchants || []).length }} 家</span>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>商家</th><th>账号</th><th>到期日</th></tr></thead>
            <tbody>
              <tr v-for="m in overview.expiring_soon_merchants || []" :key="m.id">
                <td>{{ m.name }}</td>
                <td class="mono">{{ m.username }}</td>
                <td class="mono">{{ String(m.expires_at || '').slice(0, 10) }}</td>
              </tr>
              <tr v-if="!(overview.expiring_soon_merchants || []).length">
                <td colspan="3" class="empty-state">暂无 7 天内到期客户</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card">
        <div class="card-title">
          <span>算力不足待跟进客户</span>
          <span class="badge badge-red">{{ (overview.low_credit_merchants || []).length }} 家</span>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>商家</th><th>账号</th><th>当前余额</th></tr></thead>
            <tbody>
              <tr v-for="m in overview.low_credit_merchants || []" :key="m.id">
                <td>{{ m.name }}</td>
                <td class="mono">{{ m.username }}</td>
                <td class="mono">{{ m.credit_balance }}</td>
              </tr>
              <tr v-if="!(overview.low_credit_merchants || []).length">
                <td colspan="3" class="empty-state">暂无算力不足客户</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast, session } from '@/store/session'

const overview = ref<any>(null)

async function loadData() {
  try {
    overview.value = await api.get('/api/v1/agent/overview')
  } catch (e: any) {
    pushToast(e.message || '加载代理工作台失败', 'error')
  }
}

onMounted(loadData)
</script>
