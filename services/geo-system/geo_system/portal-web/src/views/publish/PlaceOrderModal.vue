<template>
  <a-modal
    :open="open"
    :title="`分发到${currentLabel}`"
    width="720px"
    :confirm-loading="loading"
    @update:open="emit('update:open', $event)"
    @ok="onSubmit"
    ok-text="提交并送审"
  >
    <a-alert
      :type="reviewRequired ? 'info' : 'success'"
      :message="reviewRequired
        ? '提交后稿件进入待审核队列,平台审核通过后才会真正下单扣费;若被拒绝将退回并写明原因。'
        : '提交后将直接下单扣费并对外投放(贵企业已免审)。'"
      show-icon
      class="mb-3"
    />

    <a-form layout="vertical" :model="form">
      <a-form-item label="选择文章" required>
        <div class="po-art-pick">
          <a-select
            v-model:value="articleStatus"
            class="po-art-status"
            :options="ARTICLE_PICK_STATUS_OPTIONS"
            @change="(v: any) => changeArticleStatus(String(v))"
          />
          <a-select
            v-model:value="form.article_ids"
            class="po-art-select"
            mode="multiple"
            show-search
            :options="articleOptions"
            :filter-option="false"
            :loading="articleLoading"
            placeholder="按标题搜索并选择一篇或多篇文章(下滑加载更多)"
            @search="searchArticles"
            @select="onArticleSelect"
            @popupScroll="onArticleScroll"
          >
            <template #dropdownRender="{ menuNode }">
              <component :is="menuNode" />
              <div class="po-art-more">
                <a-spin v-if="articleLoading" size="small" />
                <span v-else-if="articleTotal > articleOptions.length">下滑加载更多（{{ articleOptions.length }}/{{ articleTotal }}）</span>
                <span v-else-if="articleTotal > 0">已全部加载（共 {{ articleTotal }} 篇）</span>
                <span v-else>没有匹配的文章</span>
              </div>
            </template>
          </a-select>
        </div>
        <div class="text-xs text-orange-500 mt-1">
          可多选;只能投放状态为"已审批"或"已发布"的文章,系统将按所选媒体类型自动适配稿件格式。
          <span v-if="form.article_ids.length > 1">已选 {{ form.article_ids.length }} 篇,将分别投放到下方每个媒体。</span>
        </div>
      </a-form-item>

      <a-form-item :label="`所选媒体（${resources.length}）`">
        <a-list size="small" bordered :data-source="resources" class="ms-res-list">
          <template #renderItem="{ item }">
            <a-list-item>
              <div class="ms-sel">
                <img v-if="safeUrl(item.logo)" :src="safeUrl(item.logo)" class="ms-sel__logo" alt="" referrerpolicy="no-referrer" />
                <div class="ms-sel__main">
                  <a
                    v-if="safeUrl(item.case_link)"
                    :href="safeUrl(item.case_link)"
                    target="_blank"
                    rel="noopener"
                    class="ms-sel__name"
                    :title="item.name"
                  >{{ item.name || '—' }}<i class="i-mdi-open-in-new ml-1 text-xs opacity-60" /></a>
                  <span v-else class="ms-sel__name" :title="item.name">{{ item.name || '—' }}</span>
                  <div class="ms-sel__attrs">
                    <a-tag v-if="item.area" :bordered="false">{{ item.area }}</a-tag>
                    <a-tag v-if="item.category" color="blue" :bordered="false">{{ item.category }}</a-tag>
                    <a-tag v-if="item.platform" color="geekblue" :bordered="false">{{ item.platform }}</a-tag>
                    <a-tag v-if="item.industry" color="orange" :bordered="false">{{ item.industry }}</a-tag>
                    <a-tooltip v-if="item.ai_include" :title="`AI 收录:${item.ai_include}`">
                      <a-tag color="green" :bordered="false">AI收录</a-tag>
                    </a-tooltip>
                    <span v-if="item.fans" class="ms-sel__pair"><span class="ms-sel__k">粉丝</span>{{ item.fans }}</span>
                    <span v-if="item.speed" class="ms-sel__pair"><span class="ms-sel__k">出稿</span>{{ item.speed }}</span>
                    <span v-if="item.weight" class="ms-sel__pair"><span class="ms-sel__k">权重</span>{{ item.weight }}</span>
                    <div v-if="item.remark" class="ms-sel__note" :title="item.remark">{{ item.remark }}</div>
                  </div>
                </div>
                <span class="ms-sel__price">¥{{ unitPrice(item).toFixed(2) }}</span>
              </div>
            </a-list-item>
          </template>
        </a-list>
        <div class="text-right mt-1">
          <span v-if="articleCount > 1" class="text-xs text-gray-400 mr-2">
            {{ articleCount }} 篇 × {{ resources.length }} 媒体
          </span>
          预估成本 <strong class="text-red-500">¥{{ totalPrice.toFixed(2) }}</strong>
        </div>
      </a-form-item>

      <!-- 微信/微博:价格类型 -->
      <a-form-item v-if="priceTypes.length" label="价格类型">
        <a-radio-group v-model:value="form.price_type" button-style="solid">
          <a-radio-button v-for="p in priceTypes" :key="p.value" :value="p.value">{{ p.label }}</a-radio-button>
        </a-radio-group>
      </a-form-item>

      <!-- 友链 / 百科:关键词 / 词条名 -->
      <a-form-item v-if="keywordLabel" :label="keywordLabel" required>
        <a-input v-model:value="form.keyword" :placeholder="`请输入${keywordLabel}`" maxlength="100" />
      </a-form-item>

      <!-- 百科专属 -->
      <template v-if="modelId === 11">
        <a-form-item label="新闻媒体链接" required>
          <a-textarea
            v-model:value="form.news_links"
            :rows="2"
            placeholder="至少 2 条,多条以英文分号 ; 分隔"
          />
        </a-form-item>
        <a-row :gutter="12">
          <a-col :span="8">
            <a-form-item label="百科官网链接">
              <a-input v-model:value="form.baike_site_url" placeholder="可选" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="营业执照图链接">
              <a-input v-model:value="form.business_license" placeholder="图片 URL" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="企业 LOGO 链接">
              <a-input v-model:value="form.company_logo" placeholder="图片 URL" />
            </a-form-item>
          </a-col>
        </a-row>
      </template>

      <!-- 微信专属 -->
      <template v-if="modelId === 3">
        <a-row :gutter="12">
          <a-col :span="12">
            <a-form-item label="原文链接（可选）">
              <a-input v-model:value="form.wx_original_url" placeholder="转载来源链接" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="封面图链接（可选）">
              <a-input v-model:value="form.wx_cover" placeholder="留空则用文章封面" />
            </a-form-item>
          </a-col>
        </a-row>
      </template>

      <a-row :gutter="12">
        <a-col :span="12">
          <a-form-item label="所属客户（可选）">
            <a-input v-model:value="form.owner" placeholder="便于内部对账" maxlength="100" />
          </a-form-item>
        </a-col>
        <a-col :span="12">
          <a-form-item label="备注（可选）">
            <a-input v-model:value="form.remark" maxlength="200" />
          </a-form-item>
        </a-col>
      </a-row>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { runCertGated } from '@/utils/certGate'
import {
  mediaSquareApi,
  modelType,
  safeUrl,
  type MediaResource,
  type PlaceOrderBody,
} from '@/api/mediaSquare'
import { articlesApi } from '@/api/articles'
import { useArticlePicker, ARTICLE_PICK_STATUS_OPTIONS } from '@/composables/useArticlePicker'

const props = defineProps<{
  open: boolean
  providerId: number
  modelId: number
  resources: MediaResource[]
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'submitted'): void
}>()

const router = useRouter()
const authStore = useAuthStore()
const reviewRequired = computed(() => authStore.tenant?.article_review_required !== 0)

const currentLabel = computed(() => modelType(props.modelId)?.label || '媒体')
const priceTypes = computed(() => modelType(props.modelId)?.priceTypes || [])
const keywordLabel = computed(() => modelType(props.modelId)?.keyword || '')

const form = ref({
  article_ids: [] as number[],
  owner: '',
  remark: '',
  price_type: 0,
  keyword: '',
  news_links: '',
  business_license: '',
  company_logo: '',
  baike_site_url: '',
  wx_original_url: '',
  wx_cover: '',
})

// 已选文章篇数:用于成本估算(M 篇 × N 媒体)。至少按 1 篇算,避免未选时显示 ¥0 误导。
const articleCount = computed(() => Math.max(1, form.value.article_ids.length))

const loading = ref(false)

// 按价格类型选用单价(微信:头条/普条;微博:直发/任务/转发;其它:主价)。
function unitPrice(r: MediaResource): number {
  if (props.modelId === 3) return form.value.price_type === 2 ? r.price2 || r.price : r.price
  if (props.modelId === 4) {
    if (form.value.price_type === 1) return r.price3 || r.price
    if (form.value.price_type === 2) return r.price2 || r.price
    return r.price
  }
  return r.price
}

// 单篇投放到所有所选媒体的小计。
const perArticlePrice = computed(() => props.resources.reduce((s, r) => s + (unitPrice(r) || 0), 0))
// 总预估 = 单篇小计 × 文章篇数(每篇都会投到每个媒体,各自扣费)。
const totalPrice = computed(() => perArticlePrice.value * articleCount.value)

// countLinks 统计以分号(英文/中文)分隔后的非空链接条数。
function countLinks(s: string): number {
  return s.split(/[;；]/).map((x) => x.trim()).filter(Boolean).length
}

// ensureImagesReady 投放前检查所选文章的配图状态(与自媒体发布弹窗同口径):
//   generating(仍在生成)→ 直接拦,不提交;failed(部分失败)→ 弹确认,用户确认才继续;
//   ready / none → 放行。查询失败不前置拦,交后端硬门禁兜底(400 code=images_not_ready)。
async function ensureImagesReady(ids: number[]): Promise<boolean> {
  const list = ids.filter((id) => id > 0)
  if (!list.length) return true
  let pending = 0
  let failed = 0
  try {
    const { data } = await articlesApi.imageStatus(list)
    for (const v of Object.values(data.statuses || {})) {
      pending += v.pending || 0
      failed += v.failed || 0
    }
  } catch {
    return true
  }
  if (pending > 0) {
    message.warning('配图生成中,请稍候再投放(否则会投放没有配图的文章)')
    return false
  }
  if (failed > 0) {
    return await new Promise<boolean>((resolve) => {
      Modal.confirm({
        title: '部分配图生成失败',
        content: `有 ${failed} 张配图生成失败,仍要投放吗?投放后稿件可能缺图 / 含坏图。`,
        okText: '仍然投放',
        cancelText: '取消',
        okButtonProps: { danger: true },
        onOk: () => resolve(true),
        onCancel: () => resolve(false),
      })
    })
  }
  return true
}

// 选文下拉:服务端远程搜索 + 分页(触底加载)。多选场景下用 pinArticle 把已选项钉住,
// 避免切换搜索词/翻页后已选项的 tag 退化成纯数字 id。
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

// 多选选中某篇时,把它钉住,保证翻页/换搜索词后其 label 仍在候选里。
function onArticleSelect(value: unknown, option: { label?: string } | undefined) {
  const id = Number(value)
  if (id) pinArticle({ value: id, label: option?.label || `文章 #${id}` })
}

watch(
  () => props.open,
  async (v) => {
    if (!v) return
    form.value = {
      article_ids: [],
      owner: '',
      remark: '',
      price_type: priceTypes.value[0]?.value ?? 0,
      keyword: '',
      news_links: '',
      business_license: '',
      company_logo: '',
      baike_site_url: '',
      wx_original_url: '',
      wx_cover: '',
    }
    await resetArticlePicker() // 每次打开重置并拉第 1 页,避免跨会话累积陈旧选项
  },
)

async function onSubmit() {
  if (!form.value.article_ids.length) {
    message.error('请选择文章')
    return
  }
  if (keywordLabel.value && !form.value.keyword.trim()) {
    message.error(`请填写${keywordLabel.value}`)
    return
  }
  if (props.modelId === 11 && countLinks(form.value.news_links) < 2) {
    message.error('百科投放需要至少 2 条新闻媒体链接(以英文分号 ; 分隔)')
    return
  }
  // 配图门禁:生成中直接拦、部分失败弹确认。放在认证门禁(runCertGated)与成本确认之前。
  if (!(await ensureImagesReady(form.value.article_ids))) return
  // 批量(多篇)分发是 M篇×N媒体 笔扣费,提交前二次确认,避免误操作造成大额扣费。
  if (form.value.article_ids.length > 1) {
    const n = form.value.article_ids.length
    const m = props.resources.length
    const ok = await new Promise<boolean>((resolve) => {
      Modal.confirm({
        title: '确认批量分发',
        content: `将把 ${n} 篇文章分别投放到 ${m} 个媒体,共 ${n * m} 条投放,预估 ¥${totalPrice.value.toFixed(2)}。确认提交?`,
        okText: '确认提交',
        cancelText: '再想想',
        onOk: () => resolve(true),
        onCancel: () => resolve(false),
      })
    })
    if (!ok) return
  }
  loading.value = true
  try {
    const body: PlaceOrderBody = {
      provider_id: props.providerId,
      article_ids: form.value.article_ids,
      model_id: props.modelId,
      resource_ids: props.resources.map((r) => r.resource_id),
      owner: form.value.owner || undefined,
      remark: form.value.remark || undefined,
      price_type: priceTypes.value.length ? form.value.price_type : undefined,
      keyword: form.value.keyword || undefined,
      news_links: form.value.news_links || undefined,
      business_license: form.value.business_license || undefined,
      company_logo: form.value.company_logo || undefined,
      baike_site_url: form.value.baike_site_url || undefined,
      wx_original_url: form.value.wx_original_url || undefined,
      wx_cover: form.value.wx_cover || undefined,
    }
    // runCertGated:认证未通过(cert_unverified)弹"去认证"Modal,其它错误弹 message;成功才走下文。
    // 与官网发布、编辑器发布同款引导,且不会与全局拦截器双弹 toast。
    const res = await runCertGated((cfg) => mediaSquareApi.place(body, cfg), router, '提交失败')
    if (!res) return
    const data = res.data
    const autoApproved = data.created.some((o) => o.review_status === 'auto_approved')
    const tail = autoApproved ? '已投放' : '等待平台审核'
    if (data.skipped && data.skipped.length > 0) {
      // 透出后端的跳过原因(如「余额不足,请先充值」),不再只报数量。去重多条相同原因。
      const reasons = [...new Set(data.skipped.map((s) => s.reason).filter(Boolean))].join('；')
      if (data.created.length === 0) {
        // 余额不足:弹「去充值」引导,点击直达钱包页;其它原因仅报错。均保留本弹窗便于处理后重试。
        if (data.skipped.some((s) => (s.reason || '').includes('余额不足'))) {
          Modal.confirm({
            title: '余额不足,无法投放',
            content: reasons || '账户余额不足,请先充值',
            okText: '去充值',
            cancelText: '取消',
            onOk: () => router.push({ name: 'wallet' }),
          })
        } else {
          message.error(`投放未成功：${reasons || '所选媒体均被跳过'}`)
        }
        return // 全部被跳过:保留弹窗便于充值后重试,不触发关闭/刷新
      }
      message.warning(`${data.created.length} 条已提交（${tail}），${data.skipped.length} 条被跳过：${reasons}`)
    } else {
      message.success(`已提交 ${data.created.length} 条投放，${tail}`)
    }
    emit('submitted')
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
.po-art-pick {
  display: flex;
  gap: 8px;
}
.po-art-status {
  width: 110px;
  flex: 0 0 auto;
}
.po-art-select {
  flex: 1 1 auto;
  min-width: 0;
}
.po-art-more {
  padding: 6px 12px;
  text-align: center;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  border-top: 1px solid var(--g-border-1, #f0f0f0);
}
.ms-res-list {
  max-height: 220px;
  overflow-y: auto;
}
.truncate {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ms-sel {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  width: 100%;
  min-width: 0;
}
.ms-sel__logo {
  width: 28px;
  height: 28px;
  border-radius: 5px;
  object-fit: cover;
  flex-shrink: 0;
  border: 1px solid var(--g-border-light, #eef0f3);
}
.ms-sel__main {
  flex: 1;
  min-width: 0;
}
.ms-sel__name {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
}
.ms-sel__name:hover { color: var(--g-primary, #535bf2); }
.ms-sel__attrs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin-top: 3px;
  font-size: 12px;
  color: var(--g-text-2, #595959);
  align-items: center;
}
.ms-sel__pair {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.ms-sel__k {
  color: var(--g-text-4, #8c8c8c);
  margin-right: 2px;
}
.ms-sel__note {
  flex-basis: 100%;
  color: var(--g-text-3, #595959);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.ms-sel__price {
  color: #e63946;
  font-weight: 700;
  flex-shrink: 0;
  white-space: nowrap;
}
@media (max-width: 480px) {
  .po-art-pick { flex-direction: column; }
  .po-art-status { width: 100%; }
  .ms-res-list { max-height: 34vh; }
}
</style>
