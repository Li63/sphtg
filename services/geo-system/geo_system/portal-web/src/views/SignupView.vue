<template>
  <div class="signup-bg">
    <main class="signup-shell">
    <a-card class="signup-card" :bordered="false">
      <div class="signup-heading">
        <div class="signup-mark">
          <img v-if="branding.logoUrl" :src="branding.logoUrl" alt="logo" />
          <span v-else>{{ (branding.displayName().trim()[0] || 'G').toUpperCase() }}</span>
        </div>
        <div>
          <h1>{{ branding.displayName() }}</h1>
          <p>创建企业工作区</p>
        </div>
      </div>

      <a-alert
        v-if="!loading && !status?.enabled"
        type="warning"
        show-icon
        class="mb-4"
        message="暂未开放自助注册"
        description="请与平台运营方联系申请开通,我们会尽快与您对接。"
      />

      <a-form
        :model="form"
        layout="vertical"
        autocomplete="off"
        @finish="onSubmit"
      >
        <a-form-item label="企业名称" name="org_name" required>
          <a-input v-model:value="form.org_name" placeholder="如:示例科技有限公司" :disabled="!status?.enabled" />
        </a-form-item>
        <a-form-item label="行业">
          <a-input v-model:value="form.industry" placeholder="如:智能制造 / 教育" :disabled="!status?.enabled" />
        </a-form-item>
        <a-form-item label="管理员账号" name="username" required>
          <a-input v-model:value="form.username" placeholder="字母数字组合,3-40 位" :disabled="!status?.enabled" />
        </a-form-item>
        <a-form-item
          label="邮箱(登录用)"
          name="email"
          required
          :rules="[{ type: 'email', message: '请输入有效邮箱' }]"
        >
          <a-input v-model:value="form.email" placeholder="admin@example.com" :disabled="!status?.enabled" />
        </a-form-item>
        <a-form-item label="密码" name="password" required :extra="`至少 ${status?.password_min_len || 8} 位`">
          <a-input-password v-model:value="form.password" :disabled="!status?.enabled" />
        </a-form-item>
        <a-form-item>
          <a-button type="primary" html-type="submit" block size="large" :loading="submitting" :disabled="!status?.enabled">
            注册
          </a-button>
        </a-form-item>
      </a-form>

      <div class="text-center text-sm">
        <a-divider plain class="text-gray-400">已有账号</a-divider>
        <a class="login-link" @click="$router.push({ name: 'login' })">
          ← 返回登录
        </a>
      </div>
    </a-card>
    </main>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { signupApi, type SignupStatus } from '@/api/signup'
import { useBrandingStore } from '@/stores/branding'

const router = useRouter()
const branding = useBrandingStore()
const loading = ref(true)
const submitting = ref(false)
const status = ref<SignupStatus | null>(null)

const form = reactive({
  org_name: '',
  industry: '',
  username: '',
  email: '',
  password: '',
})

async function loadStatus() {
  try {
    const { data } = await signupApi.status()
    status.value = data
  } catch (e) {
    message.error('无法获取注册状态: ' + (e as Error).message)
  } finally {
    loading.value = false
  }
}

async function onSubmit() {
  if (!status.value?.enabled) return
  if (form.password.length < (status.value?.password_min_len || 8)) {
    message.warning(`密码至少 ${status.value?.password_min_len} 位`)
    return
  }
  submitting.value = true
  try {
    const { data } = await signupApi.signup(form)
    if (data.ok) {
      message.success('注册成功,跳转登录…')
      setTimeout(() => router.replace({ name: 'login' }), 1000)
    }
  } finally {
    submitting.value = false
  }
}

onMounted(loadStatus)
</script>

<style scoped>
.signup-bg {
  min-height: 100vh;
  min-height: 100dvh;
  display: grid;
  place-items: center;
  padding: 40px 24px;
  background:
    radial-gradient(circle at 12% 10%, rgba(37, 99, 235, .12), transparent 32%),
    radial-gradient(circle at 88% 90%, rgba(13, 148, 136, .1), transparent 34%),
    var(--g-public-page);
}
.signup-shell { width: min(100%, 500px); }
.signup-card {
  width: 100%;
  background: var(--g-public-card) !important;
  border: 1px solid var(--g-public-border) !important;
  box-shadow: var(--g-shadow-lg) !important;
}
.signup-heading {
  display: flex;
  align-items: center;
  gap: 14px;
  margin-bottom: 24px;
}
.signup-mark {
  width: 48px;
  height: 48px;
  flex: 0 0 48px;
  display: grid;
  place-items: center;
  overflow: hidden;
  border-radius: 14px;
  color: var(--g-text-on-primary);
  background: var(--g-primary-gradient);
  font-size: 22px;
  font-weight: var(--g-fw-bold);
  box-shadow: var(--g-shadow-pop);
}
.signup-mark img { width: 32px; height: 32px; object-fit: contain; }
.signup-heading h1 {
  margin: 0;
  color: var(--g-public-heading);
  font-size: 22px;
  font-weight: var(--g-fw-bold);
}
.signup-heading p { margin: 3px 0 0; color: var(--g-public-muted); font-size: var(--g-fs-sm); }
.login-link { color: var(--g-primary); cursor: pointer; }
.login-link:hover { color: var(--g-primary-hover); }

@media (max-width: 768px) {
  .signup-bg { padding: 24px 16px; place-items: start center; }
}
@media (max-width: 390px) {
  .signup-bg { padding: 12px 8px; }
  .signup-card { border-radius: var(--g-radius-md) !important; }
  .signup-card :deep(.ant-card-body) { padding: 20px 16px !important; }
  .signup-heading { margin-bottom: 18px; }
}
</style>
