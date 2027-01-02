<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>发现适合你的下一份灵感 · AI 图片生成画廊</h2>
        <div class="page-subtitle">选一个喜欢的商业视觉风格，填一句产品描述即可一键做同款；支持产品主图、活动宣传图与 6 屏商业详情页</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="router.push('/merchant/group-buy')">去团购商品管理</button>
        <button class="btn btn-sm" @click="loadAll">刷新模板与作品</button>
      </div>
    </div>

    <!-- 顶部分类切换：产品图 / 宣传图 / AI电商详情页 -->
    <div class="card row" style="gap: 10px; padding: 12px 16px; flex-wrap: wrap">
      <button
        v-for="cat in IMAGE_TYPES"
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

    <!-- 百炼真实 API 生成标杆案例条 -->
    <div v-if="activeShowcaseItems.length && tab === 'templates'" class="card stack" style="gap: 10px; background: linear-gradient(135deg, #fff8f6, #ffffff)">
      <div class="row" style="justify-content: space-between">
        <div>
          <strong style="font-size: 14px">✨ 真实 AI 大模型生成样片案例（所见即所得，点击看原图或一键做同款）</strong>
        </div>
        <span class="badge badge-red">百炼实时 API 实测出图</span>
      </div>
      <div class="showcase-strip">
        <div v-for="sc in activeShowcaseItems" :key="sc.id" class="showcase-card">
          <img :src="sc.cover_url" class="showcase-img" @click="previewLightbox = sc.media_url || sc.cover_url" />
          <div class="showcase-body">
            <div class="row" style="justify-content: space-between">
              <span class="badge badge-red">{{ sc.category }}</span>
              <span class="badge badge-gray">{{ sc.provider_label }}</span>
            </div>
            <strong style="font-size: 13px; margin-top: 4px">{{ sc.title }}</strong>
            <div class="field-hint" style="margin-top: 2px">{{ sc.prompt_hint }}</div>
            <div class="row" style="margin-top: 8px; gap: 6px">
              <button class="btn btn-sm" @click="previewLightbox = sc.media_url || sc.cover_url">看高清大图</button>
              <button class="btn btn-primary btn-sm" @click="useShowcaseAsSameStyle(sc)">做同款 ↗</button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 视觉灵感模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填产品信息做同款 · ${selectedTpl.title}` : '2. 自由描述出图' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的图片作品（{{ creations.length }}）</button>
    </div>

    <!-- 1. 3:4 竖版商业画廊（严格对标图 1） -->
    <div v-if="tab === 'templates'" class="stack" style="gap: 12px">
      <div class="card stack" style="gap: 10px; padding: 14px 16px">
        <div class="pill-bar">
          <span class="pill-label">商品分类</span>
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
          <input v-model="tplSearch" class="input" style="width: 260px; border-radius: 999px" placeholder="🔍 搜索你想创作的内容或行业" />
          <button class="btn btn-sm" @click="leaveSameStyle(); tab = 'create'">跳过模板自由创作</button>
        </div>
      </div>

      <div class="gallery-grid">
        <div v-for="t in filteredTemplates" :key="t.id" class="tpl-card" @click="pickTemplate(t)">
          <div class="tpl-cover-wrap">
            <img :src="coverFor(t)" :alt="t.title" class="tpl-cover" loading="lazy" />
            <span class="tpl-ratio-badge">{{ activeApp === 'ecom_detail' ? `${t.page_count || 6} 屏` : (t.aspect_ratio || '1:1') }}</span>
          </div>
          <div class="tpl-meta">
            <div class="row" style="justify-content: space-between; font-size: 11px; color: var(--text-muted)">
              <span>{{ t.category }}</span>
              <span>{{ activeApp === 'ecom_detail' ? `${t.page_count || 6} 张` : '1 张' }}</span>
            </div>
            <div class="tpl-title">{{ t.title }}</div>
            <div class="row" style="justify-content: space-between; margin-top: 8px; align-items: center">
              <span class="field-hint" style="font-size: 11px">{{ t.style }}</span>
              <span class="do-same-link">做同款 ↗</span>
            </div>
          </div>
        </div>
        <div v-if="!filteredTemplates.length" class="empty-state" style="grid-column: 1 / -1">暂无匹配模板，试试切换分类或清空搜索词</div>
      </div>
    </div>

    <!-- 2. 极简填参出图 -->
    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ sameStyleSource ? `做同款：${sameStyleSource.title}` : `自由生成 · ${currentTypeMeta.label}` }}</span>
        <div class="row">
          <select v-if="onSaleProducts.length" class="select" style="width: 240px" @change="fillFromProduct(($event.target as HTMLSelectElement).value)">
            <option value="">一键套用本店团购商品</option>
            <option v-for="p in onSaleProducts" :key="p.id" :value="String(p.id)">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
          <button v-if="sameStyleSource" class="btn btn-sm" @click="leaveSameStyle">切回自由描述</button>
        </div>
      </div>

      <div v-if="sameStyleSource" class="same-style-editor stack">
        <strong>填几句话，做出本店同款</strong>
        <div class="form-grid">
          <div v-for="field in sameStyleFields.slice(0, 4)" :key="field.key" class="form-field">
            <label :for="`same-style-${field.key}`">{{ field.label || field.key }} <span v-if="field.required" style="color: var(--brand-red)">*</span></label>
            <input :id="`same-style-${field.key}`" v-model="form.variables[field.key]" class="input" :placeholder="field.placeholder || `填写${field.label || field.key}`" maxlength="2000" />
          </div>
        </div>
        <details v-if="sameStyleFields.length > 4">
          <summary>更多模板信息</summary>
          <div v-for="field in sameStyleFields.slice(4)" :key="field.key" class="form-field">
            <label :for="`same-style-${field.key}`">{{ field.label || field.key }}{{ field.required ? '（必填）' : '' }}</label>
            <input :id="`same-style-${field.key}`" v-model="form.variables[field.key]" class="input" :placeholder="field.placeholder" maxlength="2000" />
          </div>
        </details>
      </div>
      <div class="form-field">
        <label for="creation-prompt">{{ sameStyleSource ? '同款出图提示词' : '简单描述产品、卖点和想要的画面' }}</label>
        <textarea id="creation-prompt" v-model="form.prompt" class="textarea" rows="5" placeholder="描述真实产品、价格和画面风格…"></textarea>
        <div v-if="sameStyleSource" class="row"><span class="field-hint">填空会实时更新提示词，也可直接微调下方内容。</span><button class="btn btn-sm" @click="resetSameStylePrompt">按当前填空重新生成</button></div>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>图片标题（内部记录与封面标题）</label>
          <input v-model="form.title" class="input" placeholder="例如：招牌手冲双人套餐主图 / 开业特惠海报" />
        </div>
        <div class="form-field full model-field">
          <label>生成模型</label>
          <div class="current-model-card">
            <div class="stack" style="gap: 7px"><strong>{{ selectedModel?.short_label || selectedModel?.label || (modelsLoading ? '正在加载模型…' : '暂无可用模型') }}</strong><div class="row" style="flex-wrap: wrap"><span class="badge badge-gray">{{ selectedModel?.channel_name || selectedModel?.provider_label || '默认通道' }}</span><span v-for="res in selectedModel?.resolutions || []" :key="res" class="badge badge-gray">{{ res }}</span><span v-if="selectedModel?.duration_range" class="badge badge-blue">{{ selectedModel.duration_range }}</span></div></div>
            <button class="btn" :disabled="modelsLoading || !imageModels.length" @click="showModelPicker = true">切换模型</button>
          </div>
          <strong class="field-hint">{{ currentEstimate.label }}</strong>
          <p v-if="!modelsLoading && !imageModels.length" class="field-hint">暂未获取可用模型，请刷新或联系管理员配置通道。<button class="btn btn-sm" @click="loadAll">重新加载</button></p>
          <ModelPickerModal :open="showModelPicker" :models="imageModels" :image-quantity="imageQuantity" :selected-key="modelSelection" @select="modelSelection = $event" @close="showModelPicker = false" />
          <span class="field-hint">{{ selectedModel?.ratios?.length ? `支持比例：${selectedModel.ratios.join(' / ')}` : '模型由后台上架，可自由切换通道。' }}</span>
        </div>

        <template v-if="activeApp === 'ecom_detail'">
          <div class="form-field">
            <label>详情页规格</label>
            <select v-model="form.spec_key" class="select">
              <option value="set_6_pages">整套 6 屏商品详情页（同时出长图 + 6 张单屏图）</option>
              <option value="single_poster">单张商品卖点主海报</option>
            </select>
          </div>
          <div class="form-field">
            <label>商业视觉配色</label>
            <select v-model="form.theme_style" class="select">
              <option value="food_red">餐饮团购暖红（高转化）</option>
              <option value="luxury_gold">轻奢黑金质感</option>
              <option value="fresh_craft">清新国潮奶油绿</option>
              <option value="tech_blue">门窗家装商务蓝</option>
            </select>
          </div>
          <div class="form-field">
            <label>价格角标（选填）</label>
            <input v-model="form.price_label" class="input" placeholder="如：团购价 ¥68" />
          </div>
        </template>

        <template v-else>
          <div class="form-field">
            <label>画幅尺寸比例</label>
            <select v-model="form.aspect_ratio" class="select">
              <option v-for="ratio in (selectedModel?.ratios?.length ? selectedModel.ratios : ['1:1', '9:16', '16:9'])" :key="ratio" :value="ratio">{{ ratio }}</option>
            </select>
          </div>
          <div class="form-field">
            <label>视觉氛围风格</label>
            <select v-model="form.theme_style" class="select">
              <option value="food_red">暖红促单高转化</option>
              <option value="luxury_gold">高级轻奢质感</option>
              <option value="fresh_craft">自然清新生活风</option>
              <option value="tech_blue">清爽专业商务风</option>
            </select>
          </div>
          <div class="form-field">
            <label>展示价格 / 优惠标签（选填）</label>
            <input v-model="form.price_label" class="input" placeholder="如：限时 ¥68 或 买一送一" />
          </div>
        </template>



        <div v-if="activeApp === 'ecom_detail' && form.spec_key === 'set_6_pages'" class="form-field full stack">
          <label>6 屏商业详情页逐屏编排（可选填自定义每屏标题、卖点及实拍图；全部留空则完全按所选行业模板自动排版）</label>
          <div class="grid-3">
            <div v-for="(sc, idx) in form.screens" :key="idx" class="card stack" style="background: var(--bg-subtle); padding: 10px; gap: 6px">
              <strong style="font-size: 12px">第 {{ idx + 1 }} 屏</strong>
              <input v-model="sc.heading" class="input" :placeholder="SCREEN_PLACEHOLDERS[idx]?.heading || `第 ${idx + 1} 屏标题（可选）`" />
              <textarea v-model="sc.copy" class="textarea" rows="2" :placeholder="SCREEN_PLACEHOLDERS[idx]?.copy || '该屏卖点文案（可选）'"></textarea>
              <select v-model="sc.asset_id" class="select">
                <option :value="null">自动生成 / 使用全局实拍图</option>
                <option v-for="img in imageAssets" :key="img.id" :value="img.id">实拍图 #{{ img.id }} {{ img.name }}</option>
              </select>
            </div>
          </div>
        </div>



        <div class="form-field full" v-if="imageAssets.length">
          <label>可选：上传/选用门店实拍参考图（来自素材中心）</label>
          <div class="row" style="flex-wrap: wrap; gap: 10px">
            <label v-for="img in imageAssets" :key="img.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
              <input type="checkbox" :value="img.id" v-model="form.ref_asset_ids" /> #{{ img.id }} {{ img.name }}
            </label>
          </div>
        </div>
      </div>

      <QuoteSummary :quote="quote" :message="quoteMessage" :loading="quoteLoading" :estimate="currentEstimate.total" @refresh="refreshQuote" />
      <button v-if="retryAvailable" class="btn" :disabled="submitting" @click="retryUnknownCreation">查询 / 重试上次提交（保留原请求，不重复扣费）</button>
      <div class="row">
        <span class="field-hint">AI 模型由平台统一托管，无需商家申请 Key；成图可直接设为团购封面、详情长图或小程序轮播图。</span>
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting || modelsLoading || !selectedModel || !canSubmit" @click="submitImage">
          {{ submitting ? '商业图片生成中...' : `立即生成${currentTypeMeta.label}` }}
        </button>
      </div>
    </div>

    <!-- 3. 我的图片作品 -->
    <div v-if="tab === 'mine'" class="card stack">
      <div class="card-title">
        <span>{{ currentTypeMeta.label }}作品记录</span>
        <div v-if="onSaleProducts.length" class="row">
          <span class="field-hint">一键绑定目标在售商品：</span>
          <select v-model.number="bindProductId" class="select" style="width: 220px">
            <option v-for="p in onSaleProducts" :key="p.id" :value="p.id">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
        </div>
      </div>

      <div class="grid-3">
        <div v-for="c in creations" :key="c.id" class="card stack" style="padding: 12px; gap: 8px; background: var(--bg-subtle)">
          <a v-if="c.result_url" :href="c.result_url" target="_blank">
            <img :src="c.result_url" style="width: 100%; height: 210px; object-fit: cover; border-radius: 8px; border: 1px solid var(--border-color); background: #fff" />
          </a>
          <div class="row" style="justify-content: space-between">
            <strong>{{ c.title }}</strong>
            <span class="badge badge-green">{{ c.status }}</span>
          </div>
          <div class="field-hint mono">
            {{ c.aspect_ratio || '1:1' }} · 扣点 {{ c.charged_points }}
            <span v-if="(c.screen_urls || []).length"> · {{ c.screen_urls.length }} 张分屏</span>
          </div>
          <div class="row" style="flex-wrap: wrap; gap: 6px">
            <a v-if="c.result_url" :href="c.result_url" target="_blank" class="btn btn-sm">看高清原图</a>
            <button v-if="(c.screen_urls || []).length" class="btn btn-sm" @click="previewScreens = c.screen_urls">看 6 屏单图</button>
            <button v-if="c.result_url && (c.product_id || bindProductId)" class="btn btn-sm btn-primary" @click="bindToProduct(c)">
              {{ activeApp === 'ecom_detail' ? '设为封面+详情图' : '设为商品封面图' }}
            </button>
          </div>
        </div>
        <div v-if="!creations.length" class="empty-state" style="grid-column: 1 / -1">暂无图片作品，挑一个视觉灵感模板试试看吧</div>
      </div>
    </div>

    <!-- 6 屏弹窗 -->
    <div v-if="previewScreens.length" class="modal-mask" @click.self="previewScreens = []">
      <div class="modal-box" style="max-width: 900px">
        <div class="modal-header">
          <h3>6 屏商业详情图分屏预览（共 {{ previewScreens.length }} 张）</h3>
          <button class="btn btn-sm" @click="previewScreens = []">关闭</button>
        </div>
        <div class="grid-3" style="max-height: 70vh; overflow-y: auto">
          <div v-for="(u, i) in previewScreens" :key="i" class="stack" style="gap: 6px">
            <a :href="u" target="_blank"><img :src="u" style="width: 100%; border-radius: 8px; border: 1px solid var(--border-color)" /></a>
            <span class="field-hint" style="text-align: center">第 {{ i + 1 }} 屏</span>
          </div>
        </div>
      </div>
    </div>

    <!-- 案例大图灯箱 -->
    <div v-if="previewLightbox" class="modal-mask" @click.self="previewLightbox = ''">
      <div class="modal-box" style="max-width: 560px; text-align: center">
        <div class="modal-header">
          <h3>百炼真实 API 案例原图预览</h3>
          <button class="btn btn-sm" @click="previewLightbox = ''">关闭</button>
        </div>
        <img :src="previewLightbox" style="width: 100%; max-height: 72vh; object-fit: contain; border-radius: 10px" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import ModelPickerModal from '@/components/ModelPickerModal.vue'
import QuoteSummary from '@/components/QuoteSummary.vue'
import { modelEstimate, useCreativeQuote } from '@/utils/creativePricing'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

type ImageAppCode = 'product_image' | 'promo_image' | 'ecom_detail'

const IMAGE_TYPES: Array<{ code: ImageAppCode; label: string; icon: string; tag: string; desc: string }> = [
  { code: 'product_image', label: '产品图', icon: '📸', tag: '棚拍/场景主图', desc: '适合团购套餐主图、美食饮品特写、商品棚拍质感图' },
  { code: 'promo_image', label: '宣传图', icon: '🎯', tag: '海报/Banner', desc: '适合开业大促、限时团购海报、小程序首页轮播横幅' },
  { code: 'ecom_detail', label: 'AI 电商详情页', icon: '🛍️', tag: '6 屏长图', desc: '一键生成 6 屏无水印商品详情长图与独立分屏，直绑团购详情' },
]

const route = useRoute()
const router = useRouter()

const initialApp = (route.meta.imageApp as ImageAppCode) || 'product_image'
const activeApp = ref<ImageAppCode>(initialApp)
const currentTypeMeta = computed(() => IMAGE_TYPES.find((x) => x.code === activeApp.value) || IMAGE_TYPES[0])

const tab = ref<'templates' | 'create' | 'mine'>('templates')
const templates = ref<any[]>([])
const showcaseItems = ref<any[]>([])
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const gbProducts = ref<any[]>([])
const onSaleProducts = computed(() => gbProducts.value.filter((p) => p.status === 'on_sale'))
const bindProductId = ref<number>(0)
const importedProductId = ref<number | null>(null)
const stores = ref<any[]>([])
const tplSearch = ref('')
const tplCategory = ref('')
const tplStyle = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)
const previewScreens = ref<string[]>([])
const previewLightbox = ref('')

const activeShowcaseItems = computed(() => {
  const exact = showcaseItems.value.filter((x) => x.app_code === activeApp.value)
  if (exact.length) return exact
  return showcaseItems.value.filter((x) => x.media_type === 'image')
})

const SCREEN_PLACEHOLDERS = [
  { heading: '第 1 屏：商品主卖点', copy: '例如核心参数、外观亮点或主推服务' },
  { heading: '第 2 屏：细节实拍展示', copy: '例如材质、做工或细节特写说明' },
  { heading: '第 3 屏：内容/规格清单', copy: '例如包含项、尺寸或配置明细' },
  { heading: '第 4 屏：场景体验展示', copy: '例如适用场景、门店环境或使用效果' },
  { heading: '第 5 屏：适用范围与须知', copy: '例如服务范围、预约流程或适用条件' },
  { heading: '第 6 屏：选购提示与保障', copy: '例如售后说明、门店核销或质保条款' },
]

function makeDefaultScreens() {
  return Array.from({ length: 6 }, () => ({ heading: '', copy: '', asset_id: null as number | null }))
}

const form = reactive<any>({
  title: '',
  channel_id: null,
  model_code: '',
  aspect_ratio: '1:1',
  spec_key: 'set_6_pages',
  theme_style: 'food_red',
  price_label: '',
  prompt: '',
  variables: {} as Record<string, string>,
  ref_asset_ids: [] as number[],
  screens: makeDefaultScreens(),
})

const imageModels = ref<any[]>([])
const modelsLoading = ref(true)
const showModelPicker = ref(false)
function modelKey(model: any) { return `${model.channel_id ?? 'legacy'}:${model.model_code}` }
const selectedModel = computed(() => imageModels.value.find(model => model.model_code === form.model_code && (model.channel_id ?? null) === form.channel_id))
const imageQuantity = computed(() => activeApp.value === 'ecom_detail' && form.spec_key === 'set_6_pages' ? 6 : 1)
const currentEstimate = computed(() => modelEstimate(selectedModel.value, 15, imageQuantity.value))
const { quote, loading: quoteLoading, message: quoteMessage, canSubmit, refresh: refreshQuote, submissionKey, prepareSubmission, replaySubmission, retryAvailable, submitted, invalidate } = useCreativeQuote(
  () => activeApp.value, () => ({ channel_id: form.channel_id, model_code: form.model_code, template_id: selectedTpl.value?.id || null, spec_key: activeApp.value === 'ecom_detail' ? form.spec_key : 'single_image', aspect_ratio: form.aspect_ratio }), api, makeIdempotencyKey)
const modelSelection = computed({
  get: () => form.model_code ? modelKey(form) : '',
  set: (key: string) => {
    const model = imageModels.value.find(item => modelKey(item) === key)
    if (model) { form.channel_id = model.channel_id ?? null; form.model_code = model.model_code; alignModel() }
  },
})
function alignModel() {
  const ratios = selectedModel.value?.ratios || []
  if (ratios.length && !ratios.includes(form.aspect_ratio)) form.aspect_ratio = ratios[0]
}
watch(selectedModel, alignModel)
let modelPriceRevision = 0
watch(() => [selectedTpl.value?.id, form.spec_key], async () => {
  const revision = ++modelPriceRevision, app = activeApp.value
  try {
    const result = await api.get('/api/v1/merchant/creative/image-models', { app_code: app, template_id: selectedTpl.value?.id, spec_key: app === 'ecom_detail' ? form.spec_key : 'single_image' })
    if (revision !== modelPriceRevision || app !== activeApp.value) return
    for (const model of imageModels.value) {
      const priced = (result.models || []).find((item: any) => modelKey(item) === modelKey(model))
      if (priced) Object.assign(model, { sale_unit_price: priced.sale_unit_price, billing_unit: priced.billing_unit, priced: priced.priced })
    }
  } catch { for (const model of imageModels.value) model.priced = false }
})

const sameStyleCase = ref<any>(null)
const sameStyleSource = computed(() => selectedTpl.value || sameStyleCase.value)
const defaultFields = [
  { key: 'store_name', label: '门店名', placeholder: '如：拾光咖啡' },
  { key: 'product_name', label: '产品/套餐名', placeholder: '如：双人下午茶套餐' },
  { key: 'selling_points', label: '核心卖点/价格', placeholder: '如：现磨咖啡配甜点，双人 68 元' },
  { key: 'scene_style', label: '画面风格/补充', placeholder: '如：自然光、温馨门店' },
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
const promptValues = computed<Record<string, string>>(() => {
  const variables = form.variables
  const values: Record<string, string> = {}
  for (const field of sameStyleFields.value) values[field.key] = String(variables[field.key] || '').trim() || `【${field.label || field.key}】`
  const product = variables.product_name || variables.product_title || variables.headline
  const selling = [variables.selling_points, variables.price, variables.offer_text].filter(Boolean).join('；')
  return {
    ...values,
    store_name: variables.store_name || (sameStyleFields.value.some((field) => field.key === 'store_name') ? '【门店名】' : '本店'),
    product_name: product || '【产品/套餐名】',
    selling_points: selling || '【核心卖点/价格】',
    scene_style: variables.scene_style || variables.pain_point || sameStyleSource.value?.style || '自然真实，突出商品细节',
  }
})

const sameStylePromptTemplate = computed(() => {
  let template = sameStyleSource.value?.user_prompt_template ||
    `请为「{store_name}」的「{product_name}」制作商品图片。重点展示：{selling_points}。画面风格与补充：{scene_style}。参考「${sameStyleSource.value?.title || '本店商品'}」的表达方式，信息真实，不编造价格和功效。`
  const aliases: Record<string, string> = { product_title: 'product_name', price: 'selling_points', offer_text: 'selling_points', pain_point: 'scene_style' }
  const slots = new Set(Array.from(template.matchAll(/\{\{?\s*([A-Za-z_][\w]*)\s*\}?\}/g), (match: any) => match[1]))
  for (const field of sameStyleFields.value) {
    if (!slots.has(field.key) && !slots.has(aliases[field.key] || field.key)) template += `\n${field.label || field.key}：{${field.key}}。`
  }
  return template
})

type PromptSpan = { key: string; start: number; end: number }
let promptSpans: PromptSpan[] = []
let trackedPrompt = ''
function resetSameStylePrompt() {
  const template = sameStylePromptTemplate.value
  let text = '', offset = 0
  promptSpans = []
  for (const match of template.matchAll(/\{\{?\s*([A-Za-z_][\w]*)\s*\}?\}/g)) {
    text += template.slice(offset, match.index)
    const start = text.length
    text += promptValues.value[match[1]] || `【${match[1]}】`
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
  // A manually rewritten field loses its automatic span; unrelated field spans keep their positions.
  promptSpans = promptSpans.filter((span) => span.end <= start || span.start >= oldEnd).map((span) =>
    span.start >= oldEnd ? { ...span, start: span.start + delta, end: span.end + delta } : span)
  trackedPrompt = next
}

watch([sameStyleSource, promptValues], ([source, values], [previousSource, previousValues]) => {
  if (!source) return
  if (source !== previousSource || !form.prompt) return resetSameStylePrompt()
  trackManualPromptEdit()
  let draft = String(form.prompt)
  const changedKeys = Object.keys(values).filter((key) => values[key] !== previousValues?.[key])
  for (let index = promptSpans.length - 1; index >= 0; index--) {
    const span = promptSpans[index]
    if (!changedKeys.includes(span.key)) continue
    const value = values[span.key]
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
    if (!slots.has(key) || promptSpans.some((span) => span.key === key)) continue
    const label = sameStyleFields.value.find((field) => field.key === key)?.label || defaultFields.find((field) => field.key === key)?.label || key
    draft += `\n${label}：`
    const start = draft.length
    draft += values[key]
    promptSpans.push({ key, start, end: draft.length })
  }
  form.prompt = trackedPrompt = draft
})

function leaveSameStyle() {
  selectedTpl.value = null
  sameStyleCase.value = null
}

function prepareSameStyle(_source: any) {
  importedProductId.value = null
  form.price_label = ''
  form.screens = makeDefaultScreens()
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
  if (cat.includes('服') || cat.includes('鞋') || cat.includes('包')) return '/showcase/covers/fashion.jpg'
  if (cat.includes('门窗') || cat.includes('家居')) return '/showcase/covers/home.jpg'
  if (cat.includes('数码') || cat.includes('3C') || cat.includes('家电')) return '/showcase/covers/digital.jpg'
  if (cat.includes('茶')) return '/showcase/covers/tea.jpg'
  if (cat.includes('促') || cat.includes('大促') || cat.includes('限时')) return '/showcase/covers/promo.jpg'
  return '/showcase/covers/general.jpg'
}

function useShowcaseAsSameStyle(sc: any) {
  const cat = String(sc.category || '')
  const matched = templates.value.find((t) => t.category === cat && (!t.app_code || t.app_code === activeApp.value))
  if (matched) {
    pickTemplate(matched)
  } else {
    // 找不到同应用同行业模板时切入自由创作并预填该案例主题，绝不误套其他行业或应用模板
    selectedTpl.value = null
    sameStyleCase.value = sc
    prepareSameStyle(sc)
    form.aspect_ratio = sc.aspect_ratio || (activeApp.value === 'promo_image' ? '16:9' : '1:1')
    alignModel()
    form.spec_key = 'set_6_pages'
    form.title = `${sc.title} · 本店同款`

    tab.value = 'create'
  }
}

let loadSeq = 0
function switchApp(code: ImageAppCode) {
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
  form.aspect_ratio = code === 'promo_image' ? '16:9' : '1:1'
  loadAll()
}

function pickTemplate(t: any) {
  sameStyleCase.value = null
  selectedTpl.value = t
  prepareSameStyle(t)
  form.title = `${t.title} · 本店定制`
  form.aspect_ratio = t.aspect_ratio || (activeApp.value === 'promo_image' ? '16:9' : '1:1')
  alignModel()
  form.prompt = ''
  if (activeApp.value === 'ecom_detail') {
    form.spec_key = Number(t.page_count) === 1 ? 'single_poster' : 'set_6_pages'
    form.screens = makeDefaultScreens()
  }
  tab.value = 'create'
}

function fillFromProduct(idStr: string) {
  const p = onSaleProducts.value.find((x) => String(x.id) === idStr)
  if (!p) return
  importedProductId.value = p.id
  bindProductId.value = p.id
  const storeName = stores.value[0]?.name || '本店'
  const priceText = `¥${(p.price_fen / 100).toFixed(2)}`
  form.title = `${p.title} · ${currentTypeMeta.value.label}`
  form.price_label = `团购价 ${priceText}`
  fillSameStyleProduct(p, storeName, priceText)
  if (!sameStyleSource.value) form.prompt = `${p.title}，${p.content_desc || ''}，团购价${priceText}`
  if (activeApp.value === 'ecom_detail') {
    form.screens[0].heading = p.title
    form.screens[0].copy = p.content_desc || '门店人气精选'
    if (p.usage_rules) form.screens[5].copy = p.usage_rules
  }
  pushToast(`已带入在售商品「${p.title}」信息`, 'success')
}

async function submitImage() {
  if (!form.title.trim() || submitting.value) return pushToast('请填写图片标题', 'warn')
  if (modelsLoading.value || !selectedModel.value) return pushToast('请先选择可用的生成模型', 'warn')
  if (!selectedTpl.value && !form.prompt.trim() && activeApp.value !== 'ecom_detail') {
    return pushToast('请简单描述你的产品或宣传内容', 'warn')
  }
  const missing = sameStyleFields.value.find((field) => field.required && !String(form.variables[field.key] || '').trim())
  if (sameStyleSource.value && missing) return pushToast(`请填写${missing.label || missing.key}`, 'warn')
  if (!canSubmit.value) return pushToast(quoteMessage.value, 'warn')
  submitting.value = true
  try {
    const payload: any = {
      quote_id: quote.value?.quote_id,
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: form.prompt.trim(),
      aspect_ratio: form.aspect_ratio,
      channel_id: form.channel_id,
      model_code: form.model_code,
      theme_style: form.theme_style,
      price_label: form.price_label.trim(),
      variables: form.variables,
      ref_asset_ids: form.ref_asset_ids,
      product_id: importedProductId.value || undefined,
    }
    if (activeApp.value === 'ecom_detail') {
      payload.spec_key = form.spec_key
      if (form.spec_key === 'set_6_pages') {
        const hasCustomScreen = form.screens.some((s: any) => (s.heading || '').trim() || (s.copy || '').trim() || s.asset_id)
        if (hasCustomScreen) {
          payload.screens = form.screens.map((s: any, idx: number) => ({
            heading: (s.heading || '').trim() || `第 ${idx + 1} 屏`,
            copy: (s.copy || '').trim() || form.prompt.trim() || form.title.trim(),
            asset_id: s.asset_id || null,
          }))
        }
      }
    }
    const requestPayload = prepareSubmission(payload)
    const res = await api.post(`/api/v1/merchant/creative/${activeApp.value}/creations`, requestPayload, {
      idempotencyKey: submissionKey(requestPayload),
    })
    pushToast(`图片生成完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary(), refreshQuote()])
    submitted()
  } catch (e: any) {
    if (e.code === 40009) { submitted(); invalidate(e.message) }
    else if (!e.code || e.code === -1) retryAvailable.value = true
    if (e.data?.task_id && /已.*退回/.test(e.message || '')) { submitted(); await Promise.all([refreshQuote(), refreshMerchantSummary()]) }
    pushToast(e.message || '图片生成失败', 'error')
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

async function bindToProduct(c: any) {
  let prod: any = null
  if (c.product_id) {
    prod = onSaleProducts.value.find((p) => p.id === c.product_id) || null
    if (!prod) {
      if (bindProductId.value && bindProductId.value !== c.product_id) {
        const chosen = onSaleProducts.value.find((p) => p.id === bindProductId.value)
        if (!chosen || !confirm(`原关联商品 #${c.product_id} 已下架或不存在，是否确认改绑到「${chosen.title}」？`)) return
        prod = chosen
      } else {
        return pushToast(`原关联商品 #${c.product_id} 已下架或不在列表中，请先在右上方手动选择目标在售商品`, 'warn')
      }
    }
  } else {
    prod = onSaleProducts.value.find((p) => p.id === bindProductId.value) || null
  }
  if (!prod) return pushToast('请先在右上方选择要绑定的在售团购商品', 'warn')
  try {
    const cleanUrl = (u: string) => (u ? u.split('?')[0] : '')
    const payload: any = { cover_image_url: cleanUrl((c.screen_urls && c.screen_urls[0]) || c.result_url) }
    if (activeApp.value === 'ecom_detail') {
      payload.detail_images = (c.screen_urls && c.screen_urls.length) ? c.screen_urls.map(cleanUrl) : [cleanUrl(c.result_url)]
    }
    await api.put(`/api/v1/merchant/group-buy/products/${prod.id}`, payload)
    pushToast(`已将图片同步到商品「${prod.title}」`, 'success')
  } catch (e: any) {
    pushToast(e.message || '绑定失败', 'error')
  }
}

async function loadAll() {
  const seq = ++loadSeq
  const app = activeApp.value
  modelsLoading.value = true
  const [tpls, list, asts, prods, stList, scRes, modelCatalog] = await Promise.all([
    api.get(`/api/v1/merchant/creative/${app}/templates`).catch(() => []),
    api.get(`/api/v1/merchant/creative/${app}/creations`).catch(() => []),
    api.get('/api/v1/merchant/assets', { page: 1, page_size: 80 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/stores', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/creative/showcase').catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/creative/image-models', { app_code: app, spec_key: app === 'ecom_detail' ? form.spec_key : 'single_image', template_id: selectedTpl.value?.id }).catch(() => null),
  ])
  if (seq !== loadSeq) return
  modelsLoading.value = false
  imageModels.value = modelCatalog?.models || []
  if (!selectedModel.value) { form.model_code = modelCatalog?.default_model || ''; form.channel_id = modelCatalog?.default_channel_id ?? null }
  alignModel()
  templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
  creations.value = Array.isArray(list) ? list : list?.items || []
  assets.value = Array.isArray(asts) ? asts : asts?.items || []
  gbProducts.value = Array.isArray(prods) ? prods : prods?.items || []
  stores.value = Array.isArray(stList) ? stList : stList?.items || []
  showcaseItems.value = Array.isArray(scRes) ? scRes : scRes?.items || []
  if (!bindProductId.value && onSaleProducts.value.length) bindProductId.value = onSaleProducts.value[0].id
}

watch(() => route.meta.imageApp, (next) => {
  if (next && next !== activeApp.value) switchApp(next as ImageAppCode)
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
.same-style-editor { padding-bottom: 16px; border-bottom: 1px solid var(--border-color); }
.same-style-editor .form-grid { gap: 12px; }

.showcase-strip { display: grid; grid-template-columns: repeat(auto-fill, minmax(320px, 1fr)); gap: 12px; }
.showcase-card { display: flex; gap: 12px; padding: 10px; border-radius: 12px; border: 1px solid var(--border-color); background: var(--bg-card); align-items: center; }
.showcase-img { width: 88px; height: 116px; border-radius: 8px; object-fit: cover; cursor: pointer; flex-shrink: 0; }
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
.tpl-meta { padding: 10px 12px 12px; display: flex; flex-direction: column; flex: 1; }
.tpl-title { font-weight: 700; font-size: 14px; margin-top: 4px; color: var(--text-primary); line-height: 1.35; }
.do-same-link { font-size: 12px; font-weight: 700; color: var(--brand-red); }
</style>
