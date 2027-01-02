<template>
  <details class="prompt-optimizer" :open="!collapsed">
    <summary>AI 大模型优化分镜提示词</summary>
    <p class="field-hint">用大白话写出行业、产品、价格、卖点和想要的感觉。上方快捷填写的信息会一并交给大模型，失败自动全额退回积分。</p>
    <div class="form-grid">
      <label class="form-field">文本大模型
        <select v-model="selectedKey" class="select" :disabled="busy || loading">
          <option value="">{{ loading ? '正在读取模型与价格…' : '请选择文本大模型' }}</option>
          <option v-for="model in models" :key="keyFor(model)" :value="keyFor(model)" :disabled="!model.available">{{ model.label }} · {{ model.price_label }}{{ !model.available ? '（未配置）' : '' }}</option>
        </select>
      </label>
      <label class="form-field">优化风格
        <select v-model="styleHint" class="select" :disabled="busy"><option value="">根据商家描述</option><option>真实探店</option><option>电影质感</option><option>温暖生活</option><option>轻松幽默</option><option>剧情反转</option><option>产品细节</option></select>
      </label>
      <label class="form-field">输出格式
        <select v-model="promptFormat" class="select" :disabled="busy"><option value="natural">自然语言分镜</option><option value="structured">千里马 H3 结构化分镜</option></select>
      </label>
    </div>
    <div class="row optimizer-actions">
      <button class="btn btn-primary" :disabled="busy || loading || !selectedModel?.available || !affordable || !rawPrompt.trim()" @click="optimize">{{ busy ? '大模型正在构思分镜…' : `✨ 调用大模型优化分镜（消耗 ${selectedModel?.sale_unit_price || '—'} 积分）` }}</button>
      <button v-if="original !== null" class="btn" :disabled="busy" @click="restore">还原我的原话</button>
      <span class="field-hint">当前余额 {{ balance }} 积分</span>
    </div>
    <p v-if="!loading && !models.length" class="field-hint">暂无可用文本大模型，请联系管理员配置通道。<button class="btn btn-sm" @click="loadModels">重新加载</button></p>
    <p v-if="selectedModel && !affordable" role="status">余额不足，请充值后再优化。</p>
    <p v-if="error" role="alert" class="optimizer-error">{{ error }}</p>
    <ul v-if="shotSummary.length" aria-label="分镜亮点"><li v-for="(shot, index) in shotSummary" :key="index">{{ shot }}</li></ul>
  </details>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const props = defineProps<{ appCode: string; rawPrompt: string; variables: Record<string, string>; durationSec: number; aspectRatio: string; collapsed?: boolean }>()
const emit = defineEmits<{ optimized: [result: any]; restore: [text: string] }>()
const models = ref<any[]>([]), selectedKey = ref(''), balance = ref('0.00')
const busy = ref(false), loading = ref(false), error = ref(''), shotSummary = ref<string[]>([])
const promptFormat = ref('natural'), styleHint = ref(''), original = ref<string | null>(null)
const keyFor = (model: any) => `${model.channel_id}:${model.model_code}`
const selectedModel = computed(() => models.value.find(model => keyFor(model) === selectedKey.value))
const affordable = computed(() => Number(selectedModel.value?.sale_unit_price) > 0 && Number(balance.value) >= Number(selectedModel.value?.sale_unit_price))
let loadRevision = 0, retryKey = '', retryFingerprint = ''
async function loadModels() {
  const revision = ++loadRevision
  loading.value = true
  try {
    const result = await api.get('/api/v1/merchant/creative/llm-models', { app_code: props.appCode })
    if (revision !== loadRevision) return
    models.value = result.models || []; balance.value = result.balance || '0.00'
    if (!selectedModel.value) { const first = models.value.find(model => model.default) || models.value[0]; selectedKey.value = first ? keyFor(first) : '' }
  } catch (cause: any) { if (revision === loadRevision) error.value = cause.message || '模型价格读取失败' }
  finally { if (revision === loadRevision) loading.value = false }
}
async function optimize() {
  if (busy.value) return
  if (!selectedModel.value?.available || !props.rawPrompt.trim()) { error.value = '请填写原话并选择可用文本大模型'; return }
  if (!affordable.value) { error.value = '余额不足，请先充值'; return }
  const payload = { raw_prompt: props.rawPrompt.trim(), variables: { ...props.variables }, duration_sec: Number(props.durationSec),
    aspect_ratio: props.aspectRatio, prompt_format: promptFormat.value, style_hint: styleHint.value,
    llm_channel_id: selectedModel.value.channel_id, llm_model_code: selectedModel.value.model_code }
  const fingerprint = JSON.stringify([props.appCode, payload])
  if (fingerprint !== retryFingerprint || !retryKey) { retryKey = makeIdempotencyKey('prompt_optimize'); retryFingerprint = fingerprint }
  busy.value = true; error.value = ''
  const source = props.rawPrompt, app = props.appCode
  try {
    const result = await api.post(`/api/v1/merchant/creative/${app}/optimize-prompt`, payload, { idempotencyKey: retryKey })
    if (app === props.appCode && source === props.rawPrompt) {
      if (original.value === null) original.value = source
      shotSummary.value = result.shot_summary || []; balance.value = result.balance
      emit('optimized', result)
    } else { error.value = '优化已完成，但输入已改变；请从任务记录查看本次结果' }
    retryKey = ''; retryFingerprint = ''
    await refreshMerchantSummary()
    pushToast('分镜优化完成', 'success')
  } catch (cause: any) {
    error.value = cause.message || '请求中断，可重试查询同一任务'
    if (cause.data?.balance) balance.value = cause.data.balance
    if (cause.data?.task_id && /已全额退回/.test(error.value)) { retryKey = ''; retryFingerprint = '' }
    await refreshMerchantSummary().catch(() => {})
  } finally { busy.value = false }
}
function restore() { if (original.value !== null) { emit('restore', original.value); original.value = null; shotSummary.value = [] } }
watch(() => props.appCode, () => { original.value = null; shotSummary.value = []; models.value = []; selectedKey.value = ''; void loadModels() })
onMounted(loadModels)
</script>

<style scoped>
.prompt-optimizer { padding: 18px 0; border-block: 1px solid var(--border-color); }
summary { cursor: pointer; font-weight: 700; color: var(--brand-red); font-size: 16px; }
.prompt-optimizer p { max-width: 72ch; line-height: 1.7; }
.optimizer-actions { flex-wrap: wrap; margin-top: 14px; }.optimizer-error { color: #a61b28; }
ul { font-size: 14px; line-height: 1.8; padding-left: 22px; }
@media (max-width: 600px) { .optimizer-actions > button { width: 100%; white-space: normal; } }
</style>
