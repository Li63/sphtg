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
          <div class="brand-badge">{{ session.brand.brand_name }}</div>
        </div>
        <h1>{{ session.brand.login_title || '企业营销增长伴侣' }}</h1>
        <p class="lead">
          四端协同增长平台（总后台 / 贴牌代理 / 普通代理 / 商家端），一期覆盖短视频矩阵混剪轮排与实景无人直播实时语音互动。
        </p>

        <div class="domain-switch">
          <label>品牌独立域名预览（贴牌动态解析）</label>
          <div class="row">
            <button
              class="btn btn-sm"
              :class="activeHost === 'localhost' ? 'btn-primary' : ''"
              @click="switchHost('localhost')"
            >
              官方默认（localhost）
            </button>
            <button
              class="btn btn-sm"
              :class="activeHost === 'brand.demo.local' ? 'btn-primary' : ''"
              @click="switchHost('brand.demo.local')"
            >
              贴牌演示（brand.demo.local）
            </button>
          </div>
          <div class="icp-line">当前解析域名：{{ session.brand.domain }} · 备案：{{ session.brand.icp_no || '演示环境未配置备案' }}</div>
        </div>
      </div>

      <div class="login-right">
        <h2>账号登录</h2>
        <div v-if="errorMsg" class="alert alert-red">{{ errorMsg }}</div>

        <form class="stack" @submit.prevent="onSubmit">
          <div class="form-field">
            <label>登录账号</label>
            <input v-model="username" class="input" placeholder="输入管理员、代理或商家账号" required />
          </div>
          <div class="form-field">
            <label>密码</label>
            <input v-model="password" type="password" class="input" placeholder="输入密码" required />
          </div>
          <button class="btn btn-primary" style="width: 100%; padding: 10px" :disabled="submitting">
            {{ submitting ? '登录中...' : '登录进入工作台' }}
          </button>
        </form>

        <div v-if="session.brand.demo_mode" class="demo-box">
          <div class="demo-title">开发环境 · 一键填入演示账号（生产环境自动隐藏）</div>
          <div class="demo-grid">
            <button type="button" class="demo-btn" @click="fill('admin', 'Admin@123456')">
              <strong>总后台</strong><span>admin</span>
            </button>
            <button type="button" class="demo-btn" @click="fill('agent_normal', 'Agent@123456')">
              <strong>普通代理</strong><span>agent_normal</span>
            </button>
            <button type="button" class="demo-btn" @click="fill('agent_oem', 'Agent@123456')">
              <strong>贴牌代理</strong><span>agent_oem</span>
            </button>
            <button type="button" class="demo-btn" @click="fill('coffee_direct', 'Merchant@123456')">
              <strong>直属商家 · 拾光咖啡</strong><span>coffee_direct</span>
            </button>
            <button type="button" class="demo-btn" @click="fill('window_oem', 'Merchant@123456')">
              <strong>代理商家 · 静界门窗</strong><span>window_oem</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { getBrandHost } from '@/api/client'
import { loadBrandConfig, login, pushToast, session } from '@/store/session'

const router = useRouter()
const username = ref('')
const password = ref('')
const submitting = ref(false)
const errorMsg = ref('')
const activeHost = ref(getBrandHost())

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
  if (!session.brand.login_banner_url) return {}
  return {
    backgroundImage: `linear-gradient(155deg, rgba(24,24,27,0.78), rgba(127,29,29,0.72)), url(${session.brand.login_banner_url})`,
    backgroundSize: 'cover',
    backgroundPosition: 'center',
  }
})

onMounted(() => {
  loadBrandConfig(activeHost.value)
})

async function switchHost(host: string) {
  activeHost.value = host
  await loadBrandConfig(host)
  pushToast(`已切换品牌站点预览：${session.brand.brand_name}`, 'info')
}

function fill(u: string, p: string) {
  username.value = u
  password.value = p
  errorMsg.value = ''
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
    else router.push('/merchant/workspace')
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
