<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>应用中心与平台底价管理</h2>
        <div class="page-subtitle">严格遵守“授权与收费分开”：15 项应用中爆店码与 CRM 仅展示说明，其余按模型与规格核定底价，未定价规格拦截放行</div>
      </div>
      <div class="row">
        <button class="btn" :class="{ 'btn-soft': tab === 'ai' }" @click="tab = 'ai'">AI 模型与平台接口</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'apps' }" @click="tab = 'apps'">15 项应用配置</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'specs' }" @click="tab = 'specs'">计费规格与底价</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'geo' }" @click="tab = 'geo'">GEO 引擎桥接</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'logs' }" @click="tab = 'logs'">定价变更记录</button>
      </div>
    </div>

    <div v-if="tab === 'ai'" class="stack">
      <AIChannelsManager />
      <div class="alert alert-info">
        <strong>可插拔多平台 AI 接口中心：</strong>支持随时自由切换 <strong>阿里云百炼（DashScope）/ 火山即梦 / 可灵 / 任意 OpenAI 兼容平台 / 本地演示引擎</strong>，无需修改代码。所有 API Key 脱敏存储，留空保存不覆盖原密钥。
      </div>
      <div class="stack">
        <div v-for="p in aiProviders" :key="p.capability" class="card stack">
          <div class="card-title">
            <div>
              <strong>{{ p.label || p.capability }}</strong>
              <span class="badge badge-blue mono" style="margin-left: 8px">{{ p.capability }}</span>
            </div>
            <div class="row">
              <label style="font-size: 12px; display: flex; align-items: center; gap: 4px">
                <input type="checkbox" v-model="p.enabled" /> 启用此引擎
              </label>
              <label style="font-size: 12px; display: flex; align-items: center; gap: 4px">
                <input type="checkbox" v-model="p.fallback_to_local_demo" /> 演示环境允许本地兜底
              </label>
              <button class="btn btn-sm" :disabled="testingCap === p.capability" @click="testAiProvider(p)">
                {{ testingCap === p.capability ? '探测中...' : '测试连通性' }}
              </button>
              <button class="btn btn-primary btn-sm" @click="saveAiProvider(p)">保存配置</button>
            </div>
          </div>

          <div class="form-grid">
            <div class="form-field">
              <label>模型平台（随时可换）</label>
              <select v-model="p.provider_type" class="select" @change="applyProviderPreset(p)">
                <option value="bailian">阿里云百炼（DashScope）</option>
                <option value="jimeng">火山方舟 / 即梦（Seedance）</option>
                <option value="kling">快手可灵（Kling）</option>
                <option v-if="['video_gen', 'image_gen'].includes(p.capability)" value="qlmai">千里马 AI（qlmai.com）</option>
                <option value="openai_compat">OpenAI 兼容 / 自定义中转平台</option>
                <option value="local_demo">本地高清演示排版 / FFmpeg</option>
              </select>
            </div>
            <div class="form-field">
              <label>接口 Base URL（可填任意平台网关）</label>
              <input v-model="p.base_url" class="input mono" placeholder="https://dashscope.aliyuncs.com/api/v1" />
            </div>
            <div class="form-field">
              <label>默认模型代码（Model）</label>
              <input v-model="p.default_model" class="input mono" placeholder="如：wan2.6-t2v / wanx2.1-t2i-turbo" />
            </div>
            <div class="form-field">
              <label>API Key（留空保持不变，当前：{{ p.api_key_masked || '未配置' }}）</label>
              <input v-model="p.api_key" type="password" class="input mono" placeholder="输入新的 API Key" />
            </div>
          </div>
          <div v-if="p._testResult" class="alert" :class="p._testResult.ok ? 'alert-info' : 'alert-red'" style="margin: 0">
            {{ p._testResult.ok ? '✅' : '⚠️' }} {{ p._testResult.message }}
            <span v-if="p._testResult.latency_ms !== undefined" class="mono">（耗时 {{ p._testResult.latency_ms }}ms）</span>
          </div>
        </div>
      </div>
    </div>

    <div v-if="tab === 'apps'" class="grid-3">
      <div v-for="app in apps" :key="app.app_code" class="card">
        <div class="card-title">
          <span>{{ app.display_name }}</span>
          <span class="badge" :class="app.billable ? 'badge-red' : 'badge-gray'">
            {{ app.billable ? '可定价' : '仅说明 · 仍需授权' }}
          </span>
        </div>
        <div class="field-hint mono" style="margin-bottom: 8px">code: {{ app.app_code }}</div>
        <p style="margin: 0 0 10px; font-size: 13px; color: var(--text-secondary)">{{ app.description }}</p>
        <div class="row">
          <span class="badge badge-blue">{{ app.phase || '全量上线' }}</span>
          <span v-if="app.service_note" class="field-hint">{{ app.service_note }}</span>
        </div>
      </div>
    </div>

    <div v-if="tab === 'specs'" class="card">
      <div class="toolbar">
        <select v-model="filterApp" class="select" style="width: 220px">
          <option value="">全部应用</option>
          <option v-for="opt in specAppCodes" :key="opt" :value="opt">{{ opt }}</option>
        </select>
        <div class="spacer"></div>
        <button class="btn btn-primary" @click="saveSpecs">保存算力底价</button>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>应用</th>
              <th>服务类型</th>
              <th>模型 / 规格</th>
              <th>计费单位</th>
              <th>参考图上限</th>
              <th>状态</th>
              <th>平台底价（算力）</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="s in filteredSpecs" :key="s.id">
              <td>{{ s.app_code }}</td>
              <td>{{ s.service_type }}</td>
              <td>
                <strong>{{ s.spec_label }}</strong>
                <div class="field-hint mono">{{ s.model_code }} · {{ s.spec_key }}</div>
              </td>
              <td><span class="badge badge-blue">{{ unitLabel(s.billing_unit) }}</span></td>
              <td class="mono">{{ s.max_ref_images ?? 0 }}</td>
              <td>
                <span class="badge" :class="s.base_price_points ? 'badge-green' : 'badge-amber'">
                  {{ s.base_price_points ? '已定价' : '未定价（拦截）' }}
                </span>
              </td>
              <td style="width: 160px">
                <input v-model="s.base_price_points" class="input mono" placeholder="留空表示未定价" />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="tab === 'geo'" class="card stack">
      <div class="card-title">
        <span>平台 GEO 优化系统引擎桥接（services/geo-system）</span>
        <button class="btn btn-primary btn-sm" @click="saveGeoBridge">保存桥接配置</button>
      </div>
      <div class="alert alert-info">
        配置同域反代指向的 <code>geo-server</code>（默认 <code>http://127.0.0.1:8200</code>）与运行模式；密钥保存后自动脱敏展示。
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>GEO 引擎地址</label>
          <input v-model="geoCfg.server_url" class="input mono" placeholder="http://127.0.0.1:8200" />
        </div>
        <div class="form-field">
          <label>运行模式</label>
          <select v-model="geoCfg.mode" class="select">
            <option value="embedded_live">在线无缝内嵌（优先加载 geo-server）</option>
            <option value="builtin_demo">离线聚合演示（未启动 Docker 时使用）</option>
          </select>
        </div>
        <div class="form-field">
          <label>桥接共享密钥（留空不变，当前：{{ geoCfg.bridge_secret_masked || '未配置' }}）</label>
          <input v-model="geoCfg.bridge_secret" type="password" class="input mono" placeholder="选填 SSO 签名密钥" />
        </div>
        <div class="form-field">
          <label>默认商家租户映射前缀</label>
          <input v-model="geoCfg.tenant_prefix" class="input mono" placeholder="laike_merchant_" />
        </div>
      </div>
    </div>

    <div v-if="tab === 'logs'" class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>时间</th>
              <th>操作人</th>
              <th>项目 / 规格</th>
              <th>变更前</th>
              <th>变更后</th>
              <th>备注</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="l in logs" :key="l.id">
              <td class="mono">{{ String(l.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td>{{ l.operator_name || l.operator_username || '-' }}</td>
              <td>{{ l.app_code }} · {{ l.spec_key || l.target_key }}</td>
              <td class="mono">{{ l.old_value ?? '-' }}</td>
              <td class="mono">{{ l.new_value ?? '-' }}</td>
              <td>{{ l.remark || '-' }}</td>
            </tr>
            <tr v-if="!logs.length">
              <td colspan="6" class="empty-state">暂无变更记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import AIChannelsManager from '@/components/AIChannelsManager.vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'ai' | 'apps' | 'specs' | 'geo' | 'logs'>('ai')
const aiProviders = ref<any[]>([])
const testingCap = ref('')
const apps = ref<any[]>([])
const specs = ref<any[]>([])
const logs = ref<any[]>([])
const filterApp = ref('')
const geoCfg = reactive<any>({
  server_url: 'http://127.0.0.1:8200',
  mode: 'embedded_live',
  bridge_secret: '',
  bridge_secret_masked: '',
  tenant_prefix: 'laike_merchant_',
})

const specAppCodes = computed(() => Array.from(new Set(specs.value.map((s) => s.app_code).filter(Boolean))))

const filteredSpecs = computed(() =>
  filterApp.value ? specs.value.filter((s) => s.app_code === filterApp.value) : specs.value,
)

function unitLabel(u: string) {
  const m: Record<string, string> = { call: '按次', second: '按秒', image: '按张', item: '按条' }
  return m[u] || u
}

function applyProviderPreset(p: any) {
  if (p.provider_type === 'qlmai') {
    const defaultUrls = ['https://dashscope.aliyuncs.com/api/v1', 'https://ark.cn-beijing.volces.com/api/v3', 'https://api.klingai.com/v1', 'https://api.openai.com/v1']
    const defaultModels = ['wan2.6-t2v', 'wanx2.1-t2i-turbo', 'qwen3-tts-flash', 'seedance-2.0-pro', 'seedream-4.0', 'kling-v2-master', 'gpt-image-1', 'dall-e-3', 'sora-2', 'local_demo']
    if (!String(p.base_url || '').trim() || defaultUrls.includes(String(p.base_url).trim().replace(/\/+$/, ''))) {
      p.base_url = 'https://www.qlmai.com/api/open/v1'
    }
    if (!String(p.default_model || '').trim() || defaultModels.includes(String(p.default_model).trim())) {
      if (p.capability === 'video_gen') p.default_model = 'h3-video'
      else if (p.capability === 'image_gen') p.default_model = 'img-2'
    }
  } else if (p.provider_type === 'bailian') {
    p.base_url = 'https://dashscope.aliyuncs.com/api/v1'
    if (p.capability === 'video_gen') p.default_model = 'wan2.6-t2v'
    else if (p.capability === 'image_gen') p.default_model = 'wanx2.1-t2i-turbo'
    else p.default_model = 'qwen3-tts-flash'
  } else if (p.provider_type === 'jimeng') {
    p.base_url = 'https://ark.cn-beijing.volces.com/api/v3'
    if (p.capability === 'video_gen') p.default_model = 'seedance-2.0-pro'
    else if (p.capability === 'image_gen') p.default_model = 'seedream-4.0'
  } else if (p.provider_type === 'kling') {
    p.base_url = 'https://api.klingai.com/v1'
    if (p.capability === 'video_gen') p.default_model = 'kling-v2-master'
  } else if (p.provider_type === 'openai_compat') {
    if (!p.base_url) p.base_url = 'https://api.openai.com/v1'
  }
}

async function saveAiProvider(p: any) {
  try {
    const res = await api.put(`/api/v1/admin/ai-providers/${p.capability}`, {
      provider_type: p.provider_type,
      base_url: p.base_url,
      default_model: p.default_model,
      api_key: p.api_key || undefined,
      enabled: Boolean(p.enabled),
      fallback_to_local_demo: Boolean(p.fallback_to_local_demo),
    })
    Object.assign(p, res, { api_key: '' })
    pushToast(`${p.label || p.capability} 平台配置已保存并脱敏存储`, 'success')
  } catch (e: any) {
    pushToast(e.message || '保存 AI 接口配置失败', 'error')
  }
}

async function testAiProvider(p: any) {
  testingCap.value = p.capability
  try {
    const res = await api.post(`/api/v1/admin/ai-providers/${p.capability}/test`, {})
    p._testResult = res
    pushToast(res.ok ? '连通性校验通过' : `探测反馈：${res.message}`, res.ok ? 'success' : 'warn')
  } catch (e: any) {
    p._testResult = { ok: false, message: e.message || '探测失败' }
    pushToast(e.message || '连通性测试失败', 'error')
  } finally {
    testingCap.value = ''
  }
}

async function loadAll() {
  const [aRes, sRes, lRes] = await Promise.all([
    api.get('/api/v1/admin/apps'),
    api.get('/api/v1/admin/pricing/specs'),
    api.get('/api/v1/admin/pricing/logs'),
  ])
  apps.value = Array.isArray(aRes) ? aRes : aRes?.items || []
  specs.value = (Array.isArray(sRes) ? sRes : sRes?.items || []).map((x: any) => ({ ...x }))
  logs.value = Array.isArray(lRes) ? lRes : lRes?.items || []
  try {
    const pRes = await api.get('/api/v1/admin/ai-providers')
    aiProviders.value = (Array.isArray(pRes) ? pRes : pRes?.items || []).map((x: any) => ({ ...x, api_key: '', _testResult: null }))
  } catch {
    // fallback if backend not yet restarted
  }
  try {
    const gRes = await api.get('/api/v1/admin/geo-bridge/config')
    Object.assign(geoCfg, gRes || {}, { bridge_secret: '' })
  } catch {
    // 后端第 4 包未部署前保持默认值
  }
}

async function saveSpecs() {
  try {
    await api.put('/api/v1/admin/pricing/specs/batch', {
      items: specs.value.map((s) => ({
        id: s.id,
        base_price_points: s.base_price_points === '' ? null : s.base_price_points,
      })),
    })
    pushToast('平台算力底价已保存并记入变更记录', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存底价失败', 'error')
  }
}

async function saveGeoBridge() {
  try {
    await api.put('/api/v1/admin/geo-bridge/config', {
      server_url: geoCfg.server_url,
      mode: geoCfg.mode,
      tenant_prefix: geoCfg.tenant_prefix,
      bridge_secret: geoCfg.bridge_secret || undefined,
    })
    pushToast('平台 GEO 桥接配置已保存', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存 GEO 桥接配置失败', 'error')
  }
}

onMounted(loadAll)
</script>
