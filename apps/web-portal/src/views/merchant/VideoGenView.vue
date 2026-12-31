<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>AI 视频生成（平台内置爆款模板库）</h2>
        <div class="page-subtitle">选用平台精选行业视频模板，只需填写自家门店与套餐参数（内置专家级提示词由云端自动驱动），一键生成高转化带货短片</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="router.push('/merchant/group-buy')">去视频号团购挂载</button>
        <button class="btn btn-sm" @click="loadAll">刷新模板与成片</button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 选择视频模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填参生成 · ${selectedTpl.title}` : '2. 自由填写生成' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的成片库（{{ creations.length }}）</button>
    </div>

    <div v-if="tab === 'templates'" class="stack">
      <div class="toolbar">
        <input v-model="tplSearch" class="input" style="width: 240px" placeholder="搜索餐饮 / 团购 / 探店 / 开业等模板" />
        <select v-model="tplCategory" class="select" style="width: 180px">
          <option value="">全部分类</option>
          <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
        </select>
      </div>

      <div class="grid-4">
        <div v-for="t in filteredTemplates" :key="t.id" class="card stack" style="gap: 8px">
          <div class="row" style="justify-content: space-between">
            <span class="badge badge-red">{{ t.category }}</span>
            <span class="badge badge-gray mono">{{ t.aspect_ratio || '9:16' }} · {{ t.duration_sec || 15 }}s</span>
          </div>
          <strong>{{ t.title }}</strong>
          <div class="field-hint">{{ t.style }} · {{ t.sample_script }}</div>
          <div class="row" style="flex-wrap: wrap; gap: 4px" v-if="(t.tags || []).length">
            <span v-for="tag in t.tags" :key="tag" class="badge badge-blue">{{ tag }}</span>
          </div>
          <div class="spacer"></div>
          <button class="btn btn-primary btn-sm" @click="pickTemplate(t)">选用此模板出片</button>
        </div>
        <div v-if="!filteredTemplates.length" class="empty-state" style="grid-column: 1 / -1">暂无匹配模板</div>
      </div>
    </div>

    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ selectedTpl ? `模板出片：${selectedTpl.title}（已自动启用平台内置专家提示词）` : '自由创作视频' }}</span>
        <button v-if="selectedTpl" class="btn btn-sm" @click="selectedTpl = null">切回自由创作</button>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>成片标题</label>
          <input v-model="form.title" class="input" placeholder="如：周末双人特惠餐视频号推广片" />
        </div>
        <div class="form-field">
          <label>时长（秒，最长 30 秒） / 画面比例</label>
          <div class="row">
            <input v-model.number="form.duration_sec" type="number" min="5" max="30" class="input mono" style="width: 100px" />
            <select v-model="form.aspect_ratio" class="select" style="flex: 1">
              <option value="9:16">9:16 竖屏（视频号/抖音）</option>
              <option value="16:9">16:9 横屏</option>
              <option value="1:1">1:1 方形</option>
            </select>
          </div>
        </div>

        <!-- 动态模板变量表单（由总后台 variables_schema 驱动） -->
        <template v-if="selectedTpl && (selectedTpl.variables_schema || []).length">
          <div v-for="v in selectedTpl.variables_schema" :key="v.key" class="form-field">
            <label>{{ v.label }} <span v-if="v.required" style="color: var(--brand-red)">*</span></label>
            <input v-model="form.variables[v.key]" class="input" :placeholder="v.placeholder || `请输入${v.label}`" />
          </div>
        </template>

        <div class="form-field full">
          <label>{{ selectedTpl ? '补充画面要求 / 个性化卖点（可选）' : '视频画面与口播要求' }}</label>
          <textarea v-model="form.prompt" class="textarea" rows="3" placeholder="写明突出优惠价、到店环境亮点或行动引导语..."></textarea>
        </div>

        <div class="form-field full" v-if="imageAssets.length">
          <label>可选：门店实拍图 / 商品参考图（来自素材中心）</label>
          <div class="row" style="flex-wrap: wrap">
            <label v-for="img in imageAssets" :key="img.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
              <input type="checkbox" :value="img.id" v-model="form.ref_asset_ids" /> #{{ img.id }} {{ img.name }}
            </label>
          </div>
        </div>
      </div>

      <div class="row">
        <span class="field-hint">提示：总后台内置的核心提示词在服务端自动融合渲染，不对外暴露原文。</span>
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting" @click="submitVideo">
          {{ submitting ? '视频生成中...' : '立即生成团购推广视频' }}
        </button>
      </div>
    </div>

    <div v-if="tab === 'mine'" class="card">
      <div class="card-title">我的视频生成记录</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>任务号</th><th>标题</th><th>模式</th><th>状态</th><th>扣点</th><th>成片预览</th></tr></thead>
          <tbody>
            <tr v-for="c in creations" :key="c.id">
              <td class="mono">{{ c.task_id }}</td>
              <td><strong>{{ c.title }}</strong></td>
              <td><span class="badge badge-blue">{{ c.mode === 'template' ? '模板出片' : '自由创作' }}</span></td>
              <td><span class="badge badge-green">{{ c.status }}</span></td>
              <td class="mono">{{ c.charged_points }}</td>
              <td><a v-if="c.result_url" :href="c.result_url" target="_blank">播放 / 下载成片</a><span v-else>-</span></td>
            </tr>
            <tr v-if="!creations.length"><td colspan="6" class="empty-state">暂无视频记录，请先挑选一个模板生成</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const router = useRouter()
const tab = ref<'templates' | 'create' | 'mine'>('templates')
const templates = ref<any[]>([])
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const tplSearch = ref('')
const tplCategory = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)

const form = reactive<any>({
  title: '',
  duration_sec: 15,
  aspect_ratio: '9:16',
  prompt: '',
  variables: {} as Record<string, string>,
  ref_asset_ids: [] as number[],
})

const imageAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type) === 'image'))
const categories = computed(() => Array.from(new Set(templates.value.map((t) => t.category).filter(Boolean))))
const filteredTemplates = computed(() => {
  const q = tplSearch.value.trim().toLowerCase()
  return templates.value.filter((t) => {
    if (tplCategory.value && t.category !== tplCategory.value) return false
    if (q && !`${t.title} ${t.category} ${t.style} ${t.sample_script} ${(t.tags || []).join(' ')}`.toLowerCase().includes(q)) return false
    return true
  })
})

function pickTemplate(t: any) {
  selectedTpl.value = t
  form.title = `${t.title} · 本店推广`
  form.duration_sec = Math.min(30, t.duration_sec || 15)
  form.aspect_ratio = t.aspect_ratio || '9:16'
  form.prompt = t.sample_script || ''
  const vars: Record<string, string> = {}
  for (const v of t.variables_schema || []) {
    vars[v.key] = v.default || ''
  }
  form.variables = vars
  tab.value = 'create'
}

async function submitVideo() {
  if (!form.title.trim() || submitting.value) return pushToast('请填写成片标题', 'warn')
  if (!selectedTpl.value && !form.prompt.trim()) return pushToast('请填写视频画面与口播要求', 'warn')
  submitting.value = true
  try {
    const res = await api.post('/api/v1/merchant/creative/video_gen/creations', {
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: form.prompt.trim() || form.title.trim(),
      duration_sec: Number(form.duration_sec || 15),
      aspect_ratio: form.aspect_ratio,
      variables: form.variables,
      ref_asset_ids: form.ref_asset_ids,
    }, { idempotencyKey: makeIdempotencyKey('vgen') })
    pushToast(`视频生成完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '视频生成失败', 'error')
  } finally {
    submitting.value = false
  }
}

async function loadAll() {
  try {
    const [tpls, crs, asRes] = await Promise.all([
      api.get('/api/v1/merchant/creative/video_gen/templates'),
      api.get('/api/v1/merchant/creative/video_gen/creations'),
      api.get('/api/v1/merchant/assets', { page_size: 100 }),
    ])
    templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
    creations.value = Array.isArray(crs) ? crs : crs?.items || []
    assets.value = Array.isArray(asRes) ? asRes : asRes?.items || []
  } catch (e: any) {
    pushToast(e.message || '加载视频模板库失败', 'error')
  }
}

onMounted(loadAll)
</script>
