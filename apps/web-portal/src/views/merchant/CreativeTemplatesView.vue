<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>{{ appTitle }}（模板同款 + 自由创作）</h2>
        <div class="page-subtitle">{{ appSubtitle }}</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新模板与作品</button>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'templates' }" @click="tab = 'templates'">灵感模板（{{ templates.length }} 套）</button>
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">{{ selectedTpl ? `做同款 · ${selectedTpl.title}` : '自由创作' }}</button>
      <button class="tab-btn" :class="{ active: tab === 'mine' }" @click="tab = 'mine'">我的创作（{{ creations.length }}）</button>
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
        <span>{{ selectedTpl ? `套用模板：${selectedTpl.title}` : '自由创作模式' }}</span>
        <button v-if="selectedTpl" class="btn btn-sm" @click="selectedTpl = null">切回自由创作</button>
      </div>
      <div class="form-grid">
        <div class="form-field"><label>作品标题</label><input v-model="form.title" class="input" placeholder="写明门店、新品或商品款号" /></div>
        <div class="form-field" v-if="appCode !== 'ecom_detail'">
          <label>成片时长（最长 30 秒）</label>
          <input v-model.number="form.duration_sec" type="number" min="5" max="30" class="input mono" />
        </div>
        <div class="form-field" v-else>
          <label>详情图规格与张数</label>
          <select v-model="form.spec_key" class="select">
            <option value="single_poster">单张主卖点海报</option>
            <option value="set_6_pages">整套 6 屏商品详情图</option>
          </select>
        </div>
        <div class="form-field full">
          <label>{{ appCode === 'shop_review' ? '探店台词与门店实拍亮点' : appCode === 'short_drama' ? '商品卖点与剧情对话' : '商品材质、尺寸参数与卖点说明' }}</label>
          <textarea v-model="form.prompt" class="textarea" rows="4"></textarea>
        </div>
        <div class="form-field full">
          <label>选用门店 / 商品实拍参考图（来自素材中心）</label>
          <div class="row">
            <label v-for="img in imageAssets" :key="img.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
              <input type="checkbox" :value="img.id" v-model="form.ref_asset_ids" /> #{{ img.id }} {{ img.name }}
            </label>
          </div>
        </div>
      </div>
      <div class="row">
        <div class="spacer"></div>
        <button class="btn btn-primary" :disabled="submitting" @click="submitCreation">
          {{ submitting ? '生成中...' : (appCode === 'ecom_detail' ? '生成详情图' : '提交视频制作') }}
        </button>
      </div>
    </div>

    <div v-if="tab === 'mine'" class="card stack">
      <div class="card-title">
        <span>我的创作作品（交付前请逐项核对店名、价格、尺寸与字幕）</span>
        <div v-if="appCode === 'ecom_detail' && gbProducts.length" class="row">
          <span class="field-hint">一键回写目标团购商品：</span>
          <select v-model.number="bindProductId" class="select" style="width: 200px">
            <option v-for="p in gbProducts" :key="p.id" :value="p.id">{{ p.title }} (¥{{ (p.price_fen / 100).toFixed(2) }})</option>
          </select>
        </div>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>任务号</th><th>作品标题</th><th>模式</th><th>状态</th><th>扣点</th><th>产物预览与绑定</th></tr></thead>
          <tbody>
            <tr v-for="c in creations" :key="c.id">
              <td class="mono">{{ c.task_id }}</td>
              <td><strong>{{ c.title }}</strong></td>
              <td><span class="badge badge-blue">{{ c.mode === 'template' ? '做同款' : '自由创作' }}</span></td>
              <td><span class="badge badge-green">{{ c.status }}</span></td>
              <td class="mono">{{ c.charged_points }}</td>
              <td>
                <div class="row">
                  <a v-if="c.result_url" :href="c.result_url" target="_blank">放大查看 / 播放</a>
                  <button
                    v-if="appCode === 'ecom_detail' && c.result_url && bindProductId"
                    class="btn btn-sm btn-soft"
                    @click="bindDetailToProduct(c)"
                  >
                    设为团购商品详情图
                  </button>
                </div>
              </td>
            </tr>
            <tr v-if="!creations.length"><td colspan="6" class="empty-state">暂无作品，请从灵感模板做同款或自由创作</td></tr>
          </tbody>
        </table>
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
  appCode.value === 'shop_review' ? 'AI 探店视频' : appCode.value === 'short_drama' ? 'AI 短剧带货视频' : 'AI 电商详情页',
)
const appSubtitle = computed(() =>
  appCode.value === 'shop_review'
    ? '16 套行业探店灵感模板 + 门店实拍图替换，最长 30 秒探店短片'
    : appCode.value === 'short_drama'
      ? '16 套高转化商品剧情短剧模板 + 商品参考图一致性校验，最长 30 秒'
      : '16 套电商商品详情图模板 + 规格尺寸卖点替换，支持单图或整套详情图输出',
)

const tab = ref<'templates' | 'create' | 'mine'>('templates')
const templates = ref<any[]>([])
const creations = ref<any[]>([])
const assets = ref<any[]>([])
const gbProducts = ref<any[]>([])
const bindProductId = ref<number>(0)
const tplSearch = ref('')
const tplCategory = ref('')
const selectedTpl = ref<any>(null)
const submitting = ref(false)

const form = reactive<any>({
  title: '',
  duration_sec: 15,
  spec_key: 'set_6_pages',
  prompt: '',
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

function useTemplate(t: any) {
  selectedTpl.value = t
  form.title = `${t.title} · 本店定制版`
  form.prompt = t.sample_script || ''
  form.duration_sec = Math.min(30, t.duration_sec || 15)
  tab.value = 'create'
}

async function submitCreation() {
  if (!form.title.trim() || !form.prompt.trim() || submitting.value) return pushToast('请填写标题与创作说明', 'warn')
  submitting.value = true
  try {
    const res = await api.post(`/api/v1/merchant/creative/${appCode.value}/creations`, {
      mode: selectedTpl.value ? 'template' : 'free',
      template_id: selectedTpl.value?.id || null,
      ...form,
    }, { idempotencyKey: makeIdempotencyKey(`cr_${appCode.value}`) })
    pushToast(`制作任务已提交并完成：${res.task_id}`, 'success')
    tab.value = 'mine'
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) { pushToast(e.message || '提交制作失败', 'error') } finally { submitting.value = false }
}

async function bindDetailToProduct(c: any) {
  if (!bindProductId.value || !c.result_url) return
  try {
    await api.post(`/api/v1/merchant/group-buy/products/${bindProductId.value}/bind-detail-images`, {
      cover_image_url: c.result_url,
      detail_images: [c.result_url],
    })
    pushToast('已绑定为团购商品封面与详情图！前往「店铺设计」即可在小程序商品详情页实时预览', 'success')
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
