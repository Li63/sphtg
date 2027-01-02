import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'
import { compile } from '@vue/compiler-dom'
import { renderToString } from '@vue/server-renderer'

function setup(file, names, api = {}, fragment = null) {
  const text = readFileSync(`src/${file}`, 'utf8')
  const source = text.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const exports = {}
  vm.runInNewContext(ts.transpileModule(`${source}\nObject.assign(exports, {${names}})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, { exports, console, confirm: () => true, FormData,
    require(id) {
      if (id === 'vue') return { ...vue, onMounted() {} }
      if (id === 'vue-router') return { useRouter: () => ({ push() {} }) }
      if (id === '@/api/client') return { api: { get: async () => [], ...api }, makeIdempotencyKey: () => 'v11a' }
      if (id === '@/store/session') return { pushToast() {}, refreshMerchantSummary: async () => {} }
      return {}
    },
  })
  const template = fragment ? text.match(fragment)[1] : text.slice(text.indexOf('<template>') + 10, text.lastIndexOf('</template>'))
  const render = new Function('Vue', compile(template.replace(/\(item: any\)/g, '(item)'), { mode: 'function', prefixIdentifiers: true }).code)(vue)
  return { s: exports, html: () => renderToString(vue.createSSRApp({ setup: () => exports, render })) }
}

test('channel summaries and model lists are collapsed, searchable and toggle independently', async () => {
  const names = 'capabilities,presets,filter,loading,channels,visibleChannels,loadChannels,addChannel,deleteChannel,applyPreset,applyCapability,addModel,setOptions,saveChannel,channelAction,toggleChannel,listedCount,filteredModels,setAllModels,billingUnits'
  const { s, html } = setup('components/AIChannelsManager.vue', names, {
    get: async () => [{ id: 1, name: '千问通道', capability: 'asr', provider_type: 'bailian', enabled: true, is_default: true,
      models_json: Array.from({ length: 45 }, (_, i) => ({ id: `asr-${i}`, enabled: i < 3 })), default_model: 'asr-0' }],
  })
  await s.loadChannels()
  const row = s.channels.value[0]
  assert.equal(row.expanded, false)
  assert.equal(row.modelsExpanded, false)
  assert.match(await html(), /已上架 3 \/ 共 45/)
  assert.doesNotMatch(await html(), /channel-fields|model-row/)
  s.toggleChannel(row)
  assert.match(await html(), /channel-fields/)
  assert.doesNotMatch(await html(), /class="model-row"/)
  row.modelsExpanded = true
  assert.equal(((await html()).match(/class="model-row"/g) || []).length, 45)
  row.search = 'asr-44'
  assert.equal(s.filteredModels(row).length, 1)
  s.setAllModels(row, true)
  assert.equal(s.listedCount(row), 4)
  row.onlyEnabled = true
  assert.equal(s.filteredModels(row).length, 1)
  assert.equal(s.capabilities.asr, '语音转文字 (asr)')
})

test('template editor and table present universal specs and never submit historical model binding', async () => {
  let payload
  const { s, html } = setup('views/admin/AdminTemplatesView.vue',
    'appLabel,isImageApp,filterApp,templates,showModal,showImport,editingId,tagsText,form,previewTpl,previewVars,renderedPrompt,previewVarsList,batchJson,onCreateAppChange,openCreate,openEdit,openPreview,runPreviewPrompt,loadAll,saveTpl,toggleEnabled,removeTpl,exportTemplates,runBatchImport',
    { put: async (_, body) => { payload = body } })
  const tpl = { id: 1, app_code: 'shop_review', title: '探店', duration_sec: 18, aspect_ratio: '9:16', model_code: 'wan2.6-t2v' }
  s.templates.value = [tpl]
  assert.match(await html(), /全模型通用/)
  assert.doesNotMatch(await html(), /wan2.6-t2v/)
  s.openEdit(tpl)
  assert.doesNotMatch(await html(), /绑定模型|wan2.6-t2v/)
  await s.saveTpl()
  assert.ok(!payload.model_code)
})

function viralSetup(api) {
  const names = [
    'studio,sourceForm,parseLink,parseSeconds,parseProgress,parseProgressText,transcribeSource,sourceUploadInput,selectedSourceId,sourceMedia',
    'busy,graphicBusy,loadError,extractTip,parseDiagnosis,parseFailed,parserEngineNames,parseStage,resetParseFeedback,videoPreviewFailed',
    'sourceVideo,sourceCover,sourceAudio,sourceImages,platformLabels,tierLabels,pendingLink,hasSource',
    'canTranscribe,restoreSourceForm,selectStudio,createNewStudio,librarySources,timestamp,goToAnalysis',
    'uploadSources,attachSources,loadAll,runStep',
  ].join(',')
  return setup('views/merchant/ViralCloneView.vue', names, api, /<!-- Step 1:.*?-->([\s\S]*?)<!-- Step 2:/)
}

test('Douyin shares are submitted only to parse-link, then the saved private video can be transcribed', async () => {
  const calls = []
  const link = '复制打开抖音，看看这条视频\nhttps://v.douyin.com/test/\n08/17'
  const parsed = { id: 1, source_mode: 'douyin_url', source_url: link, source_platform: 'douyin',
    source_media_json: { video_asset_id: 7, parser_tier: 1, cover_asset_id: 6 },
    source_assets: [{ id: 6, url: '/media/cover.jpg' }, { id: 7, url: '/media/video.mp4' }],
    transcript_segments_json: [], parse_result: { status: 'full_success', video_asset_id: 7, source_engine: 'http' } }
  const { s, html } = viralSetup({
    post: async (path, body, options) => {
      calls.push({ path, body, options })
      if (path.endsWith('/parse-link')) return parsed
      if (path.endsWith('/transcribe')) return { ...parsed, original_text: '真实口播', transcript_segments_json: [{ start_ms: 0, end_ms: 1000, text: '真实口播' }] }
      return { ...body, id: 1 }
    },
    put: async (_, body) => ({ ...parsed, ...body }),
  })
  s.sourceForm.link = link
  assert.match(await html(), /<textarea[^>]*aria-label="分享口令或链接"/)
  await s.parseLink()
  assert.ok(!calls[0].body.source_url)
  assert.equal(calls[1].body.source_url, link)
  assert.equal(s.studio.source_media_json.video_asset_id, 7)
  assert.match(await html(), /已保存视频，尚未转写口播/)
  assert.equal(s.canTranscribe.value, true)
  assert.match(await html(), /<video[^>]*src="\/media\/video.mp4"[^>]*poster="\/media\/cover.jpg"/)
  await s.transcribeSource()
  assert.equal(s.studio.original_text, '真实口播')
  assert.equal(calls.find(c => c.path.endsWith('/transcribe')).options.idempotencyKey, 'v11a')
  assert.match(await html(), /00:00–00:01/)
})

test('failed parsing preserves the previous source and blocks accidental transcription of that video', async () => {
  const original = { id: 3, source_mode: 'asset', source_url: '', original_text: '已有口播', enhanced_text: '旧改写',
    source_media_json: { video_asset_id: 22 }, source_assets: [{ id: 22, url: '/media/original.mp4' }],
    transcript_segments_json: [{ start_ms: 0, end_ms: 1000, text: '已有口播' }] }
  let save, posted, attempts = 0
  const { s, html } = viralSetup({
    put: async (_, body) => { save = body; return { ...original, ...body } },
    post: async (_, body) => {
      attempts++
      posted = body
      return { ...original, parse_result: { status: 'metadata_only', video_asset_id: null, copy_text: '新标题',
        failed_stage: 'decode_verify', next_action: '请重新分享该视频', attempts: [
          { engine: 'http', status: 'failed', failed_stage: 'download' },
          { engine: 'browser', status: 'failed', failed_stage: 'decode_verify' },
        ] } }
    },
  })
  s.selectStudio(original)
  s.sourceForm.mode = 'douyin_url'
  s.sourceForm.link = 'https://v.douyin.com/new/'
  await s.parseLink()
  assert.ok(!('source_url' in save || 'source_mode' in save))
  assert.equal(posted.source_url, s.sourceForm.link)
  assert.equal(s.studio.source_mode, 'asset')
  assert.equal(s.studio.original_text, '已有口播')
  assert.equal(s.studio.enhanced_text, '旧改写')
  assert.equal(s.studio.transcript_segments_json.length, 1)
  const page = await html()
  assert.match(page, /原稿素材/)
  assert.match(page, /素材下载失败/)
  assert.match(page, /视频完整性校验失败/)
  assert.match(page, /请重新分享该视频/)
  assert.match(page, /\/media\/original.mp4/)
  assert.equal(s.canTranscribe.value, false)
  await s.transcribeSource()
  assert.equal(attempts, 1)
  s.restoreSourceForm()
  assert.equal(s.sourceForm.mode, 'asset')
  assert.equal(s.canTranscribe.value, true)
  assert.equal(s.parseDiagnosis.value, null)
})

test('a long parse stays visible, rejects duplicate clicks and ends the timer', async () => {
  let submit, release, count = 0
  const started = new Promise(resolve => { submit = resolve })
  const { s, html } = viralSetup({
    post: async (path, body) => {
      if (!path.endsWith('/parse-link')) return { id: 8, ...body }
      count++
      submit()
      return new Promise(resolve => { release = resolve })
    },
  })
  s.sourceForm.link = 'https://v.douyin.com/long/'
  const pending = s.parseLink()
  await started
  s.parseSeconds.value = 85
  assert.match(await html(), /解析中 · 85 秒.*长视频需要完整下载并校验/s)
  s.parseProgress.value = { stage: 'download', received_bytes: 1048576, total_bytes: 4194304 }
  assert.match(await html(), /视频已下载 1.0 \/ 4.0 MB.*<progress/s)
  s.parseProgress.value = { stage: 'download', received_bytes: 1048576 }
  assert.match(await html(), /视频已下载 1.0 MB/)
  assert.doesNotMatch(await html(), /<progress/)
  s.parseProgress.value = { stage: 'decode_verify' }
  assert.match(await html(), /检查全片/)
  s.parseProgress.value = { stage: 'saving' }
  assert.match(await html(), /正在保存素材/)
  await s.parseLink()
  assert.equal(count, 1)
  release({ parse_result: { status: 'failed', failed_stage: 'timeout' } })
  await pending
  assert.equal(s.parseSeconds.value, null)
  assert.equal(s.parseProgress.value, null)
  assert.match(await html(), /重新解析/)
})

test('a stalled library refresh cannot lock controls after the video is saved', async () => {
  const { s, html } = viralSetup({
    get: () => new Promise(() => {}),
    post: async (path, body) => path.endsWith('/parse-link') ? {
      id: 8, source_url: body.source_url, source_mode: 'douyin_url',
      source_media_json: { video_asset_id: 22 }, source_assets: [{ id: 22, url: '/media/clip.mp4' }],
      parse_result: { status: 'full_success', video_asset_id: 22 },
    } : { id: 8, ...body },
  })
  s.sourceForm.link = 'https://v.douyin.com/clip/'
  await s.parseLink()
  assert.equal(s.busy.value, false)
  assert.equal(s.canTranscribe.value, true)
  assert.match(await html(), /已保存视频.*<video[^>]*clip\.mp4/s)
})

test('file limit and merchant quota have different recovery messages', async () => {
  let calls = 0
  const { s, html } = viralSetup({
    put: async (_, body) => ({ id: 8, ...body }),
    post: async path => {
      if (!path.endsWith('/parse-link')) return { id: 8 }
      if (++calls === 1) return { parse_result: { status: 'metadata_only', failed_stage: 'size_limit',
        next_action: '当前文件约 1200.0 MB，请换用较小的素材。' } }
      if (calls === 2) return { parse_result: { status: 'metadata_only', failed_stage: 'storage_limit' } }
      throw Object.assign(new Error('空间已满'), { code: 20004, status: 400 })
    },
  })
  s.sourceForm.link = 'https://v.douyin.com/long/'
  await s.parseLink()
  assert.match(await html(), /素材超过单文件上限.*1200\.0 MB/s)
  await s.parseLink()
  assert.match(await html(), /素材库剩余空间不足/)
  await s.parseLink()
  assert.match(await html(), /请释放素材库空间后重试/)
  assert.doesNotMatch(await html(), /素材超过单文件上限|网络连接失败/)
})

test('a failed network request can be retried without rebinding the old shared video', async () => {
  const old = { id: 8, source_mode: 'douyin_url', source_url: 'https://v.douyin.com/old/',
    source_media_json: { video_asset_id: 9 }, source_assets: [{ id: 9, url: '/media/old.mp4' }] }
  const link = 'https://v.douyin.com/new/'
  let count = 0
  const { s, html } = viralSetup({
    get: async path => path.endsWith('/assets') ? [{ id: 10, media_type: 'video', url: '/media/new.mp4' }] : [],
    put: async (_, body) => ({ ...old, ...body }),
    post: async (_, body) => {
      if (++count === 1) throw new Error('网络中断')
      return { ...old, source_url: body.source_url, source_media_json: { video_asset_id: 10 },
        parse_result: { status: 'full_success', video_asset_id: 10 } }
    },
  })
  s.selectStudio(old)
  s.sourceForm.link = link
  await s.parseLink()
  assert.match(await html(), /网络中断/)
  assert.match(await html(), /网络连接失败/)
  assert.match(await html(), /重新解析/)
  assert.equal(s.studio.source_url, old.source_url)
  assert.equal(s.canTranscribe.value, false)
  await s.parseLink()
  assert.equal(s.studio.source_url, link)
  assert.equal(s.canTranscribe.value, true)
  await new Promise(resolve => setImmediate(resolve))
  assert.match(await html(), /<video[^>]*src="\/media\/new.mp4"/)
  assert.doesNotMatch(await html(), /网络中断|原稿素材|old\.mp4/)
})

test('retrying the same share cannot misreport its previous asset as the new result', async () => {
  const original = { id: 3, source_mode: 'douyin_url', source_url: 'https://www.douyin.com/jingxuan?modal_id=7724694807079193890',
    source_media_json: { video_asset_id: 34 }, source_assets: [{ id: 34, url: '/media/old.mp4' }] }
  const { s, html } = viralSetup({
    put: async (_, body) => ({ ...original, ...body }),
    post: async () => ({ ...original, parse_result: { status: 'failed', failed_stage: 'target_mismatch',
      next_action: '请在作品详情页重新复制链接。' } }),
  })
  s.selectStudio(original)
  await s.parseLink()
  const page = await html()
  assert.match(page, /返回的作品与分享链接不一致/)
  assert.match(page, /作品详情页重新复制链接/)
  assert.doesNotMatch(page, /已保存视频/)
  assert.equal(s.canTranscribe.value, false)
  s.restoreSourceForm()
  assert.equal(s.canTranscribe.value, true)
  s.videoPreviewFailed.value = true
  assert.match(await html(), /暂时无法预览/)
  s.selectStudio({ ...original, source_assets: [{ id: 34, url: '/media/renewed.mp4' }] })
  assert.doesNotMatch(await html(), /暂时无法预览/)
})

test('transcription is not billed if another tab switched the active source before the save returned', async () => {
  const original = { id: 3, source_mode: 'asset', source_media_json: { video_asset_id: 34 } }
  let transcriptions = 0
  const { s, html } = viralSetup({
    put: async (_, body) => ({ ...original, ...body, source_media_json: { video_asset_id: 35 } }),
    post: async () => { transcriptions++ },
  })
  s.selectStudio(original)
  await s.transcribeSource()
  assert.equal(transcriptions, 0)
  assert.match(await html(), /请核对素材后再转写/)
})

test('a title or cover alone never counts as a saved video, even on a nominally successful response', async () => {
  const { s, html } = viralSetup({
    post: async (path, body) => path.endsWith('/parse-link') ? { id: 4,
      source_media_json: { title: '仅标题', cover_asset_id: 3 }, source_assets: [{ id: 3, url: '/media/cover.jpg' }],
      parse_result: { status: 'full_success', video_asset_id: null, image_asset_ids: [] } } : { ...body, id: 4 },
  })
  s.sourceForm.link = 'https://www.douyin.com/video/1234'
  await s.parseLink()
  assert.equal(s.canTranscribe.value, false)
  assert.doesNotMatch(await html(), /<video|已保存视频/)
  assert.match(await html(), /未取得视频或图集/)
  s.createNewStudio()
  assert.equal(s.sourceForm.link, '')
  assert.equal(s.parseDiagnosis.value, null)
})

test('saved image sets show original images without suggesting audio transcription', async () => {
  const { s, html } = viralSetup({
    post: async (path, body) => path.endsWith('/parse-link') ? { id: 5, source_mode: 'douyin_url', source_url: body.source_url,
      source_media_json: { image_asset_ids: [8] }, source_assets: [{ id: 8, url: '/media/note.jpg' }],
      parse_result: { status: 'full_success', image_asset_ids: [8] } } : { ...body, id: 5 },
  })
  s.sourceForm.link = 'https://www.douyin.com/note/1234'
  await s.parseLink()
  assert.equal(s.canTranscribe.value, false)
  assert.match(await html(), /<img[^>]*src="\/media\/note.jpg"/)
  assert.match(await html(), /已保存图集/)
})

test('parser settings preserve masked credentials and save the optional fallback configuration', async () => {
  let payload
  const { s } = setup('views/admin/AdminSystemSettingsView.vue', 'form,hydrate,saveSettings', {
    put: async (_, body) => { payload = body; return {} },
  })
  s.hydrate({ media_parser: { enabled: true, provider: 'custom_json', base_url: 'https://parser.example.test', timeout_sec: 15, api_key_masked: '****test' } })
  assert.equal(s.form.media_parser.api_key, '')
  await s.saveSettings()
  assert.equal(payload.media_parser.enabled, true)
  assert.equal(payload.media_parser.api_key, undefined)
})
