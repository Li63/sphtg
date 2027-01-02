<template>
  <div v-if="visible" class="modal-mask" @click.self="$emit('close')">
    <div class="modal-box" style="max-width: 640px">
      <div class="modal-header">
        <h3>多账号发布演示</h3>
        <button class="btn btn-sm" @click="$emit('close')">关闭</button>
      </div>

      <fieldset class="stack publish-fields" :disabled="submitting">
        <div class="alert alert-info" style="margin: 0">
          当前仅支持模拟和排队。图文、视频和团购链接都不会发送到外部平台。
        </div>
        <div class="form-field">
          <label>发布标题</label>
          <input v-model="form.title" class="input" placeholder="填写吸引点击的视频标题" />
        </div>
        <div class="form-field">
          <label>发布配文 / 引导语</label>
          <textarea v-model="form.description" class="textarea" rows="2" placeholder="点击左下角定位与团购卡片立即锁定优惠..."></textarea>
        </div>
        <div class="form-field">
          <label>话题标签（逗号或空格分隔）</label>
          <input v-model="hashtagsText" class="input" placeholder="同城探店, 视频号团购, 宝藏好店" />
        </div>

        <div class="form-field">
          <label>选择自媒体账号（已选 {{ form.account_ids.length }} 个）</label>
          <div v-if="loading" class="field-hint">正在加载账号…</div>
          <div v-else-if="accounts.length" class="acct-grid">
            <label v-for="acc in accounts" :key="acc.id" class="acct-chip" :class="{ checked: form.account_ids.includes(acc.id) }">
              <input type="checkbox" :value="acc.id" v-model="form.account_ids" />
              <div style="flex: 1; min-width: 0">
                <div style="font-weight: 700; font-size: 12px">{{ acc.nickname }}</div>
                <div class="field-hint" style="font-size: 11px">
                  {{ platformZh(acc.platform) }} ·
                  <span :style="{ color: acc.has_cookie ? 'var(--success)' : '#94a3b8' }">
                    {{ acc.has_cookie ? '已保存登录态' : '未保存登录态' }}
                  </span>
                </div>
              </div>
            </label>
          </div>
          <div v-else class="alert alert-info" style="margin: 0">
            暂无可用账号，请前往「视频矩阵 → 多平台账号与分组」检查账号状态。
          </div>
        </div>

        <div class="form-grid">
          <div class="form-field">
            <label>演示方式</label>
            <select v-model="form.publish_mode" class="select">
              <option value="demo">模拟发布（仅生成记录）</option>
              <option value="browser_rpa">浏览器排队（仅入队，不执行）</option>
            </select>
            <div v-if="needsLogin" class="field-hint">所选账号中有账号未保存登录态，暂不能排队。</div>
          </div>
          <div class="form-field">
            <label>可选：挂载视频号团购 POI / 小程序链接</label>
            <select v-model.number="form.poi_id" class="select">
              <option :value="0">不挂载团购 POI</option>
              <option v-for="p in pois" :key="p.id" :value="p.id">{{ p.poi_name }} ({{ p.category || 'POI' }})</option>
            </select>
          </div>
          <div class="form-field full" v-if="form.poi_id">
            <label>可选：模拟挂载团购商品</label>
            <select v-model.number="form.product_id" class="select">
              <option :value="0">仅挂门店位置 / 小程序首页</option>
              <option v-for="pr in onSaleProducts" :key="pr.id" :value="pr.id">{{ pr.title }} (¥{{ (pr.price_fen / 100).toFixed(2) }})</option>
            </select>
          </div>
        </div>

        <div v-if="resultMsg" class="alert alert-info" role="status" style="margin: 0">{{ resultMsg }}</div>
      </fieldset>

      <div class="modal-footer">
        <button class="btn" @click="$emit('close')">取消</button>
        <button class="btn btn-primary" :disabled="submitting || (!assetId && !assetIds?.length) || !form.account_ids.length || needsLogin" @click="doQuickPublish">
          {{ submitting ? '正在提交…' : form.publish_mode === 'demo' ? '模拟发布' : '加入队列' }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, session } from '@/store/session'
import { publishBatchSummary } from './matrixPublishStatus'

const props = defineProps<{
  visible: boolean
  assetId: number | null
  assetIds?: number[]
  defaultTitle?: string
  defaultDesc?: string
  defaultProductId?: number | null
}>()

const emit = defineEmits<{ (e: 'close'): void; (e: 'published', data: any): void }>()

const accounts = ref<any[]>([])
const pois = ref<any[]>([])
const products = ref<any[]>([])
const onSaleProducts = computed(() => products.value.filter((p) => p.status === 'on_sale'))

const form = reactive({
  title: '',
  description: '',
  account_ids: [] as number[],
  publish_mode: 'demo' as 'demo' | 'browser_rpa',
  poi_id: 0,
  product_id: 0,
})
const hashtagsText = ref('同城探店, 视频号团购')
const loading = ref(false)
const submitting = ref(false)
const resultMsg = ref('')
const needsLogin = computed(() => form.publish_mode === 'browser_rpa' &&
  accounts.value.some(a => form.account_ids.includes(a.id) && !a.has_cookie))
let dialogVersion = 0

watch([form, hashtagsText], () => { resultMsg.value = '' })
onBeforeUnmount(() => { dialogVersion++ })

function platformZh(p: string) {
  const m: Record<string, string> = {
    channels: '微信视频号',
    wechat_channels: '微信视频号',
    douyin: '抖音',
    xiaohongshu: '小红书',
    kuaishou: '快手',
  }
  return m[p] || p
}

async function loadOptions(version: number) {
  loading.value = true
  const [accs, poiRes, prodRes] = await Promise.all([
    api.get('/api/v1/merchant/matrix/accounts', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/pois', { page: 1, page_size: 50, enabled: 'true' }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
  ])
  if (version !== dialogVersion) return
  loading.value = false
  accounts.value = (Array.isArray(accs) ? accs : accs?.items || []).filter((a: any) => a.status === 'active')
  pois.value = (Array.isArray(poiRes) ? poiRes : poiRes?.items || []).filter((p: any) => p.enabled !== false)
  products.value = Array.isArray(prodRes) ? prodRes : prodRes?.items || []
  if (!form.account_ids.length && accounts.value.length) {
    form.account_ids = [accounts.value[0].id]
  }
}

watch(
  [() => props.visible, () => props.assetId, () => props.assetIds, () => session.user?.id, () => session.user?.merchant_id],
  ([show]) => {
    const version = ++dialogVersion
    if (!show) return
    submitting.value = false
    resultMsg.value = ''
    accounts.value = []
    pois.value = []
    products.value = []
    form.account_ids = []
    form.publish_mode = 'demo'
    form.title = props.defaultTitle || '门店爆款短视频推广'
    form.description = props.defaultDesc || '点击左下角定位与团购卡片，立即解锁门店专属优惠！'
    form.product_id = props.defaultProductId || 0
    form.poi_id = 0
    loadOptions(version)
  },
  { immediate: true },
)

async function doQuickPublish() {
  if ((!props.assetId && !props.assetIds?.length) || submitting.value || needsLogin.value) return
  if (!form.title.trim()) return pushToast('请填写发布标题', 'warn')
  if (!form.account_ids.length) return pushToast('请至少选择一个发布账号', 'warn')
  const version = dialogVersion
  submitting.value = true
  resultMsg.value = ''
  try {
    const hashtags = hashtagsText.value.split(/[,，\s#]+/).map((s) => s.trim()).filter(Boolean)
    const res = await api.post('/api/v1/merchant/matrix/publish/quick', {
      ...(props.assetIds?.length ? { asset_ids: [...props.assetIds] } : { asset_id: props.assetId }),
      title: form.title.trim(),
      description: form.description.trim(),
      hashtags,
      account_ids: form.account_ids,
      publish_mode: form.publish_mode,
      poi_id: form.poi_id || undefined,
      product_id: form.poi_id && form.product_id ? form.product_id : undefined,
    }, { idempotencyKey: makeIdempotencyKey('qpub') })
    if (version !== dialogVersion) return
    const msg = publishBatchSummary(res)
    resultMsg.value = msg
    pushToast(msg, 'info')
    emit('published', res)
  } catch (e: any) {
    if (version === dialogVersion) pushToast(e.message || '提交演示失败', 'error')
  } finally {
    if (version === dialogVersion) submitting.value = false
  }
}
</script>

<style scoped>
.publish-fields { min-width: 0; border: 0; padding: 0; margin: 0; gap: 12px; }
.acct-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.acct-chip {
  display: flex; align-items: center; gap: 8px; padding: 8px 10px;
  border: 1px solid var(--border-color); border-radius: 8px; cursor: pointer; background: var(--bg-subtle);
}
.acct-chip.checked { border-color: var(--brand-red); background: var(--brand-red-soft); }
</style>
