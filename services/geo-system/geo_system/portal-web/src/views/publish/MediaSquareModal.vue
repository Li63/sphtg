<template>
  <a-modal
    :open="open"
    title="分发到外部媒体"
    :width="1080"
    :confirm-loading="submitting"
    :body-style="{ padding: '16px 22px' }"
    @update:open="emit('update:open', $event)"
    @ok="onSubmit"
    ok-text="提交并送审"
    :ok-button-props="{ disabled: selectedIds.length === 0 }"
  >
    <a-alert
      :type="reviewRequired ? 'info' : 'success'"
      :message="reviewRequired
        ? '提交后稿件进入待审核队列;平台审核通过才会真正下单扣费。系统将按所选媒体类型自动适配稿件格式。'
        : '提交后将直接下单扣费并对外投放(贵企业已免审)。系统将按所选媒体类型自动适配稿件格式。'"
      show-icon
      class="mb-3"
    />

    <a-alert
      v-if="articleCount > 1"
      type="info"
      show-icon
      class="mb-3"
      :message="`本次批量分发 ${articleCount} 篇文章,每篇都会投放到下方所选的每个媒体`"
    />

    <a-form-item label="媒体平台" required>
      <a-select
        v-model:value="providerId"
        :options="providers.map((p) => ({ value: p.id, label: p.name }))"
        placeholder="请选择媒体平台"
        :loading="providersLoading"
        @change="onProviderChange"
      />
    </a-form-item>

    <a-empty v-if="!providersLoading && providers.length === 0" description="暂无可用媒体平台，请联系运营" />

    <MediaSquareResourcePicker
      v-else
      :provider-id="providerId"
      v-model:modelId="modelId"
      v-model="selectedIds"
      @cache="onPickerCache"
    />

    <a-divider style="margin: 14px 0" />

    <div class="modal-summary">
      <template v-if="articleCount > 1">{{ articleCount }} 篇文章 · </template>
      已选 <strong>{{ selectedIds.length }}</strong> 个媒体 ·
      预估成本 <strong class="modal-summary__price">¥{{ totalPrice.toFixed(2) }}</strong>
      <span v-if="articleCount > 1" class="modal-summary__hint">
        (共 {{ articleCount * selectedIds.length }} 条投放)
      </span>
    </div>

    <a-form layout="vertical" :model="form" class="modal-form">
      <a-row :gutter="16">
        <a-col v-if="priceTypes.length" :span="24">
          <a-form-item label="价格类型">
            <a-radio-group v-model:value="form.price_type" button-style="solid">
              <a-radio-button v-for="p in priceTypes" :key="p.value" :value="p.value">{{ p.label }}</a-radio-button>
            </a-radio-group>
          </a-form-item>
        </a-col>
        <a-col v-if="keywordLabel" :span="12">
          <a-form-item :label="keywordLabel" required>
            <a-input v-model:value="form.keyword" :placeholder="`请输入${keywordLabel}`" maxlength="100" />
          </a-form-item>
        </a-col>
        <a-col v-if="modelId === 11" :span="24">
          <a-form-item label="新闻媒体链接(百科必填)" required>
            <a-textarea v-model:value="form.news_links" :rows="2" placeholder="至少 2 条,多条以英文分号 ; 分隔" />
          </a-form-item>
        </a-col>
        <template v-if="modelId === 11">
          <a-col :span="8">
            <a-form-item label="百科官网链接(可选)">
              <a-input v-model:value="form.baike_site_url" placeholder="官网地址" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="营业执照图链接(可选)">
              <a-input v-model:value="form.business_license" placeholder="图片 URL" />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="企业 LOGO 链接(可选)">
              <a-input v-model:value="form.company_logo" placeholder="图片 URL" />
            </a-form-item>
          </a-col>
        </template>
        <template v-if="modelId === 3">
          <a-col :span="12">
            <a-form-item label="原文链接(可选)">
              <a-input v-model:value="form.wx_original_url" placeholder="转载来源链接" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="封面图链接(可选)">
              <a-input v-model:value="form.wx_cover" placeholder="留空则用文章封面" />
            </a-form-item>
          </a-col>
        </template>
        <a-col :span="12">
          <a-form-item label="所属客户(可选)">
            <a-input v-model:value="form.owner" placeholder="便于内部对账" maxlength="100" />
          </a-form-item>
        </a-col>
        <a-col :span="12">
          <a-form-item label="备注(可选)">
            <a-input v-model:value="form.remark" maxlength="200" />
          </a-form-item>
        </a-col>
      </a-row>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { handleCertGate } from '@/utils/certGate'
import { useAuthStore } from '@/stores/auth'
import MediaSquareResourcePicker from './MediaSquareResourcePicker.vue'
import {
  mediaSquareApi,
  modelType,
  type MediaProvider,
  type MediaResource,
  type PlaceOrderBody,
} from '@/api/mediaSquare'
import { articlesApi } from '@/api/articles'

const props = defineProps<{
  open: boolean
  // 单篇入口(文章详情页"分发到外部媒体")
  articleId?: number
  // 多篇入口(文章列表"批量分发媒体")。给了 articleIds 优先,否则回落 [articleId]。
  articleIds?: number[]
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'submitted'): void
}>()

const router = useRouter()
const authStore = useAuthStore()
const reviewRequired = computed(() => authStore.tenant?.article_review_required !== 0)

// 归一化要分发的文章列表:articleIds 优先,否则用 articleId。
const effectiveArticleIds = computed(() =>
  props.articleIds && props.articleIds.length
    ? props.articleIds
    : props.articleId
      ? [props.articleId]
      : [],
)
// 文章篇数:用于成本估算与提示(至少按 1 算,避免显示 ¥0)。
const articleCount = computed(() => Math.max(1, effectiveArticleIds.value.length))

const modelId = ref<number>(1)
const providerId = ref(0)
const providers = ref<MediaProvider[]>([])
const providersLoading = ref(false)
const selectedIds = ref<number[]>([])
const submitting = ref(false)
const priceCache = ref<Map<number, MediaResource>>(new Map())

const priceTypes = computed(() => modelType(modelId.value)?.priceTypes || [])
const keywordLabel = computed(() => modelType(modelId.value)?.keyword || '')

const form = ref({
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

function unitPrice(r: MediaResource): number {
  if (modelId.value === 3) return form.value.price_type === 2 ? r.price2 || r.price : r.price
  if (modelId.value === 4) {
    if (form.value.price_type === 1) return r.price3 || r.price
    if (form.value.price_type === 2) return r.price2 || r.price
    return r.price
  }
  return r.price
}

const totalPrice = computed(() => {
  let s = 0
  for (const id of selectedIds.value) {
    const r = priceCache.value.get(id)
    if (r) s += unitPrice(r) || 0
  }
  // 每篇文章都会投到每个所选媒体并各自扣费,总价 = 单篇小计 × 文章篇数。
  return s * articleCount.value
})

function onPickerCache(snapshot: Record<number, MediaResource>) {
  for (const k of Object.keys(snapshot)) priceCache.value.set(Number(k), snapshot[Number(k)])
}

async function loadProviders() {
  providersLoading.value = true
  try {
    const { data } = await mediaSquareApi.listProviders()
    providers.value = data.items || []
    if (!providers.value.some((p) => p.id === providerId.value)) {
      providerId.value = providers.value[0]?.id || 0
    }
  } finally {
    providersLoading.value = false
  }
}

function onProviderChange() {
  selectedIds.value = []
  priceCache.value = new Map()
}

watch(
  () => props.open,
  async (v) => {
    if (!v) return
    await loadProviders()
    modelId.value = 1
    selectedIds.value = []
    priceCache.value = new Map()
    form.value = {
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
    }
  },
)

async function onSubmit() {
  if (effectiveArticleIds.value.length === 0) {
    message.warning('请先选择要分发的文章')
    return
  }
  if (selectedIds.value.length === 0) {
    message.warning('请至少选择一个媒体')
    return
  }
  if (providerId.value <= 0) {
    message.warning('请选择媒体平台')
    return
  }
  if (keywordLabel.value && !form.value.keyword.trim()) {
    message.error(`请填写${keywordLabel.value}`)
    return
  }
  if (modelId.value === 11 && countLinks(form.value.news_links) < 2) {
    message.error('百科投放需要至少 2 条新闻媒体链接(以英文分号 ; 分隔)')
    return
  }
  // 配图门禁:生成中直接拦、部分失败弹确认。放在成本确认之前,先判可行性再谈花费。
  if (!(await ensureImagesReady(effectiveArticleIds.value))) return
  // 批量(多篇)分发是 M篇×N媒体 笔扣费,提交前二次确认,避免误操作造成大额扣费。
  if (articleCount.value > 1) {
    const n = effectiveArticleIds.value.length
    const m = selectedIds.value.length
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
  submitting.value = true
  try {
    const body: PlaceOrderBody = {
      provider_id: providerId.value,
      article_ids: effectiveArticleIds.value,
      model_id: modelId.value,
      resource_ids: selectedIds.value,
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
    const { data } = await mediaSquareApi.place(body, { headers: { 'X-Silent': '1' } })
    const autoApproved = data.created.some((o) => o.review_status === 'auto_approved')
    const tail = autoApproved ? '已投放' : '等待平台审核'
    if (data.skipped && data.skipped.length > 0) {
      // 透出后端的跳过原因(如「余额不足,请先充值」),不再只报数量。去重多条相同原因。
      const reasons = [...new Set(data.skipped.map((s) => s.reason).filter(Boolean))].join(';')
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
          message.error(`投放未成功:${reasons || '所选媒体均被跳过'}`)
        }
        return // 全部被跳过:保留弹窗便于充值后重试,不触发关闭/刷新
      }
      message.warning(`${data.created.length} 条已提交(${tail}),${data.skipped.length} 条被跳过:${reasons}`)
    } else {
      message.success(`已提交 ${data.created.length} 条投放,${tail}`)
    }
    emit('submitted')
  } catch (e: unknown) {
    if (handleCertGate(e, router)) {
      emit('update:open', false)
    } else {
      const data = (e as { response?: { data?: { error?: string } } })?.response?.data
      message.error(data?.error || '提交失败')
    }
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.modal-summary {
  display: flex;
  justify-content: flex-end;
  font-size: 13px;
  color: var(--g-text-2, #1f1f1f);
  padding: 4px 2px 10px;
}
.modal-summary__price { color: #e63946; font-size: 15px; font-weight: 700; }
.modal-summary__hint { color: var(--g-text-4, #8c8c8c); font-size: 12px; margin-left: 6px; }
.modal-form { margin-top: 8px; }
.modal-form :deep(.ant-form-item) { margin-bottom: 12px; }
</style>
