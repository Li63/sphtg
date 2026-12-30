<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>总后台 · 创作模板库维护</h2>
        <div class="page-subtitle">统一维护 AI 探店视频、AI 短剧带货、AI 电商详情页三类官方灵感模板</div>
      </div>
      <div class="row">
        <select v-model="filterApp" class="select" style="width: 180px" @change="loadAll">
          <option value="">全部三类模板</option>
          <option value="shop_review">AI 探店视频</option>
          <option value="short_drama">AI 短剧带货</option>
          <option value="ecom_detail">AI 电商详情页</option>
        </select>
        <button class="btn btn-primary btn-sm" @click="showModal = true">新增模板</button>
      </div>
    </div>

    <div class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>归属应用</th><th>分类</th><th>模板名称</th><th>风格</th><th>示例脚本 / 说明</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="t in templates" :key="t.id">
              <td><span class="badge badge-blue">{{ t.app_code }}</span></td>
              <td>{{ t.category }}</td>
              <td><strong>{{ t.title }}</strong></td>
              <td>{{ t.style }}</td>
              <td class="field-hint">{{ t.sample_script }}</td>
              <td><button class="btn btn-sm btn-soft" @click="removeTpl(t.id)">删除</button></td>
            </tr>
            <tr v-if="!templates.length"><td colspan="6" class="empty-state">暂无模板</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showModal" class="modal-mask" @click.self="showModal = false">
      <div class="modal-box">
        <div class="modal-header"><h3>新增创作模板</h3><button class="btn btn-sm" @click="showModal = false">关闭</button></div>
        <div class="form-grid">
          <div class="form-field">
            <label>所属应用</label>
            <select v-model="form.app_code" class="select">
              <option value="shop_review">AI 探店视频</option>
              <option value="short_drama">AI 短剧带货</option>
              <option value="ecom_detail">AI 电商详情页</option>
            </select>
          </div>
          <div class="form-field"><label>行业 / 品类</label><input v-model="form.category" class="input" placeholder="餐饮 / 门窗 / 美妆" /></div>
          <div class="form-field"><label>模板标题</label><input v-model="form.title" class="input" /></div>
          <div class="form-field"><label>内容风格</label><input v-model="form.style" class="input" placeholder="第一视角 / 情景对话" /></div>
          <div class="form-field full"><label>示例台词 / 剧情 / 卖点结构</label><textarea v-model="form.sample_script" class="textarea" rows="3"></textarea></div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showModal = false">取消</button>
          <button class="btn btn-primary" @click="saveTpl">保存模板</button>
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
const form = reactive({ app_code: 'shop_review', category: '餐饮美食', title: '', style: '节奏明快', sample_script: '', duration_sec: 15, page_count: 6 })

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
  await loadAll()
}

async function removeTpl(id: number) {
  await api.delete(`/api/v1/admin/templates/${id}`)
  pushToast('模板已删除', 'success')
  await loadAll()
}

onMounted(loadAll)
</script>
