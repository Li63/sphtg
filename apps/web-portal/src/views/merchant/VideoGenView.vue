<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>AI 视频生成中心（AI 探店视频 · AI 短剧带货）</h2>
        <div class="page-subtitle">内置各行业保密专家提示词模板，商家无需懂提示词，只需挑一个行业模板并填写简单产品与门店信息，一键生成高转化带货短片</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="router.push('/merchant/group-buy')">去团购商品管理</button>
        <button class="btn btn-sm" @click="router.push('/merchant/matrix')">去视频剪辑台</button>
        <button class="btn btn-sm" @click="loadAll">刷新模板与成片</button>
      </div>
    </div>

    <!-- 顶部分类标签：AI 探店视频 / AI 短剧带货 / 综合团购视频 -->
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

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">1. 选行业模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">
        {{ selectedTpl ? `2. 填产品信息出片 · ${selectedTpl.title}` : '2. 自由描述出片' }}
      </button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">3. 我的成片库（{{ creations.length }}）</button>
    </div>

    <!-- 1. 行业模板库 -->
    <div v-if="tab === 'templates'" class="stack">
      <div class="toolbar">
        <input v-model="tplSearch" class="input" style="width: 240px" placeholder="搜索餐饮 / 咖啡 / 门窗 / 美业 / 亲子 / 酒店等行业" />
        <select v-model="tplCategory" class="select" style="width: 180px">
          <option value="">全部行业</option>
          <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
        </select>
        <div class="spacer"></div>
        <button class="btn btn-sm" @click="selectedTpl = null; tab = 'create'">跳过模板，直接自由描述出片</button>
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

    <!-- 2. 极简填参出片 -->
    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ selectedTpl ? `模板出片：${selectedTpl.title}（平台内置行业保密提示词已就绪）` : `自由生成 · ${currentTypeMeta.label}` }}</span>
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
          <label>时长（秒，支持 5 / 10 / 15 秒或自定义最长 30 秒） / 画面比例</label>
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

        <!-- 动态极简变量表单（由总后台 variables_schema 驱动） -->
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

    <!-- 3. 我的成片库 -->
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
                  <button v-if="c.asset_id && pois.length" class="btn btn-sm btn-primary" @click="openPublishModal(c)">一键挂团购发布</button>
                  <button class="btn btn-sm" @click="router.push('/merchant/matrix')">去视频剪辑</button>
                </div>
              </td>
            </tr>
            <tr v-if="!creations.length"><td colspan="7" class="empty-state">暂无成片记录，挑一套行业模板试试看吧</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 一键挂载团购发布弹窗 -->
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
          <button class="btn btn-primary" @click="submitGroupBuyPublish">确认提交团购发布</button>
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

function switchApp(code: VideoAppCode) {
  activeApp.value = code
  selectedTpl.value = null
  tplCategory.value = ''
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
  for (const v of t.variables_schema || []) {
    vars[v.key] = v.default || ''
  }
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

function openPublishModal(c: any) {
  pubTarget.value = c
  pubForm.title = c.title
  pubForm.poi_id = pois.value[0]?.id || 0
  // 精准回绑持久化记录的 product_id；若原商品已下架/不存在，严禁静默回退到首件商品，改为仅挂 POI 并提示
  if (c.product_id) {
    const matched = onSaleProducts.value.some((p) => p.id === c.product_id)
    pubForm.product_id = matched ? c.product_id : 0
    if (!matched) {
      pushToast(`该视频原关联商品 #${c.product_id} 已下架或不在当前列表，已重置为“仅挂门店 POI”，请手动重选套餐`, 'warn')
    }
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
    pushToast('已成功提交团购挂载发布任务！可前往「视频号团购 → 内容发布」查看', 'success')
    pubTarget.value = null
  } catch (e: any) {
    pushToast(e.message || '提交发布失败', 'error')
  }
}

async function loadAll() {
  const [tpls, list, asts, prods, poiList, stList] = await Promise.all([
    api.get(`/api/v1/merchant/creative/${activeApp.value}/templates`).catch(() => []),
    api.get(`/api/v1/merchant/creative/${activeApp.value}/creations`).catch(() => []),
    api.get('/api/v1/merchant/assets', { page: 1, page_size: 80 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/pois', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/stores', { page: 1, page_size: 20 }).catch(() => ({ items: [] })),
  ])
  templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
  creations.value = Array.isArray(list) ? list : list?.items || []
  assets.value = Array.isArray(asts) ? asts : asts?.items || []
  gbProducts.value = Array.isArray(prods) ? prods : prods?.items || []
  pois.value = Array.isArray(poiList) ? poiList : poiList?.items || []
  stores.value = Array.isArray(stList) ? stList : stList?.items || []
}

watch(
  () => route.meta.videoApp,
  (next) => {
    if (next && next !== activeApp.value) {
      switchApp(next as VideoAppCode)
    }
  },
)

onMounted(loadAll)
</script>
