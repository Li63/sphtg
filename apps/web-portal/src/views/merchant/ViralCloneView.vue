<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>一键追爆 · IP 视频 6 步创作工作室</h2>
        <div class="page-subtitle">① 爆款文案提取 → ② 文案增强与合规脱敏 → ③ 文案配音 → ④ 口播数字人 → ⑤ 字幕/主副标题装修 → ⑥ 发布或一键转矩阵/数字人</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="createNewStudio">新建创作</button>
        <button class="btn btn-sm" @click="loadAll">刷新</button>
      </div>
    </div>

    <div class="grid-2">
      <div class="card stack">
        <div class="card-title">
          <span>创作步骤流程</span>
          <span class="badge badge-green">已自动保存</span>
        </div>

        <div class="form-field">
          <label>为这次创作起个名字</label>
          <input v-model="studio.name" class="input" placeholder="如：阳台隔音改造 IP 口播第 3 期" />
        </div>

        <!-- Step 1 -->
        <div class="card" style="background: var(--bg-subtle)">
          <div class="card-title">① 爆款文案提取（手填 / 授权抖音链接 / 素材库）</div>
          <div class="row" style="margin-bottom: 8px">
            <select v-model="studio.source_mode" class="select" style="width: 160px">
              <option value="manual">手动填写原文</option>
              <option value="douyin_url">授权抖音分享链接</option>
              <option value="asset">素材库视频提取</option>
            </select>
            <input v-if="studio.source_mode === 'douyin_url'" v-model="studio.source_url" class="input" style="flex: 1" placeholder="粘贴获授权的抖音视频分享链接" />
            <button class="btn btn-primary btn-sm" :disabled="busy" @click="runStep('extract')">提取文案</button>
          </div>
          <textarea v-model="studio.original_text" class="textarea" rows="2" placeholder="提取后的口播原文或手动粘贴原文..."></textarea>
        </div>

        <!-- Step 2 -->
        <div class="card" style="background: var(--bg-subtle)">
          <div class="card-title">② 文案增强与合规脱敏</div>
          <div class="form-grid" style="margin-bottom: 8px">
            <div class="form-field"><label>IP 类型</label><input v-model="studio.ip_type" class="input" placeholder="老板人设 / 门店顾问" /></div>
            <div class="form-field"><label>风格模板</label><input v-model="studio.style_template" class="input" placeholder="痛点反差 + 实景方案" /></div>
            <div class="form-field"><label>主标题（画面叠加）</label><input v-model="studio.main_title" class="input" /></div>
            <div class="form-field"><label>副标题</label><input v-model="studio.sub_title" class="input" /></div>
            <div class="form-field full">
              <label style="display:flex;gap:6px"><input type="checkbox" v-model="studio.desensitize" /> 开启合规脱敏（自动替换敏感极限词与隐私信息）</label>
            </div>
          </div>
          <div class="row" style="margin-bottom: 8px">
            <button class="btn btn-primary btn-sm" :disabled="busy" @click="runStep('enhance')">生成增强文案</button>
          </div>
          <textarea v-model="studio.enhanced_text" class="textarea" rows="3" placeholder="改写并校对后的新口播稿..."></textarea>
        </div>

        <!-- Step 3 ~ 6 -->
        <div class="card" style="background: var(--bg-subtle)">
          <div class="card-title">③ 配音 · ④ 口播 · ⑤ 字幕装修 · ⑥ 交接发布</div>
          <div class="row" style="margin-bottom: 8px">
            <span class="field-hint">快捷字幕样式：</span>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'modern' }" @click="studio.decoration_json.preset = 'modern'">现代简约</button>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'tech_blue' }" @click="studio.decoration_json.preset = 'tech_blue'">科技蓝</button>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'warm' }" @click="studio.decoration_json.preset = 'warm'">暖色口播</button>
          </div>
          <div class="row">
            <button class="btn btn-sm" :disabled="busy" @click="runStep('voice')">③ 开始配音</button>
            <button class="btn btn-primary btn-sm" :disabled="busy" @click="runStep('render')">④⑤ 合成装修成片</button>
            <button class="btn btn-soft btn-sm" @click="handoff('digital_human')">转数字人草稿</button>
            <button class="btn btn-soft btn-sm" @click="handoff('matrix')">转短视频矩阵</button>
          </div>
          <div v-if="studio.video_url" class="alert alert-info" style="margin-top: 8px">
            成片已就绪：<a :href="studio.video_url" target="_blank">打开查看成片</a>
          </div>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">历史创作记录</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>创作名称</th><th>状态</th><th>主标题</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="s in studios" :key="s.id">
                <td><strong>{{ s.name }}</strong></td>
                <td><span class="badge badge-blue">{{ s.status }}</span></td>
                <td>{{ s.main_title || '-' }}</td>
                <td><button class="btn btn-sm" @click="selectStudio(s)">加载</button></td>
              </tr>
              <tr v-if="!studios.length"><td colspan="4" class="empty-state">暂无历史创作</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const studios = ref<any[]>([])
const busy = ref(false)
const studio = reactive<any>({
  id: null,
  name: '新品案例仿写第 1 期',
  source_mode: 'manual',
  source_url: '',
  original_text: '很多人装阳台窗户只看玻璃厚度，其实真正决定隔音的是型材密封结构。',
  enhanced_text: '',
  ip_type: '门店主理人',
  style_template: '痛点拆解',
  word_count: 150,
  desensitize: true,
  main_title: '临街隔音窗怎么选',
  sub_title: '展厅实测避坑指南',
  video_url: '',
  decoration_json: { preset: 'modern' },
})

function createNewStudio() {
  studio.id = null
  studio.name = `新 IP 创作 ${new Date().toLocaleTimeString()}`
  studio.enhanced_text = ''
  studio.video_url = ''
}

function selectStudio(s: any) {
  Object.assign(studio, { ...s, decoration_json: s.decoration_json || { preset: 'modern' } })
}

async function ensureSaved() {
  if (!studio.id) {
    const created = await api.post('/api/v1/merchant/viral-clone/studios', studio)
    studio.id = created.id
  } else {
    await api.put(`/api/v1/merchant/viral-clone/studios/${studio.id}`, studio)
  }
}

async function runStep(step: 'extract' | 'enhance' | 'voice' | 'render') {
  if (busy.value) return
  busy.value = true
  try {
    await ensureSaved()
    const res = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/${step}`, studio, { idempotencyKey: makeIdempotencyKey(`vc_${step}`) })
    Object.assign(studio, res)
    pushToast(`步骤「${step}」执行成功`, 'success')
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '执行失败', 'error') } finally { busy.value = false }
}

async function handoff(target: 'matrix' | 'digital_human') {
  try {
    await ensureSaved()
    const res = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/handoff`, { target })
    pushToast(`已将确认稿件交接至「${target === 'matrix' ? '短视频矩阵' : 'AI 数字人'}」（引用 ID: ${res.target_id}）`, 'success')
  } catch (e: any) { pushToast(e.message || '交接失败', 'error') }
}

async function loadAll() {
  try {
    const res = await api.get('/api/v1/merchant/viral-clone/studios')
    studios.value = Array.isArray(res) ? res : res?.items || []
  } catch (e: any) { pushToast(e.message || '加载一键追爆失败', 'error') }
}

onMounted(loadAll)
</script>
