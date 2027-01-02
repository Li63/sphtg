<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>一键追爆款 · 爆款拆解与数字人口播转写工作室</h2>
        <div class="page-subtitle">解析抖音 / 小红书 / 快手 / 视频号 / B 站分享链接，保存素材并转写口播，再结合门店情况拆解与创作</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" :disabled="busy || graphicBusy" @click="createNewStudio">新建追爆创作</button>
        <button class="btn btn-sm" @click="loadAll">刷新记录</button>
      </div>
    </div>

    <ShowcasePreviewCard app-code="viral_clone" />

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
            <select v-model="sourceForm.mode" class="select" style="width: 170px" :disabled="busy || graphicBusy" @change="resetParseFeedback">
              <option value="douyin_url">五大平台分享链接</option>
              <option value="manual">直接粘贴爆款原稿</option>
              <option value="asset">上传 / 素材库</option>
            </select>
            <textarea
              v-if="sourceForm.mode === 'douyin_url'"
              v-model="sourceForm.link"
              :disabled="busy || graphicBusy"
              @input="resetParseFeedback"
              @keydown.ctrl.enter.prevent="parseLink"
              class="textarea"
              rows="2"
              aria-label="分享口令或链接"
              style="flex: 1; min-width: 220px; min-height: 60px"
              placeholder="粘贴抖音 / 小红书 / 快手 / 视频号 / B站分享口令或链接"
            ></textarea>
            <button v-if="sourceForm.mode === 'douyin_url'" class="btn btn-primary btn-sm" :disabled="busy || graphicBusy || !sourceForm.link.trim()" @click="parseLink">{{ parseSeconds !== null ? `解析中 · ${parseSeconds} 秒` : parseFailed ? '重新解析' : '解析链接' }}</button>
            <button v-if="sourceForm.mode === 'manual'" class="btn btn-sm" :disabled="busy" @click="runStep('extract')">整理原稿</button>
          </div>
          <div v-if="loadError" class="alert alert-red" role="alert">{{ loadError }} <button class="btn btn-sm" @click="loadAll">重新加载</button></div>
          <div class="source-upload">
            <input ref="sourceUploadInput" class="source-file-input" type="file" accept="video/*,audio/*,image/*" multiple :disabled="busy || graphicBusy" @change="uploadSources" tabindex="-1" />
            <button type="button" class="source-drop-card" :disabled="busy || graphicBusy" @click="sourceUploadInput?.click()"><span class="upload-symbol" aria-hidden="true">↑</span><strong>{{ busy ? '正在处理素材…' : '点击上传视频、音频或图片' }}</strong><span>单个音视频 ≤ 200MB · 单图 ≤ 20MB · 支持多张图片</span><small>解析受限时，也可以直接上传本地素材继续创作</small></button>
          </div>
          <div v-if="sourceForm.mode === 'asset'" class="row"><select v-model="selectedSourceId" class="select" aria-label="选择素材库音视频"><option :value="null">选择素材库视频或音频</option><option v-for="asset in librarySources" :key="asset.id" :value="asset.id">{{ asset.name }}</option></select><button class="btn btn-sm" :disabled="busy || !selectedSourceId" @click="selectedSourceId && attachSources([selectedSourceId])">使用素材</button></div>
          <div v-if="extractTip" class="alert alert-info" role="status" style="margin: 0">
            {{ parseProgressText || extractTip }}
            <progress v-if="parseProgress?.stage === 'download' && parseProgress.total_bytes" style="width: 100%" aria-label="视频下载进度" :value="parseProgress.received_bytes" :max="parseProgress.total_bytes"></progress>
          </div>
          <p v-if="parseSeconds !== null && parseSeconds >= 15" class="field-hint">长视频需要完整下载并校验，可能要等几分钟。请保持本页打开，避免重复提交。</p>
          <div v-if="parseFailed" class="parse-failure" role="status">
            <strong>{{ parseStage(parseDiagnosis) }}</strong>
            <p>{{ parseDiagnosis.next_action || parseDiagnosis.fallback_tip || '请检查分享链接，或上传本地素材继续。' }}</p>
            <ul v-if="parseDiagnosis.attempts?.length">
              <li v-for="(attempt, index) in parseDiagnosis.attempts" :key="index">
                {{ parserEngineNames[attempt.engine] || attempt.engine }} · {{ parseStage(attempt) }}
              </li>
            </ul>
            <button class="btn btn-sm" :disabled="busy || graphicBusy" @click="sourceUploadInput?.click()">上传本地素材继续</button>
          </div>
          <p v-for="(warning, index) in parseDiagnosis?.warnings || []" :key="index" class="field-hint">{{ warning }}</p>
          <div v-if="pendingLink && hasSource" class="row" style="flex-wrap: wrap">
            <strong>本次解析尚未完成，下方仍是原稿素材。</strong>
            <button class="btn btn-sm" :disabled="busy || graphicBusy" @click="restoreSourceForm">继续使用原稿素材</button>
          </div>
          <div v-if="sourceMedia.parser_tier" class="row"><span class="badge badge-blue">{{ platformLabels[studio.source_platform] || '本地素材' }} · {{ tierLabels[sourceMedia.parser_tier] }}</span><strong>{{ sourceMedia.title }}</strong></div>
          <p v-if="sourceMedia.copy_text" class="field-hint">作品简介 · {{ sourceMedia.copy_text }}</p>
          <video v-if="sourceVideo?.url" :key="sourceVideo.url" :src="sourceVideo.url" :poster="sourceCover?.url" class="source-video" controls playsinline preload="metadata" @error="videoPreviewFailed = true" @loadedmetadata="videoPreviewFailed = false"></video>
          <p v-if="sourceMedia.video_asset_id && (videoPreviewFailed || !sourceVideo?.url)" class="field-hint" role="alert">视频已入库，暂时无法预览。请刷新记录并重新加载此创作。</p>
          <audio v-if="sourceAudio" :src="sourceAudio.url" controls preload="metadata"></audio>
          <div v-if="sourceImages.length" class="source-images"><a v-for="asset in sourceImages" :key="asset.id" :href="asset.url" target="_blank" rel="noopener"><img :src="asset.url" :alt="asset.name || '原图预览'" loading="lazy" /></a></div>
          <div class="row"><button class="btn btn-primary btn-sm" :disabled="busy || graphicBusy || !canTranscribe" @click="transcribeSource">🎙️ 千问语音转文字</button><span v-if="busy" role="status" class="field-hint">正在处理，请稍候…</span></div>
          <textarea v-model="studio.original_text" class="textarea" rows="3" :disabled="busy" placeholder="提取出的爆款口播原稿（如原链接未公开字幕，可直接把口播词粘贴或补充在这里）..."></textarea>
          <ol v-if="studio.transcript_segments_json?.length" class="transcript-segments" aria-label="带时间戳的口播原稿"><li v-for="(segment, i) in studio.transcript_segments_json" :key="i"><time>{{ timestamp(segment.start_ms) }}–{{ timestamp(segment.end_ms) }}</time> {{ segment.text }}</li></ol>
          <button v-if="studio.original_text" class="btn btn-sm" :disabled="busy" @click="goToAnalysis">进入第 ② 步 AI 爆款拆解</button>
        </div>

        <!-- Step 2: 选内置提示词 + 填商家自身情况 -> AI 拆解并转写 -->
        <div ref="analysisStep" class="card stack" tabindex="-1" style="background: var(--bg-subtle); gap: 10px">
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
                  <td><button class="btn btn-sm" :disabled="busy || graphicBusy" @click="selectHistoryStudio(s)">加载继续</button></td>
                </tr>
                <tr v-if="!studios.length"><td colspan="4" class="empty-state">暂无历史创作</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>

    <section class="card stack graphic-entry" aria-label="爆款图文复刻">
      <div class="row" style="flex-wrap: wrap; gap: 12px">
        <div class="spacer"><h3>🎨 爆款图文复刻 &amp; 多页可视化画布（一鱼两吃）</h3><p class="field-hint">把已解析的图文或视频拆解结果，变成自己的门店图文。生成 3~6 页，改字换图后高清入库。</p></div>
        <label>生成页数<select v-model.number="graphicPageCount" class="select" :disabled="busy || graphicBusy"><option v-for="n in [3, 4, 5, 6]" :key="n" :value="n">{{ n }} 页</option></select></label>
      </div>
      <div class="row" style="flex-wrap: wrap; gap: 10px">
        <button class="btn" :class="sourceImages.length || studio.source_content_type === 'image_set' ? 'btn-primary' : 'btn-soft'" :disabled="busy || graphicBusy" @click="generateGraphic('from_image_note')">一键复刻为我的多页图文</button>
        <button v-if="studio.original_text || studio.enhanced_text || Object.keys(analysis).length" class="btn btn-soft" :disabled="busy || graphicBusy" @click="generateGraphic('from_video_analysis')">✨ 顺手生成 3~6 页爆款图文</button>
        <span class="field-hint">{{ busy ? '正在处理…' : '生成按一次文案增强计费；保存、导出免费' }}</span>
      </div>
      <GraphicCanvasEditor v-if="studio.graphic_draft_json?.pages?.length" :key="graphicEditorKey" :studio-id="studio.id" :draft="studio.graphic_draft_json" :revision="studio.graphic_revision" :disabled="busy"
        @saved="onGraphicSaved" @exported="onGraphicExported" @dirty="graphicDirty = $event" @busy="graphicBusy = $event"
        @library="router.push('/merchant/assets')" @publish="openGraphicPublish" />
    </section>

    <QuickPublishModal
      :visible="showPublishModal"
      :asset-id="publishAssetId"
      :asset-ids="publishGraphicIds"
      :default-title="studio.publish_title || studio.main_title || studio.name"
      :default-desc="studio.enhanced_text || studio.original_text"
      @close="showPublishModal = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onScopeDispose, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'
import ShowcasePreviewCard from '@/components/ShowcasePreviewCard.vue'
import GraphicCanvasEditor from '@/components/GraphicCanvasEditor.vue'
import type { GraphicDraft } from '@/components/graphicCanvas'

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
const loadError = ref('')
const sourceUploadInput = ref<HTMLInputElement | null>(null)
const extractTip = ref('')
const parseSeconds = ref<number | null>(null)
type ParseProgress = { stage: string; received_bytes: number; total_bytes?: number | null }
const parseProgress = ref<ParseProgress | null>(null)
const parseProgressText = computed(() => {
  const p = parseProgress.value
  if (p?.stage === 'decode_verify') return '视频已下载，正在检查全片能否正常播放。'
  if (p?.stage === 'saving') return '正在保存素材，请稍候。'
  if (p?.stage === 'reconnecting') return `连接中断，已保留 ${(p.received_bytes / 1048576).toFixed(1)} MB，正在自动续传。`
  if (p?.stage !== 'download') return ''
  const mb = (n: number) => (n / 1048576).toFixed(1)
  return p.total_bytes ? `视频已下载 ${mb(p.received_bytes)} / ${mb(p.total_bytes)} MB` : `视频已下载 ${mb(p.received_bytes)} MB`
})
let parseTimer: number | undefined
function stopParseTimer() {
  if (parseTimer !== undefined) window.clearInterval(parseTimer)
  parseTimer = undefined
  parseSeconds.value = null
  parseProgress.value = null
}
if (typeof window !== 'undefined') onScopeDispose(stopParseTimer)
const selectedSourceId = ref<number | null>(null)
const librarySources = ref<any[]>([])
const analysisStep = ref<HTMLElement | null>(null)
const platformLabels: Record<string, string> = { douyin: '抖音', xiaohongshu: '小红书', kuaishou: '快手', weixin: '视频号', bilibili: 'B站', local: '本地上传' }
const tierLabels: Record<number, string> = { 1: '内置解析', 2: '通道解析', 3: '本地上传兜底' }
// Keep unparsed input separate from the source already attached to the studio.
const sourceForm = reactive({ mode: 'douyin_url', link: '' })
const parseDiagnosis = ref<any>(null)
const parseFailed = computed(() => !!parseDiagnosis.value && parseDiagnosis.value.status !== 'full_success')
const videoPreviewFailed = ref(false)
const parserEngineNames: Record<string, string> = { http: '公开页面解析', yt_dlp: 'yt-dlp 本地引擎', browser: '浏览器渲染', commercial: '已启用的商业接口' }
const parseStages: Record<string, string> = {
  link_check: '分享链接检查失败', invalid_link: '分享链接无效', http: '读取分享页面失败',
  network: '网络连接失败', target_mismatch: '返回的作品与分享链接不一致',
  size_limit: '素材超过单文件上限', storage_limit: '素材库剩余空间不足', interrupted: '长视频传输中断',
  public_extract: '未能从公开页面提取素材', main_media_missing: '未取得视频或图集',
  metadata_only: '仅取得标题或文案', download: '素材下载失败', decode_verify: '视频完整性校验失败',
  verification_required: '平台要求登录或验证', needs_user_action: '平台要求登录或验证',
  timeout: '处理超时', media_unavailable: '未取得可用素材', failed: '解析失败',
}
function parseStage(attempt: any) {
  const code = attempt.failed_stage || attempt.error_code || attempt.status
  return parseStages[code] || (code ? `解析未完成（${code}）` : '解析未完成')
}
const showPublishModal = ref(false)
const publishAssetId = ref<number | null>(null)
const publishGraphicIds = ref<number[]>([])
const graphicPageCount = ref(4)
const graphicDirty = ref(false), graphicBusy = ref(false), graphicEditorKey = ref(0)
let graphicAttempt: { fingerprint: string; key: string } | null = null

const studio = reactive<any>({
  id: null,
  name: '抖音爆款改写第 1 期',
  source_mode: 'douyin_url',
  source_url: '',
  source_media_json: {},
  source_assets: [],
  transcript_segments_json: [],
  original_text: '',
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
  graphic_draft_json: {},
  decoration_json: { preset: 'modern' },
  status: 'draft',
})

const analysis = computed(() => studio.analysis_json || {})
const sourceMedia = computed(() => studio.source_media_json || {})
const pendingLink = computed(() => sourceForm.mode === 'douyin_url' &&
  (parseFailed.value || sourceForm.link.trim() !== (studio.source_url || '').trim()))
const hasSource = computed(() => !!(sourceMedia.value.video_asset_id || sourceMedia.value.audio_asset_id || sourceMedia.value.image_asset_ids?.length))
const canTranscribe = computed(() => sourceForm.mode === studio.source_mode && !pendingLink.value &&
  !!(sourceMedia.value.video_asset_id || sourceMedia.value.audio_asset_id))
const sourceVideo = computed(() => {
  const id = sourceMedia.value.video_asset_id
  if (!id) return
  return (studio.source_assets || []).find((a: any) => a.id === id && a.url)
    || librarySources.value.find(a => a.id === id && a.url)
})
const sourceCover = computed(() => (studio.source_assets || []).find((a: any) => a.id === sourceMedia.value.cover_asset_id))
const sourceAudio = computed(() => (studio.source_assets || []).find((a: any) => a.id === sourceMedia.value.audio_asset_id))
const sourceImages = computed(() => (studio.source_assets || []).filter((a: any) => (sourceMedia.value.image_asset_ids || []).includes(a.id)))
function timestamp(ms: number) { const seconds = Math.floor(ms / 1000); return `${Math.floor(seconds / 60).toString().padStart(2, '0')}:${(seconds % 60).toString().padStart(2, '0')}` }
function goToAnalysis() { analysisStep.value?.focus(); analysisStep.value?.scrollIntoView({ behavior: 'smooth', block: 'start' }) }

function resetParseFeedback() {
  parseDiagnosis.value = null
  extractTip.value = ''
}

function restoreSourceForm() {
  sourceForm.mode = studio.source_mode || 'douyin_url'
  sourceForm.link = studio.source_url || ''
  selectedSourceId.value = null
  resetParseFeedback()
}

async function parseLink() {
  const link = sourceForm.link.trim()
  if (busy.value || graphicBusy.value || sourceForm.mode !== 'douyin_url' || !link) return
  busy.value = true
  parseDiagnosis.value = null
  extractTip.value = '正在读取分享页面并检查素材，请稍候。'
  const started = Date.now()
  parseSeconds.value = 0
  if (typeof window !== 'undefined') {
    let polling = false
    const timer = window.setInterval(async () => {
      parseSeconds.value = Math.floor((Date.now() - started) / 1000)
      if (!studio.id || polling || parseSeconds.value % 3 !== 0) return
      polling = true
      try {
        const progress = await api.get<ParseProgress>(`/api/v1/merchant/viral-clone/studios/${studio.id}/parse-progress`)
        if (parseTimer === timer && progress.stage !== 'idle') parseProgress.value = progress
      } catch {
        // A missing progress snapshot must not cancel or resubmit the import.
      } finally { polling = false }
    }, 1000)
    parseTimer = timer
  }
  try {
    await ensureSaved()
    const result = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/parse-link`, { source_url: link })
    stopParseTimer()
    const diagnosis = result.parse_result || {}
    const media = result.source_media_json || {}
    const video = media.video_asset_id && diagnosis.video_asset_id === media.video_asset_id
    const images = media.image_asset_ids?.length && media.image_asset_ids.length === diagnosis.image_asset_ids?.length
      && media.image_asset_ids.every((id: number, i: number) => diagnosis.image_asset_ids[i] === id)
    if (diagnosis.status === 'full_success' && (video || images)) {
      selectStudio(result)
      parseDiagnosis.value = { ...diagnosis, status: 'full_success' }
      const engine = parserEngineNames[diagnosis.source_engine] || '链接解析'
      extractTip.value = video ? `${engine} · 已保存视频，尚未转写口播。点击「千问语音转文字」提取口播。` : `${engine} · 已保存图集，可继续复刻图文。`
    } else {
      parseDiagnosis.value = diagnosis.status && diagnosis.status !== 'full_success'
        ? diagnosis : { ...diagnosis, status: 'failed', failed_stage: 'main_media_missing' }
      extractTip.value = diagnosis.status === 'metadata_only' ? '仅取得参考文案，未保存新素材。' : '未关联新素材，已保留原稿。'
      if (!hasSource.value && !studio.original_text && result.original_text) studio.original_text = result.original_text
    }
    // The import response already contains the bound assets. A slow sidebar
    // refresh must not leave the playback and retry controls disabled.
    void Promise.allSettled([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    const network = !e.status
    const full = e.code === 20004
    parseDiagnosis.value = { status: 'failed', failed_stage: full ? 'storage_limit' : network ? 'network' : 'failed',
      next_action: full ? '请释放素材库空间后重试。' : '请刷新记录确认处理结果后重试。' }
    extractTip.value = e.message && e.message !== 'Failed to fetch' ? e.message : '未收到解析结果。'
    pushToast(extractTip.value, 'error')
  }
  finally { stopParseTimer(); busy.value = false }
}

async function attachSources(ids: number[]) {
  if (busy.value || graphicBusy.value) return
  busy.value = true
  try {
    await ensureSaved()
    selectStudio(await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/source-assets`, { asset_ids: ids }))
    extractTip.value = '素材已关联，可继续转写视频或音频。'
    await loadAll()
  } catch (e: any) { pushToast(e.message || '素材关联失败', 'error') }
  finally { busy.value = false }
}

async function uploadSources(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || [])
  if (!files.length || busy.value || graphicBusy.value) return
  if (files.length > 100 || (files.length > 1 && files.some(f => !f.type.startsWith('image/')))) return pushToast('请选择一个音视频，或最多 100 张图片', 'warn')
  if (files.some(f => !/^(image|audio|video)\//.test(f.type) || f.size > (f.type.startsWith('image/') ? 20 : 200) * 1024 * 1024)) return pushToast('素材类型或大小不符合限制', 'warn')
  busy.value = true
  try {
    await ensureSaved()
    const ids: number[] = []
    for (const file of files) {
      const form = new FormData(); form.append('file', file)
      ids.push((await api.post('/api/v1/merchant/assets/upload', form, { isFormData: true })).id)
    }
    selectStudio(await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/source-assets`, { asset_ids: ids }))
    extractTip.value = '素材已上传并保存至私有素材库。'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '上传失败，已上传的素材可在素材库继续选用', 'error') }
  finally { busy.value = false; input.value = '' }
}

async function transcribeSource() {
  if (busy.value || graphicBusy.value || !canTranscribe.value) return
  const sourceId = sourceMedia.value.video_asset_id || sourceMedia.value.audio_asset_id
  busy.value = true
  try {
    await ensureSaved()
    if (!canTranscribe.value || sourceId !== (sourceMedia.value.video_asset_id || sourceMedia.value.audio_asset_id)) {
      extractTip.value = '创作素材已更新，请核对素材后再转写。'
      return
    }
    const result = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/transcribe`, {}, { idempotencyKey: makeIdempotencyKey('vc_asr') })
    selectStudio(result)
    extractTip.value = result.transcript_demo ? '当前为演示转写，非素材真实识别结果。' : result.status === 'pending' ? '转写仍在处理中，请稍后刷新。' : '口播原稿已回填，可进入第 ② 步。'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '转写未完成，请刷新任务状态后重试', 'error'); await refreshMerchantSummary() }
  finally { busy.value = false }
}

function selectPromptTpl(pt: any) {
  studio.prompt_template_key = pt.key
  studio.style_template = pt.name
}

function createNewStudio() {
  if (busy.value || graphicBusy.value) return
  if (graphicDirty.value && !confirm('当前图文有未保存修改，确定新建创作？')) return
  graphicDirty.value = false
  graphicEditorKey.value++
  studio.graphic_draft_json = {}
  videoPreviewFailed.value = false
  studio.source_url = ''
  studio.source_media_json = {}
  studio.source_content_type = 'video'
  studio.source_platform = ''
  studio.source_assets = []
  studio.transcript_segments_json = []
  studio.id = null
  studio.original_text = ''
  studio.source_mode = 'douyin_url'
  studio.graphic_revision = undefined
  graphicAttempt = null
  publishGraphicIds.value = []
  publishAssetId.value = null
  showPublishModal.value = false
  studio.name = `爆款改写 ${new Date().toLocaleTimeString()}`
  studio.enhanced_text = ''
  studio.audio_url = ''
  studio.video_url = ''
  studio.video_asset_id = null
  studio.asset_id = null
  studio.analysis_json = {}
  studio.status = 'draft'
  restoreSourceForm()
}

function selectHistoryStudio(s: any) { if (!busy.value && !graphicBusy.value) selectStudio(s) }
function selectStudio(s: any, syncSource = true) {
  if (studio.id !== s.id) {
    if (graphicBusy.value) return
    if (graphicDirty.value && !confirm('当前图文有未保存修改，确定切换创作？')) return
    graphicDirty.value = false
    graphicEditorKey.value++
  }
  const previousVideo = sourceVideo.value?.url
  Object.assign(studio, {
    original_text: '', enhanced_text: '', audio_url: '', video_url: '', video_asset_id: null, asset_id: null,
    source_url: '', source_mode: 'douyin_url', source_media_json: {}, source_content_type: 'video', source_platform: '',
    source_assets: [], transcript_segments_json: [], graphic_revision: undefined,
    ...s,
    analysis_json: s.analysis_json || {},
    decoration_json: s.decoration_json || { preset: 'modern' },
    graphic_draft_json: s.graphic_draft_json || {},
  })
  if (sourceVideo.value?.url !== previousVideo) videoPreviewFailed.value = false
  if (syncSource) restoreSourceForm()
}

function openQuickPublish() {
  publishGraphicIds.value = []
  publishAssetId.value = studio.video_asset_id || studio.asset_id || null
  if (!publishAssetId.value) return pushToast('请先完成第 ④ 步合成口播成片', 'warn')
  showPublishModal.value = true
}

function onGraphicSaved(draft: GraphicDraft, revision?: string) { studio.graphic_draft_json = draft; studio.graphic_revision = revision; graphicDirty.value = false }
async function onGraphicExported() { await Promise.all([loadAll(), refreshMerchantSummary()]) }
function openGraphicPublish(ids: number[]) { publishAssetId.value = null; publishGraphicIds.value = [...ids]; showPublishModal.value = true }
async function generateGraphic(mode: 'from_image_note' | 'from_video_analysis') {
  if (busy.value || graphicBusy.value) return
  if (studio.graphic_draft_json?.pages?.length && !confirm('重新生成将替换当前图文草稿，已入库图片会保留。继续？')) return
  busy.value = true
  try {
    const settings = { mode, page_count: graphicPageCount.value, aspect_ratio: studio.graphic_draft_json?.aspect_ratio || '3:4', theme: studio.graphic_draft_json?.theme || 'warm_cafe' }
    const saved = await ensureSaved()
    const context = Object.fromEntries(['id', 'original_text', 'enhanced_text', 'analysis_json', 'merchant_store_name', 'merchant_product', 'merchant_selling_points', 'merchant_industry', 'target_audience'].map(key => [key, saved[key]]))
    const fingerprint = JSON.stringify({ settings, context, source: { title: saved.source_media_json?.title, copy_text: saved.source_media_json?.copy_text } })
    if (!graphicAttempt || graphicAttempt.fingerprint !== fingerprint) graphicAttempt = { fingerprint, key: makeIdempotencyKey('vc_graphic') }
    const result = await api.post(`/api/v1/merchant/viral-clone/studios/${studio.id}/graphic-draft`, settings, { idempotencyKey: graphicAttempt.key })
    if (result.graphic_pending) { pushToast('图文仍在生成中，请稍后刷新记录', 'info'); return }
    graphicAttempt = null
    graphicDirty.value = false
    selectStudio(result); graphicEditorKey.value++
    pushToast('多页图文已生成，可改字、换图并导出', 'success')
    await loadAll()
  } catch (e: any) { if (e.status && e.status < 500) graphicAttempt = null; pushToast(e.message || '图文生成失败', 'error') }
  finally { busy.value = false; await refreshMerchantSummary() }
}

async function ensureSaved(manual = false) {
  const payload = {
    name: studio.name,
    // Changing the source on PUT clears existing media and transcripts on the server.
    ...(manual ? { source_mode: 'manual', source_url: '' } : !studio.id ? { source_mode: 'douyin_url' } : {}),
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
  selectStudio(saved, false)
  return saved
}

async function runStep(step: 'extract' | 'enhance' | 'voice' | 'render') {
  if (busy.value || graphicBusy.value) return
  busy.value = true
  try {
    const saved = await ensureSaved(sourceForm.mode === 'manual')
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
  if (busy.value || graphicBusy.value) return
  busy.value = true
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
  } finally { busy.value = false }
}

let resourceRequest = 0
async function loadAll() {
  const request = ++resourceRequest
  const paths = ['/api/v1/merchant/viral-clone/studios', '/api/v1/merchant/viral-clone/prompt-templates', '/api/v1/merchant/assets']
  const results = await Promise.allSettled(paths.map(path => api.get(path, { page_size: 100 })))
  if (request !== resourceRequest) return
  const items = (value: any) => Array.isArray(value) ? value : value?.items || []
  if (results[0].status === 'fulfilled') studios.value = items(results[0].value)
  if (results[1].status === 'fulfilled' && items(results[1].value).length) promptTemplates.value = items(results[1].value)
  if (results[2].status === 'fulfilled') librarySources.value = items(results[2].value).filter((a: any) => ['video', 'audio'].includes(a.media_type || a.file_type))
  const failed = results.find(result => result.status === 'rejected')
  loadError.value = failed?.status === 'rejected' ? `部分数据加载失败：${failed.reason?.message || '请检查网络后重试'}，已有记录已保留。` : ''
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
.source-video { width: 100%; max-height: 320px; border-radius: 8px; background: #111; }
.parse-failure { display: grid; justify-items: start; gap: 6px; padding: 12px; border-radius: 8px; background: var(--bg-card); }
.parse-failure p, .parse-failure ul { margin: 0; font-size: 13px; overflow-wrap: anywhere; }
.parse-failure ul { padding-left: 18px; color: var(--text-secondary); }
.source-images { display: grid; grid-template-columns: repeat(auto-fill, minmax(96px, 1fr)); gap: 8px; }
.source-images img { width: 100%; height: 112px; object-fit: cover; border-radius: 8px; }
.source-upload { display: grid; gap: 6px; margin: 8px 0; }
.source-file-input { display: none; }
.source-drop-card { display: grid; justify-items: center; gap: 10px; width: 100%; padding: 24px 16px; border: 2px dashed #d4c4c5; border-radius: 16px; background: #fffafa; color: inherit; font: inherit; cursor: pointer; text-align: center; }
.source-drop-card:hover, .source-drop-card:focus-visible { border-color: var(--brand-red); background: #fff3f3; outline: 2px solid #c62d3320; }
.source-drop-card:disabled { opacity: .65; cursor: wait; }.source-drop-card span, .source-drop-card small { color: #64748b; font-size: 12px; }
.source-drop-card .upload-symbol { font-size: 28px; color: var(--brand-red); }.source-drop-card strong { font-size: 15px; }
.transcript-segments { max-height: 220px; overflow: auto; margin: 0; padding-left: 22px; font-size: 13px; }
.transcript-segments li { margin: 6px 0; }
.transcript-segments time { font-variant-numeric: tabular-nums; color: var(--text-secondary); }
</style>
