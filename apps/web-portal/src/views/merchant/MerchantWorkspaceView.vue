<template>
  <div class="stack" v-if="ws">
    <div class="page-header">
      <div>
        <h2>老板经营工作台 · {{ ws.merchant?.name || session.user?.display_name }}</h2>
        <div class="page-subtitle">算力余量与消耗、素材资产、自媒体账号、团购核销与每日待办一眼掌握</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" :class="{ 'btn-soft': trendRange === '7d' }" @click="setTrendRange('7d')">近 7 天</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': trendRange === '30d' }" @click="setTrendRange('30d')">近 30 天</button>
        <button class="btn btn-primary btn-sm" @click="router.push(bestVideoPath)">+ 快速做视频</button>
        <button class="btn btn-sm" @click="loadWorkspace">刷新驾驶舱</button>
      </div>
    </div>

    <!-- 一、老板 6 维核心经营指标卡 -->
    <div class="kpi-6">
      <div class="stat-card kpi-highlight">
        <div class="stat-label">可用算力余额</div>
        <div class="stat-value mono" style="color: var(--brand-red)">{{ ws.credit_balance ?? '0.00' }}</div>
        <div class="stat-sub">到期倒计时：<strong>{{ dash.days_remaining ?? '-' }} 天</strong>（{{ String(ws.expires_at || '').slice(0, 10) }}）</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">累计净消耗算力</div>
        <div class="stat-value mono">{{ dash.total_net_points ?? ws.period_net_points ?? '0.00' }}</div>
        <div class="stat-sub">总扣 {{ dash.total_charged_points ?? ws.period_charged_points ?? '0.00' }} · 退回 <span style="color: var(--success)">{{ dash.total_refunded_points ?? '0.00' }}</span></div>
      </div>
      <div class="stat-card">
        <div class="stat-label">本月净消耗算力</div>
        <div class="stat-value mono">{{ dash.month_net_points ?? ws.period_net_points ?? '0.00' }}</div>
        <div class="stat-sub">
          <a href="javascript:void(0)" style="color: var(--brand-red)" @click="router.push('/merchant/finance')">查看算力明细账单 ›</a>
        </div>
      </div>
      <div class="stat-card" style="cursor: pointer" @click="router.push('/merchant/assets')">
        <div class="stat-label">素材库文件与空间</div>
        <div class="stat-value mono">{{ ws.asset_total_count ?? 0 }} <span style="font-size: 13px; font-weight: 500">个</span></div>
        <div class="progress-bar"><div class="progress-fill" :style="{ width: `${Math.min(100, dash.storage_usage_pct ?? storagePct)}%` }"></div></div>
        <div class="stat-sub">{{ usedMb }} / {{ ws.storage_limit_mb ?? 0 }} MB（视频 {{ ws.asset_counts?.video ?? 0 }} · 图 {{ ws.asset_counts?.image ?? 0 }} · 音 {{ ws.asset_counts?.audio ?? 0 }}）</div>
      </div>
      <div class="stat-card" style="cursor: pointer" @click="router.push('/merchant/matrix')">
        <div class="stat-label">视频矩阵与发布演示</div>
        <div class="stat-value mono">{{ dash.matrix_account_count ?? 0 }} <span style="font-size: 13px; font-weight: 500">个账号</span></div>
        <div class="stat-sub">已保存登录态 {{ dash.matrix_cookie_ready_count ?? 0 }} 个 · 发布记录共 <strong>{{ dash.matrix_publish_count ?? 0 }}</strong> 条</div>
        <div class="stat-sub">模拟完成 {{ dash.matrix_demo_count ?? '—' }} 条，未外发 · 排队 {{ dash.matrix_queued_count ?? '—' }} 条，尚未执行</div>
      </div>
      <div class="stat-card" style="cursor: pointer" @click="router.push('/merchant/group-buy')">
        <div class="stat-label">视频号团购经营</div>
        <div class="stat-value mono">{{ dash.group_buy_order_count ?? 0 }} <span style="font-size: 13px; font-weight: 500">笔订单</span></div>
        <div class="stat-sub">在售套餐 {{ dash.group_buy_on_sale_product_count ?? dash.group_buy_product_count ?? 0 }} · 已核销 {{ dash.group_buy_verified_count ?? 0 }} · POI {{ dash.group_buy_enabled_poi_count ?? dash.group_buy_poi_count ?? 0 }}</div>
      </div>
    </div>

    <!-- 二、老板今日要干什么：5 步经营导航待办清单 -->
    <div class="card stack" style="gap: 10px; border-left: 4px solid var(--brand-red)">
      <div class="row" style="justify-content: space-between">
        <div>
          <strong style="font-size: 15px">🧭 老板今日经营导航</strong>
          <div class="field-hint">绿色代表已就绪，点击任意一步即可直达对应操作台</div>
        </div>
        <button v-if="!ws.onboarding_completed" class="btn btn-sm" @click="completeOnboarding">标记新手引导完成</button>
      </div>
      <div class="checklist-5">
        <div
          v-for="(item, idx) in checklist"
          :key="item.key"
          class="check-card"
          :class="{ done: item.done }"
          @click="router.push(item.path)"
        >
          <div class="row" style="justify-content: space-between">
            <span class="step-num">{{ idx + 1 }}</span>
            <span class="badge" :class="item.done ? 'badge-green' : 'badge-amber'">{{ item.done ? '已就绪' : '待完善' }}</span>
          </div>
          <div style="font-weight: 700; font-size: 13px; margin-top: 8px">{{ item.title }}</div>
          <div class="field-hint" style="margin-top: 4px">{{ item.metric }}</div>
          <div style="margin-top: 8px; font-size: 12px; font-weight: 600; color: var(--brand-red)">立即前往 →</div>
        </div>
      </div>
    </div>

    <!-- 三、下栏：左侧消耗趋势+最近任务/发布动态；右侧高频应用直达 -->
    <div class="grid-2">
      <div class="stack">
        <!-- 算力消耗可视化 -->
        <div class="card stack">
          <div class="card-title">
            <span>算力消耗趋势（{{ trendRange === '7d' ? '近 7 天' : '近 30 天' }}）</span>
            <span class="field-hint mono">净消耗 {{ periodNetComputed }} 点</span>
          </div>
          <div v-if="trendRows.length" class="mini-bars">
            <div v-for="t in trendRows.slice(-10)" :key="t.date" class="bar-col" :title="`${t.date}: 扣除 ${t.charged_points} / 净耗 ${t.net_points}`">
              <div class="bar-val mono">{{ Number(t.net_points) > 0 ? t.net_points : '' }}</div>
              <div class="bar-track">
                <div class="bar-fill" :style="{ height: `${Math.max(6, Math.round((Number(t.net_points) / maxTrendVal) * 100))}%` }"></div>
              </div>
              <div class="bar-date mono">{{ String(t.date).slice(5) }}</div>
            </div>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>日期</th><th>业务扣除</th><th>任务退回</th><th>净消耗</th></tr></thead>
              <tbody>
                <tr v-for="t in trendRows.slice(-7).reverse()" :key="t.date">
                  <td class="mono">{{ t.date }}</td>
                  <td class="mono">{{ t.charged_points }}</td>
                  <td class="mono" style="color: var(--success)">{{ t.refunded_points }}</td>
                  <td class="mono"><strong>{{ t.net_points }}</strong></td>
                </tr>
                <tr v-if="!trendRows.length"><td colspan="4" class="empty-state">所选周期暂无算力消耗记录</td></tr>
              </tbody>
            </table>
          </div>
        </div>

        <!-- 最近创作任务与发布动态 -->
        <div class="card stack">
          <div class="card-title">
            <span>最近成片任务与发布记录</span>
            <div class="row" style="gap: 6px">
              <button class="btn btn-sm" @click="router.push('/merchant/tasks')">全部任务</button>
              <button class="btn btn-sm" @click="router.push('/merchant/matrix?tab=records')">发布记录</button>
            </div>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>类型 / 标题</th><th>状态</th><th>算力/平台</th><th>时间</th></tr></thead>
              <tbody>
                <tr v-for="t in (dash.recent_tasks || []).slice(0, 5)" :key="t.task_id">
                  <td><span class="badge badge-blue">{{ t.app_code }}</span> <strong>{{ t.title || t.task_id }}</strong></td>
                  <td><span class="badge" :class="t.status === 'completed' ? 'badge-green' : 'badge-amber'">{{ t.status }}</span></td>
                  <td class="mono">{{ t.charged_points }} 点</td>
                  <td class="field-hint mono">{{ String(t.created_at || '').slice(5, 16).replace('T', ' ') }}</td>
                </tr>
                <tr v-for="p in (dash.recent_publishes || []).slice(0, 3)" :key="'pub_' + p.id">
                  <td><span class="badge badge-gray">矩阵</span> <strong>{{ p.title }}</strong></td>
                  <td><span class="badge" :class="publishStatus(p).badge">{{ publishStatus(p).label }}</span></td>
                  <td class="field-hint">{{ p.account_name || p.platform }}</td>
                  <td class="field-hint mono">{{ String(p.created_at || '').slice(5, 16).replace('T', ' ') }}</td>
                </tr>
                <tr v-if="!(dash.recent_tasks || []).length && !(dash.recent_publishes || []).length">
                  <td colspan="4" class="empty-state">暂无近期任务或发布动态，去试试「图片生成」或「视频生成」吧！</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- 右侧：高频核心业务入口 + 全量授权应用 -->
      <div class="card stack">
        <div class="card-title">
          <span>快捷业务入口 & 已授权应用（{{ (ws.authorized_apps || []).length }} 项）</span>
          <input v-model="appSearch" class="input" style="width: 180px" placeholder="搜索应用名" />
        </div>

        <div class="quick-grid">
          <button class="quick-tile" @click="router.push('/merchant/shop-design')">
            <span class="qt-ico">🏪</span>
            <strong>店铺设计(小程序)</strong>
            <span class="field-hint">4 Tab 团购装修与发包</span>
          </button>
          <button class="quick-tile" @click="router.push(bestImagePath)">
            <span class="qt-ico">🖼️</span>
            <strong>图片生成画廊</strong>
            <span class="field-hint">产品图 / 宣传图 / 6屏详情</span>
          </button>
          <button class="quick-tile" @click="router.push(bestVideoPath)">
            <span class="qt-ico">🎬</span>
            <strong>视频生成画廊</strong>
            <span class="field-hint">AI 探店 / AI 短剧带货</span>
          </button>
          <button class="quick-tile" @click="router.push('/merchant/viral-clone')">
            <span class="qt-ico">🔥</span>
            <strong>一键追爆款</strong>
            <span class="field-hint">链接拆解 → 数字人口播稿</span>
          </button>
          <button class="quick-tile" @click="router.push('/merchant/matrix')">
            <span class="qt-ico">📡</span>
            <strong>视频矩阵与发布演示</strong>
            <span class="field-hint">账号管理 · 混剪 · 模拟发布</span>
          </button>
          <button class="quick-tile" @click="router.push('/merchant/group-buy')">
            <span class="qt-ico">🎟️</span>
            <strong>视频号团购 & POI</strong>
            <span class="field-hint">商品 · 核销 · POI 挂载</span>
          </button>
        </div>

        <div class="card-title" style="margin-top: 6px">合同已开通应用清单</div>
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
            <div class="field-hint" style="margin-top: 4px">{{ app.description }}</div>
          </div>
          <div v-if="!filteredApps.length" class="empty-state" style="grid-column: 1 / -1">未找到匹配应用</div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import { publishStatus } from '@/components/matrixPublishStatus'
import { pushToast, refreshMerchantSummary, session } from '@/store/session'

const router = useRouter()
const ws = ref<any>(null)
const trendRange = ref<'7d' | '30d'>('7d')
const appSearch = ref('')

const dash = computed(() => ws.value?.boss_dashboard || {})

const usedMb = computed(() => (((ws.value?.storage_used_bytes || 0) / (1024 * 1024))).toFixed(1))
const storagePct = computed(() => {
  const limit = Number(ws.value?.storage_limit_mb || 1)
  return Math.round(((ws.value?.storage_used_bytes || 0) / (limit * 1024 * 1024)) * 100)
})

const authorizedCodes = computed<string[]>(() => ws.value?.authorized_app_codes || [])
const bestVideoPath = computed(() => {
  const c = authorizedCodes.value
  if (c.includes('shop_review')) return '/merchant/shop-review'
  if (c.includes('short_drama')) return '/merchant/short-drama'
  if (c.includes('matrix') || c.includes('group_buy')) return '/merchant/video-gen'
  return '/merchant/assets'
})
const bestImagePath = computed(() => {
  const c = authorizedCodes.value
  if (c.includes('ecom_detail')) return '/merchant/ecom-detail'
  if (c.includes('group_buy') || c.includes('matrix')) return '/merchant/image-gen'
  return '/merchant/assets'
})

const checklist = computed(() => {
  if (Array.isArray(dash.value.action_checklist) && dash.value.action_checklist.length) {
    return dash.value.action_checklist.map((item: any) => {
      if (item.key !== 'quick_publish' || dash.value.matrix_demo_count != null) return item
      return { ...item, title: '演练一键发布', metric: '模拟和排队均未外发' }
    })
  }
  return [
    { key: 'shop_design', title: '搭建并发布团购小程序', done: false, metric: '进入 4 Tab 装修预览', path: '/merchant/shop-design' },
    { key: 'group_buy_products', title: '上架团购套餐与 POI 挂载', done: false, metric: '管理在售套餐与链接', path: '/merchant/group-buy' },
    { key: 'content_assets', title: '生成爆款图文或短视频', done: (ws.value?.asset_total_count || 0) > 0, metric: `素材库 ${ws.value?.asset_total_count || 0} 个文件`, path: bestVideoPath.value },
    { key: 'matrix_accounts', title: '绑定自媒体账号与登录态', done: false, metric: '视频号/抖音/小红书', path: '/merchant/matrix' },
    { key: 'quick_publish', title: '演练一键发布', done: false, metric: '模拟和排队均未外发', path: '/merchant/matrix' },
  ]
})

const filteredApps = computed(() => {
  const q = appSearch.value.trim().toLowerCase()
  const apps = ws.value?.authorized_apps || []
  if (!q) return apps
  return apps.filter((a: any) => `${a.display_name} ${a.app_code} ${a.description || ''}`.toLowerCase().includes(q))
})

const trendRows = computed(() => {
  const tr = ws.value?.trends || {}
  return (trendRange.value === '7d' ? tr['7d'] : tr['30d']) || []
})

const maxTrendVal = computed(() => Math.max(1, ...trendRows.value.map((r: any) => Number(r.net_points || 0))))
const periodNetComputed = computed(() => {
  if (!trendRows.value.length) return ws.value?.period_net_points ?? '0.00'
  const sum = trendRows.value.reduce((acc: number, row: any) => acc + Number(row.net_points || 0), 0)
  return sum.toFixed(2)
})

function setTrendRange(r: '7d' | '30d') {
  trendRange.value = r
  loadWorkspace()
}

const APP_ROUTES: Record<string, string> = {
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
  return Boolean(APP_ROUTES[code])
}

function appTag(code: string) {
  if (code === 'geo' || code === 'geo_city') return '内嵌引擎'
  if (code === 'store_qr' || code === 'crm') return '免算力'
  if (APP_ROUTES[code]) return '可用'
  return '规划中'
}

function enterApp(code: string) {
  router.push(APP_ROUTES[code] || '/merchant/workspace')
}

let workspaceRequest = 0
async function loadWorkspace() {
  const request = ++workspaceRequest
  try {
    const data = await api.get('/api/v1/merchant/workspace', { range: trendRange.value })
    if (request !== workspaceRequest) return
    ws.value = data
    session.merchantSummary = ws.value
  } catch (e: any) {
    if (request === workspaceRequest) pushToast(e.message || '加载老板工作台失败', 'error')
  }
}

async function completeOnboarding() {
  try {
    await api.post('/api/v1/merchant/workspace/onboarding/complete', {})
    pushToast('新手引导已标记完成', 'success')
    await Promise.all([loadWorkspace(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '操作失败', 'error')
  }
}

watch([() => session.user?.id, () => session.user?.merchant_id], () => {
  ws.value = null
  workspaceRequest++
  if (session.user?.role === 'merchant') loadWorkspace()
}, { immediate: true })
onBeforeUnmount(() => { workspaceRequest++ })
</script>

<style scoped>
.kpi-6 { display: grid; grid-template-columns: repeat(3, 1fr); gap: 12px; }
@media (max-width: 1100px) { .kpi-6 { grid-template-columns: repeat(2, 1fr); } }
.kpi-highlight { border-left: 4px solid var(--brand-red); }
.progress-bar { height: 6px; background: var(--bg-subtle); border-radius: 99px; overflow: hidden; margin: 6px 0; }
.progress-fill { height: 100%; background: var(--brand-red); border-radius: 99px; }
.checklist-5 { display: grid; grid-template-columns: repeat(5, 1fr); gap: 10px; }
@media (max-width: 1180px) { .checklist-5 { grid-template-columns: repeat(2, 1fr); } }
.check-card {
  padding: 12px; border-radius: 10px; border: 1px solid var(--border-color);
  background: var(--bg-subtle); cursor: pointer; transition: all 0.15s;
}
.check-card:hover { border-color: var(--brand-red); transform: translateY(-1px); }
.check-card.done { border-color: rgba(16, 185, 129, 0.35); background: rgba(16, 185, 129, 0.05); }
.step-num {
  width: 22px; height: 22px; border-radius: 50%; background: var(--brand-red);
  color: #fff; font-size: 12px; font-weight: 800; display: inline-flex; align-items: center; justify-content: center;
}
.mini-bars { display: flex; align-items: flex-end; gap: 8px; height: 110px; padding: 8px 4px 0; }
.bar-col { flex: 1; display: flex; flex-direction: column; align-items: center; height: 100%; gap: 4px; }
.bar-val { font-size: 10px; color: var(--text-muted); height: 14px; }
.bar-track { flex: 1; width: 100%; max-width: 26px; background: var(--bg-subtle); border-radius: 6px; display: flex; align-items: flex-end; overflow: hidden; }
.bar-fill { width: 100%; background: linear-gradient(180deg, var(--brand-red), #fb7185); border-radius: 6px; }
.bar-date { font-size: 10px; color: var(--text-muted); }
.quick-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; }
.quick-tile {
  display: flex; flex-direction: column; align-items: flex-start; gap: 3px;
  padding: 12px; border-radius: 10px; border: 1px solid var(--border-color);
  background: var(--bg-subtle); cursor: pointer; text-align: left; color: var(--text-primary);
}
.quick-tile:hover { border-color: var(--brand-red); background: var(--brand-red-soft); }
.qt-ico { font-size: 20px; }
</style>
