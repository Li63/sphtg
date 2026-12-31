<template>
  <div class="shell" :class="{ collapsed: session.sidebarCollapsed }">
    <aside class="sidebar">
      <div class="brand-box">
        <div class="brand-mark">{{ brandInitial }}</div>
        <div v-if="!session.sidebarCollapsed" class="brand-meta">
          <div class="brand-name">{{ session.brand.brand_name }}</div>
          <div class="brand-role">{{ roleBadge }}</div>
        </div>
      </div>

      <nav class="nav-scroll">
        <div v-for="grp in navGroups" :key="grp.label" class="nav-group">
          <div v-if="!session.sidebarCollapsed" class="nav-group-label">{{ grp.label }}</div>
          <router-link
            v-for="item in grp.items"
            :key="item.path"
            :to="item.path"
            class="nav-item"
            active-class="active"
            :title="item.title"
          >
            <component :is="item.icon" :size="16" />
            <span v-if="!session.sidebarCollapsed" class="nav-text">{{ item.title }}</span>
            <span v-if="!session.sidebarCollapsed && item.tag" class="nav-tag">{{ item.tag }}</span>
          </router-link>
        </div>
      </nav>

      <div class="sidebar-footer">
        <button class="btn btn-sm" style="width: 100%" @click="session.sidebarCollapsed = !session.sidebarCollapsed">
          <PanelLeftClose v-if="!session.sidebarCollapsed" :size="14" />
          <PanelLeftOpen v-else :size="14" />
          <span v-if="!session.sidebarCollapsed">收起菜单</span>
        </button>
      </div>
    </aside>

    <div class="main-col">
      <div v-if="session.user?.impersonated_by" class="impersonate-bar">
        <span>
          ⚠️ 当前处于【一键代查模式】（发起人：{{ session.user.impersonated_by }} · 当前视角：{{ session.user.display_name }}）。代查期间请勿提交未授权的收费或外发操作。
        </span>
        <button class="btn btn-sm" @click="handleExitImpersonate">退出代查</button>
      </div>

      <header class="topbar">
        <div class="row">
          <span class="crumb-root">{{ roleBadge }}</span>
          <span class="crumb-sep">/</span>
          <span class="crumb-cur">{{ currentTitle }}</span>
        </div>

        <div class="spacer"></div>

        <div v-if="session.user?.role === 'merchant' && session.merchantSummary" class="resource-pills">
          <div class="pill">
            <Coins :size="14" class="pill-red" />
            <span>算力</span>
            <strong class="mono">{{ session.merchantSummary.credit_balance ?? session.merchantSummary.merchant?.credit_balance ?? '0.00' }}</strong>
          </div>
          <div class="pill">
            <Calendar :size="14" />
            <span>到期</span>
            <strong>{{ formatDate(session.merchantSummary.expires_at ?? session.merchantSummary.merchant?.expires_at) }}</strong>
          </div>
          <div class="pill">
            <HardDrive :size="14" />
            <span>剩余空间</span>
            <strong>{{ formatRemainingSpace(session.merchantSummary) }}</strong>
          </div>
          <button class="btn btn-sm" @click="refreshMerchantSummary" title="刷新工作台资源数据">
            <RefreshCw :size="13" />
          </button>
        </div>

        <div class="row">
          <button class="btn btn-sm" @click="applyDark(!session.dark)" title="切换深色模式">
            <Sun v-if="session.dark" :size="14" />
            <Moon v-else :size="14" />
          </button>
          <button class="btn btn-sm" @click="toggleFullscreen" title="全屏切换">
            <Maximize2 :size="14" />
          </button>
          <div class="user-chip">
            <User :size="14" />
            <span>{{ session.user?.display_name || session.user?.username }}</span>
          </div>
          <button class="btn btn-sm" @click="handleLogout">
            <LogOut :size="13" />
            退出
          </button>
        </div>
      </header>

      <div class="open-tabs" v-if="session.tabs.length">
        <div
          v-for="tab in session.tabs"
          :key="tab.path"
          class="open-tab"
          :class="{ active: route.path === tab.path }"
          @click="router.push(tab.path)"
        >
          <span>{{ tab.title }}</span>
          <X v-if="session.tabs.length > 1" :size="12" class="tab-close" @click.stop="handleCloseTab(tab.path)" />
        </div>
      </div>

      <main class="content-area">
        <router-view />
      </main>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  LayoutDashboard, Users, Building2, AppWindow, Coins, FileSpreadsheet,
  Palette, Film, Radio, FolderOpen, ListChecks, Wallet, HelpCircle,
  PanelLeftClose, PanelLeftOpen, Calendar, HardDrive, RefreshCw,
  Sun, Moon, Maximize2, User, LogOut, X, Globe, ShoppingBag, QrCode,
  Wifi, UserCheck, Flame, Store, Clapperboard, Image, Contact,
  MapPin, Megaphone, Settings, Map, Layers
} from 'lucide-vue-next'
import {
  session, applyDark, refreshMerchantSummary, logout, exitImpersonate, registerTab, closeTab
} from '@/store/session'

const route = useRoute()
const router = useRouter()

const brandInitial = computed(() => (session.brand.brand_name || '来').slice(0, 1))

const roleBadge = computed(() => {
  const u = session.user
  if (!u) return '未登录'
  if (u.role === 'admin') return '总后台'
  if (u.role === 'agent') return u.agent_type === 'oem' ? '贴牌代理' : '普通代理'
  return '商家端'
})

const authorizedCodes = computed<string[]>(() => {
  const ms = session.merchantSummary
  const list = ms?.authorized_app_codes || ms?.merchant?.authorized_app_codes || []
  return Array.isArray(list) ? list : []
})

const navGroups = computed(() => {
  const u = session.user
  if (!u) return []
  if (u.role === 'admin') {
    return [
      {
        label: '平台经营',
        items: [
          { path: '/admin/overview', title: '经营概览与流水', icon: LayoutDashboard },
          { path: '/admin/agents', title: '代理管理', icon: Building2 },
          { path: '/admin/merchants', title: '终端客户', icon: Users },
        ],
      },
      {
        label: '应用与底价',
        items: [
          { path: '/admin/apps-pricing', title: '应用中心与定价', icon: AppWindow },
          { path: '/admin/templates', title: '创作模板库', icon: Layers },
          { path: '/admin/system-settings', title: '平台系统设置', icon: Settings },
        ],
      },
    ]
  }
  if (u.role === 'agent') {
    const groups: any[] = [
      {
        label: '客户与算力',
        items: [
          { path: '/agent/overview', title: '代理工作台', icon: LayoutDashboard },
          { path: '/agent/merchants', title: '客户经营与开户', icon: Users },
          { path: '/agent/pricing', title: '项目定价与差价', icon: Coins },
          { path: '/agent/ledgers', title: '双方账户流水', icon: FileSpreadsheet },
        ],
      },
    ]
    if (u.agent_type === 'oem') {
      groups.push({
        label: '贴牌专属',
        items: [
          { path: '/agent/oem', title: '品牌与接口配置', icon: Palette, tag: 'OEM' },
        ],
      })
    }
    return groups
  }

  // Merchant portal: strictly honor authorized_app_codes (empty means zero authorized apps)
  const codes = authorizedCodes.value
  const has = (c: string) => codes.includes(c)

  const coreChainApps = [
    has('group_buy') && { path: '/merchant/group-buy', title: '视频号团购', icon: ShoppingBag, tag: '主链路' },
    has('group_buy') && { path: '/merchant/shop-design', title: '店铺设计(小程序)', icon: Palette, tag: '装修' },
    (has('ecom_detail') || has('group_buy') || has('matrix')) && { path: '/merchant/image-gen', title: '图片生成', icon: Image, tag: '产品/宣传' },
    (has('matrix') || has('group_buy') || has('shop_review') || has('short_drama')) && { path: '/merchant/video-gen', title: '视频生成', icon: Clapperboard, tag: '探店/短剧' },
    has('matrix') && { path: '/merchant/matrix', title: '视频矩阵', icon: Film, tag: '账号/剪辑/发' },
    has('map_leads') && { path: '/merchant/map-leads', title: '地图获客(高德)', icon: MapPin, tag: '找电话' },
    has('moments_ad') && { path: '/merchant/moments-ad', title: '朋友圈广告', icon: Megaphone, tag: '投流' },
  ].filter(Boolean)

  const moreApps = [
    has('live') && { path: '/merchant/live', title: '实景无人直播', icon: Radio },
    has('store_qr') && { path: '/merchant/store-qr', title: '视频号爆店码', icon: QrCode },
    has('nfc') && { path: '/merchant/nfc', title: 'NFC 碰一碰', icon: Wifi },
    has('digital_human') && { path: '/merchant/digital-human', title: 'AI 数字人克隆', icon: UserCheck },
    has('viral_clone') && { path: '/merchant/viral-clone', title: '一键追爆', icon: Flame },
    has('shop_review') && { path: '/merchant/shop-review', title: 'AI 探店视频', icon: Store },
    has('short_drama') && { path: '/merchant/short-drama', title: 'AI 短剧带货', icon: Clapperboard },
    has('crm') && { path: '/merchant/crm', title: 'CRM 客户线索', icon: Contact },
  ].filter(Boolean)

  const geoApps = [
    has('geo') && { path: '/merchant/geo', title: 'GEO 优化系统', icon: Globe, tag: '引擎' },
    has('geo_city') && { path: '/merchant/geo-city', title: 'GEO 城市分站', icon: Map, tag: '站群' },
  ].filter(Boolean)

  const groups: any[] = [
    {
      label: '工作台',
      items: [
        { path: '/merchant/workspace', title: '商家工作台', icon: LayoutDashboard },
      ],
    },
  ]
  if (coreChainApps.length) groups.push({ label: '视频号团购与6大核心', items: coreChainApps })
  if (moreApps.length) groups.push({ label: '更多增长应用', items: moreApps })
  if (geoApps.length) groups.push({ label: 'GEO 与城市站群', items: geoApps })

  groups.push({
    label: '公共中心',
    items: [
      { path: '/merchant/assets', title: '素材中心', icon: FolderOpen },
      { path: '/merchant/tasks', title: '任务中心', icon: ListChecks },
      { path: '/merchant/finance', title: '财务中心', icon: Wallet },
      { path: '/merchant/settings', title: '商家配置', icon: Settings },
      { path: '/merchant/help', title: '帮助中心', icon: HelpCircle },
    ],
  })
  return groups
})

const currentTitle = computed(() => String(route.meta?.title || '工作台'))

watch(
  () => route.path,
  (p) => {
    registerTab(p, String(route.meta?.title || p))
  },
  { immediate: true },
)

function formatDate(v?: string) {
  if (!v) return '长期有效'
  return String(v).slice(0, 10)
}

function formatRemainingSpace(summary: any) {
  const limitMb = summary.storage_limit_mb ?? summary.merchant?.storage_limit_mb ?? 0
  const usedBytes = summary.storage_used_bytes ?? summary.merchant?.storage_used_bytes ?? 0
  const reservedBytes = summary.storage_reserved_bytes ?? summary.merchant?.storage_reserved_bytes ?? 0
  const remainMb = Math.max(0, limitMb - (usedBytes + reservedBytes) / (1024 * 1024))
  return remainMb >= 1024 ? `${(remainMb / 1024).toFixed(2)} GB` : `${remainMb.toFixed(1)} MB`
}

function toggleFullscreen() {
  if (!document.fullscreenElement) document.documentElement.requestFullscreen?.()
  else document.exitFullscreen?.()
}

function handleCloseTab(path: string) {
  closeTab(path)
  if (route.path === path && session.tabs.length) {
    router.push(session.tabs[session.tabs.length - 1].path)
  }
}

async function handleExitImpersonate() {
  await exitImpersonate()
  if (session.user?.role === 'admin') router.push('/admin/overview')
  else if (session.user?.role === 'agent') router.push('/agent/overview')
  else router.push('/login')
}

function handleLogout() {
  logout()
  router.push('/login')
}
</script>

<style scoped>
.shell {
  display: flex;
  min-height: 100vh;
}
.sidebar {
  width: 232px;
  flex-shrink: 0;
  background: var(--bg-card);
  border-right: 1px solid var(--border-color);
  display: flex;
  flex-direction: column;
  transition: width 0.18s ease;
}
.shell.collapsed .sidebar {
  width: 68px;
}
.brand-box {
  height: 58px;
  padding: 0 14px;
  display: flex;
  align-items: center;
  gap: 10px;
  border-bottom: 1px solid var(--border-color);
}
.brand-mark {
  width: 34px;
  height: 34px;
  border-radius: 9px;
  background: var(--brand-red);
  color: #fff;
  font-weight: 800;
  font-size: 16px;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.brand-name {
  font-weight: 700;
  font-size: 14px;
  line-height: 1.2;
}
.brand-role {
  font-size: 11px;
  color: var(--brand-red);
  margin-top: 2px;
  font-weight: 600;
}
.nav-scroll {
  flex: 1;
  overflow-y: auto;
  padding: 10px 8px;
}
.nav-group {
  margin-bottom: 14px;
}
.nav-group-label {
  font-size: 11px;
  font-weight: 600;
  color: var(--text-muted);
  padding: 4px 10px 6px;
}
.nav-item {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 9px 10px;
  border-radius: 8px;
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 500;
  margin-bottom: 2px;
  transition: all 0.14s ease;
}
.nav-item:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}
.nav-item.active {
  background: var(--brand-red-soft);
  color: var(--brand-red);
  font-weight: 600;
}
.nav-text { flex: 1; }
.nav-tag {
  font-size: 10px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--brand-red-soft);
  color: var(--brand-red);
}
.sidebar-footer {
  padding: 10px;
  border-top: 1px solid var(--border-color);
}
.main-col {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.impersonate-bar {
  background: #fef3c7;
  color: #92400e;
  border-bottom: 1px solid #f59e0b;
  padding: 8px 18px;
  font-size: 12px;
  font-weight: 600;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.topbar {
  height: 58px;
  background: var(--bg-card);
  border-bottom: 1px solid var(--border-color);
  padding: 0 18px;
  display: flex;
  align-items: center;
  gap: 12px;
}
.crumb-root { font-size: 12px; color: var(--text-muted); }
.crumb-sep { color: var(--border-strong); }
.crumb-cur { font-weight: 600; font-size: 14px; }
.resource-pills {
  display: flex;
  align-items: center;
  gap: 8px;
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: 999px;
  background: var(--bg-subtle);
  border: 1px solid var(--border-color);
  font-size: 12px;
  color: var(--text-secondary);
}
.pill strong { color: var(--text-primary); }
.pill-red { color: var(--brand-red); }
.user-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: 6px;
  background: var(--bg-subtle);
  font-size: 12px;
  font-weight: 600;
}
.open-tabs {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 18px 0;
  background: var(--bg-card);
  border-bottom: 1px solid var(--border-color);
  overflow-x: auto;
}
.open-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  font-size: 12px;
  border-radius: 7px 7px 0 0;
  border: 1px solid transparent;
  border-bottom: none;
  color: var(--text-secondary);
  cursor: pointer;
  white-space: nowrap;
}
.open-tab.active {
  background: var(--bg-page);
  border-color: var(--border-color);
  color: var(--brand-red);
  font-weight: 600;
}
.tab-close { opacity: 0.6; }
.tab-close:hover { opacity: 1; }
.content-area {
  flex: 1;
  padding: 18px 20px 32px;
  max-width: 1480px;
  width: 100%;
  margin: 0 auto;
}
</style>
