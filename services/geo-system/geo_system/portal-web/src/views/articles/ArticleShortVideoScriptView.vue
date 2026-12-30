<template>
  <a-spin :spinning="loading">
    <div v-if="script && article" class="conversion-script-page page-wrap">
      <a-page-header :title="script.title || script.template_name" @back="router.push({ name: 'articles' })">
        <template #tags>
          <a-tag :color="isShortVideo ? 'purple' : isXiaohongshu ? 'red' : 'blue'">{{ contentTypeLabel }}</a-tag>
        </template>
        <template #extra>
          <a-button type="primary" @click="openEditor">编辑</a-button>
        </template>
        <a-descriptions :column="{ xs: 1, sm: 2, xl: 4 }" size="small">
          <a-descriptions-item label="来源文章">
            <router-link :to="{ name: 'article-detail', params: { id: article.id } }">
              {{ article.title }}
            </router-link>
          </a-descriptions-item>
          <a-descriptions-item label="文案模板">{{ script.template_name }}</a-descriptions-item>
          <a-descriptions-item label="生成时间">{{ formatTime(script.generated_at || script.created_at) }}</a-descriptions-item>
          <a-descriptions-item label="最后修改">{{ formatTime(script.updated_at) }}</a-descriptions-item>
        </a-descriptions>
      </a-page-header>

      <a-row :gutter="16">
        <a-col :xs="24" :lg="16">
          <a-card>
            <template #title>
              <span>{{ bodyLabel }}</span>
              <a-tag color="default" :bordered="false" class="word-count">{{ bodyWordCount }} 字</a-tag>
            </template>
            <template #extra>
              <a-button type="link" size="small" @click="copyText(script.body, bodyLabel)">复制</a-button>
            </template>
            <div class="script-body">{{ script.body }}</div>
          </a-card>
        </a-col>
        <a-col :xs="24" :lg="8">
          <a-card class="mb-3">
            <template #title>{{ titleLabel }}</template>
            <template #extra>
              <a-button type="link" size="small" @click="copyText(script.title, titleLabel)">复制</a-button>
            </template>
            <div class="title-text">{{ script.title }}</div>
          </a-card>
          <a-card class="mb-3">
            <template #title>{{ tagsLabel }}</template>
            <template #extra>
              <a-button type="link" size="small" @click="copyText(script.tags.join(' '), tagsLabel)">复制</a-button>
            </template>
            <div class="tag-list">
              <a-tag
                v-for="tag in script.tags"
                :key="tag"
                color="blue"
                class="copyable-tag"
                title="双击复制"
                @dblclick.stop.prevent="copyText(tag, '标签')"
              >
                {{ tag }}
              </a-tag>
            </div>
          </a-card>
          <a-card v-if="!isXiaohongshu">
            <template #title>描述</template>
            <template #extra>
              <a-button type="link" size="small" @click="copyText(script.description, '描述')">复制</a-button>
            </template>
            <p class="description-text">{{ script.description }}</p>
            <div class="description-count">{{ descriptionWordCount }} 字</div>
          </a-card>
        </a-col>
      </a-row>

      <a-modal
        v-model:open="editorOpen"
        title="编辑转换文案"
        width="980px"
        ok-text="保存"
        :confirm-loading="saving"
        :body-style="{ padding: '16px 20px' }"
        @ok="save"
      >
        <a-alert
          type="info"
          show-icon
          class="edit-template-tip"
          message="当前模板不可修改"
          :description="`本文使用“${script.template_name}”生成，编辑仅修改文案内容。`"
        />
        <a-form layout="vertical">
          <a-form-item :label="titleLabel">
            <a-input v-model:value="editForm.title" :maxlength="200" show-count />
          </a-form-item>
          <a-form-item :label="tagsLabel">
            <a-select
              v-model:value="editForm.tags"
              mode="tags"
              style="width: 100%"
              placeholder="输入标签后按回车"
              :token-separators="[',', '，']"
              @change="onTagsChange"
            />
            <div class="field-hint">标签会自动补充 # 前缀并去重。</div>
          </a-form-item>
          <a-form-item v-if="!isXiaohongshu" label="描述">
            <a-textarea v-model:value="editForm.description" :rows="3" :maxlength="500" show-count />
          </a-form-item>
          <a-form-item :label="bodyLabel">
            <a-textarea v-model:value="editForm.body" :rows="24" show-count />
          </a-form-item>
        </a-form>
      </a-modal>
    </div>
  </a-spin>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { useRoute, useRouter } from 'vue-router'
import { formatDateTime } from '@/utils/dateTime'
import {
  articlesApi,
  type Article,
  type ArticleShortVideoScript,
} from '@/api/articles'

const route = useRoute()
const router = useRouter()
const articleId = computed(() => Number(route.params.id))
const article = ref<Article | null>(null)
const script = ref<ArticleShortVideoScript | null>(null)
const loading = ref(false)
const editorOpen = ref(false)
const saving = ref(false)
const editForm = reactive({ title: '', tags: [] as string[], description: '', body: '' })

const isShortVideo = computed(() => (script.value?.content_type || 'short_video') === 'short_video')
const isXiaohongshu = computed(() => script.value?.content_type === 'xiaohongshu')
const contentTypeLabel = computed(() => isShortVideo.value ? '短视频' : isXiaohongshu.value ? '小红书' : script.value?.content_type || '文案')
const bodyLabel = computed(() => isShortVideo.value ? '视频文案' : isXiaohongshu.value ? '正文笔记' : '正文')
const titleLabel = computed(() => isXiaohongshu.value ? '小红书标题' : '标题')
const tagsLabel = computed(() => isXiaohongshu.value ? '笔记标签' : '标签')
const bodyWordCount = computed(() => [...(script.value?.body || '').replace(/\s+/g, '')].length)
const descriptionWordCount = computed(() => [...(script.value?.description || '').replace(/\s+/g, '')].length)

const formatTime = (value?: string) => formatDateTime(value)

async function copyText(text: string, label: string) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
    } else {
      const el = document.createElement('textarea')
      el.value = text
      el.style.position = 'fixed'
      el.style.opacity = '0'
      document.body.appendChild(el)
      el.select()
      const copied = document.execCommand('copy')
      document.body.removeChild(el)
      if (!copied) throw new Error('copy rejected')
    }
    message.success(`${label}已复制`)
  } catch {
    message.error('复制失败，请手动复制')
  }
}

async function load() {
  loading.value = true
  try {
    const [articleResp, scriptResp] = await Promise.all([
      articlesApi.get(articleId.value),
      articlesApi.getShortVideoScript(articleId.value),
    ])
    article.value = articleResp.data
    script.value = scriptResp.data
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e.response?.data?.error || '转换文案加载失败')
    await router.replace({ name: 'articles' })
  } finally {
    loading.value = false
  }
}

function openEditor() {
  if (!script.value) return
  editForm.title = script.value.title
  editForm.tags = [...script.value.tags]
  editForm.description = script.value.description
  editForm.body = script.value.body
  editorOpen.value = true
}

function normalizeTag(tag: string): string {
  const value = tag.trim().replace(/^[#＃]+/, '').replace(/\s+/g, '')
  return value ? `#${value}` : ''
}

function onTagsChange(values: string[]) {
  editForm.tags = [...new Set(values.map(normalizeTag).filter(Boolean))]
}

async function save() {
  if (!script.value) return
  saving.value = true
  try {
    const { data } = await articlesApi.updateShortVideoScript(articleId.value, {
      title: editForm.title,
      tags: [...new Set(editForm.tags.map(normalizeTag).filter(Boolean))],
      description: !isXiaohongshu.value ? editForm.description : script.value.description,
      body: editForm.body,
    })
    script.value = data
    editorOpen.value = false
    message.success('转换文案已保存')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e.response?.data?.error || '保存失败，请重试')
  } finally {
    saving.value = false
  }
}

watch(() => route.params.id, () => void load())
onMounted(load)
</script>

<style scoped>
.conversion-script-page { min-width: 0; }
.word-count { margin-left: 8px; font-size: 11px; }
.title-text {
  color: var(--g-text-primary);
  font-size: 16px;
  font-weight: 600;
  line-height: 1.7;
  word-break: break-word;
}
.script-body {
  min-height: 420px;
  color: var(--g-text-primary);
  font-size: 16px;
  line-height: 1.95;
  white-space: pre-wrap;
  word-break: break-word;
}
.description-text {
  margin: 0;
  color: var(--g-text-primary);
  font-size: 15px;
  line-height: 1.8;
  white-space: pre-wrap;
}
.description-count { margin-top: 12px; color: var(--g-text-tertiary); font-size: 12px; text-align: right; }
.edit-template-tip { margin-bottom: 16px; }
.field-hint { margin-top: 6px; color: var(--g-text-tertiary); font-size: 12px; line-height: 1.5; }
.tag-list { display: flex; flex-wrap: wrap; gap: 8px; }
.tag-list :deep(.ant-tag) { margin: 0; }
.tag-list :deep(.copyable-tag) { cursor: copy; user-select: none; }
@media (max-width: 991px) {
  .script-body { min-height: 280px; }
}
</style>
