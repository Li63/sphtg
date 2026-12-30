<template>
  <a-layout class="portal-layout">
    <a-layout-sider
      id="portal-navigation"
      :collapsed="isMobile ? false : collapsed"
      :trigger="null"
      collapsible
      :width="272"
      :collapsed-width="76"
      class="portal-sider"
      :class="{ 'mobile-open': mobileOpen }"
      :aria-hidden="isMobile && !mobileOpen"
      :inert="isMobile && !mobileOpen"
    >
      <div class="logo" :class="{ collapsed: collapsed && !isMobile }">
        <div class="logo-mark">
          <img v-if="branding.logoUrl" :src="branding.logoUrl" alt="logo" />
          <span v-else class="logo-letter">{{ brandInitial }}</span>
        </div>
        <span v-if="!collapsed || isMobile" class="logo-text">{{ branding.displayName() }}</span>
      </div>
      <a-menu
        v-model:selected-keys="selectedKeys"
        v-model:open-keys="openKeys"
        mode="inline"
        theme="light"
        :items="menuItems"
        @click="onMenuClick"
      />
    </a-layout-sider>

    <button v-if="isMobile && mobileOpen" type="button" class="mobile-mask" aria-label="关闭导航" @click="closeMobileNav(true)" />

    <a-layout>
      <a-layout-header class="portal-header">
        <div class="header-left">
          <a-button
            id="portal-nav-trigger"
            type="text"
            class="trigger"
            aria-label="切换导航"
            aria-controls="portal-navigation"
            :aria-expanded="isMobile ? mobileOpen : !collapsed"
            @click="toggleSidebar"
          >
            <menu-fold-outlined v-if="mobileOpen || (!isMobile && !collapsed)" />
            <menu-unfold-outlined v-else />
          </a-button>
          <span v-if="authStore.tenant?.display_name || authStore.tenant?.name" class="org-name">
            {{ authStore.tenant?.display_name || authStore.tenant?.name }}
          </span>
          <a-tag v-if="authStore.tenant?.service_plan" class="plan-tag">
            {{ authStore.tenant.service_plan }}
          </a-tag>
        </div>

        <div class="header-right">
          <ModelSwitcher v-if="authStore.canManage" />
          <AnnouncementCenter />
          <a-dropdown placement="bottomRight" :trigger="['click']">
            <a-tooltip title="切换背景色调">
              <a-button type="text" class="tone-btn" aria-label="切换背景色调">
                <BgColorsOutlined />
                <span class="tone-text">{{ toneLabel }}</span>
              </a-button>
            </a-tooltip>
            <template #overlay>
              <a-menu :selected-keys="[ui.tone]" @click="onToneMenu">
                <a-menu-item v-for="tone in THEME_TONES" :key="tone.value">
                  <span class="tone-option">
                    <span class="tone-swatch" :style="{ background: tone.color }" aria-hidden="true" />
                    {{ tone.label }}
                  </span>
                </a-menu-item>
              </a-menu>
            </template>
          </a-dropdown>
          <a-tooltip :title="ui.density === 'compact' ? '切换为舒适模式' : '切换为紧凑模式'">
            <a-button type="text" class="density-btn" @click="ui.toggle">
              <ColumnHeightOutlined v-if="ui.density === 'compact'" />
              <CompressOutlined v-else />
              <span class="density-text">{{ ui.density === 'compact' ? '紧凑' : '舒适' }}</span>
            </a-button>
          </a-tooltip>
          <a-dropdown placement="bottomRight">
            <span class="user-trigger">
              <a-avatar size="small" class="user-avatar">{{ avatarFallback }}</a-avatar>
              <span class="user-name">{{ displayName }}</span>
            </span>
            <template #overlay>
              <a-menu @click="onUserMenu">
                <a-menu-item key="logout">
                  <logout-outlined /> 退出登录
                </a-menu-item>
              </a-menu>
            </template>
          </a-dropdown>
        </div>
      </a-layout-header>

      <!-- 超管代入会话提示:全屏黄条,显式告知"你不是该企业自己人",并提供一键退出 -->
      <a-alert
        v-if="authStore.isImpersonating"
        type="warning"
        show-icon
        banner
      >
        <template #message>
          <span style="font-weight: 600">超管模拟模式</span>
          ·
          当前以「{{ authStore.tenant?.display_name || authStore.tenant?.name || '未知企业' }}」身份浏览
          (临时会话,2 小时后自动失效)
        </template>
        <template #action>
          <a-button size="small" @click="onExitImpersonation">退出模拟,返回超管台</a-button>
        </template>
      </a-alert>

      <a-alert
        v-if="showExpiryWarn"
        :type="expiryAlertType"
        show-icon
        :message="expiryMessage"
        description="如需续期请联系平台运营方"
        banner
      />

      <!-- 企业认证提示:未通过认证时发布/投放被门禁拦截,这里给出明确指引 -->
      <a-alert v-if="certWarn" :type="certWarn.type" show-icon banner>
        <template #message>{{ certWarn.text }}</template>
        <template #action>
          <a-button size="small" @click="goCert">去企业认证</a-button>
        </template>
      </a-alert>

      <a-layout-content class="portal-content">
        <router-view />
      </a-layout-content>
      <a-layout-footer v-if="branding.icpNumber || branding.gonganBeian" class="portal-footer">
        <BeianFooter
          :icp="branding.icpNumber"
          :icp-link="branding.icpLink"
          :gongan="branding.gonganBeian"
          :gongan-link="branding.gonganLink"
        />
      </a-layout-footer>
    </a-layout>
  </a-layout>
</template>

<script setup lang="ts">
import { computed, h, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  BgColorsOutlined,
  ColumnHeightOutlined,
  CompressOutlined,
  HomeOutlined,
  IdcardOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  ReadOutlined,
  EditOutlined,
  SendOutlined,
  LineChartOutlined,
  GlobalOutlined,
  WalletOutlined,
  BookOutlined,
  VideoCameraOutlined,
  ShopOutlined,
} from '@ant-design/icons-vue'
import type { ItemType } from 'ant-design-vue'

import { useAuthStore } from '@/stores/auth'
import { THEME_TONES, useUiStore, type ThemeTone } from '@/stores/ui'
import { useBrandingStore } from '@/stores/branding'
import BeianFooter from '@/components/BeianFooter.vue'
import AnnouncementCenter from '@/components/AnnouncementCenter.vue'
import ModelSwitcher from '@/components/ModelSwitcher.vue'
import { buildMatrixMenuChildren } from '@/layouts/matrixMenu'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const ui = useUiStore()
const branding = useBrandingStore()
const toneLabel = computed(() => THEME_TONES.find((tone) => tone.value === ui.tone)?.label || '暖砂')
// 无品牌 Logo 时用品牌名首字母占位,不写死平台 logo。
const brandInitial = computed(() => (branding.displayName().trim()[0] || 'G').toUpperCase())

const collapsed = ref(false)
const isMobile = ref(false)
const mobileOpen = ref(false)
let mobileMedia: MediaQueryList | null = null

const displayName = computed(
  () => authStore.user?.display_name || authStore.user?.username || authStore.user?.email || '用户',
)
const avatarFallback = computed(() => {
  const s = authStore.user?.display_name || authStore.user?.email || '?'
  return s[0].toUpperCase()
})

// ── 5 段菜单分组(沿用原项目 01-05 编号体系)──────────────
type MenuRoute = ItemType & { route?: string }

const menuItems = computed<MenuRoute[]>(() => {
  const matrixChildren = buildMatrixMenuChildren({
    canManage: authStore.canManage,
    canViewMediaSquare: authStore.canViewMediaSquare,
    selfmediaEnabled: authStore.tenant?.selfmedia_enabled,
    customSiteEnabled: authStore.tenant?.custom_site_enabled,
    stationGroupEnabled: authStore.tenant?.station_group_enabled,
  })

  return [
  { key: '/home', icon: () => h(HomeOutlined), label: '工作台', route: '/home' },
  ...(authStore.canViewFinance
    ? [{ key: '/wallet', icon: () => h(WalletOutlined), label: '账户与算力', route: '/wallet' }]
    : []),
  // 运营学堂:仅当上级(代理/中心)已开启公众号功能(wechat_ops_enabled)才显示;未开启则其下企业客户不显示此功能(直达 URL 由路由守卫兜底)。
  ...(authStore.tenant?.wechat_ops_enabled
    ? [{ key: '/wechat-ops', icon: () => h(BookOutlined), label: '运营学堂', route: '/wechat-ops' }]
    : []),
  {
    key: 'archive',
    icon: () => h(IdcardOutlined),
    label: `01 ${branding.navName('archive', '企业认证')}`,
    children: [
      { key: '/enterprise-cert', label: '认证资料', route: '/enterprise-cert' },
      ...(authStore.canManageMembers ? [{ key: '/members', label: '成员管理', route: '/members' }] : []),
      ...(authStore.canManageMembers ? [{ key: '/api-keys', label: '开放接口与 MCP', route: '/api-keys' }] : []),
      { key: '/desktop-devices', label: '媒体矩阵设备', route: '/desktop-devices' },
    ],
  },
  {
    key: 'corpus',
    icon: () => h(ReadOutlined),
    label: `02 ${branding.navName('corpus', '创作准备')}`,
    children: [
      { key: '/knowledge', label: '企业知识库', route: '/knowledge' },
      { key: '/keyword-groups', label: '关键词', route: '/keyword-groups' },
      { key: '/gallery', label: '图片素材', route: '/gallery' },
      { key: '/prompts', label: '提示词', route: '/prompts' },
      { key: '/sensitive-templates', label: '敏感词', route: '/sensitive-templates' },
      { key: '/conversion-goals', label: '转化目标', route: '/conversion-goals' },
      { key: '/article-rule-templates', label: '文章规则', route: '/article-rule-templates' },
    ],
  },
  {
    key: 'endorse',
    icon: () => h(EditOutlined),
    label: `03 ${branding.navName('endorse', '文章创作')}`,
    children: [
      { key: '/article-categories', label: '文章分类', route: '/article-categories' },
      { key: '/articles', label: '文章管理', route: '/articles' },
      ...(authStore.canManage ? [
        { key: '/articles/generate', label: '生成文章', route: '/articles/generate' },
        { key: '/articles/batch', label: '批量生成', route: '/articles/batch' },
      ] : []),
    ],
  },
  ...(matrixChildren.length > 0
    ? [{
        key: 'matrix',
        icon: () => h(SendOutlined),
        label: `04 ${branding.navName('matrix', '内容发布')}`,
        children: matrixChildren,
      }]
    : []),
  // 「05 立门面」整组仅在 storefront_enabled=1 时出现:四个子页全部受后端 StorefrontGate 保护,
  // 未开通时进任意一个都会 403。隐藏菜单避免用户点进受限页(直达 URL 仍由页面内空态守卫兜底)。
  ...(authStore.tenant?.storefront_enabled === 1
    ? [{
        key: 'storefront',
        icon: () => h(GlobalOutlined),
        label: `05 ${branding.navName('storefront', '官网与获客')}`,
        children: [
          { key: '/sites', label: '官网管理', route: '/sites' },
          { key: '/article-collections', label: '内容专题', route: '/article-collections' },
          { key: '/leads', label: '客户线索', route: '/leads' },
          ...(authStore.canManage ? [{ key: '/chat-settings', label: 'AI 客服', route: '/chat-settings' }] : []),
        ],
      }]
    : []),
  {
    key: 'metric',
    icon: () => h(LineChartOutlined),
    label: `06 ${branding.navName('metric', '效果监测')}`,
    children: [
      { key: '/metric-dashboard', label: '效果总览', route: '/metric-dashboard' },
      { key: '/metric-accounts', label: 'AI 账号', route: '/metric-accounts' },
      { key: '/douyin-life', label: '抖音来客统计', route: '/douyin-life' },
      { key: '/metric/new', label: '新建监测', route: '/metric/new' },
      { key: '/metric/automation', label: '自动监测', route: '/metric/automation' },
    ],
  },
  ...(authStore.canManage ? [{
    key: '/short-video',
    icon: () => h(VideoCameraOutlined),
    label: `07 ${branding.navName('short_video', '短视频制作')}`,
    route: '/short-video',
  }] : []),
  ...(authStore.canManage && authStore.tenant?.b2b_shop_enabled === 1 ? [{
    key: '/b2b-shop',
    icon: () => h(ShopOutlined),
    label: `08 ${branding.navName('b2b_shop', 'B2B 店铺')}`,
    route: '/b2b-shop',
  }] : []),
  ]
})

const selectedKeys = ref<string[]>([])
const openKeys = ref<string[]>([])

const parentMap: Record<string, string> = {
  '/enterprise-cert': 'archive',
  '/members': 'archive',
  '/api-keys': 'archive',
  '/conversion-goals': 'corpus',
  '/knowledge': 'corpus',
  '/keyword-groups': 'corpus',
  '/keyword-targets': 'corpus',
  '/gallery': 'corpus',
  '/prompts': 'corpus',
  '/sensitive-templates': 'corpus',
  '/article-rule-templates': 'corpus',
  '/article-categories': 'endorse',
  '/articles': 'endorse',
  '/articles/generate': 'endorse',
  '/articles/batch': 'endorse',
  '/media-square': 'matrix',
  '/media-orders': 'matrix',
  '/selfmedia-accounts': 'matrix',
  '/custom-sites': 'matrix',
  '/station-group': 'matrix',
  '/automation-templates': 'matrix',
  '/sites': 'storefront',
  '/article-collections': 'storefront',
  '/leads': 'storefront',
  '/chat-settings': 'storefront',
  '/metric-dashboard': 'metric',
  '/metric-accounts': 'metric',
  '/douyin-life': 'metric',
  '/metric/new': 'metric',
  '/metric/automation': 'metric',
}

watch(
  () => route.path,
  (path) => {
    closeMobileNav()
    // 文章详情(/articles/:id) 也归到 endorse 分组,但保留 generate/batch 这类工具页的自身高亮
    const isToolPath = path === '/articles/generate' || path === '/articles/batch'
    const key = path.startsWith('/articles/') && !isToolPath ? '/articles' : path
    selectedKeys.value = [key]
    const parent = parentMap[key]
    if (parent && !openKeys.value.includes(parent)) {
      openKeys.value = [...openKeys.value, parent]
    }
  },
  { immediate: true },
)

function onMenuClick(info: { key: string }) {
  const flatten = (items: MenuRoute[]): MenuRoute[] =>
    items.flatMap((it: any) => (it.children ? flatten(it.children) : [it]))
  const item = flatten(menuItems.value).find((it: any) => it.key === info.key)
  if (item?.route) router.push(item.route).catch(() => undefined)
  closeMobileNav()
}

async function toggleSidebar() {
  if (!isMobile.value) {
    collapsed.value = !collapsed.value
    return
  }
  if (mobileOpen.value) {
    closeMobileNav(true)
    return
  }
  mobileOpen.value = true
  await nextTick()
  firstMobileNavItem()?.focus()
}

function firstMobileNavItem(): HTMLElement | null {
  return document.querySelector('#portal-navigation [role="menuitem"]')
}

function closeMobileNav(restoreFocus = false) {
  const wasOpen = mobileOpen.value
  mobileOpen.value = false
  if (restoreFocus && wasOpen) nextTick(() => document.getElementById('portal-nav-trigger')?.focus())
}

function syncMobile() {
  isMobile.value = mobileMedia?.matches ?? false
  if (!isMobile.value) closeMobileNav()
}

function onLayoutKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') closeMobileNav(true)
  if (event.key !== 'Tab' || !mobileOpen.value) return
  const nav = document.getElementById('portal-navigation')
  const focusable = Array.from(nav?.querySelectorAll<HTMLElement>('a, button, [role="menuitem"], [tabindex]:not([tabindex="-1"])') || [])
    .filter((item) => !item.hasAttribute('disabled'))
  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  if (!first || !last) return
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault()
    first.focus()
  }
}

function onToneMenu({ key }: { key: string | number }) {
  ui.setTone(String(key) as ThemeTone)
}

async function onUserMenu({ key }: { key: string | number }) {
  if (key === 'logout') {
    await authStore.logout()
    router.replace({ name: 'login' })
  }
}

// 退出 impersonation:与普通 logout 走同一接口(清 portal cookie),但跳回 admin 而非 login。
// 因为超管自己的 admin cookie 没被清,/admin/ 回去能直接登录态
async function onExitImpersonation() {
  await authStore.logout()
  // 同一域名不同子路径:admin 仍持 admin cookie,直接跳回去
  window.location.href = '/admin/'
}

// 到期 banner:days_left=-1 永久不显示;<=30 天显示
const showExpiryWarn = computed(() => {
  const t = authStore.tenant
  if (!t) return false
  if (t.days_left < 0) return false
  return t.days_left <= 30
})

const expiryAlertType = computed(() => {
  const n = authStore.tenant?.days_left ?? 0
  if (n === 0) return 'error'
  if (n <= 7) return 'error'
  return 'warning'
})

const expiryMessage = computed(() => {
  const n = authStore.tenant?.days_left ?? 0
  if (n === 0) return '服务期已到期,部分功能将被限制'
  return `服务期还剩 ${n} 天到期(套餐: ${authStore.tenant?.service_plan || ''})`
})

// 企业认证提示栏:cert_status 非 verified 时,顶部条说明"发布/投放受限"并引导去认证页。
const certWarn = computed<{ type: 'info' | 'warning' | 'error'; text: string } | null>(() => {
  const s = authStore.tenant?.cert_status
  if (!s || s === 'verified') return null
  if (s === 'pending') return { type: 'info', text: '企业认证审核中,通过后方可对外发布站点 / 媒体广场投放' }
  if (s === 'rejected') return { type: 'error', text: '企业认证未通过,请修改材料后重新提交;通过前无法对外发布站点 / 媒体广场投放' }
  return { type: 'warning', text: '企业尚未完成认证,完成认证审核后方可对外发布站点 / 媒体广场投放' }
})

function goCert() {
  router.push({ name: 'enterprise-cert' })
}

function onUnauthorized() {
  router.replace({ name: 'login' })
}

watch(mobileOpen, (open) => document.body.classList.toggle('nav-drawer-open', open))

onMounted(() => {
  document.documentElement.dataset.tone = ui.tone
  mobileMedia = window.matchMedia('(max-width: 1024px)')
  syncMobile()
  mobileMedia.addEventListener('change', syncMobile)
  window.addEventListener('keydown', onLayoutKeydown)
  window.addEventListener('geo:unauthorized', onUnauthorized)
})

onUnmounted(() => {
  mobileMedia?.removeEventListener('change', syncMobile)
  window.removeEventListener('keydown', onLayoutKeydown)
  window.removeEventListener('geo:unauthorized', onUnauthorized)
  document.body.classList.remove('nav-drawer-open')
  delete document.documentElement.dataset.tone
})
</script>

<style scoped>
.portal-layout {
  min-height: 100vh;
  background: var(--g-bg-page-gradient);
}
.portal-layout :deep(.ant-layout) { background: transparent; }
/* 方案 C 深色导航:主色仅用于当前项和关键反馈。 */
.portal-sider {
  background: var(--g-sider-bg) !important;
  border-right: 1px solid var(--g-sider-border);
  /* sider 内容用 flex 布局:logo 固定在顶,menu 占满剩余高度并独立滚动 */
  display: flex !important;
  flex-direction: column;
  height: 100vh;
  position: sticky;
  top: 0;
}
.portal-sider :deep(.ant-layout-sider-children) {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}
.portal-sider :deep(.ant-menu) {
  background: transparent !important;
  border: none !important;
  /* 菜单条目多于视口时纵向滚动,横向溢出隐藏 */
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  /* Firefox 滚动条:窄 + 半透明灰,与 Linear / VSCode 风格一致 */
  scrollbar-width: thin;
  scrollbar-color: rgba(148, 163, 184, 0.4) transparent;
}
/* WebKit (Chrome / Edge / Safari) 滚动条:8px 宽,hover 才显色,不挡 UI */
.portal-sider :deep(.ant-menu)::-webkit-scrollbar {
  width: 6px;
  height: 6px;
}
.portal-sider :deep(.ant-menu)::-webkit-scrollbar-track {
  background: transparent;
}
.portal-sider :deep(.ant-menu)::-webkit-scrollbar-thumb {
  background: transparent;
  border-radius: 3px;
  transition: background 0.2s;
}
.portal-sider:hover :deep(.ant-menu)::-webkit-scrollbar-thumb {
  background: rgba(148, 163, 184, 0.35);
}
.portal-sider :deep(.ant-menu)::-webkit-scrollbar-thumb:hover {
  background: rgba(100, 116, 139, 0.55);
}
.portal-sider :deep(.ant-menu-item),
.portal-sider :deep(.ant-menu-submenu-title) {
  border-radius: var(--g-radius-md) !important;
  margin: 4px 12px !important;
  width: calc(100% - 24px) !important;
  color: var(--g-sider-text) !important;
  font-weight: var(--g-fw-medium);
  height: 40px;
  line-height: 40px;
  font-size: var(--g-fs-base);
  transition: all var(--g-trans-base) !important;
}
/* 代理可自定义栏目名称(最长 40 字),长文案在侧栏单行省略,绝不溢出/换行撑破菜单项。 */
.portal-sider :deep(.ant-menu-title-content) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.portal-sider :deep(.ant-menu-item:hover),
.portal-sider :deep(.ant-menu-submenu-title:hover) {
  background: var(--g-sider-bg-hover) !important;
  color: var(--g-sider-text-active) !important;
}
.portal-sider :deep(.ant-menu-item-selected) {
  background: var(--g-sider-bg-active) !important;
  color: var(--g-sider-text-active) !important;
  font-weight: var(--g-fw-semibold);
  position: relative;
}
.portal-sider :deep(.ant-menu-item-selected::before) {
  content: '';
  position: absolute;
  left: 0;
  top: 8px;
  bottom: 8px;
  width: 3px;
  background: var(--g-primary);
  border-radius: 0 3px 3px 0;
}
.portal-sider :deep(.ant-menu-item-selected:hover) {
  background: var(--g-sider-bg-active) !important;
  color: var(--g-sider-text-active) !important;
}
.portal-sider :deep(.ant-menu-item-selected .anticon) {
  color: var(--g-sider-text-active) !important;
}
.portal-sider :deep(.ant-menu-submenu-arrow),
.portal-sider :deep(.ant-menu-item .anticon),
.portal-sider :deep(.ant-menu-submenu-title .anticon) {
  color: var(--g-sider-text-dim) !important;
}
.portal-sider :deep(.ant-menu-submenu-title:hover .anticon) {
  color: var(--g-sider-text-active) !important;
}
.portal-sider :deep(.ant-menu-sub.ant-menu-inline) {
  background: transparent !important;
}

.logo {
  height: 72px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  font-weight: var(--g-fw-bold);
  color: var(--g-sider-text-active);
  border-bottom: 1px solid var(--g-sider-border);
}
.logo-mark {
  width: 36px;
  height: 36px;
  border-radius: var(--g-radius-md);
  background: #fff;
  display: flex;
  align-items: center;
  justify-content: center;
  box-shadow: 0 2px 8px rgba(15, 23, 42, 0.08);
  overflow: hidden;
}
.logo-mark img {
  width: 28px;
  height: 28px;
  object-fit: contain;
}
.logo-letter {
  font-size: 18px;
  font-weight: 700;
  color: var(--g-primary, #1e40af);
}
.logo-text {
  font-size: 16px;
}
.logo.collapsed .logo-text {
  display: none;
}

.portal-header {
  background: var(--g-tone-card);
  background: color-mix(in srgb, var(--g-tone-card) 88%, transparent);
  backdrop-filter: blur(16px);
  padding: 0 var(--g-space-8);
  display: flex;
  justify-content: space-between;
  align-items: center;
  border-bottom: 1px solid var(--g-tone-border);
  height: 72px;
  line-height: 72px;
  position: sticky;
  top: 0;
  z-index: 20;
}
.header-left,
.header-right {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
}
.trigger {
  font-size: 18px;
  min-width: 40px;
  height: 40px;
  padding: 0 var(--g-space-3);
  cursor: pointer;
  color: var(--g-text-3);
}
.trigger:hover {
  color: var(--g-primary);
}
.org-name {
  color: var(--g-text-1);
  font-weight: var(--g-fw-semibold);
  font-size: var(--g-fs-md);
  letter-spacing: var(--g-letter-tight);
}
.plan-tag {
  background: var(--g-primary-bg) !important;
  color: var(--g-primary-active) !important;
  border: none !important;
  font-weight: var(--g-fw-medium);
}
.user-trigger {
  display: flex;
  align-items: center;
  gap: var(--g-space-2);
  cursor: pointer;
  padding: 0 var(--g-space-3);
  border-radius: var(--g-radius-pill);
  transition: background var(--g-trans-fast);
  height: 40px;
}
.header-right :deep(.ann-bell-btn),
.header-right :deep(.model-btn) { min-width: 40px; height: 40px; }
.user-trigger:hover {
  background: var(--g-primary-bg);
}
.user-avatar {
  background: var(--g-primary) !important;
}
.user-name {
  font-size: var(--g-fs-base);
  color: var(--g-text-2);
  font-weight: var(--g-fw-medium);
}
.portal-content {
  width: min(1600px, calc(100% - 64px));
  margin: var(--g-space-8) auto;
  padding: 0;
  background: transparent;
  min-height: calc(100vh - 72px - var(--g-space-8) * 2);
}
.portal-footer {
  background: var(--g-tone-card);
  border-top: 1px solid var(--g-tone-border);
  padding: 14px 24px;
  text-align: center;
}

.density-btn,
.tone-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--g-text-3) !important;
  padding: 0 12px !important;
  min-width: 40px !important;
  height: 40px !important;
  border-radius: var(--g-radius-md) !important;
}
.density-btn:hover,
.tone-btn:hover {
  background: var(--g-primary-bg-2) !important;
  color: var(--g-primary-active) !important;
}
.density-text,
.tone-text {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-medium);
}
.tone-option {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 112px;
}
.tone-swatch {
  width: 16px;
  height: 16px;
  border: 1px solid rgba(15, 23, 42, 0.15);
  border-radius: 50%;
  box-shadow: inset 0 0 0 2px rgba(255, 255, 255, 0.65);
}
:global(body.nav-drawer-open) { overflow: hidden; }
.mobile-mask { display: none; }
:global(body.compact) .portal-header { height: 62px; line-height: 62px; }
:global(body.compact) .portal-content { min-height: calc(100vh - 62px - var(--g-space-8) * 2); }

@media (max-width: 1100px) {
  .tone-text,
  .density-text,
  .user-name { display: none; }
  .portal-content { width: min(100% - 40px, 1600px); }
}

@media (max-width: 700px) {
  .portal-header { padding: 0 14px; }
  .org-name,
  .plan-tag { display: none; }
  .header-right { gap: 4px; }
  .portal-header :deep(.model-name),
  .portal-header :deep(.model-caret) { display: none; }
  .portal-content { width: calc(100% - 24px); margin: 16px auto; }
}

@media (max-width: 1024px) {
  .portal-sider {
    position: fixed !important;
    inset: 0 auto 0 0;
    z-index: 1001;
    width: 272px !important;
    min-width: 272px !important;
    max-width: 272px !important;
    transform: translateX(-100%);
    visibility: hidden;
    pointer-events: none;
    transition: transform var(--g-trans-base) !important;
  }
  .portal-sider.mobile-open { transform: translateX(0); visibility: visible; pointer-events: auto; }
  .mobile-mask {
    display: block;
    position: fixed;
    inset: 0;
    z-index: 1000;
    padding: 0;
    border: 0;
    background: var(--g-bg-mask);
    cursor: pointer;
  }
}

@media (max-width: 480px) {
  .portal-header { height: 64px; line-height: 64px; padding: 0 8px; }
  .portal-content { width: calc(100% - 16px); margin: 12px auto; }
  .header-left { gap: 2px; }
  .trigger,
  .tone-btn,
  .density-btn { min-width: 36px !important; width: 36px; padding: 0 !important; }
  .user-trigger { padding: 0 4px; }
  .portal-footer { padding: 12px 8px; }
}
</style>
