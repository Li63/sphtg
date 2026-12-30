import assert from 'node:assert/strict'
import test from 'node:test'

// @ts-expect-error Node's built-in TypeScript runner requires the source extension.
import { metricPlatformChatURL } from './metricPlatformChat.ts'

test('opens official chat pages independently of collected share links', () => {
  const currentPlatforms = {
    doubao: 'https://www.doubao.com/chat',
    deepseek: 'https://chat.deepseek.com/',
    qianwen: 'https://www.qianwen.com/chat',
    tencent_yuanbao: 'https://yuanbao.tencent.com/',
    kimi: 'https://www.kimi.com/',
    wenxin: 'https://wenxin.baidu.com/',
    z_ai: 'https://chat.z.ai/',
    nano_ai: 'https://bot.n.cn/',
    baidu_ai: 'https://wenxin.baidu.com/',
    douyin_ai: 'https://www.douyin.com/aisearch',
    quark_ai: 'https://www.quark.cn/',
    xunfei_xinghuo: 'https://xinghuo.xfyun.cn/',
  }
  for (const [code, url] of Object.entries(currentPlatforms)) {
    assert.equal(metricPlatformChatURL(code), url, code)
  }
  assert.equal(metricPlatformChatURL('DeepSeek'), currentPlatforms.deepseek)
})

test('does not build a destination from unrecognized platform data', () => {
  assert.equal(metricPlatformChatURL(''), '')
  assert.equal(metricPlatformChatURL('https://evil.example'), '')
})
