<template>
  <div v-if="visible" class="modal-mask" @click.self="$emit('close')">
    <div class="modal-box" style="max-width: 640px">
      <div class="modal-header">
        <h3>🚀 一键发布到多平台自媒体账号</h3>
        <button class="btn btn-sm" @click="$emit('close')">关闭</button>
      </div>

      <div class="stack" style="gap: 12px">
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
          <label>选择要发布的自媒体账号（在「视频矩阵 → 账号管理」中统一维护）</label>
          <div v-if="accounts.length" class="acct-grid">
            <label v-for="acc in accounts" :key="acc.id" class="acct-chip" :class="{ checked: form.account_ids.includes(acc.id) }">
              <input type="checkbox" :value="acc.id" v-model="form.account_ids" />
              <div style="flex: 1; min-width: 0">
                <div style="font-weight: 700; font-size: 12px">{{ acc.nickname }}</div>
                <div class="field-hint" style="font-size: 11px">
                  {{ platformZh(acc.platform) }} ·
                  <span :style="{ color: acc.has_cookie ? 'var(--success)' : '#94a3b8' }">
                    {{ acc.has_cookie ? 'Cookie已保存' : '演示模式' }}
                  </span>
                </div>
              </div>
            </label>
          </div>
          <div v-else class="alert alert-info" style="margin: 0">
            暂未绑定自媒体账号，请先前往「视频矩阵 → 多平台账号管理」绑定微信视频号 / 抖音 / 小红书 / 快手账号。
          </div>
        </div>

        <div class="form-grid">
          <div class="form-field">
            <label>发布执行引擎</label>
            <select v-model="form.publish_mode" class="select">
              <option value="demo">平台标准发布（立即生成多账号发布回执）</option>
              <option value="browser_rpa">后台默认浏览器 Cookie 模拟发布（需账号已存 Cookie）</option>
            </select>
          </div>
          <div class="form-field">
            <label>可选：挂载视频号团购 POI / 小程序链接</label>
            <select v-model.number="form.poi_id" class="select">
              <option :value="0">不挂载团购 POI</option>
              <option v-for="p in pois" :key="p.id" :value="p.id">{{ p.poi_name }} ({{ p.category || 'POI' }})</option>
            </select>
          </div>
          <div class="form-field full" v-if="form.poi_id">
            <label>可选：挂载团购商品（观众点视频左下角直达小程序商品页）</label>
            <select v-model.number="form.product_id" class="select">
              <option :value="0">仅挂门店位置 / 小程序首页</option>
              <option v-for="pr in onSaleProducts" :key="pr.id" :value="pr.id">{{ pr.title }} (¥{{ (pr.price_fen / 100).toFixed(2) }})</option>
            </select>
          </div>
        </div>

        <div v-if="resultMsg" class="alert alert-info" style="margin: 0">{{ resultMsg }}</div>
      </div>

      <div class="modal-footer">
        <button class="btn" @click="$emit('close')">取消</button>
        <button class="btn btn-primary" :disabled="submitting || !form.account_ids.length" @click="doQuickPublish">
          {{ submitting ? '正在发布...' : `一键发布到 ${form.account_ids.length} 个账号` }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast } from '@/store/session'

const props = defineProps<{
  visible: boolean
  assetId: number | null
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
const submitting = ref(false)
const resultMsg = ref('')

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

async function loadOptions() {
  const [accs, poiRes, prodRes] = await Promise.all([
    api.get('/api/v1/merchant/matrix/accounts', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/pois', { page: 1, page_size: 50, enabled: 'true' }).catch(() => ({ items: [] })),
    api.get('/api/v1/merchant/group-buy/products', { page: 1, page_size: 50 }).catch(() => ({ items: [] })),
  ])
  accounts.value = (Array.isArray(accs) ? accs : accs?.items || []).filter((a: any) => a.status !== 'disabled')
  pois.value = (Array.isArray(poiRes) ? poiRes : poiRes?.items || []).filter((p: any) => p.enabled !== false)
  products.value = Array.isArray(prodRes) ? prodRes : prodRes?.items || []
  if (!form.account_ids.length && accounts.value.length) {
    form.account_ids = [accounts.value[0].id]
  }
}

watch(
  () => props.visible,
  (show) => {
    if (!show) return
    resultMsg.value = ''
    form.title = props.defaultTitle || '门店爆款短视频推广'
    form.description = props.defaultDesc || '点击左下角定位与团购卡片，立即解锁门店专属优惠！'
    form.product_id = props.defaultProductId || 0
    form.poi_id = 0
    loadOptions()
  },
)

async function doQuickPublish() {
  if (!props.assetId || submitting.value) return
  if (!form.title.trim()) return pushToast('请填写发布标题', 'warn')
  if (!form.account_ids.length) return pushToast('请至少选择一个发布账号', 'warn')
  submitting.value = true
  resultMsg.value = ''
  try {
    const hashtags = hashtagsText.value.split(/[,，\s#]+/).map((s) => s.trim()).filter(Boolean)
    const res = await api.post('/api/v1/merchant/matrix/publish/quick', {
      asset_id: props.assetId,
      title: form.title.trim(),
      description: form.description.trim(),
      hashtags,
      account_ids: form.account_ids,
      publish_mode: form.publish_mode,
      poi_id: form.poi_id || undefined,
      product_id: form.poi_id && form.product_id ? form.product_id : undefined,
    }, { idempotencyKey: makeIdempotencyKey('qpub') })
    const msg = form.publish_mode === 'browser_rpa'
      ? `已加入后台浏览器 Cookie 模拟发布队列（共 ${res.queued_count ?? res.total_accounts} 个账号，批次 ${res.batch_id}）`
      : `一键发布成功！已推送 ${res.success_count ?? res.total_accounts} 个自媒体账号（批次 ${res.batch_id}）`
    resultMsg.value = msg
    pushToast(msg, 'success')
    emit('published', res)
  } catch (e: any) {
    pushToast(e.message || '一键发布失败', 'error')
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.acct-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.acct-chip {
  display: flex; align-items: center; gap: 8px; padding: 8px 10px;
  border: 1px solid var(--border-color); border-radius: 8px; cursor: pointer; background: var(--bg-subtle);
}
.acct-chip.checked { border-color: var(--brand-red); background: var(--brand-red-soft); }
</style>
