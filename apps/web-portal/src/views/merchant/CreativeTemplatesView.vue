<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>{{ appTitle }}（模板同款 + 商业级自由创作）</h2>
        <div class="page-subtitle">{{ appSubtitle }}</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新模板与作品</button>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">灵感模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">{{ selectedTpl ? `做同款 · ${selectedTpl.title}` : '结构化自由设计' }}</button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">我的作品（{{ creations.length }}）</button>
    </div>

    <div v-if="tab === 'templates'" class="stack">
      <div class="toolbar">
        <input v-model="tplSearch" class="input" style="width: 240px" placeholder="按行业、品类或主题筛选模板" />
        <select v-model="tplCategory" class="select" style="width: 180px">
          <option value="">全部分类</option>
          <option v-for="cat in categories" :key="cat" :value="cat">{{ cat }}</option>
        </select>
      </div>
      <div class="grid-4">
        <div v-for="t in filteredTemplates" :key="t.id" class="card stack" style="gap: 8px">
          <div class="row" style="justify-content: space-between">
            <span class="badge badge-red">{{ t.category }}</span>
            <span class="badge badge-gray mono">{{ appCode === 'ecom_detail' ? `${t.page_count || 6} 屏` : `${t.duration_sec || 15}s` }}</span>
          </div>
          <strong>{{ t.title }}</strong>
          <div class="field-hint">{{ t.style }} · {{ t.sample_script }}</div>
          <div class="spacer"></div>
          <button class="btn btn-primary btn-sm" @click="useTemplate(t)">做同款</button>
        </div>
      </div>
    </div>

    <div v-if="tab === 'create'" class="card stack">
      <div class="card-title">
        <span>{{ selectedTpl ? `套用模板：${selectedTpl.title}` : '商业级自由设计模式' }}</span>
        <div class="row">
          <select v-if="appCode === 'ecom_detail' && gbProducts.length" class="select" style="width: 220px" @change="fillFromProduct(($event.target as HTMLSelectElement).value)">
            <option value="">一键带入自家团购商品信息</option>
            <option v-for="p in gbProducts" :key="p.id" :value="String(p.id)">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
          <button v-if="selectedTpl" class="btn btn-sm" @click="selectedTpl = null">切回自由创作</button>
        </div>
      </div>

      <div class="form-grid">
        <div class="form-field"><label>作品标题</label><input v-model="form.title" class="input" placeholder="写明门店、新品或商品款号" /></div>
        <div class="form-field" v-if="appCode !== 'ecom_detail'">
          <label>成片时长（最长 30 秒）</label>
          <input v-model.number="form.duration_sec" type="number" min="5" max="30" class="input mono" />
        </div>
        <template v-else>
          <div class="form-field">
            <label>详情图规格与张数</label>
            <select v-model="form.spec_key" class="select">
              <option value="set_6_pages">整套 6 屏商品详情图（同时输出长图+6张分屏图）</option>
              <option value="single_poster">单张主卖点海报</option>
            </select>
          </div>
          <div class="form-field">
            <label>商业视觉配色风格</label>
            <select v-model="form.theme_style" class="select">
              <option value="food_red">餐饮团购暖红（高转化）</option>
              <option value="luxury_gold">轻奢黑金质感</option>
              <option value="fresh_craft">清新国潮奶油绿</option>
              <option value="tech_blue">品质家装商务蓝</option>
            </select>
          </div>
          <div class="form-field">
            <label>海报价格角标（选填）</label>
            <input v-model="form.price_label" class="input" placeholder="如：团购价 ¥68" />
          </div>
        </template>

        <div v-if="appCode === 'ecom_detail' && form.spec_key === 'set_6_pages'" class="form-field full stack">
          <label>6 屏商业详情页逐屏编排（每屏可独立配标题、卖点与实拍参考图）</label>
          <div class="grid-3">
            <div v-for="(sc, idx) in form.screens" :key="idx" class="card stack" style="background: var(--bg-subtle); padding: 10px; gap: 6px">
              <strong style="font-size: 12px">第 {{ idx + 1 }} 屏</strong>
              <input v-model="sc.heading" class="input" placeholder="该屏标题" />
              <textarea v-model="sc.copy" class="textarea" rows="2" placeholder="该屏核心卖点文案"></textarea>
              <select v-model="sc.asset_id" class="select">
                <option :value="null">自动排版/使用全局参考图</option>
                <option v-for="img in imageAssets" :key="img.id" :value="img.id">实拍图 #{{ img.id }} {{ img.name }}</option>
              </select>
            </div>
          </div>
        </div>

        <div class="form-field full">
          <label>{{ appCode === 'shop_review' ? '探店台词与门店实拍亮点' : appCode === 'short_drama' ? '商品卖点与剧情对话' : '总体商品卖点补充说明' }}</label>
          <textarea v-model="form.prompt" class="textarea" rows="3"></textarea>
        </div>

        <div class="form-field full" v-if="imageAssets.length">
          <label>全局实拍参考图（来自素材中心）</label>
          <div class="row" style="flex-wrap: wrap">
            <label v-for="img in imageAssets" :key="img.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
              <input type="checkbox" :value="img.id" v-model="form.ref_asset_ids" /> #{{ img.id }} {{ img.name }}
            </label>
          </div>
        </div>
      </div>

      <div class="row">
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting" @click="submitCreation">
          {{ submitting ? '生成中...' : (appCode === 'ecom_detail' ? '生成商业级电商详情图' : '提交视频制作') }}
        </button>
      </div>
    </div>

    <div v-if="tab === 'mine'" class="card stack">
      <div class="card-title">
        <span>我的创作作品（交付前请逐项核对店名、价格与参数）</span>
        <div v-if="appCode === 'ecom_detail' && gbProducts.length" class="row">
          <span class="field-hint">一键回写目标团购商品：</span>
          <select v-model.number="bindProductId" class="select" style="width: 220px">
            <option v-for="p in gbProducts" :key="p.id" :value="p.id">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
        </div>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>任务号</th><th>作品标题</th><th>模式 / 分屏</th><th>状态</th><th>扣点</th><th>预览与一键绑定团购</th></tr></thead>
          <tbody>
            <tr v-for="c in creations" :key="c.id">
              <td class="mono">{{ c.task_id }}</td>
              <td><strong>{{ c.title }}</strong></td>
              <td>
                <span class="badge badge-blue">{{ c.mode === 'template' ? '做同款' : '自由设计' }}</span>
                <span v-if="(c.screen_urls || []).length" class="badge badge-green" style="margin-left: 4px">{{ c.screen_urls.length }} 张分屏</span>
              </td>
              <td><span class="badge badge-green">{{ c.status }}</span></td>
              <td class="mono">{{ c.charged_points }}</td>
              <td>
                <div class="row" style="flex-wrap: wrap; gap: 6px">
                  <a v-if="c.result_url" :href="c.result_url" target="_blank" class="btn btn-sm">查看长图 / 成片</a>
                  <button v-if="(c.screen_urls || []).length" class="btn btn-sm" @click="previewScreens = c.screen_urls">看 6 屏单图</button>
                  <button
                    v-if="appCode === 'ecom_detail' && c.result_url && bindProductId"
                    class="btn btn-sm btn-primary"
                    @click="bindDetailToProduct(c)"
                  >
                    设为团购封面+详情图
                  </button>
                </div>
              </td>
            </tr>
            <tr v-if="!creations.length"><td colspan="6" class="empty-state">暂无作品，请从灵感模板做同款或自由设计</td></tr>
          </tbody>
        </table>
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
            <span class="field-hint" style="text-align: center">第 {{ i + 1 }} 屏（点击查看大图）</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const route = useRoute()
const appCode = computed(() => String(route.meta.creativeCode || 'shop_review'))
const appTitle = computed(() =>
  appCode.value === 'shop_review' ? 'AI 探店视频' : appCode.value === 'short_drama' ? 'AI 短剧带货视频' : 'AI 电商详情页设计',
)
const appSubtitle = computed(() =>
  appCode.value === 'shop_review'
    ? '16 套行业探店灵感模板 + 门店实拍图替换，最长 30 秒探店短片'
    : appCode.value === 'short_drama'
      ? '16 套高转化商品剧情短剧模板 + 商品参考图一致性校验，最长 30 秒'
      : '6 屏商业级商品详情页设计器（4 套商业配色 + 逐屏卖点/实拍图编排 + 整套长图与 6 屏单图输出 + 一键绑定团购商品）',
)

function emptyScreens() {
  return [
    { heading: '第 1 屏 · 核心主卖点', copy: '', asset_id: null as number | null },
    { heading: '第 2 屏 · 使用场景', copy: '', asset_id: null as number | null },
    { heading: '第 3 屏 · 细节与品质', copy: '', asset_id: null as number | null },
    { heading: '第 4 屏 · 口碑与实测', copy: '', asset_id: null as number | null },
    { heading: '第 5 屏 · 规格参数', copy: '', asset_id: null as number | null },
    { heading: '第 6 屏 · 服务保障', copy: '', asset_id: null as number | null },
  ]
}

const tab = ref<'templates' | 'create' | 'mine'>('templates')
const templates = ref<any[]>([])
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const gbProducts = ref<any[]>([])
const bindProductId = ref<number>(0)
const previewScreens = ref<string[]>([])
const tplSearch = ref('')
const tplCategory = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)

const form = reactive<any>({
  title: '',
  duration_sec: 15,
  spec_key: 'set_6_pages',
  theme_style: 'food_red',
  price_label: '',
  prompt: '',
  screens: emptyScreens(),
  ref_asset_ids: [] as number[],
})

const imageAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type) === 'image'))
const categories = computed(() => Array.from(new Set(templates.value.map((t) => t.category).filter(Boolean))))
const filteredTemplates = computed(() => {
  const q = tplSearch.value.trim().toLowerCase()
  return templates.value.filter((t) => {
    if (tplCategory.value && t.category !== tplCategory.value) return false
    if (q && !`${t.title} ${t.category} ${t.style} ${t.sample_script}`.toLowerCase().includes(q)) return false
    return true
  })
})

function fillFromProduct(idStr: string) {
  const p = gbProducts.value.find((x) => String(x.id) === idStr)
  if (!p) return
  bindProductId.value = p.id
  form.title = p.title
  form.price_label = `团购价 ¥${(p.price_fen / 100).toFixed(2)}`
  form.prompt = `${p.content_desc || p.title}。${p.usage_rules || ''}`
  form.screens[0].copy = p.content_desc || p.title
  form.screens[4].copy = `${p.title}，特惠价 ¥${(p.price_fen / 100).toFixed(2)}，${p.usage_rules || '随时可退'}`
  pushToast(`已带入团购商品「${p.title}」信息`, 'success')
}

function useTemplate(t: any) {
  selectedTpl.value = t
  form.title = `${t.title} · 本店定制版`
  form.prompt = t.sample_script || ''
  form.price_label = ''
  form.duration_sec = Math.min(30, t.duration_sec || 15)
  if (appCode.value === 'ecom_detail') {
    const parts = String(t.sample_script || '').split(/[①②③④⑤⑥；;。|\n]+/).map((s) => s.trim()).filter(Boolean)
    form.screens = emptyScreens().map((sc, idx) => ({
      ...sc,
      copy: parts[idx] || '',
    }))
  }
  tab.value = 'create'
}

async function submitCreation() {
  if (!form.title.trim() || submitting.value) return pushToast('请填写作品标题', 'warn')
  const filledScreens = form.screens.filter((s: any) => String(s.copy || '').trim())
  if (appCode.value !== 'ecom_detail' && !form.prompt.trim()) {
    return pushToast('请填写创作台词或卖点说明', 'warn')
  }
  const promptText = appCode.value === 'ecom_detail'
    ? (form.prompt.trim() || filledScreens.map((s: any) => `${s.heading}：${s.copy}`).join('；'))
    : form.prompt.trim()
  if (!promptText) return pushToast('请至少填写总体卖点或分屏文案', 'warn')
  submitting.value = true
  try {
    const payload: any = {
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      title: form.title.trim(),
      prompt: promptText,
      duration_sec: form.duration_sec,
      spec_key: form.spec_key,
      ref_asset_ids: form.ref_asset_ids,
    }
    if (appCode.value === 'ecom_detail') {
      payload.theme_style = form.theme_style
      payload.price_label = form.price_label
      if (form.spec_key === 'set_6_pages' && filledScreens.length) {
        payload.screens = filledScreens
      }
    }
    const res = await api.post(`/api/v1/merchant/creative/${appCode.value}/creations`, payload, { idempotencyKey: makeIdempotencyKey(`cr_${appCode.value}`) })
    pushToast(`制作任务已完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '提交制作失败', 'error') } finally { submitting.value = false }
}

async function bindDetailToProduct(c: any) {
  if (!bindProductId.value || !c.result_url) return
  try {
    const detailList = (c.screen_urls && c.screen_urls.length) ? c.screen_urls : [c.result_url]
    const coverUrl = (c.screen_urls && c.screen_urls[0]) || c.result_url
    await api.post(`/api/v1/merchant/group-buy/products/${bindProductId.value}/bind-detail-images`, {
      cover_image_url: coverUrl,
      detail_images: detailList,
    })
    pushToast(`已将封面图与 ${detailList.length} 张详情图绑定到团购商品！去「店铺设计」即可实时预览`, 'success')
  } catch (e: any) {
    pushToast(e.message || '绑定失败', 'error')
  }
}

async function loadAll() {
  try {
    const [tpls, crs, asRes, prodRes] = await Promise.all([
      api.get(`/api/v1/merchant/creative/${appCode.value}/templates`),
      api.get(`/api/v1/merchant/creative/${appCode.value}/creations`),
      api.get('/api/v1/merchant/assets', { page_size: 100 }),
      api.get('/api/v1/merchant/group-buy/products').catch(() => []),
    ])
    templates.value = Array.isArray(tpls) ? tpls : tpls?.items || []
    creations.value = Array.isArray(crs) ? crs : crs?.items || []
    assets.value = Array.isArray(asRes) ? asRes : asRes?.items || []
    gbProducts.value = Array.isArray(prodRes) ? prodRes : prodRes?.items || []
    if (!bindProductId.value && gbProducts.value[0]) bindProductId.value = gbProducts.value[0].id
  } catch (e: any) { pushToast(e.message || '加载模板创作台失败', 'error') }
}

watch(appCode, () => {
  selectedTpl.value = null
  tab.value = 'templates'
  loadAll()
})

onMounted(loadAll)
</script>
