import { createRouter, createWebHashHistory } from 'vue-router'
import ConsoleLayout from '@/layouts/ConsoleLayout.vue'
import LoginView from '@/views/LoginView.vue'
import AdminOverviewView from '@/views/admin/AdminOverviewView.vue'
import AdminAgentsView from '@/views/admin/AdminAgentsView.vue'
import AdminMerchantsView from '@/views/admin/AdminMerchantsView.vue'
import AdminAppsPricingView from '@/views/admin/AdminAppsPricingView.vue'
import AdminTemplatesView from '@/views/admin/AdminTemplatesView.vue'
import AdminSystemSettingsView from '@/views/admin/AdminSystemSettingsView.vue'
import AgentOverviewView from '@/views/agent/AgentOverviewView.vue'
import AgentMerchantsView from '@/views/agent/AgentMerchantsView.vue'
import AgentPricingView from '@/views/agent/AgentPricingView.vue'
import AgentLedgersView from '@/views/agent/AgentLedgersView.vue'
import AgentOemSettingsView from '@/views/agent/AgentOemSettingsView.vue'
import MerchantWorkspaceView from '@/views/merchant/MerchantWorkspaceView.vue'
import MatrixView from '@/views/merchant/MatrixView.vue'
import LiveStudioView from '@/views/merchant/LiveStudioView.vue'
import GroupBuyView from '@/views/merchant/GroupBuyView.vue'
import ShopDesignView from '@/views/merchant/ShopDesignView.vue'
import ImageGenView from '@/views/merchant/ImageGenView.vue'
import VideoGenView from '@/views/merchant/VideoGenView.vue'
import StoreQrView from '@/views/merchant/StoreQrView.vue'
import NfcView from '@/views/merchant/NfcView.vue'
import DigitalHumanView from '@/views/merchant/DigitalHumanView.vue'
import ViralCloneView from '@/views/merchant/ViralCloneView.vue'
import CrmView from '@/views/merchant/CrmView.vue'
import MapLeadsView from '@/views/merchant/MapLeadsView.vue'
import MomentsAdView from '@/views/merchant/MomentsAdView.vue'
import GeoBridgeView from '@/views/merchant/GeoBridgeView.vue'
import GeoCityView from '@/views/merchant/GeoCityView.vue'
import MerchantSettingsView from '@/views/merchant/MerchantSettingsView.vue'
import AssetsView from '@/views/merchant/AssetsView.vue'
import TasksView from '@/views/merchant/TasksView.vue'
import FinanceView from '@/views/merchant/FinanceView.vue'
import HelpView from '@/views/merchant/HelpView.vue'
import CustomerH5View from '@/views/customer/CustomerH5View.vue'
import { fetchMe, session } from '@/store/session'
import { getStoredToken } from '@/api/client'

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    { path: '/login', component: LoginView, meta: { title: '登录', public: true } },
    { path: '/login/admin', component: LoginView, meta: { title: '总后台登录', public: true, portalMode: 'admin' } },
    { path: '/login/agent', component: LoginView, meta: { title: '普通代理登录', public: true, portalMode: 'agent' } },
    { path: '/login/oem', component: LoginView, meta: { title: '贴牌代理登录', public: true, portalMode: 'oem' } },
    { path: '/login/merchant', component: LoginView, meta: { title: '商家端登录', public: true, portalMode: 'merchant' } },
    // Customer H5 public routes (mobile responsive)
    { path: '/c/group-buy/:merchantId', component: CustomerH5View, meta: { title: '视频号团购商城', public: true, h5Mode: 'group-buy' } },
    { path: '/c/store-qr/:qrCode', component: CustomerH5View, meta: { title: '扫码门店优惠', public: true, h5Mode: 'store-qr' } },
    { path: '/c/nfc/:tagCode', component: CustomerH5View, meta: { title: '碰一碰门店服务', public: true, h5Mode: 'nfc' } },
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
        { path: 'admin/templates', component: AdminTemplatesView, meta: { title: '创作模板库', role: 'admin' } },
        { path: 'admin/system-settings', component: AdminSystemSettingsView, meta: { title: '平台系统设置', role: 'admin' } },
        // Agent
        { path: 'agent/overview', component: AgentOverviewView, meta: { title: '代理工作台', role: 'agent' } },
        { path: 'agent/merchants', component: AgentMerchantsView, meta: { title: '客户经营与开户', role: 'agent' } },
        { path: 'agent/pricing', component: AgentPricingView, meta: { title: '项目定价与差价', role: 'agent' } },
        { path: 'agent/ledgers', component: AgentLedgersView, meta: { title: '双方账户流水', role: 'agent' } },
        { path: 'agent/oem', component: AgentOemSettingsView, meta: { title: '品牌与接口配置', role: 'agent' } },
        // Merchant - Workspace
        { path: 'merchant/workspace', component: MerchantWorkspaceView, meta: { title: '商家工作台', role: 'merchant' } },
        // Merchant - 15 Apps
        { path: 'merchant/matrix', component: MatrixView, meta: { title: '视频矩阵(账号/剪辑/发布)', role: 'merchant' } },
        { path: 'merchant/live', component: LiveStudioView, meta: { title: '实景无人直播', role: 'merchant' } },
        { path: 'merchant/group-buy', component: GroupBuyView, meta: { title: '视频号团购', role: 'merchant' } },
        { path: 'merchant/shop-design', component: ShopDesignView, meta: { title: '店铺设计(小程序)', role: 'merchant' } },
        { path: 'merchant/image-gen', component: ImageGenView, meta: { title: '图片生成(产品/宣传/详情)', role: 'merchant', imageApp: 'product_image' } },
        { path: 'merchant/video-gen', component: VideoGenView, meta: { title: '视频生成(探店/短剧)', role: 'merchant', videoApp: 'shop_review' } },
        { path: 'merchant/store-qr', component: StoreQrView, meta: { title: '视频号爆店码', role: 'merchant' } },
        { path: 'merchant/nfc', component: NfcView, meta: { title: 'NFC 碰一碰', role: 'merchant' } },
        { path: 'merchant/digital-human', component: DigitalHumanView, meta: { title: 'AI 数字人克隆', role: 'merchant' } },
        { path: 'merchant/viral-clone', component: ViralCloneView, meta: { title: '一键追爆', role: 'merchant' } },
        { path: 'merchant/shop-review', component: VideoGenView, meta: { title: 'AI 探店视频', role: 'merchant', videoApp: 'shop_review' } },
        { path: 'merchant/short-drama', component: VideoGenView, meta: { title: 'AI 短剧带货', role: 'merchant', videoApp: 'short_drama' } },
        { path: 'merchant/ecom-detail', component: ImageGenView, meta: { title: 'AI 电商详情页', role: 'merchant', imageApp: 'ecom_detail' } },
        { path: 'merchant/crm', component: CrmView, meta: { title: 'CRM 客户线索', role: 'merchant' } },
        { path: 'merchant/map-leads', component: MapLeadsView, meta: { title: '地图获客', role: 'merchant' } },
        { path: 'merchant/moments-ad', component: MomentsAdView, meta: { title: '朋友圈广告', role: 'merchant' } },
        { path: 'merchant/geo', component: GeoBridgeView, meta: { title: 'GEO 优化系统', role: 'merchant' } },
        { path: 'merchant/geo-city', component: GeoCityView, meta: { title: 'GEO 城市分站', role: 'merchant' } },
        // Merchant - Common & Settings
        { path: 'merchant/assets', component: AssetsView, meta: { title: '素材中心', role: 'merchant' } },
        { path: 'merchant/tasks', component: TasksView, meta: { title: '任务中心', role: 'merchant' } },
        { path: 'merchant/finance', component: FinanceView, meta: { title: '财务中心', role: 'merchant' } },
        { path: 'merchant/settings', component: MerchantSettingsView, meta: { title: '商家配置', role: 'merchant' } },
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
