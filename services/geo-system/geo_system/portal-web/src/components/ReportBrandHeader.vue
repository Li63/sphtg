<!--
  ReportBrandHeader 报告刊头(masthead)。

  编辑部/咨询研报风格:鎏金小眉(报告类型) + 衬线大标题(出品方品牌) + 海军蓝/鎏金双分隔线。
  让屏幕报告自带"被设计过的研报"刊头,与导出 PDF 的页眉一致;截图/分享/打印时品牌完整。

  出品方品牌按租户归属由后端解析(metricApi.publisherBranding → branding.ResolvePublisher):
  企业归属代理→代理 logo+品牌名;超管直属→中心平台;解析不到→中性词(绝不回落平台真名,白标命门)。

  视觉色取自所在 .geo-report 作用域的 --r-* 变量(报告专属固定配色,不随门户主题色变),并带 fallback。
  组件自取数据,父级直接放置;拉取失败/无品牌名时不渲染,不阻塞报告。
-->
<template>
  <header v-if="brandName" class="r-masthead">
    <div class="r-masthead__brand">
      <img
        v-if="logoUrl"
        :src="logoUrl"
        :alt="brandName"
        class="r-masthead__logo"
        @error="onLogoError"
      />
      <div v-else class="r-masthead__logo r-masthead__logo--ph">GEO</div>
      <div class="r-masthead__id">
        <div class="r-masthead__eyebrow">{{ subtitle }}</div>
        <div class="r-masthead__name">{{ brandName }}</div>
      </div>
    </div>
    <div v-if="meta" class="r-masthead__meta">
      <div class="r-masthead__meta-label">REPORT</div>
      <div class="r-masthead__meta-val">{{ meta }}</div>
    </div>
  </header>
  <div v-if="brandName" class="r-masthead__rule" aria-hidden="true"></div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { metricApi } from '@/api/metric'

withDefaults(
  defineProps<{
    /** 鎏金小眉:报告类型(默认"GEO 生成式引擎可见度分析")。 */
    subtitle?: string
    /** 右上角元信息(如生成日期/期号);空则不显示。 */
    meta?: string
  }>(),
  { subtitle: 'GEO 生成式引擎可见度分析', meta: '' },
)

const brandName = ref('')
const logoUrl = ref('')

function onLogoError() {
  // logo 加载失败(相对路径/跨域/链接失效)时退回占位字母,绝不显示破图。
  logoUrl.value = ''
}

onMounted(async () => {
  try {
    const { data } = await metricApi.publisherBranding()
    brandName.value = (data.brand_name || '').trim()
    logoUrl.value = (data.logo_url || '').trim()
  } catch {
    // 拉取失败静默:不展示刊头,不阻塞报告渲染。
  }
})
</script>

<style scoped>
.r-masthead {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 24px;
  flex-wrap: wrap;
}
.r-masthead__brand {
  display: flex;
  align-items: center;
  gap: 16px;
  min-width: 0;
}
.r-masthead__logo {
  width: 52px;
  height: 52px;
  flex-shrink: 0;
  object-fit: contain;
  background: #fff;
  border: 1px solid var(--r-line, #e9e3d6);
  border-radius: 8px;
  padding: 5px;
  box-shadow: 0 2px 8px rgba(10, 27, 61, 0.08);
}
.r-masthead__logo--ph {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  font-family: var(--r-serif, Georgia, serif);
  font-weight: 700;
  font-size: 18px;
  letter-spacing: 0.5px;
  color: var(--r-navy, #0f2a5c);
}
.r-masthead__id {
  min-width: 0;
}
.r-masthead__eyebrow {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 11.5px;
  font-weight: 700;
  letter-spacing: 0.22em;
  text-transform: uppercase;
  color: var(--r-gold-deep, #9a7322);
}
.r-masthead__eyebrow::before {
  content: '';
  width: 18px;
  height: 1px;
  background: var(--r-gold, #c0922e);
}
.r-masthead__name {
  margin-top: 4px;
  font-family: var(--r-serif, Georgia, serif);
  font-size: 24px;
  font-weight: 700;
  line-height: 1.2;
  letter-spacing: 0.3px;
  color: var(--r-ink, #0a1b3d);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.r-masthead__meta {
  text-align: right;
  flex-shrink: 0;
}
.r-masthead__meta-label {
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.2em;
  color: var(--r-text-mute, #93897a);
}
.r-masthead__meta-val {
  margin-top: 2px;
  font-family: var(--r-serif, Georgia, serif);
  font-size: 14px;
  color: var(--r-text-soft, #56627a);
}
/* 编辑式双分隔线:海军蓝整线 + 左段鎏金叠线 */
.r-masthead__rule {
  position: relative;
  height: 0;
  border-top: 2px solid var(--r-navy, #0f2a5c);
  margin: 14px 0 4px;
}
.r-masthead__rule::after {
  content: '';
  position: absolute;
  left: 0;
  top: 2px;
  width: 120px;
  height: 2px;
  background: var(--r-gold, #c0922e);
}
@media (max-width: 640px) {
  .r-masthead__name {
    font-size: 20px;
  }
  .r-masthead__meta {
    display: none;
  }
}
</style>
