<template>
  <div class="viewer-shell">
    <div v-if="!connected" class="viewer-overlay">{{error||'正在连接远程登录画面…'}}</div>
    <canvas ref="canvas" tabindex="0" :width="bufferW" :height="bufferH"
      @mousedown="mouseDown" @mouseup="mouseUp" @mousemove="mouseMove" @wheel.prevent="wheel"
      @keydown="keyDown" @keyup="keyUp" @paste="paste" @contextmenu.prevent />
    <div class="viewer-status"><a-tag :color="connected?'green':'default'">{{connected?'已连接':'未连接'}}</a-tag><span>{{deviceW}} × {{deviceH}}</span><span>点击画面后可输入账号、验证码并操作扫码确认</span></div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount,onMounted,ref,watch } from 'vue'
const props=defineProps<{wsUrl:string}>()
const canvas=ref<HTMLCanvasElement|null>(null),connected=ref(false),error=ref('')
const bufferW=ref(1280),bufferH=ref(720),deviceW=ref(1280),deviceH=ref(720)
let ws:WebSocket|null=null,lastMove=0
function send(value:any){if(ws?.readyState===WebSocket.OPEN)ws.send(JSON.stringify(value))}
function modifiers(e:MouseEvent|KeyboardEvent){return(e.altKey?1:0)|(e.ctrlKey?2:0)|(e.metaKey?4:0)|(e.shiftKey?8:0)}
function point(e:MouseEvent){const r=canvas.value!.getBoundingClientRect();return{x:(e.clientX-r.left)/r.width*deviceW.value,y:(e.clientY-r.top)/r.height*deviceH.value}}
function button(n:number){return n===1?'middle':n===2?'right':'left'}
function mouseDown(e:MouseEvent){e.preventDefault();canvas.value?.focus();send({type:'mouse',action:'down',...point(e),button:button(e.button),click_count:e.detail||1,modifiers:modifiers(e)})}
function mouseUp(e:MouseEvent){e.preventDefault();send({type:'mouse',action:'up',...point(e),button:button(e.button),modifiers:modifiers(e)})}
function mouseMove(e:MouseEvent){const now=performance.now();if(now-lastMove<16)return;lastMove=now;send({type:'mouse',action:'move',...point(e),button:'none',modifiers:modifiers(e)})}
function wheel(e:WheelEvent){send({type:'wheel',...point(e),delta_x:e.deltaX,delta_y:e.deltaY,modifiers:modifiers(e)})}
function keyDown(e:KeyboardEvent){if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='v')return;e.preventDefault();send({type:'key',action:'down',key:e.key,code:e.code,key_code:e.keyCode||0,text:e.key.length===1&&!e.ctrlKey&&!e.metaKey?e.key:'',modifiers:modifiers(e)})}
function keyUp(e:KeyboardEvent){if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='v')return;e.preventDefault();send({type:'key',action:'up',key:e.key,code:e.code,key_code:e.keyCode||0,modifiers:modifiers(e)})}
function paste(e:ClipboardEvent){e.preventDefault();const text=e.clipboardData?.getData('text')||'';if(text)send({type:'text',text})}
async function frame(msg:any){const c=canvas.value;if(!c)return;deviceW.value=msg.device_width||deviceW.value;deviceH.value=msg.device_height||deviceH.value;const img=new Image();img.src=`data:image/jpeg;base64,${msg.data}`;try{await img.decode()}catch{return}bufferW.value=img.naturalWidth||deviceW.value;bufferH.value=img.naturalHeight||deviceH.value;c.width=bufferW.value;c.height=bufferH.value;c.getContext('2d')?.drawImage(img,0,0,c.width,c.height)}
function connect(){ws?.close();connected.value=false;error.value='';if(!props.wsUrl)return;ws=new WebSocket(props.wsUrl);ws.onopen=()=>{connected.value=true;canvas.value?.focus()};ws.onmessage=e=>{try{const m=JSON.parse(e.data);if(m.type==='frame')void frame(m);else if(m.type==='clipboard'&&m.text)navigator.clipboard?.writeText(m.text)}catch{}};ws.onerror=()=>error.value='远程画面连接失败，请关闭后重新打开';ws.onclose=()=>connected.value=false}
watch(()=>props.wsUrl,connect);onMounted(connect);onBeforeUnmount(()=>ws?.close(1000))
</script>

<style scoped>
.viewer-shell{position:relative;background:#111;border-radius:10px;overflow:hidden}.viewer-shell canvas{display:block;width:100%;height:auto;min-height:420px;outline:none;cursor:crosshair}.viewer-shell canvas:focus{box-shadow:inset 0 0 0 2px #1677ff}.viewer-overlay{position:absolute;inset:0;z-index:2;display:grid;place-items:center;color:white;background:#0009}.viewer-status{display:flex;gap:12px;align-items:center;padding:8px 12px;background:#f4f6fa;color:#667085;font-size:12px}
</style>
