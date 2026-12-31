<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>AI 图片生成中心（产品图 · 宣传图 · 电商详情页）</h2>
        <div class="page-subtitle">所有 AI 大模型与行业保密提示词由平台统一提供，商家只需选择图片类型与行业模板，填一句简单产品描述即可一键生成高转化商业大图</div>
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

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 选行业模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填产品信息出图 · ${selectedTpl.title}` : '2. 自由描述出图' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的图片作品（{{ creations.length }}）</button>
    </div>

    <!-- 1. 行业模板库 -->
    <div v-if="tab === 'templates'" class="stack">
      <div class="toolbar">
        <input v-model="tplSearch" class="input" style="width: 240px" placeholder="搜索餐饮 / 咖啡 / 美业 / 门窗 / 促销等行业" />
        <select v-model="tplCategory" class="select" style="width: 180px">
          <option value="">全部行业</option>
          <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
        </select>
        <div class="spacer"></div>
        <button class="btn btn-sm" @click="selectedTpl = null; tab = 'create'">跳过模板，直接自由描述出图</button>
      </div>

      <div class="grid-4">
        <div v-for="t in filteredTemplates" :key="t.id" class="card stack" style="gap: 8px">
          <div class="row" style="justify-content: space-between">
            <span class="badge badge-red">{{ t.category }}</span>
            <span class="badge badge-gray mono">{{ activeApp === 'ecom_detail' ? `${t.page_count || 6} 屏` : (t.aspect_ratio || '1:1') }}</span>
          </div>
          <strong>{{ t.title }}</strong>
          <div class="field-hint">{{ t.style }} · {{ t.sample_script }}</div>
          <div class="row" style="flex-wrap: wrap; gap: 4px" v-if="(t.tags || []).length">
            <span v-for="tag in t.tags" :key="tag" class="badge badge-blue">{{ tag }}</span>
          </div>
          <div class="spacer"></div>
          <button class="btn btn-primary btn-sm" @click="pickTemplate(t)">选用此模板出图</button>
        </div>
        <div v-if="!filteredTemplates.length" class="empty-state" style="grid-column: 1 / -1">暂无匹配模板</div>
      </div>
    </div>

    <!-- 2. 极简填参出图 -->
    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ selectedTpl ? `模板出图：${selectedTpl.title}（已自动加载行业保密提示词）` : `自由生成 · ${currentTypeMeta.label}` }}</span>
        <div class="row">
          <select v-if="onSaleProducts.length" class="select" style="width: 240px" @change="fillFromProduct(($event.target as HTMLSelectElement).value)">
            <option value="">一键带入自家在售团购商品</option>
            <option v-for="p in onSaleProducts" :key="p.id" :value="String(p.id)">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
          <button v-if="selectedTpl" class="btn btn-sm" @click="selectedTpl = null">切回自由描述</button>
        </div>
      </div>

      <div class="form-grid">
        <div class="form-field">
          <label>图片标题（内部记录与封面标题）</label>
          <input v-model="form.title" class="input" placeholder="例如：招牌手冲双人套餐主图 / 开业特惠海报" />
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
              <option value="1:1">1:1 方形（团购商品主图 / 朋友圈九宫格）</option>
              <option value="9:16">9:16 竖屏海报（视频号封面 / 朋友圈大图）</option>
              <option value="16:9">16:9 横幅（小程序首页轮播 Banner）</option>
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

        <!-- 动态模板变量（极简 2~4 个字段） -->
        <template v-if="selectedTpl && (selectedTpl.variables_schema || []).length">
          <div v-for="v in selectedTpl.variables_schema" :key="v.key" class="form-field">
            <label>{{ v.label }} <span v-if="v.required" style="color: var(--brand-red)">*</span></label>
            <input v-model="form.variables[v.key]" class="input" :placeholder="v.placeholder || `请输入${v.label}`" />
          </div>
        </template>

        <!-- 6 屏逐屏编排 -->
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

        <div class="form-field full">
          <label>{{ selectedTpl ? '补充产品描述或画面细节（可选）' : '简单描述你的产品、卖点和想要的效果' }}</label>
          <textarea v-model="form.prompt" class="textarea" rows="3" placeholder="例如：现磨手冲拿铁搭配提拉米苏，暖色木桌自然光特写，突出双人下午茶惬意氛围..."></textarea>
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

      <div class="row">
        <span class="field-hint">AI 模型由平台统一托管，无需商家申请 Key；成图可直接设为团购封面、详情长图或小程序轮播图。</span>
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting" @click="submitImage">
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
            <img :src="c.result_url" style="width: 100%; height: 190px; object-fit: cover; border-radius: 8px; border: 1px solid var(--border-color); background: #fff" />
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
            <button
              v-if="c.result_url && (c.product_id || bindProductId)"
              class="btn btn-sm btn-primary"
              @click="bindToProduct(c)"
            >
              {{ activeApp === 'ecom_detail' ? '设为封面+详情图' : '设为商品封面图' }}
            </button>
          </div>
        </div>
        <div v-if="!creations.length" class="empty-state" style="grid-column: 1 / -1">暂无图片作品，挑一个行业模板试试看吧</div>
      </div>
    </div>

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
  </div>
</template>

<script setup lang="ts">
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
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const gbProducts = ref<any[]>([])
const onSaleProducts = computed(() => gbProducts.value.filter((p) => p.status === 'on_sale'))
const bindProductId = ref<number>(0)
const importedProductId = ref<number | null>(null)
const stores = ref<any[]>([])
const tplSearch = ref('')
const tplCategory = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)
const previewScreens = ref<string[]>([])

const SCREEN_PLACEHOLDERS = [
  { heading: '第 1 屏：商品主卖点', copy: '例如核心参数、外观亮点或主推服务' },
  { heading: '第 2 屏：细节实拍展示', copy: '例如材质、做工或细节特写说明' },
  { heading: '第 3 屏：内容/规格清单', copy: '例如包含项、尺寸或配置明细' },
  { heading: '第 4 屏：场景体验展示', copy: '例如适用场景、门店环境或使用效果' },
  { heading: '第 5 屏：适用范围与须知', copy: '例如服务范围、预约流程或适用条件' },
  { heading: '第 6 屏：选购提示与保障', copy: '例如售后说明、门店核销或质保条款' },
]

function makeDefaultScreens() {
  return Array.from({ length: 6 }, () => ({
    heading: '',
    copy: '',
    asset_id: null as number | null,
  }))
}

const form = reactive<any>({
  title: '',
  aspect_ratio: '1:1',
  spec_key: 'set_6_pages',
  theme_style: 'food_red',
  price_label: '',
  prompt: '',
  variables: {} as Record<string, string>,
  ref_asset_ids: [] as number[],
  screens: makeDefaultScreens(),
})

const imageAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type || a.media_type) === 'image'))
const categories = computed(() => Array.from(new Set(templates.value.map((t) => t.category).filter(Boolean))))
const filteredTemplates = computed(() => {
  const q = tplSearch.value.trim().toLowerCase()
  return templates.value.filter((t) => {
    if (tplCategory.value && t.category !== tplCategory.value) return false
    if (q && !`${t.title} ${t.category} ${t.style} ${t.sample_script} ${(t.tags || []).join(' ')}`.toLowerCase().includes(q)) return false
    return true
  })
})

function switchApp(code: ImageAppCode) {
  activeApp.value = code
  selectedTpl.value = null
  tplCategory.value = ''
  tplSearch.value = ''
  tab.value = 'templates'
  form.aspect_ratio = code === 'promo_image' ? '16:9' : '1:1'
  loadAll()
}

function pickTemplate(t: any) {
  selectedTpl.value = t
  form.title = `${t.title} · 本店定制`
  form.aspect_ratio = t.aspect_ratio || (activeApp.value === 'promo_image' ? '16:9' : '1:1')
  form.prompt = t.sample_script || ''
  if (activeApp.value === 'ecom_detail') {
    form.spec_key = Number(t.page_count) === 1 ? 'single_poster' : 'set_6_pages'
    form.screens = makeDefaultScreens()
  }
  const vars: Record<string, string> = {}
  for (const v of t.variables_schema || []) {
    vars[v.key] = v.default || ''
  }
  form.variables = vars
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
  form.prompt = `${p.title}，${p.content_desc || '到店热销人气套餐'}，${p.usage_rules || '未消费随时可退'}`
  form.variables.product_name = p.title
  form.variables.product_title = p.title
  form.variables.headline = `${p.title} 限时特惠`
  form.variables.offer_text = `团购价 ${priceText}`
  form.variables.store_name = storeName
  form.variables.selling_points = p.content_desc || '品质优选，随时可退'
  if (activeApp.value === 'ecom_detail') {
    form.screens[0].heading = p.title
    form.screens[0].copy = p.content_desc || '门店人气精选套餐'
    form.screens[5].copy = p.usage_rules || '未消费随时可退，支持提前预约'
  }
  pushToast(`已自动带入在售商品「${p.title}」信息`, 'success')
}

async function submitImage() {
  if (!form.title.trim() || submitting.value) return pushToast('请填写图片标题', 'warn')
  if (!selectedTpl.value && !form.prompt.trim() && activeApp.value !== 'ecom_detail') {
    return pushToast('请简单描述你的产品或宣传内容', 'warn')
  }
  submitting.value = true
  try {
    const payload: any = {
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: form.prompt.trim(),
      aspect_ratio: form.aspect_ratio,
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
          // 仅在商家手动编排了分屏时提交 6 屏，空屏以中性标题兜底避免索引错位；全未填写时交给后端按所选行业模板渲染
          payload.screens = form.screens.map((s: any, idx: number) => ({
            heading: (s.heading || '').trim() || `第 ${idx + 1} 屏`,
            copy: (s.copy || '').trim() || form.prompt.trim() || form.title.trim(),
            asset_id: s.asset_id || null,
          }))
        }
      }
    }
    const res = await api.post(`/api/v1/merchant/creative/${activeApp.value}/creations`, payload, {
      idempotencyKey: makeIdempotencyKey(`img_${activeApp.value}`),
    })
    pushToast(`图片生成完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '图片生成失败', 'error')
  } finally {
    submitting.value = false
  }
}

async function bindToProduct(c: any) {
  let prod: any = null
  if (c.product_id) {
    prod = onSaleProducts.value.find((p) => p.id === c.product_id) || null
    if (!prod) {
      // 严禁静默回退到首件商品，防止覆盖错误商品封面/详情图
      if (bindProductId.value && bindProductId.value !== c.product_id) {
        const chosen = onSaleProducts.value.find((p) => p.id === bindProductId.value)
        if (!chosen || !confirm(`该作品原关联商品 #${c.product_id} 已下架或不存在，是否确认改绑到当前选中的「${chosen.title}」？`)) {
          return
        }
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
    const payload: any = {
      cover_image_url: cleanUrl((c.screen_urls && c.screen_urls[0]) || c.result_url),
    }
    if (activeApp.value === 'ecom_detail') {
      payload.detail_images = (c.screen_urls && c.screen_urls.length)
        ? c.screen_urls.map(cleanUrl)
        : [cleanUrl(c.result_url)]
    }
    await api.put(`/api/v1/merchant/group-buy/products/${prod.id}`, payload)
    pushToast(`已将图片同步到商品「${prod.title}」，前往店铺设计或顾客端即可实时预览`, 'success')
  } catch (e: any) {
    pushToast(e.message || '绑定失败', 'error')
  }
}

async function loadAll() {
  const [tpls, list, asts, prods, stList] = await Promise.all([
    api.get(`/api/v1/merchant/creative/${activeApp.value}/templates`).catch(() => []),
    api.get(`/api/v1/merchant/creative/${activeApp.value}/creations`).catch(() => []),
    api.get('/api/v1/merchant/assets', { page: 1, page_size: 80 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/stores', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
  ])
  templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
  creations.value = Array.isArray(list) ? list : list?.items || []
  assets.value = Array.isArray(asts) ? asts : asts?.items || []
  gbProducts.value = Array.isArray(prods) ? prods : prods?.items || []
  stores.value = Array.isArray(stList) ? stList : stList?.items || []
  if (!bindProductId.value && onSaleProducts.value.length) {
    bindProductId.value = onSaleProducts.value[0].id
  }
}

watch(
  () => route.meta.imageApp,
  (next) => {
    if (next && next !== activeApp.value) {
      switchApp(next as ImageAppCode)
    }
  },
)

onMounted(loadAll)
</script>
