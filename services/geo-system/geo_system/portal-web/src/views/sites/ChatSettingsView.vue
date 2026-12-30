<template>
  <div class="page-wrap">
    <PageHeader eyebrow="05 官网与获客" title="AI 客服" subtitle="基于企业知识库的智能客服 · 自动识别意向并引导留资" />

    <!-- 未开通「立门面」:展示友好空态,不去拉受 StorefrontGate 保护的 /sites(否则 403) -->
    <a-result v-if="storefrontDisabled" status="info" title="「官网与获客」功能未开通"
      sub-title="请联系平台运营开通后再使用企业 AI 官网、文章集合、AI 客服与留资功能。">
      <template #icon>
        <i class="i-mdi-storefront-outline text-5xl text-gray-400"></i>
      </template>
    </a-result>

    <template v-else>
    <a-spin :spinning="loading">
      <a-row :gutter="16">
        <a-col :xs="24" :lg="14">
          <a-card title="客服配置" class="mb-3">
            <a-form layout="vertical" v-if="settings">
              <a-form-item label="启用 AI 客服">
                <a-switch :checked="settings.enabled === 1" @change="(v: boolean) => settings && (settings.enabled = v ? 1 : 0)" />
                <span class="text-xs text-gray-400 ml-2">关闭后站点不再显示 widget</span>
              </a-form-item>

              <a-form-item label="自动识别对话中的联系方式并入库">
                <a-switch :checked="settings.auto_capture_lead === 1" @change="(v: boolean) => settings && (settings.auto_capture_lead = v ? 1 : 0)" />
                <span class="text-xs text-gray-400 ml-2">开启后,访客在对话里直接说出手机号/微信等,会自动识别并存入「客户留资」(默认开启)</span>
              </a-form-item>

              <a-row :gutter="16">
                <a-col :span="12">
                  <a-form-item label="客服名称">
                    <a-input v-model:value="settings.agent_name" placeholder="如:小元" />
                  </a-form-item>
                </a-col>
                <a-col :span="12">
                  <a-form-item label="客服头像">
                    <div class="avatar-uploader">
                      <a-avatar :size="56" shape="circle" :src="settings.agent_avatar_url || undefined">
                        {{ avatarFallbackChar }}
                      </a-avatar>
                      <a-space>
                        <a-upload
                          :show-upload-list="false"
                          :before-upload="onAvatarBeforeUpload"
                          :custom-request="onAvatarUpload"
                          accept="image/png,image/jpeg"
                        >
                          <a-button :loading="avatarUploading">
                            <template #icon><i class="i-mdi-upload" /></template>
                            {{ settings.agent_avatar_url ? '更换头像' : '上传头像' }}
                          </a-button>
                        </a-upload>
                        <a-button v-if="settings.agent_avatar_url" danger @click="settings.agent_avatar_url = ''">移除</a-button>
                      </a-space>
                    </div>
                    <div class="text-xs text-gray-400 mt-1">支持 PNG / JPEG,≤2MB;留空则显示客服名称首字。上传后点「保存」生效。</div>
                  </a-form-item>
                </a-col>
              </a-row>

              <a-form-item label="欢迎语">
                <a-textarea v-model:value="settings.welcome_message" :rows="2" />
              </a-form-item>

              <a-form-item>
                <template #label>
                  <span>预设问题</span>
                  <a-switch
                    size="small"
                    style="margin-left: 12px"
                    :checked="settings.show_preset_questions === 1"
                    @change="(v: boolean) => settings && (settings.show_preset_questions = v ? 1 : 0)"
                  />
                  <span class="text-xs text-gray-400 ml-2">关闭则只显示欢迎语,无快捷按钮</span>
                </template>
                <div v-if="settings.show_preset_questions === 1">
                  <div class="preset-list">
                    <div v-for="(_q, i) in presetList" :key="i" class="preset-row">
                      <a-input v-model:value="presetList[i]" placeholder="如:你们有哪些服务?" maxlength="40" />
                      <a-button type="text" danger @click="presetList.splice(i, 1)"><i class="i-mdi-close" /></a-button>
                    </div>
                  </div>
                  <a-space class="mt-2">
                    <a-button size="small" @click="addPreset" :disabled="presetList.length >= 8">
                      <template #icon><i class="i-mdi-plus" /></template>
                      手动添加
                    </a-button>
                    <a-button size="small" :loading="genPresetBusy" @click="aiGenPresets">
                      <template #icon><i class="i-mdi-creation" /></template>
                      AI 基于知识库自动生成
                    </a-button>
                    <a-button v-if="presetList.length" size="small" type="text" danger @click="presetList = []">清空</a-button>
                  </a-space>
                  <div class="text-xs text-gray-400 mt-1">
                    访客打开 widget 时会以快捷按钮形式展示;点击直接发问。最多 8 条,每条不超过 40 字。
                  </div>
                </div>
              </a-form-item>

              <a-form-item label="自定义补充指令(可空)">
                <a-textarea v-model:value="settings.system_prompt_extra" :rows="4"
                  placeholder="例如:回答关于价格时统一引导留资,不要直接报价" />
                <div class="text-xs text-gray-400 mt-1">会注入 LLM system prompt,只对本站点 AI 客服生效</div>
              </a-form-item>

              <a-row :gutter="16">
                <a-col :span="12">
                  <a-form-item label="主推转化目标(可空)">
                    <a-select v-model:value="settings.conversion_goal_id" allow-clear :options="goalOptions" />
                  </a-form-item>
                </a-col>
                <a-col :span="12">
                  <a-form-item label="RAG 检索 topK">
                    <a-input-number v-model:value="settings.rag_top_k" :min="1" :max="10" />
                  </a-form-item>
                </a-col>
                <a-col :span="12">
                  <a-form-item label="月度对话上限">
                    <a-input-number v-model:value="settings.monthly_message_limit" :min="0" :max="100000" />
                    <div class="text-xs text-gray-400 mt-1">已用 {{ settings.monthly_used }} 条</div>
                  </a-form-item>
                </a-col>
                <a-col :span="12">
                  <a-form-item label="触发页面白名单(逗号分隔,空=全站)">
                    <a-input v-model:value="triggerPagesCSV" placeholder="如 /products/*,/contact" />
                  </a-form-item>
                </a-col>
              </a-row>

              <a-button type="primary" :loading="saving" @click="onSave">保存</a-button>
              <a-button class="ml-2" @click="openPreview">预览站点</a-button>
            </a-form>
          </a-card>

          <a-card title="知识库可见性(决定哪些片段允许 AI 客服引用)" v-if="settings">
            <a-alert type="warning" show-icon class="mb-3"
              message="默认所有片段「仅内部」,AI 客服检索不到。请明确勾选可对外引用的片段。"
            />
            <KnowledgeVisibilityTable :tenant-id="settings.tenant_id" />
          </a-card>
        </a-col>

        <a-col :xs="24" :lg="10">
          <a-card title="最近会话" size="small">
            <a-spin :spinning="sessionsLoading">
              <div v-if="!sessions.length" class="text-center text-gray-400 py-6">暂无会话</div>
              <div v-else>
                <div v-for="s in sessions" :key="s.id" class="sess-item" @click="viewSession(s)">
                  <div class="sess-item__head">
                    <span>#{{ s.id }}</span>
                    <span class="sess-item__time">{{ formatTime(s.created_at) }}</span>
                  </div>
                  <div class="sess-item__meta">
                    {{ s.message_count }} 条消息
                    <a-tag v-if="s.lead_id > 0" color="green">已留资</a-tag>
                    <a-tag v-if="s.resolved === 'good'" color="green">解决</a-tag>
                    <a-tag v-if="s.resolved === 'bad'" color="red">未解决</a-tag>
                  </div>
                </div>
              </div>
            </a-spin>
          </a-card>
        </a-col>
      </a-row>
    </a-spin>

    <!-- 会话回放抽屉 -->
    <a-drawer v-model:open="replayOpen" :title="`会话 #${replaying?.id || ''}`" width="560px">
      <div v-if="replayMessages.length === 0" class="text-center text-gray-400 py-6">加载中...</div>
      <div v-else>
        <div v-for="m in replayMessages" :key="m.id" class="replay-msg" :class="`replay-msg--${m.role}`">
          <div class="replay-msg__head">
            <span>{{ m.role === 'user' ? '访客' : 'AI' }}</span>
            <span class="replay-msg__time">{{ formatTime(m.created_at) }}</span>
          </div>
          <pre class="replay-msg__body">{{ m.content }}</pre>
          <div v-if="m.citations && m.citations.length" class="replay-msg__cit">
            <div v-for="c in m.citations" :key="c.index">[{{ c.index }}] {{ c.title }}</div>
          </div>
          <a-tag v-if="m.feedback === 'up'" color="green">👍</a-tag>
          <a-tag v-if="m.feedback === 'down'" color="red">👎</a-tag>
        </div>
      </div>
    </a-drawer>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { chatApi, type ChatSettings, type ChatSession, type ChatMessage } from '@/api/chat'
import { sitesApi, type Site } from '@/api/sites'
import { conversionGoalsApi } from '@/api/conversionGoals'
import KnowledgeVisibilityTable from './KnowledgeVisibilityTable.vue'
import { formatDateTimeMinute } from '@/utils/dateTime'

const loading = ref(false)
const saving = ref(false)
const sites = ref<Site[]>([])
const activeSiteId = ref<number | undefined>()
const settings = ref<ChatSettings | null>(null)
const goalOptions = ref<{ value: number; label: string }[]>([])
const sessions = ref<ChatSession[]>([])
const sessionsLoading = ref(false)
const replayOpen = ref(false)
const replaying = ref<ChatSession | null>(null)
const replayMessages = ref<ChatMessage[]>([])
const triggerPagesCSV = ref('')
const presetList = ref<string[]>([])
const genPresetBusy = ref(false)
const storefrontDisabled = ref(false)

function addPreset() {
  if (presetList.value.length >= 8) return
  presetList.value.push('')
}

// ── 客服头像点击上传 ───────────────────────────────────────────────────────
// 走后端安全图片上传(PNG/JPEG 内容嗅探 + 重编码净化 + 禁 SVG,落 uploads/chat/、不入图库)。
// 上传成功只写回 settings.agent_avatar_url(内存态),与其他客服配置一并由「保存」按钮提交,
// 避免上传即落库导致用户未点保存就改变了线上 widget 头像。
const avatarUploading = ref(false)
const avatarFallbackChar = computed(() => {
  const n = (settings.value?.agent_name || '').trim()
  return n ? Array.from(n)[0] : '客'
})
function onAvatarBeforeUpload(file: File): boolean {
  if (file.type !== 'image/png' && file.type !== 'image/jpeg') {
    message.error('仅支持 PNG / JPEG 图片')
    return false
  }
  if (file.size > 2 * 1024 * 1024) {
    message.error('头像不能超过 2MB')
    return false
  }
  return true
}
async function onAvatarUpload(options: { file: File; onSuccess?: (r: unknown) => void; onError?: (e: Error) => void }) {
  if (!activeSiteId.value) {
    message.warning('站点未就绪,请稍后再试')
    options.onError?.(new Error('site not ready'))
    return
  }
  avatarUploading.value = true
  try {
    const fd = new FormData()
    fd.append('file', options.file)
    const { data } = await chatApi.uploadAvatar(activeSiteId.value, fd)
    if (settings.value) settings.value.agent_avatar_url = data.url
    message.success('头像已上传,记得点「保存」生效')
    options.onSuccess?.({})
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err?.response?.data?.error || '头像上传失败,请重试')
    options.onError?.(e as Error)
  } finally {
    avatarUploading.value = false
  }
}

async function aiGenPresets() {
  if (!activeSiteId.value) return
  genPresetBusy.value = true
  try {
    const { data } = await chatApi.generatePresets(activeSiteId.value)
    if (data.items && data.items.length) {
      presetList.value = data.items.slice(0, 8)
      message.success(`已生成 ${data.items.length} 条预设问题,可继续编辑后保存`)
    } else {
      message.warning(data.error || 'AI 暂时无法生成,请稍后再试')
    }
  } finally {
    genPresetBusy.value = false
  }
}

// 单 site 结构:页面上不再显示选择器,自动取当前唯一 site
async function loadSites() {
  const { data } = await sitesApi.list({ page_size: 1 })
  sites.value = data.items
  if (sites.value.length) activeSiteId.value = sites.value[0].id
}

async function loadGoals() {
  try {
    const { data } = await conversionGoalsApi.list()
    // 聊天 widget 主推转化目标 → 客服话术会原样引用联系结果。
    // 没填 contact_result 的目标会让客服回复瞎编联系方式,这里直接剔除。
    goalOptions.value = (data.items || [])
      .filter((g) => (g.contact_result || '').trim())
      .map((g) => ({ value: g.id, label: g.name }))
  } catch {
    goalOptions.value = []
  }
}

async function reload() {
  if (!activeSiteId.value) return
  loading.value = true
  try {
    const { data } = await chatApi.getSettings(activeSiteId.value)
    settings.value = data
    triggerPagesCSV.value = (data.trigger_pages || []).join(',')
    presetList.value = Array.isArray(data.preset_questions) ? [...data.preset_questions] : []
    loadSessions()
  } finally {
    loading.value = false
  }
}

async function loadSessions() {
  if (!activeSiteId.value) return
  sessionsLoading.value = true
  try {
    const { data } = await chatApi.listSessions({ site_id: activeSiteId.value, page_size: 20 })
    sessions.value = data.items
  } finally {
    sessionsLoading.value = false
  }
}

async function onSave() {
  if (!settings.value || !activeSiteId.value) return
  saving.value = true
  try {
    const trigger = triggerPagesCSV.value.split(',').map((s) => s.trim()).filter(Boolean)
    const presets = presetList.value.map((s) => s.trim()).filter(Boolean).slice(0, 8)
    await chatApi.saveSettings(activeSiteId.value, {
      ...settings.value,
      preset_questions: presets,
      trigger_pages: trigger.length ? (trigger as unknown as string[]) : undefined,
    })
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}

function openPreview() {
  if (!activeSiteId.value) return
  const s = sites.value.find((x) => x.id === activeSiteId.value)
  if (!s) return
  // 草稿站点对外渲染必然 404,不把企业甩到无差别的对外 404。
  if (s.status !== 'published') {
    message.info('官网尚未上线:在「我的官网」上线后才能对外访问')
    return
  }
  window.open(`/s/${s.slug}/`, '_blank')
}

async function viewSession(s: ChatSession) {
  replaying.value = s
  replayMessages.value = []
  replayOpen.value = true
  const { data } = await chatApi.sessionMessages(s.id)
  replayMessages.value = data.messages
}

const formatTime = (value: string) => formatDateTimeMinute(value, '')

watch(activeSiteId, (v) => { if (v) reload() })

onMounted(async () => {
  // 先探测「立门面」是否开通(接口挂在 StorefrontGate 之外):未开通则展示空态,
  // 不去拉受保护的 /sites(否则 403 会让本页加载失败)。
  try {
    const { data } = await sitesApi.storefrontStatus()
    storefrontDisabled.value = !data.enabled
  } catch {
    storefrontDisabled.value = false
  }
  if (storefrontDisabled.value) return
  await loadSites()
  await loadGoals()
  reload()
})
</script>

<style scoped>
.sess-item { padding: 10px; border: 1px solid var(--g-border-light); border-radius: 8px; margin-bottom: 8px; cursor: pointer; transition: border .15s; }
.sess-item:hover { border-color: var(--g-primary); }
.sess-item__head { display: flex; justify-content: space-between; font-size: 13px; }
.sess-item__time { color: var(--g-text-4); font-size: 12px; }
.sess-item__meta { font-size: 12px; color: var(--g-text-3); margin-top: 4px; }
.replay-msg { padding: 12px; border-radius: 8px; margin-bottom: 10px; background: var(--g-bg-subtle); }
.replay-msg--user { background: #eff6ff; }
.replay-msg__head { display: flex; justify-content: space-between; font-size: 12px; color: var(--g-text-3); margin-bottom: 6px; }
.replay-msg__body { margin: 0; white-space: pre-wrap; word-break: break-word; font-family: inherit; font-size: 13px; line-height: 1.6; }
.replay-msg__cit { margin-top: 8px; font-size: 11px; color: var(--g-text-4); }
.preset-list { display: flex; flex-direction: column; gap: 6px; }
.preset-row { display: flex; gap: 6px; align-items: center; }
.avatar-uploader { display: flex; align-items: center; gap: 12px; }
@media (max-width: 480px) {
  .preset-row { align-items: stretch; flex-direction: column; }
  .avatar-uploader { align-items: flex-start; flex-direction: column; }
  .sess-item__head,
  .replay-msg__head { align-items: flex-start; flex-direction: column; gap: 4px; }
}
</style>
