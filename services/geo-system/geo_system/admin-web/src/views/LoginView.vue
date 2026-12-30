<template>
  <div class="login-page">
    <!-- 左:品牌叙事(深空蓝渐变 + 极光波纹 + canvas 粒子) -->
    <div class="login-left">
      <canvas ref="canvasRef" class="bg-canvas"></canvas>
      <div class="aurora aurora-1"></div>
      <div class="aurora aurora-2"></div>
      <div class="aurora aurora-3"></div>
      <div class="grid-overlay"></div>

      <div class="brand-content">
        <div class="brand-logo">
          <img v-if="branding.logoUrl" :src="branding.logoUrl" alt="logo" />
          <span v-else class="brand-logo__letter">{{ brandInitial }}</span>
        </div>
        <h1 class="brand-title">{{ brandName }}</h1>
        <p class="brand-subtitle">平台运营方控制台</p>
        <ul class="brand-points">
          <li><span class="dot"></span>多租户管理 · 服务期、限额一目了然</li>
          <li><span class="dot"></span>系统设置 · LLM 池 / 提示词 / 配额</li>
          <li><span class="dot"></span>审核中枢 · 企业认证 / 自动任务 / 平台账号</li>
          <li><span class="dot"></span>代理池 · 自动可用性检测 + 风控分配</li>
        </ul>
        <div class="brand-footer">© {{ brandName }}</div>
      </div>
    </div>

    <!-- 右:登录卡片 -->
    <div class="login-right">
      <a-card class="login-card" :bordered="false">
        <div class="text-center mb-6">
          <div class="card-eyebrow">超管控制台</div>
          <h2 class="card-title">欢迎回来</h2>
          <p class="card-sub">使用超级管理员邮箱登录</p>
        </div>
        <a-form
          :model="form"
          layout="vertical"
          autocomplete="off"
          @finish="onSubmit"
        >
          <a-form-item
            name="email"
            :rules="[{ required: true, type: 'email', message: '请输入有效邮箱' }]"
          >
            <a-input v-model:value="form.email" placeholder="邮箱" size="large" autocomplete="email">
              <template #prefix><i class="i-mdi-email text-gray-400" /></template>
            </a-input>
          </a-form-item>
          <a-form-item
            name="password"
            :rules="[{ required: true, message: '请输入密码' }]"
          >
            <a-input-password v-model:value="form.password" placeholder="密码" size="large" autocomplete="current-password">
              <template #prefix><i class="i-mdi-lock text-gray-400" /></template>
            </a-input-password>
          </a-form-item>
          <a-form-item>
            <a-button type="primary" html-type="submit" size="large" block :loading="loading">登录</a-button>
          </a-form-item>
        </a-form>
      </a-card>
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
import { computed, reactive, ref, onMounted, onBeforeUnmount } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { useBrandingStore } from '@/stores/branding'
import BeianFooter from '@/components/BeianFooter.vue'

const branding = useBrandingStore()
// 白标:品牌名取运行期解析值,取不到回落中性文案「超管控制台」,绝不回落平台品牌名。
const brandName = computed(() => branding.brandName || '超管控制台')
// 无品牌 Logo 时用品牌名首字母占位,不写死平台 logo。
const brandInitial = computed(() => (brandName.value.trim()[0] || 'A').toUpperCase())

const form = reactive({ email: '', password: '' })
const loading = ref(false)
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const canvasRef = ref<HTMLCanvasElement | null>(null)
let rafId = 0
let particles: Particle[] = []
let resizeObs: ResizeObserver | null = null

interface Particle {
  x: number; y: number; vx: number; vy: number; r: number; a: number
}

function initParticles(c: HTMLCanvasElement) {
  const ctx = c.getContext('2d')
  if (!ctx) return
  const dpr = window.devicePixelRatio || 1
  const resize = () => {
    const w = c.clientWidth
    const h = c.clientHeight
    c.width = w * dpr
    c.height = h * dpr
    ctx.scale(dpr, dpr)
  }
  resize()
  resizeObs = new ResizeObserver(() => {
    ctx.setTransform(1, 0, 0, 1, 0, 0)
    resize()
  })
  resizeObs.observe(c)

  const count = 60
  particles = []
  for (let i = 0; i < count; i++) {
    particles.push({
      x: Math.random() * c.clientWidth,
      y: Math.random() * c.clientHeight,
      vx: (Math.random() - 0.5) * 0.2,
      vy: (Math.random() - 0.5) * 0.2,
      r: Math.random() * 1.8 + 0.5,
      a: Math.random() * 0.5 + 0.2,
    })
  }

  const tick = () => {
    const w = c.clientWidth
    const h = c.clientHeight
    ctx.clearRect(0, 0, w, h)
    for (let i = 0; i < particles.length; i++) {
      const p = particles[i]
      for (let j = i + 1; j < particles.length; j++) {
        const q = particles[j]
        const dx = p.x - q.x
        const dy = p.y - q.y
        const dist = Math.sqrt(dx * dx + dy * dy)
        if (dist < 120) {
          ctx.strokeStyle = `rgba(255, 255, 255, ${(1 - dist / 120) * 0.12})`
          ctx.lineWidth = 0.6
          ctx.beginPath()
          ctx.moveTo(p.x, p.y)
          ctx.lineTo(q.x, q.y)
          ctx.stroke()
        }
      }
    }
    for (const p of particles) {
      p.x += p.vx
      p.y += p.vy
      if (p.x < 0 || p.x > w) p.vx *= -1
      if (p.y < 0 || p.y > h) p.vy *= -1
      ctx.fillStyle = `rgba(255, 255, 255, ${p.a * 0.7})`
      ctx.beginPath()
      ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2)
      ctx.fill()
    }
    rafId = requestAnimationFrame(tick)
  }
  tick()
}

onMounted(() => {
  if (canvasRef.value && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) initParticles(canvasRef.value)
})
onBeforeUnmount(() => {
  if (rafId) cancelAnimationFrame(rafId)
  if (resizeObs) resizeObs.disconnect()
})

async function onSubmit() {
  loading.value = true
  try {
    await auth.login(form.email, form.password)
    message.success('登录成功')
    const redirect = (route.query.redirect as string) || '/dashboard'
    router.replace(redirect)
  } catch {
    // axios 拦截器统一弹具体错误
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
.login-page {
  min-height: 100vh;
  display: grid;
  grid-template-columns: minmax(420px, .92fr) minmax(480px, 1.08fr);
  background: var(--g-tone-page);
}

.login-left {
  position: relative;
  overflow: hidden;
  background: var(--g-sider-bg);
  background:
    radial-gradient(circle at 10% 12%, color-mix(in srgb, var(--g-primary) 35%, transparent), transparent 38%),
    radial-gradient(circle at 92% 88%, rgba(255, 255, 255, .08), transparent 34%),
    var(--g-sider-bg);
  color: #fff;
  padding: 64px 56px;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
}
.bg-canvas {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  z-index: 0;
}
.aurora {
  position: absolute;
  border-radius: 50%;
  filter: blur(80px);
  opacity: 0.55;
  z-index: 0;
  pointer-events: none;
  animation: aurora-drift 18s ease-in-out infinite alternate;
}
.aurora-1 {
  top: -10%;
  left: -15%;
  width: 60%;
  height: 60%;
  background: radial-gradient(circle, var(--g-primary) 0%, transparent 65%);
  animation-delay: 0s;
}
.aurora-2 {
  bottom: -20%;
  right: -10%;
  width: 60%;
  height: 60%;
  background: radial-gradient(circle, rgba(255, 255, 255, .18) 0%, transparent 65%);
  animation-delay: -6s;
}
.aurora-3 {
  top: 40%;
  left: 30%;
  width: 50%;
  height: 50%;
  background: radial-gradient(circle, var(--g-primary) 0%, transparent 65%);
  opacity: 0.35;
  animation-delay: -12s;
}
@keyframes aurora-drift {
  0%   { transform: translate(0, 0) scale(1); }
  50%  { transform: translate(40px, -30px) scale(1.08); }
  100% { transform: translate(-30px, 30px) scale(0.95); }
}
.grid-overlay {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(rgba(255,255,255,0.04) 1px, transparent 1px),
    linear-gradient(90deg, rgba(255,255,255,0.04) 1px, transparent 1px);
  background-size: 56px 56px;
  z-index: 1;
  pointer-events: none;
  mask-image: radial-gradient(ellipse at center, #000 30%, transparent 80%);
  -webkit-mask-image: radial-gradient(ellipse at center, #000 30%, transparent 80%);
}

.brand-content {
  position: relative;
  z-index: 2;
  display: flex;
  flex-direction: column;
  height: 100%;
}
.brand-logo {
  width: 64px;
  height: 64px;
  border-radius: 16px;
  background: rgba(255, 255, 255, 0.08);
  backdrop-filter: blur(8px);
  -webkit-backdrop-filter: blur(8px);
  border: 1px solid rgba(255, 255, 255, 0.14);
  display: flex;
  align-items: center;
  justify-content: center;
  margin-bottom: 36px;
  box-shadow: 0 12px 32px rgba(15, 31, 77, 0.6);
  animation: logo-float 6s ease-in-out infinite;
}
.brand-logo img {
  width: 40px;
  height: 40px;
  object-fit: contain;
}
.brand-logo__letter {
  font-size: 30px;
  font-weight: 700;
  color: #fff;
}
@keyframes logo-float {
  0%, 100% { transform: translateY(0); }
  50%      { transform: translateY(-4px); }
}
.brand-title {
  font-size: 38px;
  font-weight: 700;
  letter-spacing: -0.02em;
  margin: 0 0 12px;
  background: linear-gradient(90deg, #fff 0%, rgba(255, 255, 255, .72) 100%);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
}
.brand-subtitle {
  color: rgba(255, 255, 255, 0.72);
  font-size: 15px;
  margin: 0 0 40px;
}
.brand-points {
  list-style: none;
  padding: 0;
  margin: 0 0 auto;
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.brand-points li {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 14.5px;
  color: rgba(255, 255, 255, 0.86);
}
.brand-points .dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--g-primary-hover);
  flex-shrink: 0;
  box-shadow: 0 0 12px rgba(96, 165, 250, 0.7);
}
.brand-footer {
  font-size: 12px;
  color: rgba(255, 255, 255, 0.45);
  margin-top: 32px;
}

.login-right {
  position: relative;
  background: var(--g-tone-page);
  background:
    radial-gradient(circle at 85% 15%, color-mix(in srgb, var(--g-primary) 6%, transparent), transparent 28%),
    var(--g-tone-page);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 32px;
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
  max-width: 440px;
  border: 1px solid var(--g-tone-border) !important;
  border-radius: var(--g-radius-2xl) !important;
  box-shadow: var(--g-shadow-lg) !important;
}
.login-card :deep(.ant-card-body) { padding: 40px !important; }
.login-card :deep(.ant-input-affix-wrapper) { min-height: 48px; background: var(--g-tone-card) !important; }
.login-card :deep(.ant-btn-primary) { min-height: 48px; }
.login-card :deep(.ant-form-item:last-child) { margin-bottom: 0; }
.login-card :deep(.ant-input-prefix) { color: var(--g-tone-muted); }
.card-eyebrow {
  font-size: 11px;
  letter-spacing: 0.14em;
  color: var(--g-text-3);
  font-weight: 600;
  text-transform: uppercase;
  margin-bottom: 8px;
}
.card-title {
  font-size: 24px;
  font-weight: 700;
  color: var(--g-text-1);
  margin: 0 0 6px;
  letter-spacing: -0.02em;
}
.card-sub {
  color: var(--g-text-3);
  font-size: 13px;
  margin: 0;
}

@media (max-width: 900px) {
  .login-page { grid-template-columns: minmax(0, 1fr); }
  .login-left { min-height: 184px; padding: 28px 32px; }
  .brand-content { justify-content: center; }
  .brand-logo { width: 48px; height: 48px; margin-bottom: 16px; animation: none; }
  .brand-logo img { width: 30px; height: 30px; }
  .brand-logo__letter { font-size: 23px; }
  .brand-title { font-size: 28px; margin-bottom: 4px; }
  .brand-subtitle { margin: 0; }
  .brand-points,
  .brand-footer { display: none; }
  .login-right { align-items: flex-start; min-height: calc(100vh - 184px); padding: 28px 20px 72px; }
  .login-beian { bottom: 12px; }
}

@media (max-width: 480px) {
  .login-left { min-height: 156px; padding: 22px 20px; }
  .login-right { min-height: calc(100vh - 156px); padding: 20px 12px 78px; }
  .login-card :deep(.ant-card-body) { padding: 28px 20px !important; }
  .card-title { font-size: 22px; }
}

@media (prefers-reduced-motion: reduce) {
  .aurora,
  .brand-logo { animation: none; }
  .bg-canvas { display: none; }
}
</style>
