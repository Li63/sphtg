<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>AI 数字人克隆工作台</h2>
        <div class="page-subtitle">形象授权与期限管理、文案配音（按次扣点）或已有音频驱动、人物视频合成（按秒扣点）与草稿保存</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新数据</button>
    </div>

    <ShowcasePreviewCard app-code="digital_human" />

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">1. 生成口播视频</button>
      <button class="tab-btn" :class="{ active: tab === 'avatars' }" @click="tab = 'avatars'">2. 形象库与授权管理</button>
      <button class="tab-btn" :class="{ active: tab === 'projects' }" @click="tab = 'projects'">3. 草稿与成片记录</button>
    </div>

    <div v-if="tab === 'create'" class="grid-2">
      <div class="card stack">
        <div class="card-title">数字人口播配置（保存草稿 / 分步配音与合成）</div>
        <div class="form-grid">
          <div class="form-field full"><label>任务名称</label><input v-model="projForm.name" class="input" placeholder="如：老板讲解新风系统窗 v1" /></div>
          <div class="form-field">
            <label>选择已授权人物形象</label>
            <select v-model.number="projForm.avatar_id" class="select">
              <option v-if="!activeAvatars.length" :value="0" disabled>暂无可用形象，请先到「形象库」新建</option>
              <option v-for="a in activeAvatars" :key="a.id" :value="a.id">{{ a.name }} (授权至 {{ String(a.auth_expires_at || '长期').slice(0, 10) }})</option>
            </select>
          </div>
          <div class="form-field">
            <label>人声来源</label>
            <select v-model="projForm.voice_source" class="select">
              <option value="tts">文案配音（按次计费）</option>
              <option value="existing_audio">使用现有音频（免配音费）</option>
            </select>
          </div>
          <template v-if="projForm.voice_source === 'tts'">
            <div class="form-field">
              <label>选择声音</label>
              <select v-model="projForm.voice_spec" class="select">
                <option value="builtin:Cherry">百炼标准音色 Cherry</option>
                <option value="builtin:Ethan">百炼男声 Ethan</option>
                <option v-for="v in voices" :key="v.voice_spec" :value="v.voice_spec">{{ v.display_name }}</option>
              </select>
            </div>
            <div class="form-field">
              <label>语速 / 音量</label>
              <div class="row">
                <input v-model.number="projForm.speed" type="number" step="0.1" min="0.5" max="2" class="input mono" />
                <input v-model.number="projForm.volume" type="number" min="10" max="100" class="input mono" />
              </div>
            </div>
            <div class="form-field full"><label>口播文案（去掉不希望读出的舞台说明）</label><textarea v-model="projForm.script_text" class="textarea" rows="3"></textarea></div>
          </template>
          <div class="form-field full" v-else>
            <label>选用素材中心音频 ID</label>
            <input v-model.number="projForm.audio_asset_id" type="number" class="input mono" placeholder="填入素材中心已有音频 ID" />
          </div>
          <div class="form-field">
            <label>预计成片时长（秒，按秒计费）</label>
            <input v-model.number="projForm.duration_sec" type="number" min="3" max="120" class="input mono" />
          </div>
          <div class="form-field">
            <label style="margin-top:22px;display:flex;gap:6px"><input type="checkbox" v-model="projForm.loop_extend" /> 人物视频循环延长匹配人声</label>
          </div>
        </div>
        <div class="row">
          <button class="btn" @click="saveDraft">保存草稿</button>
          <button v-if="currentProjId && projForm.voice_source === 'tts'" class="btn btn-soft" :disabled="busy" @click="runVoice">第 1 步：生成配音</button>
          <button v-if="currentProjId" class="btn btn-primary" :disabled="busy" @click="runRender">第 2 步：合成数字人视频</button>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">当前草稿与成片状态</div>
        <div v-if="currentProject" class="stack">
          <div class="row">
            <strong>{{ currentProject.name }}</strong>
            <span class="badge badge-blue">{{ currentProject.status }}</span>
          </div>
          <div v-if="currentProject.audio_url">
            <div class="field-hint">口播配音试听：</div>
            <audio :src="currentProject.audio_url" controls style="width: 100%"></audio>
          </div>
          <div v-if="currentProject.video_url" class="alert alert-info row" style="justify-content: space-between; align-items: center">
            <span>数字人成片已生成：<a :href="currentProject.video_url" target="_blank">打开预览成片</a>（任务号：{{ currentProject.task_id }}）</span>
            <button v-if="currentProject.video_asset_id || currentProject.asset_id" class="btn btn-primary btn-sm" @click="showQuickPub = true">🚀 一键发布</button>
          </div>
        </div>
        <div v-else class="empty-state">填写左侧信息并先点击「保存草稿」，即可分步执行配音与数字人合成</div>
      </div>
    </div>

    <div v-if="tab === 'avatars'" class="grid-2">
      <div class="card stack">
        <div class="card-title">新建授权人物形象（过期或停用将阻断新任务）</div>
        <div class="form-grid">
          <div class="form-field"><label>形象名称</label><input v-model="avatarForm.name" class="input" placeholder="如：王总展厅正装形象" /></div>
          <div class="form-field"><label>肖像授权截止日</label><input v-model="avatarForm.auth_expires_at" type="date" class="input mono" /></div>
          <div class="form-field full">
            <label>绑定人物底片视频素材（可选，来自素材中心）</label>
            <select v-model="avatarForm.video_asset_id" class="select">
              <option :value="null">暂不绑定（仅演示模式）</option>
              <option v-for="v in videoAssets" :key="v.id" :value="v.id">#{{ v.id }} {{ v.name }}</option>
            </select>
          </div>
          <div class="form-field full"><label>授权范围说明</label><input v-model="avatarForm.auth_scope" class="input" placeholder="限品牌官方抖音与视频号口播宣传" /></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createAvatar">保存人物形象</button>
      </div>
      <div class="card stack">
        <div class="card-title">形象库列表</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>形象</th><th>授权截止</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="a in avatars" :key="a.id">
                <td><strong>{{ a.name }}</strong><div class="field-hint">{{ a.auth_scope }}</div></td>
                <td class="mono">{{ String(a.auth_expires_at || '').slice(0, 10) }}</td>
                <td><span class="badge" :class="a.status === 'active' ? 'badge-green' : 'badge-gray'">{{ a.status === 'active' ? '可用' : '已停用' }}</span></td>
                <td><button v-if="a.status === 'active'" class="btn btn-sm btn-soft" @click="disableAvatar(a.id)">停用形象</button></td>
              </tr>
              <tr v-if="!avatars.length"><td colspan="4" class="empty-state">暂无数字人形象</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'projects'" class="card">
      <div class="card-title">数字人草稿与合成记录</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>任务名</th><th>状态</th><th>人声来源</th><th>时长</th><th>任务号</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="p in projects" :key="p.id">
              <td><strong>{{ p.name }}</strong></td>
              <td><span class="badge badge-blue">{{ p.status }}</span></td>
              <td>{{ p.voice_source }}</td>
              <td class="mono">{{ p.duration_sec }}s</td>
              <td class="mono">{{ p.task_id || '-' }}</td>
              <td><button class="btn btn-sm" @click="loadProjectToForm(p)">继续编辑</button></td>
            </tr>
            <tr v-if="!projects.length"><td colspan="6" class="empty-state">暂无数字人任务</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <QuickPublishModal
      :visible="showQuickPub"
      :asset-id="currentProject?.video_asset_id || currentProject?.asset_id || null"
      :default-title="currentProject?.name || '数字人口播推广片'"
      :default-desc="currentProject?.script_text || ''"
      @close="showQuickPub = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'
import ShowcasePreviewCard from '@/components/ShowcasePreviewCard.vue'

const showQuickPub = ref(false)

const tab = ref<'create' | 'avatars' | 'projects'>('create')
const avatars = ref<any[]>([])
const projects = ref<any[]>([])
const voices = ref<any[]>([])
const videoAssets = ref<any[]>([])
const busy = ref(false)
const currentProjId = ref<number | null>(null)

const activeAvatars = computed(() => avatars.value.filter((a) => a.status === 'active'))
const currentProject = computed(() => projects.value.find((p) => p.id === currentProjId.value) || null)

const avatarForm = reactive<any>({ name: '', video_asset_id: null, auth_expires_at: '2027-12-31', auth_scope: '门店新品口播与常见问题解答' })
const projForm = reactive<any>({
  name: '门店新品口播演示',
  avatar_id: 0,
  voice_source: 'tts',
  voice_spec: 'builtin:Cherry',
  script_text: '大家好，今天带大家看看我们门店的新品升级亮点，欢迎点击下方预约到店体验！',
  speed: 1.0,
  volume: 80,
  audio_asset_id: null,
  duration_sec: 10,
  loop_extend: true,
})

async function createAvatar() {
  if (!avatarForm.name.trim()) return
  await api.post('/api/v1/merchant/digital-human/avatars', {
    ...avatarForm,
    auth_expires_at: `${avatarForm.auth_expires_at}T23:59:59+08:00`,
  })
  pushToast('人物形象已建档', 'success')
  avatarForm.name = ''
  await loadAll()
}

async function disableAvatar(id: number) {
  await api.patch(`/api/v1/merchant/digital-human/avatars/${id}`, { status: 'disabled' })
  pushToast('该人物形象已停用，新任务将无法选用', 'warn')
  await loadAll()
}

async function saveDraft() {
  try {
    const res = currentProjId.value
      ? await api.put(`/api/v1/merchant/digital-human/projects/${currentProjId.value}`, projForm)
      : await api.post('/api/v1/merchant/digital-human/projects', projForm)
    currentProjId.value = res.id
    pushToast('草稿已保存', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '保存草稿失败', 'error') }
}

async function runVoice() {
  if (!currentProjId.value || busy.value) return
  busy.value = true
  try {
    await api.post(`/api/v1/merchant/digital-human/projects/${currentProjId.value}/voice`, {}, { idempotencyKey: makeIdempotencyKey('dh_v') })
    pushToast('配音生成完成（已按次扣除配音算力）', 'success')
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '配音失败', 'error') } finally { busy.value = false }
}

async function runRender() {
  if (!currentProjId.value || busy.value) return
  busy.value = true
  try {
    await api.post(`/api/v1/merchant/digital-human/projects/${currentProjId.value}/render`, {}, { idempotencyKey: makeIdempotencyKey('dh_r') })
    pushToast('数字人视频合成完成（已按秒扣除合成算力）', 'success')
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '合成失败', 'error') } finally { busy.value = false }
}

function loadProjectToForm(p: any) {
  currentProjId.value = p.id
  Object.assign(projForm, p)
  tab.value = 'create'
}

async function loadAll() {
  try {
    const [av, pr, vc, asRes] = await Promise.all([
      api.get('/api/v1/merchant/digital-human/avatars'),
      api.get('/api/v1/merchant/digital-human/projects'),
      api.get('/api/v1/merchant/live/voices').catch(() => ({ items: [] })),
      api.get('/api/v1/merchant/assets', { page_size: 100 }).catch(() => ({ items: [] })),
    ])
    avatars.value = Array.isArray(av) ? av : av?.items || []
    projects.value = Array.isArray(pr) ? pr : pr?.items || []
    voices.value = Array.isArray(vc) ? vc : vc?.items || []
    const allAssets = Array.isArray(asRes) ? asRes : asRes?.items || []
    videoAssets.value = allAssets.filter((a: any) => (a.asset_type || a.file_type) === 'video')
    if (!projForm.avatar_id && activeAvatars.value[0]) projForm.avatar_id = activeAvatars.value[0].id
  } catch (e: any) { pushToast(e.message || '加载数字人失败', 'error') }
}

onMounted(loadAll)
</script>
