<template>
  <div class="login-page" :style="pageBgStyle">
    <div class="login-bg-overlay" :style="{ opacity: bgOpacity }"></div>
    <div class="login-card">
      <div class="login-left" :style="leftBannerStyle">
        <div class="row" style="gap: 10px">
          <img
            v-if="session.brand.login_logo_url || session.brand.brand_logo_url"
            :src="session.brand.login_logo_url || session.brand.brand_logo_url"
            alt="品牌 Logo"
            class="brand-logo-img"
          />
          <div class="brand-badge">{{ session.brand.brand_name }} · {{ portalMeta.badge }}</div>
        </div>
        <h1>{{ portalMeta.title }}</h1>
        <p class="lead">{{ portalMeta.desc }}</p>

        <div class="domain-switch">
          <label>四端独立入口快速切换</label>
          <div class="row" style="flex-wrap: wrap; gap: 6px">
            <router-link to="/login/merchant" class="btn btn-sm" :class="portalMode === 'merchant' ? 'btn-primary' : ''">商家端（用户端）</router-link>
            <router-link to="/login/admin" class="btn btn-sm" :class="portalMode === 'admin' ? 'btn-primary' : ''">总后台</router-link>
            <router-link to="/login/agent" class="btn btn-sm" :class="portalMode === 'agent' ? 'btn-primary' : ''">普通代理</router-link>
            <router-link to="/login/oem" class="btn btn-sm" :class="portalMode === 'oem' ? 'btn-primary' : ''">贴牌代理</router-link>
          </div>
          <div class="icp-line">当前解析域名：{{ session.brand.domain }} · 备案：{{ session.brand.icp_no || '演示环境未配置备案' }}</div>
        </div>
      </div>

      <div class="login-right">
        <h2>{{ portalMeta.badge }}登录</h2>
        <div v-if="errorMsg" class="alert alert-red">{{ errorMsg }}</div>

        <form class="stack" @submit.prevent="onSubmit">
          <div class="form-field">
            <label>登录账号</label>
            <input v-model="username" class="input mono" placeholder="如：shop / admin / agent / oem" required />
          </div>
          <div class="form-field">
            <label>密码（演示统一密码：123456）</label>
            <input v-model="password" type="password" class="input mono" placeholder="123456" required />
          </div>
          <button class="btn btn-primary" style="width: 100%; padding: 10px" :disabled="submitting">
            {{ submitting ? '登录中...' : `登录进入${portalMeta.badge}` }}
          </button>
        </form>

        <div v-if="session.brand.demo_mode" class="demo-box">
          <div class="demo-title">开发环境 · 一键直达各端工作台（统一极简密码 123456）</div>
          <div class="demo-grid">
            <button type="button" class="demo-btn" @click="quickLogin('shop', '123456')">
              <strong>商家端 · 拾光咖啡（已接高德）</strong><span>账号: shop / 123456</span>
            </button>
            <button type="button" class="demo-btn" @click="quickLogin('shop2', '123456')">
              <strong>商家端 · 静界门窗</strong><span>账号: shop2 / 123456</span>
            </button>
            <button type="button" class="demo-btn" @click="quickLogin('admin', '123456')">
              <strong>总后台管理</strong><span>账号: admin / 123456</span>
            </button>
            <button type="button" class="demo-btn" @click="quickLogin('agent', '123456')">
              <strong>普通代理端</strong><span>账号: agent / 123456</span>
            </button>
            <button type="button" class="demo-btn" @click="quickLogin('oem', '123456')">
              <strong>贴牌代理端（OEM）</strong><span>账号: oem / 123456</span>
            </button>
            <button type="button" class="demo-btn" @click="router.push('/c/group-buy/1')">
              <strong>顾客端小程序店铺预览</strong><span>免登录直达 /c/group-buy/1</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { getBrandHost } from '@/api/client'
import { loadBrandConfig, login, pushToast, session } from '@/store/session'

const route = useRoute()
const router = useRouter()
const username = ref('')
const password = ref('')
const submitting = ref(false)
const errorMsg = ref('')
const activeHost = ref(getBrandHost())

const portalMode = computed(() => String(route.meta.portalMode || 'merchant'))

const PORTAL_META: Record<string, { badge: string; title: string; desc: string; defaultUser: string; host: string }> = {
  admin: {
    badge: '总后台',
    title: '平台总后台管理中心',
    desc: '管理全部代理、终端商家、应用授权与平台底价，以及视频生成保密内置提示词模板库。',
    defaultUser: 'admin',
    host: 'localhost',
  },
  agent: {
    badge: '普通代理端',
    title: '渠道代理经营工作台',
    desc: '开户授权终端商家、配置客户空间与算力定价差价、实时查看双方账户流水。',
    defaultUser: 'agent',
    host: 'localhost',
  },
  oem: {
    badge: '贴牌代理端',
    title: '贴牌品牌专属增长云',
    desc: '独立域名与品牌登录页定制、自有百炼接口与 GEO 桥接配置、下级终端经营管理。',
    defaultUser: 'oem',
    host: 'brand.demo.local',
  },
  merchant: {
    badge: '商家端（用户端）',
    title: '视频号团购与全链路获客工作台',
    desc: '一站式覆盖小程序店铺可视化装修与打包、视频剪辑/模板生成、AI 电商详情页、高德地图找商电话与朋友圈广告投流。',
    defaultUser: 'shop',
    host: 'localhost',
  },
}

const portalMeta = computed(() => PORTAL_META[portalMode.value] || PORTAL_META.merchant)

const bgOpacity = computed(() => {
  const n = Number(session.brand.bg_opacity)
  return Number.isFinite(n) ? Math.min(1, Math.max(0, n)) : 0.15
})

const pageBgStyle = computed(() => {
  if (!session.brand.login_bg_url) return {}
  return {
    backgroundImage: `url(${session.brand.login_bg_url})`,
    backgroundSize: 'cover',
    backgroundPosition: 'center',
  }
})

const leftBannerStyle = computed(() => {
  const image = session.brand.login_image_url || session.brand.login_banner_url || '/showcase/brand/login_hero.jpg'
  return {
    backgroundImage: `linear-gradient(155deg, rgba(24,24,27,0.78), rgba(127,29,29,0.72)), url(${image})`,
    backgroundSize: 'cover',
    backgroundPosition: 'center',
  }
})

async function syncPortalDefaults() {
  const meta = portalMeta.value
  activeHost.value = meta.host
  await loadBrandConfig(meta.host)
  if (session.brand.demo_mode) {
    username.value = meta.defaultUser
    password.value = '123456'
  }
}

watch(portalMode, () => {
  syncPortalDefaults()
})

onMounted(() => {
  syncPortalDefaults()
})

async function quickLogin(u: string, p: string) {
  username.value = u
  password.value = p
  errorMsg.value = ''
  await onSubmit()
}

async function onSubmit() {
  if (submitting.value) return
  submitting.value = true
  errorMsg.value = ''
  try {
    const user = await login(username.value.trim(), password.value)
    pushToast(`欢迎回来，${user.display_name || user.username}`, 'success')
    if (user.role === 'admin') router.push('/admin/overview')
    else if (user.role === 'agent') router.push('/agent/overview')
    else router.push('/merchant/group-buy')
  } catch (err: any) {
    errorMsg.value = err?.message || '登录失败，请检查账号密码或后端服务是否已启动'
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.login-page {
  position: relative;
  width: 100%;
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  overflow-x: hidden;
  background: radial-gradient(circle at 20% 20%, rgba(220, 38, 38, 0.08), transparent 45%), var(--bg-page);
}
.login-bg-overlay {
  position: absolute;
  inset: 0;
  background: #0f172a;
  pointer-events: none;
}
.login-card {
  position: relative;
  z-index: 1;
  width: 100%;
  max-width: 960px;
  display: grid;
  grid-template-columns: 1.05fr 1fr;
  background: var(--bg-card);
  border: 1px solid var(--border-color);
  border-radius: 16px;
  overflow: hidden;
  box-shadow: var(--shadow-md);
}
@media (max-width: 820px) {
  .login-card { grid-template-columns: 1fr; }
}
.login-left {
  background: linear-gradient(155deg, #18181b 0%, #27272a 65%, #7f1d1d 100%);
  color: #f9fafb;
  padding: 36px 32px;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 20px;
}
.brand-logo-img {
  height: 32px;
  max-width: 120px;
  object-fit: contain;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.9);
  padding: 2px 6px;
}
.brand-badge {
  display: inline-block;
  align-self: flex-start;
  padding: 5px 12px;
  border-radius: 999px;
  background: rgba(220, 38, 38, 0.28);
  border: 1px solid rgba(254, 202, 202, 0.35);
  font-weight: 700;
  font-size: 13px;
}
.login-left h1 {
  margin: 0;
  font-size: 26px;
  line-height: 1.3;
}
.lead {
  color: rgba(243, 244, 246, 0.8);
  font-size: 13px;
  margin: 0;
}
.domain-switch {
  background: rgba(255, 255, 255, 0.07);
  border: 1px solid rgba(255, 255, 255, 0.14);
  border-radius: 10px;
  padding: 12px 14px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.domain-switch label {
  font-size: 12px;
  color: rgba(243, 244, 246, 0.85);
  font-weight: 600;
}
.icp-line {
  font-size: 11px;
  color: rgba(243, 244, 246, 0.65);
}
.login-right {
  padding: 34px 32px;
}
.login-right h2 {
  margin: 0 0 18px;
  font-size: 20px;
}
.demo-box {
  margin-top: 22px;
  padding-top: 16px;
  border-top: 1px solid var(--border-color);
}
.demo-title {
  font-size: 12px;
  color: var(--text-muted);
  margin-bottom: 10px;
  font-weight: 600;
}
.demo-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
.demo-btn {
  text-align: left;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--border-color);
  background: var(--bg-subtle);
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.demo-btn:hover {
  border-color: var(--brand-red);
  background: var(--brand-red-soft);
}
.demo-btn strong {
  font-size: 12px;
  color: var(--text-primary);
}
.demo-btn span {
  font-size: 11px;
  color: var(--text-muted);
  font-family: ui-monospace, monospace;
}
</style>
