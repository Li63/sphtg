// The voucher's continue-chat action opens the platform itself, never a
// collected account's conversation or share URL.
const PLATFORM_CHAT_URLS: Record<string, string> = {
  doubao: 'https://www.doubao.com/chat',
  deepseek: 'https://chat.deepseek.com/',
  qianwen: 'https://www.qianwen.com/chat',
  tongyi: 'https://www.qianwen.com/chat',
  tencent_yuanbao: 'https://yuanbao.tencent.com/',
  yuanbao: 'https://yuanbao.tencent.com/',
  kimi: 'https://www.kimi.com/',
  wenxin: 'https://wenxin.baidu.com/',
  z_ai: 'https://chat.z.ai/',
  zhipu: 'https://chat.z.ai/',
  nami: 'https://bot.n.cn/',
  nano_ai: 'https://bot.n.cn/',
  chatgpt: 'https://chatgpt.com/',
  perplexity: 'https://www.perplexity.ai/',
  baidu_ai: 'https://wenxin.baidu.com/',
  douyin_ai: 'https://www.douyin.com/aisearch',
  quark_ai: 'https://www.quark.cn/',
  xunfei_xinghuo: 'https://xinghuo.xfyun.cn/',
}

export function metricPlatformChatURL(platformCode: string | null | undefined): string {
  return PLATFORM_CHAT_URLS[(platformCode || '').trim().toLowerCase()] || ''
}
