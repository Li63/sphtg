<!--
  SelfMediaPublishModal — 选一篇文章 + 多个自媒体账号,一键发文。

  可从多处打开(对齐媒体广场的铺设):
    1. 自媒体账号管理页「选文发布」(父组件传 platforms/accounts 作首帧)
    2. 文章详情页「发布到自媒体」(传 articleId 预选)
    3. 文章列表行「自媒体」(传 articleId 预选)
    4. 文章列表批量条「批量发布到自媒体」(传 articleIds,逐篇提交、每篇发到全部所选账号)
  打开时自行刷新 platforms/accounts(账号状态要新鲜),故 props 数据均为可选。

  选文方式复用媒体广场 PlaceOrderModal 的文章搜索(articlesApi.list status=approved)。
  账号多选:勾选本企业已登录的账号,前端按 /platforms 规则即时预判该文章能否过审
  (封面 / 正文配图 / 标题字数 / 正文字数 / 账号状态),不达标的账号灰显+tooltip 原因。
  最终判定以服务端为准:提交 POST /dispatch,展示成功条数 + 被跳过明细。

  ⚠ 后端返回的 created/skipped 已保证为数组,但这里仍做 ?? [] 归一化兜底:
  一旦在渲染期对 null 取 .length 抛错,Vue 的 patch 会被打断,蒙版残留、整页失去响应。
-->
<template>
  <a-modal
    :open="open"
    title="选文发布到自媒体"
    width="720px"
    @update:open="(v: boolean) => emit('update:open', v)"
  >
    <a-alert
      v-if="!onlinePublishEnabled"
      type="warning"
      show-icon
      class="mb-3"
      message="当前仅支持线下桌面客户端发布"
      :description="onlinePublishDisabledReason"
    />
    <a-alert
      type="info"
      show-icon
      class="mb-3"
      :message="executionChannel === 'desktop'
        ? '任务将由企业桌面版领取，并在本地可见 Chrome 中发布；桌面离线时任务会持续等待，不会自动切换线上。'
        : '任务将继续使用现有线上浏览器发布流程；不会自动切换到桌面版。'"
    />
    <a-alert
      v-if="weixinMpSelected"
      type="warning"
      show-icon
      class="mb-3"
      message="微信公众号需管理员扫码验证"
      description="微信公众号「发表」受微信官方安全策略限制:发表时会要求公众号管理员用微信「扫码验证」,无法全自动完成。提交后该账号会进入待验证状态,请用绑定的管理员微信扫码确认后,在发布记录里重试该篇。"
    />

    <a-form layout="vertical">
      <a-form-item label="执行渠道" required>
        <a-radio-group v-model:value="executionChannel">
          <a-radio value="desktop">桌面版</a-radio>
          <a-radio value="online" :disabled="!onlinePublishEnabled">线上发布（保留）</a-radio>
        </a-radio-group>
        <div class="sm-declare-hint">
          {{ !onlinePublishEnabled
            ? onlinePublishDisabledReason
            : desktopChannelAvailable
              ? '请选择本次任务使用桌面版或线上发布；任务开始执行后不可切换。'
              : '当前平台均待桌面验收；选桌面时不会创建任务，也不会自动改走线上。' }}
        </div>
      </a-form-item>
      <!-- 批量模式:文章已在列表页勾好,这里只展示;平台规则由服务端按每篇逐一校验 -->
      <a-form-item v-if="isBatch" :label="`已选文章（${batchIds.length} 篇）`" required>
        <div class="sm-batch-arts">
          <span v-for="id in batchIds" :key="id" class="sm-batch-art-row">
            <a-tag :bordered="false" class="sm-batch-art" :title="titleOf(id)">
              {{ titleOf(id) }}
            </a-tag>
            <a-tag
              v-if="showImageStateTag(id)"
              :color="imageStateColor(id)"
              :bordered="false"
              class="sm-batch-art-state"
            >{{ imageStateLabel(id) }}</a-tag>
          </span>
        </div>
        <div class="sm-batch-hint">
          {{ dedupNotice }}<br />封面 / 标题字数 / 正文字数等平台规则在提交后按篇校验,不达标的自动跳过并附原因。
        </div>
        <a-alert v-if="pendingImages > 0" type="warning" show-icon class="mt-2"
          :message="`还有 ${pendingImages} 张配图正在生成中,请等全部生成完再发布(否则会发出没有配图的文章)`" />
        <a-alert v-else-if="failedImages > 0" type="warning" show-icon class="mt-2"
          :message="`正文生成完成，有 ${failedImages} 张配图失败，可正常发布或补图；目标平台要求必须带图时仍会校验。`" />
      </a-form-item>

      <a-form-item v-else label="选择文章" required>
        <div class="sm-art-pick">
          <a-select
            v-model:value="articleStatus"
            class="sm-art-status"
            :options="ARTICLE_PICK_STATUS_OPTIONS"
            @change="(v: any) => changeArticleStatus(String(v))"
          />
          <a-select
            v-model:value="articleId"
            class="sm-art-select"
            show-search
            :options="articleOptions"
            :filter-option="false"
            :loading="articleLoading || articleDetailLoading"
            placeholder="按标题搜索并选择文章(下滑加载更多)"
            @search="searchArticles"
            @change="onArticleChange"
            @popupScroll="onArticleScroll"
          >
            <template #dropdownRender="{ menuNode }">
              <component :is="menuNode" />
              <div class="sm-art-more">
                <a-spin v-if="articleLoading" size="small" />
                <span v-else-if="articleTotal > articleOptions.length">下滑加载更多（{{ articleOptions.length }}/{{ articleTotal }}）</span>
                <span v-else-if="articleTotal > 0">已全部加载（共 {{ articleTotal }} 篇）</span>
                <span v-else>没有匹配的文章</span>
              </div>
            </template>
          </a-select>
        </div>
        <div v-if="article" class="sm-art-meta">
          <a-tag :color="article.cover_url ? 'green' : 'default'" :bordered="false">
            {{ article.cover_url ? '有封面' : '无封面' }}
          </a-tag>
          <a-tag :color="hasInlineImage ? 'green' : 'default'" :bordered="false">
            {{ hasInlineImage ? '有正文配图' : '无正文配图' }}
          </a-tag>
          <span class="sm-art-meta__pair">标题 {{ titleLen }} 字</span>
          <span class="sm-art-meta__pair">正文约 {{ contentLen }} 字</span>
          <a-tag v-if="currentImageState === 'generating'" color="processing" :bordered="false">配图生成中（{{ pendingImages }} 张）</a-tag>
          <a-tag v-else-if="currentImageState === 'failed'" color="orange" :bordered="false">正文生成完成，配图失败（{{ failedImages }} 张）</a-tag>
          <a-tag v-else-if="currentImageState === 'ready'" color="green" :bordered="false">配图就绪</a-tag>
        </div>
        <a-alert v-if="currentImageState === 'generating'" type="warning" show-icon class="mt-2"
          message="配图正在生成中,请等生成完再发布(否则会发出没有配图的文章)" />
        <a-alert v-else-if="currentImageState === 'failed'" type="warning" show-icon class="mt-2"
          message="正文生成完成，配图失败，可正常发布或补图；目标平台要求必须带图时仍会校验。" />
      </a-form-item>

      <a-form-item :label="`选择账号（已选 ${selectedAccountIds.length}）`" required>
        <a-spin :spinning="metaLoading">
          <div v-if="!accountsLocal.length" class="sm-empty">
            <a-empty description="还没有已登录的自媒体账号">
              <a-button type="primary" size="small" @click="goAccounts">去登录添加账号</a-button>
            </a-empty>
          </div>
          <div v-else class="sm-acc-list">
            <label
              v-for="a in evaluatedAccounts"
              :key="a.account.id"
              class="sm-acc"
              :class="{ disabled: !a.ok, checked: selectedAccountIds.includes(a.account.id) }"
            >
              <a-checkbox
                :checked="selectedAccountIds.includes(a.account.id)"
                :disabled="!a.ok"
                @change="(e: any) => toggleAccount(a.account.id, e.target.checked)"
              />
              <div class="sm-acc__main">
                <div class="sm-acc__top">
                  <span class="sm-acc__name">{{ a.account.account_name || a.account.login_name || ('账号 #' + a.account.id) }}</span>
                  <a-tag :bordered="false" class="sm-acc__plat">{{ platformName(a.account.platform_code) }}</a-tag>
                  <a-tag :color="statusColor(a.account.status)" :bordered="false">
                    {{ statusLabel(a.account.status) }}
                  </a-tag>
                </div>
                <a-tooltip v-if="a.reasons.length" :title="a.reasons.join('；')">
                  <div class="sm-acc__reason">
                    <i class="i-mdi-alert-circle-outline" />{{ a.reasons.join('；') }}
                  </div>
                </a-tooltip>
              </div>
            </label>
          </div>
        </a-spin>
        <a-alert
          v-if="!isBatch && dedupMode !== 'none' && selectedAccountIds.length > 1"
          type="info"
          show-icon
          class="mt-2"
          :message="dedupNotice"
        />
      </a-form-item>

      <a-form-item v-if="taojianghuSelected" label="淘江湖发布方式" required>
        <a-radio-group v-model:value="taojianghuPublishMode" @change="onTaojianghuModeChange">
          <a-radio value="immediate">立即发布</a-radio>
          <a-radio value="scheduled">定时发布</a-radio>
        </a-radio-group>
        <div v-if="taojianghuPublishMode === 'scheduled'" class="sm-schedule-row">
          <a-date-picker
            v-model:value="taojianghuScheduleAt"
            show-time
            format="YYYY-MM-DD HH:mm:ss"
            :disabled-date="disabledScheduleDate"
            :show-now="false"
            placeholder="选择首篇开始时间（北京时间）"
            style="width: 100%"
          />
        </div>
        <div class="sm-declare-hint sm-schedule-hint">
          {{ isBatch
            ? '该时间为首篇开始执行时间；同一淘江湖账号的后续文章按列表顺序至少间隔 5 分 30 秒，冲突或每日额度已满时自动顺延。'
            : '这是开始执行时间，实际发出可能晚几十秒至数分钟；冲突时系统会自动顺延。' }}
        </div>
        <a-alert
          v-if="mixedPlatformsSelected && taojianghuPublishMode === 'scheduled'"
          type="info"
          show-icon
          class="mt-2"
          message="定时时间仅应用于淘江湖，其他已选平台仍会立即进入发布队列。"
        />
      </a-form-item>

      <!-- AI 生成声明由企业客户决定;搜狐的声明为必选,false 会映射为「无需声明」。 -->
      <a-form-item class="sm-declare-item">
        <a-checkbox v-model:checked="declareAI">发文时声明「内容由 AI 生成」</a-checkbox>
        <div class="sm-declare-hint">
          勾选后,在支持声明的平台发文时会自动勾选「内容由 AI 生成」声明;未勾选时,搜狐号会默认选择「无需声明」。
        </div>
      </a-form-item>
    </a-form>

    <!-- 提交结果:成功条数 + 被跳过明细 -->
    <div v-if="result" class="sm-result">
      <a-alert
        :type="result.created.length ? 'success' : 'warning'"
        show-icon
        :message="`成功提交 ${result.created.length} 条发布任务${result.skipped.length ? `,${result.skipped.length} 条被跳过` : ''}`"
        class="mb-2"
      />
      <a-list v-if="result.skipped.length" size="small" bordered :data-source="result.skipped">
        <template #renderItem="{ item }">
          <a-list-item>
            <div class="sm-skip">
              <a-tag v-if="item.article_title" color="blue" :bordered="false">{{ item.article_title }}</a-tag>
              <span class="sm-skip__name">{{ item.account_name }}</span>
              <a-tag v-if="item.platform" :bordered="false">{{ item.platform }}</a-tag>
              <span class="sm-skip__reason">{{ (item.reasons || []).join('；') }}</span>
            </div>
          </a-list-item>
        </template>
      </a-list>
    </div>

    <template #footer>
      <a-button @click="emit('update:open', false)">{{ result ? '关闭' : '取消' }}</a-button>
      <a-button v-if="result && result.created.length" type="primary" @click="goRecords">
        查看发布记录
      </a-button>
      <a-button v-else type="primary" :loading="loading" :disabled="!canSubmit" @click="onSubmit">
        提交发布
      </a-button>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import dayjs, { type Dayjs } from 'dayjs'
import utc from 'dayjs/plugin/utc.js'
import timezone from 'dayjs/plugin/timezone.js'
import {
  selfMediaApi,
  ACCOUNT_STATUS_LABELS,
  ACCOUNT_STATUS_COLORS,
  type Account,
  type AccountStatus,
  type Platform,
  type DispatchResult,
  type DedupMode,
  type ExecutionChannel,
} from '@/api/selfMedia'
import {
  articlesApi,
  IMAGE_STATE_COLORS,
  type Article,
  type ImageState,
  type ImageStatusEntry,
} from '@/api/articles'
import { useArticlePicker, ARTICLE_PICK_STATUS_OPTIONS } from '@/composables/useArticlePicker'
import { desktopAvailabilityReason } from './desktopAvailability'
import { resolveOnlinePublishPolicy } from './onlinePublishPolicy'

const props = defineProps<{
  open: boolean
  /** 可选:父组件已有的数据作首帧,打开时仍会自行刷新 */
  platforms?: Platform[]
  accounts?: Account[]
  onlinePublishEnabled?: boolean
  onlinePublishDisabledReason?: string
  /** 可选:预选文章(文章详情 / 列表入口传入) */
  articleId?: number
  /** 可选:批量模式(列表页勾选多篇传入);非空时忽略 articleId,逐篇提交 */
  articleIds?: number[]
  /** 可选:批量模式的文章标题映射(展示用,缺省回落「文章 #id」) */
  articleTitles?: Record<number, string>
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'submitted'): void
}>()

const router = useRouter()
dayjs.extend(utc)
dayjs.extend(timezone)
const BEIJING_TIME_ZONE = 'Asia/Shanghai'

const articleId = ref<number | undefined>(undefined)
const article = ref<Article | null>(null)
// 选定文章后拉全文(规则预判)用的 loading,与下拉远程搜索的 loading 区分。
const articleDetailLoading = ref(false)
const selectedAccountIds = ref<number[]>([])
// AI 生成声明:企业客户自选(默认 false),随发布请求下发,后端存进发布记录并透传给各平台发文器。
const declareAI = ref(false)
const executionChannel = ref<ExecutionChannel>('desktop')
const taojianghuPublishMode = ref<'immediate' | 'scheduled'>('immediate')
const taojianghuScheduleAt = ref<Dayjs | null>(null)
const loading = ref(false)

// 选文下拉:服务端远程搜索 + 分页(触底加载),解决"上百篇旧文选不到"。
const {
  options: articleOptions,
  loading: articleLoading,
  total: articleTotal,
  status: articleStatus,
  search: searchArticles,
  changeStatus: changeArticleStatus,
  onPopupScroll: onArticleScroll,
  reset: resetArticlePicker,
  pin: pinArticle,
} = useArticlePicker()

// 提交结果:批量模式给跳过项附上文章标题,便于定位是哪篇被跳过。
type SkipItem = DispatchResult['skipped'][number] & { article_title?: string }
interface SubmitResult {
  created: DispatchResult['created']
  skipped: SkipItem[]
}
const result = ref<SubmitResult | null>(null)

// ── 批量模式 ──────────────────────────────────────────────────
const isBatch = computed(() => (props.articleIds?.length ?? 0) > 0)
const batchIds = computed(() => props.articleIds ?? [])
function titleOf(id: number): string {
  return props.articleTitles?.[id] || `文章 #${id}`
}

// 平台 / 账号:props 作首帧,打开时刷新(账号登录状态可能刚变过)。
const platformsLocal = ref<Platform[]>(props.platforms || [])
const accountsLocal = ref<Account[]>(props.accounts || [])
const initialPolicy = resolveOnlinePublishPolicy({
  online_publish_enabled: props.onlinePublishEnabled,
  online_publish_disabled_reason: props.onlinePublishDisabledReason,
})
const onlinePublishEnabled = ref<boolean>(initialPolicy.onlinePublishEnabled)
const onlinePublishDisabledReason = ref<string>(initialPolicy.onlinePublishDisabledReason)
const metaLoading = ref(false)
const desktopChannelAvailable = computed(() =>
  platformsLocal.value.some((platform) => platform.desktop_publish_enabled),
)

// 企业当前文章去重模式:决定「选多账号实际会发到几个平台」的提示文案(默认 all)。
const dedupMode = ref<DedupMode>('all')

function applyOnlinePublishPolicy(input?: { online_publish_enabled?: boolean; online_publish_disabled_reason?: string }) {
  const policy = resolveOnlinePublishPolicy(input)
  onlinePublishEnabled.value = policy.onlinePublishEnabled
  onlinePublishDisabledReason.value = policy.onlinePublishDisabledReason
  if (!policy.onlinePublishEnabled) {
    executionChannel.value = 'desktop'
  }
}

async function refreshMeta() {
  metaLoading.value = true
  try {
    const [p, a] = await Promise.all([selfMediaApi.listPlatforms(), selfMediaApi.listAccounts()])
    platformsLocal.value = p.data.items || []
    accountsLocal.value = a.data.items || []
    applyOnlinePublishPolicy(p.data)
  } catch (e) {
    console.error('[selfmedia] load platforms/accounts failed', e)
  } finally {
    metaLoading.value = false
  }
  // 去重模式独立拉取,失败静默回落 all(仅影响提示文案,不影响发布)。
  try {
    const { data } = await selfMediaApi.getSettings()
    if (data?.dedup_mode) dedupMode.value = data.dedup_mode
    if (data?.online_publish_enabled !== undefined) {
      applyOnlinePublishPolicy(data)
    }
  } catch (e) {
    console.error('[selfmedia] load settings failed', e)
  }
}

// 按去重模式给出「选多账号/多篇文章实际会怎么发」的真实提示(与后端 Dispatch 行为一致)。
const dedupNotice = computed(() => {
  switch (dedupMode.value) {
    case 'all':
      return '当前为「全部去重」:每篇文章全网只发一次。勾选多个平台时,系统会把多篇文章按平台轮流分配、铺满你勾选的各平台,但每一篇只会落到其中一个平台/账号,其余账号会显示「已去重跳过」(并非发布失败)。想让每篇都发到所有平台,请到「发布设置」改为「不去重」。'
    case 'per_platform':
      return '当前为「单平台去重」:每篇文章在每个平台只发一份(同平台多账号不会重复),跨平台都会发。'
    default:
      return '当前为「不去重」:每篇文章会分别发布到下方勾选的所有账号。'
  }
})

// ── 文章规则评估所需的派生字段 ────────────────────────────────
const titleLen = computed(() => (article.value?.title || '').trim().length)
// 正文字数:用 markdown 原文粗略去掉图片/链接语法后的长度(服务端会权威复核)
const contentLen = computed(() => {
  const raw = article.value?.content_md || article.value?.content || ''
  return raw
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '') // 图片
    .replace(/\[[^\]]*\]\([^)]*\)/g, '') // 链接(留文字?这里整体去掉,粗略即可)
    .replace(/[#>*`_~\-\s]/g, '').length
})
const hasInlineImage = computed(() => {
  const md = article.value?.content_md || ''
  const html = article.value?.content || ''
  return /!\[[^\]]*\]\([^)]*\)/.test(md) || /<img\b/i.test(html)
})

function platformSpec(code: string): Platform | undefined {
  return platformsLocal.value.find((p) => p.code === code)
}
function platformName(code: string): string {
  return platformSpec(code)?.name || code
}
function statusLabel(s: AccountStatus): string {
  return ACCOUNT_STATUS_LABELS[s] || s
}
function statusColor(s: AccountStatus): string {
  return ACCOUNT_STATUS_COLORS[s] || 'default'
}

interface EvaluatedAccount {
  account: Account
  ok: boolean
  reasons: string[]
}

// 逐账号预判:账号状态 + 该平台对当前文章的规则。无文章时只看账号状态。
const evaluatedAccounts = computed<EvaluatedAccount[]>(() =>
  accountsLocal.value.map((account) => {
    const reasons: string[] = []
    if (account.status === 'expired') reasons.push('账号登录态已失效,请重新登录')
    if (account.status === 'banned') reasons.push('账号被平台封禁')

    const spec = platformSpec(account.platform_code)
    // 平台启用校验:已下线(如博客园)/未开放平台的历史账号不可发布,提前在选择处禁用并说明,
    // 避免用户勾选提交后才被后端静默跳过(spec 缺失=平台已不在列表)。
    if (!spec) reasons.push('该平台已不可用')
    else if (!spec.enabled) reasons.push('该平台已下线或暂未开放,暂不可发布')
    if (executionChannel.value === 'desktop' && !spec?.desktop_publish_enabled) {
      reasons.push(desktopAvailabilityReason(spec))
    }

    if (article.value && spec) {
      const accountRequiresCover = spec.cover_required && !(
        account.platform_code === 'topnews' && account.extra_config?.cover_mode === 'none'
      )
      if (accountRequiresCover && !article.value.cover_url && !hasInlineImage.value) reasons.push('该平台要求封面图,当前文章无封面且无插图可回退')
      if (spec.require_inline_image && !hasInlineImage.value) reasons.push('该平台要求正文配图,当前文章无插图')
      if (spec.title_min > 0 && titleLen.value < spec.title_min) reasons.push(`标题至少 ${spec.title_min} 字`)
      if (spec.title_max > 0 && titleLen.value > spec.title_max) reasons.push(`标题最多 ${spec.title_max} 字`)
      if (spec.content_min > 0 && contentLen.value < spec.content_min) reasons.push(`正文至少 ${spec.content_min} 字`)
    }
    return { account, ok: reasons.length === 0, reasons }
  }),
)

// 选了微信公众号账号 → 提示:公众号「发表」受微信安全策略限制,需管理员扫码验证,无法全自动发布。
const weixinMpSelected = computed(() =>
  accountsLocal.value.some(
    (a) => selectedAccountIds.value.includes(a.id) && a.platform_code === 'weixin_mp',
  ),
)
const selectedAccounts = computed(() =>
  accountsLocal.value.filter((a) => selectedAccountIds.value.includes(a.id)),
)
const taojianghuSelected = computed(() =>
  selectedAccounts.value.some((a) => a.platform_code === 'taojianghu'),
)
const mixedPlatformsSelected = computed(() =>
  taojianghuSelected.value && selectedAccounts.value.some((a) => a.platform_code !== 'taojianghu'),
)

function onTaojianghuModeChange() {
  if (taojianghuPublishMode.value === 'scheduled' && !taojianghuScheduleAt.value) {
    taojianghuScheduleAt.value = dayjs().tz(BEIJING_TIME_ZONE).add(10, 'minute').second(0)
  }
}

function disabledScheduleDate(current: Dayjs): boolean {
  const now = dayjs().tz(BEIJING_TIME_ZONE)
  const day = current.tz(BEIJING_TIME_ZONE, true)
  return day.endOf('day').isBefore(now) || day.startOf('day').isAfter(now.add(7, 'day').endOf('day'))
}

function scheduleAtRFC3339(): string | undefined {
  if (!taojianghuSelected.value || taojianghuPublishMode.value !== 'scheduled' || !taojianghuScheduleAt.value) return undefined
  return taojianghuScheduleAt.value.tz(BEIJING_TIME_ZONE, true).format()
}

// 配图状态(R13 发布门禁):id → 完整状态 { ready,pending,failed,total,state }。后端也会硬拦,
// 这里做前置:generating 禁用提交、failed 提交前弹窗警告确认。
const imageStatus = ref<Record<number, ImageStatusEntry>>({})
async function refreshImageStatus(ids: number[]) {
  const list = ids.filter((id) => id > 0)
  if (!list.length) { imageStatus.value = {}; return }
  try {
    const { data } = await articlesApi.imageStatus(list)
    const next: Record<number, ImageStatusEntry> = {}
    for (const [k, v] of Object.entries(data.statuses || {})) next[Number(k)] = v
    imageStatus.value = next
  } catch {
    imageStatus.value = {} // 查询失败不前置拦(后端兜底硬门禁)
  }
}
// 当前要发布的文章 id 集合(单篇看 articleId,批量看 batchIds)。
const targetArticleIds = computed(() =>
  isBatch.value ? batchIds.value : (articleId.value ? [articleId.value] : []),
)
// 仍在生成配图的总张数(>0 表示有 generating,任何发布都不允许)。
const pendingImages = computed(() =>
  targetArticleIds.value.reduce((sum, id) => sum + (imageStatus.value[id]?.pending || 0), 0),
)
// 配图失败的总张数(pending==0 但 failed>0 时手动发布需用户确认)。
const failedImages = computed(() =>
  targetArticleIds.value.reduce((sum, id) => sum + (imageStatus.value[id]?.failed || 0), 0),
)
const imagesReady = computed(() => pendingImages.value === 0)

// 单篇模式下当前文章的配图状态(用于 meta 区标签);批量/未选时为 null。
const currentImageState = computed<ImageState | null>(() => {
  if (isBatch.value || !articleId.value) return null
  return imageStatus.value[articleId.value]?.state ?? null
})

// 批量模式下逐篇渲染配图状态标签(仅 generating / failed 才显示,ready / none 克制不显)。
function imageStateOf(id: number): ImageState {
  return imageStatus.value[id]?.state ?? 'none'
}
function showImageStateTag(id: number): boolean {
  const s = imageStateOf(id)
  return s === 'generating' || s === 'failed'
}
function imageStateColor(id: number): string {
  return IMAGE_STATE_COLORS[imageStateOf(id)] || 'default'
}
function imageStateLabel(id: number): string {
  const e = imageStatus.value[id]
  if (e?.state === 'generating') return `配图生成中（${e.pending} 张）`
  if (e?.state === 'failed') return `正文生成完成，配图失败，可发布或补图（${e.failed} 张）`
  return ''
}

const selectedEvaluatedAccounts = computed(() =>
  evaluatedAccounts.value.filter((item) => selectedAccountIds.value.includes(item.account.id)),
)

const selectedAccountsAreCurrentAndValid = computed(
  () =>
    selectedEvaluatedAccounts.value.length === selectedAccountIds.value.length &&
    selectedEvaluatedAccounts.value.every((item) => item.ok),
)

const canSubmit = computed(
  () =>
    (isBatch.value ? batchIds.value.length > 0 : !!articleId.value) &&
    selectedAccountIds.value.length > 0 &&
    selectedAccountsAreCurrentAndValid.value &&
    imagesReady.value &&
    (!taojianghuSelected.value || taojianghuPublishMode.value !== 'scheduled' || !!taojianghuScheduleAt.value),
)

function toggleAccount(id: number, checked: boolean) {
  result.value = null // 选择变化后旧结果不再代表当前选择
  const set = new Set(selectedAccountIds.value)
  if (checked) set.add(id)
  else set.delete(id)
  selectedAccountIds.value = Array.from(set)
}

// 选定文章后拉全文(拿 cover_url/content/title 做规则预判);失效的勾选自动清掉。
// 返回加载到的文章(失败为 null),便于调用方拿标题等信息。
async function onArticleChange(id: number | undefined): Promise<Article | null> {
  result.value = null
  article.value = null
  if (!id) return null
  articleDetailLoading.value = true
  try {
    const { data } = await articlesApi.get(id)
    article.value = data
    pinArticle({ value: id, label: data.title }) // 钉住已选文章,搜索/切状态后下拉 label 不丢
  } catch (e) {
    console.error('[selfmedia] load article failed', e)
  } finally {
    articleDetailLoading.value = false
  }
  refreshImageStatus([id]) // 查该文章配图是否还在生成(发布门禁)
  // 重新过滤掉因规则变化而不可选的账号
  const okIds = new Set(evaluatedAccounts.value.filter((a) => a.ok).map((a) => a.account.id))
  selectedAccountIds.value = selectedAccountIds.value.filter((aid) => okIds.has(aid))
  return article.value
}

async function onSubmit() {
  if (!isBatch.value && !articleId.value) {
    message.error('请选择文章')
    return
  }
  if (!selectedAccountIds.value.length) {
    message.error('请至少选择一个账号')
    return
  }
  if (!selectedAccountsAreCurrentAndValid.value) {
    message.error('所选账号已失效或不符合当前文章发布要求，请重新选择')
    return
  }
  if (taojianghuSelected.value && taojianghuPublishMode.value === 'scheduled') {
    if (!taojianghuScheduleAt.value) {
      message.error('请选择淘江湖首篇开始时间')
      return
    }
    const selected = taojianghuScheduleAt.value.tz(BEIJING_TIME_ZONE, true)
    const now = dayjs().tz(BEIJING_TIME_ZONE)
    if (selected.isBefore(now.subtract(1, 'minute'))) {
      message.error('淘江湖定时时间已过，请重新选择')
      return
    }
    if (selected.isAfter(now.add(7, 'day').endOf('day'))) {
      message.error('淘江湖最多只能安排未来 7 天内的任务')
      return
    }
  }
  // 配图生成中(generating):任何发布都不允许,与后端硬门禁一致(canSubmit 已禁用按钮,这里再兜一层)。
  if (pendingImages.value > 0) {
    message.warning('配图生成中,请稍候再发布(否则会发出没有配图的文章)')
    return
  }
  // 配图终态失败(failed):正文仍成功，后端放行；发布前提示用户可直接发布或先补图。
  if (failedImages.value > 0) {
    const ok = await new Promise<boolean>((resolve) => {
      Modal.confirm({
        title: '正文生成完成，配图失败',
        content: `有 ${failedImages.value} 张配图生成失败，占位符已清理。可正常发布或先补图；目标平台必须带图时仍会拦截。`,
        okText: '仍然发布',
        cancelText: '取消',
        okButtonProps: { danger: true },
        onOk: () => resolve(true),
        onCancel: () => resolve(false),
      })
    })
    if (!ok) return
  }
  loading.value = true
  try {
    const created: SubmitResult['created'] = []
    const skipped: SkipItem[] = []
    const ids = isBatch.value ? batchIds.value : [articleId.value as number]
    // 逐篇提交(后端 dispatch 是「一篇文章 → 一组账号」;串行避免并发打爆 + 保持顺序),
    // 单篇请求失败不中断其余文章。
    for (const aid of ids) {
      try {
        const { data } = await selfMediaApi.dispatch({
          article_id: aid,
          account_ids: selectedAccountIds.value,
          declare_ai_generated: declareAI.value,
          schedule_at: scheduleAtRFC3339(),
          execution_channel: executionChannel.value,
        })
        // 归一化:created/skipped 任何一个为 null/缺失都按空数组处理(见文件头注释)
        created.push(...(data?.created ?? []))
        for (const s of data?.skipped ?? []) {
          skipped.push(isBatch.value ? { ...s, article_title: titleOf(aid) } : s)
        }
      } catch (e) {
        console.error('[selfmedia] dispatch failed', aid, e)
        // 后端门禁兜底:配图未就绪 / 线上发布已禁用时透出明确原因,其余按通用失败处理。
        const resp = (e as { response?: { data?: { code?: string; error?: string } } })?.response?.data
        const reason =
          resp?.code === 'images_not_ready'
            ? resp.error || '文章配图正在生成中,请等生成完再发布'
            : resp?.code === 'online_publish_disabled'
              ? resp.error || onlinePublishDisabledReason.value || '当前账号仅支持线下桌面客户端发布，不支持线上发布'
              : '提交失败,请稍后重试'
        skipped.push({
          account_id: 0,
          account_name: '全部所选账号',
          platform: '',
          reasons: [reason],
          ...(isBatch.value ? { article_title: titleOf(aid) } : {}),
        })
      }
    }
    result.value = { created, skipped }
    if (created.length > 0) {
      const tail = skipped.length ? `,${skipped.length} 条被跳过` : ''
      message.success(`已提交 ${created.length} 条发布任务${tail}`)
      emit('submitted')
    } else {
      message.warning('没有任务被提交,请查看下方跳过原因')
    }
  } finally {
    loading.value = false
  }
}

// 去发布记录页看进度(从文章页打开时这是唯一的进度入口)。
function goRecords() {
  emit('update:open', false)
  router.push({ name: 'selfmedia-accounts', query: { tab: 'records' } })
}
// 没有账号时引导去登录。
function goAccounts() {
  emit('update:open', false)
  router.push({ name: 'selfmedia-accounts' })
}

watch(
  () => props.open,
  async (v) => {
    if (!v) return
    // 重置
    articleId.value = undefined
    article.value = null
    selectedAccountIds.value = []
    declareAI.value = false
    executionChannel.value = 'desktop'
    taojianghuPublishMode.value = 'immediate'
    taojianghuScheduleAt.value = null
    result.value = null
    imageStatus.value = {}
    if (props.platforms?.length) platformsLocal.value = props.platforms
    if (props.accounts?.length) accountsLocal.value = props.accounts
    if (props.onlinePublishEnabled !== undefined) {
      applyOnlinePublishPolicy({
        online_publish_enabled: props.onlinePublishEnabled,
        online_publish_disabled_reason: props.onlinePublishDisabledReason,
      })
    }
    refreshMeta() // 不阻塞首帧,有 props 数据先画
    if (isBatch.value) {
      refreshImageStatus(batchIds.value) // 批量:查所有已选文章配图就绪
      return
    }
    if (props.articleId) {
      articleId.value = props.articleId
      const loaded = await onArticleChange(props.articleId)
      // 预选文章作为 pinned 项,保证其 label 不被翻页冲掉。
      await resetArticlePicker(loaded ? [{ value: props.articleId, label: loaded.title }] : [])
    } else {
      await resetArticlePicker()
    }
  },
)
</script>

<style scoped>
.mb-2 {
  margin-bottom: 8px;
}
.mb-3 {
  margin-bottom: 12px;
}
.mt-2 {
  margin-top: 8px;
}
.sm-art-pick {
  display: flex;
  gap: 8px;
}
.sm-art-status {
  width: 110px;
  flex: 0 0 auto;
}
.sm-art-select {
  flex: 1 1 auto;
  min-width: 0;
}
.sm-art-more {
  padding: 6px 12px;
  text-align: center;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  border-top: 1px solid var(--g-border-1, #f0f0f0);
}
.sm-art-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 10px;
  margin-top: 8px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-art-meta__pair {
  color: var(--g-text-2, #595959);
}
.sm-batch-arts {
  max-height: 110px;
  overflow-y: auto;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 8px 10px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-bg-2, #fafbfc);
}
.sm-batch-art-row {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.sm-batch-art {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  margin: 0;
}
.sm-batch-art-state {
  margin: 0;
  font-size: 11px;
}
.sm-batch-hint {
  margin-top: 6px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}
.sm-declare-item {
  margin-bottom: 0;
}
.sm-schedule-row {
  margin-top: 10px;
}
.sm-schedule-hint {
  padding-left: 0;
}
.sm-declare-hint {
  margin-top: 4px;
  padding-left: 24px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}
.sm-acc-list {
  max-height: 280px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sm-acc {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-md, 8px);
  cursor: pointer;
  transition: all var(--g-trans-fast, 0.15s);
}
.sm-acc.checked {
  border-color: var(--g-primary, #535bf2);
  background: var(--g-primary-bg-2, #f5f6ff);
}
.sm-acc.disabled {
  cursor: not-allowed;
  background: var(--g-bg-2, #f7f8fa);
  opacity: 0.75;
}
.sm-acc__main {
  flex: 1;
  min-width: 0;
}
.sm-acc__top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.sm-acc__name {
  font-weight: var(--g-fw-semibold, 600);
  color: var(--g-text-1, #1f1f1f);
}
.sm-acc__plat {
  background: var(--g-bg-2, #f0f1f5) !important;
}
.sm-acc__reason {
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-warning, #d46b08);
  display: flex;
  align-items: center;
  gap: 4px;
}
.sm-empty {
  padding: 8px 0;
}
.sm-result {
  margin-top: 4px;
}
.sm-skip {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  width: 100%;
}
.sm-skip__name {
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
}
.sm-skip__reason {
  color: var(--g-text-3, #8c8c8c);
  font-size: 12px;
}
@media (max-width: 480px) {
  .sm-art-pick { flex-direction: column; }
  .sm-art-status { width: 100%; }
  .sm-batch-art { max-width: min(220px, 68vw); }
  .sm-acc-list { max-height: 42vh; }
}
</style>
