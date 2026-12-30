<template>
  <a-layout class="admin-layout">
    <a-layout-sider
      id="admin-navigation"
      :collapsed="isMobile ? false : collapsed"
      :trigger="null"
      collapsible
      :width="272"
      :collapsed-width="76"
      class="admin-sider"
      :class="{ 'mobile-open': mobileOpen }"
      :aria-hidden="isMobile && !mobileOpen"
      :inert="isMobile && !mobileOpen"
    >
      <div class="logo" :class="{ collapsed: collapsed && !isMobile }">
        <div class="logo-mark">
          <img v-if="branding.logoUrl" :src="branding.logoUrl" alt="logo" />
          <span v-else class="logo-letter">{{ brandInitial }}</span>
        </div>
        <div v-if="!collapsed || isMobile" class="logo-text">
          <div class="logo-text__main">{{ brandName }}</div>
          <div class="logo-text__sub">超管控制台</div>
        </div>
      </div>

      <!-- 侧栏菜单:全部从 menu 单一数据源派生(中心/节点形态已过滤) -->
      <div v-for="grp in menuGroups" :key="grp.group" class="menu-section">
        <div v-if="!collapsed || isMobile" class="menu-section__label">{{ grp.group }}</div>
        <a-menu
          v-model:selectedKeys="selectedKeys"
          mode="inline"
          theme="light"
          @click="onMenu"
        >
          <a-menu-item v-for="it in grp.items" :key="it.key">
            <template #icon><component :is="it.icon" /></template>
            {{ it.label }}
            <span v-if="(!collapsed || isMobile) && review.countForMenu(it.key) > 0" class="menu-badge">
              {{ review.countForMenu(it.key) > 99 ? '99+' : review.countForMenu(it.key) }}
            </span>
          </a-menu-item>
        </a-menu>
      </div>
    </a-layout-sider>

    <button v-if="isMobile && mobileOpen" type="button" class="mobile-mask" aria-label="关闭导航" @click="closeMobileNav(true)" />

    <a-layout>
      <a-layout-header class="admin-header">
        <div class="header-left">
          <a-button
            id="admin-nav-trigger"
            type="text"
            class="trigger"
            aria-label="切换导航"
            aria-controls="admin-navigation"
            :aria-expanded="isMobile ? mobileOpen : !collapsed"
            @click="toggleSidebar"
          >
            <MenuFoldOutlined v-if="mobileOpen || (!isMobile && !collapsed)" />
            <MenuUnfoldOutlined v-else />
          </a-button>
          <a-breadcrumb class="header-crumb">
            <a-breadcrumb-item v-if="currentLeaf">
              <a-dropdown v-if="siblings.length > 1" :trigger="['click']">
                <span class="crumb-group">{{ currentLeaf.group }}</span>
                <template #overlay>
                  <a-menu :selected-keys="selectedKeys" @click="onCrumbJump">
                    <a-menu-item v-for="s in siblings" :key="s.key">{{ s.label }}</a-menu-item>
                  </a-menu>
                </template>
              </a-dropdown>
              <span v-else class="crumb-group">{{ currentLeaf.group }}</span>
            </a-breadcrumb-item>
            <a-breadcrumb-item>
              <span class="crumb-current">{{ currentTitle }}</span>
            </a-breadcrumb-item>
          </a-breadcrumb>
        </div>

        <div class="header-right">
          <a-tooltip title="按 ⌘K / Ctrl+K 全局搜索">
            <a-button type="text" class="search-btn" @click="openSearch">
              <SearchOutlined />
              <span class="search-text">搜索</span>
              <span class="search-kbd">⌘K</span>
            </a-button>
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
                  <LogoutOutlined /> 退出登录
                </a-menu-item>
              </a-menu>
            </template>
          </a-dropdown>
        </div>
      </a-layout-header>

      <a-layout-content class="admin-content">
        <router-view />
      </a-layout-content>
      <a-layout-footer v-if="branding.icpNumber || branding.gonganBeian" class="admin-footer">
        <BeianFooter
          :icp="branding.icpNumber"
          :icp-link="branding.icpLink"
          :gongan="branding.gonganBeian"
          :gongan-link="branding.gonganLink"
        />
      </a-layout-footer>
    </a-layout>

    <!-- ⌘K 全局搜索(轻量版:模糊匹配菜单标题,直接跳转) -->
    <a-modal v-model:open="searchOpen" :footer="null" :closable="false" width="560px" class="search-modal">
      <a-input
        ref="searchInputRef"
        v-model:value="searchKw"
        size="large"
        placeholder="搜索菜单 / 功能,Enter 跳转"
        autocomplete="off"
        @keydown.esc="searchOpen = false"
        @keydown.enter="onSearchEnter"
      >
        <template #prefix><SearchOutlined /></template>
      </a-input>
      <div class="search-results">
        <div v-if="searchResults.length" class="search-group-label">菜单</div>
        <a
          v-for="(item, idx) in searchResults"
          :key="item.key"
          class="search-result-item"
          :class="{ active: idx === searchActiveIdx }"
          @click="jumpTo(item.key)"
          @mouseenter="searchActiveIdx = idx"
        >
          <span class="search-result-item__title">{{ item.label }}</span>
          <span class="search-result-item__path">{{ item.group }}</span>
        </a>

        <div v-if="orgResults.length" class="search-group-label">企业</div>
        <a
          v-for="o in orgResults"
          :key="`org-${o.id}`"
          class="search-result-item"
          @click="jumpToOrg(o)"
        >
          <span class="search-result-item__title">{{ o.display_name || o.name }}</span>
          <span class="search-result-item__path">企业 #{{ o.id }}</span>
        </a>

        <div v-if="orgSearching" class="search-hint">搜索企业中…</div>
        <div v-if="searchResults.length === 0 && orgResults.length === 0 && !orgSearching" class="search-empty">
          无匹配
        </div>
      </div>
    </a-modal>
  </a-layout>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  BgColorsOutlined,
  ColumnHeightOutlined,
  CompressOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SearchOutlined,
} from '@ant-design/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { THEME_TONES, useUiStore, type ThemeTone } from '@/stores/ui'
import { useServerStore } from '@/stores/server'
import { useReviewStore } from '@/stores/review'
import { useBrandingStore } from '@/stores/branding'
import BeianFooter from '@/components/BeianFooter.vue'
import { findLeaf, siblingsOf, visibleGroups, visibleLeaves } from '@/config/menu'
import { orgsApi, type Organization } from '@/api/orgs'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const ui = useUiStore()
const srv = useServerStore()
const review = useReviewStore()
const branding = useBrandingStore()
const toneLabel = computed(() => THEME_TONES.find((tone) => tone.value === ui.tone)?.label || '暖砂')
srv.load()

// 白标:侧栏品牌名取运行期解析值,取不到回落中性文案「超管控制台」,绝不回落平台品牌名。
const brandName = computed(() => branding.brandName || '超管控制台')
// 无品牌 Logo 时用品牌名首字母占位,不写死平台 logo。
const brandInitial = computed(() => (brandName.value.trim()[0] || 'A').toUpperCase())
const collapsed = ref(false)
const isMobile = ref(false)
const mobileOpen = ref(false)
let mobileMedia: MediaQueryList | null = null
const selectedKeys = ref<string[]>([])

const routeName = computed(() => (typeof route.name === 'string' ? route.name : ''))

// 侧栏分组 / 面包屑 / 标题 / 搜索 全部从 menu 单一数据源派生
const menuGroups = computed(() => visibleGroups(srv.isNode))
const currentLeaf = computed(() => findLeaf(routeName.value))
const siblings = computed(() => siblingsOf(routeName.value, srv.isNode))

const currentTitle = computed(() => {
  if (currentLeaf.value) return currentLeaf.value.label
  const t = route.meta.title
  return typeof t === 'string' ? t : '超管控制台'
})

const displayName = computed(
  () => authStore.user?.display_name || authStore.user?.username || authStore.user?.email || '超管',
)
const avatarFallback = computed(() => {
  const s = authStore.user?.display_name || authStore.user?.email || 'A'
  return s[0].toUpperCase()
})

watch(
  () => route.name,
  (name) => {
    closeMobileNav()
    if (typeof name === 'string') selectedKeys.value = [name]
  },
  { immediate: true },
)

function onMenu({ key }: { key: string | number }) {
  router.push({ name: String(key) }).catch(() => undefined)
  closeMobileNav()
}

function onCrumbJump({ key }: { key: string | number }) {
  router.push({ name: String(key) }).catch(() => undefined)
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
  return document.querySelector('#admin-navigation [role="menuitem"]')
}

function closeMobileNav(restoreFocus = false) {
  const wasOpen = mobileOpen.value
  mobileOpen.value = false
  if (restoreFocus && wasOpen) nextTick(() => document.getElementById('admin-nav-trigger')?.focus())
}

function syncMobile() {
  isMobile.value = mobileMedia?.matches ?? false
  if (!isMobile.value) closeMobileNav()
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

// ⌘K 全局搜索:基于当前形态(中心/节点)可见的菜单叶子,杜绝搜到隐藏项后被路由拦回
const searchOpen = ref(false)
const searchKw = ref('')
const searchActiveIdx = ref(0)
const searchInputRef = ref<{ focus: () => void } | null>(null)

const searchResults = computed(() => {
  const all = visibleLeaves(srv.isNode)
  const kw = searchKw.value.trim().toLowerCase()
  if (!kw) return all
  return all.filter((m) => m.label.toLowerCase().includes(kw) || m.path.includes(kw))
})

// ⌘K 联动企业搜索:输入关键字时并行查企业,点击直达「企业管理」并预过滤
const orgResults = ref<Organization[]>([])
const orgSearching = ref(false)
let orgSearchTimer: ReturnType<typeof setTimeout> | null = null

watch(searchKw, (kw) => {
  if (orgSearchTimer) clearTimeout(orgSearchTimer)
  const q = kw.trim()
  if (!q) {
    orgResults.value = []
    orgSearching.value = false
    return
  }
  orgSearching.value = true
  orgSearchTimer = setTimeout(async () => {
    try {
      const { data } = await orgsApi.list({ keyword: q, page: 1, page_size: 6 })
      // 防抖窗口内关键字已变则丢弃本次结果
      if (q === searchKw.value.trim()) orgResults.value = data.items || []
    } catch {
      orgResults.value = []
    } finally {
      if (q === searchKw.value.trim()) orgSearching.value = false
    }
  }, 250)
})

function openSearch() {
  searchOpen.value = true
  searchKw.value = ''
  searchActiveIdx.value = 0
  orgResults.value = []
  orgSearching.value = false
  nextTick(() => searchInputRef.value?.focus())
}

function jumpTo(key: string) {
  searchOpen.value = false
  router.push({ name: key }).catch(() => undefined)
}

function jumpToOrg(o: Organization) {
  searchOpen.value = false
  router.push({ name: 'orgs', query: { keyword: o.name } }).catch(() => undefined)
}

function onSearchEnter() {
  const item = searchResults.value[searchActiveIdx.value]
  if (item) jumpTo(item.key)
}

function onGlobalKey(e: KeyboardEvent) {
  if (e.key === 'Escape') closeMobileNav(true)
  if (e.key === 'Tab' && mobileOpen.value) {
    const nav = document.getElementById('admin-navigation')
    const focusable = Array.from(nav?.querySelectorAll<HTMLElement>('a, button, [role="menuitem"], [tabindex]:not([tabindex="-1"])') || [])
      .filter((item) => !item.hasAttribute('disabled'))
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (first && last && e.shiftKey && document.activeElement === first) {
      e.preventDefault()
      last.focus()
    } else if (first && last && !e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    }
  }
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    openSearch()
  }
}

onMounted(() => {
  document.documentElement.dataset.tone = ui.tone
  mobileMedia = window.matchMedia('(max-width: 980px)')
  syncMobile()
  mobileMedia.addEventListener('change', syncMobile)
  window.addEventListener('keydown', onGlobalKey)
  review.startPolling()
  // 若首屏(App)品牌解析失败(loaded 未置位),进入主框架时再拉一次;成功则幂等跳过。
  branding.loadPublic()
})
onUnmounted(() => {
  mobileMedia?.removeEventListener('change', syncMobile)
  window.removeEventListener('keydown', onGlobalKey)
  review.stopPolling()
  document.body.classList.remove('nav-drawer-open')
  delete document.documentElement.dataset.tone
})

watch(mobileOpen, (open) => document.body.classList.toggle('nav-drawer-open', open))

window.addEventListener('geo:unauthorized', () => {
  router.replace({ name: 'login' })
})
</script>

<style scoped>
.admin-layout {
  min-height: 100vh;
  background: var(--g-bg-page-gradient);
}
.admin-layout :deep(.ant-layout) { background: transparent; }

/* ─── 侧栏 ───────────────────────────────────────── */
.admin-sider {
  background: var(--g-sider-bg) !important;
  border-right: 1px solid var(--g-sider-border);
  /* sticky 让侧栏始终贴左跟随视口,而不是随页面整体滚动;
     这样无论右侧 content 多长,侧栏菜单都在视口里 */
  position: sticky !important;
  top: 0;
  align-self: flex-start;
  height: 100vh;
  /* 内部滚动:菜单总高 > 视口时,菜单单独 overflow,而不是整侧栏被截断 */
  overflow-y: auto;
  overflow-x: hidden;
  /* 隐式滚动条样式 - hover 才显示,避免常态喧宾夺主 */
  scrollbar-width: thin;
  scrollbar-color: transparent transparent;
  transition: scrollbar-color 0.2s ease;
}
.admin-sider:hover {
  scrollbar-color: #cbd5e1 transparent;
}
.admin-sider::-webkit-scrollbar {
  width: 6px;
}
.admin-sider::-webkit-scrollbar-track {
  background: transparent;
}
.admin-sider::-webkit-scrollbar-thumb {
  background: transparent;
  border-radius: 3px;
  transition: background 0.2s;
}
.admin-sider:hover::-webkit-scrollbar-thumb {
  background: #cbd5e1;
}
.admin-sider::-webkit-scrollbar-thumb:hover {
  background: #94a3b8;
}

.logo {
  height: 72px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 16px;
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
  flex-shrink: 0;
  overflow: hidden;
}
.logo-mark img {
  width: 28px;
  height: 28px;
  object-fit: contain;
}
.logo-letter {
  font-size: 18px;
  font-weight: var(--g-fw-bold);
  color: var(--g-primary);
}
.logo-text__main {
  font-size: 15px;
  font-weight: var(--g-fw-bold);
  color: var(--g-sider-text-active);
  line-height: 1.2;
}
.logo-text__sub {
  font-size: 11px;
  color: var(--g-sider-text-dim);
  margin-top: 2px;
}
.logo.collapsed { justify-content: center; }
.logo.collapsed .logo-text { display: none; }

/* 菜单分组 */
.menu-section {
  padding-top: var(--g-space-3);
}
.menu-section__label {
  font-size: 10px;
  letter-spacing: 0.08em;
  color: var(--g-sider-text-dim);
  text-transform: uppercase;
  font-weight: var(--g-fw-bold);
  padding: 6px 24px 4px;
}

.admin-sider :deep(.ant-menu) {
  background: transparent !important;
  border: none !important;
}
.admin-sider :deep(.ant-menu-item) {
  border-radius: var(--g-radius-md) !important;
  margin: 2px 12px !important;
  width: calc(100% - 24px) !important;
  color: var(--g-sider-text) !important;
  font-weight: var(--g-fw-medium);
  height: 38px;
  line-height: 38px;
  position: relative;
}

/* 审核菜单待办角标 */
.menu-badge {
  position: absolute;
  right: 12px;
  top: 50%;
  transform: translateY(-50%);
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--g-danger);
  color: #fff;
  font-size: 11px;
  line-height: 18px;
  text-align: center;
  font-weight: var(--g-fw-semibold);
  font-variant-numeric: tabular-nums;
  pointer-events: none;
}
.admin-sider :deep(.ant-menu-item:hover) {
  background: var(--g-sider-bg-hover) !important;
  color: var(--g-sider-text-active) !important;
}
.admin-sider :deep(.ant-menu-item-selected) {
  background: var(--g-sider-bg-active) !important;
  color: var(--g-sider-text-active) !important;
  font-weight: var(--g-fw-semibold);
  position: relative;
}
.admin-sider :deep(.ant-menu-item-selected::before) {
  content: '';
  position: absolute;
  left: 0;
  top: 8px;
  bottom: 8px;
  width: 3px;
  background: var(--g-primary);
  border-radius: 0 3px 3px 0;
}
.admin-sider :deep(.ant-menu-item-selected:hover) {
  background: var(--g-sider-bg-active) !important;
}
.admin-sider :deep(.ant-menu-item .anticon) {
  color: var(--g-sider-text-dim);
}
.admin-sider :deep(.ant-menu-item-selected .anticon) {
  color: var(--g-sider-text-active) !important;
}

/* ─── 顶部 bar ───────────────────────────────────── */
.admin-header {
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
  font-size: 16px;
  color: var(--g-text-3);
  min-width: 40px;
  height: 40px;
}
.trigger:hover { color: var(--g-primary); }

/* 面包屑:分组名 / 当前页 两级 */
.header-crumb {
  font-size: var(--g-fs-md);
  line-height: 1.2;
}
.crumb-group {
  color: var(--g-text-3);
  cursor: pointer;
  transition: color var(--g-trans-fast);
}
.crumb-group:hover {
  color: var(--g-primary);
}
.crumb-current {
  color: var(--g-text-1);
  font-weight: var(--g-fw-semibold);
}
.header-crumb :deep(.ant-breadcrumb-separator) {
  color: var(--g-text-4);
}

.search-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--g-text-3) !important;
  padding: 0 12px !important;
  min-width: 40px !important;
  height: 40px !important;
  border: 1px solid var(--g-border-light) !important;
  border-radius: var(--g-radius-md) !important;
  background: var(--g-bg-subtle) !important;
}
.search-btn:hover {
  border-color: var(--g-primary-border) !important;
  color: var(--g-primary-active) !important;
}
.search-text { font-size: var(--g-fs-sm); }
.search-kbd {
  font-size: 10px;
  background: #fff;
  border: 1px solid var(--g-border);
  border-radius: 4px;
  padding: 1px 6px;
  color: var(--g-text-3);
  font-family: var(--g-font-mono);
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
.user-trigger:hover {
  background: var(--g-primary-bg-2);
}
.user-avatar {
  background: var(--g-primary) !important;
}
.user-name {
  font-size: var(--g-fs-sm);
  color: var(--g-text-2);
  font-weight: var(--g-fw-medium);
}

.admin-content {
  width: min(1600px, calc(100% - 64px));
  margin: var(--g-space-8) auto;
  padding: 0;
  background: transparent;
  min-height: calc(100vh - 72px - var(--g-space-8) * 2);
}
.admin-footer {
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
:global(body.compact) .admin-header { height: 62px; line-height: 62px; }
:global(body.compact) .admin-content { min-height: calc(100vh - 62px - var(--g-space-8) * 2); }

@media (max-width: 1180px) {
  .tone-text,
  .density-text,
  .search-text,
  .search-kbd,
  .user-name { display: none; }
  .admin-content { width: min(100% - 40px, 1600px); }
}

@media (max-width: 700px) {
  .admin-header { padding: 0 14px; }
  .crumb-group { display: none; }
  .header-right { gap: 4px; }
  .admin-content { width: calc(100% - 24px); margin: 16px auto; }
}

@media (max-width: 980px) {
  .admin-sider {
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
  .admin-sider.mobile-open { transform: translateX(0); visibility: visible; pointer-events: auto; }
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

/* ─── 搜索 modal ─── */
.search-results {
  margin-top: 16px;
  max-height: 360px;
  overflow-y: auto;
}
.search-result-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 10px 12px;
  border-radius: var(--g-radius-md);
  cursor: pointer;
  transition: all var(--g-trans-fast);
}
.search-result-item.active,
.search-result-item:hover {
  background: var(--g-primary-bg-2);
  color: var(--g-primary-active);
}
.search-result-item__title {
  font-weight: var(--g-fw-medium);
  color: var(--g-text-1);
}
.search-result-item__path {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  font-family: var(--g-font-mono);
}
.search-group-label {
  font-size: 10px;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  font-weight: var(--g-fw-bold);
  color: var(--g-text-4);
  padding: 10px 12px 4px;
}
.search-hint {
  text-align: center;
  padding: 12px;
  color: var(--g-text-4);
  font-size: var(--g-fs-sm);
}
.search-empty {
  text-align: center;
  padding: 32px;
  color: var(--g-text-4);
}
</style>
