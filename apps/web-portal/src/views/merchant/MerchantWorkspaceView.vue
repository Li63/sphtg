<template>
  <div class="stack" v-if="ws">
    <div class="page-header">
      <div>
        <h2>商家工作台 · {{ ws.merchant?.name || session.user?.display_name }}</h2>
        <div class="page-subtitle">一站式查看可用算力、到期时间、素材空间、近期趋势与已授权应用入口</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" :class="{ 'btn-soft': trendRange === '7d' }" @click="trendRange = '7d'">近 7 天</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': trendRange === '30d' }" @click="trendRange = '30d'">近 30 天</button>
        <button class="btn btn-sm" @click="loadWorkspace">刷新数据</button>
      </div>
    </div>

    <div v-if="!ws.onboarding_completed" class="card" style="border-left: 4px solid var(--brand-red)">
      <div class="card-title">
        <span>四步新手引导（首次开户推荐路径）</span>
        <button class="btn btn-sm btn-primary" @click="completeOnboarding">完成引导</button>
      </div>
      <div class="grid-4">
        <div class="stat-card">
          <div class="stat-label">第 1 步</div>
          <div style="font-weight: 700; margin: 4px 0">完善资料</div>
          <div class="field-hint">核对商家归属、有效期与可用算力</div>
        </div>
        <div class="stat-card" style="cursor: pointer" @click="router.push('/merchant/assets')">
          <div class="stat-label">第 2 步</div>
          <div style="font-weight: 700; margin: 4px 0; color: var(--brand-red)">准备素材 →</div>
          <div class="field-hint">上传门店实拍视频、包装图或音频</div>
        </div>
        <div class="stat-card" style="cursor: pointer" @click="enterFirstAuthorizedApp">
          <div class="stat-label">第 3 步</div>
          <div style="font-weight: 700; margin: 4px 0; color: var(--brand-red)">选择已授权应用 →</div>
          <div class="field-hint">进入合同已开通的业务工作台</div>
        </div>
        <div class="stat-card" style="cursor: pointer" @click="router.push('/merchant/tasks')">
          <div class="stat-label">第 4 步</div>
          <div style="font-weight: 700; margin: 4px 0; color: var(--brand-red)">跟踪任务 →</div>
          <div class="field-hint">查看进度、成片与退回净消耗</div>
        </div>
      </div>
    </div>

    <div class="grid-4">
      <div class="stat-card">
        <div class="stat-label">可用算力余额</div>
        <div class="stat-value mono" style="color: var(--brand-red)">{{ ws.credit_balance ?? ws.merchant?.credit_balance }}</div>
        <div class="stat-sub">本期累计扣除 {{ ws.period_charged_points ?? '0.00' }} · 退回 {{ ws.period_refunded_points ?? '0.00' }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">服务有效期</div>
        <div class="stat-value mono" style="font-size: 20px">{{ String(ws.expires_at ?? ws.merchant?.expires_at ?? '长期有效').slice(0, 10) }}</div>
        <div class="stat-sub">归属：{{ ws.merchant?.owner_type || 'direct' }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">共享素材空间占用</div>
        <div class="stat-value mono" style="font-size: 20px">{{ usedMb }} / {{ ws.storage_limit_mb ?? ws.merchant?.storage_limit_mb }} MB</div>
        <div class="stat-sub">上传预占 {{ reservedMb }} MB · 共 {{ ws.asset_total_count ?? 0 }} 个原文件</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">已授权应用数</div>
        <div class="stat-value">{{ (ws.authorized_apps || []).length }} 项</div>
        <div class="stat-sub">仅展示合同已开通应用，缺项请联系服务商</div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-title">
          <span>已授权应用</span>
          <input v-model="appSearch" class="input" style="width: 210px" placeholder="搜索已开通应用名" />
        </div>
        <div class="grid-2">
          <div
            v-for="app in filteredApps"
            :key="app.app_code"
            class="stat-card"
            style="cursor: pointer"
            @click="enterApp(app.app_code)"
          >
            <div class="row" style="justify-content: space-between">
              <strong>{{ app.display_name }}</strong>
              <span class="badge" :class="isReadyApp(app.app_code) ? 'badge-red' : 'badge-gray'">
                {{ appTag(app.app_code) }}
              </span>
            </div>
            <div class="field-hint" style="margin-top: 6px">{{ app.description }}</div>
          </div>
          <div v-if="!filteredApps.length" class="empty-state" style="grid-column: 1 / -1">
            未找到匹配应用，请清空搜索词或联系服务商核对应用授权清单
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-title">
          <span>分类素材概览 & 近期消耗趋势（{{ trendRange === '7d' ? '近 7 天' : '近 30 天' }}）</span>
          <button class="btn btn-sm" @click="router.push('/merchant/assets')">管理素材</button>
        </div>
        <div class="grid-4" style="margin-bottom: 14px">
          <div class="stat-card">
            <div class="stat-label">视频</div>
            <div class="stat-value" style="font-size: 18px">{{ ws.asset_counts?.video ?? 0 }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">图片</div>
            <div class="stat-value" style="font-size: 18px">{{ ws.asset_counts?.image ?? 0 }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">音频</div>
            <div class="stat-value" style="font-size: 18px">{{ ws.asset_counts?.audio ?? 0 }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">文档</div>
            <div class="stat-value" style="font-size: 18px">{{ ws.asset_counts?.doc ?? 0 }}</div>
          </div>
        </div>

        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>日期</th><th>业务扣除</th><th>任务退回</th><th>净消耗</th></tr></thead>
            <tbody>
              <tr v-for="t in trendRows" :key="t.date">
                <td class="mono">{{ t.date }}</td>
                <td class="mono">{{ t.charged_points }}</td>
                <td class="mono" style="color: var(--success)">{{ t.refunded_points }}</td>
                <td class="mono"><strong>{{ t.net_points }}</strong></td>
              </tr>
              <tr v-if="!trendRows.length"><td colspan="4" class="empty-state">所选周期暂无消耗记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import { pushToast, refreshMerchantSummary, session } from '@/store/session'

const router = useRouter()
const ws = ref<any>(null)
const trendRange = ref<'7d' | '30d'>('7d')
const appSearch = ref('')

const usedMb = computed(() => (((ws.value?.storage_used_bytes ?? ws.value?.merchant?.storage_used_bytes ?? 0) as number) / 1048576).toFixed(2))
const reservedMb = computed(() => (((ws.value?.storage_reserved_bytes ?? ws.value?.merchant?.storage_reserved_bytes ?? 0) as number) / 1048576).toFixed(2))

const filteredApps = computed(() => {
  const list = ws.value?.authorized_apps || []
  const q = appSearch.value.trim().toLowerCase()
  if (!q) return list
  return list.filter((a: any) => `${a.display_name} ${a.app_code} ${a.description}`.toLowerCase().includes(q))
})

const trendRows = computed(() => {
  const map = ws.value?.trends || {}
  return map[trendRange.value] || ws.value?.trend || []
})

const APP_ROUTE_MAP: Record<string, string> = {
  matrix: '/merchant/matrix',
  live: '/merchant/live',
  group_buy: '/merchant/group-buy',
  store_qr: '/merchant/store-qr',
  nfc: '/merchant/nfc',
  digital_human: '/merchant/digital-human',
  viral_clone: '/merchant/viral-clone',
  shop_review: '/merchant/shop-review',
  short_drama: '/merchant/short-drama',
  ecom_detail: '/merchant/ecom-detail',
  crm: '/merchant/crm',
  map_leads: '/merchant/map-leads',
  moments_ad: '/merchant/moments-ad',
  geo: '/merchant/geo',
  geo_city: '/merchant/geo-city',
}

function isReadyApp(code: string) {
  return Boolean(APP_ROUTE_MAP[code])
}

function appTag(code: string) {
  if (code === 'geo' || code === 'geo_city') return '内嵌引擎'
  if (code === 'store_qr' || code === 'crm') return '免算力'
  if (APP_ROUTE_MAP[code]) return '可用'
  return '规划中'
}

function enterApp(code: string) {
  const target = APP_ROUTE_MAP[code]
  if (target) router.push(target)
  else pushToast(`应用「${code}」暂未配置入口路由`, 'info')
}

function enterFirstAuthorizedApp() {
  const first = (ws.value?.authorized_apps || [])[0]
  if (!first) {
    pushToast('当前账号暂未开通任何应用，请联系服务商核对授权', 'warn')
    return
  }
  enterApp(first.app_code)
}

async function loadWorkspace() {
  try {
    ws.value = await api.get('/api/v1/merchant/workspace')
    session.merchantSummary = ws.value
  } catch (e: any) {
    pushToast(e.message || '加载工作台失败', 'error')
  }
}

async function completeOnboarding() {
  try {
    await api.post('/api/v1/merchant/workspace/onboarding/complete')
    pushToast('已完成首次引导', 'success')
    await loadWorkspace()
    await refreshMerchantSummary()
  } catch (e: any) {
    pushToast(e.message || '操作失败', 'error')
  }
}

onMounted(loadWorkspace)
</script>
