import { createRouter, createWebHashHistory } from 'vue-router'
import ConsoleLayout from '@/layouts/ConsoleLayout.vue'
import LoginView from '@/views/LoginView.vue'
import AdminOverviewView from '@/views/admin/AdminOverviewView.vue'
import AdminAgentsView from '@/views/admin/AdminAgentsView.vue'
import AdminMerchantsView from '@/views/admin/AdminMerchantsView.vue'
import AdminAppsPricingView from '@/views/admin/AdminAppsPricingView.vue'
import AgentOverviewView from '@/views/agent/AgentOverviewView.vue'
import AgentMerchantsView from '@/views/agent/AgentMerchantsView.vue'
import AgentPricingView from '@/views/agent/AgentPricingView.vue'
import AgentLedgersView from '@/views/agent/AgentLedgersView.vue'
import AgentOemSettingsView from '@/views/agent/AgentOemSettingsView.vue'
import MerchantWorkspaceView from '@/views/merchant/MerchantWorkspaceView.vue'
import MatrixView from '@/views/merchant/MatrixView.vue'
import LiveStudioView from '@/views/merchant/LiveStudioView.vue'
import AssetsView from '@/views/merchant/AssetsView.vue'
import TasksView from '@/views/merchant/TasksView.vue'
import FinanceView from '@/views/merchant/FinanceView.vue'
import HelpView from '@/views/merchant/HelpView.vue'
import GeoBridgeView from '@/views/merchant/GeoBridgeView.vue'
import { fetchMe, session } from '@/store/session'
import { getStoredToken } from '@/api/client'

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    { path: '/login', component: LoginView, meta: { title: '登录', public: true } },
    {
      path: '/',
      component: ConsoleLayout,
      children: [
        { path: '', redirect: '/login' },
        // Admin
        { path: 'admin/overview', component: AdminOverviewView, meta: { title: '经营概览与流水', role: 'admin' } },
        { path: 'admin/agents', component: AdminAgentsView, meta: { title: '代理管理', role: 'admin' } },
        { path: 'admin/merchants', component: AdminMerchantsView, meta: { title: '终端客户', role: 'admin' } },
        { path: 'admin/apps-pricing', component: AdminAppsPricingView, meta: { title: '应用中心与定价', role: 'admin' } },
        // Agent
        { path: 'agent/overview', component: AgentOverviewView, meta: { title: '代理工作台', role: 'agent' } },
        { path: 'agent/merchants', component: AgentMerchantsView, meta: { title: '客户经营与开户', role: 'agent' } },
        { path: 'agent/pricing', component: AgentPricingView, meta: { title: '项目定价与差价', role: 'agent' } },
        { path: 'agent/ledgers', component: AgentLedgersView, meta: { title: '双方账户流水', role: 'agent' } },
        { path: 'agent/oem', component: AgentOemSettingsView, meta: { title: '品牌与接口配置', role: 'agent' } },
        // Merchant
        { path: 'merchant/workspace', component: MerchantWorkspaceView, meta: { title: '商家工作台', role: 'merchant' } },
        { path: 'merchant/matrix', component: MatrixView, meta: { title: '短视频矩阵', role: 'merchant' } },
        { path: 'merchant/live', component: LiveStudioView, meta: { title: '实景无人直播', role: 'merchant' } },
        { path: 'merchant/geo', component: GeoBridgeView, meta: { title: 'GEO 优化系统', role: 'merchant' } },
        { path: 'merchant/assets', component: AssetsView, meta: { title: '素材中心', role: 'merchant' } },
        { path: 'merchant/tasks', component: TasksView, meta: { title: '任务中心', role: 'merchant' } },
        { path: 'merchant/finance', component: FinanceView, meta: { title: '财务中心', role: 'merchant' } },
        { path: 'merchant/help', component: HelpView, meta: { title: '帮助中心', role: 'merchant' } },
      ],
    },
  ],
})

router.beforeEach(async (to) => {
  if (to.meta.public) return true
  if (!session.user && getStoredToken()) {
    await fetchMe()
  }
  if (!session.user) {
    return '/login'
  }
  const requiredRole = to.meta.role as string | undefined
  if (requiredRole && session.user.role !== requiredRole) {
    if (session.user.role === 'admin') return '/admin/overview'
    if (session.user.role === 'agent') return '/agent/overview'
    return '/merchant/workspace'
  }
  return true
})

export default router
