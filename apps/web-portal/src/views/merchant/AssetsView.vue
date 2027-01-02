<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>统一素材中心（跨应用共享原文件）</h2>
        <div class="page-subtitle">同一商家下所有已授权应用共用素材空间；上传前校验配额并记录预占，删除前核查引用关系</div>
      </div>
      <div class="row">
        <label class="btn btn-primary" style="cursor: pointer">
          上传素材文件
          <input type="file" style="display: none" @change="onFileSelect" />
        </label>
        <button class="btn" @click="loadAll">刷新</button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <select v-model="fileType" class="select" style="width: 150px" @change="loadAssets">
          <option value="">全部类型</option>
          <option value="video">视频</option>
          <option value="image">图片</option>
          <option value="audio">音频</option>
          <option value="doc">文档</option>
        </select>
        <input v-model="keyword" class="input" style="width: 240px" placeholder="搜索素材文件名" @keyup.enter="loadAssets" />
        <button class="btn" @click="loadAssets">筛选</button>
        <div class="spacer"></div>
        <button class="btn btn-sm" @click="showLogs = !showLogs">{{ showLogs ? '隐藏空间变动记录' : '查看空间与预占记录' }}</button>
      </div>

      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>ID</th>
              <th>素材名称</th>
              <th>类型</th>
              <th>大小</th>
              <th>来源</th>
              <th>上传时间</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in assets" :key="a.id">
              <td class="mono">#{{ a.id }}</td>
              <td>
                <strong>{{ a.name }}</strong>
              </td>
              <td><span class="badge badge-blue">{{ a.asset_type || a.file_type }}</span></td>
              <td class="mono">{{ ((a.size_bytes || 0) / 1024).toFixed(1) }} KB</td>
              <td><span class="badge badge-gray">{{ a.source || 'upload' }}</span></td>
              <td class="mono">{{ String(a.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td>
                <div class="asset-actions">
                  <button class="btn btn-soft" :disabled="!a.url" @click="openPreview(a)">👁 预览</button>
                  <button
                    v-if="(a.asset_type || a.file_type || a.media_type) === 'video'"
                    class="btn btn-sm btn-primary"
                    @click="openAssetPublish(a)"
                  >
                    🚀 一键发布
                  </button>
                  <button class="btn btn-sm" @click="checkRefs(a)">查引用</button>
                  <button class="btn btn-sm btn-soft" @click="removeAsset(a)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="!assets.length">
              <td colspan="7" class="empty-state">暂无素材，请点击右上角上传门店图片、实拍视频或音频</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showLogs" class="card">
      <div class="card-title">空间占用、上传预占与变动记录</div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>时间</th><th>动作</th><th>字节变化</th><th>备注</th></tr></thead>
          <tbody>
            <tr v-for="l in storageLogs" :key="l.id">
              <td class="mono">{{ String(l.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td><span class="badge badge-gray">{{ l.action }}</span></td>
              <td class="mono">{{ l.delta_bytes }}</td>
              <td>{{ l.remark || '-' }}</td>
            </tr>
            <tr v-if="!storageLogs.length"><td colspan="4" class="empty-state">暂无空间变动记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <dialog ref="previewDialog" class="modal-box asset-preview" aria-labelledby="asset-preview-title" @close="previewTarget = null" @click="closeOnBackdrop">
      <template v-if="previewTarget">
        <div class="modal-header"><h3 id="asset-preview-title">{{ previewTarget.name }}</h3></div>
        <div class="preview-content">
          <video v-if="previewType === 'video'" :src="previewTarget.url" controls autoplay playsinline></video>
          <img v-else-if="previewType === 'image'" :src="previewTarget.url" :alt="previewTarget.name" />
          <audio v-else-if="previewType === 'audio'" :src="previewTarget.url" controls></audio>
          <p v-else class="field-hint">此文件暂不支持站内预览，请在新窗口打开或下载查看。</p>
        </div>
        <div class="modal-footer preview-actions">
          <a :href="previewTarget.url" target="_blank" rel="noopener noreferrer" class="btn btn-primary">新窗口打开 / 下载文件</a>
          <button class="btn" autofocus @click="closePreview">关闭</button>
        </div>
      </template>
    </dialog>

    <QuickPublishModal
      :visible="showQuickPub"
      :asset-id="pubTarget?.id || null"
      :default-title="pubTarget?.name || ''"
      @close="showQuickPub = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'

const assets = ref<any[]>([])
const storageLogs = ref<any[]>([])
const fileType = ref('')
const keyword = ref('')
const showLogs = ref(false)
const showQuickPub = ref(false)
const pubTarget = ref<any>(null)
const previewDialog = ref<HTMLDialogElement | null>(null)
const previewTarget = ref<any>(null)
const previewType = computed(() => previewTarget.value?.asset_type || previewTarget.value?.file_type || previewTarget.value?.media_type)

async function openPreview(asset: any) {
  previewTarget.value = asset
  await nextTick()
  previewDialog.value?.showModal()
}

function closePreview() {
  previewDialog.value?.close()
  previewTarget.value = null
}

function closeOnBackdrop(event: MouseEvent) {
  if (event.target !== previewDialog.value) return
  const rect = previewDialog.value!.getBoundingClientRect()
  if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) closePreview()
}

function openAssetPublish(a: any) {
  pubTarget.value = a
  showQuickPub.value = true
}

async function loadAssets() {
  const res = await api.get('/api/v1/merchant/assets', { file_type: fileType.value, keyword: keyword.value.trim() })
  assets.value = Array.isArray(res) ? res : res?.items || []
}

async function loadLogs() {
  const res = await api.get('/api/v1/merchant/assets/storage-logs')
  storageLogs.value = Array.isArray(res) ? res : res?.items || []
}

async function loadAll() {
  await Promise.all([loadAssets(), loadLogs(), refreshMerchantSummary()])
}

async function onFileSelect(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  const fd = new FormData()
  fd.append('file', file)
  try {
    await api.post('/api/v1/merchant/assets/upload', fd, { isFormData: true })
    pushToast(`素材「${file.name}」上传成功`, 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '上传失败', 'error')
  } finally {
    input.value = ''
  }
}

async function checkRefs(a: any) {
  try {
    const res = await api.get(`/api/v1/merchant/assets/${a.id}/references`)
    const total = res.total_references ?? (res.references || []).length
    pushToast(total ? `素材 #${a.id} 当前被 ${total} 处任务或发布素材引用，删除前请先核对` : `素材 #${a.id} 暂无外部引用，可安全删除`, total ? 'warn' : 'info')
  } catch (e: any) {
    pushToast(e.message || '查询引用失败', 'error')
  }
}

async function removeAsset(a: any) {
  if (!confirm(`确定删除原文件「${a.name}」吗？删除后将释放空间。`)) return
  try {
    await api.delete(`/api/v1/merchant/assets/${a.id}`)
    pushToast('素材已删除并释放空间', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '删除失败', 'error')
  }
}

onMounted(loadAll)
</script>

<style scoped>
.asset-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 240px; max-width: 480px; }
.asset-actions .btn, .preview-actions .btn { padding: 8px 14px; font-size: 13px; font-weight: 600; }
.asset-preview { width: min(880px, calc(100vw - 32px)); max-width: 880px; margin: auto; color: var(--text-primary); }
.asset-preview::backdrop { background: rgba(15, 23, 42, 0.6); }
.asset-preview h3 { overflow-wrap: anywhere; }
.preview-content { display: flex; align-items: center; justify-content: center; min-height: 120px; }
.preview-content video, .preview-content img { display: block; max-width: 100%; max-height: 62vh; border-radius: 8px; object-fit: contain; }
.preview-content video { width: 100%; background: #000; }
.preview-content audio { width: 100%; }
.preview-actions { flex-wrap: wrap; }
</style>
