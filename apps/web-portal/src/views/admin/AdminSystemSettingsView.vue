<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>总后台 · 平台系统设置</h2>
        <div class="page-subtitle">统一管理平台正式 API 域名、文件存储（本地/阿里云 OSS）、平台公共小程序及腾讯广告开放平台凭据；所有 AI 大模型与基础设施均由平台统一提供，商家零门槛开箱即用</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" :disabled="loading" @click="loadSettings">刷新配置</button>
        <button class="btn btn-primary btn-sm" :disabled="saving" @click="saveSettings">
          {{ saving ? '保存中...' : '保存全部平台配置' }}
        </button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'site' }" @click="tab = 'site'">1. 服务器与站点域名</button>
      <button class="tab-btn" :class="{ active: tab === 'storage' }" @click="tab = 'storage'">2. 存储配置（本地 / 阿里云 OSS）</button>
      <button class="tab-btn" :class="{ active: tab === 'public_miniapp' }" @click="tab = 'public_miniapp'">3. 平台公共小程序</button>
      <button class="tab-btn" :class="{ active: tab === 'tencent_ad' }" @click="tab = 'tencent_ad'">4. 腾讯广告开放平台</button>
      <button class="tab-btn" :class="{ active: tab === 'media_parser' }" @click="tab = 'media_parser'">5. 自媒体解析兜底</button>
    </div>

    <!-- 1. 服务器与基础信息 -->
    <div v-if="tab === 'site'" class="card stack">
      <div class="card-title">服务器与对外正式 API 域名（自动下发给全部商家小程序包）</div>
      <div class="alert alert-info">
        微信正式环境要求小程序请求的后端域名必须为 <strong>已备案 HTTPS 域名</strong>。此处填好后，全平台商家点击「下载小程序代码包」或使用「平台公共小程序」时将自动带入该地址，无需商家逐一配置。
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>平台对外 API 正式域名（HTTPS）</label>
          <input v-model="form.site.api_base_url" class="input mono" placeholder="https://api.your-domain.com" />
        </div>
        <div class="form-field">
          <label>平台站点名称</label>
          <input v-model="form.site.site_name" class="input" placeholder="来客营销伴侣" />
        </div>
        <div class="form-field">
          <label>平台 Logo 地址（可选）</label>
          <input v-model="form.site.logo_url" class="input mono" placeholder="https://... 或 /media/..." />
        </div>
        <div class="form-field">
          <label>ICP 备案号（可选）</label>
          <input v-model="form.site.icp_number" class="input" placeholder="京ICP备xxxxxxxx号-1" />
        </div>
        <div class="form-field">
          <label>商家算力低余额默认提醒阈值（点数）</label>
          <input v-model="form.site.low_credit_alert_points" class="input mono" placeholder="50.00" />
        </div>
        <div class="form-field">
          <label>自助注册开关</label>
          <label class="row" style="gap: 8px; padding-top: 8px; font-weight: 400">
            <input type="checkbox" v-model="form.site.allow_self_register" />
            <span>允许新商家在前台自助注册（关闭时仅总后台/代理开户）</span>
          </label>
        </div>
      </div>
    </div>

    <!-- 2. 存储配置 -->
    <div v-if="tab === 'storage'" class="card stack">
      <div class="card-title">文件存储方式（本地磁盘 / 阿里云 OSS 二选一）</div>
      <div class="row" style="gap: 12px">
        <label class="radio-card" :class="{ active: form.storage.mode === 'local' }">
          <input type="radio" value="local" v-model="form.storage.mode" />
          <div>
            <strong>本地服务器存储（默认 · 零额外费用）</strong>
            <div class="field-hint">视频、详情长图、素材直接保存在本机磁盘，适合单机部署与快速上线</div>
          </div>
        </label>
        <label class="radio-card" :class="{ active: form.storage.mode === 'oss' }">
          <input type="radio" value="oss" v-model="form.storage.mode" />
          <div>
            <strong>阿里云 OSS 对象存储（大规模高并发推荐）</strong>
            <div class="field-hint">搭配 CDN 加速全国小程序图片/视频秒开，减轻业务服务器带宽压力</div>
          </div>
        </label>
      </div>

      <template v-if="form.storage.mode === 'oss'">
        <div class="alert alert-info">
          {{ corsTip || '若开启阿里云 OSS，请在 Bucket 权限管理 → 跨域设置（CORS）中放行 GET / POST / PUT / HEAD 及本平台 HTTPS 域名。' }}
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>OSS Endpoint（地域节点）</label>
            <input v-model="form.storage.oss_endpoint" class="input mono" placeholder="https://oss-cn-hangzhou.aliyuncs.com" />
          </div>
          <div class="form-field">
            <label>Bucket 名称</label>
            <input v-model="form.storage.oss_bucket" class="input mono" placeholder="laike-media-prod" />
          </div>
          <div class="form-field">
            <label>AccessKey ID</label>
            <input v-model="form.storage.oss_access_key_id" class="input mono" placeholder="LTAI5t..." />
          </div>
          <div class="form-field">
            <label>AccessKey Secret（已保存：{{ masked.oss_secret || '未配置' }}，留空不修改）</label>
            <input v-model="form.storage.oss_access_key_secret" type="password" class="input mono" placeholder="留空保留已保存密钥" />
          </div>
          <div class="form-field full">
            <label>OSS 公网访问域名 / CDN 加速域名（HTTPS）</label>
            <input v-model="form.storage.oss_public_domain" class="input mono" placeholder="https://cdn.your-domain.com" />
          </div>
        </div>
      </template>
    </div>

    <!-- 3. 平台公共小程序 -->
    <div v-if="tab === 'public_miniapp'" class="card stack">
      <div class="card-title">平台公共团购小程序（供无自有小程序的中小商家零门槛开店）</div>
      <div class="alert alert-info">
        开启后，没有自己注册小程序的商家可以直接在「店铺设计」选择<strong>【使用平台公共小程序】</strong>，系统自动为其生成专属店铺入口路径（如 <code>pages/index/index?merchant_id=1</code>）与推广码，免认证免上传立即可用。
      </div>
      <div class="form-grid">
        <div class="form-field full">
          <label class="row" style="gap: 8px; font-weight: 600">
            <input type="checkbox" v-model="form.public_miniapp.enabled" />
            <span>启用平台公共小程序模式（推荐开启）</span>
          </label>
        </div>
        <div class="form-field">
          <label>公共小程序展示名称</label>
          <input v-model="form.public_miniapp.name" class="input" placeholder="来客同城团购" />
        </div>
        <div class="form-field">
          <label>公共小程序 AppID</label>
          <input v-model="form.public_miniapp.app_id" class="input mono" placeholder="wx..." />
        </div>
        <div class="form-field">
          <label>公共小程序 AppSecret（已保存：{{ masked.miniapp_secret || '未配置' }}，留空不修改）</label>
          <input v-model="form.public_miniapp.app_secret" type="password" class="input mono" placeholder="仅存于服务端，绝不下发给商家或代码包" />
        </div>
        <div class="form-field">
          <label>多店路由入口路径模板</label>
          <input v-model="form.public_miniapp.entry_path_template" class="input mono" placeholder="pages/index/index?merchant_id={merchant_id}" />
        </div>
        <div class="form-field full">
          <label>平台公共小程序码图片 URL（可选，用于商家端展示）</label>
          <input v-model="form.public_miniapp.qr_code_url" class="input mono" placeholder="https://... 或 /media/..." />
        </div>
      </div>
    </div>

    <!-- 4. 腾讯广告开放平台 -->
    <div v-if="tab === 'tencent_ad'" class="card stack">
      <div class="card-title">腾讯广告开放平台应用凭据（可选 · 用于朋友圈广告一键 OAuth 同步）</div>
      <div class="alert alert-info">
        <strong>不填也能正常跑业务：</strong>商家在「地图获客」抓到的周边商家手机号依然可以一键导出腾讯广告 4 种标准加密人群包（MD5/SHA256），手动上传腾讯广告后台投放朋友圈。<br />
        <strong>填了升级体验：</strong>审核通过后填入 Client ID / Secret，即可开启广告主账号 OAuth 一键授权与人群包自动回传。
      </div>
      <div class="form-grid">
        <div class="form-field full">
          <label class="row" style="gap: 8px; font-weight: 600">
            <input type="checkbox" v-model="form.tencent_ad.enabled" />
            <span>启用腾讯广告开放平台直连模式</span>
          </label>
        </div>
        <div class="form-field">
          <label>腾讯广告开放平台 Client ID</label>
          <input v-model="form.tencent_ad.client_id" class="input mono" placeholder="如：1112345678" />
        </div>
        <div class="form-field">
          <label>Client Secret（已保存：{{ masked.tencent_secret || '未配置' }}，留空不修改）</label>
          <input v-model="form.tencent_ad.client_secret" type="password" class="input mono" placeholder="留空保留已保存密钥" />
        </div>
        <div class="form-field full">
          <label>OAuth 授权回调地址（HTTPS）</label>
          <input v-model="form.tencent_ad.callback_url" class="input mono" placeholder="https://api.your-domain.com/api/v1/oauth/tencent-ad/callback" />
        </div>
      </div>
    </div>

    <div v-if="tab === 'media_parser'" class="card stack">
      <div class="card-title">自媒体链接解析 · 本地多引擎</div>
      <p class="field-hint">依次尝试 HTTP、yt-dlp 和本机浏览器，主素材成功保存才算完成。遇到验证码或强制登录立即停止，商家可上传本地素材继续。</p>
      <div class="row" style="flex-wrap: wrap"><span v-for="(engine, key) in parserStatus" :key="key" class="badge" :class="engine.available ? 'badge-green' : 'badge-gray'">{{ engineNames[key] || key }}：{{ engine.available ? '已就绪' : '未检测到' }}</span><button class="btn btn-sm" @click="loadParserStatus">重新检测</button></div>
      <div class="row" style="flex-wrap: wrap"><label><input v-model="form.media_parser.http_enabled" type="checkbox" /> HTTP 平台解析</label><label><input v-model="form.media_parser.yt_dlp_enabled" type="checkbox" /> yt-dlp 本地下载</label><label><input v-model="form.media_parser.browser_enabled" type="checkbox" /> 本机 Chrome / Edge</label></div>
      <label class="form-field">显式代理（可选）<input v-model="form.media_parser.proxy_url" class="input" type="url" placeholder="留空直接连接；填写管理员自有 HTTP(S) 代理地址" /></label>
      <div class="form-grid"><label v-for="platform in cookiePlatforms" :key="platform.key" class="form-field">{{ platform.label }}自有账号 Cookie（{{ cookiesConfigured[platform.key] ? '已保存，不回显' : '未配置' }}）<input v-model="form.media_parser.cookies[platform.key]" type="password" class="input" autocomplete="new-password" placeholder="可选，留空保留；仅发送给对应平台" /><span><input v-model="form.media_parser.clear_cookies" type="checkbox" :value="platform.key" /> 清空已保存 Cookie</span></label></div>
      <div class="row" style="flex-wrap: wrap"><input v-model="parserTestUrl" class="input" style="flex: 1" aria-label="诊断分享链接" placeholder="粘贴公开分享链接进行诊断（请先保存配置）" /><button class="btn" :disabled="parserTesting || !parserTestUrl.trim()" @click="testParser">{{ parserTesting ? '正在逐级解析并检查落盘…' : '一键解析诊断测试' }}</button></div>
      <div v-if="parserDiagnosis" role="status"><strong>{{ parserDiagnosis.status === 'full_success' ? '主素材解析与落盘成功' : parserDiagnosis.next_action || '未取得主素材' }}</strong><p class="field-hint">诊断编号：{{ parserDiagnosis.trace_id }} · 临时文件已清理，不进入商家素材库</p><ul><li v-for="(attempt, index) in parserDiagnosis.attempts || []" :key="index">{{ engineNames[attempt.engine] || attempt.engine }}：{{ attempt.status === 'full_success' ? '成功' : attempt.status === 'needs_user_action' ? '需要自行验证或登录' : '未取得完整素材' }}</li></ul></div>
      <details><summary>可选第三方商业接口（默认关闭）</summary>
      <p class="field-hint">本地引擎未取得完整素材时，可调用显式开启的商业接口。外部服务按供应商规则计费。</p>
      <label class="row"><input v-model="form.media_parser.enabled" type="checkbox" /> 启用二级解析通道</label>
      <div class="form-grid">
        <label class="form-field">解析供应商<select v-model="form.media_parser.provider" class="select"><option value="tikhub">TikHub</option><option value="jizhile">极致了</option><option value="custom_json">自定义 JSON 接口</option></select></label>
        <label class="form-field">接口完整地址<input v-model="form.media_parser.base_url" class="input mono" type="url" placeholder="https://parser.example.com/parse" /></label>
        <label class="form-field">API Key（已保存：{{ masked.parser_key || '未配置' }}）<input v-model="form.media_parser.api_key" type="password" class="input" autocomplete="new-password" placeholder="留空保留密钥；更换地址需重新输入" /></label>
        <label class="form-field">请求超时（秒）<input v-model.number="form.media_parser.timeout_sec" type="number" min="1" max="120" class="input" /></label>
      </div>
      <p class="field-hint">自定义接口接收 POST {url, platform}，返回 video_url / cover_url / image_urls / title / copy_text；供应商专用接口请填写对应的完整 HTTPS 地址。</p>
      </details>
    </div>

    <div class="row" style="justify-content: flex-end; gap: 10px">
      <span class="field-hint mono" v-if="updatedAt">上次更新：{{ String(updatedAt).slice(0, 19).replace('T', ' ') }}</span>
      <button class="btn btn-primary" :disabled="saving" @click="saveSettings">
        {{ saving ? '保存中...' : '保存平台系统设置' }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'site' | 'storage' | 'public_miniapp' | 'tencent_ad' | 'media_parser'>('site')
const loading = ref(false)
const saving = ref(false)
const updatedAt = ref('')
const corsTip = ref('')
const parserStatus = ref<Record<string, any>>({}), parserTestUrl = ref(''), parserTesting = ref(false), parserDiagnosis = ref<any>(null)
const engineNames: Record<string, string> = { http: 'HTTP', yt_dlp: 'yt-dlp', ffmpeg: 'FFmpeg', browser: 'Chrome / Edge', commercial: '商业接口' }
const cookiePlatforms = [{ key: 'douyin', label: '抖音' }, { key: 'xiaohongshu', label: '小红书' }, { key: 'kuaishou', label: '快手' }, { key: 'bilibili', label: 'B 站' }]
const cookiesConfigured = ref<Record<string, boolean>>({})
async function loadParserStatus() { try { parserStatus.value = await api.get('/api/v1/admin/media-parser/status') } catch { pushToast('本地引擎状态读取失败', 'warn') } }
async function testParser() {
  if (parserTesting.value) return
  parserTesting.value = true
  try { parserDiagnosis.value = await api.post('/api/v1/admin/media-parser/test', { source_url: parserTestUrl.value }) }
  catch (cause: any) { pushToast(cause.message || '诊断失败，请检查链接', 'error') }
  finally { parserTesting.value = false }
}

const masked = reactive({
  oss_secret: '',
  miniapp_secret: '',
  tencent_secret: '',
  parser_key: '',
})

const form = reactive({
  media_parser: { enabled: false, provider: 'custom_json', base_url: '', api_key: '', timeout_sec: 20,
    http_enabled: true, yt_dlp_enabled: true, browser_enabled: true, proxy_url: '', cookies: {} as Record<string, string>, clear_cookies: [] as string[] },
  site: {
    site_name: '来客营销伴侣',
    logo_url: '',
    icp_number: '',
    api_base_url: 'http://127.0.0.1:8000',
    allow_self_register: false,
    low_credit_alert_points: '50.00',
  },
  storage: {
    mode: 'local' as 'local' | 'oss',
    oss_endpoint: '',
    oss_bucket: '',
    oss_access_key_id: '',
    oss_access_key_secret: '',
    oss_public_domain: '',
  },
  public_miniapp: {
    enabled: true,
    name: '来客同城团购（平台公共版）',
    app_id: '',
    app_secret: '',
    qr_code_url: '',
    entry_path_template: 'pages/index/index?merchant_id={merchant_id}',
  },
  tencent_ad: {
    enabled: false,
    client_id: '',
    client_secret: '',
    callback_url: '',
  },
})

function hydrate(data: any) {
  if (!data) return
  if (data.media_parser) {
    for (const key of ['enabled', 'provider', 'base_url', 'timeout_sec', 'http_enabled', 'yt_dlp_enabled', 'browser_enabled', 'proxy_url'] as const) {
      if (data.media_parser[key] !== undefined) (form.media_parser as any)[key] = data.media_parser[key]
    }
    form.media_parser.api_key = ''
    form.media_parser.cookies = {}; form.media_parser.clear_cookies = []
    cookiesConfigured.value = data.media_parser.cookies_configured || {}
    masked.parser_key = data.media_parser.api_key_masked || ''
  }
  if (data.site) Object.assign(form.site, data.site)
  if (data.storage) {
    form.storage.mode = data.storage.mode === 'oss' ? 'oss' : 'local'
    form.storage.oss_endpoint = data.storage.oss_endpoint || ''
    form.storage.oss_bucket = data.storage.oss_bucket || ''
    form.storage.oss_access_key_id = data.storage.oss_access_key_id || ''
    form.storage.oss_public_domain = data.storage.oss_public_domain || ''
    form.storage.oss_access_key_secret = ''
    masked.oss_secret = data.storage.oss_access_key_secret_masked || ''
    corsTip.value = data.storage.cors_tip || ''
  }
  if (data.public_miniapp) {
    form.public_miniapp.enabled = data.public_miniapp.enabled !== false
    form.public_miniapp.name = data.public_miniapp.name || ''
    form.public_miniapp.app_id = data.public_miniapp.app_id || ''
    form.public_miniapp.qr_code_url = data.public_miniapp.qr_code_url || ''
    form.public_miniapp.entry_path_template = data.public_miniapp.entry_path_template || 'pages/index/index?merchant_id={merchant_id}'
    form.public_miniapp.app_secret = ''
    masked.miniapp_secret = data.public_miniapp.app_secret_masked || ''
  }
  if (data.tencent_ad) {
    form.tencent_ad.enabled = Boolean(data.tencent_ad.enabled)
    form.tencent_ad.client_id = data.tencent_ad.client_id || ''
    form.tencent_ad.callback_url = data.tencent_ad.callback_url || ''
    form.tencent_ad.client_secret = ''
    masked.tencent_secret = data.tencent_ad.client_secret_masked || ''
  }
  updatedAt.value = data.updated_at || ''
}

async function loadSettings() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/admin/system-settings')
    hydrate(res)
    await loadParserStatus()
  } catch (e: any) {
    pushToast(e.message || '加载平台系统设置失败', 'error')
  } finally {
    loading.value = false
  }
}

async function saveSettings() {
  if (saving.value) return
  saving.value = true
  try {
    const payload: any = {
      media_parser: { enabled: form.media_parser.enabled, provider: form.media_parser.provider,
        base_url: form.media_parser.base_url, timeout_sec: form.media_parser.timeout_sec,
        http_enabled: form.media_parser.http_enabled, yt_dlp_enabled: form.media_parser.yt_dlp_enabled,
        browser_enabled: form.media_parser.browser_enabled, proxy_url: form.media_parser.proxy_url,
        cookies: { ...form.media_parser.cookies }, clear_cookies: [...form.media_parser.clear_cookies] },
      site: { ...form.site },
      storage: {
        mode: form.storage.mode,
        oss_endpoint: form.storage.oss_endpoint,
        oss_bucket: form.storage.oss_bucket,
        oss_access_key_id: form.storage.oss_access_key_id,
        oss_public_domain: form.storage.oss_public_domain,
      },
      public_miniapp: {
        enabled: form.public_miniapp.enabled,
        name: form.public_miniapp.name,
        app_id: form.public_miniapp.app_id,
        qr_code_url: form.public_miniapp.qr_code_url,
        entry_path_template: form.public_miniapp.entry_path_template,
      },
      tencent_ad: {
        enabled: form.tencent_ad.enabled,
        client_id: form.tencent_ad.client_id,
        callback_url: form.tencent_ad.callback_url,
      },
    }
    if (form.storage.oss_access_key_secret.trim()) {
      payload.storage.oss_access_key_secret = form.storage.oss_access_key_secret.trim()
    }
    if (form.media_parser.api_key.trim()) payload.media_parser.api_key = form.media_parser.api_key.trim()
    if (form.public_miniapp.app_secret.trim()) {
      payload.public_miniapp.app_secret = form.public_miniapp.app_secret.trim()
    }
    if (form.tencent_ad.client_secret.trim()) {
      payload.tencent_ad.client_secret = form.tencent_ad.client_secret.trim()
    }
    const res = await api.put('/api/v1/admin/system-settings', payload)
    hydrate(res)
    pushToast('平台系统设置已保存，已自动下发至全平台商家小程序配置', 'success')
  } catch (e: any) {
    pushToast(e.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

onMounted(loadSettings)
</script>

<style scoped>
.radio-card {
  flex: 1;
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--border-color);
  background: var(--bg-subtle);
  cursor: pointer;
}
.radio-card.active {
  border-color: var(--brand-red);
  background: var(--brand-red-soft);
}
</style>
