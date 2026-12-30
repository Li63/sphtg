<template>
  <a-layout class="agent-layout">
    <a-layout-sider
      id="agent-navigation"
      :width="272"
      :collapsed-width="76"
      theme="light"
      class="sider"
      :class="{ 'mobile-open': mobileOpen }"
      :aria-hidden="isMobile && !mobileOpen"
      :inert="isMobile && !mobileOpen"
      collapsible
      :collapsed="isMobile ? false : collapsed"
      :trigger="null"
    >
      <div class="brand">
        <img v-if="logoUrl" :src="logoUrl" class="brand-logo" alt="logo" />
        <div v-else class="brand-logo brand-logo--fallback">{{ avatar }}</div>
        <div v-if="!collapsed || isMobile" class="brand-text">
          <div class="brand-name">{{ brandName }}</div>
          <div class="brand-sub">代理控制台</div>
        </div>
      </div>
      <a-menu :selectedKeys="selectedKeys" mode="inline" theme="light" class="menu" @click="onMenu">
        <a-menu-item v-for="it in menu" :key="it.key">
          <template #icon><component :is="it.icon" /></template>
          {{ it.label }}
        </a-menu-item>
      </a-menu>
    </a-layout-sider>
    <button v-if="isMobile && mobileOpen" type="button" class="mobile-mask" aria-label="关闭导航" @click="closeMobileNav(true)" />
    <a-layout>
      <a-layout-header class="header">
        <div class="header-left">
          <a-button
            id="agent-nav-trigger"
            type="text"
            class="collapse-btn"
            aria-label="切换导航"
            aria-controls="agent-navigation"
            :aria-expanded="isMobile ? mobileOpen : !collapsed"
            @click="toggleSidebar"
          >
            <component :is="mobileOpen || (!isMobile && !collapsed) ? MenuFoldOutlined : MenuUnfoldOutlined" />
          </a-button>
          <span class="title">{{ currentTitle }}</span>
        </div>
        <div class="header-right">
          <AnnouncementCenter />
          <a-tooltip title="待审事项">
            <a-badge :count="pendingTotal" :overflow-count="99" :offset="[-4, 4]" size="small">
              <a-button type="text" class="bell-btn" @click="goReview">
                <BellOutlined />
              </a-button>
            </a-badge>
          </a-tooltip>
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
          <a-dropdown placement="bottomRight">
          <span class="user">
            <a-avatar size="small" :style="{ background: 'var(--ant-color-primary, #1e40af)' }">{{ avatar }}</a-avatar>
            <span class="uname">{{ brandName }}</span>
            <DownOutlined class="caret" />
          </span>
          <template #overlay>
            <a-menu @click="onUserMenu">
              <a-menu-item key="role" disabled>
                <span class="role-tag">{{ roleLabel }}</span>
              </a-menu-item>
              <a-menu-divider />
              <a-menu-item key="branding"><SkinOutlined /> 品牌与域名</a-menu-item>
              <a-menu-item key="logout"><LogoutOutlined /> 退出登录</a-menu-item>
            </a-menu>
          </template>
        </a-dropdown>
        </div>
      </a-layout-header>

      <!-- 超管「代入代理端」会话提示:全屏黄条,显式告知非代理本人,并提供一键退出回超管台 -->
      <a-alert v-if="auth.isImpersonating" type="warning" show-icon banner>
        <template #message>
          <span style="font-weight: 600">超管模拟模式</span>
          ·
          当前以「{{ auth.me?.tenant?.display_name || auth.me?.tenant?.name || '未知代理' }}」代理身份浏览
          (临时会话,2 小时后自动失效)
        </template>
        <template #action>
          <a-button size="small" @click="onExitImpersonation">退出模拟,返回超管台</a-button>
        </template>
      </a-alert>

      <a-layout-content class="content"><router-view /></a-layout-content>
      <a-layout-footer v-if="branding.icpNumber || branding.gonganBeian" class="layout-footer">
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
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  BgColorsOutlined,
  LogoutOutlined,
  SkinOutlined,
  DownOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  BellOutlined,
} from '@ant-design/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import { THEME_TONES, useUiStore, type ThemeTone } from '@/stores/ui'
import { visibleMenu } from '@/config/menu'
import { reviewApi } from '@/api/review'
import BeianFooter from '@/components/BeianFooter.vue'
import AnnouncementCenter from '@/components/AnnouncementCenter.vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const branding = useBrandingStore()
const ui = useUiStore()
const collapsed = ref(false)
const isMobile = ref(false)
const mobileOpen = ref(false)
let mobileMedia: MediaQueryList | null = null

// 菜单按代理已获授权的能力位过滤(独立部署 / GEO体检报告;同后端门禁,纯体验层隐藏)。
const menu = computed(() =>
  visibleMenu(
    auth.me?.tenant?.node_deploy_enabled === 1,
    auth.me?.tenant?.geo_checkup_enabled === 1,
    auth.me?.tenant?.station_group_agent_enabled === 1,
  ),
)

// 高亮:详情页用 meta.menuKey 归属到父菜单,否则用路由名。
const selectedKeys = computed<string[]>(() => {
  const key = (route.meta.menuKey as string) || (route.name as string) || ''
  return key ? [key] : []
})

const currentTitle = computed(() => (typeof route.meta.title === 'string' ? route.meta.title : '代理控制台'))
// 品牌名:优先白标解析值,回落代理租户显示名,再回落中性文案(不硬编码平台名)。
const brandName = computed(() => branding.brandName || auth.me?.tenant?.display_name || auth.me?.tenant?.name || '代理控制台')
const logoUrl = computed(() => branding.logoUrl || auth.me?.tenant?.logo_url || '')
const avatar = computed(() => (brandName.value[0] || 'A').toUpperCase())
const roleLabel = computed(() => (auth.me?.role === 'agent_admin' ? '代理管理员' : '代理成员'))
const toneLabel = computed(() => THEME_TONES.find((tone) => tone.value === ui.tone)?.label || '暖砂')

watch(() => route.fullPath, () => closeMobileNav())
watch(mobileOpen, (open) => document.body.classList.toggle('nav-drawer-open', open))

function onMenu({ key }: { key: string | number }) {
  router.push({ name: String(key) }).catch(() => undefined)
  closeMobileNav()
}
function onToneMenu({ key }: { key: string | number }) {
  ui.setTone(String(key) as ThemeTone)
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
  return document.querySelector('#agent-navigation [role="menuitem"]')
}

function closeMobileNav(restoreFocus = false) {
  const wasOpen = mobileOpen.value
  mobileOpen.value = false
  if (restoreFocus && wasOpen) nextTick(() => document.getElementById('agent-nav-trigger')?.focus())
}

function syncMobile() {
  isMobile.value = mobileMedia?.matches ?? false
  if (!isMobile.value) closeMobileNav()
}

function onLayoutKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') closeMobileNav(true)
  if (event.key !== 'Tab' || !mobileOpen.value) return
  const nav = document.getElementById('agent-navigation')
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
async function onUserMenu({ key }: { key: string | number }) {
  if (key === 'logout') {
    await auth.logout()
    router.replace({ name: 'login' })
  } else if (key === 'branding') {
    router.push({ name: 'branding' }).catch(() => undefined)
  }
}

function onUnauthorized() {
  router.replace({ name: 'login' })
}

// 退出代入:与普通 logout 走同一接口(清 agent cookie),但跳回 /admin/ 而非登录页。
// 超管自己的 admin cookie 未被清,回去仍是登录态。
async function onExitImpersonation() {
  await auth.logout()
  window.location.href = '/admin/'
}

// 顶栏待审徽标:聚合 待审认证/投放/自动任务。
const pendingTotal = ref(0)
function goReview() {
  router.push({ name: 'review' }).catch(() => undefined)
}
async function loadPending() {
  try {
    const { data } = await reviewApi.pendingCounts()
    pendingTotal.value = data.total
  } catch {
    /* 静默 */
  }
}

onMounted(() => {
  document.documentElement.dataset.tone = ui.tone
  mobileMedia = window.matchMedia('(max-width: 980px)')
  syncMobile()
  mobileMedia.addEventListener('change', syncMobile)
  window.addEventListener('keydown', onLayoutKeydown)
  window.addEventListener('geo:unauthorized', onUnauthorized)
  // 登录后拉取代理自有品牌(权威),覆盖按 host 的公开解析。
  branding.loadAgent()
  loadPending()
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
.agent-layout {
  min-height: 100vh;
  background: var(--g-bg-page-gradient);
}
.agent-layout :deep(.ant-layout) { background: transparent; }
.sider {
  background: var(--g-sider-bg) !important;
  border-right: 1px solid var(--g-sider-border);
  box-shadow: 8px 0 30px rgba(30, 35, 32, 0.08);
  position: sticky !important;
  top: 0;
  height: 100vh;
  overflow-y: auto;
}
.brand {
  height: 72px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 18px;
  border-bottom: 1px solid var(--g-sider-border);
}
.brand-logo {
  width: 32px;
  height: 32px;
  object-fit: contain;
  border-radius: 8px;
  flex-shrink: 0;
}
.brand-logo--fallback {
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-weight: 700;
  background: var(--ant-color-primary, #1e40af);
}
.brand-name {
  font-weight: 700;
  font-size: 14px;
  line-height: 1.2;
  max-width: 130px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--g-sider-text-active);
}
.brand-sub {
  font-size: 11px;
  color: var(--g-sider-text-dim);
}
.menu {
  background: transparent !important;
  border-inline-end: none !important;
  padding: 12px;
}
.menu :deep(.ant-menu-item) {
  border-radius: var(--g-radius-md);
  color: var(--g-sider-text);
  height: 40px;
  line-height: 40px;
  margin-block: 3px;
}
.menu :deep(.ant-menu-item .anticon) {
  color: var(--g-sider-text-dim);
}
.menu :deep(.ant-menu-item:hover) {
  color: var(--g-sider-text-active) !important;
  background: var(--g-sider-bg-hover) !important;
}
.menu :deep(.ant-menu-item-selected) {
  color: var(--g-sider-text-active) !important;
  background: var(--g-sider-bg-active) !important;
  box-shadow: inset 3px 0 var(--g-primary);
}
.menu :deep(.ant-menu-item-selected .anticon) {
  color: var(--g-sider-text-active) !important;
}
.header {
  height: 72px;
  line-height: 72px;
  background: var(--g-tone-card);
  background: color-mix(in srgb, var(--g-tone-card) 88%, transparent);
  backdrop-filter: blur(16px);
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 0 32px;
  border-bottom: 1px solid var(--g-tone-border);
  position: sticky;
  top: 0;
  z-index: 20;
}
.header-left {
  display: flex;
  align-items: center;
  gap: 14px;
}
.collapse-btn {
  display: inline-grid;
  place-items: center;
  min-width: 40px;
  height: 40px;
  padding: 0;
  color: var(--g-tone-muted);
  font-size: 17px;
}
.title {
  font-weight: 600;
  font-size: 15px;
  color: var(--g-tone-heading);
}
.header-right {
  display: inline-flex;
  align-items: center;
  gap: 12px;
}
/* 待审铃铛与公告铃铛(AnnouncementCenter 的 .ann-bell-btn)对齐为同款图标按钮:
   同尺寸命中区、同 hover 反馈、同徽标尺寸,避免顶栏两个入口结构不对称(评审 #26)。 */
.bell-btn {
  width: 40px;
  height: 40px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 18px;
  color: #64748b;
}
.user {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  padding: 6px 8px;
  border-radius: 8px;
  transition: background 0.2s;
  min-height: 40px;
}
.header-right :deep(.ann-bell-btn) { min-width: 40px; height: 40px; }
.user:hover {
  background: var(--g-tone-surface);
}
.uname {
  font-size: 13px;
  color: var(--g-tone-text);
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.caret {
  font-size: 10px;
  color: #9aa3b2;
}
.role-tag {
  font-size: 12px;
  color: #94a3b8;
}
.content {
  width: min(1600px, calc(100% - 64px));
  min-height: calc(100vh - 72px - 64px);
  margin: 32px auto;
  background: transparent;
  overflow: auto;
}
.layout-footer {
  background: var(--g-tone-card);
  border-top: 1px solid var(--g-tone-border);
  padding: 14px 24px;
  text-align: center;
}
.tone-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 40px !important;
  height: 40px !important;
  padding: 0 10px !important;
  color: var(--g-tone-muted) !important;
  border-radius: var(--g-radius-md) !important;
}
.tone-btn:hover {
  color: var(--g-primary) !important;
  background: var(--g-tone-surface) !important;
}
.tone-text { font-size: var(--g-fs-sm); font-weight: var(--g-fw-medium); }
.tone-option { display: inline-flex; align-items: center; gap: 10px; min-width: 112px; }
.tone-swatch {
  width: 16px;
  height: 16px;
  border: 1px solid rgba(15, 23, 42, 0.15);
  border-radius: 50%;
  box-shadow: inset 0 0 0 2px rgba(255, 255, 255, 0.65);
}
:global(body.nav-drawer-open) { overflow: hidden; }
.mobile-mask { display: none; }

@media (max-width: 1100px) {
  .tone-text,
  .uname,
  .caret { display: none; }
  .content { width: min(100% - 40px, 1600px); }
}

@media (max-width: 700px) {
  .header { padding: 0 14px; }
  .header-right { gap: 4px; }
  .title { max-width: 120px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .content { width: calc(100% - 24px); margin: 16px auto; }
}

@media (max-width: 980px) {
  .sider {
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
  .sider.mobile-open { transform: translateX(0); visibility: visible; pointer-events: auto; }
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
</style>
