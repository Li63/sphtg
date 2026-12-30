import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import MainLayout from '@/layouts/MainLayout.vue'
import LoginView from '@/views/LoginView.vue'
import DashboardView from '@/views/DashboardView.vue'
import CustomersView from '@/views/CustomersView.vue'
import CustomerDetailView from '@/views/CustomerDetailView.vue'
import WalletView from '@/views/WalletView.vue'
import PricingView from '@/views/PricingView.vue'
import MediaPricingView from '@/views/MediaPricingView.vue'
import B2BShopConfigView from '@/views/B2BShopConfigView.vue'
import BrandingView from '@/views/BrandingView.vue'
import TeamView from '@/views/TeamView.vue'
import ReviewCenterView from '@/views/ReviewCenterView.vue'
import ArticlesView from '@/views/ArticlesView.vue'
import UsageView from '@/views/UsageView.vue'
import AuditView from '@/views/AuditView.vue'
import DeployView from '@/views/DeployView.vue'
import AnnouncementsView from '@/views/AnnouncementsView.vue'
import BizSchoolView from '@/views/BizSchoolView.vue'
import GeoCheckupView from '@/views/GeoCheckupView.vue'
import PromptsView from '@/views/PromptsView.vue'
import StationGroupView from '@/views/StationGroupView.vue'

const routes: RouteRecordRaw[] = [
  { path: '/login', name: 'login', component: LoginView, meta: { public: true, title: '登录' } },
  {
    path: '/',
    component: MainLayout,
    redirect: '/dashboard',
    children: [
      { path: 'dashboard', name: 'dashboard', component: DashboardView, meta: { title: '工作台' } },
      { path: 'customers', name: 'customers', component: CustomersView, meta: { title: '企业管理' } },
      { path: 'customers/:id', name: 'customer-detail', component: CustomerDetailView, meta: { title: '企业详情', menuKey: 'customers' } },
      { path: 'review', name: 'review', component: ReviewCenterView, meta: { title: '审核中心' } },
      { path: 'articles', name: 'articles', component: ArticlesView, meta: { title: '客户文章' } },
      { path: 'usage', name: 'usage', component: UsageView, meta: { title: '客户用量' } },
      { path: 'geo-checkup', name: 'geo-checkup', component: GeoCheckupView, meta: { title: 'GEO体检报告', requiresGeoCheckup: true } },
      { path: 'station-group', name: 'station-group', component: StationGroupView, meta: { title: '站群运营', requiresStationGroup: true } },
      { path: 'pricing', name: 'pricing', component: PricingView, meta: { title: '差价与收益' } },
      { path: 'media-pricing', name: 'media-pricing', component: MediaPricingView, meta: { title: '媒体价目' } },
      { path: 'b2b-shop', name: 'b2b-shop', component: B2BShopConfigView, meta: { title: 'B2B 店铺设置' } },
      { path: 'wallet', name: 'wallet', component: WalletView, meta: { title: '钱包' } },
      { path: 'branding', name: 'branding', component: BrandingView, meta: { title: '品牌与域名' } },
      { path: 'biz-school', name: 'biz-school', component: BizSchoolView, meta: { title: '商学院' } },
      { path: 'wechat-mp', redirect: { name: 'biz-school' } }, // 旧「微信公众号」入口并入「商学院」
      { path: 'team', name: 'team', component: TeamView, meta: { title: '团队成员' } },
      { path: 'prompts', name: 'prompts', component: PromptsView, meta: { title: '提示词模板' } },
      { path: 'announcements', name: 'announcements', component: AnnouncementsView, meta: { title: '公告管理' } },
      { path: 'audit', name: 'audit', component: AuditView, meta: { title: '操作日志' } },
      { path: 'deploy', name: 'deploy', component: DeployView, meta: { title: '独立部署', requiresNodeDeploy: true } },
    ],
  },
  { path: '/:catchAll(.*)', redirect: '/dashboard' },
]

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes,
})

router.beforeEach(async (to) => {
  if (to.meta.public) return true
  const auth = useAuthStore()
  if (!auth.me) {
    try {
      await auth.fetchMe()
    } catch {
      return { name: 'login', query: { redirect: to.fullPath } }
    }
  }
  // 独立部署门禁:未被超管开放时,隐藏并拦截直接输 URL 访问(后端另有硬门禁)。
  if (to.meta.requiresNodeDeploy && auth.me?.tenant?.node_deploy_enabled !== 1) {
    return { name: 'dashboard' }
  }
  // GEO 体检报告门禁:未被超管授权时同样隐藏+拦截(后端接口另有硬门禁,迁移0158)。
  if (to.meta.requiresGeoCheckup && auth.me?.tenant?.geo_checkup_enabled !== 1) {
    return { name: 'dashboard' }
  }
  // 站群门禁:未被超管授权时隐藏+拦截(后端 /agent/station-group* 另有硬门禁,迁移0166)。
  if (to.meta.requiresStationGroup && auth.me?.tenant?.station_group_agent_enabled !== 1) {
    return { name: 'dashboard' }
  }
  return true
})

router.afterEach((to) => {
  // 品牌变量化:标题后缀取自后端解析的品牌名,绝不硬编码平台名;取不到则只显示页名。
  const title = typeof to.meta.title === 'string' ? to.meta.title : '代理控制台'
  const brand = useBrandingStore().brandName
  document.title = brand ? `${title} · ${brand}` : title
})

router.onError((err) => console.error('[router] onError', err))

export default router
