// router/index.ts
//
// 设计取舍:路由组件全部用同步 import,不用 lazy import。
//   原因:lazy import 会被 vite 拆成独立 chunk(/assets/HomeView-xxx.js)。
//   升级时浏览器缓存了旧 index.html → 引用旧 chunk hash → server 找不到 → 死循环。
//   全部打进主 bundle 后只有一个 index.js,要么整体加载成功要么整体失败,不会出现
//   "主 bundle 加载完了但子 chunk 404"的中间态。
//
// 代价:index.js 从 ~1.5MB 变 ~1.7MB,企业内网部署可忽略。
import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import { installApi } from '@/api/install'

import MainLayout from '@/layouts/MainLayout.vue'
import LoginView from '@/views/LoginView.vue'
import SignupView from '@/views/SignupView.vue'
import NotInstalledView from '@/views/NotInstalledView.vue'
import AIReportView from '@/views/AIReportView.vue'
import HomeView from '@/views/HomeView.vue'
import WalletView from '@/views/WalletView.vue'
import EnterpriseCertView from '@/views/EnterpriseCertView.vue'
import ConversionGoalsView from '@/views/ConversionGoalsView.vue'
import KeywordGroupsView from '@/views/KeywordGroupsView.vue'
import KeywordTargetsView from '@/views/KeywordTargetsView.vue'
import GalleryView from '@/views/GalleryView.vue'
import PromptsView from '@/views/PromptsView.vue'
import SensitiveTemplatesView from '@/views/SensitiveTemplatesView.vue'
import ArticleRuleTemplatesView from '@/views/ArticleRuleTemplatesView.vue'
import KnowledgeListView from '@/views/knowledge/KnowledgeListView.vue'
import KnowledgeQuestionnaireView from '@/views/knowledge/KnowledgeQuestionnaireView.vue'
import ArticlesListView from '@/views/articles/ArticlesListView.vue'
import ArticleGenerateView from '@/views/articles/ArticleGenerateView.vue'
import ArticleBatchView from '@/views/articles/ArticleBatchView.vue'
import ArticleDetailView from '@/views/articles/ArticleDetailView.vue'
import ArticleShortVideoScriptView from '@/views/articles/ArticleShortVideoScriptView.vue'
import ArticlePublishView from '@/views/articles/ArticlePublishView.vue'
import AutomationTemplatesView from '@/views/AutomationTemplatesView.vue'
import MediaSquareView from '@/views/publish/MediaSquareView.vue'
import MediaOrdersView from '@/views/publish/MediaOrdersView.vue'
import SelfMediaView from '@/views/selfMedia/SelfMediaView.vue'
import CustomSitesView from '@/views/customsite/CustomSitesView.vue'
import StationGroupPublishView from '@/views/StationGroupPublishView.vue'
import SitesListView from '@/views/sites/SitesListView.vue'
import SiteEditView from '@/views/sites/SiteEditView.vue'
import SiteSettingsView from '@/views/sites/SiteSettingsView.vue'
import ArticleCollectionsView from '@/views/sites/ArticleCollectionsView.vue'
import LeadsView from '@/views/sites/LeadsView.vue'
import ChatSettingsView from '@/views/sites/ChatSettingsView.vue'
import ArticleCategoriesView from '@/views/ArticleCategoriesView.vue'
import WechatOpsView from '@/views/WechatOpsView.vue'
import ShortVideoIntroView from '@/views/ShortVideoIntroView.vue'
import B2BShopView from '@/views/b2bShop/B2BShopView.vue'
import MembersView from '@/views/MembersView.vue'
import ApiKeysView from '@/views/ApiKeysView.vue'
import DesktopDevicesView from '@/views/DesktopDevicesView.vue'
// 测效果(效果看板)
import MetricDashboardView from '@/views/metric/MetricDashboardView.vue'
import MetricTaskCreateView from '@/views/metric/MetricTaskCreateView.vue'
import MetricTaskDetailView from '@/views/metric/MetricTaskDetailView.vue'
import MetricSnapshotDetailView from '@/views/metric/MetricSnapshotDetailView.vue'
import MetricVoucherView from '@/views/metric/MetricVoucherView.vue'
import MetricAutomationConfigView from '@/views/metric/MetricAutomationConfigView.vue'
import MetricAccountsView from '@/views/metric/MetricAccountsView.vue'
import DouyinLifeView from '@/views/metric/DouyinLifeView.vue'

const routes: RouteRecordRaw[] = [
  { path: '/not-installed', name: 'not-installed', component: NotInstalledView, meta: { public: true, title: '服务初始化中' } },
  { path: '/login', name: 'login', component: LoginView, meta: { public: true, title: '登录' } },
  { path: '/signup', name: 'signup', component: SignupView, meta: { public: true, title: '企业注册' } },
  // 企业 AI 数据看板公开分享页(免登录,?code=<token>)。超管/代理开启看板后生成的链接落到这里。
  { path: '/ai-report', name: 'ai-report', component: AIReportView, meta: { public: true, title: 'AI 数据看板' } },
  // 独立凭证页保留企业登录校验，但不带门户侧栏与顶栏。
  { path: '/metric/vouchers/:id', name: 'metric-voucher', component: MetricVoucherView, meta: { title: '搜索结果凭证' } },
  {
    path: '/',
    component: MainLayout,
    redirect: '/home',
    children: [
      { path: 'home', name: 'home', component: HomeView, meta: { title: '工作台' } },
      { path: 'wallet', name: 'wallet', component: WalletView, meta: { title: '账户与算力', requiresFinance: true } },
      { path: 'enterprise-cert', name: 'enterprise-cert', component: EnterpriseCertView, meta: { title: '认证资料' } },
      { path: 'members', name: 'members', component: MembersView, meta: { title: '成员管理', requiresMemberManagement: true } },
      { path: 'api-keys', name: 'api-keys', component: ApiKeysView, meta: { title: '开放接口与 MCP', requiresMemberManagement: true } },
      { path: 'desktop-devices', name: 'desktop-devices', component: DesktopDevicesView, meta: { title: '媒体矩阵设备' } },
      { path: 'conversion-goals', name: 'conversion-goals', component: ConversionGoalsView, meta: { title: '转化目标' } },
      { path: 'keyword-groups', name: 'keyword-groups', component: KeywordGroupsView, meta: { title: '关键词' } },
      { path: 'keyword-targets', name: 'keyword-targets', component: KeywordTargetsView, meta: { title: '关键词' } },
      { path: 'gallery', name: 'gallery', component: GalleryView, meta: { title: '图片素材' } },
      { path: 'prompts', name: 'prompts', component: PromptsView, meta: { title: '提示词' } },
      { path: 'sensitive-templates', name: 'sensitive-templates', component: SensitiveTemplatesView, meta: { title: '敏感词' } },
      { path: 'article-rule-templates', name: 'article-rule-templates', component: ArticleRuleTemplatesView, meta: { title: '文章规则' } },
      { path: 'knowledge', name: 'knowledge', component: KnowledgeListView, meta: { title: '企业知识库' } },
      { path: 'knowledge/questionnaire', name: 'knowledge-questionnaire', component: KnowledgeQuestionnaireView, meta: { title: '问卷问答', requiresManage: true } },
      { path: 'articles', name: 'articles', component: ArticlesListView, meta: { title: '文章管理' } },
      { path: 'articles/generate', name: 'article-generate', component: ArticleGenerateView, meta: { title: '生成文章', requiresManage: true } },
      { path: 'articles/batch', name: 'article-batch', component: ArticleBatchView, meta: { title: '批量生成', requiresManage: true } },
      { path: 'articles/:id', name: 'article-detail', component: ArticleDetailView, meta: { title: '文章详情' } },
      { path: 'articles/:id/short-video-script', name: 'article-short-video-script', component: ArticleShortVideoScriptView, meta: { title: '转换文案', requiresManage: true } },
      // 「发布」与「查看」拆分:发布走专用聚焦页(查看仍走详情页,详情页保留发布功能)。
      { path: 'articles/:id/publish', name: 'article-publish', component: ArticlePublishView, meta: { title: '发布文章', requiresManage: true } },
      { path: 'automation-templates', name: 'automation-templates', component: AutomationTemplatesView, meta: { title: '自动发布', requiresManage: true } },
      { path: 'media-square', name: 'media-square', component: MediaSquareView, meta: { title: '媒体投放', requiresMediaSquare: true } },
      { path: 'station-group', name: 'station-group', component: StationGroupPublishView, meta: { title: '站群发布', requiresManage: true } },
      { path: 'media-orders', name: 'media-orders', component: MediaOrdersView, meta: { title: '发布记录' } },
      { path: 'selfmedia-accounts', name: 'selfmedia-accounts', component: SelfMediaView, meta: { title: '自媒体账号' } },
      { path: 'custom-sites', name: 'custom-sites', component: CustomSitesView, meta: { title: '网站发布', requiresManage: true } },
      { path: 'sites', name: 'sites', component: SitesListView, meta: { title: '官网管理' } },
      { path: 'sites/:id/edit', name: 'site-edit', component: SiteEditView, meta: { title: '站点编辑器', requiresManage: true } },
      { path: 'sites/:id/settings', name: 'site-settings', component: SiteSettingsView, meta: { title: '站点设置', requiresManage: true } },
      { path: 'article-collections', name: 'article-collections', component: ArticleCollectionsView, meta: { title: '内容专题' } },
      { path: 'leads', name: 'leads', component: LeadsView, meta: { title: '客户线索' } },
      { path: 'chat-settings', name: 'chat-settings', component: ChatSettingsView, meta: { title: 'AI 客服', requiresManage: true } },
      { path: 'article-categories', name: 'article-categories', component: ArticleCategoriesView, meta: { title: '文章分类' } },
      // 运营学堂:关注服务方公众号接收通知 + 阅读运营知识。旧 /biz-school、/wechat-mp 重定向并入。
      { path: 'wechat-ops', name: 'wechat-ops', component: WechatOpsView, meta: { title: '运营学堂' } },
      { path: 'biz-school', redirect: '/wechat-ops' },
      { path: 'wechat-mp', redirect: '/wechat-ops' },
      { path: 'short-video', name: 'short-video', component: ShortVideoIntroView, meta: { title: '短视频制作', portalNavKey: 'short_video', requiresManage: true } },
      { path: 'b2b-shop', name: 'b2b-shop', component: B2BShopView, meta: { title: 'B2B 店铺', requiresManage: true } },
      // 测效果(效果看板)
      { path: 'metric-dashboard', name: 'metric-dashboard', component: MetricDashboardView, meta: { title: '效果总览' } },
      { path: 'metric-accounts', name: 'metric-accounts', component: MetricAccountsView, meta: { title: 'AI 账号' } },
      { path: 'douyin-life', name: 'douyin-life', component: DouyinLifeView, meta: { title: '抖音来客统计' } },
      { path: 'metric/new', name: 'metric-new', component: MetricTaskCreateView, meta: { title: '新建监测' } },
      { path: 'metric/automation', name: 'metric-automation', component: MetricAutomationConfigView, meta: { title: '自动监测' } },
      // 续编草稿(pending)任务:复用新建视图,按 id 回填表单+提问词,跳到"确认提问词"步骤
      { path: 'metric/:id/edit', name: 'metric-edit', component: MetricTaskCreateView, meta: { title: '编辑监测任务', requiresManage: true } },
      { path: 'metric/snapshots/:id', name: 'metric-snapshot', component: MetricSnapshotDetailView, meta: { title: 'AI 查询结果' } },
      { path: 'metric/:id', name: 'metric-detail', component: MetricTaskDetailView, meta: { title: '监测任务详情' } },
    ],
  },
  { path: '/:catchAll(.*)', redirect: '/home' },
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
    if (!installed && to.name !== 'not-installed') {
      return { name: 'not-installed' }
    }
    if (installed && to.name === 'not-installed') {
      return { name: 'home' }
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
    if (to.meta.requiresFinance && !auth.canViewFinance) return { name: 'home' }
    if (to.meta.requiresMediaSquare && !auth.canViewMediaSquare) return { name: 'home' }
    if (to.meta.requiresMemberManagement && !auth.canManageMembers) return { name: 'home' }
    if (to.meta.requiresManage && !auth.canManage) {
      if (to.path.startsWith('/articles/')) return { name: 'articles' }
      if (to.path.startsWith('/metric/')) return { name: 'metric-dashboard' }
      if (to.path.startsWith('/sites/')) return { name: 'sites' }
      return { name: 'home' }
    }
    // 运营学堂:上级(代理/中心)未开启公众号功能时,其下企业客户不可访问(菜单已隐藏,这里兜底直达 URL)。
    if (to.name === 'wechat-ops' && auth.tenant && !auth.tenant.wechat_ops_enabled) {
      return { name: 'home' }
    }
    // 站群发布:菜单隐藏不是权限边界。未分配或上级能力被收回时，直达 URL 同样回首页；
    // 后端发布、任务与统计端点仍各自执行企业归属和级联闸校验。
    if (to.name === 'station-group' && !auth.tenant?.station_group_enabled) {
      return { name: 'home' }
    }
    return true
  } catch (e) {
    console.error('[router] beforeEach error', e)
    if (to.name === 'login' || to.meta.public) return true
    return { name: 'login' }
  }
})

router.afterEach((to) => {
  if (typeof to.meta.title === 'string') {
    // 套牌:标题后缀用代理品牌(未命中回落平台默认)
    const branding = useBrandingStore()
    const title = typeof to.meta.portalNavKey === 'string'
      ? branding.navName(to.meta.portalNavKey, to.meta.title)
      : to.meta.title
    document.title = `${title} · ${branding.displayName()}`
  }
})

router.onError((err) => {
  console.error('[router] onError', err)
})

export default router
