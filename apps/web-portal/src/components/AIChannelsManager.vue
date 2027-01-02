<template>
  <section class="card stack" aria-labelledby="ai-channels-title">
    <div class="card-title channel-heading">
      <div><h3 id="ai-channels-title">AI 大模型多通道管理（自由增删）</h3><p class="field-hint">独立管理供应商与上架模型；商户可跨通道选择，默认通道用于未指定模型的请求。</p></div>
      <button class="btn btn-primary" @click="addChannel">+ 新增 AI 通道</button>
    </div>
    <div class="row"><label for="channel-filter">筛选能力</label><select id="channel-filter" v-model="filter" class="select"><option value="">全部能力</option><option v-for="(label, key) in capabilities" :key="key" :value="key">{{ label }}</option></select><button class="btn" :disabled="loading" @click="loadChannels">刷新</button></div>
    <p v-if="loading" role="status">正在加载通道…</p>
    <p v-else-if="!channels.length" class="field-hint">尚未新增独立通道。可继续使用下方原有供应商配置。</p>
    <article v-for="row in visibleChannels" :key="row.localId" class="channel-card stack" :aria-label="row.name">
      <div class="channel-heading channel-summary">
        <div class="row"><strong>{{ row.name || '新通道' }}</strong><span class="badge badge-blue">{{ capabilities[row.capability] || row.capability }}</span><span class="field-hint">{{ presets[row.provider_type]?.label }}</span><span class="badge" :class="row.enabled ? 'badge-green' : 'badge-gray'">{{ row.enabled ? '启用' : '停用' }}</span><span v-if="row.is_default" class="badge badge-blue">默认</span><span class="field-hint">已上架 {{ listedCount(row) }} / 共 {{ row.models_json.length }} 个模型</span></div>
        <div class="row"><button class="btn btn-sm" :disabled="row.busy" @click="channelAction(row, 'test')">测试连通</button><button class="btn btn-sm" :aria-expanded="row.expanded" :aria-controls="`channel-${row.localId}`" @click="toggleChannel(row)">{{ row.expanded ? '收起配置' : '展开配置' }}</button><button class="btn btn-sm" :disabled="row.busy" @click="deleteChannel(row)">删除</button></div>
      </div>
      <fieldset v-if="row.expanded" :id="`channel-${row.localId}`" :disabled="row.busy" class="channel-fields">
        <div class="form-grid">
          <label class="form-field">通道名称<input v-model="row.name" class="input" maxlength="100" /></label>
          <label class="form-field">能力<select v-model="row.capability" class="select" @change="applyCapability(row)"><option v-for="(label, key) in capabilities" :key="key" :value="key">{{ label }}</option></select></label>
          <label class="form-field">供应商<select v-model="row.provider_type" class="select" @change="applyPreset(row)"><option v-for="(preset, key) in presets" :key="key" :value="key">{{ preset.label }}</option></select></label>
          <label class="form-field">服务地址<input v-model="row.base_url" type="url" class="input mono" /></label>
          <label class="form-field">API Key <span class="field-hint">{{ row.has_api_key ? `已保存 ${row.api_key_masked}，留空保留` : '尚未配置' }}</span><input v-model="row.api_key" type="password" autocomplete="new-password" class="input" placeholder="输入新密钥，保存后不回显" /></label>
          <label class="form-field">自定义请求头（JSON）<textarea v-model="row.headersText" class="textarea mono" rows="2" placeholder='{"X-Region":"cn"}'></textarea></label>
        </div>
        <div class="row channel-switches"><label><input v-model="row.enabled" type="checkbox" /> 启用通道</label><label><input v-model="row.is_default" type="checkbox" :disabled="!row.enabled" /> 设为该能力默认</label><label><input v-model="row.fallback_to_local_demo" type="checkbox" /> 演示环境允许本地兜底</label></div>
        <div class="channel-heading model-summary"><strong>模型管理（已上架 {{ listedCount(row) }} / 共 {{ row.models_json.length }} 个）</strong>
          <div class="row"><input v-model="row.search" class="input model-search" aria-label="搜索模型" placeholder="搜索模型代码或名称" /><label><input v-model="row.onlyEnabled" type="checkbox" /> 仅看已上架</label><button class="btn btn-sm" @click="setAllModels(row, true)">全选筛选结果</button><button class="btn btn-sm" @click="setAllModels(row, false)">取消筛选结果</button><button class="btn btn-sm" :aria-expanded="row.modelsExpanded" :aria-controls="`models-${row.localId}`" @click="row.modelsExpanded = !row.modelsExpanded">{{ row.modelsExpanded ? '收起模型列表' : '展开模型列表' }}</button></div>
        </div>
        <div class="row"><button class="btn btn-sm" @click="addModel(row)">+ 手动添加模型</button><button class="btn btn-sm" @click="channelAction(row, 'sync-models')">一键同步远程模型目录</button></div>
        <p v-if="!row.models_json.length" class="field-hint">请同步目录或手动添加模型；勾选上架后商户才可选择。</p>
        <div v-if="row.modelsExpanded" :id="`models-${row.localId}`" class="model-list">
        <p v-if="row.models_json.length && !filteredModels(row).length" class="field-hint">没有匹配的模型，请调整筛选条件。</p>
        <div v-for="(model, index) in filteredModels(row)" :key="index" class="model-row">
          <label><input v-model="model.enabled" type="checkbox" /> 上架</label>
          <label>模型代码<input v-model="model.id" class="input mono" placeholder="如 img-2 / 上游模型 ID" /></label>
          <label>显示名称<input v-model="model.label" class="input" /></label>
          <label>比例<input :value="(model.ratios || []).join(', ')" class="input" placeholder="9:16, 1:1" @change="setOptions(model, 'ratios', $event)" /></label>
          <label>分辨率<input :value="(model.resolutions || []).join(', ')" class="input" placeholder="720p, 1080p" @change="setOptions(model, 'resolutions', $event)" /></label>
          <label>单段秒数<input :value="(model.durations || []).join(', ')" class="input" placeholder="5, 10" @change="setOptions(model, 'durations', $event)" /></label>
          <label>提示词上限<input v-model.number="model.prompt_max" type="number" min="1" class="input" placeholder="不限" /></label>
          <label>平台底价（积分）<input v-model="model.base_price_points" type="number" min="0.01" step="0.01" class="input" placeholder="留空继承默认底价" /></label>
          <label>计费单位<select v-model="model.billing_unit" class="select"><option value="">继承能力默认</option><option v-for="unit in billingUnits(row.capability)" :key="unit.value" :value="unit.value">{{ unit.label }}</option></select></label>
          <button class="btn btn-sm" :aria-label="`删除模型 ${model.id || index + 1}`" @click="row.models_json.splice(row.models_json.indexOf(model), 1)">移除</button>
        </div>
        </div>
        <label class="form-field">默认模型<select v-model="row.default_model" class="select"><option value="">首个上架模型</option><option v-for="model in row.models_json.filter((item: any) => item.enabled && item.id)" :key="model.id" :value="model.id">{{ model.label || model.id }}</option></select></label>
        <div class="row"><button class="btn btn-primary" @click="saveChannel(row)">保存通道</button><button class="btn" @click="channelAction(row, 'test')">测试连通（0 积分）</button></div>
      </fieldset>
      <p v-if="row.message" role="status" :class="row.error ? 'channel-error' : 'field-hint'">{{ row.message }}</p>
    </article>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const capabilities: Record<string, string> = { video_gen: '视频生成', image_gen: '图片生成', llm_tts: '大语言模型与语音', asr: '语音转文字 (asr)' }
const presets: Record<string, { label: string; url: string }> = {
  joojo: { label: 'Joojo (xbf.joojo.cn)', url: 'https://xbf.joojo.cn/v1' },
  qlmai: { label: '千里马 AI (qlmai.com)', url: 'https://www.qlmai.com/api/open/v1' },
  bailian: { label: '阿里云百炼', url: 'https://dashscope.aliyuncs.com/api/v1' },
  kling: { label: '可灵 Kling', url: 'https://api.klingai.com/v1' },
  jimeng: { label: '火山即梦', url: 'https://ark.cn-beijing.volces.com/api/v3' },
  openai_compat: { label: 'OpenAI 兼容', url: 'https://api.openai.com/v1' },
  local_demo: { label: '本地演示', url: 'https://demo.example.com' },
}
const channels = ref<any[]>([])
const filter = ref('')
const loading = ref(false)
let localId = 0
const visibleChannels = computed(() => channels.value.filter(row => !filter.value || row.capability === filter.value))
function editor(row: any) { return { ...row, localId: ++localId, api_key: '', headersText: JSON.stringify(row.extra_headers || {}, null, 2), busy: false, message: '', error: false, expanded: false, modelsExpanded: false, search: '', onlyEnabled: false } }
function toggleChannel(row: any) { const expand = !row.expanded; for (const item of channels.value) item.expanded = false; row.expanded = expand }
function listedCount(row: any) { return row.models_json.filter((m: any) => m.enabled).length }
function filteredModels(row: any) { const term = row.search.trim().toLowerCase(); return row.models_json.filter((m: any) => (!row.onlyEnabled || m.enabled) && (!term || `${m.id} ${m.label || ''}`.toLowerCase().includes(term))) }
function setAllModels(row: any, enabled: boolean) { for (const model of filteredModels(row)) model.enabled = enabled }
function editorState(row: any) { return { localId: row.localId, expanded: row.expanded, modelsExpanded: row.modelsExpanded, search: row.search, onlyEnabled: row.onlyEnabled } }
function addChannel() {
  const row = editor({ name: '新 AI 通道', capability: filter.value || 'video_gen', provider_type: 'joojo', base_url: presets.joojo.url, models_json: [], default_model: '', enabled: true, is_default: false, fallback_to_local_demo: false })
  applyCapability(row)
  channels.value.unshift(row)
  toggleChannel(channels.value[0])
}
function applyCapability(row: any) { if (row.capability === 'asr' && !row.id) { row.provider_type = 'bailian'; row.base_url = presets.bailian.url; row.default_model = 'qwen3-asr-flash-filetrans'; row.models_json = [{ id: row.default_model, label: '千问语音转文字', enabled: true }] } }
function applyPreset(row: any) { row.base_url = presets[row.provider_type].url }
function billingUnits(capability: string) { return capability === 'video_gen' ? [{ value: 'second', label: '每秒' }, { value: 'call', label: '每次' }] : capability === 'image_gen' ? [{ value: 'image', label: '每张' }, { value: 'call', label: '每次' }] : [{ value: 'call', label: '每次' }] }
function addModel(row: any) { row.modelsExpanded = true; row.search = ''; row.onlyEnabled = false; row.models_json.push({ id: '', label: '', enabled: true, ratios: [], resolutions: [], durations: [], prompt_max: null, base_price_points: '', billing_unit: '' }) }
function setOptions(model: any, key: string, event: Event) {
  const values = (event.target as HTMLInputElement).value.split(/[,，\s]+/).filter(Boolean)
  model[key] = key === 'durations' ? values.map(Number) : values.map(v => v.toLowerCase())
}
async function loadChannels() {
  loading.value = true
  try { channels.value = (await api.get('/api/v1/admin/ai-channels')).map(editor) }
  catch (error: any) { pushToast(error.message || '通道加载失败', 'error') }
  finally { loading.value = false }
}
async function saveChannel(row: any): Promise<boolean> {
  if (row.busy) return false
  row.busy = true; row.error = false; row.message = '正在保存…'
  try {
    const payload: any = Object.fromEntries(['capability', 'name', 'provider_type', 'base_url', 'default_model', 'enabled', 'is_default', 'fallback_to_local_demo'].map(key => [key, row[key]]))
    payload.extra_headers = JSON.parse(row.headersText || '{}')
    payload.models_json = row.models_json.map((model: any) => ({ ...model, prompt_max: model.prompt_max || null,
      base_price_points: model.base_price_points === '' || model.base_price_points == null ? null : String(model.base_price_points),
      billing_unit: model.billing_unit || null }))
    if (row.api_key && !row.api_key.includes('****')) payload.api_key = row.api_key
    const saved = row.id ? await api.put(`/api/v1/admin/ai-channels/${row.id}`, payload) : await api.post('/api/v1/admin/ai-channels', payload)
    Object.assign(row, editor(saved), { ...editorState(row), message: '通道已保存' })
    if (saved.is_default) for (const other of channels.value) if (other !== row && other.capability === row.capability) other.is_default = false
    return true
  } catch (error: any) { row.error = true; row.message = error.message || '保存失败，请检查配置'; return false }
  finally { row.busy = false }
}
async function channelAction(row: any, action: 'test' | 'sync-models') {
  if (!await saveChannel(row)) return
  row.busy = true; row.message = action === 'test' ? '正在测试连通…' : '正在同步目录…'
  try {
    const result = await api.post(`/api/v1/admin/ai-channels/${row.id}/${action}`, {})
    if (action === 'sync-models') Object.assign(row, editor(result), { ...editorState(row), message: '模型已同步，既有上架开关与人工价格已保留' })
    else { row.error = !result.ok; row.message = `${result.message}（${result.latency_ms} ms，0 积分）` }
  } catch (error: any) { row.error = true; row.message = error.message || '操作失败，请重试' }
  finally { row.busy = false }
}
async function deleteChannel(row: any) {
  if (row.id && !confirm(`删除「${row.name}」？商户将无法继续选择此通道。`)) return
  row.busy = true
  try { if (row.id) await api.delete(`/api/v1/admin/ai-channels/${row.id}`); channels.value = channels.value.filter(item => item !== row) }
  catch (error: any) { row.error = true; row.message = error.message || '删除失败' }
  finally { row.busy = false }
}
onMounted(loadChannels)
</script>

<style scoped>
.channel-heading { display: flex; align-items: center; justify-content: space-between; gap: 16px; flex-wrap: wrap; }
.channel-heading h3 { margin: 0; }
.channel-card { border: 1px solid var(--border-color); border-radius: 12px; padding: 18px; }
.channel-summary > .row { flex-wrap: wrap; gap: 8px; }
.model-summary .row { flex-wrap: wrap; gap: 8px; }
.model-search { width: 220px; max-width: 100%; }
.model-list { display: grid; gap: 12px; max-height: 520px; overflow: auto; padding: 4px; }
.channel-fields { border: 0; margin: 0; padding: 0; min-width: 0; display: grid; gap: 16px; }
.channel-switches { flex-wrap: wrap; gap: 20px; }
.model-row { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); align-items: end; gap: 12px; padding: 14px 0; border-bottom: 1px solid var(--border-color); }
.model-row label { font-size: 12px; display: grid; gap: 6px; }
.channel-error { color: var(--brand-red); }
@media (max-width: 1100px) { .model-row { grid-template-columns: repeat(2, minmax(0, 1fr)); padding-bottom: 16px; border-bottom: 1px solid var(--border-color); } }
</style>
