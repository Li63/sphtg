import { defineStore } from 'pinia'
import { ref } from 'vue'
import { brandingApi, type NavOverride } from '@/api/branding'

// 白标兜底:解析不到代理/企业品牌时一律用中性文案,严禁回落平台真名(如「元序界 GEO」)。
// 平台真实品牌名只由后端 systemsettings 运行期下发,前端不内置平台品牌字面量。
export const NEUTRAL_FALLBACK_NAME = '企业工作台'
export const DEFAULT_PRIMARY = '#1e40af'

// 套牌品牌按访问域名(host)解析,与登录无关:
// 代理客户访问代理的二级域名/自有域名时,全站(logo/名称/主题色/标题)显示代理品牌。
export const useBrandingStore = defineStore('branding', () => {
  const matched = ref(false)
  const brandName = ref('')
  const logoUrl = ref('')
  const primaryColor = ref('')
  const loaded = ref(false)

  // 备案号(ICP / 公安网备):按"访问域名归属"由后端解析(代理自有域名→代理备案;
  // 二级域名 / 平台主域→平台备案)。页脚直接展示,链接由后端预生成。
  const icpNumber = ref('')
  const icpLink = ref('')
  const gonganBeian = ref('')
  const gonganLink = ref('')

  // 平台统一配置的编号栏目名称/描述(按 section key:archive/corpus/short_video/...);缺失=默认。
  const portalNav = ref<Record<string, NavOverride>>({})

  async function load() {
    if (loaded.value) return
    try {
      const { data } = await brandingApi.resolve(window.location.host)
      // 无论是否命中代理品牌,后端都回品牌名/logo + 备案(命中=代理;未命中=平台 systemsettings)。
      matched.value = !!data.matched
      brandName.value = data.brand_name || ''
      logoUrl.value = data.logo_url || ''
      primaryColor.value = data.primary_color || ''
      icpNumber.value = data.icp_number || ''
      icpLink.value = data.icp_link || ''
      gonganBeian.value = data.gongan_beian || ''
      gonganLink.value = data.gongan_link || ''
      portalNav.value = data.portal_nav || {}
    } catch (err) {
      // 解析失败静默回落平台默认,不阻塞渲染;但打日志便于排查"自定义品牌/导航没生效"。
      console.warn('branding resolve failed, falling back to defaults', err)
    } finally {
      loaded.value = true
      applyThemeVar()
    }
  }

  // applyThemeVar 把主题色注入全局 CSS 变量,使用 var(--g-primary) 的自定义样式区也随代理色。
  function applyThemeVar() {
    if (primaryColor.value) {
      document.documentElement.style.setProperty('--g-primary', primaryColor.value)
    }
  }

  // displayName 最终展示名:代理品牌 > 调用方回退(如企业自身名) > 中性文案(绝不回落平台真名)。
  function displayName(fallback?: string): string {
    return brandName.value || fallback || NEUTRAL_FALLBACK_NAME
  }

  // displayLogo 最终 logo:代理品牌 > 调用方回退(如企业 logo)。
  function displayLogo(fallback?: string): string {
    return logoUrl.value || fallback || ''
  }

  function effectivePrimary(): string {
    return primaryColor.value || DEFAULT_PRIMARY
  }

  // navName 控制台栏目"名称":平台配置 > 内置默认(defaultName)。
  function navName(key: string, defaultName: string): string {
    return portalNav.value[key]?.name?.trim() || defaultName
  }

  // navDesc 控制台栏目"描述":平台配置 > 内置默认(defaultDesc)。
  function navDesc(key: string, defaultDesc: string): string {
    return portalNav.value[key]?.desc?.trim() || defaultDesc
  }

  return {
    matched,
    brandName,
    logoUrl,
    primaryColor,
    loaded,
    icpNumber,
    icpLink,
    gonganBeian,
    gonganLink,
    portalNav,
    load,
    displayName,
    displayLogo,
    effectivePrimary,
    navName,
    navDesc,
  }
})
