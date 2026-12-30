<template>
  <div class="login-page" :style="pageVars">
    <!-- 未登录页固定品牌工作台氛围，不提供登录后个性化色调选择。 -->
    <div class="login-hero">
      <div class="hero-inner">
        <div class="hero-kicker">PARTNER OPERATIONS</div>
        <div class="brand-row">
          <img v-if="logoUrl" :src="logoUrl" class="brand-logo" :alt="displayName" />
          <div v-else class="brand-letter">{{ brandInitial }}</div>
          <div class="brand-name">{{ displayName }}</div>
        </div>
        <h1 class="hero-title">让客户增长、交付与收益<br />在一处清晰发生。</h1>
        <div class="hero-sub">代理控制台 · 管理你的企业客户与收益</div>
        <ul class="hero-points">
          <li><check-circle-outlined class="point-icon" /> 统一管理你的企业客户与子账户</li>
          <li><check-circle-outlined class="point-icon" /> 灵活配置定价、算力与功能开关</li>
          <li><check-circle-outlined class="point-icon" /> 实时掌握分润收益与提现进度</li>
        </ul>
      </div>
      <div class="hero-grid" aria-hidden="true" />
    </div>

    <!-- 右侧登录表单区 -->
    <div class="login-form-side">
      <div class="login-card">
        <!-- 窄屏时品牌信息回到表单顶部 -->
        <div class="form-brand">
          <img v-if="logoUrl" :src="logoUrl" class="form-logo" :alt="displayName" />
          <div v-else class="form-letter">{{ brandInitial }}</div>
          <div class="form-brand-text">
            <div class="form-brand-name">{{ displayName }}</div>
            <div class="form-brand-sub">代理控制台 · 管理你的企业客户与收益</div>
          </div>
        </div>

        <div class="form-title">欢迎登录</div>
        <div class="form-tip">请使用代理管理员账号登录</div>

        <a-form layout="vertical" class="login-form" @submit.prevent="onSubmit">
          <a-form-item label="邮箱">
            <a-input
              v-model:value="email"
              placeholder="代理管理员邮箱"
              size="large"
              allow-clear
              @press-enter="onSubmit"
            >
              <template #prefix><mail-outlined class="input-icon" /></template>
            </a-input>
          </a-form-item>
          <a-form-item label="密码">
            <a-input-password
              v-model:value="password"
              placeholder="请输入密码"
              size="large"
              @press-enter="onSubmit"
            >
              <template #prefix><lock-outlined class="input-icon" /></template>
            </a-input-password>
          </a-form-item>
          <a-form-item class="remember-row">
            <a-checkbox v-model:checked="remember">记住邮箱</a-checkbox>
          </a-form-item>
          <a-button
            type="primary"
            block
            size="large"
            class="submit-btn"
            :loading="loading"
            @click="onSubmit"
          >
            登录
          </a-button>
        </a-form>

        <div class="form-footer">忘记密码?请联系平台管理员重置</div>
      </div>
      <BeianFooter
        class="login-beian"
        :icp="branding.icpNumber"
        :icp-link="branding.icpLink"
        :gongan="branding.gonganBeian"
        :gongan-link="branding.gonganLink"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { CheckCircleOutlined, LockOutlined, MailOutlined } from '@ant-design/icons-vue'
import http from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import BeianFooter from '@/components/BeianFooter.vue'

const REMEMBER_KEY = 'agent_login_email'

const email = ref('')
const password = ref('')
const remember = ref(false)
const loading = ref(false)

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const branding = useBrandingStore()

// 白标:品牌名/Logo/主色一律取自 branding store,取不到回落中性文案。
const logoUrl = computed(() => branding.logoUrl)
const displayName = computed(() => branding.brandName || '代理控制台')
const brandInitial = computed(() => {
  const name = branding.brandName.trim()
  return name ? name.charAt(0).toUpperCase() : 'A'
})

// 渐变背景 / 品牌区主色:基于 themePrimary。
const pageVars = computed(() => ({ '--brand-primary': branding.themePrimary }))

onMounted(() => {
  const saved = localStorage.getItem(REMEMBER_KEY)
  if (saved) {
    email.value = saved
    remember.value = true
  }
})

async function onSubmit() {
  if (!email.value || !password.value) {
    message.warning('请输入邮箱和密码')
    return
  }
  loading.value = true
  try {
    await http.post('/api/v1/public/agent/login', {
      email: email.value,
      password: password.value,
    })
    await auth.fetchMe()
    await branding.loadAgent()

    if (remember.value) {
      localStorage.setItem(REMEMBER_KEY, email.value)
    } else {
      localStorage.removeItem(REMEMBER_KEY)
    }

    const redirect = (route.query.redirect as string) || '/dashboard'
    router.replace(redirect)
  } catch {
    /* 失败由 client.ts 拦截器统一弹错误 toast,此处静默 */
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
.login-page {
  min-height: 100vh;
  display: flex;
  color: var(--g-tone-text);
  background: #f4f1ea;
}

/* ===== 左侧品牌展示区 ===== */
.login-hero {
  position: relative;
  flex: 1 1 48%;
  max-width: 720px;
  overflow: hidden;
  display: flex;
  align-items: center;
  padding: clamp(40px, 5vw, 76px);
  color: #fff;
  background:
    radial-gradient(circle at 82% 12%, color-mix(in srgb, var(--brand-primary) 38%, transparent), transparent 33%),
    linear-gradient(145deg, #343b37 0%, #242825 100%);
}
.hero-inner {
  position: relative;
  z-index: 2;
  width: 100%;
}
.hero-kicker { margin-bottom: 30px; color: color-mix(in srgb, var(--brand-primary) 52%, #fff); font: 700 11px/1 var(--g-font-mono); letter-spacing: .18em; }
.brand-row {
  display: flex;
  align-items: center;
  gap: 14px;
}
.brand-logo {
  height: 48px;
  max-width: 180px;
  object-fit: contain;
  border-radius: 10px;
  background: rgba(255, 255, 255, 0.96);
  padding: 6px 10px;
}
.brand-letter {
  width: 52px;
  height: 52px;
  border-radius: 14px;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 26px;
  font-weight: 800;
  color: var(--brand-primary);
  background: #fff;
  box-shadow: 0 8px 22px rgba(0, 0, 0, 0.18);
}
.brand-name {
  font-size: 22px;
  font-weight: 700;
  letter-spacing: 0.5px;
}
.hero-title {
  margin: 72px 0 0;
  color: #fff;
  font: 700 clamp(34px, 3.6vw, 52px)/1.22 Georgia, 'Songti SC', serif;
  letter-spacing: -.025em;
}
.hero-sub {
  margin-top: 22px;
  color: #d5dbd6;
  font-size: 15px;
}
.hero-points {
  list-style: none;
  padding: 0;
  margin: 48px 0 0;
}
.hero-points li {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 15px;
  color: #e3e8e4;
  margin-bottom: 16px;
}
.point-icon {
  font-size: 18px;
  opacity: 0.9;
}
.hero-grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(rgba(255,255,255,.035) 1px, transparent 1px),
    linear-gradient(90deg, rgba(255,255,255,.035) 1px, transparent 1px);
  background-size: 48px 48px;
  mask-image: linear-gradient(to bottom right, transparent 10%, #000 75%);
  z-index: 1;
  pointer-events: none;
}

/* ===== 右侧表单区 ===== */
.login-form-side {
  position: relative;
  flex: 1 1 54%;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 56px 28px 76px;
}
.login-beian {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 16px;
  padding: 0 24px;
}
.login-card {
  width: 100%;
  max-width: 430px;
  background: #fffdf8;
  border: 1px solid #e9e0d2;
  border-radius: var(--g-radius-2xl);
  padding: 42px 38px 34px;
  box-shadow: 0 24px 64px rgba(40, 38, 34, 0.12);
}

/* 表单顶部品牌(默认隐藏,窄屏显示) */
.form-brand {
  display: none;
  align-items: center;
  gap: 12px;
  margin-bottom: 28px;
}
.form-logo {
  height: 40px;
  max-width: 140px;
  object-fit: contain;
}
.form-letter {
  width: 44px;
  height: 44px;
  border-radius: 12px;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 22px;
  font-weight: 800;
  color: #fff;
  background: var(--brand-primary);
}
.form-brand-name {
  font-size: 19px;
  font-weight: 700;
  color: #2c2a27;
}
.form-brand-sub {
  font-size: 12px;
  color: #766f65;
  margin-top: 2px;
}

.form-title {
  font-family: Georgia, 'Songti SC', serif;
  font-size: 30px;
  font-weight: 700;
  color: #2c2a27;
}
.form-tip {
  margin: 6px 0 26px;
  font-size: 14px;
  color: #766f65;
}
.login-form :deep(.ant-form-item-label > label) {
  color: #544f47;
  font-weight: 500;
}
.input-icon {
  color: #766f65;
}
.remember-row {
  margin-bottom: 8px;
}
.submit-btn {
  height: 44px;
  font-size: 16px;
  font-weight: 600;
  border-radius: 10px;
}
.form-footer {
  margin-top: 24px;
  text-align: center;
  font-size: 12px;
  color: #766f65;
}

/* ===== 响应式:窄屏单列 ===== */
@media (max-width: 880px) {
  .login-hero {
    display: none;
  }
  .login-form-side {
    flex: 1 1 100%;
    background:
      radial-gradient(circle at 50% -8%, color-mix(in srgb, var(--brand-primary) 12%, transparent), transparent 42%),
      #f4f1ea;
  }
  .form-brand {
    display: flex;
  }
}
@media (max-width: 520px) {
  .login-form-side { align-items: flex-start; padding: 22px 12px 84px; }
  .login-card { max-width: none; padding: 28px 20px 26px; border-radius: var(--g-radius-xl); }
  .form-brand { margin-bottom: 34px; }
  .form-title { font-size: 27px; }
  .form-tip { margin-bottom: 22px; }
  .login-beian { bottom: 12px; padding: 0 12px; }
}
</style>
