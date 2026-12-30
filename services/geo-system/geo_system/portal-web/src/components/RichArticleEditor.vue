<!--
  RichArticleEditor —— 文章正文「所见即所得」编辑器(TipTap v2 + tiptap-markdown)。

  设计要点(务必保持):
  1) content_md 仍是真源:本组件 v-model 进出的都是 markdown 字符串。
     - 载入:把 markdown 解析成可视化文档(图片内联渲染、标题/列表/引用所见即所得)。
     - 产出:editor.storage.markdown.getMarkdown() 序列化回 markdown。
     后端 enforceTitleHeading / sanitizeContacts / 外发行内样式注入 / 各发布器仍吃 markdown,管线零改。
  2) 不在「初始化」和「外部回填」时 emit:否则父级 editForm.content_md 会因序列化归一化与
     article.content_md 产生差异,导致「AI 智能配图」之类的『未保存改动』判断误报。只有用户真实编辑才 emit。
  3) inline://N 占位符:作为 image 节点的特殊 src 原样保真往返(NodeView 渲染成「生成中」卡)。
  4) 图片尺寸不持久化:markdown ![](url) 无尺寸语义,且 <img width> 原始 HTML 会破坏自媒体图片提取,
     故只做内联渲染 + 拖拽换位 + 粘贴/拖入上传 + 替换/删除,不做可保存的缩放。
-->
<template>
  <div class="rae">
    <div class="rae__toolbar">
      <button type="button" :class="btn('heading', { level: 1 })" title="一级标题" @click="run(c => c.toggleHeading({ level: 1 }))">H1</button>
      <button type="button" :class="btn('heading', { level: 2 })" title="二级标题" @click="run(c => c.toggleHeading({ level: 2 }))">H2</button>
      <button type="button" :class="btn('heading', { level: 3 })" title="三级标题" @click="run(c => c.toggleHeading({ level: 3 }))">H3</button>
      <span class="rae__sep" />
      <button type="button" :class="btn('bold')" title="加粗" @click="run(c => c.toggleBold())"><b>B</b></button>
      <button type="button" :class="btn('italic')" title="斜体" @click="run(c => c.toggleItalic())"><i>I</i></button>
      <button type="button" :class="btn('strike')" title="删除线" @click="run(c => c.toggleStrike())"><s>S</s></button>
      <span class="rae__sep" />
      <button type="button" :class="btn('bulletList')" title="无序列表" @click="run(c => c.toggleBulletList())">• 列表</button>
      <button type="button" :class="btn('orderedList')" title="有序列表" @click="run(c => c.toggleOrderedList())">1. 列表</button>
      <button type="button" :class="btn('blockquote')" title="引用" @click="run(c => c.toggleBlockquote())">❝ 引用</button>
      <span class="rae__sep" />
      <button type="button" :class="btn('link')" title="链接" @click="onLink">🔗 链接</button>
      <button type="button" class="rae__btn" title="撤销" :disabled="!editor?.can().undo()" @click="run(c => c.undo())">↶</button>
      <button type="button" class="rae__btn" title="重做" :disabled="!editor?.can().redo()" @click="run(c => c.redo())">↷</button>
      <span class="rae__hint">支持拖入图片 / 粘贴图片(Ctrl+V)自动上传到光标处</span>
    </div>
    <editor-content class="rae__body" :editor="editor" />
  </div>
</template>

<script setup lang="ts">
import { watch } from 'vue'
import { useEditor, EditorContent, VueNodeViewRenderer, type ChainedCommands } from '@tiptap/vue-3'
import StarterKit from '@tiptap/starter-kit'
import Image, { type ImageOptions } from '@tiptap/extension-image'
import Link from '@tiptap/extension-link'
import Placeholder from '@tiptap/extension-placeholder'
import Table from '@tiptap/extension-table'
import TableRow from '@tiptap/extension-table-row'
import TableHeader from '@tiptap/extension-table-header'
import TableCell from '@tiptap/extension-table-cell'
import TaskList from '@tiptap/extension-task-list'
import TaskItem from '@tiptap/extension-task-item'
import { Markdown } from 'tiptap-markdown'
import ArticleImageView from './ArticleImageView.vue'

const props = withDefaults(
  defineProps<{
    modelValue: string
    // 上传一张图片,返回可访问 URL(失败应自行提示并 throw / 返回空串)。拖入/粘贴/替换都走它。
    uploadImage: (file: File) => Promise<string>
    placeholder?: string
  }>(),
  { placeholder: '在这里像写文档一样编辑正文:输入文字、插入标题与列表,直接把图片拖进来或粘贴进来…' },
)

const emit = defineEmits<{ (e: 'update:modelValue', v: string): void }>()

function stripExt(name: string): string {
  return (name || '配图').replace(/\.[^.]+$/, '').replace(/[[\]]/g, '')
}

// 串行上传并插入多张图(拖入/粘贴共用)。串行是为了:每张插入后把落点推进到刚插入之后,
// 保证多图相对顺序与选择/拖入顺序一致(并发 forEach 会因 resolve 时序乱序、且共用同一固定 pos 互相顶开)。
// 单张 upload 失败静默跳过(uploadImage 内部已对失败做提示)。
async function uploadAndInsertImages(files: File[], startPos: number | null) {
  let at = startPos
  for (const file of files) {
    let url = ''
    try {
      url = await props.uploadImage(file)
    } catch {
      continue
    }
    const e = editor.value
    if (!url || !e) continue
    const size = e.state.doc.content.size
    const insertAt = at !== null && at >= 0 && at <= size ? at : size
    e.chain().insertContentAt(insertAt, { type: 'image', attrs: { src: url, alt: stripExt(file.name) } }).run()
    at = e.state.selection.to // 推进到刚插入之后
  }
}

// 自定义 image 扩展:挂 uploadImage 选项(供 NodeView 的「替换」用)+ Vue 可视化 NodeView。
type RichImageOptions = ImageOptions & { uploadImage?: (file: File) => Promise<string> }
const RichImage = Image.extend<RichImageOptions>({
  addOptions() {
    return { ...(this.parent?.() as ImageOptions), uploadImage: undefined }
  },
  addNodeView() {
    return VueNodeViewRenderer(ArticleImageView)
  },
})

// lastSynced:记录「编辑器内容与父级 modelValue 已一致」的那个 markdown 串。
// - 编辑器 onUpdate 产出 md → 记下并 emit;父级回流回来的同一个串就不再 setContent(防回环/光标跳动)。
// - 外部(load / AI 智能配图 reload)改了 modelValue 且不等于它 → setContent 重载文档,且不触发 emit。
let lastSynced = props.modelValue || ''

// pendingInsertPos:AI 单张异步生图的目标落点(ProseMirror 位置)。提交时记下,完成后插回。
// 关键:它随后续每个改文档的事务被 transaction.mapping 映射(见 onTransaction),所以用户在等待
// 期(1-3 分钟)继续编辑也不会让落点漂移——这才是真正的「防漂移」。null = 当前无在途任务。
let pendingInsertPos: number | null = null

const editor = useEditor({
  content: props.modelValue || '',
  extensions: [
    // 标题 1-6 级全注册:只读页 marked 与后端 normalizeHeadings 都支持 h1-h6,若只到 4 级,
    // content_md 里的 ##### / ###### 会在开编辑器+保存后被静默降级成普通段落(结构永久丢失)。
    StarterKit.configure({ heading: { levels: [1, 2, 3, 4, 5, 6] } }),
    Link.configure({ openOnClick: false, autolink: false, HTMLAttributes: { rel: 'nofollow', target: '_blank' } }),
    // inline:true 是经无头往返测试确定的:块级图片会丢失与后文之间的空行(序列化按 inline 走),
    // 行内图片落在独立段落里则能原样保真往返(含 inline://N 占位符)。
    RichImage.configure({ inline: true, uploadImage: props.uploadImage }),
    // Table 全家桶:文章正文可能含 AI 生成的 GFM 表格;不注册 Table 节点时,开编辑器再保存会把
    // 表格摧毁成拼接文本(数据丢失)。注册后表格原样保真往返。
    Table.configure({ resizable: false }),
    TableRow,
    TableHeader,
    TableCell,
    // TaskList/TaskItem:正文可能含 GFM 任务列表「- [ ] / - [x]」;不注册则开编辑器+保存会退化成
    // 转义文本「- \[ \]」,与只读页 marked 渲染的复选框不一致。注册后原样保真往返。
    TaskList,
    TaskItem.configure({ nested: true }),
    Placeholder.configure({ placeholder: props.placeholder }),
    // breaks:true 对齐只读详情页 marked({breaks:true}),保留单换行折行语义。
    // 注意 html:true 仅作用于 markdown-it 的「解析」;「序列化」时 ProseMirror 只保留 schema 可表达的
    // 节点——危险标签(script/onerror/javascript:)被剥(安全收益),但合法的原始 HTML(div/iframe/
    // figure 等)也会被丢弃。content_md 以 markdown 为真源、原始 HTML 罕见,作为已知限制接受。
    Markdown.configure({ html: true, breaks: true, linkify: false, transformPastedText: false, transformCopiedText: false }),
  ],
  editorProps: {
    attributes: { class: 'rae-prose' },
    handlePaste: (view, event) => {
      const files = event.clipboardData?.files
      const imgs = files ? Array.from(files).filter(f => f.type.startsWith('image/')) : []
      if (!imgs.length) return false
      event.preventDefault()
      void uploadAndInsertImages(imgs, view.state.selection.to)
      return true
    },
    handleDrop: (view, event) => {
      const dt = event.dataTransfer
      const imgs = dt?.files ? Array.from(dt.files).filter(f => f.type.startsWith('image/')) : []
      if (!imgs.length) return false
      event.preventDefault()
      const coords = view.posAtCoords({ left: (event as DragEvent).clientX, top: (event as DragEvent).clientY })
      void uploadAndInsertImages(imgs, coords?.pos ?? view.state.selection.to)
      return true
    },
  },
  onUpdate: ({ editor: ed }) => {
    const md = (ed.storage.markdown as { getMarkdown: () => string }).getMarkdown()
    lastSynced = md
    emit('update:modelValue', md)
  },
  // 把在途的 AI 插图落点随每个改文档的事务映射,使其跟手不漂移。
  onTransaction: ({ transaction }) => {
    if (pendingInsertPos !== null && transaction.docChanged) {
      pendingInsertPos = transaction.mapping.map(pendingInsertPos)
    }
  },
})

// 外部回填(父级 load/reload):仅当与编辑器当前已同步内容不同才重载,且不触发 onUpdate(emitUpdate=false)。
watch(
  () => props.modelValue,
  (val) => {
    const next = val || ''
    if (next === lastSynced) return
    const e = editor.value
    if (!e) return
    lastSynced = next
    e.commands.setContent(next, false)
  },
)

// 编辑器销毁交给 @tiptap/vue-3 useEditor 自带的 onBeforeUnmount 清理,无需手动再 destroy(避免双重 destroy)。

// ── 工具栏辅助 ──────────────────────────────────────────────────────────────
function run(fn: (c: ChainedCommands) => ChainedCommands) {
  const e = editor.value
  if (!e) return
  fn(e.chain().focus()).run()
}
function btn(name: string, attrs?: Record<string, unknown>) {
  return ['rae__btn', editor.value?.isActive(name, attrs) ? 'rae__btn--active' : '']
}
function onLink() {
  const e = editor.value
  if (!e) return
  const prev = (e.getAttributes('link').href as string) || ''
  const url = window.prompt('链接地址(留空则取消链接):', prev)
  if (url === null) return
  if (url === '') {
    e.chain().focus().extendMarkRange('link').unsetLink().run()
    return
  }
  e.chain().focus().extendMarkRange('link').setLink({ href: url }).run()
}

// ── 对外能力(父级图库 / AI 插图按钮调用) ─────────────────────────────────────
defineExpose({
  // 在当前光标处插入一张图片(图库选图 / 上传并插入)。
  insertImage(src: string, alt = '') {
    editor.value?.chain().focus().insertContent({ type: 'image', attrs: { src, alt } }).run()
  },
  // AI 异步生图:提交时记下落点(此后随事务自动映射,见 onTransaction)。
  markPendingInsert() {
    const e = editor.value
    pendingInsertPos = e ? e.state.selection.to : null
  },
  // AI 生图完成:把图插到(已映射的)落点;越界落文末。返回是否真的插入了(编辑器不在则 false,
  // 父级据此决定提示文案,避免"已插入"假成功)。
  commitPendingImage(src: string, alt = ''): boolean {
    const e = editor.value
    if (!e) {
      pendingInsertPos = null
      return false
    }
    const size = e.state.doc.content.size
    const at = pendingInsertPos !== null && pendingInsertPos >= 0 && pendingInsertPos <= size ? pendingInsertPos : size
    e.chain().insertContentAt(at, { type: 'image', attrs: { src, alt } }).run()
    pendingInsertPos = null
    return true
  },
  // 放弃在途落点(切换文章 / 任务失败时调,避免脏落点污染下一次插入)。
  cancelPendingInsert() {
    pendingInsertPos = null
  },
  focus() {
    editor.value?.chain().focus().run()
  },
})
</script>

<style scoped>
.rae {
  border: 1px solid var(--g-border);
  border-radius: 8px;
  overflow: hidden;
  background: var(--g-bg-card);
}
.rae__toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  padding: 8px 10px;
  border-bottom: 1px solid var(--g-border-light);
  background: var(--g-bg-subtle);
}
.rae__btn {
  min-width: 30px;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--g-border);
  border-radius: 6px;
  background: var(--g-bg-control);
  color: var(--g-text-2);
  font-size: 13px;
  line-height: 1;
  cursor: pointer;
}
.rae__btn:hover {
  border-color: var(--g-primary);
  color: var(--g-primary);
}
.rae__btn--active {
  background: var(--g-primary-bg-2);
  border-color: var(--g-primary);
  color: var(--g-primary-hover);
}
.rae__btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
.rae__sep {
  width: 1px;
  height: 18px;
  background: var(--g-border);
  margin: 0 4px;
}
.rae__hint {
  margin-left: auto;
  font-size: 12px;
  color: var(--g-text-4);
}
.rae__body {
  max-height: 56vh;
  overflow-y: auto;
}
/* ProseMirror 编辑区排版:与只读详情页 .md-rendered 观感对齐 */
.rae__body :deep(.rae-prose) {
  min-height: 280px;
  padding: 14px 18px;
  outline: none;
  font-size: 15px;
  line-height: 1.8;
  color: var(--g-text-1);
}
.rae__body :deep(.rae-prose:focus) {
  outline: none;
}
.rae__body :deep(h1) { font-size: 26px; font-weight: 700; margin: 0.8em 0 0.5em; }
.rae__body :deep(h2) { font-size: 21px; font-weight: 600; margin: 1.2em 0 0.4em; }
.rae__body :deep(h3) { font-size: 17px; font-weight: 600; margin: 1em 0 0.3em; }
.rae__body :deep(h4) { font-size: 15px; font-weight: 600; margin: 1em 0 0.3em; }
.rae__body :deep(p) { margin: 0.6em 0; }
.rae__body :deep(ul),
.rae__body :deep(ol) { padding-left: 24px; margin: 0.6em 0; }
.rae__body :deep(li) { margin: 0.2em 0; }
.rae__body :deep(blockquote) {
  border-left: 3px solid var(--g-border-strong);
  padding: 2px 12px;
  color: var(--g-text-3);
  margin: 0.8em 0;
  background: var(--g-bg-subtle);
  border-radius: 0 6px 6px 0;
}
.rae__body :deep(a) { color: var(--g-primary); text-decoration: underline; }
.rae__body :deep(code) {
  background: var(--g-bg-subtle);
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 0.92em;
}
.rae__body :deep(pre) {
  background: var(--g-bg-sunken);
  padding: 10px 12px;
  border-radius: 8px;
  overflow-x: auto;
}
.rae__body :deep(pre code) { background: transparent; padding: 0; }
.rae__body :deep(hr) { border: none; border-top: 1px solid var(--g-border); margin: 1.2em 0; }
.rae__body :deep(table) {
  border-collapse: collapse;
  margin: 0.8em 0;
  width: auto;
  max-width: 100%;
}
.rae__body :deep(th),
.rae__body :deep(td) {
  border: 1px solid var(--g-border);
  padding: 6px 12px;
  text-align: left;
  vertical-align: top;
}
.rae__body :deep(th) { background: var(--g-bg-subtle); font-weight: 600; }
/* Placeholder(空文档) */
.rae__body :deep(p.is-editor-empty:first-child::before) {
  content: attr(data-placeholder);
  float: left;
  height: 0;
  color: var(--g-text-4);
  pointer-events: none;
}
@media (max-width: 480px) {
  .rae__toolbar { padding: 8px; }
  .rae__hint { width: 100%; margin-left: 0; }
  .rae__body :deep(.rae-prose) { min-height: 240px; padding: 12px; font-size: 14px; }
}
</style>
