// utils/aiPlatform.ts —— AI 平台的统一元信息(图标 / 品牌色 / 显示名),供「AI 数据看板报告」与「AI 测评」各视图复用。
//
// 平台图标为各平台官方品牌标识(白色单色版,自托管于 public/ai-icons),仅用于在界面上标注"该数据来自哪个 AI 平台"。
// 解析同时支持后端的 platform_code(如 'doubao')与中文显示名(如 '豆包'),便于看板(用显示名)与测评(用 code)共用。
// 新增平台:在 TABLE 里加一行;放一张同名图标到 public/ai-icons 即自动生效,无图标则回退为品牌色徽标。

interface PlatMeta {
  name: string // 中文显示名
  color: string // 品牌色(徽标底色)
  icon?: string // public/ai-icons 下的文件名
}

// 以 platform_code 为主键(含常见别名)。
const TABLE: Record<string, PlatMeta> = {
  doubao: { name: '豆包', color: '#3a6cf6', icon: 'doubao.png' },
  deepseek: { name: 'DeepSeek', color: '#4d6bfe', icon: 'deepseek.svg' },
  qianwen: { name: '通义千问', color: '#615ced', icon: 'tongyi.png' },
  tongyi: { name: '通义千问', color: '#615ced', icon: 'tongyi.png' },
  tencent_yuanbao: { name: '腾讯元宝', color: '#1aad55', icon: 'yuanbao.png' },
  yuanbao: { name: '腾讯元宝', color: '#1aad55', icon: 'yuanbao.png' },
  wenxin: { name: '文心一言', color: '#2932e1', icon: 'wenxin.png' },
  kimi: { name: 'Kimi', color: '#16161a', icon: 'kimi.png' },
  z_ai: { name: 'Z.ai', color: '#2f5bff', icon: 'z_ai.svg' },
  zhipu: { name: 'Z.ai', color: '#2f5bff', icon: 'z_ai.svg' },
  // 暂无官方图标(回退品牌色徽标),后端启用后补 public/ai-icons 同名图标即可
  chatgpt: { name: 'ChatGPT', color: '#10a37f' },
  perplexity: { name: 'Perplexity', color: '#20b8cd' },
  nami: { name: '纳米AI', color: '#ff6a00', icon: 'nano_ai.png' },
  nano_ai: { name: '纳米AI', color: '#ff6a00', icon: 'nano_ai.png' },
  baidu_ai: { name: '百度AI', color: '#3370ff' },
  douyin_ai: { name: '抖音AI', color: '#22242a' },
  quark_ai: { name: '夸克AI', color: '#22a6f1' },
  xunfei_xinghuo: { name: '讯飞星火', color: '#2f6bff' },
}

// 反查:显示名 → meta(看板报告拿到的是显示名)。
const BY_NAME: Record<string, PlatMeta> = {}
for (const code of Object.keys(TABLE)) {
  const m = TABLE[code]
  if (!BY_NAME[m.name]) BY_NAME[m.name] = m
  // 同时以去空格名建索引,容忍后端"纳米 AI"/"纳米AI"等空格差异
  const noSpace = m.name.replace(/\s+/g, '')
  if (!BY_NAME[noSpace]) BY_NAME[noSpace] = m
}

function resolve(codeOrName: string | undefined | null): PlatMeta | undefined {
  const k = (codeOrName || '').trim()
  if (!k) return undefined
  return TABLE[k] || TABLE[k.toLowerCase()] || BY_NAME[k] || BY_NAME[k.replace(/\s+/g, '')]
}

const BASE = import.meta.env.BASE_URL || '/'

/** 平台图标 URL;无图标返回空串(调用方回退到色块徽标)。 */
export function platformIcon(codeOrName: string): string {
  const m = resolve(codeOrName)
  return m && m.icon ? BASE + 'ai-icons/' + m.icon : ''
}

/** 平台品牌色;未知平台用名称哈希出一个稳定颜色。 */
export function platformColor(codeOrName: string): string {
  const m = resolve(codeOrName)
  if (m) return m.color
  const s = (codeOrName || '').trim()
  let h = 0
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) % 360
  return `hsl(${h} 58% 55%)`
}

/** 平台显示名;未知平台原样返回。 */
export function platformName(codeOrName: string): string {
  return resolve(codeOrName)?.name || (codeOrName || '').trim()
}
