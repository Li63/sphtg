import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { brandingApi } from '@/api/branding'

const DEFAULT_PRIMARY = '#1e40af'

// 品牌(白标)运行期单一来源。
//
// 关键:超管控制台的同一份 dist 会随安装包分发、被独立部署的 node 节点代理复用作其超管后台。
// 因此品牌名/Logo 绝不能在构建期写死(构建期 env 对每个 node 取同一个值,无法白标),
// 必须运行期按访问域名(host)解析:node 上 /public/branding 回落本机 systemsettings
// (即该节点自己的品牌),中心上回落平台默认。严禁硬编码平台品牌名——取不到时
// 由模板/displayName 回落中性文案「超管控制台」,绝不回落「元序界」。
//
// 备注:本 store 同时承载页脚备案号(ICP/公安网备),与品牌复用同一个 /public/branding 请求,
// 避免重复打两次接口。
export const useBrandingStore = defineStore('branding', () => {
  const brandName = ref('')
  const logoUrl = ref('')
  const primaryColor = ref(DEFAULT_PRIMARY)
  const loaded = ref(false)
  const themePrimary = computed(() => primaryColor.value || DEFAULT_PRIMARY)

  function applyThemeVar() {
    document.documentElement.style.setProperty('--g-primary', themePrimary.value)
  }

  // 备案号:按"访问域名归属"由公开端点解析(中心主域→平台备案;节点/代理自有域名→其备案)。
  const icpNumber = ref('')
  const icpLink = ref('')
  const gonganBeian = ref('')
  const gonganLink = ref('')

  // loadPublic 按当前 host 公开解析品牌 + 备案;失败静默回落(品牌名留空,由模板兜底中性文案)。
  async function loadPublic() {
    if (loaded.value) return
    try {
      const { data } = await brandingApi.resolvePublic(window.location.host)
      brandName.value = data.brand_name || ''
      logoUrl.value = data.logo_url || ''
      primaryColor.value = data.primary_color || DEFAULT_PRIMARY
      icpNumber.value = data.icp_number || ''
      icpLink.value = data.icp_link || ''
      gonganBeian.value = data.gongan_beian || ''
      gonganLink.value = data.gongan_link || ''
      applyThemeVar()
      loaded.value = true // 仅成功才标记已加载;失败保持未加载,以便后续(如进入主框架)重试
    } catch {
      /* 静默:解析失败不阻塞渲染,品牌名留空 → 模板回落「超管控制台」;不置 loaded 以便重试 */
    }
  }

  // displayName 最终展示名:运行期解析到的品牌名 > 调用方回退 > 中性文案,绝不回落平台品牌名。
  function displayName(fallback = '超管控制台'): string {
    return brandName.value || fallback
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
    loadPublic,
    displayName,
  }
})
