import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import test from 'node:test'
import assert from 'node:assert/strict'
import ts from 'typescript'
import * as vue from 'vue'
import { pricingModule, withQuotes } from './creative-fixtures.mjs'

const componentModules = new Map()
function setup(file, names, api = {}, props = {}, options = {}) {
  const component = readFileSync(`src/${file}`, 'utf8')
  const source = component.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  if (!componentModules.has(file)) {
    const moduleExports = {}
    vm.runInNewContext(ts.transpileModule(component.match(/<script lang="ts">([\s\S]*?)<\/script>/)?.[1] || '', {
      compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    }).outputText, { exports: moduleExports })
    componentModules.set(file, moduleExports)
  }
  const exports = {}, emitted = [], toasts = [], beforeUnmount = [], mounted = []
  const scope = vue.effectScope()
  scope.run(() => vm.runInNewContext(ts.transpileModule(`${source}\nObject.assign(exports, {${names}})`, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText, {
    ...componentModules.get(file), exports, console, FormData, URL, setTimeout, clearTimeout,
    defineProps: () => props, defineEmits: () => (...args) => emitted.push(args),
    window: {}, document: { activeElement: null },
    require(id) {
      if (id === 'vue') return { ...vue, onMounted(fn) { mounted.push(fn) }, onUnmounted() {}, onBeforeUnmount(fn) { beforeUnmount.push(fn) } }
      if (id === 'vue-router') return { useRoute: () => ({ meta: {}, query: {} }), useRouter: () => ({ push() {} }) }
      if (id === '@/api/client') return { api: options.rawApi ? api : withQuotes(api), makeIdempotencyKey: () => 'v14-idem' }
      if (id === '@/utils/creativePricing') return pricingModule()
      if (id === '@/store/session') return { pushToast: (...args) => toasts.push(args), refreshMerchantSummary: async () => {}, session: {} }
      return {}
    },
  }))
  return { s: exports, emitted, toasts, mount: () => mounted.forEach(fn => fn()), unmount: () => { beforeUnmount.forEach(fn => fn()); scope.stop() } }
}

for (const outcome of ['failure', 'partial']) {
  test(`matrix legacy tabs load independently of ${outcome} model catalog`, async () => {
    let finishCatalog
    const requested = []
    const paths = ['assets', 'matrix/conversations', 'matrix/mashups', 'matrix/publish-item-groups',
      'matrix/publish-items', 'matrix/account-groups', 'matrix/accounts', 'matrix/publish/plans', 'matrix/publish/records']
    const {s} = setup('views/merchant/MatrixView.vue',
      'loadAll,tab,assets,conversations,mashups,itemGroups,publishItems,accountGroups,accounts,plans,records,models,studioCatalogMessage', {
        get: async path => {
          requested.push(path)
          if (path.endsWith('/studio/models')) return await new Promise((resolve,reject) => {
            finishCatalog = () => outcome === 'failure' ? reject(new Error('目录不可用')) : resolve({
              models: [{model_code:'image-only',service_type:'image_gen'}],
              capabilities: {video_gen:{status:'unavailable',message:'视频未配置',models:[]}},
            })
          })
          return {items:[{id:7,name:path,title:path}]}
        },
      })
    s.tab.value = 'records'
    await vue.nextTick()
    const loading = s.loadAll()
    await vue.nextTick()
    await new Promise(resolve => setImmediate(resolve))
    // These requests and their state updates must finish even while the catalog is pending.
    for (const path of paths) assert.ok(requested.includes('/api/v1/merchant/' + path), path)
    for (const name of ['assets','conversations','mashups','itemGroups','publishItems','accountGroups','accounts','plans','records']) {
      assert.equal(s[name].value[0]?.id, 7, name)
    }
    finishCatalog()
    await loading
    assert.equal(s.models.value.length, outcome === 'failure' ? 0 : 1)
    assert.equal(s.studioCatalogMessage.value, outcome === 'failure' ? '目录不可用' : '视频未配置')
  })
}

test('matrix quote watcher ignores prose and draft metadata but tracks each billing input', async () => {
  const calls=[]
  const {s}=setup('views/merchant/MatrixView.vue','genForm',{
    post:async(path,body)=>{calls.push({path,body});return {quote_id:'q',can_submit:true}},
  },{}, {rawApi:true})
  s.genForm.model_code='model'
  await vue.nextTick()
  calls.length=0
  for(const [field,value] of Object.entries({prompt:'每个字都不报价',extra_notes:'光线柔和',draft_id:9,draft_version:2,conversation_id:4})) {
    s.genForm[field]=value
    await vue.nextTick()
  }
  assert.equal(calls.length,0)
  const changes={mode:'image',channel_id:2,model_code:'other',generation_mode:'reference_images',duration_sec:10,
    aspect_ratio:'1:1',resolution:'1080p',generate_audio:true,ref_asset_ids:[7],first_frame_asset_id:8,last_frame_asset_id:9}
  for(const [field,value] of Object.entries(changes)) {
    const before=calls.length
    s.genForm[field]=value
    await vue.nextTick()
    assert.equal(calls.length,before+1,field)
  }
  s.genForm.ref_asset_ids.push(10)
  await vue.nextTick()
  assert.equal(calls.length,Object.keys(changes).length+1)
})

test('matrix refreshes changed nonbilling quote context once on submission',async()=>{
  const calls=[]
  let quoted
  const {s}=setup('views/merchant/MatrixView.vue','genForm,submitGeneration',{
    get:async()=>[],
    post:async(path,body)=>{
      calls.push(path)
      if(path.endsWith('/quote')) {
        quoted=JSON.parse(JSON.stringify(body))
        return {quote_id:'q',can_submit:true,expires_at:new Date(Date.now()+60000).toISOString()}
      }
      assert.equal(body.extra_notes,quoted.extra_notes)
      assert.equal(body.draft_id,quoted.draft_id)
      return {task_id:'t',conversation_id:4}
    },
  },{}, {rawApi:true})
  s.genForm.model_code='demo'
  await vue.nextTick()
  await new Promise(resolve=>setImmediate(resolve))
  calls.length=0
  s.genForm.extra_notes='新的补充要求'
  s.genForm.draft_id=9
  await vue.nextTick()
  assert.equal(calls.length,0)
  await s.submitGeneration()
  assert.deepEqual(calls.slice(0,2),['/api/v1/merchant/matrix/studio/quote','/api/v1/merchant/matrix/studio/generations'])
})

test('draft unmount without an active request saves synchronous edits but leaves untouched forms alone',async()=>{
  for(const changed of [false,true]) {
    const calls=[]
    const props=vue.reactive({entry:'matrix_studio',appCode:'matrix',title:'草稿',form:{prompt:'初稿'}})
    const {unmount}=setup('components/CreativeDraftBar.vue','saveDraft',{
      post:async(path,body)=>{calls.push(body);return {id:8,version:1}},
    },props)
    if(changed)props.form.prompt='立即关闭前修改'
    unmount()
    await vue.nextTick()
    assert.equal(calls.length,changed?1:0)
    if(changed)assert.equal(calls[0].form_json.prompt,'立即关闭前修改')
  }
})

for (const flushWatcher of [false,true]) {
  test(`draft unmount drains latest snapshot after in-flight save (watcher flushed: ${flushWatcher})`,async()=>{
    let finish
    const calls=[]
    const props=vue.reactive({entry:'video_drawer',appCode:'video_gen',title:'第一稿',form:{prompt:'第一稿',ref_asset_ids:[1]}})
    const {s,unmount,emitted}=setup('components/CreativeDraftBar.vue','saveDraft',{
      post:async(path,body)=>{calls.push(body);if(calls.length===1)return await new Promise(resolve=>{finish=resolve});return {id:9,version:2}},
    },props)
    const pending=s.saveDraft(false)
    props.title='最新标题'
    props.form.prompt='关闭前最后一次编辑'
    props.form.ref_asset_ids.push(2)
    if(flushWatcher)await vue.nextTick()
    unmount()
    // Parent may immediately reset the form for a new drawer; the tail owns its snapshot.
    props.title='另一个创作'
    props.form.prompt='新抽屉内容'
    finish({id:9,version:1})
    await pending
    assert.equal(calls.length,2)
    assert.equal(calls[1].id,9)
    assert.equal(calls[1].version,1)
    assert.equal(calls[1].title,'最新标题')
    assert.equal(calls[1].form_json.prompt,'关闭前最后一次编辑')
    assert.deepEqual([...calls[1].form_json.ref_asset_ids],[1,2])
    assert.equal(emitted.length,0,'closed session must not update the next drawer')
  })
}

for(const existingId of [null,9]) {
  test(`reopened draft waits for detached save and continues its version (existing: ${existingId})`,async()=>{
    const calls=[]
    let finish
    let serverVersion=existingId?1:0
    const form=vue.reactive({prompt:'旧内容'})
    const props={entry:'video_drawer',appCode:'video_gen',title:'同一草稿',form,existingId,existingVersion:serverVersion}
    const api={post:async(path,body)=>{
      calls.push(body)
      if(calls.length===1)await new Promise(resolve=>{finish=resolve})
      assert.equal(body.version,serverVersion,'must use the latest server version')
      serverVersion++
      return {id:9,version:serverVersion}
    }}
    const first=setup('components/CreativeDraftBar.vue','saveDraft',api,props)
    const pending=first.s.saveDraft(false)
    form.prompt='关闭前修改'
    first.unmount()
    const reopened=setup('components/CreativeDraftBar.vue','saveDraft,version,conflict',api,props)
    reopened.mount()
    form.prompt='重开后修改'
    const next=reopened.s.saveDraft(false)
    assert.equal(calls.length,1,'reopened session must wait for the previous tail')
    finish()
    await Promise.all([pending,next])
    assert.equal(calls.length,3)
    assert.equal(calls[1].form_json.prompt,'关闭前修改')
    assert.equal(calls[2].form_json.prompt,'重开后修改')
    assert.equal(calls[2].id,9)
    assert.equal(reopened.s.version.value,serverVersion)
    assert.equal(reopened.s.conflict.value,false)
    reopened.unmount()
  })
}

test('closing after restoring another draft drains the current session when the old save finishes',async()=>{
  let finish
  const calls=[]
  const props=vue.reactive({entry:'video_drawer',appCode:'video_gen',title:'旧草稿',form:{prompt:'旧内容'},existingId:9,existingVersion:1})
  const api={post:async(path,body)=>{
    calls.push(body)
    if(calls.length===1)return await new Promise(resolve=>{finish=resolve})
    return {id:body.id,version:body.version+1}
  }}
  const first=setup('components/CreativeDraftBar.vue','saveDraft,restore',api,props)
  const pending=first.s.saveDraft(false)
  first.s.restore({id:22,version:4,form_json:{prompt:'恢复的内容'}})
  Object.assign(props,{existingId:22,existingVersion:4,title:'恢复的草稿',form:{prompt:'恢复后继续编辑'}})
  await vue.nextTick()
  first.unmount()
  const reopened=setup('components/CreativeDraftBar.vue','saveDraft,version',api,props)
  reopened.mount()
  finish({id:9,version:2})
  await pending
  assert.equal(calls.length,2,'stale completion must flush the restored session')
  assert.equal(calls[1].id,22)
  assert.equal(calls[1].version,4)
  assert.equal(calls[1].form_json.prompt,'恢复后继续编辑')
  await vue.nextTick()
  assert.equal(reopened.s.version.value,5,'closing receipt must resolve')
  reopened.unmount()
})

test('video mode capabilities preserve images on incompatible model and recommend a compatible model', async () => {
  const { s } = setup('views/merchant/VideoGenView.vue', 'form,videoModels,modelSelection,generationWarning,recommendModel,swapFrames')
  s.videoModels.value = [
    { model_code: 'text', channel_id: 1, supported_modes: ['text'] },
    { model_code: 'frames', channel_id: 2, supported_modes: ['first_last_frame'], durations: [4,5,6] },
  ]
  Object.assign(s.form, { generation_mode: 'first_last_frame', first_frame_asset_id: 7, last_frame_asset_id: 8 })
  s.modelSelection.value = '1:text'
  await vue.nextTick()
  assert.match(s.generationWarning.value, /不支持/)
  assert.equal(s.form.first_frame_asset_id, 7)
  s.recommendModel()
  assert.equal(s.form.model_code, 'frames')
  s.swapFrames()
  assert.equal(s.form.first_frame_asset_id, 8)
  assert.equal(s.form.last_frame_asset_id, 7)
})

test('video submission and authoritative quote include frames, audio and requirements', async () => {
  const requests = []
  const { s } = setup('views/merchant/VideoGenView.vue', 'form,loadAll,refreshQuote,submitVideo', {
    get: async path => path.endsWith('/video-models') ? { default_model: 'frames', default_channel_id: 2, models: [{ model_code: 'frames',channel_id: 2,supported_modes:['first_last_frame'],audio_mode:'toggle',durations:[5] }] } : [],
    post: async (path, body) => { requests.push([path,body]); return { task_id: 'task14' } },
  })
  await s.loadAll()
  Object.assign(s.form, {title:'首尾帧',prompt:'缓慢推镜', generation_mode:'first_last_frame', first_frame_asset_id:7,last_frame_asset_id:8,generate_audio:true,extra_notes:'温暖光线'})
  await s.refreshQuote()
  await s.submitVideo()
  const payload = requests.find(([path]) => path.endsWith('/creations'))?.[1]
  assert.ok(payload)
  assert.equal(payload.first_frame_asset_id, 7)
  assert.equal(payload.last_frame_asset_id, 8)
  assert.equal(payload.generate_audio, true)
  assert.equal(payload.extra_notes, '温暖光线')
})

test('matrix Enter ignores IME and Shift, normal Enter sends through studio quote', async () => {
  const calls = []
  const { s } = setup('views/merchant/MatrixView.vue', 'genForm,models,onComposerKeydown,submitGeneration,studioQuote', {
    post: async (path,body) => { calls.push([path,body]); return {task_id:'t',conversation_id:2} },
  })
  s.models.value = [{model_code:'demo',channel_id:null,service_type:'video_gen',supported_modes:['text'],priced:true}]
  Object.assign(s.genForm,{model_code:'demo',prompt:'门店开业',generation_mode:'text'})
  s.studioQuote.value={quote_id:'q',can_submit:true,expires_at:new Date(Date.now()+60000).toISOString()}
  let prevented = 0
  await s.onComposerKeydown({key:'Enter',isComposing:true,preventDefault(){prevented++}})
  await s.onComposerKeydown({key:'Enter',shiftKey:true,preventDefault(){prevented++}})
  assert.equal(calls.length,0)
  await s.onComposerKeydown({key:'Enter',preventDefault(){prevented++}})
  assert.equal(prevented,1)
  assert.ok(calls.some(([path])=>path==='/api/v1/merchant/matrix/studio/generations'))
})

test('asset picker keeps ordered selection, reorders and swaps frames without navigation', () => {
  const { s, emitted } = setup('components/AssetPickerModal.vue', 'selectedIds,toggle,move,confirm,swap', {}, {open:false,selected:[1,2],max:3,mode:'reference_images'})
  s.selectedIds.value=[1,2]
  s.move(1,-1)
  s.toggle({id:3})
  assert.deepEqual([...s.selectedIds.value],[2,1,3])
  s.toggle({id:4})
  assert.equal(s.selectedIds.value.length,3)
  s.confirm()
  assert.deepEqual([...emitted.find(([name])=>name==='select')[1]],[2,1,3])
  s.selectedIds.value=[7,8];s.swap()
  assert.deepEqual([...s.selectedIds.value],[8,7])
})

test('draft optimistic conflict preserves local content and stops automatic overwrites', async () => {
  let count=0
  const {s} = setup('components/CreativeDraftBar.vue','saveDraft,draftId,version,conflict,error', {
    post:async()=>{count++;throw {code:40900,status:409,message:'草稿版本冲突'}}
  }, {entry:'video_drawer',appCode:'video_gen',title:'草稿',form:{prompt:'保留本地口播'}})
  s.draftId.value=9;s.version.value=2
  await s.saveDraft(false)
  assert.equal(s.conflict.value,true)
  assert.equal(s.version.value,2)
  await s.saveDraft(true)
  assert.equal(count,1)
  assert.match(s.error.value,/冲突/)
})

test('restoring a template draft preserves the manually refined script', async () => {
  const {s}=setup('views/merchant/VideoGenView.vue','form,templates,restoreDraft')
  s.templates.value=[{id:7,title:'模板',user_prompt_template:'欢迎{store_name}'}]
  s.restoreDraft({template_id:7,title:'草稿',prompt:'保留人工逐字精修的台词',variables:{store_name:'咖啡店'}})
  await vue.nextTick()
  assert.equal(s.form.prompt,'保留人工逐字精修的台词')
})

test('draft edits made during an in-flight save are saved in a following version', async () => {
  let finish
  const calls=[]
  const props=vue.reactive({entry:'video_drawer',appCode:'video_gen',title:'草稿',form:{prompt:'第一稿'}})
  const {s}=setup('components/CreativeDraftBar.vue','saveDraft,version',{
    post:async(path,body)=>{calls.push(body);if(calls.length===1)return await new Promise(resolve=>{finish=resolve});return {id:9,version:2}}
  },props)
  const first=s.saveDraft(false)
  props.form.prompt='保存期间继续编辑'
  await s.saveDraft(true)
  finish({id:9,version:1})
  await first
  await vue.nextTick()
  assert.equal(calls.length,2)
  assert.equal(calls[1].form_json.prompt,'保存期间继续编辑')
  assert.equal(calls[1].version,1)
})

test('matrix unknown submission replays the original payload after draft autosave',async()=>{
  const calls=[]
  const {s}=setup('views/merchant/MatrixView.vue','models,genForm,studioQuote,submitGeneration,studioRetryAvailable',{
    post:async(path,body,options)=>{calls.push({path,body:JSON.parse(JSON.stringify(body)),options});if(calls.length===1)throw {code:-1,message:'network'};return {task_id:'same',conversation_id:4}}
  })
  s.models.value=[{model_code:'m',service_type:'video_gen',channel_id:1,supported_modes:['text']}]
  Object.assign(s.genForm,{model_code:'m',channel_id:1,prompt:'一个任务'})
  await vue.nextTick()
  s.studioQuote.value={quote_id:'first-q',can_submit:true,expires_at:new Date(Date.now()+60000).toISOString()}
  await s.submitGeneration()
  assert.equal(s.studioRetryAvailable.value,true)
  s.genForm.draft_id=99
  await vue.nextTick()
  await s.submitGeneration()
  assert.equal(calls.length,2)
  assert.equal(JSON.stringify(calls[0].body),JSON.stringify(calls[1].body))
  assert.equal(calls[0].options.idempotencyKey,calls[1].options.idempotencyKey)
})

test('matrix history restores channel, frames, audio and notes',()=>{
  const {s}=setup('views/merchant/MatrixView.vue','models,genForm,selectConversation')
  s.models.value=[1,2].map(channel_id=>({model_code:'same',channel_id,service_type:'video_gen',max_ref_images:0}))
  s.selectConversation({id:4,generations:[{mode:'video',model_code:'same',channel_id:2,prompt:'历史作品',generation_mode:'first_last_frame',first_frame_asset_id:7,last_frame_asset_id:8,generate_audio:true,extra_notes:'保留光线'}]})
  assert.equal(s.genForm.channel_id,2)
  assert.equal(s.genForm.generation_mode,'first_last_frame')
  assert.equal(s.genForm.first_frame_asset_id,7)
  assert.equal(s.genForm.last_frame_asset_id,8)
  assert.equal(s.genForm.generate_audio,true)
  assert.equal(s.genForm.extra_notes,'保留光线')
})
