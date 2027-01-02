<template>
  <section class="card showcase-preview" aria-label="真实样片预览">
    <template v-if="sample">
      <button class="sample-cover" :aria-label="`播放${sample.title}`" @click="openPreview">
        <img :src="sample.cover_url" :alt="sample.title" loading="lazy" />
        <span aria-hidden="true">▶</span>
      </button>
      <div class="sample-copy">
        <strong>{{ sample.title }}</strong>
        <p class="field-hint">{{ sample.prompt_hint || '先看真实样片，再创作本店内容。' }}</p>
      </div>
      <button class="btn btn-sm" @click="openPreview">▶ 播放真实样片</button>
    </template>
    <span v-else class="field-hint" role="status">{{ loading ? '正在加载真实样片…' : '样片暂不可用，请稍后重试。' }}</span>
    <button v-if="!loading && !sample" class="btn btn-sm" @click="loadSample">重试</button>
  </section>

  <dialog ref="dialog" class="modal-box sample-dialog" :aria-label="sample?.title || '真实样片预览'" @close="playing = false" @click.self="dialog?.close()">
    <div class="modal-header">
      <h3>{{ sample?.title }}</h3>
      <button class="btn btn-sm" autofocus @click="dialog?.close()">关闭</button>
    </div>
    <video v-if="playing && sample" :src="sample.media_url" :poster="sample.cover_url" controls autoplay playsinline @error="playbackError = true"></video>
    <p v-if="playbackError" class="field-hint" role="alert">样片加载失败，请关闭后重试。</p>
  </dialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { api } from '@/api/client'

interface ShowcaseSample {
  id: string
  app_code: string
  media_type: string
  title: string
  cover_url: string
  media_url: string
  prompt_hint?: string
}

const props = defineProps<{ appCode: 'digital_human' | 'viral_clone' }>()
const sample = ref<ShowcaseSample | null>(null)
const loading = ref(false)
const dialog = ref<HTMLDialogElement | null>(null)
const playing = ref(false)
const playbackError = ref(false)
let loadSeq = 0

async function loadSample() {
  const seq = ++loadSeq
  const code = props.appCode
  loading.value = true
  sample.value = null
  dialog.value?.close()
  try {
    const result = await api.get('/api/v1/merchant/creative/showcase')
    const items: ShowcaseSample[] = Array.isArray(result) ? result : result?.items || []
    if (seq !== loadSeq) return
    sample.value = items.find((item) => item.app_code === code && item.id === `case_${code}` && item.media_type === 'video' && item.media_url) || null
  } catch {
    if (seq === loadSeq) sample.value = null
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function openPreview() {
  playbackError.value = false
  playing.value = true
  dialog.value?.showModal()
}

watch(() => props.appCode, loadSample, { immediate: true })
</script>

<style scoped>
.showcase-preview { display: flex; align-items: center; gap: 14px; flex-wrap: wrap; }
.sample-cover { position: relative; width: 64px; height: 80px; flex-shrink: 0; padding: 0; border: 0; border-radius: 8px; overflow: hidden; cursor: pointer; background: var(--bg-subtle); }
.sample-cover img { width: 100%; height: 100%; object-fit: cover; }
.sample-cover span { position: absolute; inset: 0; display: grid; place-items: center; background: rgba(0, 0, 0, 0.25); color: #fff; }
.sample-copy { flex: 1; min-width: 160px; }
.sample-copy p { margin: 6px 0 0; }
.sample-dialog { margin: auto; width: min(440px, calc(100vw - 32px)); max-height: 90vh; border: 1px solid var(--border-color); color: var(--text-primary); }
.sample-dialog::backdrop { background: rgba(0, 0, 0, 0.55); }
.sample-dialog video { display: block; width: 100%; max-height: 68vh; border-radius: 12px; background: #000; }
</style>
