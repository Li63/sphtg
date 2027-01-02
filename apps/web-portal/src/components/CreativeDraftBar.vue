<template>
 <div class="draft-bar"><button class="btn" :disabled="saving || conflict" @click="saveDraft(false)">{{ saving?'保存中…':'保存草稿' }}</button><button class="btn btn-sm" @click="loadDrafts">恢复草稿</button><span role="status">{{ status }}</span><span v-if="error" class="draft-error" role="alert">{{ error }}</span>
 <div v-if="showDrafts" class="draft-list"><strong>已保存的草稿</strong><button class="btn btn-sm" @click="showDrafts=false">关闭</button><p v-if="!drafts.length">暂无草稿，填写内容后可保存。</p><div v-for="item in drafts" :key="item.id"><button class="btn" @click="restore(item)">{{ item.title || '未命名创作' }} · v{{ item.version }}</button><button class="btn btn-sm" @click="remove(item)">删除</button></div><p v-if="conflict">恢复其他版本会替换当前表单。请先复制保留本地内容。</p></div>
 </div>
</template>
<script lang="ts">
type DraftReceipt={id:number|null;version:number;conflict:boolean;error:string}
// Weak form identity keeps a closed drawer's tail available to that same form
// on remount, without sharing draft identities between creative sessions.
export const draftTailSaves=new WeakMap<object,{
  snapshot:string;initialId:number|null;initialVersion:number;done:Promise<DraftReceipt>
}>()
</script>
<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '@/api/client'
const props=defineProps<{entry:string;appCode:string;title:string;form:Record<string,any>;existingId?:number|null;existingVersion?:number}>()
const emit=defineEmits(['restore','saved'])
const draftId=ref<number|null>(props.existingId??null),version=ref(props.existingVersion??0),conflict=ref(false),error=ref(''),saving=ref(false),status=ref('')
const drafts=ref<any[]>([]),showDrafts=ref(false)
let timer:ReturnType<typeof setTimeout>|undefined, revision=0, restoring=false, queued=false
// Retained by the in-flight promise after Vue disposes the component. Never read
// the parent's next drawer/form while draining this session's final save.
let closingSnapshot:{form:Record<string,any>;title:string;entry:string;appCode:string}|null=null
function snapshot(){return closingSnapshot??{form:JSON.parse(JSON.stringify(props.form)),title:props.title,entry:props.entry,appCode:props.appCode}}
let cleanSnapshot=snapshot()
const previousTail=draftTailSaves.get(props.form)
let pendingResume=previousTail && previousTail.initialId===(props.existingId??null)
  && previousTail.initialVersion===(props.existingVersion??0) && previousTail.snapshot===JSON.stringify(cleanSnapshot)
  ? previousTail.done : null
let finishClosing:((receipt:DraftReceipt)=>void)|undefined
function receipt():DraftReceipt{return {id:draftId.value,version:version.value,conflict:conflict.value,error:error.value}}
async function resumeDraft(){
  const pending=pendingResume,current=revision
  if(!pending)return
  const result=await pending
  if(pendingResume!==pending || current!==revision)return
  pendingResume=null
  draftId.value=result.id;version.value=result.version;conflict.value=result.conflict;error.value=result.error
  if(!closingSnapshot)emit('saved',result)
}
onMounted(()=>void resumeDraft())
async function saveDraft(automatic=false) {
  if (conflict.value) return
  if (saving.value) { queued=true; return }
  saving.value=true; error.value=''
  const current=revision
  try {
    if(pendingResume)await resumeDraft()
    while(current===revision && !conflict.value){
      queued=false
      const saved=snapshot(),{form,title,entry,appCode}=saved
      if (automatic && !draftId.value && !form.prompt?.trim() && !title?.trim()) return
      const result=await api.post('/api/v1/merchant/creative/drafts', {
        id:draftId.value, version:version.value, entry, app_code:appCode, title, form_json:form,
      })
      if(current!==revision)return
      draftId.value=result.id;version.value=result.version;cleanSnapshot=saved
      status.value=automatic?'已自动保存':'草稿已保存'
      if(!closingSnapshot)emit('saved',result)
      if(!queued && JSON.stringify(saved)===JSON.stringify(snapshot()))break
      if(timer)clearTimeout(timer)
      automatic=true
    }
  } catch(e:any) {
    if(current!==revision)return
    conflict.value=e.status===409 || e.code===40009 || e.code===40900
    error.value=e.message || '草稿保存失败，本地内容仍保留'
  } finally {
    saving.value=false
    if(closingSnapshot){
      if(current!==revision && !conflict.value)await saveDraft(true)
      else {revision++;finishClosing?.(receipt())}
    }
  }
}
async function loadDrafts(){showDrafts.value=true;try{const result=await api.get('/api/v1/merchant/creative/drafts',{entry:props.entry,app_code:props.appCode});drafts.value=result.items||[]}catch(e:any){error.value=e.message||'草稿读取失败'}}
function restore(item:any){revision++;pendingResume=null;if(timer)clearTimeout(timer);restoring=true;draftId.value=item.id;version.value=item.version;conflict.value=false;error.value='';emit('restore',JSON.parse(JSON.stringify(item.form_json)));emit('saved',item);showDrafts.value=false;status.value='已恢复草稿';queueRestoreEnd()}
function queueRestoreEnd(){setTimeout(()=>{restoring=false},0)}
async function remove(item:any){try{await api.delete('/api/v1/merchant/creative/drafts/'+item.id);if(draftId.value===item.id){draftId.value=null;version.value=0;emit('saved',{id:null})}await loadDrafts()}catch(e:any){error.value=e.message||'删除失败'}}
watch(()=>JSON.stringify([props.title,props.form]),()=>{if(timer)clearTimeout(timer);if(restoring||conflict.value)return;status.value='有未保存的修改';timer=setTimeout(()=>void saveDraft(true),1000)})
watch(()=>props.existingId,value=>{if((value??null)===draftId.value)return;revision++;pendingResume=null;if(timer)clearTimeout(timer);draftId.value=value??null;version.value=props.existingVersion??0;conflict.value=false;error.value='';status.value=''})
watch(()=>[props.entry,props.appCode],()=>{revision++;pendingResume=null;if(timer)clearTimeout(timer);draftId.value=null;version.value=0;conflict.value=false;status.value='';error.value=''})
onBeforeUnmount(()=>{
  if(timer)clearTimeout(timer)
  closingSnapshot=snapshot()
  if(conflict.value || (!saving.value && !pendingResume && JSON.stringify(closingSnapshot)===JSON.stringify(cleanSnapshot)))return
  const done=new Promise<DraftReceipt>(resolve=>{finishClosing=resolve})
  draftTailSaves.set(props.form,{snapshot:JSON.stringify(closingSnapshot),initialId:props.existingId??null,
    initialVersion:props.existingVersion??0,done})
  // An active save owns the serial tail: accept its server version, then flush
  // the detached latest snapshot before invalidating this session's revision.
  if(!saving.value)void saveDraft(true)
})
</script>
<style scoped>
.draft-bar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;position:relative;font-size:12px;color:#66555e}.draft-error{color:#a52247}.draft-list{position:absolute;bottom:calc(100% + 12px);left:0;width:min(420px,80vw);background:white;box-shadow:0 12px 45px #31202c26;border:1px solid #eadfe4;border-radius:14px;padding:16px;max-height:50vh;overflow:auto;z-index:10}.draft-list>div{display:flex;gap:8px;margin-top:10px}.draft-list>div>.btn:first-child{flex:1;white-space:normal;text-align:left}
</style>
