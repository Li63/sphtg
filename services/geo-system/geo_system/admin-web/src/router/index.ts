// 同 portal:全部同步 import,避免 chunk 加载链路上的任何不一致问题。
import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useServerStore, CENTRAL_ONLY_KEYS, NODE_ONLY_KEYS } from '@/stores/server'
import { installApi } from '@/api/install'
import { findLeaf } from '@/config/menu'
import { useBrandingStore } from '@/stores/branding'

import MainLayout from '@/layouts/MainLayout.vue'
import LoginView from '@/views/LoginView.vue'
import InstallView from '@/views/InstallView.vue'
import DashboardView from '@/views/DashboardView.vue'
import OrgsView from '@/views/OrgsView.vue'
import AgentsView from '@/views/AgentsView.vue'
import UsersView from '@/views/UsersView.vue'
import ProvidersView from '@/views/ProvidersView.vue'
import PromptsView from '@/views/PromptsView.vue'
import ArticlePromptsView from '@/views/ArticlePromptsView.vue'
import AdminSettingsView from '@/views/AdminSettingsView.vue'
import SysStatusView from '@/views/SysStatusView.vue'
import BrowserEngineView from '@/views/BrowserEngineView.vue'
import ProxyPoolView from '@/views/ProxyPoolView.vue'
import PaymentConfigView from '@/views/PaymentConfigView.vue'
import BizSchoolView from '@/views/BizSchoolView.vue'
import PricingView from '@/views/PricingView.vue'
import B2BShopConfigView from '@/views/B2BShopConfigView.vue'
import AutomationReviewView from '@/views/AutomationReviewView.vue'
import MetricRulesView from '@/views/MetricRulesView.vue'
import MetricAutomationReviewView from '@/views/MetricAutomationReviewView.vue'
import MediaSquareReviewView from '@/views/MediaSquareReviewView.vue'
import MediaResourcesView from '@/views/MediaResourcesView.vue'
import AdminArticlesView from '@/views/AdminArticlesView.vue'
import NodeDeployView from '@/views/NodeDeployView.vue'
import NodeAccountView from '@/views/NodeAccountView.vue'
import NodePricingView from '@/views/NodePricingView.vue'
import MigrationImportView from '@/views/MigrationImportView.vue'
import AdminAuditView from '@/views/AdminAuditView.vue'
import SystemUpdateView from '@/views/SystemUpdateView.vue'
import AnnouncementsView from '@/views/AnnouncementsView.vue'
import GeoCheckupView from '@/views/GeoCheckupView.vue'
import StationGroupView from '@/views/StationGroupView.vue'
import MetricOpsAccountsView from '@/views/MetricOpsAccountsView.vue'
import DesktopAcceptanceView from '@/views/DesktopAcceptanceView.vue'

const routes: RouteRecordRaw[] = [
  { path: '/install', name: 'install', component: InstallView, meta: { public: true, anyState: true, title: '安装向导' } },
  { path: '/login', name: 'login', component: LoginView, meta: { public: true, title: '登录' } },
  {
    path: '/',
    component: MainLayout,
    redirect: '/dashboard',
    children: [
      { path: 'dashboard', name: 'dashboard', component: DashboardView, meta: { title: '仪表盘' } },
      { path: 'orgs', name: 'orgs', component: OrgsView, meta: { title: '企业管理' } },
      { path: 'agents', name: 'agents', component: AgentsView, meta: { title: '代理管理' } },
      { path: 'users', name: 'users', component: UsersView, meta: { title: '用户管理' } },
      { path: 'providers', name: 'providers', component: ProvidersView, meta: { title: 'AI Provider' } },
      { path: 'prompts', name: 'prompts', component: PromptsView, meta: { title: '提示词模板' } },
      { path: 'article-prompts', name: 'article-prompts', component: ArticlePromptsView, meta: { title: '文章提示词' } },
      { path: 'article-rewrite-prompt', redirect: { name: 'article-prompts' } },
      { path: 'article-conversion-prompts', redirect: { name: 'article-prompts' } },
      { path: 'settings', name: 'settings', component: AdminSettingsView, meta: { title: '系统设置' } },
      { path: 'sys-status', name: 'sys-status', component: SysStatusView, meta: { title: '系统状态' } },
      { path: 'browser-engine', name: 'browser-engine', component: BrowserEngineView, meta: { title: '浏览器引擎' } },
      { path: 'proxies', name: 'proxies', component: ProxyPoolView, meta: { title: '代理池' } },
      { path: 'payment-config', name: 'payment-config', component: PaymentConfigView, meta: { title: '支付配置' } },
      { path: 'biz-school', name: 'biz-school', component: BizSchoolView, meta: { title: '商学院' } },
      { path: 'wechat-mp', redirect: { name: 'biz-school' } }, // 旧「微信公众号」入口并入「商学院」
      { path: 'pricing', name: 'pricing', component: PricingView, meta: { title: '差价与分账' } },
      { path: 'b2b-shop', name: 'b2b-shop', component: B2BShopConfigView, meta: { title: 'B2B 店铺管理' } },
      { path: 'node-deploy', name: 'node-deploy', component: NodeDeployView, meta: { title: '独立部署' } },
      { path: 'node-account', name: 'node-account', component: NodeAccountView, meta: { title: '代理钱包' } },
      { path: 'node-pricing', name: 'node-pricing', component: NodePricingView, meta: { title: '差价配置' } },
      { path: 'migration-import', name: 'migration-import', component: MigrationImportView, meta: { title: '数据迁入' } },
      { path: 'system-update', name: 'system-update', component: SystemUpdateView, meta: { title: '系统更新' } },
      { path: 'announcements', name: 'announcements', component: AnnouncementsView, meta: { title: '公告管理' } },
      { path: 'audit', name: 'audit', component: AdminAuditView, meta: { title: '操作审计' } },
      { path: 'automation-review', name: 'automation-review', component: AutomationReviewView, meta: { title: '自动任务审核' } },
      { path: 'desktop-acceptance', name: 'desktop-acceptance', component: DesktopAcceptanceView, meta: { title: '桌面平台验收' } },
      { path: 'media-square-review', name: 'media-square-review', component: MediaSquareReviewView, meta: { title: '媒体广场审核' } },
      { path: 'media-resources', name: 'media-resources', component: MediaResourcesView, meta: { title: '媒体资源价目' } },
      { path: 'admin-articles', name: 'admin-articles', component: AdminArticlesView, meta: { title: '全部文章' } },
      { path: 'station-group', name: 'station-group', component: StationGroupView, meta: { title: '站群运营' } },
      // 测效果(metric)
      { path: 'metric-rules', name: 'metric-rules', component: MetricRulesView, meta: { title: '平台规则' } },
      { path: 'metric-ops-accounts', name: 'metric-ops-accounts', component: MetricOpsAccountsView, meta: { title: 'AI 账号管理' } },
      { path: 'metric-automation-review', name: 'metric-automation-review', component: MetricAutomationReviewView, meta: { title: '自动评测审核' } },
      { path: 'geo-checkup', name: 'geo-checkup', component: GeoCheckupView, meta: { title: 'GEO体检报告' } },
    ],
  },
  { path: '/:catchAll(.*)', redirect: '/dashboard' },
]

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes,
})

let installedCache: boolean | null = null

async function getInstalled(): Promise<boolean> {
  if (installedCache !== null) return installedCache
  try {
    const timeout = new Promise<never>((_, reject) =>
      setTimeout(() => reject(new Error('install/status timeout')), 5000),
    )
    const data = (await Promise.race([installApi.status(), timeout])) as Awaited<ReturnType<typeof installApi.status>>
    installedCache = !!data.data.installed
    return installedCache
  } catch (e) {
    console.warn('[router] getInstalled failed, fallback to installed=true', e)
    installedCache = true
    return true
  }
}

router.beforeEach(async (to) => {
  try {
    const installed = await getInstalled()
    if (!installed && to.name !== 'install') {
      return { name: 'install' }
    }
    if (to.meta.public) return true

    const auth = useAuthStore()
    if (!auth.user) {
      try {
        await auth.fetchMe()
      } catch {
        return { name: 'login', query: { redirect: to.fullPath } }
      }
    }
    // 独立节点(node 构建):拦截中心专属页面,统一回仪表盘。
    const srv = useServerStore()
    await srv.load()
    if (typeof to.name === 'string') {
      if (srv.isNode && CENTRAL_ONLY_KEYS.includes(to.name)) return { name: 'dashboard' }
      if (!srv.isNode && NODE_ONLY_KEYS.includes(to.name)) return { name: 'dashboard' }
    }
    return true
  } catch (e) {
    console.error('[router] beforeEach error', e)
    if (to.name === 'login' || to.meta.public) return true
    return { name: 'login' }
  }
})

// applyDocTitle 按当前路由 + 运行期品牌名设浏览器标题:优先 menu label,回退路由 meta.title;
// 品牌后缀走运行期解析的品牌名,取不到(未解析完/解析失败)回落中性「超管控制台」,绝不回落平台品牌名。
// 导出供 App.vue 在品牌解析完成后补设一次——afterEach 只在导航时触发,首屏品牌解析滞后于首次导航。
export function applyDocTitle() {
  const route = router.currentRoute.value
  const leaf = typeof route.name === 'string' ? findLeaf(route.name) : undefined
  const title = leaf?.label || (typeof route.meta.title === 'string' ? route.meta.title : '')
  const brand = useBrandingStore().brandName || '超管控制台'
  document.title = title ? `${title} · ${brand}` : brand
}

router.afterEach(() => applyDocTitle())

router.onError((err) => {
  console.error('[router] onError', err)
})

export default router
