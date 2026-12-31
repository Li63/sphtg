<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>总后台 · 内置提示词与创作模板库维护</h2>
        <div class="page-subtitle">集中维护视频生成（保密内置提示词 + 变量槽位）、AI 探店、AI 短剧、AI 电商详情页模板；内置提示词仅在服务端渲染，绝不暴露给商家端</div>
      </div>
      <div class="row">
        <select v-model="filterApp" class="select" style="width: 190px" @change="loadAll">
          <option value="">全部四类模板</option>
          <option value="video_gen">视频生成（内置提示词库）</option>
          <option value="shop_review">AI 探店视频</option>
          <option value="short_drama">AI 短剧带货</option>
          <option value="ecom_detail">AI 电商详情页</option>
        </select>
        <button class="btn btn-sm" @click="showImport = true">批量导入 JSON</button>
        <button class="btn btn-primary btn-sm" @click="showModal = true">新增模板</button>
      </div>
    </div>

    <div class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>归属应用</th><th>分类</th><th>模板名称 / 风格</th><th>内置保密提示词（仅总后台可见）</th><th>比例 / 时长</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="t in templates" :key="t.id">
              <td><span class="badge badge-blue">{{ t.app_code }}</span></td>
              <td>{{ t.category }}</td>
              <td><strong>{{ t.title }}</strong><div class="field-hint">{{ t.style }}</div></td>
              <td class="field-hint mono" style="max-width: 340px">{{ t.system_prompt || t.sample_script }}</td>
              <td class="mono">{{ t.aspect_ratio || '9:16' }} · {{ t.duration_sec || 15 }}s</td>
              <td><button class="btn btn-sm btn-soft" @click="removeTpl(t.id)">删除</button></td>
            </tr>
            <tr v-if="!templates.length"><td colspan="6" class="empty-state">暂无模板</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showModal" class="modal-mask" @click.self="showModal = false">
      <div class="modal-box">
        <div class="modal-header"><h3>新增创作模板（支持保密内置提示词）</h3><button class="btn btn-sm" @click="showModal = false">关闭</button></div>
        <div class="form-grid">
          <div class="form-field">
            <label>所属应用</label>
            <select v-model="form.app_code" class="select">
              <option value="video_gen">视频生成（内置提示词库）</option>
              <option value="shop_review">AI 探店视频</option>
              <option value="short_drama">AI 短剧带货</option>
              <option value="ecom_detail">AI 电商详情页</option>
            </select>
          </div>
          <div class="form-field"><label>行业 / 品类</label><input v-model="form.category" class="input" placeholder="餐饮团购 / 美业 / 门窗" /></div>
          <div class="form-field"><label>模板标题</label><input v-model="form.title" class="input" /></div>
          <div class="form-field"><label>内容风格</label><input v-model="form.style" class="input" placeholder="快节奏种草 / 第一视角" /></div>
          <div class="form-field"><label>画面比例</label><select v-model="form.aspect_ratio" class="select"><option value="9:16">9:16</option><option value="16:9">16:9</option><option value="1:1">1:1</option></select></div>
          <div class="form-field"><label>推荐时长（秒）</label><input v-model.number="form.duration_sec" type="number" min="5" max="30" class="input mono" /></div>
          <div class="form-field full">
            <label>内置保密提示词（支持变量如 {store_name} {product_title} {price} {selling_points}）</label>
            <textarea v-model="form.system_prompt" class="textarea mono" rows="3" placeholder="电影级特写镜头展示{store_name}的{product_title}，突出团购价{price}与核心卖点{selling_points}..."></textarea>
          </div>
          <div class="form-field full"><label>商家可见的示例简介</label><textarea v-model="form.sample_script" class="textarea" rows="2"></textarea></div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showModal = false">取消</button>
          <button class="btn btn-primary" @click="saveTpl">保存模板</button>
        </div>
      </div>
    </div>

    <div v-if="showImport" class="modal-mask" @click.self="showImport = false">
      <div class="modal-box">
        <div class="modal-header"><h3>批量导入模板（JSON 数组）</h3><button class="btn btn-sm" @click="showImport = false">关闭</button></div>
        <div class="form-field">
          <label>粘贴模板 JSON 数组（含 app_code, category, title, style, system_prompt, sample_script, variables_schema）</label>
          <textarea v-model="batchJson" class="textarea mono" rows="8"></textarea>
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
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const filterApp = ref('')
const templates = ref<any[]>([])
const showModal = ref(false)
const showImport = ref(false)
const form = reactive({
  app_code: 'video_gen',
  category: '餐饮团购',
  title: '',
  style: '节奏明快高转化',
  aspect_ratio: '9:16',
  duration_sec: 15,
  page_count: 6,
  system_prompt: '',
  sample_script: '',
  variables_schema: [
    { key: 'store_name', label: '门店名称', placeholder: '如：拾光咖啡', required: true },
    { key: 'product_title', label: '团购套餐名', placeholder: '如：双人手冲下午茶', required: true },
    { key: 'price', label: '团购特惠价', placeholder: '如：68元', required: true },
    { key: 'selling_points', label: '核心卖点', placeholder: '如：现磨精品豆+手工甜点', required: false },
  ],
})

const batchJson = ref(JSON.stringify([
  {
    app_code: 'video_gen',
    category: '餐饮团购',
    title: '爆款到店实拍 · 限时双人餐',
    style: '第一视角快剪',
    aspect_ratio: '9:16',
    duration_sec: 15,
    system_prompt: '竖屏4K实拍风格，前3秒特写{store_name}的{product_title}冒热气镜头，字幕弹出团购价{price}，强调{selling_points}，结尾引导点击左下角视频号团购下单。',
    sample_script: '适合餐饮/咖啡/茶饮门店快速制作 15 秒团购转化短片',
    variables_schema: [
      { key: 'store_name', label: '门店名称', required: true },
      { key: 'product_title', label: '套餐名称', required: true },
      { key: 'price', label: '团购价', required: true },
      { key: 'selling_points', label: '卖点描述', required: false },
    ],
  },
], null, 2))

async function loadAll() {
  const res = await api.get('/api/v1/admin/templates', { app_code: filterApp.value })
  templates.value = Array.isArray(res) ? res : res?.items || []
}

async function saveTpl() {
  if (!form.title.trim()) return
  await api.post('/api/v1/admin/templates', form)
  pushToast('模板已保存', 'success')
  showModal.value = false
  form.title = ''
  form.system_prompt = ''
  await loadAll()
}

async function runBatchImport() {
  try {
    const items = JSON.parse(batchJson.value)
    if (!Array.isArray(items) || !items.length) return pushToast('请输入非空 JSON 数组', 'warn')
    const res = await api.post('/api/v1/admin/templates/batch-import', { items })
    pushToast(`已成功批量导入 ${res.imported_count ?? items.length} 套模板`, 'success')
    showImport.value = false
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '批量导入失败，请检查 JSON 格式', 'error')
  }
}

async function removeTpl(id: number) {
  await api.delete(`/api/v1/admin/templates/${id}`)
  pushToast('模板已删除', 'success')
  await loadAll()
}

onMounted(loadAll)
</script>
