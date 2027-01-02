<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>发现适合你的下一份灵感 · AI 视频生成画廊</h2>
        <div class="page-subtitle">内置 AI 探店视频、AI 短剧带货、综合团购短片三大分类 68 套行业保密提示词模板；看样片选风格，填一句产品信息即出片并一键多平台发布</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="router.push('/merchant/group-buy')">去团购 POI 挂载</button>
        <button class="btn btn-sm" @click="router.push('/merchant/matrix')">去视频矩阵发布</button>
        <button class="btn btn-sm" @click="loadAll">刷新模板与成片</button>
      </div>
    </div>

    <!-- 顶部分类标签：AI 探店视频 / AI 短剧带货 / 综合团购短片 -->
    <div class="card row" style="gap: 10px; padding: 12px 16px; flex-wrap: wrap">
      <button
        v-for="cat in VIDEO_TYPES"
        :key="cat.code"
        class="btn"
        :class="activeApp === cat.code ? 'btn-primary' : ''"
        @click="switchApp(cat.code)"
      >
        <span>{{ cat.icon }} {{ cat.label }}</span>
        <span class="badge" :class="activeApp === cat.code ? 'badge-gray' : 'badge-blue'" style="margin-left: 6px">{{ cat.tag }}</span>
      </button>
      <div class="spacer"></div>
      <span class="field-hint">{{ currentTypeMeta.desc }}</span>
    </div>

    <!-- 百炼真实 API 生成标杆短视频案例条 -->
    <div v-if="videoShowcaseItems.length && tab === 'templates'" class="card stack" style="gap: 10px; background: linear-gradient(135deg, #fff8f6, #ffffff)">
      <div class="row" style="justify-content: space-between">
        <strong style="font-size: 14px">🎬 真实 AI 视频大模型生成标杆样片（点击直接在线播放，觉得好立刻做同款）</strong>
        <span class="badge badge-red">百炼实时 API 实测出片</span>
      </div>
      <div class="row" style="flex-wrap: wrap" aria-label="标杆样片范围">
        <button class="btn btn-sm" :class="showcaseScope === 'all' ? 'btn-primary' : ''" :aria-pressed="showcaseScope === 'all'" @click="showcaseScope = 'all'">全部 {{ videoShowcaseItems.length }} 类标杆样片</button>
        <button class="btn btn-sm" :class="showcaseScope === 'current' ? 'btn-primary' : ''" :aria-pressed="showcaseScope === 'current'" @click="showcaseScope = 'current'">当前分类</button>
      </div>
      <div class="showcase-strip">
        <div v-for="sc in activeShowcaseItems" :key="sc.id" class="showcase-card">
          <button class="showcase-thumb-wrap" :aria-label="`播放${sc.title}`" @click="openVideoPreview(sc)">
            <img :src="sc.cover_url" :alt="sc.title" class="showcase-img" />
            <span class="play-pill">▶</span>
          </button>
          <div class="showcase-body">
            <div class="row" style="justify-content: space-between">
              <span class="badge badge-red">{{ sc.category }}</span>
              <span class="badge badge-gray">{{ sc.provider_label }}</span>
            </div>
            <strong style="font-size: 13px; margin-top: 4px">{{ sc.title }}</strong>
            <div class="field-hint" style="margin-top: 2px">{{ sc.prompt_hint }}</div>
            <div class="row" style="margin-top: 8px; gap: 6px">
              <button v-if="sc.media_url" class="btn btn-sm" @click="openVideoPreview(sc)">▶ 播放真实样片</button>
              <button class="btn btn-primary btn-sm" @click="useShowcaseAsSameStyle(sc)">做同款 ↗</button>
            </div>
          </div>
        </div>
      </div>
      <div v-if="!activeShowcaseItems.length" class="field-hint">当前分类暂无样片，可切换查看全部标杆样片。</div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 选行业视频模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填产品信息做同款 · ${selectedTpl.title}` : '2. 自由描述出片' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的成片库（{{ creations.length }}）</button>
    </div>

    <!-- 1. 3:4 竖版商业视频画廊（严格对标图 2 / 图 3） -->
    <div v-if="tab !== 'mine'" class="stack" style="gap: 12px">
      <div class="card stack" style="gap: 10px; padding: 14px 16px">
        <div class="pill-bar">
          <span class="pill-label">行业分类</span>
          <button class="cat-pill" :class="{ active: tplCategory === '' }" @click="tplCategory = ''">全部</button>
          <button v-for="c in categories" :key="c" class="cat-pill" :class="{ active: tplCategory === c }" @click="tplCategory = c">{{ c }}</button>
        </div>
        <div class="row" style="gap: 12px; flex-wrap: wrap">
          <div class="row" style="gap: 8px">
            <span class="pill-label">内容风格</span>
            <select v-model="tplStyle" class="select" style="width: 150px">
              <option value="">全部风格</option>
              <option v-for="st in styles" :key="st" :value="st">{{ st }}</option>
            </select>
          </div>
          <div class="spacer"></div>
          <input v-model="tplSearch" class="input" style="width: 260px; border-radius: 999px" placeholder="🔍 搜索你想创作的行业或剧情" />
          <button class="btn btn-sm" @click="leaveSameStyle(); tab = 'create'">跳过模板自由出片</button>
        </div>
      </div>

      <div class="gallery-grid">
        <div v-for="t in filteredTemplates" :key="t.id" class="tpl-card" @click="pickTemplate(t)">
          <div class="tpl-cover-wrap">
            <img :src="coverFor(t)" :alt="t.title" class="tpl-cover" loading="lazy" />
            <span class="tpl-ratio-badge">{{ t.duration_sec || 15 }} 秒</span>
            <button
              v-if="sampleVideoFor(t)"
              class="tpl-play-btn"
              title="预览案例短片"
              @click.stop="openVideoPreview({ title: t.title, media_url: sampleVideoFor(t), cover_url: coverFor(t) })"
            >
              ▶
            </button>
          </div>
          <div class="tpl-meta">
            <div class="row" style="justify-content: space-between; font-size: 11px; color: var(--text-muted)">
              <span>{{ t.category }}</span>
              <span>{{ t.duration_sec || 15 }} 秒</span>
            </div>
            <div class="tpl-title">{{ t.title }}</div>
            <div class="row" style="justify-content: space-between; margin-top: 8px; align-items: center">
              <span class="field-hint" style="font-size: 11px">{{ t.style }}</span>
              <span class="do-same-link">做同款 ↗</span>
            </div>
          </div>
        </div>
        <div v-if="!filteredTemplates.length" class="empty-state" style="grid-column: 1 / -1">暂无匹配模板</div>
      </div>
    </div>

    <Teleport to="body"><Transition name="creator-slide"><div v-if="tab === 'create'" class="creator-mask" @click.self="tab='templates'" @keydown.esc="tab='templates'">
      <section ref="creatorPanel" tabindex="-1" @keydown.tab="trapCreatorFocus" class="video-creator" role="dialog" aria-modal="true" aria-label="创作视频">
        <header class="creator-header"><h2><button class="creator-close" aria-label="关闭创作视频" @click="tab='templates'">×</button> 创作视频</h2><span>{{ sameStyleSource ? `做同款 · ${sameStyleSource.title}` : '自由创作' }}</span></header>
        <div class="creator-columns">
          <div class="creator-content">
            <div class="form-grid"><label class="form-field">作品名称<input v-model="form.title" class="input" placeholder="给这支视频起个名字" maxlength="200" /></label><label class="form-field">门店名称<input v-model="form.variables.store_name" class="input" placeholder="填写你的门店名称" /></label></div>
            <select v-if="onSaleProducts.length" class="select" aria-label="套用团购商品" @change="fillFromGroupBuy(($event.target as HTMLSelectElement).value)"><option value="">套用本店团购商品</option><option v-for="p in onSaleProducts" :key="p.id" :value="p.id">{{ p.title }}</option></select>
            <details v-if="sameStyleSource" class="template-details"><summary>模板信息 · {{ sameStyleSource.title }}</summary><div v-for="field in sameStyleFields.filter(f=>f.key!=='store_name')" :key="field.key" class="form-field"><label>{{ field.label }}{{ field.required?' *':'' }}</label><input v-model="form.variables[field.key]" class="input" :placeholder="field.placeholder" /></div><button class="btn btn-sm" @click="leaveSameStyle">切回自由创作</button></details>
            <div class="script-heading"><label for="creation-prompt">台词剧本</label><select id="prompt-format" v-model="promptFormat" class="select" aria-label="分镜格式"><option value="natural">自然语言分镜（推荐）</option><option value="structured">H3 结构化格式</option></select></div>
            <textarea id="creation-prompt" v-model="form.prompt" @input="trackManualPromptEdit" class="textarea script-area" rows="10" maxlength="10000" placeholder="写下想让顾客听到的话，或描述画面与镜头…"></textarea>
            <PromptOptimizer :app-code="activeApp" :raw-prompt="form.prompt" :variables="form.variables" :duration-sec="Number(form.duration_sec)" :aspect-ratio="form.aspect_ratio" :collapsed="true" @optimized="applyOptimized" @restore="form.prompt = $event" />
            <button v-if="sameStyleSource" class="btn btn-sm" @click="resetSameStylePrompt">按当前信息还原分镜</button>
            <section v-if="form.generation_mode==='first_last_frame'" class="frame-section"><div class="frame-slots"><button class="frame-slot" @click="openAssets('first')"><img v-if="assetImage(form.first_frame_asset_id)" :src="assetImage(form.first_frame_asset_id)" alt="首帧" /><span>{{ form.first_frame_asset_id?'替换首帧':'＋ 添加首帧' }}</span></button><button class="btn frame-swap" aria-label="互换首尾帧" @click="swapFrames">⇄</button><button class="frame-slot" @click="openAssets('last')"><img v-if="assetImage(form.last_frame_asset_id)" :src="assetImage(form.last_frame_asset_id)" alt="尾帧" /><span>{{ form.last_frame_asset_id?'替换尾帧':'＋ 添加尾帧' }}</span></button></div><div class="row"><button class="btn btn-sm" @click="form.first_frame_asset_id=null">移除首帧</button><button class="btn btn-sm" @click="form.last_frame_asset_id=null">移除尾帧</button></div></section>
            <section v-else-if="form.generation_mode==='reference_images'" class="reference-section"><div class="row"><strong>参考图片 {{ form.ref_asset_ids.length }}/{{ selectedModel?.max_ref_images ?? 9 }}</strong><button class="btn btn-sm" @click="openAssets('references')">＋ 上传 / 选择图片</button></div><div class="reference-thumbs"><button v-for="(id,index) in form.ref_asset_ids" :key="id" @click="openAssets('references')"><img v-if="assetImage(id)" :src="assetImage(id)" :alt="`参考图 ${index+1}`" /><span>{{ index+1 }} · #{{ id }}</span></button></div></section>
            <p v-if="inactiveImageCount" class="retained-images">已保留 {{ inactiveImageCount }} 张其他方式的图片，切回对应方式可继续编辑。</p>
            <label class="form-field">补充要求<textarea v-model="form.extra_notes" class="textarea" rows="3" maxlength="4000" placeholder="例如：暖色自然光，避免夸张运镜…"></textarea></label>
          </div>
          <aside class="creator-settings"><h3>输出设置</h3><label>生成模型</label><button class="model-choice" @click="showModelPicker=true"><strong>{{ selectedModel?.short_label || selectedModel?.label || '选择生成模型' }}</strong><span>{{ selectedModel?.channel_name || selectedModel?.provider_label }} · 切换 ↗</span><small>{{ currentEstimate.unitLabel }}</small></button>
            <label>生成方式</label><div class="generation-modes"><button v-for="mode in generationModes" :key="mode.value" :class="{active:form.generation_mode===mode.value,unsupported:selectedModel?.supported_modes && !selectedModel.supported_modes.includes(mode.value)}" @click="form.generation_mode=mode.value">{{ mode.label }}</button></div>
            <div v-if="generationWarning" class="generation-warning" role="alert">{{ generationWarning }}<button class="btn btn-sm" @click="recommendModel">推荐支持的模型</button></div>
            <div class="form-grid"><label class="form-field">画面比例<select v-model="form.aspect_ratio" class="select"><option v-for="ratio in ratioOptions" :key="ratio">{{ ratio }}</option></select></label><label class="form-field">清晰度（分辨率）<select v-model="form.resolution" class="select"><option v-for="res in selectedModel?.resolutions?.length?selectedModel.resolutions:['480p','720p','768p','1080p']" :key="res" :value="res">{{ ({'768p':'768p（清晰试稿）','1080p':'1080p（高清商业成片，≤15秒）','720p':'720p（标准竖屏）','480p':'480p（低分辨率试构图）'} as Record<string,string>)[res] || res }}</option></select></label></div>
            <label class="form-field">视频时长<div class="row"><select v-model.number="form.duration_sec" class="select"><option v-if="!durationOptions.includes(Number(form.duration_sec))" :value="form.duration_sec">{{ form.duration_sec }} 秒</option><option v-for="seconds in durationOptions" :key="seconds" :value="seconds">{{ seconds }} 秒</option></select><input v-if="form.generation_mode!=='first_last_frame'" v-model.number="form.duration_sec" class="input" type="number" :min="durationMin" :max="durationMax" aria-label="自定义时长" /></div></label>
            <label class="audio-setting"><span>生成音频<small>{{ selectedModel?.audio_mode==='fixed_on'?'模型固定生成音频':selectedModel?.audio_mode==='unsupported'?'此模型不支持生成音频':'同步生成声音' }}</small></span><input type="checkbox" role="switch" :checked="selectedModel?.audio_mode==='fixed_on' || !!form.generate_audio" :disabled="selectedModel?.audio_mode!=='toggle'" @change="form.generate_audio=($event.target as HTMLInputElement).checked" /></label>
            <label v-if="selectedModel?.provider_type==='qlmai'" class="row"><input type="checkbox" v-model="form.optimize_prompt" />开启官方提示词优化</label>
            <div class="creator-price"><span>预计使用积分</span><strong>{{ quote?.estimated_total || currentEstimate.total }}</strong><small>本次扣费以确认报价为准，失败自动退回</small></div>
            <QuoteSummary :quote="quote" :message="quoteMessage" :loading="quoteLoading" :estimate="currentEstimate.total" @refresh="refreshQuote" />
          </aside>
        </div>
        <footer class="creator-footer"><CreativeDraftBar :entry="'video_drawer'" :app-code="activeApp" :title="form.title" :form="draftForm" :existing-id="form.draft_id" :existing-version="form.draft_version" @restore="restoreDraft" @saved="form.draft_id=$event.id;form.draft_version=$event.version" /><button v-if="retryAvailable" class="btn" @click="retryUnknownCreation">查询上次提交</button><button class="btn btn-primary generate-button" :disabled="submitting || modelsLoading || !canSubmit || !!generationWarning || retryAvailable" @click="submitVideo">{{ submitting?'生成中…':'生成视频 ↗' }}</button></footer>
        <ModelPickerModal :open="showModelPicker" :models="videoModels" :duration-sec="Number(form.duration_sec)" :selected-key="modelSelection" @select="modelSelection=$event" @close="showModelPicker=false" />
        <AssetPickerModal :open="assetPickerOpen" :selected="pickerSelection" :max="pickerTarget==='references'?(selectedModel?.max_ref_images || 9):1" :mode="form.generation_mode" @select="selectAssets" @uploaded="assets.push($event)" @close="assetPickerOpen=false" />
      </section>
    </div></Transition></Teleport>

    <!-- 3. 我的成片库（支持全站一键发布 + 一键挂载团购 POI） -->
    <div v-if="tab === 'mine'" class="card">
      <div class="card-title">{{ currentTypeMeta.label }}成片记录</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>任务号</th><th>标题</th><th>模式</th><th>关联套餐</th><th>状态</th><th>扣点</th><th>成片操作</th></tr></thead>
          <tbody>
            <tr v-for="c in creations" :key="c.id">
              <td class="mono">{{ c.task_id }}</td>
              <td><strong>{{ c.title }}</strong></td>
              <td><span class="badge badge-blue">{{ c.mode === 'template' ? '行业模板' : '自由创作' }}</span></td>
              <td class="field-hint">{{ productNameById(c.product_id) }}</td>
              <td><span class="badge badge-green">{{ c.status }}</span></td>
              <td class="mono">{{ c.charged_points }}</td>
              <td>
                <div class="creation-actions">
                  <a v-if="c.result_url" :href="c.result_url" target="_blank" class="btn btn-sm">播放 / 下载</a>
                  <span v-if="c.in_library === true" class="badge badge-green">已入素材库</span>
                  <button v-else-if="c.asset_id" class="btn btn-soft" :disabled="addingAssets.has(c.asset_id)" @click="ensureInLibrary(c)">{{ addingAssets.has(c.asset_id) ? '加入中…' : '+ 加入素材库' }}</button>
                  <button v-if="c.asset_id" class="btn btn-sm btn-primary" :disabled="addingAssets.has(c.asset_id)" @click="openQuickPublish(c)">🚀 一键发布</button>
                  <button v-if="c.asset_id && pois.length" class="btn btn-sm btn-soft" :disabled="addingAssets.has(c.asset_id)" @click="openPublishModal(c)">挂团购 POI</button>
                  <button v-if="c.asset_id" class="btn btn-sm" :disabled="addingAssets.has(c.asset_id)" @click="goToMatrix(c)">去视频矩阵</button>
                </div>
              </td>
            </tr>
            <tr v-if="!creations.length"><td colspan="7" class="empty-state">暂无成片记录，挑一套视觉模板做同款吧</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 案例视频播放弹窗 -->
    <div v-if="videoPreviewTarget" class="modal-mask" @click.self="videoPreviewTarget = null">
      <div class="modal-box" style="max-width: 440px; text-align: center">
        <div class="modal-header">
          <h3>{{ videoPreviewTarget.title }}</h3>
          <button class="btn btn-sm" @click="videoPreviewTarget = null">关闭</button>
        </div>
        <video
          v-if="videoPreviewTarget.media_url"
          :src="videoPreviewTarget.media_url"
          :poster="videoPreviewTarget.cover_url"
          controls
          autoplay
          playsinline
          style="width: 100%; max-height: 68vh; border-radius: 12px; background: #000"
        ></video>
        <div v-else class="empty-state">该模板暂未配置样片视频</div>
      </div>
    </div>

    <!-- 一键挂载团购 POI 弹窗 -->
    <div v-if="pubTarget" class="modal-mask" @click.self="pubTarget = null">
      <div class="modal-box">
        <div class="modal-header">
          <h3>一键挂载团购套餐与门店 POI 发布</h3>
          <button class="btn btn-sm" @click="pubTarget = null">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field full"><label>发布标题</label><input v-model="pubForm.title" class="input" /></div>
          <div class="form-field">
            <label>挂载门店 POI</label>
            <select v-model.number="pubForm.poi_id" class="select">
              <option v-for="p in pois" :key="p.id" :value="p.id">{{ p.poi_name }}</option>
            </select>
          </div>
          <div class="form-field">
            <label>关联团购套餐（仅列在售套餐）</label>
            <select v-model.number="pubForm.product_id" class="select">
              <option :value="0">仅挂门店 POI</option>
              <option v-for="pr in onSaleProducts" :key="pr.id" :value="pr.id">{{ pr.title }} (¥{{ (pr.price_fen / 100).toFixed(2) }})</option>
            </select>
          </div>
          <div class="form-field full"><label>视频配文</label><textarea v-model="pubForm.content" class="textarea" rows="2"></textarea></div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="pubTarget = null">取消</button>
          <button class="btn btn-primary" @click="submitGroupBuyPublish">确认提交团购挂载</button>
        </div>
      </div>
    </div>

    <!-- 全站统一多平台一键发布弹窗 -->
    <QuickPublishModal
      :visible="showQuickPub"
      :asset-id="quickPubTarget?.asset_id || null"
      :default-title="quickPubTarget?.title || ''"
      :default-product-id="quickPubTarget?.product_id || null"
      @close="showQuickPub = false"
    />
  </div>
</template>

<script setup lang="ts">
import AssetPickerModal from '@/components/AssetPickerModal.vue'
import CreativeDraftBar from '@/components/CreativeDraftBar.vue'
import ModelPickerModal from '@/components/ModelPickerModal.vue'
import QuoteSummary from '@/components/QuoteSummary.vue'
import PromptOptimizer from '@/components/PromptOptimizer.vue'
import { modelEstimate, useCreativeQuote, type PricedModel } from '@/utils/creativePricing'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'

type VideoAppCode = 'shop_review' | 'short_drama' | 'video_gen'
type VideoModel = PricedModel & { supported_modes?: string[]; audio_mode?: string; max_ref_images?: number; short_label?: string; family?: string; duration_range?: string; model_code: string; channel_id?: number | null; provider_type?: string; provider_label?: string; channel_name?: string; label: string; description: string; is_default: boolean; min_duration_sec?: number; max_duration_sec?: number; ratios?: string[]; resolutions?: string[]; durations?: number[] }

const VIDEO_TYPES: Array<{ code: VideoAppCode; label: string; icon: string; tag: string; desc: string }> = [
  { code: 'shop_review', label: 'AI 探店视频', icon: '🎥', tag: '进店实拍种草', desc: '第一人称进店实拍、菜品/服务近景特写、自然口播种草，强引流到店' },
  { code: 'short_drama', label: 'AI 短剧带货', icon: '🎬', tag: '强冲突反转逼单', desc: '前 3 秒生活痛点/剧情反转吸引停留，顺滑植入产品与团购价强逼单' },
  { code: 'video_gen', label: '综合团购短片', icon: '⚡', tag: '全行业通用', desc: '开业大促、限时秒杀、同城生活多场景通用爆款模板库' },
]

const route = useRoute()
const router = useRouter()

const initialApp = (route.meta.videoApp as VideoAppCode) || 'shop_review'
const activeApp = ref<VideoAppCode>(initialApp)
const currentTypeMeta = computed(() => VIDEO_TYPES.find((x) => x.code === activeApp.value) || VIDEO_TYPES[0])

const tab = ref<'templates' | 'create' | 'mine'>('templates')
const creatorPanel=ref<HTMLElement|null>(null)
let creatorFocus:HTMLElement|null=null,previousOverflow=''
watch(tab,async value=>{
  if(typeof document==='undefined'||!document.body)return
  if(value==='create'){creatorFocus=document.activeElement as HTMLElement;previousOverflow=document.body.style.overflow;document.body.style.overflow='hidden';await nextTick();creatorPanel.value?.focus()}
  else{document.body.style.overflow=previousOverflow;creatorFocus?.focus()}
})
function trapCreatorFocus(event:KeyboardEvent){if(assetPickerOpen.value||showModelPicker.value)return;const nodes=Array.from(creatorPanel.value?.querySelectorAll<HTMLElement>('button:not(:disabled),input:not(:disabled),textarea,select,[tabindex="0"]')||[]).filter(node=>node.offsetParent!==null);const first=nodes[0],last=nodes.at(-1);if(event.shiftKey&&(document.activeElement===first||document.activeElement===creatorPanel.value)){event.preventDefault();last?.focus()}else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first?.focus()}}
onBeforeUnmount(()=>{if(typeof document!=='undefined'&&document.body)document.body.style.overflow=previousOverflow})
const templates = ref<any[]>([])
const showcaseItems = ref<any[]>([])
const showcaseScope = ref<'all' | 'current'>('all')
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const gbProducts = ref<any[]>([])
const onSaleProducts = computed(() => gbProducts.value.filter((p) => p.status === 'on_sale'))
const importedProductId = ref<number | null>(null)
const pois = ref<any[]>([])
const stores = ref<any[]>([])
const pubTarget = ref<any>(null)
const pubForm = reactive({ title: '', poi_id: 0, product_id: 0, content: '' })
const tplSearch = ref('')
const tplCategory = ref('')
const tplStyle = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)
const videoPreviewTarget = ref<any>(null)
const showQuickPub = ref(false)
const quickPubTarget = ref<any>(null)

const videoShowcaseItems = computed(() => showcaseItems.value.filter((x) => x.media_type === 'video' && x.media_url))
const activeShowcaseItems = computed(() => showcaseScope.value === 'all'
  ? videoShowcaseItems.value
  : videoShowcaseItems.value.filter((x) => x.app_code === activeApp.value))

const form = reactive<any>({
  generation_mode: 'text', first_frame_asset_id: null, last_frame_asset_id: null, generate_audio: null, extra_notes: '', draft_id: null,
  title: '',
  model_code: '',
  channel_id: null,
  duration_sec: 15,
  resolution: '768p',
  optimize_prompt: false,
  aspect_ratio: '9:16',
  prompt: '',
  variables: {} as Record<string, string>,
  ref_asset_ids: [] as number[],
})

const promptFormat = ref<'natural' | 'structured'>('natural')
function normalizeResolution() {
  if ((!selectedModel.value?.provider_type || selectedModel.value.provider_type === 'qlmai') && Number(form.duration_sec) > 15 && ['1080p', '960p'].includes(form.resolution)) {
    form.resolution = '768p'
    pushToast('超过 15 秒已自动切换为 768p，保留清晰画质。', 'info')
  }
}
watch(() => [form.duration_sec, form.resolution], normalizeResolution, { flush: 'sync' })

const videoModels = ref<VideoModel[]>([])
const modelsLoading = ref(true)
const showModelPicker = ref(false)
const selectedModel = computed(() => videoModels.value.find((model) => model.model_code === form.model_code && (model.channel_id ?? null) === form.channel_id))
function modelKey(model: { channel_id?: number | null; model_code: string }) { return `${model.channel_id ?? 'legacy'}:${model.model_code}` }
const modelSelection = computed({
  get: () => form.model_code ? modelKey(form) : '',
  set: (key: string) => {
    const model = videoModels.value.find(item => modelKey(item) === key)
    if (model) { form.channel_id = model.channel_id ?? null; form.model_code = model.model_code; alignModel() }
  },
})
const generationModes = [{value:'text',label:'按文字'},{value:'first_last_frame',label:'首尾帧'},{value:'reference_images',label:'参考图'}]
const generationWarning = computed(()=>selectedModel.value?.supported_modes && !selectedModel.value.supported_modes.includes(form.generation_mode) ? '当前模型不支持所选生成方式，图片已保留。' : '')
function recommendModel(){const model=videoModels.value.find(item=>item.supported_modes?.includes(form.generation_mode));if(model)modelSelection.value=modelKey(model);else pushToast('暂无支持该方式的已上架模型','warn')}
function swapFrames(){[form.first_frame_asset_id,form.last_frame_asset_id]=[form.last_frame_asset_id,form.first_frame_asset_id]}
const assetPickerOpen=ref(false),pickerTarget=ref('references')
const pickerSelection=computed(()=>pickerTarget.value==='references'?form.ref_asset_ids:[pickerTarget.value==='first'?form.first_frame_asset_id:form.last_frame_asset_id].filter(Boolean))
function openAssets(target:string){pickerTarget.value=target;assetPickerOpen.value=true}
function selectAssets(ids:number[]){if(pickerTarget.value==='references')form.ref_asset_ids=ids;else form[pickerTarget.value==='first'?'first_frame_asset_id':'last_frame_asset_id']=ids[0]??null}
function assetImage(id:number|null){return assets.value.find(item=>item.id===id)?.url || ''}
const inactiveImageCount=computed(()=> (form.generation_mode!=='reference_images'?form.ref_asset_ids.length:0)+(form.generation_mode!=='first_last_frame'?[form.first_frame_asset_id,form.last_frame_asset_id].filter(Boolean).length:0))
function generationParams(){return {generation_mode:form.generation_mode,first_frame_asset_id:form.generation_mode==='first_last_frame'?form.first_frame_asset_id:null,last_frame_asset_id:form.generation_mode==='first_last_frame'?form.last_frame_asset_id:null,ref_asset_ids:form.generation_mode==='reference_images'?form.ref_asset_ids:[],generate_audio:selectedModel.value?.audio_mode==='fixed_on'?true:selectedModel.value?.audio_mode==='unsupported'?false:form.generate_audio,extra_notes:form.extra_notes,draft_id:form.draft_id}}
const draftForm=computed(()=>{const {draft_id,draft_version,...rest}=form;return {...rest,template_id:selectedTpl.value?.id||null,product_id:importedProductId.value}})
let restoringDraft=false
function restoreDraft(value:any){restoringDraft=true;const {template_id,product_id,...rest}=value;selectedTpl.value=templates.value.find(item=>item.id===template_id)||null;importedProductId.value=product_id||null;Object.assign(form,rest);void nextTick(()=>{restoringDraft=false})}
const currentEstimate = computed(() => modelEstimate(selectedModel.value, Number(form.duration_sec)))
const { quote, loading: quoteLoading, message: quoteMessage, canSubmit, refresh: refreshQuote, submissionKey, prepareSubmission, replaySubmission, retryAvailable, submitted, invalidate } = useCreativeQuote(
  () => activeApp.value, () => ({ ...generationParams(), channel_id: form.channel_id, model_code: form.model_code, duration_sec: Number(form.duration_sec), template_id: selectedTpl.value?.id || null, aspect_ratio: form.aspect_ratio, resolution: form.resolution }), api, makeIdempotencyKey)
function applyOptimized(result: any) { form.prompt = result.optimized_prompt; if (!form.title.trim()) form.title = result.suggested_title; void refreshQuote() }
const ratioOptions = computed(() => selectedModel.value?.ratios?.length ? selectedModel.value.ratios : ['9:16', '16:9', '1:1'])
const durationOptions = computed(() => selectedModel.value?.durations?.length ? selectedModel.value.durations : [5, 10, 15, 30, 45, 60])
function alignModel(preserveLong = false) {
  const model = selectedModel.value
  if (!model) return
  if (model.ratios?.length && !model.ratios.includes(form.aspect_ratio)) form.aspect_ratio = model.ratios[0]
  if (model.resolutions?.length && !model.resolutions.includes(form.resolution)) form.resolution = model.resolutions[0]
  const validLong = preserveLong && model.provider_type === 'joojo' && model.durations?.length && form.duration_sec > Math.max(...model.durations) && form.duration_sec <= 60
  if (model.durations?.length && !model.durations.includes(Number(form.duration_sec)) && !validLong) form.duration_sec = model.durations[0]
  if (form.duration_sec < (model.min_duration_sec || 1) || form.duration_sec > (model.max_duration_sec || 60)) form.duration_sec = model.min_duration_sec || 1
  normalizeResolution()
}
watch(selectedModel, () => alignModel(true))
let modelPriceRevision = 0
watch(() => selectedTpl.value?.id, async () => {
  const revision = ++modelPriceRevision, app = activeApp.value
  try {
    const result = await api.get('/api/v1/merchant/creative/video-models', { app_code: app, duration_sec: Number(form.duration_sec), template_id: selectedTpl.value?.id })
    if (revision !== modelPriceRevision || app !== activeApp.value) return
    for (const model of videoModels.value) {
      const priced = (result.models || []).find((item: VideoModel) => modelKey(item) === modelKey(model))
      if (priced) Object.assign(model, { sale_unit_price: priced.sale_unit_price, billing_unit: priced.billing_unit, priced: priced.priced })
    }
  } catch { for (const model of videoModels.value) model.priced = false }
})
const durationMin = computed(() => selectedModel.value?.min_duration_sec || 1)
const durationMax = computed(() => selectedModel.value?.max_duration_sec || 60)
const addingAssets = reactive(new Set<number>())

const sameStyleCase = ref<any>(null)
const sameStyleSource = computed(() => selectedTpl.value || sameStyleCase.value)
const defaultFields = [
  { key: 'store_name', label: '门店名称', placeholder: '如：拾光咖啡' },
  { key: 'product_name', label: '商品或套餐', placeholder: '如：双人下午茶套餐' },
  { key: 'selling_points', label: '卖点/价格', placeholder: '如：现磨咖啡配甜点，双人 68 元' },
  { key: 'scene_style', label: '画面风格（选填）', placeholder: '如：自然光、温馨门店' },
]
const sameStyleFields = computed<any[]>(() => {
  const schema = sameStyleSource.value?.variables_schema
  if (!schema?.length) return defaultFields
  const fields = [...schema]
  for (const field of defaultFields) {
    if (fields.length >= 4) break
    if (!fields.some((item) => item.key === field.key || (field.key === 'product_name' && item.key === 'product_title'))) fields.push(field)
  }
  return fields
})

// Keep timing, format markers and actions in separate spans: changing the duration
// or format must not overwrite a merchant's manually refined camera direction.
const h3Tokens = computed<Record<string, string>>(() => {
  const duration = Math.max(1, Math.min(60, Math.trunc(Number(form.duration_sec) || 15)))
  const count = Math.min(3, duration)
  const structured = promptFormat.value === 'structured'
  const actions = [
    '店主 (S1) 将展示品轻放到台面，镜头缓慢向前推进，最终停在双手与展示品的近景。',
    '店主 (S1) 指向展示品的一处细节，镜头从左向右缓慢横摇，最终停在该细节的特写。',
    '店主 (S1) 向来客微笑致意，镜头缓慢向后拉远，最终停在店主与门店环境的中景。',
  ]
  const tokens: Record<string, string> = {
    h3_header: structured ? 'integrated_multimodal_description: ' : '',
    h3_subject: structured ? '<Subject 1> ' : '',
    h3_reference: sameStyleSource.value ? `参考「${sameStyleSource.value.title}」的叙事节奏。\n` : '',
    h3_dialogue_open: structured ? '<d>[Chinese]' : '',
    h3_dialogue_close: structured ? '</d>' : '',
    h3_sound: structured ? 'overall_soundscape: ' : '',
    h3_music: structured ? 'non_diegetic_music: ' : '',
  }
  for (let i = 0; i < 3; i++) {
    const start = Math.floor(duration * i / count)
    const end = Math.floor(duration * (i + 1) / count)
    const timestamp = `${String(Math.floor(start / 60)).padStart(2, '0')}:${String(start % 60).padStart(2, '0')}.000`
    tokens[`h3_time${i}`] = i >= count ? '' : structured ? `[Shot ${i + 1}] At ${timestamp}, ` : `${start}–${end} 秒：`
    tokens[`h3_action${i}`] = i >= count ? '' : actions[i]
    tokens[`h3_end${i}`] = i >= count ? '' : '\n'
  }
  return tokens
})
const promptValues = computed<Record<string, string>>(() => {
  const variables = form.variables
  const publicTemplate = sameStyleSource.value?.user_prompt_template
  const speechValue = (text: string) => !publicTemplate || publicTemplate.includes('店主 (S1)') || promptFormat.value === 'structured' ? preprocessSpokenText(text) : text
  const values: Record<string, string> = {}
  for (const field of sameStyleFields.value) values[field.key] = speechValue(String(variables[field.key] || '').trim()) || `【${field.label || field.key}】`
  const product = variables.product_name || variables.product_title || variables.headline
  const selling = [variables.selling_points, variables.price, variables.offer_text].filter(Boolean).join('；')
  return {
    ...values,
    ...h3Tokens.value,
    store_name: variables.store_name ? speechValue(variables.store_name) : (sameStyleFields.value.some((field) => field.key === 'store_name') ? '【门店名】' : '本店'),
    product_name: product ? speechValue(product) : '【产品/套餐名】',
    selling_points: selling ? speechValue(selling) : '【核心卖点/价格】',
    scene_style: variables.scene_style || variables.pain_point || sameStyleSource.value?.style || '自然真实，突出商品细节',
  }
})

function preprocessSpokenText(text: string): string {
  const digits = '零一二三四五六七八九'
  function integer(value: number): string {
    if (value < 10) return digits[value]
    for (const [unit, label] of [[100000000, '亿'], [10000, '万'], [1000, '千'], [100, '百'], [10, '十']] as const) {
      if (value >= unit) {
        const left = Math.floor(value / unit), right = value % unit
        return (unit === 10 && left === 1 ? '' : integer(left)) + label + (right ? (right < unit / 10 ? '零' : '') + (right >= 10 && right < 20 ? '一' : '') + integer(right) : '')
      }
    }
    return ''
  }
  function number(value: string): string {
    const [whole, fraction] = value.split('.')
    const spoken = whole.length > 12 || (whole.length > 1 && whole.startsWith('0')) ? [...whole].map(c => digits[Number(c)]).join('') : integer(Number(whole))
    return spoken + (fraction === undefined ? '' : '点' + [...fraction].map(c => digits[Number(c)]).join(''))
  }
  return String(text).replace(/(\d+(?:\.\d+)?)\s*[%％]/g, (_, n) => '百分之' + (n === '100' ? '百' : number(n)))
    .replace(/(?<![\d.])2\s*(?=[人个份杯位件套张瓶碗])/g, '两')
    .replace(/\d+(?:\.\d+)?/g, number)
    .replace(/[^，。！？；、,.!?;\n]+/g, value => {
      const chunks: string[] = []
      while (value.length > 12) {
        const cuts = Array.from({ length: Math.max(0, Math.min(13, value.length - 5) - 6) }, (_, i) => i + 6)
          .filter(i => '，和与再让给还更每现为也'.includes(value[i]) || '元人份杯套'.includes(value[i - 1]))
        const cut = cuts.at(-1) ?? Math.min(12, value.length - 6)
        chunks.push(value.slice(0, cut)); value = value.slice(cut)
      }
      return [...chunks, value].join('，')
    })
}

const sameStylePromptTemplate = computed(() => {
  const publicTemplate = sameStyleSource.value?.user_prompt_template
  const h3 = !publicTemplate || publicTemplate.includes('店主 (S1)') || promptFormat.value === 'structured'
  let template = h3
    ? '{h3_header}商业广告与电影质感，真实自然光，展示品前后一致。画面风格：{scene_style}。\n'
      + '{h3_subject}店主 (S1) 全程保持同一张脸、发型与服装。\n{h3_reference}'
      + '{h3_time0}{h3_action0}{h3_end0}{h3_time1}{h3_action1}{h3_end1}{h3_time2}{h3_action2}{h3_end2}'
      + '店主 (S1) 用标准普通话、咬字清晰、语速舒缓自然地说：“{h3_dialogue_open}欢迎来到{store_name}，为你推荐{product_name}，{selling_points}。{h3_dialogue_close}”\n'
      + '{h3_sound}环境声与动作声：门店轻微环境声、衣料摩擦与展示品接触台面的声音。\n'
      + '{h3_music}轻快舒缓的背景轻音乐，音量低于口播。\n'
      + '门店名、产品名和价格仅通过口播表达，不编造价格或功效。画面中不要出现任何文字、字幕或水印，也不要出现价格标签。画面中绝对不要出现任何中英文文字、招牌字、价格数字、字幕或水印，保持画面纯净无字。'
    : publicTemplate
  const aliases: Record<string, string> = { product_title: 'product_name', price: 'selling_points', offer_text: 'selling_points', pain_point: 'scene_style' }
  const slots = new Set(Array.from(template.matchAll(/\{\{?\s*([A-Za-z_][\w]*)\s*\}?\}/g), (match: any) => match[1]))
  for (const field of sameStyleFields.value) {
    if (!slots.has(field.key) && !slots.has(aliases[field.key] || field.key)) {
      template += h3 ? `\n店主 (S1) 用清晰普通话补充说：“{h3_dialogue_open}{${field.key}}{h3_dialogue_close}”。` : `\n${field.label || field.key}：{${field.key}}。`
    }
  }
  return template
})

type PromptSpan = { key: string; start: number; end: number }
let promptSpans: PromptSpan[] = []
let trackedPrompt = ''
let manualActions: Record<string, string> = {}
function resetSameStylePrompt() {
  const template = sameStylePromptTemplate.value
  let text = '', offset = 0
  promptSpans = []
  manualActions = {}
  for (const match of template.matchAll(/\{\{?\s*([A-Za-z_][\w]*)\s*\}?\}/g)) {
    text += template.slice(offset, match.index)
    const start = text.length
    text += promptValues.value[match[1]] ?? `【${match[1]}】`
    promptSpans.push({ key: match[1], start, end: text.length })
    offset = match.index! + match[0].length
  }
  form.prompt = trackedPrompt = text + template.slice(offset)
}

function trackManualPromptEdit() {
  const next = String(form.prompt)
  if (next === trackedPrompt) return
  let start = 0, tail = 0
  while (start < next.length && start < trackedPrompt.length && next[start] === trackedPrompt[start]) start++
  while (tail < next.length - start && tail < trackedPrompt.length - start && next[next.length - 1 - tail] === trackedPrompt[trackedPrompt.length - 1 - tail]) tail++
  const oldEnd = trackedPrompt.length - tail
  const delta = next.length - trackedPrompt.length
  const action = promptSpans.find((span) => /^h3_action\d$/.test(span.key) && span.start <= start && span.end >= oldEnd)
  if (action) {
    // Keep the edited action addressable, so a shorter timeline can hide it and
    // a later longer timeline can restore it without leaving orphaned text.
    for (const span of promptSpans) {
      if (span === action) continue
      if (span.start >= oldEnd) { span.start += delta; span.end += delta }
    }
    action.end += delta
    manualActions[action.key] = next.slice(action.start, action.end)
    trackedPrompt = next
    return
  }
  // A manually rewritten field loses its automatic span; unrelated field spans keep their positions.
  promptSpans = promptSpans.filter((span) => span.end <= start || span.start >= oldEnd).map((span) =>
    span.start >= oldEnd ? { ...span, start: span.start + delta, end: span.end + delta } : span)
  trackedPrompt = next
}

watch([sameStyleSource, promptValues, sameStylePromptTemplate], ([source, values, template], previous) => {
  if(restoringDraft){trackedPrompt=String(form.prompt);promptSpans=[];manualActions={};return}
  const [previousSource, previousValues, previousTemplate] = previous || []
  if (!source) return
  if (source !== previousSource || template !== previousTemplate || !form.prompt) return resetSameStylePrompt()
  trackManualPromptEdit()
  let draft = String(form.prompt)
  const changedKeys = Object.keys(values).filter((key) => values[key] !== previousValues?.[key])
  for (let index = promptSpans.length - 1; index >= 0; index--) {
    const span = promptSpans[index]
    if (!changedKeys.includes(span.key)) continue
    const value = values[span.key] ? manualActions[span.key] ?? values[span.key] : ''
    draft = draft.slice(0, span.start) + value + draft.slice(span.end)
    const delta = value.length - (span.end - span.start)
    span.end += delta
    for (let later = index + 1; later < promptSpans.length; later++) {
      promptSpans[later].start += delta
      promptSpans[later].end += delta
    }
  }
  // If a slot itself was manually rewritten, keep that text and add the new field as an explicit instruction.
  const slots = new Set(Array.from(sameStylePromptTemplate.value.matchAll(/\{\{?\s*([A-Za-z_][\w]*)\s*\}?\}/g), (match: any) => match[1]))
  for (const key of changedKeys) {
    if (key.startsWith('h3_')) continue
    if (!slots.has(key) || promptSpans.some((span) => span.key === key)) continue
    const label = sameStyleFields.value.find((field) => field.key === key)?.label || defaultFields.find((field) => field.key === key)?.label || key
    draft += `\n${label}：`
    const start = draft.length
    draft += values[key]
    promptSpans.push({ key, start, end: draft.length })
  }
  form.prompt = trackedPrompt = draft
}, { immediate: true })

function leaveSameStyle() {
  if (sameStyleSource.value) form.prompt = ''
  selectedTpl.value = null
  sameStyleCase.value = null
}

function prepareSameStyle(_source: any) {
  form.draft_id=null;form.draft_version=0
  importedProductId.value = null
  const schema = sameStyleFields.value
  form.variables = Object.fromEntries(schema.map((field: any) => [field.key, field.default || '']))
  form.ref_asset_ids = []
  form.prompt = ''
}

function fillSameStyleProduct(product: any, storeName: string, priceText: string) {
  // Populate the exact schema keys; public prompt aliases are derived from these values.
  const values: Record<string, string> = {
    store_name: storeName, product_name: product.title, product_title: product.title,
    headline: `${product.title} · 团购推荐`, price: priceText, offer_text: `团购价 ${priceText}`,
    selling_points: [product.content_desc, product.usage_rules, ...(sameStyleFields.value.some((field) => ['price', 'offer_text'].includes(field.key)) ? [] : [`团购价 ${priceText}`])].filter(Boolean).join('；'),
  }
  for (const field of sameStyleFields.value) {
    if (values[field.key] !== undefined) form.variables[field.key] = values[field.key]
  }
  form.variables.store_name = storeName
}

const imageAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type || a.media_type) === 'image'))
const categories = computed(() => Array.from(new Set(templates.value.map((t) => t.category).filter(Boolean))))
const styles = computed(() => Array.from(new Set(templates.value.map((t) => t.style).filter(Boolean))))
const filteredTemplates = computed(() => {
  const q = tplSearch.value.trim().toLowerCase()
  return templates.value.filter((t) => {
    if (tplCategory.value && t.category !== tplCategory.value) return false
    if (tplStyle.value && t.style !== tplStyle.value) return false
    if (q && !`${t.title} ${t.category} ${t.style} ${t.sample_script} ${(t.tags || []).join(' ')}`.toLowerCase().includes(q)) return false
    return true
  })
})

function coverFor(t: any) {
  if (t.cover_url) return t.cover_url
  const cat = String(t.category || '')
  if (cat.includes('咖啡')) return '/showcase/covers/coffee.jpg'
  if (cat.includes('餐') || cat.includes('美食')) return '/showcase/covers/food.jpg'
  if (cat.includes('烘') || cat.includes('甜')) return '/showcase/covers/bakery.jpg'
  if (cat.includes('美妆') || cat.includes('护肤')) return '/showcase/covers/beauty.jpg'
  if (cat.includes('门窗') || cat.includes('家居')) return '/showcase/covers/home.jpg'
  if (cat.includes('丽人') || cat.includes('美容') || cat.includes('养护')) return '/showcase/covers/care.jpg'
  if (cat.includes('酒店') || cat.includes('民宿')) return '/showcase/covers/hotel.jpg'
  if (cat.includes('健身') || cat.includes('运动')) return '/showcase/covers/fitness.jpg'
  if (cat.includes('亲子')) return '/showcase/covers/kids.jpg'
  if (cat.includes('宠物')) return '/showcase/covers/pet.jpg'
  return '/showcase/covers/general.jpg'
}

function sampleVideoFor(t: any) {
  if (t.sample_video_url) return t.sample_video_url
  const found = videoShowcaseItems.value.find((x) => x.app_code === activeApp.value)
  return found?.media_url || ''
}

function openVideoPreview(sc: any) {
  videoPreviewTarget.value = sc
}

async function useShowcaseAsSameStyle(sc: any) {
  if (VIDEO_TYPES.some((x) => x.code === sc.app_code) && sc.app_code !== activeApp.value) {
    await switchApp(sc.app_code)
    if (activeApp.value !== sc.app_code) return
  }
  const cat = String(sc.category || '')
  const matched = templates.value.find((t) => t.category === cat && (!t.app_code || t.app_code === activeApp.value))
  if (matched) {
    pickTemplate(matched)
  } else {
    selectedTpl.value = null
    sameStyleCase.value = sc
    prepareSameStyle(sc)
    form.duration_sec = Math.max(1, Math.min(60, sc.duration_sec || 15))
    form.aspect_ratio = sc.aspect_ratio || '9:16'
    alignModel(true)
    form.title = `${sc.title} · 本店同款`

    tab.value = 'create'
  }
}

let loadSeq = 0
function switchApp(code: VideoAppCode) {
  activeApp.value = code
  leaveSameStyle()
  importedProductId.value = null
  form.variables = {}
  form.prompt = ''
  templates.value = []
  creations.value = []
  tplCategory.value = ''
  tplStyle.value = ''
  tplSearch.value = ''
  tab.value = 'templates'
  return loadAll()
}

function productNameById(pid?: number | null) {
  if (!pid) return '未指定套餐'
  const p = gbProducts.value.find((x) => x.id === pid)
  return p ? p.title : `商品 #${pid}`
}

function pickTemplate(t: any) {
  sameStyleCase.value = null
  selectedTpl.value = t
  prepareSameStyle(t)
  form.title = `${t.title} · 本店推广`
  form.duration_sec = Math.max(1, Math.min(60, t.duration_sec || 15))
  form.aspect_ratio = t.aspect_ratio || '9:16'
  alignModel(true)
  form.prompt = ''
  tab.value = 'create'
}

function fillFromGroupBuy(idStr: string) {
  const p = onSaleProducts.value.find((x) => String(x.id) === idStr)
  if (!p) return
  importedProductId.value = p.id
  const storeName = stores.value[0]?.name || '本店'
  const priceText = `${(p.price_fen / 100).toFixed(2)}元`
  form.title = `${p.title} · ${currentTypeMeta.value.label}`
  fillSameStyleProduct(p, storeName, priceText)
  pushToast(`已带入在售套餐「${p.title}」信息`, 'success')
}

async function submitVideo() {
  if(retryAvailable.value)return retryUnknownCreation()
  normalizeResolution()
  if (generationWarning.value) return pushToast(generationWarning.value, 'warn')
  if (!form.title.trim() || submitting.value) return pushToast('请填写成片标题', 'warn')
  if (!selectedTpl.value && !form.prompt.trim()) return pushToast('请简单描述你的产品或想拍的内容', 'warn')
  if (modelsLoading.value || !selectedModel.value) return pushToast('请先选择可用的生成模型', 'warn')
  const durations = selectedModel.value.durations || []
  if (durations.length && !durations.includes(Number(form.duration_sec)) && !(selectedModel.value.provider_type === 'joojo' && form.duration_sec > Math.max(...durations))) return pushToast('请选择模型支持的单段时长，或超过单段上限的 Joojo 拼接时长', 'warn')
  if (!Number.isInteger(Number(form.duration_sec)) || form.duration_sec < durationMin.value || form.duration_sec > durationMax.value) return pushToast(`所选模型时长请填写 ${durationMin.value}～${durationMax.value} 的整数秒`, 'warn')
  const missing = sameStyleFields.value.find((field) => field.required && !String(form.variables[field.key] || '').trim())
  if (sameStyleSource.value && missing) return pushToast(`请填写${missing.label || missing.key}`, 'warn')
  if (!canSubmit.value) return pushToast(quoteMessage.value, 'warn')
  submitting.value = true
  try {
    const payload = {
      quote_id: quote.value?.quote_id,
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: form.prompt.trim(),
      duration_sec: Number(form.duration_sec || 15),
      resolution: form.resolution,
      optimize_prompt: form.optimize_prompt,
      aspect_ratio: form.aspect_ratio,
      model_code: form.model_code,
      channel_id: form.channel_id,
      add_to_library: false,
      variables: form.variables,
      ...generationParams(),
      product_id: importedProductId.value || undefined,
    }
    const requestPayload = prepareSubmission(payload)
    const res = await api.post(`/api/v1/merchant/creative/${activeApp.value}/creations`, requestPayload, { idempotencyKey: submissionKey(requestPayload) })
    submitted()
    pushToast(`视频生成完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary(), refreshQuote()])
  } catch (e: any) {
    if (e.code === 40009) { submitted(); invalidate(e.message) }
    else if (!e.code || e.code === -1) retryAvailable.value = true
    if (e.data?.task_id && /已.*退回/.test(e.message || '')) { submitted(); await Promise.all([refreshQuote(), refreshMerchantSummary()]) }
    pushToast(e.message || '视频生成失败', 'error')
  } finally {
    submitting.value = false
  }
}

async function retryUnknownCreation() {
  if (submitting.value) return
  submitting.value = true
  try {
    const result = await replaySubmission()
    submitted(); tab.value = 'mine'
    pushToast(`已取得上次任务：${result.task_id}`, 'success')
    await Promise.all([loadAll(), refreshMerchantSummary(), refreshQuote()])
  } catch (cause: any) {
    if (cause.code === 40009 || cause.data?.task_id) { submitted(); invalidate(cause.message) }
    pushToast(cause.message || '暂未取得任务结果，可继续查询', 'error')
  } finally { submitting.value = false }
}

async function ensureInLibrary(c: any, automatic = false): Promise<boolean> {
  if (c.in_library === true) return true
  if (!c.asset_id || addingAssets.has(c.asset_id)) return false
  addingAssets.add(c.asset_id)
  try {
    const asset = await api.post(`/api/v1/merchant/assets/${c.asset_id}/add-to-library`, {})
    c.in_library = asset.in_library === true
    for (const creation of creations.value) {
      if (creation.asset_id === c.asset_id) creation.in_library = c.in_library
    }
    if (!c.in_library) throw new Error('加入素材库失败，请重试')
    pushToast(automatic ? '已自动加入素材库' : '已加入素材库', 'success')
    return true
  } catch (e: any) {
    pushToast(e.message || '加入素材库失败，请重试', 'error')
    return false
  } finally {
    addingAssets.delete(c.asset_id)
  }
}

async function openQuickPublish(c: any) {
  if (!await ensureInLibrary(c, true)) return
  quickPubTarget.value = c
  showQuickPub.value = true
}

async function goToMatrix(c: any) {
  if (await ensureInLibrary(c, true)) await router.push('/merchant/matrix')
}

async function openPublishModal(c: any) {
  if (!await ensureInLibrary(c, true)) return
  pubTarget.value = c
  pubForm.title = c.title
  pubForm.poi_id = pois.value[0]?.id || 0
  if (c.product_id) {
    const matched = onSaleProducts.value.some((p) => p.id === c.product_id)
    pubForm.product_id = matched ? c.product_id : 0
    if (!matched) pushToast(`原关联商品 #${c.product_id} 已下架或不在列表，已重置为“仅挂门店 POI”`, 'warn')
  } else {
    pubForm.product_id = 0
  }
  pubForm.content = `${c.title}，点击左下角定位与团购卡片立即锁定优惠！`
}

async function submitGroupBuyPublish() {
  if (!pubTarget.value || !pubForm.poi_id) return pushToast('请选择挂载的门店 POI', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/publish-tasks', {
      title: pubForm.title,
      asset_id: pubTarget.value.asset_id,
      poi_id: pubForm.poi_id,
      product_id: pubForm.product_id || undefined,
      content: pubForm.content,
    }, { idempotencyKey: makeIdempotencyKey('gbpub') })
    pushToast('已成功提交团购挂载发布任务！', 'success')
    pubTarget.value = null
  } catch (e: any) {
    pushToast(e.message || '提交发布失败', 'error')
  }
}

async function loadAll() {
  const seq = ++loadSeq
  const app = activeApp.value
  modelsLoading.value = true
  const [tpls, list, asts, prods, poiList, stList, scRes, modelCatalog] = await Promise.all([
    api.get(`/api/v1/merchant/creative/${app}/templates`).catch(() => []),
    api.get(`/api/v1/merchant/creative/${app}/creations`).catch(() => []),
    api.get('/api/v1/merchant/assets', { page: 1, page_size: 80 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/pois', { page: 1, page_size: 20, enabled: 'true' }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/stores', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/creative/showcase').catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/creative/video-models', { app_code: app, duration_sec: Number(form.duration_sec), template_id: selectedTpl.value?.id }).catch((e: any) => {
      if (seq === loadSeq) pushToast(e.message || '生成模型加载失败，请刷新重试', 'error')
      return null
    }),
  ])
  if (seq !== loadSeq) return
  modelsLoading.value = false
  videoModels.value = (modelCatalog?.models || []).map((model: VideoModel) => ({ ...model, provider_type: model.provider_type || modelCatalog?.provider_type }))
  if (!videoModels.value.some((model) => model.model_code === form.model_code && (model.channel_id ?? null) === form.channel_id)) {
    form.model_code = modelCatalog?.default_model || ''
    form.channel_id = modelCatalog?.default_channel_id ?? null
  }
  alignModel(true)
  templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
  creations.value = Array.isArray(list) ? list : list?.items || []
  assets.value = Array.isArray(asts) ? asts : asts?.items || []
  gbProducts.value = Array.isArray(prods) ? prods : prods?.items || []
  pois.value = (Array.isArray(poiList) ? poiList : poiList?.items || []).filter((p: any) => p.enabled !== false)
  stores.value = Array.isArray(stList) ? stList : stList?.items || []
  showcaseItems.value = Array.isArray(scRes) ? scRes : scRes?.items || []
}

watch(() => route.meta.videoApp, (next) => {
  if (next && next !== activeApp.value) switchApp(next as VideoAppCode)
})

onMounted(loadAll)
</script>

<style scoped>
.current-model-card { display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 16px 18px; border: 1px solid var(--border-color); border-radius: 14px; background: #fafbfc; }
.current-model-card strong { font-size: 17px; overflow-wrap: anywhere; }
.current-model-card .btn { flex-shrink: 0; }
@media (max-width: 480px) { .current-model-card { align-items: stretch; flex-direction: column; } }
.model-field label { font-size: 14px; font-weight: 700; }
.model-select { min-height: 44px; font-size: 14px; font-weight: 600; }
.generate-button { padding: 14px 28px; min-height: 48px; font-size: 15px; font-weight: 700; }
.creation-actions { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; min-width: 240px; max-width: 520px; }
.creation-actions .btn { padding: 8px 14px; font-size: 13px; font-weight: 600; }
.creation-actions .badge { padding: 8px 12px; font-size: 13px; }
.same-style-editor { padding-bottom: 16px; border-bottom: 1px solid var(--border-color); }
.same-style-editor .form-grid { gap: 12px; }

.showcase-strip { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr)); gap: 12px; }
.showcase-card { display: flex; gap: 12px; padding: 10px; border-radius: 12px; border: 1px solid var(--border-color); background: var(--bg-card); align-items: center; }
.showcase-thumb-wrap { position: relative; width: 88px; height: 116px; padding: 0; border: 0; border-radius: 8px; overflow: hidden; cursor: pointer; flex-shrink: 0; }
.showcase-img { width: 100%; height: 100%; object-fit: cover; display: block; }
.play-pill {
  position: absolute; inset: 0; margin: auto; width: 34px; height: 34px; border-radius: 50%;
  background: rgba(15, 23, 42, 0.72); color: #fff; display: flex; align-items: center; justify-content: center; font-size: 13px;
}
.showcase-body { flex: 1; min-width: 0; }
.pill-bar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.pill-label { font-size: 12px; color: var(--text-muted); font-weight: 600; margin-right: 4px; }
.cat-pill { border: none; background: transparent; padding: 5px 12px; border-radius: 8px; font-size: 13px; color: var(--text-secondary); cursor: pointer; }
.cat-pill:hover { background: var(--bg-subtle); }
.cat-pill.active { background: var(--brand-red); color: #fff; font-weight: 700; }
.gallery-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(205px, 1fr)); gap: 14px; }
.tpl-card {
  border-radius: 14px; overflow: hidden; border: 1px solid var(--border-color); background: var(--bg-card);
  cursor: pointer; transition: all 0.18s ease; display: flex; flex-direction: column;
}
.tpl-card:hover { transform: translateY(-3px); box-shadow: 0 12px 24px rgba(15, 23, 42, 0.08); border-color: var(--brand-red); }
.tpl-cover-wrap { position: relative; aspect-ratio: 3 / 4; overflow: hidden; background: var(--bg-subtle); }
.tpl-cover { width: 100%; height: 100%; object-fit: cover; display: block; }
.tpl-ratio-badge {
  position: absolute; top: 8px; right: 8px; background: rgba(15, 23, 42, 0.65); color: #fff;
  padding: 2px 8px; border-radius: 999px; font-size: 11px; backdrop-filter: blur(4px);
}
.tpl-play-btn {
  position: absolute; left: 8px; bottom: 8px; width: 32px; height: 32px; border-radius: 50%;
  border: none; background: rgba(15, 23, 42, 0.75); color: #fff; cursor: pointer; font-size: 12px;
}
.tpl-play-btn:hover { background: var(--brand-red); }
.tpl-meta { padding: 10px 12px 12px; display: flex; flex-direction: column; flex: 1; }
.tpl-title { font-weight: 700; font-size: 14px; margin-top: 4px; color: var(--text-primary); line-height: 1.35; }
.do-same-link { font-size: 12px; font-weight: 700; color: var(--brand-red); }
</style>

<style scoped>
.creator-mask{position:fixed;inset:0;z-index:180;background:#291a246b;display:flex;justify-content:flex-end}.video-creator{width:min(1100px,96vw);height:100dvh;background:#fff;display:flex;flex-direction:column;box-shadow:-20px 0 80px #26121d25;color:#32252c;min-width:0}.creator-header{display:flex;align-items:center;justify-content:space-between;gap:20px;padding:23px 32px;border-bottom:1px solid #eee5e9}.creator-header h2{font-size:21px;margin:0;display:flex;align-items:center;gap:16px}.creator-header>span{font-size:13px;color:#715d67;max-width:50%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.creator-close{border:0;background:transparent;font-size:30px;line-height:1;cursor:pointer;padding:5px;color:inherit}.creator-columns{display:grid;grid-template-columns:minmax(0,1.7fr) minmax(280px,1fr);overflow:auto;flex:1;min-height:0}.creator-content{padding:28px 32px;display:flex;flex-direction:column;gap:20px;min-width:0}.creator-settings{background:#fcf9fb;border-left:1px solid #efe4ea;padding:28px;display:flex;flex-direction:column;gap:17px;min-width:0}.creator-settings h3{font-size:16px;margin:0 0 5px}.creator-settings>label,.script-heading>label{font-size:13px;font-weight:600}.creator-content .form-grid,.creator-settings .form-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.creator-content .form-field,.creator-settings .form-field{min-width:0}.creator-settings .row>*{min-width:0;flex:1}.script-heading{display:flex;justify-content:space-between;align-items:center}.script-heading .select{width:140px}.script-area{line-height:1.85;background:#fffdfe;resize:vertical;min-height:210px}.model-choice{display:flex;flex-direction:column;gap:8px;border:1px solid #e3d7df;border-radius:12px;padding:15px;background:white;text-align:left;cursor:pointer;color:inherit}.model-choice span,.model-choice small{font-size:12px;color:#74606a}.generation-modes{display:flex;gap:6px}.generation-modes button{flex:1;padding:10px 3px;border:1px solid #e5d8df;background:white;border-radius:8px;cursor:pointer;color:#54404a;font-size:13px}.generation-modes button.active{color:#ae2852;border-color:#b52a54;background:#fff0f5}.generation-modes button.unsupported{border-style:dashed}.generation-warning{font-size:12px;line-height:1.7;color:#9a2848;background:#fff0f4;padding:12px;border-radius:9px}.generation-warning .btn{margin-top:6px}.audio-setting{display:flex;justify-content:space-between;align-items:center}.audio-setting small{display:block;margin-top:6px;font-size:12px;color:#715d67;font-weight:400}.audio-setting input{accent-color:#b52a54;width:34px;height:22px}.creator-price{padding-top:18px;display:flex;flex-direction:column;gap:8px}.creator-price span{font-size:13px}.creator-price strong{color:#bf294c;font-size:38px;font-variant-numeric:tabular-nums;line-height:1.2}.creator-price small{font-size:12px;color:#715d67}.creator-footer{padding:18px 28px;border-top:1px solid #eadfe4;display:flex;align-items:center;justify-content:space-between;gap:12px}.creator-footer .generate-button{min-height:46px;min-width:145px}.frame-slots{display:grid;grid-template-columns:1fr 42px 1fr;gap:10px;align-items:center}.frame-slot{position:relative;min-height:145px;border:1px dashed #c9b3c0;background:#fcf8fa;border-radius:12px;overflow:hidden;cursor:pointer;color:#755267}.frame-slot img{width:100%;height:145px;object-fit:contain}.frame-slot span{display:block;padding:10px}.frame-section>.row{margin-top:10px;justify-content:space-between}.reference-thumbs{display:flex;gap:10px;flex-wrap:wrap;margin-top:12px}.reference-thumbs button{width:85px;border:1px solid #e5d8df;background:#fcf8fa;border-radius:10px;overflow:hidden;padding:4px}.reference-thumbs img{width:100%;height:75px;object-fit:cover}.reference-thumbs span{display:block;font-size:12px}.retained-images{font-size:12px;color:#755267;margin:0}.template-details{font-size:13px;color:#6a4e5c}.template-details>.form-field{margin:12px 0}.creator-slide-enter-active,.creator-slide-leave-active{transition:opacity .2s}.creator-slide-enter-active .video-creator,.creator-slide-leave-active .video-creator{transition:transform .25s ease-out}.creator-slide-enter-from,.creator-slide-leave-to{opacity:0}.creator-slide-enter-from .video-creator,.creator-slide-leave-to .video-creator{transform:translateX(100%)}
@media(max-width:700px){.video-creator{width:100vw}.creator-columns{display:block}.creator-content,.creator-settings{padding:22px 18px}.creator-settings{border-left:0;border-top:1px solid #eee}.creator-header{padding:18px}.creator-footer{padding:12px 16px;flex-wrap:wrap}.creator-footer>.generate-button{width:100%}.creator-content .form-grid{grid-template-columns:1fr}.creator-settings .form-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.creator-content .select{max-width:100%}}
@media(prefers-reduced-motion:reduce){.creator-slide-enter-active,.creator-slide-leave-active,.creator-slide-enter-active .video-creator,.creator-slide-leave-active .video-creator{transition:none}}
</style>
