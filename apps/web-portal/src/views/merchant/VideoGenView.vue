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
    <div v-if="activeShowcaseItems.length && tab === 'templates'" class="card stack" style="gap: 10px; background: linear-gradient(135deg, #fff8f6, #ffffff)">
      <div class="row" style="justify-content: space-between">
        <strong style="font-size: 14px">🎬 真实 AI 视频大模型生成标杆样片（点击直接在线播放，觉得好立刻做同款）</strong>
        <span class="badge badge-red">百炼实时 API 实测出片</span>
      </div>
      <div class="showcase-strip">
        <div v-for="sc in activeShowcaseItems" :key="sc.id" class="showcase-card">
          <div class="showcase-thumb-wrap" @click="openVideoPreview(sc)">
            <img :src="sc.cover_url" class="showcase-img" />
            <span class="play-pill">▶</span>
          </div>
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
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 选行业视频模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填产品信息做同款 · ${selectedTpl.title}` : '2. 自由描述出片' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的成片库（{{ creations.length }}）</button>
    </div>

    <!-- 1. 3:4 竖版商业视频画廊（严格对标图 2 / 图 3） -->
    <div v-if="tab === 'templates'" class="stack" style="gap: 12px">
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
          <button class="btn btn-sm" @click="selectedTpl = null; tab = 'create'">跳过模板自由出片</button>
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

    <!-- 2. 极简填参出片 -->
    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ selectedTpl ? `模板做同款：${selectedTpl.title}（平台内置行业保密提示词已就绪）` : `自由生成 · ${currentTypeMeta.label}` }}</span>
        <div class="row">
          <select v-if="onSaleProducts.length" class="select" style="width: 240px" @change="fillFromGroupBuy(($event.target as HTMLSelectElement).value)">
            <option value="">一键导入自家在售团购套餐</option>
            <option v-for="p in onSaleProducts" :key="p.id" :value="String(p.id)">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
          <button v-if="selectedTpl" class="btn btn-sm" @click="selectedTpl = null">切回自由创作</button>
        </div>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>成片标题</label>
          <input v-model="form.title" class="input" placeholder="如：周末双人特惠餐探店 / 门窗静音实测短剧" />
        </div>
        <div class="form-field">
          <label>时长（秒） / 画面比例</label>
          <div class="row">
            <select v-model.number="form.duration_sec" class="select mono" style="width: 110px">
              <option :value="5">5 秒</option>
              <option :value="10">10 秒</option>
              <option :value="15">15 秒（推荐）</option>
              <option :value="20">20 秒</option>
              <option :value="30">30 秒</option>
            </select>
            <select v-model="form.aspect_ratio" class="select" style="flex: 1">
              <option value="9:16">9:16 竖屏（视频号/抖音首选）</option>
              <option value="16:9">16:9 横屏</option>
              <option value="1:1">1:1 方形</option>
            </select>
          </div>
        </div>

        <template v-if="selectedTpl && (selectedTpl.variables_schema || []).length">
          <div v-for="v in selectedTpl.variables_schema" :key="v.key" class="form-field">
            <label>{{ v.label }} <span v-if="v.required" style="color: var(--brand-red)">*</span></label>
            <input v-model="form.variables[v.key]" class="input" :placeholder="v.placeholder || `请输入${v.label}`" />
          </div>
        </template>

        <div class="form-field full">
          <label>{{ selectedTpl ? '补充个性化卖点或门店特色（可选）' : '简单描述你的产品、目标人群与想拍的剧情/画面' }}</label>
          <textarea v-model="form.prompt" class="textarea" rows="3" placeholder="写明产品亮点、真实价格或想突出的冲突痛点，无需写复杂镜头指令..."></textarea>
        </div>

        <div class="form-field full" v-if="imageAssets.length">
          <label>可选：门店实拍图 / 商品参考图（来自素材中心）</label>
          <div class="row" style="flex-wrap: wrap; gap: 10px">
            <label v-for="img in imageAssets" :key="img.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
              <input type="checkbox" :value="img.id" v-model="form.ref_asset_ids" /> #{{ img.id }} {{ img.name }}
            </label>
          </div>
        </div>
      </div>

      <div class="row">
        <span class="field-hint">所有 AI 视频大模型与行业提示词由平台统一提供，保密提示词仅在云端自动融合渲染。</span>
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting" @click="submitVideo">
          {{ submitting ? '视频生成中...' : `立即生成${currentTypeMeta.label}` }}
        </button>
      </div>
    </div>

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
                <div class="row" style="gap: 6px; flex-wrap: wrap">
                  <a v-if="c.result_url" :href="c.result_url" target="_blank" class="btn btn-sm">播放 / 下载</a>
                  <button v-if="c.asset_id" class="btn btn-sm btn-primary" @click="openQuickPublish(c)">🚀 一键发布</button>
                  <button v-if="c.asset_id && pois.length" class="btn btn-sm btn-soft" @click="openPublishModal(c)">挂团购 POI</button>
                  <button class="btn btn-sm" @click="router.push('/merchant/matrix')">去视频矩阵</button>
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
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'

type VideoAppCode = 'shop_review' | 'short_drama' | 'video_gen'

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
const templates = ref<any[]>([])
const showcaseItems = ref<any[]>([])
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

const activeShowcaseItems = computed(() => {
  const exact = showcaseItems.value.filter((x) => x.app_code === activeApp.value)
  if (exact.length) return exact
  return showcaseItems.value.filter((x) => x.media_type === 'video')
})

const form = reactive<any>({
  title: '',
  duration_sec: 15,
  aspect_ratio: '9:16',
  prompt: '',
  variables: {} as Record<string, string>,
  ref_asset_ids: [] as number[],
})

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
  const found = activeShowcaseItems.value[0]
  return found?.media_url || ''
}

function openVideoPreview(sc: any) {
  videoPreviewTarget.value = sc
}

function useShowcaseAsSameStyle(sc: any) {
  const cat = String(sc.category || '')
  const matched = templates.value.find((t) => t.category === cat && (!t.app_code || t.app_code === activeApp.value))
  if (matched) {
    pickTemplate(matched)
  } else {
    selectedTpl.value = null
    form.title = `${sc.title} · 本店同款`
    form.prompt = `${sc.category}行业短视频，参考「${sc.title}」的镜头节奏与表达风格`
    tab.value = 'create'
  }
}

let loadSeq = 0
function switchApp(code: VideoAppCode) {
  activeApp.value = code
  selectedTpl.value = null
  templates.value = []
  creations.value = []
  tplCategory.value = ''
  tplStyle.value = ''
  tplSearch.value = ''
  tab.value = 'templates'
  loadAll()
}

function productNameById(pid?: number | null) {
  if (!pid) return '未指定套餐'
  const p = gbProducts.value.find((x) => x.id === pid)
  return p ? p.title : `商品 #${pid}`
}

function pickTemplate(t: any) {
  selectedTpl.value = t
  form.title = `${t.title} · 本店推广`
  form.duration_sec = Math.min(30, t.duration_sec || 15)
  form.aspect_ratio = t.aspect_ratio || '9:16'
  form.prompt = ''
  const vars: Record<string, string> = {}
  for (const v of t.variables_schema || []) vars[v.key] = v.default || ''
  form.variables = vars
  tab.value = 'create'
}

function fillFromGroupBuy(idStr: string) {
  const p = onSaleProducts.value.find((x) => String(x.id) === idStr)
  if (!p) return
  importedProductId.value = p.id
  const storeName = stores.value[0]?.name || '本店'
  const priceText = `${(p.price_fen / 100).toFixed(2)}元`
  form.title = `${p.title} · ${currentTypeMeta.value.label}`
  form.variables.store_name = storeName
  form.variables.product_title = p.title
  form.variables.price = priceText
  form.variables.selling_points = p.content_desc || p.usage_rules || '限时特惠，随时可退'
  if (activeApp.value === 'short_drama' && !form.variables.pain_point) {
    form.variables.pain_point = '平时花冤枉钱还踩坑，不知道选哪家'
  }
  form.prompt = `${storeName}推出${p.title}，团购价${priceText}，${p.content_desc || ''}`
  pushToast(`已带入在售套餐「${p.title}」信息`, 'success')
}

async function submitVideo() {
  if (!form.title.trim() || submitting.value) return pushToast('请填写成片标题', 'warn')
  if (!selectedTpl.value && !form.prompt.trim()) return pushToast('请简单描述你的产品或想拍的内容', 'warn')
  submitting.value = true
  try {
    const res = await api.post(`/api/v1/merchant/creative/${activeApp.value}/creations`, {
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: form.prompt.trim(),
      duration_sec: Number(form.duration_sec || 15),
      aspect_ratio: form.aspect_ratio,
      variables: form.variables,
      ref_asset_ids: form.ref_asset_ids,
      product_id: importedProductId.value || undefined,
    }, { idempotencyKey: makeIdempotencyKey(`vgen_${activeApp.value}`) })
    pushToast(`视频生成完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '视频生成失败', 'error')
  } finally {
    submitting.value = false
  }
}

function openQuickPublish(c: any) {
  quickPubTarget.value = c
  showQuickPub.value = true
}

function openPublishModal(c: any) {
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
  const [tpls, list, asts, prods, poiList, stList, scRes] = await Promise.all([
    api.get(`/api/v1/merchant/creative/${app}/templates`).catch(() => []),
    api.get(`/api/v1/merchant/creative/${app}/creations`).catch(() => []),
    api.get('/api/v1/merchant/assets', { page: 1, page_size: 80 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/pois', { page: 1, page_size: 20, enabled: 'true' }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/stores', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/creative/showcase').catch(() => ({ items: [] })),
  ])
  if (seq !== loadSeq) return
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
.showcase-strip { display: grid; grid-template-columns: repeat(auto-fill, minmax(320px, 1fr)); gap: 12px; }
.showcase-card { display: flex; gap: 12px; padding: 10px; border-radius: 12px; border: 1px solid var(--border-color); background: var(--bg-card); align-items: center; }
.showcase-thumb-wrap { position: relative; width: 88px; height: 116px; border-radius: 8px; overflow: hidden; cursor: pointer; flex-shrink: 0; }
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
