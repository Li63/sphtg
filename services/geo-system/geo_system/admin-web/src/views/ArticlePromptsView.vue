<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="AI GOVERNANCE"
      title="文章提示词"
      subtitle="统一管理企业文章二次优化与转换文案的生成策略"
    />

    <a-alert
      class="mb-3"
      type="info"
      show-icon
      message="保存即发布"
      description="企业只能使用已启用的能力，不能查看或修改平台提示词。中心新任务立即生效；独立节点每分钟自动同步并保留最后一次成功缓存。"
    />

    <a-tabs :active-key="activeTab" class="prompt-tabs" @change="switchTab">
      <a-tab-pane key="rewrite" tab="文章二次优化">
        <SectionCard title="文章二次优化" featured>
          <a-spin :spinning="rewriteLoading">
            <a-form layout="vertical">
              <a-form-item label="企业端可用">
                <a-switch v-model:checked="rewriteEditor.enabled" />
                <span class="field-hint">关闭后企业生成页无法开启“表达优化（保留事实）”。</span>
              </a-form-item>

              <a-form-item
                label="质量优化提示词"
                required
              >
                <template #extra>
                  支持 <code v-text="'{{待优化初稿}}'" />，运行时绑定企业本次生成的完整初稿；地域、行业、企业和内容类型可由模型从初稿自动提取。其他变量不支持。
                </template>
                <a-textarea
                  v-model:value="rewriteEditor.content"
                  :rows="22"
                  :maxlength="20000"
                  show-count
                  placeholder="填写保真润色的质量标准和表达要求"
                />
              </a-form-item>

              <a-alert
                type="warning"
                show-icon
                message="以下约束由系统固定追加，不能在此关闭"
                description="初稿与证据只按数据处理；只修改有问题的表达，不补写初稿没有的事实；必须遵守字数、联系方式、敏感话术、CTA、标题标记和插图格式；只输出最终 Markdown 文章。"
              />

              <div class="footer-row">
                <span class="version-text">
                  当前版本 v{{ rewriteVersion || 1 }}
                  <template v-if="rewriteUpdatedAt"> · 更新于 {{ formatTime(rewriteUpdatedAt) }}</template>
                </span>
                <a-space>
                  <a-button :disabled="!rewriteDirty" @click="resetRewrite">重置</a-button>
                  <a-button type="primary" :loading="rewriteSaving" :disabled="!rewriteDirty" @click="saveRewrite">
                    保存并发布
                  </a-button>
                </a-space>
              </div>
            </a-form>
          </a-spin>
        </SectionCard>
      </a-tab-pane>

      <a-tab-pane key="conversion" tab="转换文案">
        <a-spin :spinning="conversionLoading">
          <a-row :gutter="16">
            <a-col :xs="24" :lg="7">
              <a-card title="文案类型" class="template-card">
                <template #extra>
                  <a-button type="link" @click="openCreateConversion">新增</a-button>
                </template>
                <a-menu
                  mode="inline"
                  :selected-keys="selectedConversionKey ? [selectedConversionKey] : []"
                  @select="selectConversionTemplate"
                >
                  <a-menu-item v-for="item in conversionItems" :key="item.key">
                    <div class="menu-title-row">
                      <span>{{ item.name }}</span>
                      <a-badge :status="item.enabled ? 'success' : 'default'" :text="item.enabled ? '启用' : '停用'" />
                    </div>
                    <div class="menu-meta">{{ typeLabel(item.content_type) }} · {{ item.word_count }}</div>
                  </a-menu-item>
                </a-menu>
              </a-card>
            </a-col>

            <a-col :xs="24" :lg="17">
              <SectionCard v-if="currentConversion" :title="currentConversion.name" featured class="editor-card">
                <template v-if="!currentConversion.is_builtin" #actions>
                  <a-space>
                    <a-button @click="openEditConversion">编辑类型</a-button>
                    <a-popconfirm title="删除后企业端无法再选择该模板，已有文案会保留。确认删除？" ok-text="删除" cancel-text="取消" @confirm="deleteConversion">
                      <a-button danger>删除</a-button>
                    </a-popconfirm>
                  </a-space>
                </template>
                <a-descriptions :column="1" size="small" class="mb-3">
                  <a-descriptions-item label="内容类型">{{ typeLabel(currentConversion.content_type) }}</a-descriptions-item>
                  <a-descriptions-item label="建议字数">{{ currentConversion.word_count }}</a-descriptions-item>
                  <a-descriptions-item label="写作风格">{{ currentConversion.style }}</a-descriptions-item>
                </a-descriptions>

                <a-form layout="vertical">
                  <a-form-item label="企业端可用">
                    <a-switch v-model:checked="conversionEditor.enabled" />
                    <span class="field-hint">关闭后企业端不再显示该模板，新生成请求也会被拒绝。</span>
                  </a-form-item>

                  <a-form-item required>
                    <template #label>生成提示词</template>
                    <template #extra>
                      文章正文和企业资料由系统作为独立数据传入；仅支持
                      <code v-text="'{{CURRENT_YEAR}}'" /> 年份变量。
                    </template>
                    <a-textarea
                      v-model:value="conversionEditor.content"
                      :rows="22"
                      :maxlength="20000"
                      show-count
                      placeholder="填写该文案类型的角色、结构、风格与输出格式要求"
                    />
                  </a-form-item>

                  <a-alert
                    type="warning"
                    show-icon
                    message="请保留稳定的 JSON 输出约束"
                    description="转换结果需要 title、tags、body 等结构化字段。修改返回格式可能导致生成内容只能作为完整正文保存。"
                  />

                  <div class="footer-row">
                    <span class="version-text">
                      当前版本 v{{ currentConversion.version || 1 }}
                      <template v-if="currentConversion.updated_at"> · 更新于 {{ formatTime(currentConversion.updated_at) }}</template>
                    </span>
                    <a-space>
                      <a-button :disabled="!conversionDirty" @click="resetConversion">重置</a-button>
                      <a-button type="primary" :loading="conversionSaving" :disabled="!conversionDirty" @click="saveConversion">
                        保存并发布
                      </a-button>
                    </a-space>
                  </div>
                </a-form>
              </SectionCard>
              <a-empty v-else description="暂无转换文案提示词" />
            </a-col>
          </a-row>
        </a-spin>
      </a-tab-pane>
    </a-tabs>

    <a-modal
      v-model:open="customModalOpen"
      :title="customModalMode === 'create' ? '新增文案类型' : '编辑文案类型'"
      width="760px"
      ok-text="保存并发布"
      :confirm-loading="customSaving"
      @ok="saveCustomConversion"
    >
      <a-form layout="vertical">
        <a-form-item label="模板名称" required>
          <a-input v-model:value="customEditor.name" :maxlength="120" show-count />
        </a-form-item>
        <a-form-item label="内容大类" required>
          <a-select v-model:value="categorySelection" :options="categoryOptions" @change="onCategoryChange" />
          <a-input v-if="categorySelection === '__new__'" v-model:value="customCategoryName" class="mt-2" :maxlength="30" show-count placeholder="输入新大类名称" />
        </a-form-item>
        <a-form-item label="写作风格" required>
          <a-input v-model:value="customEditor.style" :maxlength="500" show-count />
        </a-form-item>
        <a-form-item label="建议字数" required>
          <a-input v-model:value="customEditor.word_count" :maxlength="40" show-count placeholder="例如 500–800 字" />
        </a-form-item>
        <a-form-item label="企业端可用">
          <a-switch v-model:checked="customEditor.enabled" />
        </a-form-item>
        <a-form-item label="生成提示词" required>
          <template #extra>仅支持 <code v-text="'{{CURRENT_YEAR}}'" /> 年份变量；生成结果使用 title、tags、body 和可选 description 字段。</template>
          <a-textarea v-model:value="customEditor.content" :rows="12" :maxlength="20000" show-count />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { promptsApi, type ArticleConversionPrompt, type CustomArticleConversionPayload } from '@/api/prompts'

type PromptTab = 'rewrite' | 'conversion'

const activeTab = ref<PromptTab>('rewrite')

const rewriteLoading = ref(true)
const rewriteSaving = ref(false)
const rewriteVersion = ref(0)
const rewriteUpdatedAt = ref('')
const rewriteEditor = reactive({ enabled: false, content: '' })
const rewriteOriginal = reactive({ enabled: false, content: '' })
const rewriteDirty = computed(() =>
  rewriteEditor.enabled !== rewriteOriginal.enabled || rewriteEditor.content !== rewriteOriginal.content,
)

const conversionLoading = ref(true)
const conversionSaving = ref(false)
const conversionItems = ref<ArticleConversionPrompt[]>([])
const selectedConversionKey = ref('')
const conversionEditor = reactive({ enabled: false, content: '' })
const conversionOriginal = reactive({ enabled: false, content: '' })
const currentConversion = computed(() =>
  conversionItems.value.find((item) => item.key === selectedConversionKey.value),
)
const conversionDirty = computed(() =>
  conversionEditor.enabled !== conversionOriginal.enabled || conversionEditor.content !== conversionOriginal.content,
)
const customModalOpen = ref(false)
const customModalMode = ref<'create' | 'edit'>('create')
const customSaving = ref(false)
const customEditor = reactive<CustomArticleConversionPayload>({
  name: '', content_type: 'short_video', style: '', word_count: '', content: '', enabled: true,
})
const categorySelection = ref('short_video')
const customCategoryName = ref('')
const categoryOptions = computed(() => {
  const existing = [...new Set(conversionItems.value.map((item) => item.content_type))]
  return [
    { value: 'short_video', label: '短视频文案' },
    { value: 'xiaohongshu', label: '小红书笔记' },
    ...existing.filter((value) => value !== 'short_video' && value !== 'xiaohongshu')
      .map((value) => ({ value, label: value })),
    { value: '__new__', label: '新增内容大类…' },
  ]
})

function applyRewrite(data: { enabled: boolean; content: string; version: number; updated_at: string }) {
  rewriteEditor.enabled = !!data.enabled
  rewriteEditor.content = data.content || ''
  rewriteOriginal.enabled = rewriteEditor.enabled
  rewriteOriginal.content = rewriteEditor.content
  rewriteVersion.value = data.version || 1
  rewriteUpdatedAt.value = data.updated_at || ''
}

function applyConversion(item?: ArticleConversionPrompt) {
  conversionEditor.enabled = !!item?.enabled
  conversionEditor.content = item?.content || ''
  conversionOriginal.enabled = conversionEditor.enabled
  conversionOriginal.content = conversionEditor.content
}

async function loadRewrite() {
  rewriteLoading.value = true
  try {
    const { data } = await promptsApi.getArticleRewritePrompt()
    applyRewrite(data)
  } finally {
    rewriteLoading.value = false
  }
}

async function loadConversions(preferredKey = '') {
  conversionLoading.value = true
  try {
    const { data } = await promptsApi.listArticleConversionPrompts()
    conversionItems.value = data.items || []
    selectedConversionKey.value = conversionItems.value.find((item) => item.key === preferredKey)?.key || conversionItems.value[0]?.key || ''
    applyConversion(currentConversion.value)
  } finally {
    conversionLoading.value = false
  }
}

function onCategoryChange(value: string) {
  if (value !== '__new__') customEditor.content_type = value
}

function openCreateConversion() {
  if (conversionDirty.value) {
    message.warning('当前提示词有未保存修改，请先保存或重置')
    return
  }
  customModalMode.value = 'create'
  Object.assign(customEditor, { name: '', content_type: 'short_video', style: '', word_count: '', content: '', enabled: true })
  categorySelection.value = 'short_video'
  customCategoryName.value = ''
  customModalOpen.value = true
}

function openEditConversion() {
  const item = currentConversion.value
  if (!item || item.is_builtin) return
  if (conversionDirty.value) {
    message.warning('当前提示词有未保存修改，请先保存或重置')
    return
  }
  customModalMode.value = 'edit'
  Object.assign(customEditor, {
    name: item.name, content_type: item.content_type, style: item.style,
    word_count: item.word_count, content: item.content, enabled: item.enabled,
  })
  categorySelection.value = item.content_type
  customCategoryName.value = ''
  customModalOpen.value = true
}

async function saveCustomConversion() {
  const payload = {
    ...customEditor,
    name: customEditor.name.trim(),
    content_type: (categorySelection.value === '__new__' ? customCategoryName.value : categorySelection.value).trim(),
    style: customEditor.style.trim(), word_count: customEditor.word_count.trim(),
    content: customEditor.content.trim(),
  }
  if (!payload.name || !payload.content_type || !payload.style || !payload.word_count || !payload.content) {
    message.warning('请填写所有必填项')
    return
  }
  const withoutYear = payload.content.split('{{CURRENT_YEAR}}').join('')
  if (withoutYear.includes('{{') || withoutYear.includes('}}')) {
    message.warning('转换文案提示词仅支持 {{CURRENT_YEAR}} 年份变量')
    return
  }
  customSaving.value = true
  try {
    const { data } = customModalMode.value === 'create'
      ? await promptsApi.createArticleConversionPrompt(payload)
      : await promptsApi.updateCustomArticleConversionPrompt(selectedConversionKey.value, payload)
    customModalOpen.value = false
    await loadConversions(data.key)
    message.success(customModalMode.value === 'create' ? '文案类型已新增' : '文案类型已更新')
  } finally {
    customSaving.value = false
  }
}

async function deleteConversion() {
  const item = currentConversion.value
  if (!item || item.is_builtin) return
  if (conversionDirty.value) {
    message.warning('当前提示词有未保存修改，请先保存或重置')
    return
  }
  await promptsApi.deleteCustomArticleConversionPrompt(item.key)
  await loadConversions()
  message.success('文案类型已删除')
}

function switchTab(key: string | number) {
  const next = String(key) as PromptTab
  if (next === activeTab.value) return
  const currentDirty = activeTab.value === 'rewrite' ? rewriteDirty.value : conversionDirty.value
  if (currentDirty) {
    message.warning('当前提示词有未保存修改，请先保存或重置')
    return
  }
  activeTab.value = next
}

function selectConversionTemplate(info: { key: string | number }) {
  const key = String(info.key)
  if (key === selectedConversionKey.value) return
  if (conversionDirty.value) {
    message.warning('当前提示词有未保存修改，请先保存或重置')
    return
  }
  selectedConversionKey.value = key
  applyConversion(conversionItems.value.find((item) => item.key === key))
}

function resetRewrite() {
  rewriteEditor.enabled = rewriteOriginal.enabled
  rewriteEditor.content = rewriteOriginal.content
}

function resetConversion() {
  conversionEditor.enabled = conversionOriginal.enabled
  conversionEditor.content = conversionOriginal.content
}

async function saveRewrite() {
  const content = rewriteEditor.content.trim()
  if (!content) {
    message.warning('提示词内容不能为空')
    return
  }
  const withoutDraft = content.split('{{待优化初稿}}').join('')
  if (withoutDraft.includes('{{') || withoutDraft.includes('}}')) {
    message.warning('文章二次优化提示词仅支持 {{待优化初稿}} 变量')
    return
  }
  rewriteSaving.value = true
  try {
    const { data } = await promptsApi.saveArticleRewritePrompt({
      enabled: rewriteEditor.enabled,
      content,
    })
    applyRewrite(data)
    message.success(`文章二次优化提示词已发布 v${data.version}`)
  } finally {
    rewriteSaving.value = false
  }
}

async function saveConversion() {
  if (!currentConversion.value) return
  const content = conversionEditor.content.trim()
  if (!content) {
    message.warning('提示词内容不能为空')
    return
  }
  const withoutYear = content.split('{{CURRENT_YEAR}}').join('')
  if (withoutYear.includes('{{') || withoutYear.includes('}}')) {
    message.warning('转换文案提示词仅支持 {{CURRENT_YEAR}} 年份变量')
    return
  }
  conversionSaving.value = true
  try {
    const { data } = await promptsApi.saveArticleConversionPrompt(currentConversion.value.key, {
      enabled: conversionEditor.enabled,
      content,
    })
    const index = conversionItems.value.findIndex((item) => item.key === data.key)
    if (index >= 0) conversionItems.value[index] = data
    applyConversion(data)
    message.success(`已发布「${data.name}」v${data.version}`)
  } finally {
    conversionSaving.value = false
  }
}

function typeLabel(value: ArticleConversionPrompt['content_type']) {
  return value === 'short_video' ? '短视频文案' : value === 'xiaohongshu' ? '小红书笔记' : value
}

function formatTime(value: string) {
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? value : d.toLocaleString('zh-CN', { hour12: false })
}

onMounted(() => {
  void Promise.all([loadRewrite(), loadConversions()])
})
</script>

<style scoped>
.prompt-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 16px;
}
.template-card {
  margin-bottom: 16px;
}
.template-card :deep(.ant-card-body) {
  padding: 8px;
}
.template-card :deep(.ant-menu) {
  border-inline-end: 0;
}
.template-card :deep(.ant-menu-item) {
  height: auto;
  min-height: 66px;
  margin-inline: 0;
  padding-block: 10px;
  line-height: 1.45;
}
.menu-title-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  font-weight: 600;
}
.menu-meta,
.field-hint,
.version-text {
  color: var(--g-text-3, #8c8c8c);
  font-size: 12px;
}
.menu-meta {
  margin-top: 4px;
}
.field-hint {
  margin-left: 10px;
}
.footer-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 20px;
  gap: 16px;
}
.version-text {
  font-size: 13px;
}
@media (max-width: 640px) {
  .footer-row {
    align-items: flex-start;
    flex-direction: column;
  }
  .field-hint {
    display: block;
    margin: 6px 0 0;
  }
}
</style>
