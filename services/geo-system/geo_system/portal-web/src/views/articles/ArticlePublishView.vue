<!--
  ArticlePublishView — 文章「发布」专用页(与「查看/编辑」详情页拆分)。

  背景:文章列表此前「查看」与「发布」两个操作都跳到同一个文章详情页(发布功能内嵌其中),
  二者职责混在一页。这里把「发布」独立成一个聚焦页面:只做"把这篇文章发出去"这件事 ——
  选择发布渠道(外部媒体分发 / 自媒体发布)+ 查看本文已有的分发/发布记录。
  「查看」仍跳详情页,且详情页继续保留发布按钮(发布能力不丢)。

  本页只读地展示文章上下文(封面 / 摘要 / 字数 / 状态),正文编辑请走「查看/编辑全文」回到详情页,
  避免与详情页的编辑能力重复。
-->
<template>
  <div v-if="article" class="page-wrap article-publish-page">
    <a-page-header :title="article.title" @back="$router.back()">
      <template #tags>
        <a-tag :color="statusColor(article.status)">{{ statusLabel(article.status) }}</a-tag>
        <a-tag v-if="imageState && imageState !== 'none'" :color="imageStateColor" :bordered="false">{{ imageStateLabel }}</a-tag>
      </template>
      <template #extra>
        <a-button @click="goDetail">
          <template #icon><i class="i-mdi-file-document-edit-outline" /></template>
          查看 / 编辑全文
        </a-button>
      </template>
      <a-descriptions :column="{ xs: 1, sm: 2, xl: 3 }" size="small">
        <a-descriptions-item label="序号">{{ article.seq_no || article.id }}</a-descriptions-item>
        <a-descriptions-item label="字数">{{ contentWordCount }} 字</a-descriptions-item>
        <a-descriptions-item label="生成时间">{{ formatDateTime(article.generated_at || article.created_at) }}</a-descriptions-item>
      </a-descriptions>
    </a-page-header>

    <a-row :gutter="16">
      <!-- 左:文章上下文(只读)+ 发布渠道 -->
      <a-col :xs="24" :lg="15">
        <a-card size="small" class="mb-3">
          <div class="ctx">
            <div class="ctx__cover">
              <img v-if="safeUrl(article.cover_url)" :src="safeUrl(article.cover_url)" :alt="article.title" />
              <div v-else class="ctx__cover-empty">
                <i class="i-mdi-image-outline" />
                <span>无封面</span>
              </div>
            </div>
            <div class="ctx__meta">
              <div class="ctx__summary" :class="{ 'ctx__summary--empty': !article.summary }">
                {{ article.summary || '暂无摘要 —— 摘要会作为对外分发的导语 / 卡片描述,建议回到详情页补全。' }}
              </div>
            </div>
          </div>
        </a-card>

        <a-card title="选择发布渠道" :body-style="{ paddingTop: '12px' }">
          <a-alert
            v-if="!canPublish"
            type="warning"
            show-icon
            class="mb-3"
            message="该文章当前不可发布"
            description="请回到详情页「查看 / 编辑全文」,编辑并保存定稿后再来发布。"
          />

          <div class="channels">
            <!-- 渠道一:外部媒体分发(媒体广场,送审计费) -->
            <div class="channel" :class="{ 'channel--disabled': !canPublish }">
              <div class="channel__icon channel__icon--media"><i class="i-mdi-bullhorn-variant-outline" /></div>
              <div class="channel__body">
                <div class="channel__title">分发到外部媒体</div>
                <div class="channel__desc">投放到媒体广场的网络媒体资源,提交后按所选媒体计费(未免审企业先送平台审核)。</div>
              </div>
              <a-button type="primary" :disabled="!canPublish" @click="openMediaSquare">
                <template #icon><i class="i-mdi-send-outline" /></template>
                去分发
              </a-button>
            </div>

            <!-- 渠道二:自媒体发布(企业自有账号,免审) -->
            <div v-if="selfmediaEnabled" class="channel" :class="{ 'channel--disabled': !canPublish }">
              <div class="channel__icon channel__icon--self"><i class="i-mdi-account-multiple-outline" /></div>
              <div class="channel__body">
                <div class="channel__title">发布到自媒体</div>
                <div class="channel__desc">通过你已登录的自媒体账号在服务端自动发文,免审核;最终能否发布以各平台规则为准。</div>
              </div>
              <a-button :disabled="!canPublish" @click="openSelfMedia">
                <template #icon><i class="i-mdi-send-outline" /></template>
                去发布
              </a-button>
            </div>

            <!-- 渠道三:自定义站点(客户自有网站,免审免费;迁移0169) -->
            <div v-if="customSiteEnabled" class="channel" :class="{ 'channel--disabled': !canPublish }">
              <div class="channel__icon channel__icon--self"><i class="i-mdi-web" /></div>
              <div class="channel__body">
                <div class="channel__title">发布到自定义站点</div>
                <div class="channel__desc">发到你自己的网站(WordPress 直连 / Webhook 推送),免审核不扣费;失败自动重试三次。</div>
              </div>
              <a-button :disabled="!canPublish" @click="customSiteOpen = true">
                <template #icon><i class="i-mdi-send-outline" /></template>
                去发布
              </a-button>
            </div>
          </div>
        </a-card>
      </a-col>

      <!-- 右:本文发布记录 -->
      <a-col :xs="24" :lg="9">
        <a-card title="外部媒体分发记录" size="small" class="mb-3">
          <template #extra>
            <a-space :size="4">
              <a-button type="text" size="small" :loading="mediaLoading" @click="loadMediaOrders">
                <template #icon><i class="i-mdi-refresh" /></template>
              </a-button>
              <a-button type="link" size="small" @click="$router.push({ name: 'media-orders' })">全部</a-button>
            </a-space>
          </template>
          <a-spin :spinning="mediaLoading">
            <a-empty v-if="!mediaOrders.length" :image="false" description="本文尚无外部媒体分发记录" />
            <div v-else class="rec-list">
              <div v-for="o in mediaOrders" :key="o.id" class="rec">
                <div class="rec__head">
                  <a-tag :color="orderStatus(o).color" :bordered="false">{{ orderStatus(o).label }}</a-tag>
                  <span class="rec__name" :title="mediaName(o)">{{ mediaName(o) }}</span>
                  <span class="rec__time">{{ shortTime(o.created_at) }}</span>
                </div>
                <a
                  v-if="safeUrl(orderUrl(o))"
                  class="rec__url"
                  :href="safeUrl(orderUrl(o))"
                  target="_blank"
                  rel="noopener noreferrer"
                >{{ orderUrl(o) }}</a>
                <div v-else-if="o.error_message" class="rec__err">{{ o.error_message }}</div>
              </div>
            </div>
          </a-spin>
        </a-card>

        <a-card v-if="selfmediaEnabled" title="自媒体发布记录" size="small">
          <template #extra>
            <a-space :size="4">
              <a-button type="text" size="small" :loading="selfLoading" @click="loadSelfRecords">
                <template #icon><i class="i-mdi-refresh" /></template>
              </a-button>
              <a-button type="link" size="small" @click="$router.push({ name: 'selfmedia-accounts', query: { tab: 'records' } })">全部</a-button>
            </a-space>
          </template>
          <a-spin :spinning="selfLoading">
            <a-empty v-if="!selfRecords.length" :image="false" description="本文尚无自媒体发布记录" />
            <div v-else class="rec-list">
              <div v-for="r in selfRecords" :key="r.id" class="rec">
                <div class="rec__head">
                  <a-tag :color="recordColor(r.status)" :bordered="false">{{ recordLabel(r.status) }}</a-tag>
                  <span class="rec__name" :title="selfName(r)">{{ selfName(r) }}</span>
                  <span class="rec__time">{{ shortTime(r.created_at) }}</span>
                </div>
                <a
                  v-if="safeUrl(r.published_url)"
                  class="rec__url"
                  :href="safeUrl(r.published_url)"
                  target="_blank"
                  rel="noopener noreferrer"
                >{{ r.published_url }}</a>
                <div v-else-if="r.error_message" class="rec__err">{{ r.error_message }}</div>
              </div>
            </div>
          </a-spin>
        </a-card>

        <a-card v-if="customSiteEnabled" title="自定义站点发布记录" size="small" class="mt-3">
          <template #extra>
            <a-space :size="4">
              <a-button type="text" size="small" :loading="csLoading" @click="loadCustomSiteRecords">
                <template #icon><i class="i-mdi-refresh" /></template>
              </a-button>
              <a-button type="link" size="small" @click="$router.push({ name: 'custom-sites' })">全部</a-button>
            </a-space>
          </template>
          <a-spin :spinning="csLoading">
            <a-empty v-if="!csRecords.length" :image="false" description="本文尚无自定义站点发布记录" />
            <div v-else class="rec-list">
              <div v-for="r in csRecords" :key="r.id" class="rec">
                <div class="rec__head">
                  <a-tag :color="csRecordColor(r.status)" :bordered="false">{{ r.status === 'success' && r.extra?.cluster?.environment === 'preview' ? '预览已生成' : csRecordLabel(r.status) }}</a-tag>
                  <span class="rec__name">{{ r.extra?.cluster?.siteName || r.extra?.site_name || `站点 #${r.account_id}` }}</span>
                  <span class="rec__time">{{ shortTime(r.created_at) }}</span>
                </div>
                <WebsiteLink v-if="r.status !== 'failed'" :item="r" />
                <div v-else-if="r.error_message" class="rec__err">{{ r.error_message }}</div>
              </div>
            </div>
          </a-spin>
        </a-card>
      </a-col>
    </a-row>

    <!-- 外部媒体分发弹窗:复用文章详情页同款(单篇 article-id) -->
    <MediaSquareModal
      v-if="article"
      v-model:open="mediaSquareOpen"
      :article-id="article.id"
      @submitted="onMediaSquareSubmitted"
    />

    <!-- 自媒体发文弹窗:复用同款(单篇 article-id);提交成功即时刷新,关闭兜底再刷一次 -->
    <SelfMediaPublishModal
      v-if="article && selfmediaEnabled"
      v-model:open="selfMediaOpen"
      :article-id="article.id"
      @submitted="onSelfMediaSubmitted"
    />

    <!-- 自定义站点发布弹窗(迁移0169) -->
    <CustomSitePublishModal
      v-if="article && customSiteEnabled"
      v-model:open="customSiteOpen"
      :article-id="article.id"
      @submitted="loadCustomSiteRecords"
    />
  </div>
  <a-result
    v-else-if="loadError"
    status="warning"
    title="文章加载失败"
    sub-title="文章可能不存在,或你没有访问权限。"
  >
    <template #extra>
      <a-button type="primary" @click="$router.push({ name: 'articles' })">返回文章列表</a-button>
    </template>
  </a-result>
  <a-spin v-else />
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import {
  articlesApi,
  IMAGE_STATE_LABELS,
  IMAGE_STATE_COLORS,
  type Article,
  type ImageState,
} from '@/api/articles'
import {
  mediaSquareApi,
  resolveOrderStatus,
  safeUrl,
  type MediaOrder,
} from '@/api/mediaSquare'
import {
  selfMediaApi,
  RECORD_STATUS_LABELS,
  RECORD_STATUS_COLORS,
  type RecordDTO,
  type RecordStatus,
} from '@/api/selfMedia'
import MediaSquareModal from '@/views/publish/MediaSquareModal.vue'
import SelfMediaPublishModal from '@/views/selfMedia/SelfMediaPublishModal.vue'
import WebsiteLink from '@/views/customsite/WebsiteLink.vue'
import { isWaiting, usePublicationRefresh } from '@/views/customsite/websiteLinks'
import CustomSitePublishModal from '@/views/customsite/CustomSitePublishModal.vue'
import { customSitesApi, RECORD_STATUS_LABELS as CS_STATUS_LABELS, type CustomSiteRecord } from '@/api/customSites'
import { useAuthStore } from '@/stores/auth'
import { promptCertIfBlocked } from '@/utils/certGate'
import { formatDateTime, formatDateTimeMinute } from '@/utils/dateTime'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const id = computed(() => Number(route.params.id))

const article = ref<Article | null>(null)
const imageState = ref<ImageState | null>(null)
// 加载失败标志:文章 404 / 无权访问(403)/ 网络失败时置 true,模板据此渲染错误态 + 返回入口,
// 避免 article 恒为 null 时整页停在无限 a-spin(toast 一闪而过后用户面对死转圈)。
const loadError = ref(false)

// 发布门禁与渠道开关(与列表 / 详情页口径一致)
const canPublish = computed(() => !!article.value && ['approved', 'published'].includes(article.value.status))
const selfmediaEnabled = computed(() => authStore.tenant?.selfmedia_enabled === 1)
const customSiteEnabled = computed(() => authStore.tenant?.custom_site_enabled === 1)

const contentWordCount = computed(() => article.value?.visible_word_count ?? 0)

const imageStateLabel = computed(() => (imageState.value ? IMAGE_STATE_LABELS[imageState.value] : ''))
const imageStateColor = computed(() => (imageState.value ? IMAGE_STATE_COLORS[imageState.value] : 'default'))

function statusColor(s: string): string {
  if (s === 'published') return 'green'
  if (s === 'approved') return 'blue'
  return 'default'
}
function statusLabel(s: string): string {
  return s === 'published' ? '已发布' : '未发布'
}
const shortTime = (value?: string) => formatDateTimeMinute(value, '')

function goDetail() {
  router.push({ name: 'article-detail', params: { id: id.value } })
}

// ── 加载文章 + 配图状态 ─────────────────────────────────────────────
async function loadArticle() {
  try {
    const { data } = await articlesApi.get(id.value)
    article.value = data
    loadError.value = false
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '文章加载失败')
    loadError.value = true
    return
  }
  try {
    const { data } = await articlesApi.imageStatus([id.value])
    imageState.value = data.statuses?.[String(id.value)]?.state ?? 'none'
  } catch {
    imageState.value = 'none' // 配图状态查询失败不阻塞发布主流程
  }
}

// ── 外部媒体分发记录 ────────────────────────────────────────────────
const mediaOrders = ref<MediaOrder[]>([])
const mediaLoading = ref(false)
async function loadMediaOrders() {
  if (!id.value) return
  mediaLoading.value = true
  try {
    const { data } = await mediaSquareApi.listOrders({ article_id: id.value, page: 1, page_size: 20 })
    mediaOrders.value = data.items ?? []
  } catch {
    mediaOrders.value = []
  } finally {
    mediaLoading.value = false
  }
}
function orderStatus(o: MediaOrder) {
  return resolveOrderStatus(o)
}
function mediaName(o: MediaOrder): string {
  return o.extra?.resource_name || o.platform_code || '未知媒体'
}
function orderUrl(o: MediaOrder): string {
  return o.published_url || o.extra?.published_url || ''
}

// ── 自媒体发布记录 ──────────────────────────────────────────────────
const selfRecords = ref<RecordDTO[]>([])
const selfLoading = ref(false)
async function loadSelfRecords() {
  if (!id.value || !selfmediaEnabled.value) return
  selfLoading.value = true
  try {
    const { data } = await selfMediaApi.listRecords({ article_id: id.value, page: 1, page_size: 20 })
    selfRecords.value = data.items ?? []
  } catch {
    selfRecords.value = []
  } finally {
    selfLoading.value = false
  }
}
function recordLabel(s: RecordStatus): string {
  return RECORD_STATUS_LABELS[s] || s
}
function recordColor(s: RecordStatus): string {
  return RECORD_STATUS_COLORS[s] || 'default'
}
function selfName(r: RecordDTO): string {
  const plat = r.extra?.platform_name || r.platform_code || '未知平台'
  const acc = r.extra?.account_name
  return acc ? `${plat} · ${acc}` : plat
}

// ── 自定义站点发布记录(迁移0169)──────────────────────────────────
const customSiteOpen = ref(false)
const csRecords = ref<CustomSiteRecord[]>([])
const csLoading = ref(false)
usePublicationRefresh(() => csRecords.value.some(isWaiting), loadCustomSiteRecords)
let csQuery = 0
async function loadCustomSiteRecords() {
  const query = ++csQuery
  if (!id.value || !customSiteEnabled.value) return
  csLoading.value = true
  try {
    const { data } = await customSitesApi.listRecords({ article_id: id.value, page: 1, page_size: 20 })
    if (query === csQuery) csRecords.value = data.items ?? []
  } catch {
    if (query === csQuery && !csRecords.value.length) message.error('读取发布链接失败，请刷新')
  } finally {
    if (query === csQuery) csLoading.value = false
  }
}
function csRecordLabel(s: string): string {
  return CS_STATUS_LABELS[s] || s
}
function csRecordColor(s: string): string {
  switch (s) {
    case 'success': return 'green'
    case 'failed': return 'red'
    case 'running': return 'blue'
  }
  return 'default'
}

// ── 发布弹窗 ────────────────────────────────────────────────────────
const mediaSquareOpen = ref(false)
function openMediaSquare() {
  if (!canPublish.value) return
  // 事前认证门控:未认证企业投放必被后端拦,先弹"去认证"引导,避免选完媒体填完表单才在提交时撞墙。
  if (promptCertIfBlocked(authStore.tenant?.cert_status, router)) return
  mediaSquareOpen.value = true
}
function onMediaSquareSubmitted() {
  mediaSquareOpen.value = false
  // 提交的是 pending 分发记录,刷新本文记录让用户看到已进入队列。
  void loadMediaOrders()
}

const selfMediaOpen = ref(false)
function openSelfMedia() {
  if (!canPublish.value) return
  selfMediaOpen.value = true
}
// 提交成功即时刷新本文自媒体记录(弹窗会停留展示「成功 / 跳过」明细,不依赖关闭)。
function onSelfMediaSubmitted() {
  void loadSelfRecords()
}
// 兜底:弹窗关闭时再刷新一次,覆盖"未提交直接关 / 提交后手动关"等场景。
watch(selfMediaOpen, (open, was) => {
  if (was && !open) void loadSelfRecords()
})

// 切换文章(同一路由不同 id)时全量重载。
watch(id, () => {
  if (route.name === 'article-publish') void reloadAll()
})

async function reloadAll() {
  article.value = null
  imageState.value = null
  loadError.value = false
  mediaOrders.value = []
  selfRecords.value = []
  csQuery++
  csRecords.value = []
  await loadArticle()
  if (!article.value) return
  void loadMediaOrders()
  void loadSelfRecords()
  void loadCustomSiteRecords()
}

onMounted(reloadAll)
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }

/* 文章上下文卡 */
.ctx { display: flex; gap: 14px; }
.ctx__cover {
  flex-shrink: 0;
  width: 160px;
  aspect-ratio: 16 / 9;
  border-radius: 6px;
  overflow: hidden;
  background: var(--g-bg-subtle, #f8fafc);
  display: flex; align-items: center; justify-content: center;
}
.ctx__cover img { width: 100%; height: 100%; object-fit: cover; display: block; }
.ctx__cover-empty { color: var(--g-text-4); font-size: 12px; text-align: center; display: flex; flex-direction: column; align-items: center; gap: 4px; }
.ctx__cover-empty i { font-size: 24px; }
.ctx__meta { flex: 1; min-width: 0; display: flex; align-items: center; }
.ctx__summary { font-size: 13px; line-height: 1.7; color: var(--g-text-2, #555); }
.ctx__summary--empty { color: var(--g-text-3, #999); }

/* 发布渠道 */
.channels { display: flex; flex-direction: column; gap: 12px; }
.channel {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 16px 18px;
  border: 1px solid var(--g-border-light, #eef0f3);
  border-radius: 10px;
  background: var(--g-bg-subtle, #fafbfc);
  transition: border-color .15s, box-shadow .15s;
}
.channel:hover { border-color: var(--g-primary, #1677ff); box-shadow: 0 4px 14px rgba(15, 23, 42, .06); }
.channel--disabled { opacity: .55; }
.channel--disabled:hover { border-color: var(--g-border-light, #eef0f3); box-shadow: none; }
.channel__icon {
  flex-shrink: 0;
  width: 44px; height: 44px;
  border-radius: 10px;
  display: flex; align-items: center; justify-content: center;
  font-size: 22px; color: #fff;
}
.channel__icon--media { background: linear-gradient(135deg, #6366f1, #4f46e5); }
.channel__icon--self { background: linear-gradient(135deg, #14b8a6, #0d9488); }
.channel__body { flex: 1; min-width: 0; }
.channel__title { font-size: 15px; font-weight: 600; color: var(--g-text-1, #1f2329); }
.channel__desc { margin-top: 3px; font-size: 12px; line-height: 1.6; color: var(--g-text-3, #8c8c8c); }

/* 记录列表 */
.rec-list { display: flex; flex-direction: column; gap: 8px; }
.rec {
  padding: 8px 10px;
  border: 1px solid var(--g-border-light, #eef0f3);
  border-radius: 8px;
  background: var(--g-bg-card);
}
.rec__head { display: flex; align-items: center; gap: 8px; }
.rec__name { flex: 1; min-width: 0; font-size: 13px; color: var(--g-text-2, #555); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rec__time { flex-shrink: 0; font-size: 11px; color: var(--g-text-4, #b0b0b0); }
.rec__url {
  display: block; margin-top: 4px; font-size: 12px; word-break: break-all;
  color: var(--g-primary, #1677ff);
}
.rec__err { margin-top: 4px; font-size: 12px; color: #ef4444; word-break: break-all; }
@media (max-width: 768px) {
  .article-publish-page :deep(.ant-page-header-heading) { align-items: flex-start; flex-wrap: wrap; }
  .article-publish-page :deep(.ant-page-header-heading-extra) { width: 100%; margin-inline-start: 0; }
  .ctx { align-items: flex-start; }
}
@media (max-width: 480px) {
  .ctx { flex-direction: column; }
  .ctx__cover { width: min(100%, 240px); }
  .channel { align-items: flex-start; padding: 14px; }
  .channel > .ant-btn { align-self: center; }
  .rec__head { align-items: flex-start; flex-wrap: wrap; }
}
</style>
