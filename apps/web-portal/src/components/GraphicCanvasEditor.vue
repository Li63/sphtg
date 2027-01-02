<template>
  <section class="graphic-editor" aria-label="多页图文可视化画布">
    <fieldset class="editor-fields" :disabled="working || disabled">
      <div class="graphic-toolbar">
        <label>画幅<select v-model="draft.aspect_ratio" class="select"><option value="3:4">3:4 竖图 · 1080×1440</option><option value="1:1">1:1 方形 · 1080×1080</option></select></label>
        <label>商业配色<select :value="draft.theme" class="select" @change="applyTheme(($event.target as HTMLSelectElement).value as GraphicTheme)"><option v-for="(theme, key) in themes" :key="key" :value="key">{{ theme.name }}</option></select></label>
        <label>当前页版式<select v-model="current.layout" class="select"><option v-for="(name, key) in layouts" :key="key" :value="key">{{ name }}</option></select></label>
        <span class="field-hint" role="status">{{ dirty ? '有未保存修改' : '草稿已保存' }} · {{ draft.pages.length }}/12 页</span>
      </div>
      <div class="graphic-workspace">
        <nav class="graphic-pages" aria-label="图文页面">
          <button v-for="(page, index) in draft.pages" :key="page.id" class="page-thumb" :aria-current="activeIndex === index ? 'page' : undefined" @click="activeIndex = index">
            <img v-if="thumbnails[page.id]" :src="thumbnails[page.id]" :alt="`第 ${index + 1} 页预览`" />
            <span v-else class="thumb-placeholder">{{ previewErrors[page.id] ? '请调整文案' : '正在绘制…' }}</span>
            <span>{{ index + 1 }} · {{ page.title || '未命名页面' }}</span>
          </button>
          <button class="btn" :disabled="draft.pages.length >= 12" @click="addPage">+ 新增页</button>
          <div class="page-order"><button class="btn btn-sm" :disabled="activeIndex === 0" @click="movePage(-1)">上移</button><button class="btn btn-sm" :disabled="activeIndex === draft.pages.length - 1" @click="movePage(1)">下移</button></div>
          <button class="btn btn-sm" :disabled="draft.pages.length === 1" @click="deletePage">删除当前页</button>
        </nav>
        <div class="graphic-stage">
          <canvas ref="preview" class="graphic-canvas" :style="{ aspectRatio: draft.aspect_ratio === '3:4' ? '3 / 4' : '1' }" aria-label="当前页高清图文预览">当前页预览，请使用支持 Canvas 的浏览器。</canvas>
          <p class="field-hint">第 {{ activeIndex + 1 }} 页 · 文字与配图修改后自动更新预览</p>
        </div>
        <aside class="graphic-properties" aria-label="当前页属性">
          <label>主标题<input v-model="current.title" class="input" maxlength="120" /></label>
          <label>副标题<textarea v-model="current.subtitle" class="textarea" rows="2" maxlength="240"></textarea></label>
          <label>要点（每行一条，最多 8 条）<textarea v-model="bulletText" class="textarea" rows="5"></textarea></label>
          <label>底部行动引导<input v-model="current.footer" class="input" maxlength="160" /></label>
          <div class="property-pair"><label>标题字号<input v-model.number="current.title_size" type="number" min="28" max="120" class="input" /></label><label>要点字号<input v-model.number="current.body_size" type="number" min="20" max="60" class="input" /></label></div>
          <label>文字对齐<select v-model="current.text_align" class="select"><option value="left">居左</option><option value="center">居中</option><option value="right">居右</option></select></label>
          <div class="property-colors"><label>背景<input v-model="current.bg_color" type="color" /></label><label>强调色<input v-model="current.accent_color" type="color" /></label><label>文字<input v-model="current.text_color" type="color" /></label></div>
          <details><summary>文字位置微调</summary><div class="property-pair"><label>标题 X<input :value="current.title_pos?.x ?? 64" type="number" min="32" max="600" class="input" @input="setPosition('title_pos', 'x', $event)" /></label><label>标题 Y<input :value="current.title_pos?.y ?? 104" type="number" min="80" :max="draft.aspect_ratio === '3:4' ? 940 : 580" class="input" @input="setPosition('title_pos', 'y', $event)" /></label></div><button class="btn btn-sm" @click="current.title_pos = null; current.body_pos = null">重置位置</button></details>
          <div class="graphic-photo-actions"><strong>当前页配图</strong><button class="btn" @click="openLibrary">从素材中心选择</button><label class="local-image">本地上传图片<input type="file" accept="image/png,image/jpeg,image/webp" @change="uploadImage" /></label><button v-if="current.image_url" class="btn btn-sm" @click="current.image_url = ''; current.image_asset_id = null">移除配图</button></div>
        </aside>
      </div>
    </fieldset>
    <p v-if="error" class="alert alert-error" role="alert">{{ error }}</p>
    <p v-if="previewErrors[current.id]" class="alert alert-error" role="alert">第 {{ activeIndex + 1 }} 页：{{ previewErrors[current.id] }}</p>
    <div v-if="conflicted" class="graphic-actions"><span>其他窗口已修改草稿，请先加载最新版本。</span><button class="btn" :disabled="working" @click="reloadDraft">加载最新草稿</button></div>
    <p v-if="message" class="field-hint" role="status">{{ message }}</p>
    <div class="graphic-actions">
      <button class="btn" :disabled="working || disabled || conflicted" @click="saveDraft">保存图文草稿</button>
      <button class="btn btn-primary" :disabled="working || disabled || conflicted" @click="exportAll">{{ working ? '正在处理，请稍候…' : '导出全部高清 PNG 并存入素材库' }}</button>
      <span class="field-hint">保存与导出均不扣算力</span>
    </div>
    <div v-if="exportIds.length" class="graphic-actions export-success" role="status">
      <span>已入库 {{ exportIds.length }} 张高清 PNG</span><button class="btn" @click="$emit('library')">去素材中心查看</button><button class="btn btn-primary" @click="$emit('publish', [...exportIds])">🚀 一键发布多图笔记</button>
    </div>
    <dialog ref="libraryDialog" class="graphic-library" @click="closeOnBackdrop" @close="libraryOpen = false">
      <div class="graphic-library-header"><h3>选择门店 / 产品实拍图</h3><button class="btn" @click="closeLibrary">关闭</button></div>
      <p v-if="libraryLoading" role="status">正在加载素材…</p>
      <p v-else-if="!libraryImages.length">暂无图片，可关闭后上传本地门店实拍图。</p>
      <div class="graphic-library-grid"><button v-for="asset in libraryImages" :key="asset.id" @click="replaceImage(asset); closeLibrary()"><img :src="asset.url" :alt="asset.name" loading="lazy" /><span>{{ asset.name }}</span></button></div>
      <button v-if="libraryHasMore" class="btn" :disabled="libraryLoading" @click="loadLibrary">加载更多</button>
    </dialog>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { createPage, layouts, renderPage, themes } from './graphicCanvas'
import type { GraphicDraft, GraphicTheme } from './graphicCanvas'

const props = defineProps<{ studioId: number; draft: GraphicDraft; revision?: string; disabled?: boolean }>()
const emit = defineEmits<{ (e: 'saved', draft: GraphicDraft, revision?: string): void; (e: 'exported', data: any): void; (e: 'publish', ids: number[]): void; (e: 'library'): void; (e: 'dirty', value: boolean): void; (e: 'busy', value: boolean): void }>()
const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value))
const draft = ref<GraphicDraft>(clone(props.draft))
const activeIndex = ref(0)
const current = computed(() => draft.value.pages[activeIndex.value] || draft.value.pages[0])
const working = ref(false), dirty = ref(false), error = ref(''), message = ref('')
const conflicted = ref(false)
const previewErrors = ref<Record<string, string>>({})
const preview = ref<HTMLCanvasElement | null>(null)
const thumbnails = ref<Record<string, string>>({})
const libraryDialog = ref<HTMLDialogElement | null>(null)
const libraryOpen = ref(false), libraryLoading = ref(false), libraryHasMore = ref(false)
const libraryImages = ref<any[]>([])
const exportIds = ref<number[]>([...(props.draft.exported_asset_ids || [])])
let libraryPage = 1, renderVersion = 0, alive = true
let renderTimer: ReturnType<typeof setTimeout> | undefined
let exportAttempt: { fingerprint: string; key: string } | null = null
let savedRevision = props.revision
const fingerprint = () => JSON.stringify({ ...draft.value, exported_asset_ids: [] })
let savedFingerprint = fingerprint()
const bulletText = computed({ get: () => current.value.bullets.join('\n'), set: (value: string) => { current.value.bullets = value.split('\n').slice(0, 8).map(s => s.slice(0, 240)) } })

function addPage() { if (draft.value.pages.length >= 12) return; draft.value.pages.push(createPage(draft.value.theme)); activeIndex.value = draft.value.pages.length - 1 }
function deletePage() { if (draft.value.pages.length <= 1) return; draft.value.pages.splice(activeIndex.value, 1); activeIndex.value = Math.min(activeIndex.value, draft.value.pages.length - 1) }
function movePage(delta: number) { const from = activeIndex.value, to = from + delta; if (to < 0 || to >= draft.value.pages.length) return; const [page] = draft.value.pages.splice(from, 1); draft.value.pages.splice(to, 0, page); activeIndex.value = to }
function applyTheme(theme: GraphicTheme) { draft.value.theme = theme; const p = themes[theme]; draft.value.pages.forEach(page => Object.assign(page, { bg_color: p.bg, accent_color: p.accent, text_color: p.ink })) }
function replaceImage(asset: any) { current.value.image_asset_id = asset.id; current.value.image_url = asset.url }
function setPosition(key: 'title_pos' | 'body_pos', axis: 'x' | 'y', event: Event) {
  const input = event.target as HTMLInputElement
  const value = Math.max(Number(input.min), Math.min(Number(input.max), Number(input.value)))
  current.value[key] = { ...(current.value[key] || { x: 64, y: 104 }), [axis]: value }
}

async function redraw() {
  const version = ++renderVersion
  const snapshot = clone(draft.value)
  const activeId = current.value.id
  for (const page of snapshot.pages) {
    try {
      const canvas = await renderPage(page, snapshot.aspect_ratio)
      if (!alive || version !== renderVersion) return
      if (page.id === activeId && preview.value) {
        preview.value.width = canvas.width; preview.value.height = canvas.height
        preview.value.getContext('2d')?.drawImage(canvas, 0, 0)
      }
      const thumb = document.createElement('canvas'); thumb.width = 144; thumb.height = canvas.height / canvas.width * 144
      thumb.getContext('2d')?.drawImage(canvas, 0, 0, thumb.width, thumb.height)
      thumbnails.value[page.id] = thumb.toDataURL('image/png')
      delete previewErrors.value[page.id]
    } catch (e: any) {
      if (!alive || version !== renderVersion) return
      previewErrors.value[page.id] = e.message || '预览失败'
      delete thumbnails.value[page.id]
    }
  }
}
function scheduleDraw() { renderVersion++; clearTimeout(renderTimer); renderTimer = setTimeout(redraw, 100) }
watch(draft, () => {
  dirty.value = fingerprint() !== savedFingerprint
  if (dirty.value) { exportIds.value = []; if (draft.value.exported_asset_ids.length) draft.value.exported_asset_ids = []; emit('dirty', true) }
  scheduleDraw()
}, { deep: true })
watch(activeIndex, scheduleDraw)
watch(working, value => emit('busy', value), { flush: 'sync' })
watch(() => props.draft, value => {
  if (JSON.stringify(value) === JSON.stringify(draft.value)) return
  if (dirty.value || working.value) return
  draft.value = clone(value); savedFingerprint = fingerprint(); exportIds.value = [...(value.exported_asset_ids || [])]
  savedRevision = props.revision
  activeIndex.value = Math.min(activeIndex.value, value.pages.length - 1)
})

async function persistDraft() {
  const response = await api.put(`/api/v1/merchant/viral-clone/studios/${props.studioId}/graphic-draft`, { ...clone(draft.value), expected_revision: savedRevision })
  draft.value = clone(response.graphic_draft_json)
  savedRevision = response.graphic_revision
  savedFingerprint = fingerprint(); dirty.value = false; exportIds.value = [...(draft.value.exported_asset_ids || [])]
  emit('saved', clone(draft.value), savedRevision); emit('dirty', false)
}
async function saveDraft() {
  if (working.value || conflicted.value) return
  working.value = true; error.value = ''; message.value = ''
  try { await persistDraft(); message.value = '图文草稿已保存' }
  catch (e: any) { conflicted.value = e.status === 409; error.value = e.message || '保存失败，请重试' }
  finally { working.value = false }
}
async function exportAll() {
  if (working.value || conflicted.value) return
  working.value = true; error.value = ''; message.value = ''
  try {
    await persistDraft()
    const snapshot = clone(draft.value), images: string[] = []
    for (const [index, page] of snapshot.pages.entries()) {
      message.value = `正在绘制第 ${index + 1}/${snapshot.pages.length} 页…`
      try {
        const canvas = await renderPage(page, snapshot.aspect_ratio)
        images.push(canvas.toDataURL('image/png'))
      } catch (e: any) { throw new Error(`第 ${index + 1} 页：${e.message || '绘制失败'}`) }
    }
    const content = JSON.stringify({ images, draft_revision: savedRevision })
    if (!exportAttempt || exportAttempt.fingerprint !== content) exportAttempt = { fingerprint: content, key: makeIdempotencyKey('graphic_export') }
    const result = await api.post(`/api/v1/merchant/viral-clone/studios/${props.studioId}/graphic-export`, { images, draft_revision: savedRevision }, { idempotencyKey: exportAttempt.key })
    exportAttempt = null
    exportIds.value = [...result.asset_ids]; draft.value.exported_asset_ids = [...result.asset_ids]
    savedFingerprint = fingerprint(); dirty.value = false
    message.value = '全部高清 PNG 已存入私有素材库'
    emit('exported', result); emit('saved', clone(draft.value), savedRevision)
  } catch (e: any) { conflicted.value = e.status === 409; error.value = e.message || '导出失败，请重试'; message.value = '' }
  finally { working.value = false }
}

async function reloadDraft() {
  if (working.value) return
  working.value = true
  try {
    const result = await api.get('/api/v1/merchant/viral-clone/studios')
    const row = (Array.isArray(result) ? result : result.items || []).find((item: any) => item.id === props.studioId)
    if (!row?.graphic_draft_json?.pages?.length) throw new Error('最新草稿不可用，请重新加载工作台')
    draft.value = clone(row.graphic_draft_json); savedRevision = row.graphic_revision
    savedFingerprint = fingerprint(); activeIndex.value = 0; dirty.value = false; conflicted.value = false
    exportIds.value = [...(draft.value.exported_asset_ids || [])]; error.value = ''; message.value = '已加载最新草稿'
    emit('saved', clone(draft.value), savedRevision); emit('dirty', false)
  } catch (e: any) { error.value = e.message || '加载失败，请重试' }
  finally { working.value = false }
}

async function uploadImage(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  if (!file || working.value) return
  if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type) || file.size > 15 * 1024 * 1024) { error.value = '请选择不超过 15MB 的 PNG、JPEG 或 WebP 图片'; input.value = ''; return }
  working.value = true; error.value = ''
  try { const form = new FormData(); form.append('file', file); replaceImage(await api.post('/api/v1/merchant/assets/upload', form, { isFormData: true })) }
  catch (e: any) { error.value = e.message || '上传失败' }
  finally { working.value = false; input.value = '' }
}
async function loadLibrary() {
  libraryLoading.value = true
  try {
    const result = await api.get('/api/v1/merchant/assets', { media_type: 'image', page: libraryPage, page_size: 40 })
    const items = (Array.isArray(result) ? result : result.items || []).filter((a: any) => a.media_type === 'image')
    if (!alive || !libraryOpen.value) return
    libraryImages.value.push(...items); libraryPage++
    libraryHasMore.value = libraryImages.value.length < (result.total || 0)
  } catch (e: any) { error.value = e.message || '素材加载失败'; closeLibrary() }
  finally { libraryLoading.value = false }
}
async function openLibrary() { libraryOpen.value = true; libraryPage = 1; libraryImages.value = []; await nextTick(); libraryDialog.value?.showModal(); await loadLibrary() }
function closeLibrary() { libraryOpen.value = false; libraryDialog.value?.close() }
function closeOnBackdrop(event: MouseEvent) { if (event.target === libraryDialog.value) closeLibrary() }
onMounted(redraw)
onBeforeUnmount(() => { alive = false; renderVersion++; clearTimeout(renderTimer); libraryDialog.value?.close() })
</script>

<style scoped>
.graphic-editor { border: 1px solid var(--border-color); border-radius: 12px; background: var(--bg-card); overflow: hidden; }
.editor-fields { border: 0; padding: 0; margin: 0; min-width: 0; }
.graphic-toolbar { display: flex; flex-wrap: wrap; align-items: end; gap: 14px; padding: 18px; border-bottom: 1px solid var(--border-color); }
.graphic-toolbar label, .graphic-properties label { display: grid; gap: 6px; font-size: 12px; font-weight: 600; }
.graphic-toolbar .select { min-width: 150px; }
.graphic-workspace { display: grid; grid-template-columns: 148px minmax(220px, 1fr) 260px; }
.graphic-pages { display: flex; flex-direction: column; gap: 10px; padding: 14px; max-height: 840px; overflow: auto; border-right: 1px solid var(--border-color); }
.page-thumb { display: grid; gap: 7px; padding: 7px; border: 2px solid transparent; background: var(--bg-subtle); border-radius: 6px; color: var(--text-primary); cursor: pointer; text-align: left; }
.page-thumb[aria-current] { border-color: var(--brand-red); }
.page-thumb img { width: 100%; height: auto; display: block; }
.page-thumb span { font-size: 11px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.thumb-placeholder { padding: 40px 0; }
.page-order { display: flex; gap: 4px; }
.graphic-stage { background: var(--bg-subtle); padding: 24px; display: flex; flex-direction: column; align-items: center; min-width: 0; }
.graphic-canvas { width: 100%; max-width: 500px; height: auto; box-shadow: 0 6px 22px #00000018; background: white; }
.graphic-properties { display: flex; flex-direction: column; gap: 14px; padding: 18px; border-left: 1px solid var(--border-color); min-width: 0; }
.property-pair { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.property-colors { display: flex; justify-content: space-between; gap: 8px; }
.property-colors input { width: 52px; height: 34px; border: 1px solid var(--border-color); cursor: pointer; }
.graphic-photo-actions { display: grid; gap: 8px; font-size: 13px; }
.local-image input { max-width: 100%; font-size: 11px; }
.graphic-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; padding: 18px; border-top: 1px solid var(--border-color); }
.graphic-editor > .alert, .graphic-editor > .field-hint { margin: 12px 18px; }
.export-success { background: var(--bg-subtle); font-size: 13px; }
.graphic-library { width: min(760px, 90vw); max-height: 80vh; border: 1px solid var(--border-color); border-radius: 12px; padding: 22px; color: var(--text-primary); background: var(--bg-card); }
.graphic-library::backdrop { background: #0008; }
.graphic-library-header { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
.graphic-library-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 14px; margin: 16px 0; }
.graphic-library-grid button { padding: 6px; border: 1px solid var(--border-color); background: var(--bg-subtle); color: inherit; cursor: pointer; }
.graphic-library-grid img { width: 100%; height: 120px; object-fit: cover; }
.graphic-library-grid span { display: block; overflow-wrap: anywhere; font-size: 12px; }
button:focus-visible, summary:focus-visible { outline: 2px solid var(--brand-red); outline-offset: 3px; }
@media (max-width: 1100px) { .graphic-workspace { grid-template-columns: 120px minmax(200px, 1fr); } .graphic-properties { grid-column: 1 / -1; display: grid; grid-template-columns: 1fr 1fr; border-left: 0; border-top: 1px solid var(--border-color); } }
@media (max-width: 600px) { .graphic-workspace { grid-template-columns: 1fr; } .graphic-pages { flex-direction: row; max-height: none; border-right: 0; align-items: center; } .page-thumb { min-width: 82px; max-width: 82px; } .graphic-pages > .btn { flex-shrink: 0; } .graphic-stage { padding: 14px; } .graphic-properties { grid-template-columns: 1fr; } .graphic-actions .btn { width: 100%; } }
</style>
