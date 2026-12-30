<!--
  ArticleImageView —— RichArticleEditor 里 image 节点的可视化 NodeView。

  两态:
    1) src 以 inline:// 开头 = AI 正文插图占位符(后端 worker 异步生图替换),
       渲染成「生成中」占位卡(与只读详情页 preprocessInlinePlaceholders 同款观感),
       而不是 broken image。序列化时该 image 节点仍输出 ![alt](inline://N),保真不丢。
    2) 普通图 = 内联渲染真实图片 + 悬浮工具条(替换 / 删除);为行内节点(inline:true),
       继承 @tiptap/extension-image 默认的 draggable=true,可在文中拖拽换位。

  「替换」走 extension.options.uploadImage(file) 上传后回填 src;「删除」调 deleteNode。
  注意:markdown ![](url) 无尺寸语义,故本视图不做可持久化的缩放(尺寸改了也存不进 content_md,
  且 <img width> 原始 HTML 会破坏自媒体发布器的图片提取)。响应式 max-width:100% 自适应即可。
-->
<template>
  <node-view-wrapper
    as="span"
    class="rae-img"
    :class="{ 'rae-img--pending': isPending, 'rae-img--selected': selected }"
    contenteditable="false"
  >
    <div v-if="isPending" class="rae-img-pending" contenteditable="false">
      <div class="rae-img-pending__spinner" />
      <div class="rae-img-pending__text">AI 正在生成插图{{ altText ? ' · ' + altText : '' }}</div>
      <div class="rae-img-pending__hint">完成后会自动替换,无需手动刷新</div>
    </div>
    <div v-else class="rae-img__frame" contenteditable="false">
      <img :src="node.attrs.src" :alt="altText" draggable="false" />
      <div class="rae-img__bar">
        <button type="button" title="替换为新图片" @mousedown.prevent @click="onReplace">替换</button>
        <button type="button" title="删除这张图片" @mousedown.prevent @click="deleteNode">删除</button>
      </div>
      <input ref="fileRef" type="file" accept="image/*" hidden @change="onFile" />
    </div>
  </node-view-wrapper>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { NodeViewWrapper, nodeViewProps } from '@tiptap/vue-3'

const props = defineProps(nodeViewProps)

const fileRef = ref<HTMLInputElement | null>(null)
const altText = computed(() => String(props.node.attrs.alt || ''))
const isPending = computed(() => String(props.node.attrs.src || '').startsWith('inline://'))

function onReplace() {
  fileRef.value?.click()
}

async function onFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 允许再次选同一文件
  if (!file) return
  const upload = (props.extension.options as { uploadImage?: (f: File) => Promise<string> }).uploadImage
  if (!upload) return
  try {
    const url = await upload(file)
    if (url) props.updateAttributes({ src: url })
  } catch {
    /* 上传失败由 upload 内部提示;此处静默,保留原图 */
  }
}
</script>

<style scoped>
/* image 节点为 inline(inline:true),故包裹用 inline-block;落在独立段落里即独占一行。 */
.rae-img {
  display: inline-block;
  max-width: 100%;
  vertical-align: top;
}
.rae-img__frame {
  position: relative;
  display: inline-block;
  max-width: 100%;
  line-height: 0;
}
.rae-img__frame img {
  max-width: 100%;
  height: auto;
  border-radius: 8px;
  display: block;
}
.rae-img--selected .rae-img__frame img {
  outline: 2px solid #3b82f6;
  outline-offset: 2px;
}
.rae-img__bar {
  position: absolute;
  top: 8px;
  right: 8px;
  display: none;
  gap: 6px;
}
.rae-img__frame:hover .rae-img__bar {
  display: flex;
}
.rae-img__bar button {
  font-size: 12px;
  line-height: 1;
  padding: 5px 10px;
  border: 0;
  border-radius: 6px;
  background: rgba(15, 23, 42, 0.72);
  color: #fff;
  cursor: pointer;
}
.rae-img__bar button:hover {
  background: rgba(15, 23, 42, 0.9);
}
/* AI 生成中占位卡:与只读详情页观感一致 */
.rae-img-pending {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 28px 16px;
  border: 1px dashed var(--g-border);
  border-radius: 10px;
  background: var(--g-bg-subtle);
  color: var(--g-text-3);
  text-align: center;
}
.rae-img-pending__spinner {
  width: 22px;
  height: 22px;
  border: 3px solid var(--g-border-light);
  border-top-color: var(--g-primary);
  border-radius: 50%;
  animation: rae-spin 0.8s linear infinite;
}
.rae-img-pending__text {
  font-size: 14px;
  font-weight: 600;
  color: #475569;
}
.rae-img-pending__hint {
  font-size: 12px;
}
@keyframes rae-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
