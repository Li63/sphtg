<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>总后台 · 行业提示词与创作模板工坊</h2>
        <div class="page-subtitle">集中维护「图片生成（产品图 / 宣传图 / 电商详情页）」与「视频生成（AI 探店 / AI 短剧带货 / 综合团购）」全部保密提示词模板；支持在线编辑、变量渲染测试及全兼容 JSON 导入导出</div>
      </div>
      <div class="row">
        <select v-model="filterApp" class="select" style="width: 210px" @change="loadAll">
          <option value="">全部六类模板</option>
          <option value="product_image">图片 · 产品图</option>
          <option value="promo_image">图片 · 宣传图</option>
          <option value="ecom_detail">图片 · AI 电商详情页</option>
          <option value="shop_review">视频 · AI 探店视频</option>
          <option value="short_drama">视频 · AI 短剧带货</option>
          <option value="video_gen">视频 · 综合团购短片</option>
        </select>
        <button class="btn btn-sm" @click="exportTemplates">导出 JSON 备份</button>
        <button class="btn btn-sm" @click="showImport = true">批量导入 JSON</button>
        <button class="btn btn-primary btn-sm" @click="openCreate">新增模板</button>
      </div>
    </div>

    <div class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr><th>归属分类</th><th>行业</th><th>模板名称 / 风格</th><th>内置保密提示词（仅总后台可见）</th><th>模型 / 规格</th><th>状态</th><th>操作</th></tr>
          </thead>
          <tbody>
            <tr v-for="t in templates" :key="t.id">
              <td><span class="badge badge-blue">{{ appLabel(t.app_code) }}</span></td>
              <td>{{ t.category }}</td>
              <td><strong>{{ t.title }}</strong><div class="field-hint">{{ t.style }}</div></td>
              <td class="field-hint mono" style="max-width: 300px">{{ t.system_prompt || t.sample_script }}</td>
              <td class="mono">{{ t.model_code || 'wan2.6-t2v' }}<div class="field-hint">{{ t.aspect_ratio || '9:16' }} · {{ isImageApp(t.app_code) ? `${t.page_count || 1}张` : `${t.duration_sec || 15}s` }}</div></td>
              <td><span class="badge" :class="t.enabled !== false ? 'badge-green' : 'badge-gray'">{{ t.enabled !== false ? '启用' : '停用' }}</span></td>
              <td>
                <div class="row" style="gap: 6px">
                  <button class="btn btn-sm" @click="openEdit(t)">编辑</button>
                  <button class="btn btn-sm" @click="openPreview(t)">测试渲染</button>
                  <button class="btn btn-sm" @click="toggleEnabled(t)">{{ t.enabled !== false ? '停用' : '启用' }}</button>
                  <button class="btn btn-sm btn-soft" @click="removeTpl(t.id)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="!templates.length"><td colspan="7" class="empty-state">暂无模板</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 新增 / 编辑模板弹窗 -->
    <div v-if="showModal" class="modal-mask" @click.self="showModal = false">
      <div class="modal-box" style="max-width: 720px">
        <div class="modal-header">
          <h3>{{ editingId ? `编辑模板 #${editingId}` : '新增行业保密提示词模板' }}</h3>
          <button class="btn btn-sm" @click="showModal = false">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>所属分类</label>
            <select v-model="form.app_code" class="select" :disabled="Boolean(editingId)" @change="onCreateAppChange">
              <option value="product_image">图片 · 产品图 (product_image)</option>
              <option value="promo_image">图片 · 宣传图 (promo_image)</option>
              <option value="ecom_detail">图片 · AI 电商详情页 (ecom_detail)</option>
              <option value="shop_review">视频 · AI 探店视频 (shop_review)</option>
              <option value="short_drama">视频 · AI 短剧带货 (short_drama)</option>
              <option value="video_gen">视频 · 综合团购短片 (video_gen)</option>
            </select>
          </div>
          <div class="form-field"><label>行业 / 品类</label><input v-model="form.category" class="input" placeholder="餐饮美食 / 咖啡茶饮 / 门窗家居 / 丽人美业" /></div>
          <div class="form-field"><label>模板标题</label><input v-model="form.title" class="input" /></div>
          <div class="form-field"><label>内容风格</label><input v-model="form.style" class="input" placeholder="第一视角实拍 / 强冲突反转 / 棚拍质感" /></div>
          <div class="form-field"><label>画面比例</label><select v-model="form.aspect_ratio" class="select"><option value="9:16">9:16 竖屏</option><option value="16:9">16:9 横屏</option><option value="1:1">1:1 方形</option></select></div>
          <div class="form-field">
            <label>{{ isImageApp(form.app_code) ? '输出张数 / 模型' : '推荐时长（秒） / 模型' }}</label>
            <div class="row">
              <input v-if="isImageApp(form.app_code)" v-model.number="form.page_count" type="number" min="1" max="6" class="input mono" style="width: 80px" />
              <input v-else v-model.number="form.duration_sec" type="number" min="1" max="30" class="input mono" style="width: 80px" />
              <input v-model="form.model_code" class="input mono" style="flex: 1" placeholder="wan2.6-t2v / wanx2.1-t2i-turbo" />
            </div>
          </div>
          <div class="form-field full">
            <label>内置保密提示词（支持变量如 {store_name} {product_title} {product_name} {price} {selling_points} {pain_point}，绝不暴露给商家）</label>
            <textarea v-model="form.system_prompt" class="textarea mono" rows="4"></textarea>
          </div>
          <div class="form-field full"><label>商家可见的模板简介</label><textarea v-model="form.sample_script" class="textarea" rows="2"></textarea></div>
          <div class="form-field full"><label>标签（逗号分隔）</label><input v-model="tagsText" class="input" placeholder="探店, 高转化, 餐饮" /></div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showModal = false">取消</button>
          <button class="btn btn-primary" @click="saveTpl">{{ editingId ? '保存修改' : '创建模板' }}</button>
        </div>
      </div>
    </div>

    <!-- 提示词变量渲染测试弹窗 -->
    <div v-if="previewTpl" class="modal-mask" @click.self="previewTpl = null">
      <div class="modal-box">
        <div class="modal-header">
          <h3>提示词渲染测试 · {{ previewTpl.title }}</h3>
          <button class="btn btn-sm" @click="previewTpl = null">关闭</button>
        </div>
        <div class="form-grid">
          <div v-for="v in previewVarsList" :key="v.key" class="form-field">
            <label>{{ v.label || v.key }}（<code>{{"{" + v.key + "}"}}</code>）</label>
            <input v-model="previewVars[v.key]" class="input" />
          </div>
        </div>
        <div class="row" style="margin: 10px 0">
          <button class="btn btn-primary btn-sm" @click="runPreviewPrompt">生成实际提示词预览</button>
        </div>
        <div v-if="renderedPrompt" class="alert alert-info mono" style="white-space: pre-wrap">{{ renderedPrompt }}</div>
      </div>
    </div>

    <!-- 批量导入弹窗 -->
    <div v-if="showImport" class="modal-mask" @click.self="showImport = false">
      <div class="modal-box">
        <div class="modal-header"><h3>批量导入模板（兼容纯数组 [...] 或导出备份对象 {items: [...]}）</h3><button class="btn btn-sm" @click="showImport = false">关闭</button></div>
        <div class="form-field">
          <label>粘贴模板 JSON（单批最多 1000 条）</label>
          <textarea v-model="batchJson" class="textarea mono" rows="10"></textarea>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showImport = false">取消</button>
          <button class="btn btn-primary" @click="runBatchImport">确认批量导入</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const APP_LABELS: Record<string, string> = {
  product_image: '图片 · 产品图',
  promo_image: '图片 · 宣传图',
  ecom_detail: '图片 · 电商详情页',
  shop_review: '视频 · AI 探店',
  short_drama: '视频 · AI 短剧带货',
  video_gen: '视频 · 综合团购',
}
const appLabel = (code: string) => APP_LABELS[code] || code
const isImageApp = (code: string) => ['product_image', 'promo_image', 'ecom_detail'].includes(code)

const filterApp = ref('')
const templates = ref<any[]>([])
const showModal = ref(false)
const showImport = ref(false)
const editingId = ref<number | null>(null)
const tagsText = ref('')

const defaultVars = (appCode: string) => {
  if (appCode === 'product_image') {
    return [
      { key: 'product_name', label: '商品名称', placeholder: '如：冰博克脏脏拿铁', required: true },
      { key: 'selling_points', label: '核心卖点', placeholder: '如：油脂丰厚、现磨浅烘豆', required: false },
      { key: 'scene_style', label: '场景氛围', placeholder: '如：午后暖木桌自然光', required: false },
    ]
  }
  if (appCode === 'promo_image') {
    return [
      { key: 'headline', label: '宣传大标题', placeholder: '如：周末双人特惠 5 折起', required: true },
      { key: 'product_name', label: '主推商品', placeholder: '如：双人手冲下午茶套餐', required: true },
      { key: 'offer_text', label: '价格或活动权益', placeholder: '如：团购价 68 元', required: false },
      { key: 'store_name', label: '门店名称', placeholder: '如：拾光咖啡南街店', required: false },
    ]
  }
  if (appCode === 'short_drama') {
    return [
      { key: 'product_title', label: '主推商品', placeholder: '如：双层中空断桥铝静音窗', required: true },
      { key: 'pain_point', label: '开场痛点/冲突', placeholder: '如：临街半夜吵得睡不着', required: true },
      { key: 'selling_points', label: '反转核心卖点', placeholder: '如：免费上门量尺、三道密封', required: false },
      { key: 'price', label: '团购价/福利', placeholder: '如：9.9元预约量尺抵500', required: false },
    ]
  }
  return [
    { key: 'store_name', label: '门店名称', placeholder: '如：拾光咖啡', required: true },
    { key: 'product_title', label: '团购套餐名', placeholder: '如：双人手冲下午茶', required: true },
    { key: 'price', label: '团购特惠价', placeholder: '如：68元', required: false },
    { key: 'selling_points', label: '核心卖点', placeholder: '如：现磨精品豆+手工甜点', required: false },
  ]
}

const form = reactive<any>({
  app_code: 'shop_review',
  category: '餐饮美食',
  title: '',
  style: '第一视角实拍',
  aspect_ratio: '9:16',
  duration_sec: 15,
  page_count: 1,
  model_code: 'wan2.6-t2v',
  enabled: true,
  system_prompt: '',
  sample_script: '',
  variables_schema: defaultVars('shop_review'),
})

const previewTpl = ref<any>(null)
const previewVars = reactive<Record<string, string>>({})
const renderedPrompt = ref('')
const previewVarsList = computed(() =>
  previewTpl.value?.variables_schema?.length ? previewTpl.value.variables_schema : defaultVars(previewTpl.value?.app_code || 'shop_review'),
)

const batchJson = ref(JSON.stringify([
  {
    app_code: 'shop_review',
    category: '餐饮美食',
    title: '第一人称进店实拍 · 招牌双人餐',
    style: '第一视角种草',
    aspect_ratio: '9:16',
    duration_sec: 15,
    system_prompt: '第一人称手持镜头走进{store_name}，前3秒特写{product_title}冒热气上桌，清晰展示团购价{price}与核心卖点{selling_points}，自然收尾引导点击左下角团购。',
    sample_script: '适合本地餐饮门店快速出片，零基础也能拍出探店大片质感',
    variables_schema: defaultVars('shop_review'),
  },
], null, 2))

function onCreateAppChange() {
  if (editingId.value) return
  const app = form.app_code
  form.variables_schema = defaultVars(app)
  form.aspect_ratio = app === 'product_image' ? '1:1' : app === 'promo_image' ? '16:9' : '9:16'
  form.duration_sec = isImageApp(app) ? 0 : 15
  form.page_count = app === 'ecom_detail' ? 6 : 1
  form.model_code = isImageApp(app) ? 'wanx2.1-t2i-turbo' : 'wan2.6-t2v'
}

function openCreate() {
  editingId.value = null
  const app = filterApp.value || 'shop_review'
  Object.assign(form, {
    app_code: app,
    category: '餐饮美食',
    title: '',
    style: isImageApp(app) ? '商业棚拍质感' : '第一视角实拍',
    aspect_ratio: app === 'product_image' ? '1:1' : app === 'promo_image' ? '16:9' : '9:16',
    duration_sec: isImageApp(app) ? 0 : 15,
    page_count: app === 'ecom_detail' ? 6 : 1,
    model_code: isImageApp(app) ? 'wanx2.1-t2i-turbo' : 'wan2.6-t2v',
    enabled: true,
    system_prompt: '',
    sample_script: '',
    variables_schema: defaultVars(app),
  })
  tagsText.value = ''
  showModal.value = true
}

function openEdit(t: any) {
  editingId.value = t.id
  Object.assign(form, {
    app_code: t.app_code,
    category: t.category,
    title: t.title,
    style: t.style,
    aspect_ratio: t.aspect_ratio || '9:16',
    duration_sec: t.duration_sec ?? 15,
    page_count: t.page_count ?? 1,
    model_code: t.model_code || (isImageApp(t.app_code) ? 'wanx2.1-t2i-turbo' : 'wan2.6-t2v'),
    enabled: t.enabled !== false,
    system_prompt: t.system_prompt || '',
    sample_script: t.sample_script || '',
    variables_schema: t.variables_schema?.length ? t.variables_schema : defaultVars(t.app_code),
  })
  tagsText.value = (t.tags || []).join(', ')
  showModal.value = true
}

function openPreview(t: any) {
  previewTpl.value = t
  renderedPrompt.value = ''
  for (const k of Object.keys(previewVars)) delete previewVars[k]
  const list = t.variables_schema?.length ? t.variables_schema : defaultVars(t.app_code)
  for (const v of list) {
    previewVars[v.key] = v.key === 'store_name'
      ? '拾光咖啡'
      : v.key.includes('product')
        ? '双人手冲下午茶'
        : v.key === 'price' || v.key === 'offer_text'
          ? '68元'
          : v.key === 'pain_point'
            ? '周末约会不知道去哪又不踩坑'
            : v.key === 'headline'
              ? '周末特惠 5 折起'
              : '现磨精品豆、随时退'
  }
}

async function runPreviewPrompt() {
  if (!previewTpl.value) return
  try {
    const res = await api.post(`/api/v1/admin/templates/${previewTpl.value.id}/preview-prompt`, { variables: previewVars })
    renderedPrompt.value = res.rendered_prompt || ''
  } catch (e: any) {
    pushToast(e.message || '预览失败', 'error')
  }
}

async function loadAll() {
  const res = await api.get('/api/v1/admin/templates', { app_code: filterApp.value })
  templates.value = Array.isArray(res) ? res : res?.items || []
}

async function saveTpl() {
  if (!form.title.trim()) return pushToast('请填写模板标题', 'warn')
  const payload = {
    ...form,
    duration_sec: isImageApp(form.app_code) ? 0 : Math.max(1, Number(form.duration_sec || 15)),
    page_count: isImageApp(form.app_code) ? Math.max(1, Number(form.page_count || 1)) : 0,
    tags: tagsText.value.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean),
  }
  try {
    if (editingId.value) {
      await api.put(`/api/v1/admin/templates/${editingId.value}`, payload)
      pushToast('模板已更新', 'success')
    } else {
      await api.post('/api/v1/admin/templates', payload)
      pushToast('模板已创建', 'success')
    }
    showModal.value = false
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存失败', 'error')
  }
}

async function toggleEnabled(t: any) {
  try {
    await api.put(`/api/v1/admin/templates/${t.id}`, { enabled: t.enabled === false })
    pushToast('模板状态已切换', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '切换失败', 'error')
  }
}

async function removeTpl(id: number) {
  if (!confirm('确认删除该模板？历史已生成作品不受影响。')) return
  try {
    await api.delete(`/api/v1/admin/templates/${id}`)
    pushToast('模板已删除', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '删除失败', 'error')
  }
}

async function exportTemplates() {
  try {
    const res = await api.get('/api/v1/admin/templates/export', { app_code: filterApp.value })
    const blob = new Blob([JSON.stringify(res, null, 2)], { type: 'application/json;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `laike-templates-${filterApp.value || 'all'}.json`
    a.click()
    URL.revokeObjectURL(url)
    pushToast(`已导出 ${res.count ?? (res.items || []).length} 套模板备份`, 'success')
  } catch (e: any) {
    pushToast(e.message || '导出失败', 'error')
  }
}

async function runBatchImport() {
  let parsed: any
  try {
    parsed = JSON.parse(batchJson.value)
  } catch {
    return pushToast('JSON 格式有误，请检查括号与引号', 'error')
  }
  try {
    const res = await api.post('/api/v1/admin/templates/batch-import', parsed)
    pushToast(`批量导入成功：共导入 ${res.imported_count ?? res.count ?? 0} 套模板`, 'success')
    showImport.value = false
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '批量导入失败', 'error')
  }
}

onMounted(loadAll)
</script>
