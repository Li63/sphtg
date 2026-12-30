import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { brandingApi } from '@/api/branding'

// 默认主题色:仅作 UI 兜底色值(非品牌名),套牌场景会被代理自有主色覆盖。
const DEFAULT_PRIMARY = '#1e40af'

// 品牌(白标)单一来源。严禁硬编码平台品牌名:品牌名/Logo 一律来自后端解析,
// 取不到时留空由模板兜底为中性文案(如「代理控制台」)。
export const useBrandingStore = defineStore('branding', () => {
  const brandName = ref('')
  const logoUrl = ref('')
  const primaryColor = ref(DEFAULT_PRIMARY)
  const loaded = ref(false)

  // 备案号(ICP / 公安网备):按"访问域名归属"由公开端点(loadPublic)解析——
  // 代理自有已验证域名→代理备案;二级域名 / 平台主域→平台备案。
  // 故只由 loadPublic 填充;loadAgent(代理自身权威品牌)刻意不覆盖,避免把代理自己的号
  // 错误地显示在平台主域/二级域名上。
  const icpNumber = ref('')
  const icpLink = ref('')
  const gonganBeian = ref('')
  const gonganLink = ref('')

  const themePrimary = computed(() => primaryColor.value || DEFAULT_PRIMARY)

  function applyThemeVar() {
    document.documentElement.style.setProperty('--g-primary', themePrimary.value)
  }

  function apply(b: { brand_name?: string; logo_url?: string; primary_color?: string }) {
    if (b.brand_name) brandName.value = b.brand_name
    if (b.logo_url) logoUrl.value = b.logo_url
    if (b.primary_color) primaryColor.value = b.primary_color
    applyThemeVar()
  }

  // loadPublic 按当前 host 公开解析(登录页 + 主题基线 + 页脚备案);命中代理品牌即套用,否则回落平台默认。
  async function loadPublic() {
    try {
      const { data } = await brandingApi.resolvePublic(window.location.host)
      apply(data)
      // 备案按 host 归属解析,页脚直接用(平台主域/二级域名→平台号;代理自有域名→代理号)。
      icpNumber.value = data.icp_number || ''
      icpLink.value = data.icp_link || ''
      gonganBeian.value = data.gongan_beian || ''
      gonganLink.value = data.gongan_link || ''
    } catch {
      /* 解析失败:保持中性兜底,不阻塞渲染 */
    } finally {
      loaded.value = true
    }
  }

  // loadAgent 登录后拉取代理自有品牌(权威值,覆盖按 host 的解析结果);不动备案(备案按域名归属)。
  async function loadAgent() {
    try {
      const { data } = await brandingApi.get()
      apply({
        brand_name: data.branding.brand_name,
        logo_url: data.branding.logo_url,
        primary_color: data.branding.primary_color,
      })
    } catch {
      /* 忽略:未配置品牌时保持现状 */
    }
  }

  return {
    brandName,
    logoUrl,
    primaryColor,
    themePrimary,
    loaded,
    icpNumber,
    icpLink,
    gonganBeian,
    gonganLink,
    apply,
    loadPublic,
    loadAgent,
  }
})
