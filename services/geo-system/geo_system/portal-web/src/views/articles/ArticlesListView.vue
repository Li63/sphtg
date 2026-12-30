<template>
  <div class="page-wrap">
    <PageHeader eyebrow="03 文章创作" title="文章管理" subtitle="企业自管,创建即可直接编辑、发布" />
    <a-card>
      <FilterToolbar>
        <a-space wrap>
          <a-input v-model:value="keyword" placeholder="搜索标题" allow-clear style="width: 240px" @press-enter="reload" />
          <a-select v-if="authStore.canManage" v-model:value="status" allow-clear placeholder="状态" style="width: 140px" @change="onStatusFilter">
            <a-select-option value="approved">未发布</a-select-option>
            <a-select-option value="published">已发布</a-select-option>
            <a-select-option value="needs_review">生成待确认</a-select-option>
          </a-select>
          <a-select
            v-model:value="categoryFilter"
            allow-clear
            placeholder="全部分类"
            style="width: 150px"
            :options="categoryOptions"
            @change="onCategoryFilter"
          />
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
        <template v-if="authStore.canManage" #actions>
          <a-button @click="openManual">
            <template #icon><i class="i-mdi-pencil" /></template>
            手动写文章
          </a-button>
          <a-button type="primary" @click="$router.push({ name: 'article-generate' })">
            <template #icon><i class="i-mdi-creation" /></template>
            AI 生成文章
          </a-button>
        </template>
      </FilterToolbar>

      <!-- 批量任务过滤提示 -->
      <a-alert
        v-if="batchTaskId"
        :type="generationReviewOnly ? 'warning' : 'info'"
        show-icon
        closable
        class="mb-3"
        :message="generationReviewOnly
          ? `当前仅显示批量任务 #${batchTaskId} 保留的失败文章`
          : `当前仅显示批量任务 #${batchTaskId} 产出的文章`"
        :description="generationReviewOnly ? '请逐篇打开检查正文；质量待确认稿可由企业管理员确认成功，计费暂缓稿不能直接放行。' : undefined"
        @close="clearBatchFilter"
      />

      <!-- 批量操作条:只有有勾选时才显示 -->
      <div v-if="authStore.canManage && selectedRowKeys.length" class="batch-bar">
        <span class="batch-bar__count">已选 {{ selectedRowKeys.length }} 条</span>
        <a-select
          v-model:value="moveTargetId"
          placeholder="选择目标分类"
          style="width: 150px"
          :options="moveOptions"
          allow-clear
        />
        <a-button :disabled="moveTargetId === undefined" :loading="moving" @click="onMoveCategory">
          <template #icon><i class="i-mdi-folder-move" /></template>
          移动到分类
        </a-button>
        <a-popconfirm
          title="生成新分享链接后，这些文章之前的分享链接会立即失效。继续？"
          ok-text="生成链接"
          cancel-text="取消"
          @confirm="shareArticles(selectedRowKeys)"
        >
          <a-button :loading="sharing">
            <template #icon><i class="i-mdi-link-variant" /></template>
            分享文章
          </a-button>
        </a-popconfirm>
        <a-button type="primary" @click="openBatchDispatch">
          <template #icon><i class="i-mdi-share-variant" /></template>
          批量分发媒体
        </a-button>
        <a-button v-if="selfmediaEnabled" @click="openBatchSelfMedia">
          <template #icon><i class="i-mdi-send" /></template>
          批量发布到自媒体
        </a-button>
        <a-button v-if="customSiteEnabled" @click="openBatchCustomSite">
          <template #icon><i class="i-mdi-web" /></template>
          批量发官网
        </a-button>
        <a-button v-if="customSiteEnabled" :loading="copyingPublished" @click="copySelectedPublished">复制发布链接</a-button>
        <a-popconfirm :title="`确认删除选中的 ${selectedRowKeys.length} 篇文章?已发布的将从站内列表移除`"
          ok-text="确认删除" cancel-text="取消" @confirm="onBulkDelete">
          <a-button danger :loading="bulkDeleting">
            <template #icon><i class="i-mdi-delete-sweep" /></template>
            批量删除
          </a-button>
        </a-popconfirm>
        <a-button @click="selectedRowKeys = []">取消选择</a-button>
      </div>

      <a-alert v-if="websiteFailed" type="warning" message="发布链接暂时加载失败" show-icon>
        <template #action><a-button size="small" @click="refreshLinks">重试</a-button></template>
      </a-alert>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        :row-selection="!authStore.canManage || generationReviewOnly ? undefined : {
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
        }"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
        row-key="id"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'title'">
            <div>{{ record.title }}</div>
            <div v-for="link in websiteLinks[record.id]" :key="link.id" class="article-website">
              <span>{{ link.site_name || '网站发布' }}</span>
              <WebsiteLink :item="link" compact />
            </div>
            <div v-if="record.summary" class="row-summary">{{ record.summary }}</div>
            <div
              v-if="record.generation_status === 'needs_review' || record.generation_status === 'billing_hold'"
              class="row-generation-note"
            >{{ record.review_note || '生成结果需要人工检查' }}</div>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record)">{{ statusLabel(record) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'images'">
            <a-tag :color="imageStateColor(record.id)" :bordered="false" style="font-size: 11px">{{ imageStateLabel(record.id) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'source'">
            <a-tag v-if="record.ai_generated" color="blue" :bordered="false" style="font-size: 11px">AI</a-tag>
            <a-tag v-else color="default" :bordered="false" style="font-size: 11px">手动</a-tag>
          </template>
          <template v-else-if="column.key === 'category'">
            <a-tag v-if="record.category_id && categoryName(record.category_id)" color="geekblue" :bordered="false">
              {{ categoryName(record.category_id) }}
            </a-tag>
            <span v-else class="text-gray-300">—</span>
          </template>
          <template v-else-if="column.key === 'share'">
            <a-button v-if="activeShares[record.id]?.available" type="link" size="small" @click="showExistingShare(record.id)">
              查看链接
            </a-button>
            <a-tooltip v-else-if="activeShares[record.id]" title="该链接创建于升级前，无法安全恢复；请重新分享">
              <a-tag color="orange" :bordered="false">需重新分享</a-tag>
            </a-tooltip>
            <span v-else class="text-gray-300">—</span>
          </template>
          <template v-else-if="column.key === 'generated_at'">
            {{ formatDateTime(record.generated_at || record.created_at) }}
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space wrap>
              <a-button type="link" @click="$router.push({ name: 'article-detail', params: { id: record.id } })">查看</a-button>
              <a-button
                v-if="authStore.canManage && !generationReviewOnly"
                type="link"
                :class="{ 'short-video-view-action': record.short_video_script_status === 'ready' }"
                :loading="!!shortVideoGenerating[record.id]"
                :disabled="record.short_video_script_status === 'generating'"
                @click="onShortVideoScript(record)"
              >{{ shortVideoActionLabel(record) }}</a-button>
              <a-button
                v-if="record.short_video_script_status === 'ready' && record.conversion_content_type === 'short_video'"
                type="link"
                :href="`https://cg.shanxiqilaike.com/short-video/composer?geo_article_id=${record.id}`"
                target="_blank"
                rel="noopener noreferrer"
              >生成短视频</a-button>
              <a-button v-if="authStore.canManage && (record.status === 'approved' || record.status === 'published')"
                type="link"
                @click="$router.push({ name: 'article-publish', params: { id: record.id } })">发布</a-button>
              <a-button
                v-if="authStore.canManage && selfmediaEnabled && (record.status === 'approved' || record.status === 'published')"
                type="link"
                @click="openSelfMedia(record)">自媒体</a-button>
              <a-button
                v-if="authStore.canManage && customSiteEnabled && (record.status === 'approved' || record.status === 'published')"
                type="link"
                @click="openCustomSite(record)">发官网</a-button>
              <a-popconfirm
                v-if="authStore.canManage && !generationReviewOnly"
                title="生成新分享链接后，该文章之前的分享链接会立即失效。继续？"
                ok-text="生成链接"
                cancel-text="取消"
                @confirm="shareArticles([record.id])"
              >
                <a-button type="link">分享</a-button>
              </a-popconfirm>
              <a-popconfirm
                v-if="authStore.canManage && !generationReviewOnly"
                :title="deleteConfirmTip(record)"
                ok-text="确认删除" cancel-text="取消"
                @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal
      v-if="authStore.canManage"
      v-model:open="conversionTemplateOpen"
      title="选择文案模板"
      width="760px"
      ok-text="确认并生成"
      cancel-text="取消"
      :confirm-loading="conversionConfirmLoading"
      :ok-button-props="{ disabled: !selectedConversionTemplateKey || conversionTemplatesLoading }"
      @ok="confirmConversion"
    >
      <a-alert
        type="warning"
        show-icon
        class="mb-3"
        message="每篇文章只能生成一种文案，生成成功后模板和内容均不可修改。"
      />
      <a-spin :spinning="conversionTemplatesLoading">
        <a-radio-group v-model:value="selectedConversionTemplateKey" class="conversion-template-grid">
          <label
            v-for="item in conversionTemplates"
            :key="item.key"
            class="conversion-template-card"
            :class="{ 'conversion-template-card--selected': selectedConversionTemplateKey === item.key }"
          >
            <a-radio :value="item.key" />
            <span class="conversion-template-card__content">
              <span class="conversion-template-card__head">
                <strong>{{ item.name }}</strong>
                <a-tag :color="item.content_type === 'short_video' ? 'purple' : item.content_type === 'xiaohongshu' ? 'red' : 'blue'" :bordered="false">
                  {{ item.content_type === 'short_video' ? '短视频' : item.content_type === 'xiaohongshu' ? '小红书' : item.content_type }}
                </a-tag>
              </span>
              <span class="conversion-template-card__style">{{ item.style }}</span>
              <span class="conversion-template-card__words">正文 {{ item.word_count }}</span>
            </span>
          </label>
        </a-radio-group>
        <a-empty v-if="!conversionTemplatesLoading && !conversionTemplates.length" description="暂无可用文案模板" />
      </a-spin>
    </a-modal>

    <!-- 批量分发媒体:复用文章详情页同款弹窗,传多篇 articleIds。
         非"已审批/已发布"的文章会被后端逐篇跳过并提示,不影响其余文章。 -->
    <MediaSquareModal
      v-if="authStore.canManage"
      v-model:open="batchDispatchOpen"
      :article-ids="selectedRowKeys"
      @submitted="onBatchDispatchSubmitted"
    />

    <!-- 自媒体发文:行内单篇(article-id)与批量条多篇(article-ids)共用一个弹窗实例,
         打开前由 openSelfMedia / openBatchSelfMedia 互斥地填好对应参数 -->
    <SelfMediaPublishModal
      v-if="authStore.canManage && selfmediaEnabled"
      v-model:open="selfMediaOpen"
      :article-id="selfMediaArticleId"
      :article-ids="selfMediaBatchIds"
      :article-titles="selfMediaTitles"
    />

    <!-- 发官网 / 自定义站点:行内单篇(article-id)与批量条多篇(article-ids)共用一个弹窗实例 -->
    <CustomSitePublishModal
      v-if="authStore.canManage && customSiteEnabled"
      v-model:open="customSiteOpen"
      :article-id="customSiteArticleId"
      :article-ids="customSiteBatchIds"
      :article-titles="selfMediaTitles"
      @submitted="onCustomSiteSubmitted"
    />

    <a-modal v-model:open="shareResultOpen" title="文章分享链接" width="760px" :footer="null">
      <div class="share-result-head">
        <span>链接将在 7 天后失效；再次分享同篇文章会使旧链接失效。</span>
        <a-button v-if="shareResults.length > 1" type="primary" @click="copyAllShareLinks">复制全部</a-button>
      </div>
      <div class="share-result-list">
        <div v-for="item in shareResults" :key="item.article_id" class="share-result-row">
          <div class="share-result-main">
            <strong>{{ item.title }}</strong>
            <a :href="absoluteShareURL(item.share_path)" target="_blank" rel="noopener noreferrer">
              {{ absoluteShareURL(item.share_path) }}
            </a>
            <span>有效期至 {{ formatShareTime(item.expires_at) }}</span>
          </div>
          <a-space>
            <a-button size="small" @click="copyText(absoluteShareURL(item.share_path))">复制</a-button>
            <a-button size="small" :href="absoluteShareURL(item.share_path)" target="_blank">预览</a-button>
          </a-space>
        </div>
      </div>
    </a-modal>

    <!-- 手动写文章:落库即 approved;走通用文章详情页的编辑/发布流程 -->
    <a-modal v-if="authStore.canManage" v-model:open="manualOpen" title="手动写文章" width="780px"
      :confirm-loading="manualSaving" @ok="onSaveManual" ok-text="保存">
      <a-form layout="vertical">
        <a-form-item label="标题" required>
          <a-input v-model:value="manualForm.title" placeholder="文章标题" />
        </a-form-item>
        <a-form-item label="摘要(可空)">
          <a-textarea v-model:value="manualForm.summary" :rows="2" placeholder="一句话简介,会用作 OG 描述、文章卡片摘要等" />
        </a-form-item>
        <a-form-item label="封面图(可空)">
          <a-input v-model:value="manualForm.cover_url" placeholder="https://...,也可保存后到详情页选图库" />
        </a-form-item>
        <a-form-item label="分类(可空)">
          <a-select v-model:value="manualForm.category_id" allow-clear placeholder="选择分类(可不选)" :options="categoryOptions" />
        </a-form-item>
        <a-form-item label="正文(Markdown)" required>
          <a-textarea v-model:value="manualForm.content_md" :rows="14"
            placeholder="支持 Markdown 语法。# 一级标题、## 二级标题、**加粗**、[链接](url) 等" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { isInsufficientCreditsError } from '@/api/client'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { useRoute, useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import MediaSquareModal from '@/views/publish/MediaSquareModal.vue'
import SelfMediaPublishModal from '@/views/selfMedia/SelfMediaPublishModal.vue'
import WebsiteLink from '@/views/customsite/WebsiteLink.vue'
import { copyLinkText as copyText, copyPublishedLinks, useWebsiteLinks } from '@/views/customsite/websiteLinks'
import { customSitesApi } from '@/api/customSites'
import CustomSitePublishModal from '@/views/customsite/CustomSitePublishModal.vue'
import { useAuthStore } from '@/stores/auth'
import { promptCertIfBlocked } from '@/utils/certGate'
import { formatDateTime } from '@/utils/dateTime'
import {
  articlesApi,
  IMAGE_STATE_LABELS,
  IMAGE_STATE_COLORS,
  type Article,
  type ArticleConversionTemplate,
  type ArticleShareResult,
  type ImageState,
} from '@/api/articles'
import { articleCategoriesApi, type ArticleCategory } from '@/api/articleCategories'

const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()
const batchTaskId = ref<number | undefined>()
const generationReviewOnly = ref(false)

// 注:模型 / token 等 LLM 技术细节不在企业客户 UI 暴露,后端继续记录用于内部计费/诊断
const defaultColumns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '标题', dataIndex: 'title', key: 'title' },
  { title: '来源', key: 'source', width: 80 },
  { title: '分类', key: 'category', width: 120 },
  { title: '状态', key: 'status', width: 110 },
  { title: '配图', key: 'images', width: 110 },
  { title: '分享链接', key: 'share', width: 100 },
  { title: '生成时间', dataIndex: 'generated_at', key: 'generated_at', width: 180 },
  { title: '操作', key: 'actions', width: 480 },
]
const generationReviewColumns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '标题与失败原因', dataIndex: 'title', key: 'title' },
  { title: '生成状态', key: 'status', width: 130 },
  { title: '生成时间', dataIndex: 'generated_at', key: 'generated_at', width: 180 },
  { title: '操作', key: 'actions', width: 80 },
]
const columns = computed(() => {
  const base = generationReviewOnly.value ? generationReviewColumns : defaultColumns
  if (authStore.canManage) return base
  return base
    .filter((column) => column.key !== 'status')
    .map((column) => column.key === 'actions' ? { ...column, width: generationReviewOnly.value ? 80 : 180 } : column)
})

const rows = ref<Article[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const status = ref<string | undefined>()
const categoryFilter = ref<number | undefined>()
const loading = ref(false)
const shortVideoGenerating = ref<Record<number, boolean>>({})
const conversionTemplateOpen = ref(false)
const conversionTemplatesLoading = ref(false)
const conversionTemplates = ref<ArticleConversionTemplate[]>([])
const selectedConversionTemplateKey = ref<string>()
const conversionArticle = ref<Article | null>(null)

const conversionConfirmLoading = computed(() => {
  const articleId = conversionArticle.value?.id
  return articleId ? !!shortVideoGenerating.value[articleId] : false
})

function shortVideoActionLabel(record: Article): string {
  if (record.short_video_script_status === 'ready') return '查看转换文案'
  if (record.short_video_script_status === 'generating') return '生成中'
  if (record.short_video_script_status === 'failed') return '重新生成'
  return '转换文案'
}

async function onShortVideoScript(record: Article) {
  if (record.short_video_script_status === 'ready') {
    await router.push({ name: 'article-short-video-script', params: { id: record.id } })
    return
  }
  if (record.short_video_script_status === 'generating' || shortVideoGenerating.value[record.id]) return
  conversionArticle.value = record
  selectedConversionTemplateKey.value = record.conversion_template_key || undefined
  conversionTemplateOpen.value = true
  if (conversionTemplatesLoading.value) return
  conversionTemplatesLoading.value = true
  try {
    const { data } = await articlesApi.listConversionTemplates()
    conversionTemplates.value = data.items || []
    if (!conversionTemplates.value.some((item) => item.key === selectedConversionTemplateKey.value)) {
      selectedConversionTemplateKey.value = undefined
    }
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e.response?.data?.error || '文案模板加载失败，请重试')
  } finally {
    conversionTemplatesLoading.value = false
  }
}

async function confirmConversion() {
  const record = conversionArticle.value
  const templateKey = selectedConversionTemplateKey.value
  if (!record || !templateKey) {
    message.warning('请选择文案模板')
    return
  }
  conversionTemplateOpen.value = false
  shortVideoGenerating.value = { ...shortVideoGenerating.value, [record.id]: true }
  record.short_video_script_status = 'generating'
  record.conversion_template_key = templateKey
  try {
    await articlesApi.generateShortVideoScript(record.id, templateKey)
    record.short_video_script_status = 'ready'
    message.success('转换文案已生成')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string; code?: string } } }
    const code = e.response?.data?.code
    if (code === 'short_video_script_exists') {
      record.short_video_script_status = 'ready'
      message.info(e.response?.data?.error || '转换文案已生成，请点击查看')
      return
    }
    if (code === 'short_video_script_generating') {
      record.short_video_script_status = 'generating'
      message.info(e.response?.data?.error || '转换文案正在生成，请稍后刷新')
      return
    }
    record.short_video_script_status = 'failed'
    if (!isInsufficientCreditsError(err)) {
      message.error(e.response?.data?.error || '转换文案生成失败，请重试')
    }
  } finally {
    const next = { ...shortVideoGenerating.value }
    delete next[record.id]
    shortVideoGenerating.value = next
  }
}

// 文章分类:顶部筛选下拉 / 列表「分类」列 / 批量移动到分类 共用一份数据。
const categories = ref<ArticleCategory[]>([])
const categoryOptions = computed(() => categories.value.map((c) => ({ value: c.id, label: c.name })))
// 批量移动目标多一个「未分类(移出)」= 0,让用户能把文章移出分类。
const moveOptions = computed(() => [
  { value: 0, label: '未分类(移出分类)' },
  ...categories.value.map((c) => ({ value: c.id, label: c.name })),
])
function categoryName(id: number): string {
  return categories.value.find((c) => c.id === id)?.name || ''
}
async function loadCategories() {
  try {
    const { data } = await articleCategoriesApi.list()
    categories.value = data.items
  } catch {
    categories.value = [] // 静默,不影响文章列表主流程
  }
}
function onStatusFilter() {
  page.value = 1
  reload()
}
function onCategoryFilter() {
  page.value = 1
  reload()
}
// 从 query 联动:支持 /articles?batch_task_id=123 跳转过滤
function syncFromRoute() {
  const v = route.query.batch_task_id
  if (typeof v === 'string') {
    const n = parseInt(v, 10)
    batchTaskId.value = Number.isFinite(n) && n > 0 ? n : undefined
  } else {
    batchTaskId.value = undefined
  }
  generationReviewOnly.value = batchTaskId.value !== undefined && route.query.generation_review === '1'
}
syncFromRoute()
watch(() => [route.query.batch_task_id, route.query.generation_review], () => {
  syncFromRoute()
  page.value = 1
  reload()
})
function clearBatchFilter() {
  router.replace({ query: { ...route.query, batch_task_id: undefined, generation_review: undefined } })
}

function statusColor(record: Article): string {
  if (record.generation_status === 'billing_hold') return 'red'
  if (record.generation_status === 'needs_review') return 'orange'
  if (hasWebsiteResult(record.id)) return 'green'
  switch (record.status) {
    case 'published': return 'green'
    case 'approved': return 'blue'
  }
  // 历史脏数据兜底:迁移漏掉的 draft/reviewing/rejected 仍按"未发布"展示,不阻塞用户操作
  return 'default'
}

// 企业自管模式下只剩"未发布 / 已发布"两态;后端 status 仍保留五态便于灰度回滚和审计
function statusLabel(record: Article): string {
  if (record.generation_status === 'billing_hold') return '计费暂缓'
  if (record.generation_status === 'needs_review') return '生成待确认'
  if (record.status === 'published' || hasWebsiteResult(record.id)) return '已发布'
  return '未发布'
}

async function reload() {
  loading.value = true
  try {
    const isNeedsReviewFilter = status.value === 'needs_review'
    const { data } = await articlesApi.list({
      keyword: keyword.value || undefined,
      // 批次“查看失败文章”只看已实际保存的 draft；generation_status 再区分质量待确认/计费暂缓。
      status: generationReviewOnly.value
        ? 'draft'
        : (isNeedsReviewFilter ? undefined : (status.value || undefined)),
      generation_status: isNeedsReviewFilter ? 'needs_review' : undefined,
      category_id: categoryFilter.value,
      batch_task_id: batchTaskId.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
    // 仅对当前页文章批量查一次配图状态(不阻塞表格渲染),用于「配图」列标签。
    void loadImageStates(rows.value.map((r) => r.id))
    void loadActiveShares(rows.value.map((r) => r.id))
  } finally {
    loading.value = false
  }
}

// ── 配图状态列 ───────────────────────────────────────────────────────────
// 当前页文章 id → 配图状态(generating / failed / ready / none)。缺省视为 none(无配图任务)。
const imageStates = ref<Record<number, ImageState>>({})
async function loadImageStates(ids: number[]) {
  const list = ids.filter((id) => id > 0)
  if (!list.length) { imageStates.value = {}; return }
  try {
    const { data } = await articlesApi.imageStatus(list)
    const next: Record<number, ImageState> = {}
    for (const [k, v] of Object.entries(data.statuses || {})) next[Number(k)] = v.state
    imageStates.value = next
  } catch {
    imageStates.value = {} // 查询失败不影响列表主流程
  }
}
function imageStateOf(id: number): ImageState {
  return imageStates.value[id] ?? 'none'
}
function imageStateLabel(id: number): string {
  return IMAGE_STATE_LABELS[imageStateOf(id)]
}
function imageStateColor(id: number): string {
  return IMAGE_STATE_COLORS[imageStateOf(id)] || 'default'
}

// 已发布的需要让用户意识到不会反向撤回外部平台内容
function deleteConfirmTip(r: Article): string {
  if (r.status === 'published') {
    return '该文章已发布。删除只是从站内列表移除,已分发到外部平台的内容不会自动撤回。确认?'
  }
  return '确认删除该文章?'
}

async function onDelete(r: Article) {
  try {
    await articlesApi.remove(r.id)
    message.success('已删除')
    reload()
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '删除失败')
  }
}

// 批量
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)
const sharing = ref(false)
const shareResultOpen = ref(false)
const shareResults = ref<ArticleShareResult[]>([])
const activeShares = ref<Record<number, ArticleShareResult>>({})

async function loadActiveShares(ids: number[]) {
  if (!ids.length) { activeShares.value = {}; return }
  try {
    const { data } = await articlesApi.listShares(ids)
    activeShares.value = Object.fromEntries(data.items.map((item) => [item.article_id, item]))
  } catch {
    activeShares.value = {}
  }
}

function showExistingShare(articleId: number) {
  const item = activeShares.value[articleId]
  if (!item?.available) return
  shareResults.value = [item]
  shareResultOpen.value = true
}

function absoluteShareURL(path: string): string {
  return new URL(path, window.location.origin).toString()
}

function formatShareTime(value: string): string {
  return formatDateTime(value)
}

async function copyAllShareLinks() {
  const text = shareResults.value
    .map((item) => `${item.title}\n${absoluteShareURL(item.share_path)}`)
    .join('\n\n')
  await copyText(text)
}

async function shareArticles(ids: number[]) {
  if (!ids.length || sharing.value) return
  sharing.value = true
  try {
    const { data } = await articlesApi.share([...ids])
    shareResults.value = data.items
    for (const item of data.items) activeShares.value[item.article_id] = item
    shareResultOpen.value = true
    message.success(`已生成 ${data.items.length} 个分享链接`)
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '生成分享链接失败')
  } finally {
    sharing.value = false
  }
}
async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await articlesApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '批量删除失败')
  } finally {
    bulkDeleting.value = false
  }
}

// 批量移动到分类(目标=0 表示移出分类/未分类);移动后刷新列表与分类计数。
const moveTargetId = ref<number | undefined>(undefined)
const moving = ref(false)
async function onMoveCategory() {
  if (moveTargetId.value === undefined || !selectedRowKeys.value.length) return
  moving.value = true
  try {
    const { data } = await articlesApi.setCategoryBulk(selectedRowKeys.value, moveTargetId.value)
    const where = moveTargetId.value ? `到「${categoryName(moveTargetId.value)}」` : '出分类'
    message.success(`已移动 ${data.moved} 篇${where}`)
    selectedRowKeys.value = []
    moveTargetId.value = undefined
    await Promise.all([reload(), loadCategories()])
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '移动失败')
  } finally {
    moving.value = false
  }
}

// 批量分发媒体
const batchDispatchOpen = ref(false)
// 与后端 maxArticlesPerBatch 一致:超量提前拦,避免选完媒体才在提交时被后端打回。
const MAX_BATCH_ARTICLES = 200
function openBatchDispatch() {
  if (!selectedRowKeys.value.length) return
  if (selectedRowKeys.value.length > MAX_BATCH_ARTICLES) {
    message.warning(`单次最多分发 ${MAX_BATCH_ARTICLES} 篇文章,请减少选择后分批提交`)
    return
  }
  // 事前门控:未认证企业投放必被后端拦,先弹"去认证"引导,避免选完媒体填完表单才在提交时撞墙。
  if (promptCertIfBlocked(authStore.tenant?.cert_status, router)) return
  batchDispatchOpen.value = true
}
function onBatchDispatchSubmitted() {
  batchDispatchOpen.value = false
  selectedRowKeys.value = []
  reload()
}

// 发布到自媒体(单篇 / 批量):未开通的企业整个入口隐藏。自媒体发文免审核、免企业认证,
// 不走 promptCertIfBlocked(发的是企业自有账号,开通权限本身即授权)。
const selfmediaEnabled = computed(() => authStore.tenant?.selfmedia_enabled === 1)
const selfMediaOpen = ref(false)
const selfMediaArticleId = ref<number | undefined>(undefined)
const selfMediaBatchIds = ref<number[]>([])
// 标题映射只覆盖当前页 rows(跨页勾选的回落「文章 #id」展示,不影响提交)。
const selfMediaTitles = computed<Record<number, string>>(() => {
  const m: Record<number, string> = {}
  for (const r of rows.value) m[r.id] = r.title
  return m
})
function openSelfMedia(record: Article) {
  selfMediaBatchIds.value = []
  selfMediaArticleId.value = record.id
  selfMediaOpen.value = true
}
// 浏览器发文逐篇串行(单租户并发=1),一次塞太多会排队数小时,前端先拦。
const MAX_SELFMEDIA_BATCH = 50
function openBatchSelfMedia() {
  if (!selectedRowKeys.value.length) return
  if (selectedRowKeys.value.length > MAX_SELFMEDIA_BATCH) {
    message.warning(`自媒体批量发布单次最多 ${MAX_SELFMEDIA_BATCH} 篇,请减少选择后分批提交`)
    return
  }
  selfMediaArticleId.value = undefined
  selfMediaBatchIds.value = [...selectedRowKeys.value]
  selfMediaOpen.value = true
}

// 发布到官网 / 自定义站点(单篇 / 批量):未开通的企业整个入口隐藏。
const customSiteEnabled = computed(() => authStore.tenant?.custom_site_enabled === 1)
const { links: websiteLinks, failed: websiteFailed, reload: refreshLinks } = useWebsiteLinks(() =>
  customSiteEnabled.value && !generationReviewOnly.value ? rows.value.map(row => row.id) : [])
function hasWebsiteResult(id: number) {
  return websiteLinks.value[id]?.some(item => !item.preview && item.status === 'success' && item.published_url)
}
const copyingPublished = ref(false)
async function copySelectedPublished() {
  const ids = selectedRowKeys.value.slice()
  if (!ids.length) return
  copyingPublished.value = true
  try {
    const results = []
    for (let offset = 0; offset < ids.length; offset += 200) {
      const { data } = await customSitesApi.articleLinks(ids.slice(offset, offset + 200))
      results.push(...data.items)
    }
    await copyPublishedLinks(results)
  } catch {
    message.error('读取发布链接失败，请重试')
  } finally {
    copyingPublished.value = false
  }
}
const customSiteOpen = ref(false)
const customSiteArticleId = ref<number | undefined>(undefined)
const customSiteBatchIds = ref<number[]>([])
function openCustomSite(record: Article) {
  customSiteBatchIds.value = []
  customSiteArticleId.value = record.id
  customSiteOpen.value = true
}
function openBatchCustomSite() {
  if (!selectedRowKeys.value.length) return
  customSiteArticleId.value = undefined
  customSiteBatchIds.value = [...selectedRowKeys.value]
  customSiteOpen.value = true
}
function onCustomSiteSubmitted() {
  if (customSiteBatchIds.value.length) {
    selectedRowKeys.value = []
  }
  reload()
}

// 手动写文章
const manualOpen = ref(false)
const manualSaving = ref(false)
const manualForm = reactive({
  title: '',
  summary: '',
  cover_url: '',
  content_md: '',
  category_id: undefined as number | undefined,
})
function openManual() {
  manualForm.title = ''
  manualForm.summary = ''
  manualForm.cover_url = ''
  manualForm.content_md = ''
  manualForm.category_id = undefined
  manualOpen.value = true
}
async function onSaveManual() {
  const title = manualForm.title.trim()
  const md = manualForm.content_md.trim()
  if (!title) { message.warning('标题必填'); return }
  if (!md) { message.warning('正文必填'); return }
  manualSaving.value = true
  try {
    const { data } = await articlesApi.create({
      title,
      content_md: md,
      summary: manualForm.summary.trim() || undefined,
      cover_url: manualForm.cover_url.trim() || undefined,
      category_id: manualForm.category_id,
    })
    message.success('已保存,接下来可在详情页继续编辑、配图、发布')
    manualOpen.value = false
    // 直接进详情页;详情页本来就有"编辑 / 发布"等流程,沿用即可
    router.push({ name: 'article-detail', params: { id: data.id } })
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '保存失败')
  } finally {
    manualSaving.value = false
  }
}

onMounted(() => {
  reload()
  loadCategories()
})
</script>

<style scoped>
.article-website { display:flex; flex-wrap:wrap; align-items:center; gap: 2px 8px; margin-top: 4px; color: var(--g-text-3); font-size:12px; }
.row-summary {
  margin-top: 2px;
  font-size: 12px;
  color: var(--g-text-3, #999);
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 1;
  overflow: hidden;
  word-break: break-all;
}
.row-generation-note {
  margin-top: 4px;
  color: var(--g-warning, #d97706);
  font-size: 12px;
  line-height: 1.4;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
}
.batch-bar {
  display: flex; align-items: center; gap: 10px;
  padding: 10px 14px; margin-bottom: 12px;
  background: #fef3c7; border: 1px solid #fde68a; border-radius: 8px;
}
.batch-bar__count { font-size: 13px; color: #92400e; font-weight: 500; }
.share-result-head {
  display: flex; align-items: center; justify-content: space-between; gap: 16px;
  margin-bottom: 14px; color: var(--g-text-3, #666);
}
.share-result-list { display: flex; flex-direction: column; gap: 10px; max-height: 480px; overflow: auto; }
.share-result-row {
  display: flex; align-items: center; justify-content: space-between; gap: 16px;
  padding: 12px; border: 1px solid var(--g-border-light, #eee); border-radius: 8px;
}
.share-result-main { min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.share-result-main strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.share-result-main a { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.share-result-main span { font-size: 12px; color: var(--g-text-4, #999); }
.short-video-view-action { color: #fa8c16; }
.short-video-view-action:hover,
.short-video-view-action:focus { color: #d46b08; }
.conversion-template-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  width: 100%;
}
.conversion-template-card {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  min-height: 126px;
  padding: 16px;
  border: 1px solid var(--g-border, #e5e7eb);
  border-radius: 10px;
  background: var(--g-bg-card, #fff);
  cursor: pointer;
  transition: border-color .2s, box-shadow .2s, background .2s;
}
.conversion-template-card:hover {
  border-color: #ffb76b;
  background: #fffaf5;
}
.conversion-template-card--selected {
  border-color: #fa8c16;
  background: #fff7e6;
  box-shadow: 0 0 0 2px rgba(250, 140, 22, .12);
}
.conversion-template-card__content { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 8px; }
.conversion-template-card__head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.conversion-template-card__head strong { color: var(--g-text-1, #111827); font-size: 15px; }
.conversion-template-card__style { color: var(--g-text-2, #4b5563); font-size: 13px; line-height: 1.6; }
.conversion-template-card__words { color: var(--g-text-4, #9ca3af); font-size: 12px; }
@media (max-width: 767px) {
  .conversion-template-grid { grid-template-columns: 1fr; }
}
</style>
