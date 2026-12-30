<template>
  <div class="notinstalled-bg min-h-screen flex-center">
    <div class="not-ready-card">
      <div class="ring-wrap">
        <div class="ring ring-1"></div>
        <div class="ring ring-2"></div>
        <div class="ring ring-3"></div>
        <div class="logo-wrap">
          <img v-if="branding.logoUrl" :src="branding.logoUrl" alt="logo" />
          <CloudServerOutlined v-else class="logo-fallback-icon" />
        </div>
      </div>
      <h1>暂时无法登录</h1>
      <p>系统正在调试中,请稍后再试。如您是企业管理员且需要尽快开通服务,请与平台运营方联系。</p>
      <a-space>
        <a-button type="primary" @click="recheck">重新检查</a-button>
      </a-space>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted } from 'vue'
import { CloudServerOutlined } from '@ant-design/icons-vue'
import { useBrandingStore } from '@/stores/branding'

// 未安装/调试占位页:仍按访问 host 解析品牌 Logo(代理自有域名→其 Logo),
// 解析不到则用中性图标占位,绝不写死平台 logo。
const branding = useBrandingStore()
onMounted(() => branding.load())

function recheck() {
  window.location.reload()
}
</script>

<style scoped>
.notinstalled-bg {
  min-height: 100vh;
  min-height: 100dvh;
  background:
    radial-gradient(circle at 12% 10%, rgba(37, 99, 235, .12), transparent 32%),
    radial-gradient(circle at 88% 90%, rgba(13, 148, 136, .1), transparent 34%),
    var(--g-public-page);
  padding: 24px;
}
.not-ready-card {
  width: min(100%, 480px);
  background: var(--g-public-card);
  border: 1px solid var(--g-public-border);
  border-radius: var(--g-radius-2xl);
  box-shadow: var(--g-shadow-lg);
  padding: 56px 48px;
  max-width: 480px;
  text-align: center;
}
.ring-wrap {
  position: relative;
  width: 120px;
  height: 120px;
  margin: 0 auto 28px;
}
.ring {
  position: absolute;
  inset: 0;
  border-radius: 50%;
  border: 2px solid transparent;
  border-top-color: var(--g-primary);
  animation: ring-spin 2.4s linear infinite;
}
.ring-2 { inset: 12px; border-top-color: #0d9488; animation-duration: 3.2s; animation-direction: reverse; }
.ring-3 { inset: 24px; border-top-color: #60a5fa; animation-duration: 4s; }
@keyframes ring-spin {
  to { transform: rotate(360deg); }
}
.logo-wrap {
  position: absolute;
  inset: 36px;
  display: flex;
  align-items: center;
  justify-content: center;
}
.logo-wrap img {
  width: 48px;
  height: 48px;
  object-fit: contain;
}
.logo-fallback-icon {
  font-size: 44px;
  color: var(--g-primary);
}
h1 {
  font-size: 22px;
  color: var(--g-text-1);
  margin: 0 0 12px;
  font-weight: var(--g-fw-bold);
}
p {
  color: var(--g-text-3);
  font-size: 14px;
  line-height: 1.7;
  margin: 0 0 28px;
}
@media (max-width: 768px) {
  .notinstalled-bg { padding: 16px; }
  .not-ready-card { padding: 44px 32px; }
}
@media (max-width: 390px) {
  .notinstalled-bg { padding: 8px; }
  .not-ready-card { padding: 36px 20px; border-radius: var(--g-radius-lg); }
  .ring-wrap { width: 104px; height: 104px; margin-bottom: 24px; }
  .logo-wrap { inset: 30px; }
  h1 { font-size: 20px; }
}
@media (prefers-reduced-motion: reduce) {
  .ring { animation: none; }
}
</style>
