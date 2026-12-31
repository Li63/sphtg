<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>一键追爆款 · 爆款拆解与数字人口播转写工作室</h2>
        <div class="page-subtitle">贴上抖音 / 小红书 / 视频号爆款链接（或粘贴文案），AI 大模型结合内置专家提示词与你的门店产品情况，先拆解爆款结构再转写成数字人对口型专属口播稿</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="createNewStudio">新建追爆创作</button>
        <button class="btn btn-sm" @click="loadAll">刷新记录</button>
      </div>
    </div>

    <div class="grid-2" style="align-items: start">
      <!-- 左栏：4 步追爆流程 -->
      <div class="card stack">
        <div class="card-title">
          <span>追爆工作流（自动保存草稿）</span>
          <span class="badge badge-green">{{ studio.status || 'draft' }}</span>
        </div>

        <div class="form-field">
          <label>创作项目名称</label>
          <input v-model="studio.name" class="input" placeholder="如：临街隔音窗爆款改写第 3 期" />
        </div>

        <!-- Step 1: 贴爆款链接 / 提取原文 -->
        <div class="card stack" style="background: var(--bg-subtle); gap: 8px">
          <div class="card-title">① 上传 / 粘贴爆款短视频链接或原稿</div>
          <div class="row" style="gap: 8px; flex-wrap: wrap">
            <select v-model="studio.source_mode" class="select" style="width: 170px">
              <option value="douyin_url">抖音/视频号分享链接</option>
              <option value="manual">直接粘贴爆款原稿</option>
              <option value="asset">从素材库视频提取</option>
            </select>
            <input
              v-if="studio.source_mode === 'douyin_url'"
              v-model="studio.source_url"
              class="input"
              style="flex: 1; min-width: 220px"
              placeholder="直接粘贴抖音/小红书/视频号分享口令或视频链接"
            />
            <button class="btn btn-primary btn-sm" :disabled="busy" @click="runStep('extract')">
              {{ busy ? '提取中...' : '提取爆款文案' }}
            </button>
          </div>
          <div v-if="extractTip" class="alert alert-info" style="margin: 0">{{ extractTip }}</div>
          <textarea v-model="studio.original_text" class="textarea" rows="3" placeholder="提取出的爆款口播原稿（如原链接未公开字幕，可直接把口播词粘贴或补充在这里）..."></textarea>
        </div>

        <!-- Step 2: 选内置提示词 + 填商家自身情况 -> AI 拆解并转写 -->
        <div class="card stack" style="background: var(--bg-subtle); gap: 10px">
          <div class="card-title">② 选择内置爆款拆解提示词 & 填写你的门店/产品情况</div>
          <div class="tpl-pills">
            <button
              v-for="pt in promptTemplates"
              :key="pt.key"
              class="tpl-pill"
              :class="{ active: studio.prompt_template_key === pt.key }"
              @click="selectPromptTpl(pt)"
            >
              <strong>{{ pt.name }}</strong>
              <span class="field-hint">{{ pt.style_tag }} · {{ pt.scene }}</span>
            </button>
          </div>

          <div class="form-grid">
            <div class="form-field">
              <label>你的行业</label>
              <input v-model="studio.merchant_industry" class="input" placeholder="如：餐饮美食 / 门窗家装 / 美业护肤" />
            </div>
            <div class="form-field">
              <label>你的门店名称</label>
              <input v-model="studio.merchant_store_name" class="input" placeholder="如：拾光咖啡南街店" />
            </div>
            <div class="form-field">
              <label>主推产品 / 团购套餐</label>
              <input v-model="studio.merchant_product" class="input" placeholder="如：周末双人手冲下午茶 / 断桥铝静音窗" />
            </div>
            <div class="form-field">
              <label>目标人群</label>
              <input v-model="studio.target_audience" class="input" placeholder="如：周边 3 公里年轻上班族 / 新房业主" />
            </div>
            <div class="form-field full">
              <label>你的核心卖点与优惠钩子</label>
              <input v-model="studio.merchant_selling_points" class="input" placeholder="如：团购价 68 元含两杯手冲+提拉米苏，未消费随时退" />
            </div>
            <div class="form-field">
              <label>老板 / IP 人设</label>
              <input v-model="studio.ip_type" class="input" placeholder="如：做了 10 年实体的门店主理人" />
            </div>
            <div class="form-field">
              <label>目标口播字数（约 15~45 秒）</label>
              <input v-model.number="studio.word_count" type="number" min="50" max="1000" class="input mono" />
            </div>
            <div class="form-field full">
              <label style="display:flex;gap:6px;font-weight:400">
                <input type="checkbox" v-model="studio.desensitize" />
                开启合规脱敏（自动规避平台违禁极限词、医疗承诺与隐私信息）
              </label>
            </div>
          </div>

          <div class="row">
            <span class="field-hint">平台内置专家提示词在云端驱动大模型，先拆爆款逻辑再转写为适配数字人对口型的口语稿。</span>
            <div class="spacer"></div>
            <button class="btn btn-primary" :disabled="busy" @click="runStep('enhance')">
              {{ busy ? 'AI 拆解转写中...' : '✨ AI 大模型拆解并转写数字人口播稿' }}
            </button>
          </div>
        </div>

        <!-- Step 3: 数字人口播稿 + 配音合成 + 一键发布 / 转数字人 -->
        <div class="card stack" style="background: var(--bg-subtle); gap: 8px">
          <div class="card-title">③ 数字人对口型口播稿 · 配音 · 合成与一键发布</div>
          <textarea v-model="studio.enhanced_text" class="textarea" rows="5" placeholder="大模型转写后的专属口播稿（可直接微调，供下方数字人对口型或配音成片）..."></textarea>

          <div class="form-grid">
            <div class="form-field"><label>画面主标题</label><input v-model="studio.main_title" class="input" /></div>
            <div class="form-field"><label>画面副标题</label><input v-model="studio.sub_title" class="input" /></div>
            <div class="form-field full"><label>AI 推荐发布标题</label><input v-model="studio.publish_title" class="input" placeholder="一键发布时自动带入" /></div>
          </div>

          <div class="row" style="gap: 6px; flex-wrap: wrap">
            <span class="field-hint">字幕样式：</span>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'modern' }" @click="studio.decoration_json.preset = 'modern'">现代简约</button>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'tech_blue' }" @click="studio.decoration_json.preset = 'tech_blue'">科技蓝</button>
            <button class="btn btn-sm" :class="{ 'btn-soft': studio.decoration_json.preset === 'warm' }" @click="studio.decoration_json.preset = 'warm'">暖色口播</button>
          </div>

          <div class="row" style="gap: 8px; flex-wrap: wrap">
            <button class="btn btn-sm" :disabled="busy" @click="runStep('voice')">③ 合成口播配音</button>
            <button class="btn btn-primary btn-sm" :disabled="busy" @click="runStep('render')">④ 合成带字幕口播片</button>
            <button class="btn btn-soft btn-sm" @click="handoff('digital_human')">👉 送去数字人对口型</button>
            <button class="btn btn-soft btn-sm" @click="handoff('matrix')">👉 送去视频矩阵</button>
            <button v-if="studio.video_asset_id || studio.asset_id" class="btn btn-primary btn-sm" @click="openQuickPublish">🚀 一键发布到多平台</button>
          </div>

          <div v-if="studio.video_url" class="alert alert-info row" style="margin: 0; justify-content: space-between">
            <span>口播成片已就绪：<a :href="studio.video_url" target="_blank">点击预览 / 下载成片</a></span>
          </div>
        </div>
      </div>

      <!-- 右栏：AI 爆款结构拆解报告 + 历史追爆记录 -->
      <div class="stack">
        <div class="card stack" v-if="analysis && (analysis.hook_3s || (analysis.structure_steps || []).length)">
          <div class="card-title">🧠 AI 爆款文案结构拆解报告</div>
          <div v-if="analysis.hook_3s" class="analysis-box">
            <strong>⚡ 黄金前 3 秒钩子</strong>
            <div class="field-hint" style="margin-top: 4px">{{ analysis.hook_3s }}</div>
          </div>
          <div v-if="(analysis.structure_steps || []).length" class="analysis-box">
            <strong>📐 爆款叙事结构</strong>
            <ul style="margin: 4px 0 0 16px; padding: 0; font-size: 12px; color: var(--text-secondary)">
              <li v-for="(st, i) in analysis.structure_steps" :key="i">{{ st }}</li>
            </ul>
          </div>
          <div v-if="analysis.emotion_rhythm" class="analysis-box">
            <strong>🎯 情绪节奏与转化策略</strong>
            <div class="field-hint" style="margin-top: 4px">{{ analysis.emotion_rhythm }}</div>
            <div v-if="analysis.rewrite_strategy" class="field-hint" style="margin-top: 4px; color: var(--brand-red)">转写策略：{{ analysis.rewrite_strategy }}</div>
          </div>
          <div v-if="(analysis.conversion_points || []).length" class="row" style="flex-wrap: wrap; gap: 6px">
            <span v-for="(cp, i) in analysis.conversion_points" :key="i" class="badge badge-blue">{{ cp }}</span>
          </div>
        </div>

        <div class="card stack">
          <div class="card-title">历史追爆创作记录（{{ studios.length }}）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>项目名称</th><th>状态</th><th>门店 / 产品</th><th>操作</th></tr></thead>
              <tbody>
                <tr v-for="s in studios" :key="s.id">
                  <td><strong>{{ s.name }}</strong></td>
                  <td><span class="badge badge-blue">{{ s.status }}</span></td>
                  <td class="field-hint">{{ s.merchant_store_name || s.main_title || '-' }}</td>
                  <td><button class="btn btn-sm" @click="selectStudio(s)">加载继续</button></td>
                </tr>
                <tr v-if="!studios.length"><td colspan="4" class="empty-state">暂无历史创作</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>

    <QuickPublishModal
      :visible="showPublishModal"
      :asset-id="publishAssetId"
      :default-title="studio.publish_title || studio.main_title || studio.name"
      :default-desc="studio.enhanced_text || studio.original_text"
      @close="showPublishModal = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'

const router = useRouter()
const studios = ref<any[]>([])
const promptTemplates = ref<any[]>([
  { key: 'boss_ip', name: '老板 IP 真诚口播', style_tag: '信任背书', scene: '老板出镜讲干货避坑' },
  { key: 'pain_contrast', name: '实体痛点强反差', style_tag: '前3秒吸睛', scene: '扎心痛点+对比反转' },
  { key: 'local_review', name: '同城探店种草', style_tag: '引流到店', scene: '进店体验+团购转化' },
  { key: 'high_ticket_edu', name: '高客单专业科普', style_tag: '专业逼单', scene: '门窗/家装/医美顾问' },
  { key: 'promo_flash', name: '活动大促限时逼单', style_tag: '强利益钩子', scene: '开业/节假日冲量' },
])
const busy = ref(false)
const extractTip = ref('')
const showPublishModal = ref(false)
const publishAssetId = ref<number | null>(null)

const studio = reactive<any>({
  id: null,
  name: '抖音爆款改写第 1 期',
  source_mode: 'douyin_url',
  source_url: '',
  original_text: '很多人装阳台窗户只看玻璃厚度，其实真正决定隔音的是型材密封结构，今天带你看清 3 个关键细节。',
  enhanced_text: '',
  prompt_template_key: 'boss_ip',
  merchant_industry: '咖啡餐饮',
  merchant_store_name: '拾光咖啡南街店',
  merchant_product: '周末双人手冲下午茶',
  merchant_selling_points: '现磨精品豆+手工提拉米苏，团购价 68 元未消费随时退',
  target_audience: '周边 3 公里上班族与周末打卡人群',
  ip_type: '门店主理人',
  style_template: '老板 IP 真诚口播',
  word_count: 180,
  desensitize: true,
  publish_title: '',
  publish_topics: [] as string[],
  main_title: '同城好店避坑实测',
  sub_title: '老板亲测怎么选不花冤枉钱',
  audio_url: '',
  video_url: '',
  video_asset_id: null,
  asset_id: null,
  analysis_json: {},
  decoration_json: { preset: 'modern' },
  status: 'draft',
})

const analysis = computed(() => studio.analysis_json || {})

function selectPromptTpl(pt: any) {
  studio.prompt_template_key = pt.key
  studio.style_template = pt.name
}

function createNewStudio() {
  studio.id = null
  studio.name = `爆款改写 ${new Date().toLocaleTimeString()}`
  studio.enhanced_text = ''
  studio.audio_url = ''
  studio.video_url = ''
  studio.video_asset_id = null
  studio.asset_id = null
  studio.analysis_json = {}
  studio.status = 'draft'
  extractTip.value = ''
}

function selectStudio(s: any) {
  Object.assign(studio, {
    ...s,
    analysis_json: s.analysis_json || {},
    decoration_json: s.decoration_json || { preset: 'modern' },
  })
}

function openQuickPublish() {
  publishAssetId.value = studio.video_asset_id || studio.asset_id || null
  if (!publishAssetId.value) return pushToast('请先完成第 ④ 步合成口播成片', 'warn')
  showPublishModal.value = true
}

async function ensureSaved() {
  const payload = {
    name: studio.name,
    source_mode: studio.source_mode,
    source_url: studio.source_url,
    original_text: studio.original_text,
    enhanced_text: studio.enhanced_text,
    prompt_template_key: studio.prompt_template_key,
    merchant_industry: studio.merchant_industry,
    merchant_store_name: studio.merchant_store_name,
    merchant_product: studio.merchant_product,
    merchant_selling_points: studio.merchant_selling_points,
    target_audience: studio.target_audience,
    ip_type: studio.ip_type,
    style_template: studio.style_template,
    word_count: Number(studio.word_count || 180),
    desensitize: Boolean(studio.desensitize),
    publish_title: studio.publish_title,
    publish_topics: studio.publish_topics || [],
    main_title: studio.main_title,
    sub_title: studio.sub_title,
    decoration_json: studio.decoration_json || { preset: 'modern' },
  }
  const saved = !studio.id
    ? await api.post('/api/v1/merchant/viral-clone/studios', payload)
    : await api.put(`/api/v1/merchant/viral-clone/studios/${studio.id}`, payload)
  selectStudio(saved)
  return saved
}

async function runStep(step: 'extract' | 'enhance' | 'voice' | 'render') {
  if (busy.value) return
  busy.value = true
  try {
    const saved = await ensureSaved()
    if ((step === 'voice' || step === 'render') && !String(saved.enhanced_text || '').trim()) {
      pushToast('请先点击「AI 大模型拆解并转写数字人口播稿」生成合规口播稿，再进行配音或合成', 'warn')
      return
    }
    const res = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/${step}`, {}, {
      idempotencyKey: makeIdempotencyKey(`vc_${step}`),
    })
    selectStudio(res)
    if (res.extract_tip) extractTip.value = res.extract_tip
    const labelMap = { extract: '文案提取完成', enhance: 'AI 爆款拆解与数字人口播转写完成', voice: '口播配音完成', render: '带字幕口播成片合成完成' }
    pushToast(labelMap[step], 'success')
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '操作失败', 'error')
  } finally {
    busy.value = false
  }
}

async function handoff(target: 'digital_human' | 'matrix') {
  try {
    const saved = await ensureSaved()
    if (!String(saved.enhanced_text || '').trim()) {
      pushToast('请先点击「AI 大模型拆解并转写数字人口播稿」生成口播稿，再交接给数字人或视频矩阵', 'warn')
      return
    }
    await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/handoff`, { target })
    pushToast(target === 'digital_human' ? '口播稿已同步至「AI 数字人克隆」，可立即对口型出片！' : '口播稿已同步至「视频矩阵」草稿箱！', 'success')
    router.push(target === 'digital_human' ? '/merchant/digital-human' : '/merchant/matrix')
  } catch (e: any) {
    pushToast(e.message || '交接失败', 'error')
  }
}

async function loadAll() {
  const [list, tpls] = await Promise.all([
    api.get('/api/v1/merchant/viral-clone/studios').catch(() => []),
    api.get('/api/v1/merchant/viral-clone/prompt-templates').catch(() => []),
  ])
  studios.value = Array.isArray(list) ? list : list?.items || []
  const pts = Array.isArray(tpls) ? tpls : tpls?.items || []
  if (pts.length) promptTemplates.value = pts
}

onMounted(loadAll)
</script>

<style scoped>
.tpl-pills { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.tpl-pill {
  display: flex; flex-direction: column; align-items: flex-start; gap: 2px;
  padding: 8px 10px; border: 1px solid var(--border-color); border-radius: 8px;
  background: var(--bg-card); cursor: pointer; text-align: left; color: var(--text-primary);
}
.tpl-pill.active { border-color: var(--brand-red); background: var(--brand-red-soft); }
.analysis-box { padding: 10px 12px; border-radius: 8px; background: var(--bg-subtle); border: 1px solid var(--border-color); }
</style>
