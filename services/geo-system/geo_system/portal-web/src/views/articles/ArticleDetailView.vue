<template>
  <div v-if="article" class="page-wrap article-detail-page">
    <a-page-header :title="article.title" @back="$router.back()">
      <template #tags>
        <a-tag :color="statusColor(article)">{{ statusLabel(article) }}</a-tag>
        <a-tag v-if="imageState" :color="imageStateColor" :bordered="false">{{ imageStateLabel }}</a-tag>
      </template>
      <template v-if="authStore.canManage" #extra>
        <a-space>
          <a-button @click="editorOpen = true">编辑</a-button>
          <a-button v-if="canPublish && selfmediaEnabled" @click="selfMediaOpen = true">发布到自媒体</a-button>
          <a-button v-if="canPublish" @click="mediaSquareOpen = true">分发到外部媒体</a-button>
          <a-button v-if="showLegacyPublish && canPublish" type="primary" @click="publishOpen = true">发布到平台</a-button>
        </a-space>
      </template>
      <a-descriptions :column="{ xs: 1, sm: 2, xl: 3 }" size="small">
        <a-descriptions-item label="ID">{{ article.id }}</a-descriptions-item>
        <a-descriptions-item label="分类">
          <a-tag v-if="article.category_id && categoryName(article.category_id)" color="geekblue" :bordered="false">{{ categoryName(article.category_id) }}</a-tag>
          <span v-else class="text-gray-400">未分类</span>
        </a-descriptions-item>
        <a-descriptions-item label="生成时间">{{ formatDateTime(article.generated_at || article.created_at) }}</a-descriptions-item>
      </a-descriptions>
    </a-page-header>

    <a-alert
      v-if="article.generation_status === 'needs_review' || article.generation_status === 'billing_hold'"
      :type="article.generation_status === 'billing_hold' ? 'error' : 'warning'"
      show-icon
      class="mb-3"
      :message="article.generation_status === 'billing_hold' ? '生成结果处于计费暂缓' : '生成结果需要人工确认'"
      :description="generationReviewDescription(article)"
    >
      <template v-if="authStore.canManage && article.can_confirm_generation" #action>
        <a-popconfirm
          title="已检查标题和正文完整无误？"
          description="确认后文章将恢复发布资格，并把本批次失败 1 篇调整为成功 1 篇；不会自动发布。"
          ok-text="确认生成成功"
          cancel-text="继续检查"
          @confirm="onConfirmGeneration"
        >
          <a-button type="primary" :loading="confirmingGeneration">确认为生成成功</a-button>
        </a-popconfirm>
      </template>
    </a-alert>

    <a-row :gutter="16">
      <a-col :xs="24" :lg="16">
        <a-card :body-style="{ padding: 0 }">
          <template #title>
            <span>正文</span>
            <a-tag color="default" :bordered="false" style="margin-left: 8px; font-size: 11px">{{ contentWordCount }} 字</a-tag>
          </template>
          <template #extra>
            <a-radio-group v-model:value="viewMode" size="small" button-style="solid">
              <a-radio-button value="rendered">渲染</a-radio-button>
              <a-radio-button value="source">原文</a-radio-button>
            </a-radio-group>
          </template>
          <!-- 渲染态:markdown → 安全 HTML;原文态:展示 Markdown 源码 -->
          <!-- 摘要:AI 生成后可在此就地修改(也可在编辑弹窗改);用作媒体分发导语 / OG 描述 / 卡片摘要 -->
        <div class="article-summary" :class="{ 'article-summary--empty': !article.summary && !summaryEditing }">
          <span class="article-summary__label">摘要</span>
          <div v-if="authStore.canManage && summaryEditing" class="article-summary__editor">
            <a-textarea v-model:value="summaryDraft" :rows="3" :maxlength="500" show-count
              placeholder="一句话概括全文,用于文章列表卡片与对外分发的导语" />
            <a-space class="article-summary__editor-actions">
              <a-button size="small" type="primary" :loading="summarySaving" @click="saveSummary">保存</a-button>
              <a-button size="small" :disabled="summarySaving" @click="confirmClose(() => (summaryEditing = false), { title: '确认取消编辑?', content: '未保存的摘要修改将丢弃。', okText: '确认取消' })">取消</a-button>
            </a-space>
          </div>
          <template v-else-if="article.summary">
            <span class="article-summary__text">{{ article.summary }}</span>
            <a-button v-if="authStore.canManage" type="link" size="small" class="article-summary__edit" @click="startEditSummary">
              <EditOutlined /> 修改
            </a-button>
          </template>
          <template v-else>
            <span class="article-summary__placeholder">暂无摘要</span>
            <a-button v-if="authStore.canManage" type="link" size="small" class="article-summary__edit" @click="startEditSummary">
              <EditOutlined /> 添加
            </a-button>
          </template>
        </div>
        <div v-if="viewMode === 'rendered'" class="md-rendered" v-html="renderedHtml"></div>
          <pre v-else class="content-pane">{{ article.content_md || article.content }}</pre>
        </a-card>
      </a-col>
      <a-col :xs="24" :lg="8">
        <!-- 封面图卡:展示 / 替换 / AI 生成 -->
        <a-card title="封面图" size="small" class="mb-3">
          <div class="cover-box">
            <img v-if="article.cover_url" :src="article.cover_url" class="cover-img" :alt="article.title" />
            <div v-else class="cover-placeholder">
              <PictureOutlined style="font-size: 28px" />
              <div class="cover-placeholder__hint">{{ imageGenEnabled ? '还没有封面图,从图库选一张或用 AI 生成' : '还没有封面图,从图库选一张' }}</div>
            </div>
          </div>
          <div v-if="authStore.canManage" class="cover-actions">
            <a-button size="small" @click="openCoverPicker">
              <PictureOutlined /> 选图库
            </a-button>
            <!-- 企业未开通 AI 生图(默认关闭)时不渲染生图按钮与上下文徽章 -->
            <a-button v-if="imageGenEnabled" size="small" type="primary" :loading="aiGenerating" @click="onAIGenCover">
              <ThunderboltOutlined /> AI 生图
            </a-button>
          </div>
          <div v-if="aiGenerating" class="cover-tip">
            AI 生图中… 通常 1-3 分钟,可离开本页,完成后回来查看
          </div>
          <div v-else-if="imageGenEnabled" class="cover-tip cover-tip--badge">
            <AIContextBadge scene="image" />
          </div>
        </a-card>

        <a-card v-if="websiteFailed || websiteLinks[id]?.length" title="网站发布链接" size="small" class="mb-3">
          <template #extra><a-button type="link" size="small" @click="refreshLinks">刷新</a-button></template>
          <a-alert v-if="websiteFailed" type="warning" message="读取发布链接失败，请刷新" />
          <div v-for="link in websiteLinks[id]" :key="link.id" style="margin-bottom: 8px">
            <strong>{{ link.site_name || '网站发布' }}</strong>
            <a-tag v-if="link.preview">预览</a-tag>
            <WebsiteLink :item="link" />
          </div>
        </a-card>

        <a-card v-if="showLegacyPublish" title="发布记录" size="small">
          <a-list :data-source="records" size="small">
            <template #renderItem="{ item }">
              <a-list-item>
                <a-list-item-meta>
                  <template #title>
                    <a-tag :color="recordColor(item.status)">{{ item.status }}</a-tag>
                    <span class="ml-1">{{ item.platform_code }}</span>
                  </template>
                  <template #description>
                    <a v-if="item.published_url" :href="item.published_url" target="_blank" rel="noopener noreferrer">
                      {{ item.published_url }}
                    </a>
                    <span v-else-if="item.error_message" class="text-red-500">{{ item.error_message }}</span>
                    <span v-else class="text-gray-400">等待中…</span>
                  </template>
                </a-list-item-meta>
              </a-list-item>
            </template>
            <template #footer v-if="records.length === 0">
              <a-empty :image="false" description="尚无发布记录" />
            </template>
          </a-list>
        </a-card>
      </a-col>
    </a-row>

    <!-- 编辑弹窗:整宽所见即所得编辑器(顶部插图工具栏:图库/AI单张/AI智能配图);v-model 进出仍是 content_md -->
    <a-modal v-if="authStore.canManage" v-model:open="editorOpen" title="编辑文章" width="1080px"
      @ok="onSaveEdit" :confirm-loading="saving" :body-style="{ padding: '16px 20px' }">
      <a-form layout="vertical" :label-col="{ style: { marginBottom: '4px' } }">
        <a-row :gutter="16">
          <a-col :xs="24" :md="16">
            <a-form-item label="标题" required>
              <a-input v-model:value="editForm.title" />
            </a-form-item>
          </a-col>
          <a-col :xs="24" :md="8">
            <a-form-item label="分类(可空)">
              <a-select v-model:value="editForm.category_id" allow-clear placeholder="选择分类(可不选)" :options="categoryOptions" style="width: 100%" />
            </a-form-item>
          </a-col>
          <a-col :span="24">
            <a-form-item label="摘要(展示在站点文章详情页顶部)">
              <a-textarea v-model:value="editForm.summary" :rows="2"
                placeholder="一句话简介,也用作 OG description 和文章卡片摘要" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-row :gutter="16">
          <a-col :span="24">
            <a-form-item label="正文" required>
              <!-- 插图工具栏:图库选图 / AI 单张 / AI 一键智能配图 -->
              <div class="md-toolbar">
                <a-tooltip title="从图库选图,插入到光标位置">
                  <a-button size="small" @click="openInlineGallery">
                    <template #icon><PictureOutlined /></template>
                    插入图库图片
                  </a-button>
                </a-tooltip>
                <!-- 企业未开通 AI 生图(默认关闭)时:两个 AI 配图按钮与上下文徽章整体不渲染,只留图库插图 -->
                <template v-if="imageGenEnabled">
                  <a-tooltip title="输入描述,AI 生成一张配图并插入到光标位置(异步,约 1-3 分钟)">
                    <a-button size="small" type="primary" ghost @click="openAIInlineGen">
                      <template #icon><ThunderboltOutlined /></template>
                      AI 生成插图
                    </a-button>
                  </a-tooltip>
                  <a-tooltip title="按段落自动插入 N 张占位符,后台逐张生图替换;不影响你继续编辑">
                    <a-button
                      size="small"
                      type="primary"
                      :loading="autoInlineLoading"
                      @click="onAutoInlineImages"
                    >
                      <template #icon><ThunderboltOutlined /></template>
                      AI 智能配图
                    </a-button>
                  </a-tooltip>
                  <span class="md-toolbar__hint">
                    <AIContextBadge
                      scene="image"
                      hint="正文插图不强加 Logo 是为避免广告化;但行业 / 知识库会注入,让画面更贴业务"
                    />
                  </span>
                </template>
              </div>
              <!-- 所见即所得编辑器:图片内联渲染,支持拖入/粘贴上传、拖拽换位、替换/删除。
                   v-model 进出仍是 markdown(content_md 真源),后端管线零改。 -->
              <RichArticleEditor
                ref="richEditorRef"
                v-model="editForm.content_md"
                :upload-image="uploadEditorImage"
              />
            </a-form-item>
          </a-col>
        </a-row>
      </a-form>
    </a-modal>

    <!-- 编辑器内"插入图库图片":复用主图库,但点击后插入 markdown 而非设为封面 -->
    <a-modal v-if="authStore.canManage" v-model:open="inlineGalleryOpen" title="选择插图(将插入到光标位置)" width="760px" :footer="null">
      <div class="cover-picker__toolbar">
        <a-input-search
          v-model:value="inlineGalleryKw"
          placeholder="搜索图片名称"
          allow-clear
          style="max-width: 260px"
          @search="loadInlineGallery(true)"
        />
        <span class="cover-picker__hint" v-if="inlineGallery.length">{{ inlineGallery.length }} 张</span>
        <span style="flex: 1" />
        <!-- 上传并插入:上传成功后直接插到光标位置,并刷新图库网格让新图也出现 -->
        <a-upload :show-upload-list="false" :before-upload="onBeforeUploadInline" accept="image/*">
          <a-button :loading="uploadingInline">
            <UploadOutlined /> 上传并插入
          </a-button>
        </a-upload>
      </div>
      <div class="cover-grid">
        <div
          v-for="g in inlineGallery"
          :key="g.id"
          class="cover-grid__item"
          @click="onPickInlineFromGallery(g)"
        >
          <img :src="g.thumb_url || g.url" :alt="g.name" loading="lazy" />
          <div class="cover-grid__name" :title="g.name">{{ g.name }}</div>
          <span v-if="g.source === 'ai_generated'" class="cover-grid__src">AI</span>
        </div>
        <a-empty v-if="!inlineGallery.length" :description="imageGenEnabled ? '图库为空,使用上方「AI 生成插图」按钮先生成一张' : '图库为空,请先到媒体图库上传图片'" />
      </div>
    </a-modal>

    <!-- AI 生成插图弹窗:输入描述后即提交任务,弹窗立即关闭。后台轮询完成后自动插入到光标位置。 -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="aiInlineOpen"
      title="AI 生成一张插图"
      width="520px"
      :ok-text="'提交生成'"
      :ok-button-props="{ disabled: !aiInlinePrompt.trim() }"
      @ok="onSubmitAIInline"
    >
      <a-form layout="vertical">
        <a-form-item label="画面描述" required>
          <a-textarea
            v-model:value="aiInlinePrompt"
            :rows="3"
            placeholder="例如:智能制造工厂里的机械臂特写,工业摄影风格"
            maxlength="500"
          />
        </a-form-item>
        <a-alert
          v-if="aiInlinePending"
          type="info"
          show-icon
          message="上一张 AI 插图正在生成中,完成后会自动插入到当时的位置。你可继续编辑;若此时再提交新任务,会取代上一张的自动插入(上一张图仍会存入图库,可手动插入)。"
        />
      </a-form>
    </a-modal>

    <!-- 发布弹窗:两步式
         ① 选平台 — 只列出当前租户至少有 1 个可用账号(自有 + 公共池)的平台,避免空选
         ② 选账号 — 按平台过滤后展示,封禁号置灰,其他(未检测/未知/健康/过期)可选
         规则与 AutomationTemplatesView 第 4 步保持一致 -->
    <a-modal v-if="authStore.canManage" v-model:open="publishOpen" title="选择平台账号发布" width="600px" @ok="onPublish" :confirm-loading="publishing">
      <a-form layout="vertical">
        <a-form-item label="① 选择平台" required>
          <a-select
            v-model:value="selectedPlatform"
            placeholder="只列出当前已配置账号的平台"
            :options="platformOptions"
            :loading="platformsLoading"
            show-search
            :filter-option="filterByLabel"
            @change="onPlatformChange"
          />
          <div v-if="!platformsLoading && platformOptions.length === 0" class="publish-hint publish-hint--warn">
            当前企业还没有可发布的平台账号,去
            <a class="link-blue" @click="goToAccountsPage">「平台账号」</a>
            添加。
          </div>
        </a-form-item>
        <a-form-item
          v-if="selectedPlatform"
          label="② 选择账号(在所选平台里挑可发账号)"
          required
        >
          <a-select
            v-model:value="selectedAccount"
            placeholder="按平台过滤后的账号"
            :options="accountOptions"
            :loading="accountsLoading"
            show-search
            :filter-option="filterByLabel"
          />
          <div class="publish-hint">
            支持企业自有账号 + 平台公共池账号;未检测账号也可选,发布前会自动跑一次活性预检;
            已封号账号不可选。
          </div>
        </a-form-item>
        <div v-else class="publish-hint publish-hint--placeholder">
          <i class="i-mdi-arrow-up" />
          请先选择平台,这里才会出现该平台下可用账号
        </div>
      </a-form>
    </a-modal>

    <!-- 媒体广场:外部媒体投放(送超管审核) -->
    <MediaSquareModal
      v-if="authStore.canManage && article"
      v-model:open="mediaSquareOpen"
      :article-id="article.id"
      @submitted="onMediaSquareSubmitted"
    />

    <!-- 自媒体发文:发布到企业自己登录的自媒体账号(免审,留发布记录) -->
    <SelfMediaPublishModal
      v-if="authStore.canManage && article && selfmediaEnabled"
      v-model:open="selfMediaOpen"
      :article-id="article.id"
    />

    <!-- 封面图库选择器:与企业官网编辑器共用同一图库 (gallery) -->
    <a-modal v-if="authStore.canManage" v-model:open="coverPickerOpen" title="选择封面图" width="760px" :footer="null">
      <div class="cover-picker__toolbar">
        <a-input-search v-model:value="coverSearchKw" placeholder="搜索图片名称"
          allow-clear style="max-width: 260px" @search="loadGallery(true)" />
        <span class="cover-picker__hint" v-if="gallery.length">{{ gallery.length }} 张</span>
        <span style="flex: 1" />
        <a-upload :show-upload-list="false" :before-upload="onBeforeUploadCover" accept="image/*">
          <a-button :loading="uploadingCover">
            <UploadOutlined /> 上传新图
          </a-button>
        </a-upload>
      </div>
      <div class="cover-grid">
        <div v-for="g in gallery" :key="g.id" class="cover-grid__item" @click="pickCover(g.url)">
          <img :src="g.thumb_url || g.url" :alt="g.name" loading="lazy" />
          <div class="cover-grid__name" :title="g.name">{{ g.name }}</div>
          <span v-if="g.source === 'ai_generated'" class="cover-grid__src">AI</span>
        </div>
        <a-empty v-if="!gallery.length" :description="imageGenEnabled ? '图库为空,点右上「上传新图」或先用 AI 生图' : '图库为空,点右上「上传新图」'">
          <template #image>
            <PictureOutlined class="cover-placeholder__icon" />
          </template>
        </a-empty>
      </div>
    </a-modal>
  </div>
  <a-spin v-else />
</template>

<script setup lang="ts">
import { isInsufficientCreditsError } from '@/api/client'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { confirmClose } from '@/plugins/guardClose'
import { message } from 'ant-design-vue'
import { marked } from 'marked'
import { EditOutlined, PictureOutlined, ThunderboltOutlined, UploadOutlined } from '@ant-design/icons-vue'
import {
  articlesApi,
  IMAGE_STATE_LABELS,
  IMAGE_STATE_COLORS,
  type Article,
  type ImageState,
} from '@/api/articles'
import { articleCategoriesApi, type ArticleCategory } from '@/api/articleCategories'
import { platformAccountsApi, type AvailableAccount, type PlatformOption } from '@/api/platformAccounts'
import { publishApi, type PublishRecord } from '@/api/publishRecords'
import { galleryApi, isJobTerminal, type GalleryItem, type ImageJob } from '@/api/gallery'
import { toSelectOption, type AccountSelectOption } from '@/composables/usePlatformAccountStatus'
import WebsiteLink from '@/views/customsite/WebsiteLink.vue'
import { useWebsiteLinks } from '@/views/customsite/websiteLinks'
import MediaSquareModal from '@/views/publish/MediaSquareModal.vue'
import SelfMediaPublishModal from '@/views/selfMedia/SelfMediaPublishModal.vue'
import AIContextBadge from '@/components/AIContextBadge.vue'
import RichArticleEditor from '@/components/RichArticleEditor.vue'
import { sanitizeHtml } from '@/utils/sanitizeHtml'
import { formatDateTime } from '@/utils/dateTime'
import { useAuthStore } from '@/stores/auth'

// 文章 Markdown 渲染:
// - GFM 兼容(表格 / 任务列表 / 删除线)
// - breaks: 单换行也成 <br>(更贴合企业用户在 textarea 里"分段习惯")
// - 渲染产物经 sanitizeHtml(DOMPurify)消毒后才 v-html:marked 默认透传原始 HTML,而正文可能来自
//   AI(可被提示注入)或租户手写,不消毒会形成存储型 XSS(脚本在查看者浏览器执行)。
marked.setOptions({ gfm: true, breaks: true })

// inline://N 是后端约定的"AI 正文插图占位符",worker 跑完才会被替换成真实 URL。
// 渲染前直接把这种 ![desc](inline://N) 改写成一段更友好的"生成中"占位卡,
// 避免用户看到 broken image 误以为坏链 — 任务跑完文章自动更新,刷新即可。
//
// 安全:alt 来自 LLM 输出,理论上不会含恶意 HTML,但 marked 后续不再 sanitize,
// 这里直接把 alt 拼到 innerHTML 里前必须完整 escape。
function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}
function preprocessInlinePlaceholders(md: string): string {
  return md.replace(
    /!\[([^\]]*)\]\(inline:\/\/(\d+)\)/g,
    (_full, alt: string, seq: string) => {
      const safeAlt = escapeHtml(alt || '')
      const safeSeq = escapeHtml(seq)
      return `<div class="inline-img-pending" data-seq="${safeSeq}">`
        + '<div class="inline-img-pending__spinner"></div>'
        + `<div class="inline-img-pending__text">AI 正在生成插图${safeAlt ? ' · ' + safeAlt : ''}</div>`
        + '<div class="inline-img-pending__hint">完成后会自动替换,无需手动刷新</div>'
        + '</div>'
    },
  )
}

function renderMD(md: string): string {
  if (!md) return ''
  try {
    // 先把 inline://N 占位符换成"生成中"卡,再 marked 渲染,最后 DOMPurify 消毒(剥脚本/事件/危险协议;
    // 占位卡的 div/class/data-seq 在默认白名单内,会保留)。
    return sanitizeHtml(marked.parse(preprocessInlinePlaceholders(md)) as string)
  } catch {
    return ''
  }
}

const route = useRoute()
const router = useRouter()
const id = computed(() => Number(route.params.id))

const article = ref<Article | null>(null)
const records = ref<PublishRecord[]>([])

// ── 配图状态标签(标题旁)──────────────────────────────────────────────
// 单篇查一次;有 inline:// 占位符轮询时同步刷新,让标签随生图完成自动从「生成中」翻成「就绪」。
const imageState = ref<ImageState | null>(null)
const imageStateLabel = computed(() => (imageState.value ? IMAGE_STATE_LABELS[imageState.value] : ''))
const imageStateColor = computed(() => (imageState.value ? IMAGE_STATE_COLORS[imageState.value] : 'default'))
async function refreshImageState() {
  if (!article.value) return
  try {
    const { data } = await articlesApi.imageStatus([article.value.id])
    imageState.value = data.statuses?.[String(article.value.id)]?.state ?? 'none'
  } catch {
    /* 静默:不影响详情页主流程 */
  }
}

const editorOpen = ref(false)
const saving = ref(false)
const editForm = reactive({ title: '', content_md: '', summary: '', category_id: undefined as number | undefined })

// 文章分类:编辑弹窗里选/改分类,随正文一起 PUT 保存(后端用指针区分"不改/移出")。
const categories = ref<ArticleCategory[]>([])
const categoryOptions = computed(() => categories.value.map((c) => ({ value: c.id, label: c.name })))
function categoryName(cid: number): string {
  return categories.value.find((c) => c.id === cid)?.name || ''
}
async function loadCategories() {
  try {
    const { data } = await articleCategoriesApi.list()
    categories.value = data.items
  } catch {
    categories.value = [] // 静默,不影响详情页主流程
  }
}

// 体系A(平台规则发文)已下线:发布到平台 UI 计划在 P3/P4 重构本页(加算力值计费)时彻底删除。
// 此处先用开关隐藏所有相关入口与请求,避免用户点到已失效的后端端点(404)。
const showLegacyPublish: boolean = false
// 两步式发布:platform 选定后才加载 account 列表
const publishOpen = ref(false)
const publishing = ref(false)
const selectedPlatform = ref<string | null>(null)
const selectedAccount = ref<number | null>(null)
const platformOptions = ref<Array<{ value: string; label: string }>>([])
const platformsLoading = ref(false)
const accountOptions = ref<AccountSelectOption[]>([])
const accountsLoading = ref(false)

const mediaSquareOpen = ref(false)
function onMediaSquareSubmitted() {
  mediaSquareOpen.value = false
  // 提交后端 pending 记录会进"媒体分发记录"页,不污染本页的发布记录列表
}

// 自媒体发文入口:按企业开通状态门控(未开通则按钮整个隐藏,不置灰)。
const authStore = useAuthStore()
const { links: websiteLinks, failed: websiteFailed, reload: refreshLinks } = useWebsiteLinks(() =>
  authStore.tenant?.custom_site_enabled === 1 && article.value?.id === id.value ? [id.value] : [])
const selfmediaEnabled = computed(() => authStore.tenant?.selfmedia_enabled === 1)
const selfMediaOpen = ref(false)
// AI 生图入口(封面生图/AI 插图/智能配图):按企业 image_gen_enabled 门控,默认关闭时整体不渲染。
const imageGenEnabled = computed(() => authStore.imageGenEnabled)

// 任何状态都允许编辑:发布后小改是常见需求,旧逻辑限制 draft/rejected 体验太差。
// 后端 service.UpdateContent 也已同步放开;published 文章改完会刷新站点 SSR 缓存。
//
// 企业自管模式:新文章直接 approved,canPublish 仍按 approved/published 判定;
// 历史脏数据(迁移漏掉的 draft/reviewing/rejected)会进不来这条分支,
// 这种文章用户可以点编辑保存触发后端补救,或者直接删除重建。
const canPublish = computed(() => article.value && ['approved', 'published'].includes(article.value.status))

// 渲染后的 HTML(中部正文区);viewMode 'rendered' / 'source' 切换源码或预览
const viewMode = ref<'rendered' | 'source'>('rendered')
const renderedHtml = computed(() => renderMD(article.value?.content_md || article.value?.content || ''))
const contentWordCount = computed(() => article.value?.visible_word_count ?? 0)
function statusColor(record: Article): string {
  if (record.generation_status === 'billing_hold') return 'red'
  if (record.generation_status === 'needs_review') return 'orange'
  switch (record.status) {
    case 'published': return 'green'
    case 'approved': return 'blue'
  }
  return 'default'
}

function statusLabel(record: Article): string {
  if (record.generation_status === 'billing_hold') return '计费暂缓'
  if (record.generation_status === 'needs_review') return '生成待确认'
  if (record.status === 'published') return '已发布'
  return '未发布'
}

function generationReviewDescription(record: Article): string {
  const rawReason = (record.review_note || '系统质量检查未通过，已保留正文').trim()
  const reason = /[。！？.!?]$/.test(rawReason) ? rawReason : `${rawReason}。`
  if (record.generation_status === 'billing_hold') {
    return `${reason}该稿件不能人工放行，请补足算力后重新生成。`
  }
  if (!record.can_confirm_generation) {
    return `${reason}请由企业管理员在批量任务结束后检查并确认。`
  }
  return `${reason}请完整检查标题、正文和结尾，确认内容可用后再放行。`
}

const confirmingGeneration = ref(false)
async function onConfirmGeneration() {
  if (!article.value || confirmingGeneration.value) return
  confirmingGeneration.value = true
  try {
    const { data } = await articlesApi.confirmGeneration(article.value.id)
    message.success(`已确认为生成成功；本批次成功 ${data.batch_succeeded} 篇，失败 ${data.batch_failed} 篇`)
    await load()
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e.response?.data?.error || '确认生成状态失败，请刷新后重试')
  } finally {
    confirmingGeneration.value = false
  }
}

function recordColor(s: string): string {
  switch (s) {
    case 'success': return 'green'
    case 'running': return 'orange'
    case 'failed': return 'red'
  }
  return 'default'
}

async function load() {
  const { data } = await articlesApi.get(id.value)
  article.value = data
  editForm.title = data.title
  editForm.content_md = data.content_md || data.content
  editForm.summary = data.summary
  editForm.category_id = data.category_id || undefined // 0=未分类 → 下拉显示占位
  // 体系A发布记录已下线;开关关闭时跳过请求(后端 /portal/publish-records 已删)。
  if (showLegacyPublish) {
    const { data: rec } = await publishApi.list({ article_id: id.value, page: 1, page_size: 50 })
    records.value = rec.items
  }
  // 文章里仍有 inline:// 占位符 → 启动定时轮询,让用户进入页面后图片自动出现。
  // 不要 await:轮询是后台任务,不阻塞 load 主流程。
  scheduleInlineImagePoll()
  void refreshImageState() // 配图状态标签(不阻塞主流程)
}

// ── 发布弹窗:两步式选号 ──────────────────────────────────────────────────
//
// 打开弹窗时拉一次"有账号的平台"列表;
// 切平台时按平台拉账号;
// 关弹窗或换文章时清状态,避免脏数据。
function filterByLabel(input: string, opt: { label?: string }): boolean {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}

async function loadPublishPlatforms() {
  platformsLoading.value = true
  try {
    // with_account=1 → 仅返回当前企业至少有 1 个可用账号(自有 + 公共池)的平台
    const { data } = await platformAccountsApi.listPlatforms({ with_account: true })
    platformOptions.value = (data.items || []).map((p: PlatformOption) => ({
      value: p.code,
      label: `${p.name || p.code}${p.account_count ? ` · ${p.account_count} 个账号` : ''}`,
    }))
  } catch {
    platformOptions.value = []
  } finally {
    platformsLoading.value = false
  }
}

async function loadAccountsForPlatform(code: string) {
  if (!code) {
    accountOptions.value = []
    return
  }
  accountsLoading.value = true
  try {
    const { data } = await platformAccountsApi.listAvailable(code)
    accountOptions.value = (data.items || []).map((a: AvailableAccount) => toSelectOption(a))
  } catch {
    accountOptions.value = []
  } finally {
    accountsLoading.value = false
  }
}

async function onPlatformChange(code: string) {
  // 切平台必须把已选账号清掉 — 不然 selectedAccount 仍指向旧平台的账号 ID,
  // 在新平台的选项里查不到,a-select 会显示 ID 数字这种"半坏"状态。
  selectedAccount.value = null
  await loadAccountsForPlatform(code)
}

function goToAccountsPage() {
  publishOpen.value = false
  router.push('/platform-accounts')
}

// 打开发布弹窗时拉平台 — onMounted 不预拉,避免没准备发布的用户也吃这一次请求
watch(publishOpen, (open) => {
  if (open) {
    selectedPlatform.value = null
    selectedAccount.value = null
    accountOptions.value = []
    void loadPublishPlatforms()
  }
})

// ── 文章正文插图轮询 ───────────────────────────────────────────────────────
// 后端 worker 跑完会异步把 inline://N 替换成本地 URL,但前端如果不主动 reload,
// 用户会看到"AI 正在生成插图"占位卡一直在转 — 必须靠轮询拉回最新 content_md。
//
// 策略:
//   - 文章里有 inline:// 占位符 → 每 5s reload 一次
//   - 占位符全部消失 → 停止
//   - 总轮询时长上限 5 分钟 → 防止极端情况下死轮询(单张图 worker 上限 12min,
//     5min 内仍未替换说明任务多半失败,用户可以手动刷新或编辑文章移除占位符)
const INLINE_POLL_INTERVAL_MS = 5000
const INLINE_POLL_MAX_MS = 5 * 60 * 1000
let inlinePollTimer: ReturnType<typeof setTimeout> | null = null
let inlinePollStartedAt = 0

function clearInlinePollTimer() {
  if (inlinePollTimer) {
    clearTimeout(inlinePollTimer)
    inlinePollTimer = null
  }
}

function hasInlinePlaceholder(): boolean {
  const md = article.value?.content_md || article.value?.content || ''
  return /!\[[^\]]*\]\(inline:\/\/\d+\)/.test(md)
}

function scheduleInlineImagePoll() {
  clearInlinePollTimer()
  if (!hasInlinePlaceholder()) {
    inlinePollStartedAt = 0
    return
  }
  if (inlinePollStartedAt === 0) inlinePollStartedAt = Date.now()
  if (Date.now() - inlinePollStartedAt > INLINE_POLL_MAX_MS) {
    // 超时:不再轮询,用户可手动刷新页面或在编辑器里删除残留占位符
    inlinePollStartedAt = 0
    return
  }
  inlinePollTimer = setTimeout(async () => {
    try {
      const { data } = await articlesApi.get(id.value)
      article.value = data
      // 编辑器已打开时不要覆盖 editForm,否则用户正在写的修改会被轮询冲掉。
      // 用户保存或关闭编辑器后,下次 load() 会自然把 editForm 拉回 article.content_md。
      if (!editorOpen.value) {
        editForm.content_md = data.content_md || data.content
      }
      void refreshImageState() // 生图进度推进时同步刷新配图状态标签
    } catch {
      // 静默失败,下一轮继续重试
    }
    scheduleInlineImagePoll()
  }, INLINE_POLL_INTERVAL_MS)
}

// ── 摘要就地编辑(详情页摘要块上的「修改/添加」) ─────────────────────────────
// 走仅更新摘要的专用接口,【绝不】整篇回传 content_md:正文可能还有 inline:// 占位符
// 在后台异步生图,把内存里的陈旧正文回写会覆盖 worker 已替换的真实图 URL(lost update)。
const summaryEditing = ref(false)
const summaryDraft = ref('')
const summarySaving = ref(false)

function startEditSummary() {
  summaryDraft.value = article.value?.summary || ''
  summaryEditing.value = true
}

async function saveSummary() {
  if (!article.value) return
  summarySaving.value = true
  try {
    await articlesApi.setSummary(article.value.id, summaryDraft.value.trim())
    summaryEditing.value = false
    message.success('摘要已更新')
    await load()
  } finally {
    summarySaving.value = false
  }
}

async function onSaveEdit() {
  if (!article.value) return
  if (!editForm.title || !editForm.content_md) {
    message.warning('标题与内容必填')
    return
  }
  saving.value = true
  try {
    await articlesApi.update(article.value.id, {
      title: editForm.title,
      content_md: editForm.content_md,
      summary: editForm.summary,
      category_id: editForm.category_id ?? 0, // 清空=移出分类(0);弹窗即分类的权威态,始终回传
    })
    editorOpen.value = false
    message.success('已保存')
    await load()
  } finally {
    saving.value = false
  }
}

// ── 编辑器内的"插图工具栏" ───────────────────────────────────────────────────
// 三种插入方式:
//   1) 从图库选图 → 调编辑器 insertImage 在光标处插入 image 节点
//   2) AI 单张生图 → 调用 gallery 异步任务,完成后插回提交时记下的光标位置(图同步入图库)
//   3) AI 一键智能配图 → 调后端,按段落均匀插入占位符并异步生图替换
//
// 正文改用所见即所得编辑器(RichArticleEditor):插图通过其暴露方法直接插入图片节点,不再手工拼 markdown。
const richEditorRef = ref<InstanceType<typeof RichArticleEditor> | null>(null)

// 编辑器内拖入 / 粘贴图片的上传回调:校验后走图库上传接口,返回可访问 URL。
// 失败时提示并抛出,RichArticleEditor 收到异常会静默保留原状(不插入坏图)。
async function uploadEditorImage(file: File): Promise<string> {
  if (!file.type.startsWith('image/')) {
    message.error('只能上传图片文件')
    throw new Error('not image')
  }
  if (file.size > 8 * 1024 * 1024) {
    message.error('图片不能超过 8MB')
    throw new Error('too large')
  }
  const fd = new FormData()
  fd.append('file', file)
  try {
    const { data } = await galleryApi.upload(fd)
    return data.url
  } catch (err) {
    // galleryApi.upload 带 X-Silent(供多选上传去抖),全局拦截器不弹 toast;
    // 拖入/粘贴/替换是单张交互,失败必须显式提示,否则用户无图也无反馈。
    const e = err as { response?: { data?: { message?: string } } }
    message.error(e?.response?.data?.message || '图片上传失败')
    throw err
  }
}

// ── 1) 从图库选图 ─────────────────────────────────────────────────────────
const inlineGalleryOpen = ref(false)
const inlineGalleryKw = ref('')
const inlineGallery = ref<GalleryItem[]>([])

async function openInlineGallery() {
  inlineGalleryOpen.value = true
  inlineGalleryKw.value = ''
  await loadInlineGallery(true)
}
async function loadInlineGallery(reload = false) {
  if (!reload && inlineGallery.value.length) return
  try {
    const { data } = await galleryApi.list({
      page_size: 80,
      keyword: inlineGalleryKw.value.trim() || undefined,
    })
    inlineGallery.value = data.items
  } catch {
    inlineGallery.value = []
  }
}
function onPickInlineFromGallery(g: GalleryItem) {
  const alt = (g.name || '配图').replace(/[[\]]/g, '')
  richEditorRef.value?.insertImage(g.url, alt)
  inlineGalleryOpen.value = false
  message.success('已插入到光标位置')
}

// 上传并插入:在「选择插图」弹窗里即时上传一张新图,上传成功后
//   1) 复用插图逻辑把图插到光标位置(![name](url))
//   2) 刷新图库网格(loadInlineGallery(true)),让新图也出现在下方
// 校验沿用封面上传同款 before-upload(MIME / 大小)。
const uploadingInline = ref(false)
function onBeforeUploadInline(file: File): boolean {
  if (!file.type.startsWith('image/')) {
    message.error('只能上传图片文件'); return false
  }
  if (file.size > 8 * 1024 * 1024) {
    message.error('图片不能超过 8MB'); return false
  }
  void doUploadInline(file)
  return false
}
async function doUploadInline(file: File) {
  uploadingInline.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const { data } = await galleryApi.upload(fd)
    // 复用 onPickInlineFromGallery 同款逻辑:插入光标 + 关弹窗 + 提示
    onPickInlineFromGallery(data)
    // 刷新图库网格,让这张新图也出现(弹窗关闭后下次打开即为最新)
    await loadInlineGallery(true)
  } catch (err) {
    const e = err as { response?: { data?: { message?: string } } }
    message.error(e?.response?.data?.message || '上传失败')
  } finally {
    uploadingInline.value = false
  }
}

// ── 2) AI 单张生图插入 ────────────────────────────────────────────────────
// 提交后弹窗立即关闭;后台轮询完成后,把图片插入到"提交时的光标位置"
// 落点由编辑器内部随事务映射跟踪(markPendingInsert/commitPendingImage,不漂移),
// 这里只留一个在途标志 aiInlinePending 控制弹窗内的"生成中"提示。
const aiInlineOpen = ref(false)
const aiInlinePrompt = ref('')
const aiInlinePending = ref(false)
let aiInlinePollTimer: ReturnType<typeof setTimeout> | null = null
let aiInlinePromptSnapshot = ''

function openAIInlineGen() {
  aiInlinePrompt.value = ''
  aiInlineOpen.value = true
}

async function onSubmitAIInline() {
  if (!aiInlinePrompt.value.trim()) return
  // 提交前记下落点(编辑器内部随后续编辑自动映射,不漂移)+ prompt,弹窗立即关闭让用户继续编辑。
  // 单任务在途:若上一张未完成又提交新的,会取消上一张的自动插入(图仍存入图库),见弹窗内提示。
  richEditorRef.value?.markPendingInsert()
  aiInlinePending.value = true
  aiInlinePromptSnapshot = aiInlinePrompt.value.trim()
  try {
    const { data: job } = await galleryApi.submitImageJob({
      prompt: aiInlinePromptSnapshot,
      scene: 'gallery',
      auto_save: true,
    })
    aiInlineOpen.value = false
    message.info('AI 生图任务已提交,完成后自动插入')
    pollAIInlineJob(job.id)
  } catch (err) {
    aiInlinePending.value = false
    richEditorRef.value?.cancelPendingInsert()
    const e = err as { response?: { data?: { error?: string } } }
    if (!isInsufficientCreditsError(err)) message.error(e?.response?.data?.error || 'AI 生图提交失败')
  }
}

function pollAIInlineJob(jobId: number) {
  if (aiInlinePollTimer) clearTimeout(aiInlinePollTimer)
  aiInlinePollTimer = setTimeout(async () => {
    try {
      const { data } = await galleryApi.getImageJob(jobId)
      if (!isJobTerminal(data.status)) {
        pollAIInlineJob(jobId)
        return
      }
      aiInlinePollTimer = null
      if (data.status === 'succeeded' && data.result_url) {
        const alt = aiInlinePromptSnapshot.slice(0, 30) || 'AI 配图'
        const inserted = richEditorRef.value?.commitPendingImage(data.result_url, alt)
        // 编辑器可能已不在(切走/关页):此时不谎报"已插入",提示去图库取。
        message.success(inserted ? 'AI 插图已插入正文' : 'AI 插图已生成并存入图库,可在编辑器中插入')
      } else {
        richEditorRef.value?.cancelPendingInsert()
        message.error(data.error_message || 'AI 生图失败,请重试')
      }
      aiInlinePending.value = false
      aiInlinePromptSnapshot = ''
    } catch {
      pollAIInlineJob(jobId) // 网络抖动,继续重试
    }
  }, POLL_INTERVAL_MS)
}

// ── 3) AI 一键智能配图(后端按段落均匀插入 N 张占位符) ───────────────────────
const autoInlineLoading = ref(false)
async function onAutoInlineImages() {
  if (!article.value) return
  if (!editForm.content_md.trim()) {
    message.warning('正文为空,无法配图')
    return
  }
  // 提示用户:点这个会改写文章正文,占位符正在异步生图,大约几分钟会自动替换
  autoInlineLoading.value = true
  try {
    // 如果用户在编辑器里做过未保存改动,先提示
    if (editForm.content_md !== (article.value.content_md || article.value.content)) {
      message.warning('请先保存当前修改,再点 AI 智能配图')
      autoInlineLoading.value = false
      return
    }
    const { data } = await articlesApi.autoInlineImages(article.value.id, 4)
    if (data.jobs_submitted > 0) {
      const parts: string[] = []
      if (data.new_added > 0) parts.push(`新增 ${data.new_added} 张占位符`)
      if (data.reused > 0) parts.push(`重发 ${data.reused} 张未完成任务`)
      message.success(`AI 配图已启动:${parts.join('、')},稍候自动出现在正文里`)
      // 重新加载文章 → 编辑器同步出现占位符,后续轮询自动替换
      await load()
    } else {
      message.warning('没有合适的段落可插入配图')
    }
  } catch (e: unknown) {
    const err = e as { response?: { data?: { error?: string } } }
    if (!isInsufficientCreditsError(e)) message.error(err?.response?.data?.error || 'AI 智能配图失败')
  } finally {
    autoInlineLoading.value = false
  }
}

async function onPublish() {
  if (!article.value) return
  if (!selectedPlatform.value) {
    message.warning('请先选择平台')
    return
  }
  if (!selectedAccount.value) {
    message.warning('请选择账号')
    return
  }
  publishing.value = true
  try {
    const { data } = await publishApi.publishNow(article.value.id, selectedAccount.value)
    if (data.status === 'success') {
      message.success('发布成功')
    } else if (data.status === 'failed') {
      message.error('发布失败: ' + data.error_message)
    } else {
      message.info('发布中…')
    }
    publishOpen.value = false
    await load()
  } finally {
    publishing.value = false
  }
}

// ── 封面图 ──
const coverPickerOpen = ref(false)
const coverSearchKw = ref('')
const gallery = ref<GalleryItem[]>([])
const aiGenerating = ref(false)
const uploadingCover = ref(false)

async function loadGallery(reload = false) {
  if (!reload && gallery.value.length) return
  try {
    const { data } = await galleryApi.list({
      page_size: 80,
      keyword: coverSearchKw.value.trim() || undefined,
    })
    gallery.value = data.items
  } catch {
    gallery.value = []
  }
}
async function openCoverPicker() {
  coverPickerOpen.value = true
  coverSearchKw.value = ''
  await loadGallery(true)
}
async function pickCover(url: string) {
  if (!article.value) return
  try {
    await articlesApi.setCover(article.value.id, url)
    article.value.cover_url = url
    coverPickerOpen.value = false
    message.success('封面已更新')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '更新失败')
  }
}
function onBeforeUploadCover(file: File): boolean {
  if (!file.type.startsWith('image/')) {
    message.error('只能上传图片文件'); return false
  }
  if (file.size > 8 * 1024 * 1024) {
    message.error('图片不能超过 8MB'); return false
  }
  void doUploadCover(file)
  return false
}
async function doUploadCover(file: File) {
  uploadingCover.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const { data } = await galleryApi.upload(fd)
    gallery.value = [data, ...gallery.value]
    // 上传完直接设为封面,避免还要再点一下选图
    await pickCover(data.url)
  } catch (err) {
    const e = err as { response?: { data?: { message?: string } } }
    message.error(e?.response?.data?.message || '上传失败')
  } finally {
    uploadingCover.value = false
  }
}

// AI 生图(异步任务模式):
// 1. POST 提交任务立即返回 job_id → 启动 2s 轮询
// 2. 任务进终态后,成功则把 result_url 写回 article.cover_url,失败给可读提示
// 3. 用户离开本页 timer 会被 onBeforeUnmount 清掉;下次回来 onMounted 会找
//    scene=article_cover & related_id=<id> 的 running 任务,自动续上轮询
//
// 后端 worker 始终在跑,无论前端 timer 在不在 — 即使用户从头到尾不回来,
// 封面也会被 worker 写回 article.cover_url,下次打开文章详情就有了。
const POLL_INTERVAL_MS = 2000
const activeJob = ref<ImageJob | null>(null)
let pollTimer: ReturnType<typeof setTimeout> | null = null

function clearPollTimer() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

async function pollJobOnce() {
  if (!activeJob.value) {
    aiGenerating.value = false
    return
  }
  try {
    const { data } = await galleryApi.getImageJob(activeJob.value.id)
    activeJob.value = data
    if (!isJobTerminal(data.status)) {
      pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS)
      return
    }
    // 终态
    aiGenerating.value = false
    if (data.status === 'succeeded' && data.result_url && article.value) {
      article.value.cover_url = data.result_url
      message.success('AI 封面已生成,同步入图库')
    } else if (data.status === 'failed') {
      message.error(data.error_message || 'AI 生图失败,请重试')
    } else if (data.status === 'cancelled') {
      message.info('AI 生图已取消')
    }
    activeJob.value = null
  } catch {
    // 单次轮询失败(后端可能在重启 / 偶发网络抖动):
    // 任务在后端还在跑,继续轮询;到达 worker 12min 超时 + 启动 RestartZombies 兜底
    pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS * 2)
  }
}

function startPolling(job: ImageJob) {
  activeJob.value = job
  aiGenerating.value = true
  clearPollTimer()
  pollTimer = setTimeout(pollJobOnce, POLL_INTERVAL_MS)
}

async function onAIGenCover() {
  if (!article.value) return
  if (aiGenerating.value) return
  const summary = (article.value.summary || '').trim()
  const title = (article.value.title || '').trim()
  if (!summary && !title) {
    message.warning('文章还没有摘要,请先编辑摘要再生图')
    return
  }
  // 摘要优先,缺失时退回标题
  const promptText = summary || `${title}(为该主题文章生成横向 16:9 封面图)`
  aiGenerating.value = true
  try {
    const { data } = await galleryApi.submitImageJob({
      prompt: promptText,
      scene: 'article_cover',
      related_id: article.value.id,
      auto_save: true,
    })
    message.info('AI 生图任务已提交,稍候自动更新封面')
    startPolling(data)
  } catch (err) {
    aiGenerating.value = false
    const e = err as { response?: { data?: { error?: string } } }
    if (!isInsufficientCreditsError(err)) message.error(e?.response?.data?.error || 'AI 生图提交失败')
  }
}

// 原地恢复:进入页面时拉一遍是否有正在跑的封面任务,有就直接接上轮询。
async function resumeRunningJob() {
  if (!article.value) return
  try {
    const { data } = await galleryApi.findRunningJob('article_cover', article.value.id)
    const running = data.items?.[0]
    if (running) startPolling(running)
  } catch {
    // 静默,不影响主流程
  }
}

onMounted(async () => {
  void loadCategories()
  await load()
  await resumeRunningJob()
})

onBeforeUnmount(() => {
  clearPollTimer()
  clearInlinePollTimer()
  if (aiInlinePollTimer) clearTimeout(aiInlinePollTimer)
})

// 监听 path 参数变化(切换详情时);watch 在组件卸载时自动解绑,无内存泄漏。
watch(() => route.params.id, async (n, o) => {
  if (n !== o && route.name === 'article-detail') {
    clearPollTimer()
    clearInlinePollTimer()
    // AI 单张生图在途轮询也要清并作废落点:否则上一篇的完成回调会把 A 的图插进(已被 load 重置为 B 的)
    // 同一个常驻编辑器,造成跨文章污染 + 假"已插入"提示。
    if (aiInlinePollTimer) { clearTimeout(aiInlinePollTimer); aiInlinePollTimer = null }
    aiInlinePending.value = false
    aiInlinePromptSnapshot = ''
    richEditorRef.value?.cancelPendingInsert()
    inlinePollStartedAt = 0
    activeJob.value = null
    aiGenerating.value = false
    imageState.value = null
    // 摘要就地编辑态必须随文章切换重置:否则 A 文章的草稿会显示在 B 页面,
    // 此时点保存会把 A 的摘要写进 B(article.value 已变成 B)。
    summaryEditing.value = false
    summaryDraft.value = ''
    await load()
    await resumeRunningJob()
  }
})
</script>

<style scoped>
.article-summary {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  margin: 16px 20px 0;
  padding: 10px 14px;
  background: var(--g-primary-bg-2, rgba(22, 119, 255, 0.06));
  border-left: 3px solid var(--g-primary, #1677ff);
  border-radius: 4px;
  font-size: 13px;
  line-height: 1.7;
  color: var(--g-text-2, #555);
}
.article-summary__label {
  flex-shrink: 0;
  font-weight: 600;
  color: var(--g-primary-active, #1677ff);
}
.article-summary__text {
  flex: 1;
}
.article-summary__edit {
  flex-shrink: 0;
  padding: 0 4px;
  height: auto;
  font-size: 12px;
}
.article-summary--empty {
  background: var(--g-fill-2, #fafafa);
  border-left-color: var(--g-border, #d9d9d9);
}
.article-summary__placeholder {
  flex: 1;
  color: var(--g-text-3, #999);
}
.article-summary__editor {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.article-summary__editor-actions {
  justify-content: flex-end;
}
.content-pane {
  white-space: pre-wrap;
  word-break: break-word;
  font-family: ui-monospace, SFMono-Regular, Menlo, 'Microsoft YaHei', monospace;
  font-size: 13px;
  line-height: 1.7;
  padding: 16px 20px;
  max-height: 70vh;
  overflow-y: auto;
  margin: 0;
  color: var(--g-text-2);
}

/* Markdown 渲染区:复刻站点 article_detail.html 的字号/间距,看到的就是站点会显示的 */
.md-rendered {
  padding: 20px 28px 28px;
  max-height: 70vh;
  overflow-y: auto;
  font-size: 15px;
  line-height: 1.85;
  color: var(--g-text-1);
}
.md-rendered :deep(h1) { font-size: 28px; margin: 1.2em 0 0.6em; font-weight: 700; }
.md-rendered :deep(h2) { font-size: 22px; margin: 1.4em 0 0.5em; font-weight: 600; }
.md-rendered :deep(h3) { font-size: 18px; margin: 1.2em 0 0.4em; font-weight: 600; }
.md-rendered :deep(h4) { font-size: 16px; margin: 1.0em 0 0.4em; font-weight: 600; }
.md-rendered :deep(p) { margin: 0.9em 0; }
.md-rendered :deep(a) { color: var(--g-primary); text-decoration: underline; text-underline-offset: 3px; }
.md-rendered :deep(ul), .md-rendered :deep(ol) { padding-left: 1.6em; margin: 0.9em 0; }
.md-rendered :deep(li) { margin: 0.3em 0; }
.md-rendered :deep(blockquote) {
  margin: 1.2em 0; padding: 8px 16px;
  border-left: 4px solid var(--g-primary);
  background: var(--g-bg-subtle, #f8fafc);
  border-radius: 0 6px 6px 0;
  color: var(--g-text-2);
}
.md-rendered :deep(code) {
  background: var(--g-bg-subtle, #f1f5f9); padding: 2px 6px; border-radius: 4px;
  font-size: 0.9em; font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}
.md-rendered :deep(pre) {
  background: #0f172a; color: #e2e8f0; padding: 14px 18px;
  border-radius: 6px; overflow-x: auto; margin: 1.2em 0;
}
.md-rendered :deep(pre code) { background: transparent; padding: 0; color: inherit; }
.md-rendered :deep(img) { max-width: 100%; display: block; margin: 1.4em auto; border-radius: 6px; }
.md-rendered :deep(.inline-img-pending) {
  margin: 1.4em auto;
  padding: 24px 20px;
  border: 1px dashed #c7d2fe;
  border-radius: 8px;
  background: linear-gradient(180deg, #f5f7ff 0%, #eef2ff 100%);
  text-align: center;
  color: #4338ca;
  max-width: 480px;
}
.md-rendered :deep(.inline-img-pending__spinner) {
  width: 28px;
  height: 28px;
  margin: 0 auto 10px;
  border-radius: 50%;
  border: 3px solid #c7d2fe;
  border-top-color: #4f46e5;
  animation: inline-img-spin 0.9s linear infinite;
}
.md-rendered :deep(.inline-img-pending__text) {
  font-size: 13px;
  font-weight: 500;
}
.md-rendered :deep(.inline-img-pending__hint) {
  margin-top: 4px;
  font-size: 11px;
  color: #6b7280;
}
@keyframes inline-img-spin {
  to { transform: rotate(360deg); }
}
.md-rendered :deep(table) { border-collapse: collapse; width: 100%; margin: 1.2em 0; font-size: 14px; }
.md-rendered :deep(th), .md-rendered :deep(td) {
  border: 1px solid var(--g-border-light); padding: 8px 10px; text-align: left;
}
.md-rendered :deep(th) { background: var(--g-bg-subtle, #f8fafc); font-weight: 600; }
.md-rendered :deep(hr) { border: 0; border-top: 1px solid var(--g-border-light); margin: 1.8em 0; }

.md-toolbar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 6px;
  padding: 6px 10px;
  background: var(--g-bg-subtle, #f7f8fa);
  border: 1px solid var(--g-border-light, #eef0f3);
  border-radius: 6px 6px 0 0;
  border-bottom: none;
}
.md-toolbar__hint {
  flex: 1;
  font-size: 11px;
  color: var(--g-text-4, #8c8c8c);
  text-align: right;
  margin-left: 8px;
}

.cover-box {
  background: var(--g-bg-subtle); border-radius: 6px; overflow: hidden;
  aspect-ratio: 16 / 9; display: flex; align-items: center; justify-content: center;
  margin-bottom: 10px;
}
.cover-img { width: 100%; height: 100%; object-fit: cover; display: block; }
.cover-placeholder { color: var(--g-text-4); text-align: center; padding: 12px; }
.cover-placeholder__icon { font-size: 48px; color: var(--g-text-4); }
.cover-placeholder__hint { font-size: 12px; margin-top: 6px; }
.cover-actions { display: flex; gap: 8px; }
.cover-tip { font-size: 11px; color: var(--g-text-4); margin-top: 8px; }
.cover-tip--badge { margin-top: 10px; }

.cover-picker__toolbar { display: flex; align-items: center; gap: 10px; margin-bottom: 12px; }
.cover-picker__hint { font-size: 12px; color: var(--g-text-3); }
.cover-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 10px; max-height: 60vh; overflow-y: auto; padding: 2px; }
.cover-grid__item {
  position: relative; border: 1px solid var(--g-border); border-radius: 8px; overflow: hidden;
  cursor: pointer; background: var(--g-bg-card); transition: all .15s;
}
.cover-grid__item:hover {
  border-color: var(--g-primary); transform: translateY(-1px);
  box-shadow: 0 4px 12px rgba(15, 23, 42, .08);
}
.cover-grid__item img { width: 100%; aspect-ratio: 16 / 9; object-fit: cover; display: block; background: var(--g-bg-subtle); }
.cover-grid__name { padding: 4px 8px; font-size: 11px; color: var(--g-text-2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cover-grid__src {
  position: absolute; top: 6px; right: 6px;
  background: linear-gradient(135deg, #818cf8, #6366f1); color: #fff;
  font-size: 10px; line-height: 1; padding: 3px 6px; border-radius: 4px; font-weight: 600;
}

/* 发布弹窗辅助提示 */
.publish-hint {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-4);
  line-height: 1.55;
}
.publish-hint--warn {
  color: #d97706;
}
.publish-hint--placeholder {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 18px 16px;
  border: 1px dashed var(--g-border-light, #e2e8f0);
  border-radius: 6px;
  background: var(--g-bg-subtle, #f8fafc);
  color: var(--g-text-4);
  font-size: 13px;
}
.publish-hint--placeholder .i-mdi-arrow-up {
  font-size: 14px;
}
.link-blue {
  color: var(--g-primary, #2563eb);
  cursor: pointer;
}
.link-blue:hover {
  text-decoration: underline;
}
@media (max-width: 768px) {
  .article-detail-page :deep(.ant-page-header-heading) { align-items: flex-start; flex-wrap: wrap; }
  .article-detail-page :deep(.ant-page-header-heading-extra) { width: 100%; margin-inline-start: 0; }
  .article-detail-page :deep(.ant-page-header-heading-extra .ant-space) { flex-wrap: wrap; }
  .md-rendered { padding: 16px; font-size: 14px; }
  .content-pane { padding: 14px; }
}
@media (max-width: 480px) {
  .cover-actions,
  .cover-picker__toolbar { align-items: stretch; flex-direction: column; }
  .cover-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
