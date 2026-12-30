<!--
  WechatOpsView(企业门户)— 运营学堂。

  公众号能力由你的服务方配置后下发给你:扫码关注并绑定本企业,即可在微信接收业务通知(文章/媒体/
  自动任务/AI 测评…)与运营学堂上新;并在本页阅读为你下发的运营知识与更新。

  ⚠ 白标:本页只展示该公众号的品牌名,绝不暴露其归属(中心/代理)。文案保持中性。
-->
<template>
  <div class="academy page-wrap">
    <PageHeader
      eyebrow="运营成长"
      title="运营学堂"
      subtitle="关注公众号接收业务通知与运营干货,并在这里查看为你下发的运营知识与更新。"
    />

    <a-row :gutter="16">
      <!-- 关注 + 通知偏好 -->
      <a-col v-if="authStore.canManage" :xs="24" :lg="8">
        <a-card title="关注公众号 · 接收通知" class="follow-card">
          <a-spin :spinning="qrLoading">
            <template v-if="qr.available">
              <div class="follow-card__qr">
                <img v-if="qr.qr_url" :src="qr.qr_url" alt="关注公众号二维码" class="follow-card__img" />
                <div class="follow-card__name">{{ qr.name || '我们的公众号' }}</div>
                <div class="follow-card__hint">
                  用微信扫一扫关注并绑定本企业,即可在微信接收任务通知与运营干货。
                </div>
                <a-tag v-if="qr.dynamic === false" color="orange" class="follow-card__tag">
                  当前为静态二维码,关注后如未自动绑定请联系服务方
                </a-tag>
              </div>

              <a-divider class="follow-card__div">通知偏好</a-divider>
              <div class="prefs">
                <div class="prefs__tip">默认全部接收,可关闭不想收到的类型。</div>
                <div v-for="row in prefRows" :key="row.event_type" class="prefs__row">
                  <span class="prefs__label">{{ labelOf(row.event_type) }}</span>
                  <a-switch
                    :checked="row.enabled === 1"
                    :loading="row._saving"
                    size="small"
                    @change="(v: boolean) => togglePref(row, v)"
                  />
                </div>
              </div>
            </template>

            <a-empty
              v-else-if="!qrLoading"
              description="暂未开通公众号通知"
            >
              <template #image><WechatOutlined class="follow-card__empty-icon" /></template>
              <div class="follow-card__empty-sub">你的服务方启用公众号后,这里会出现关注二维码与通知设置。</div>
            </a-empty>
          </a-spin>
        </a-card>
      </a-col>

      <!-- 运营学堂内容 -->
      <a-col :xs="24" :lg="authStore.readOnly ? 24 : 16">
        <BizSchoolView embedded />
      </a-col>
    </a-row>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { WechatOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import BizSchoolView from './BizSchoolView.vue'
import { wechatMpApi, type WechatBindQR } from '@/api/wechatMp'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()

const EVENT_LABELS: Record<string, string> = {
  article_generated: '文章生成成功',
  selfmedia_result: '自媒体发文结果',
  media_square_status: '媒体投放状态',
  publish_batch_done: '批量发布完成',
  automation_done: '自动任务完成',
  metric_report: 'AI 测评报告',
  metric_alarm: 'AI 评分告警',
  school_new: '运营学堂上新',
}
function labelOf(t: string): string {
  return EVENT_LABELS[t] || t
}

interface PrefRow {
  event_type: string
  enabled: 0 | 1
  _saving?: boolean
}

const qr = reactive<WechatBindQR>({ available: false })
const qrLoading = ref(true)
const prefRows = ref<PrefRow[]>([])

async function loadQr() {
  qrLoading.value = true
  try {
    const { data } = await wechatMpApi.bindQrcode()
    qr.available = !!data.available
    qr.name = data.name
    qr.qr_url = data.qr_url
    qr.dynamic = data.dynamic
    if (qr.available) await loadPrefs()
  } catch {
    qr.available = false
  } finally {
    qrLoading.value = false
  }
}

async function loadPrefs() {
  try {
    const { data } = await wechatMpApi.getPushPrefs()
    const byEvent = new Map<string, number>()
    for (const it of data.items || []) byEvent.set(it.event_type, it.enabled)
    const events = data.events && data.events.length ? data.events : Object.keys(EVENT_LABELS)
    prefRows.value = events.map((ev) => ({
      event_type: ev,
      enabled: byEvent.get(ev) === 0 ? 0 : 1, // 缺省=默认开
    }))
  } catch {
    // 加载失败回退默认全开并提示,避免出现有标题无开关的空壳(deep-review L-13)。
    prefRows.value = Object.keys(EVENT_LABELS).map((ev) => ({ event_type: ev, enabled: 1 }))
    message.error('通知偏好加载失败,已显示默认设置')
  }
}

async function togglePref(row: PrefRow, checked: boolean) {
  const next: 0 | 1 = checked ? 1 : 0
  row._saving = true
  try {
    await wechatMpApi.savePushPref(row.event_type, next)
    row.enabled = next
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    row._saving = false
  }
}

onMounted(() => {
  if (authStore.canManage) loadQr()
})
</script>

<style scoped>
.academy {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-2, 8px);
}
.follow-card {
  margin-bottom: 16px;
}
.follow-card__qr {
  text-align: center;
}
.follow-card__img {
  width: 180px;
  height: 180px;
  border-radius: var(--g-radius-md, 8px);
  border: 1px solid var(--g-border-1, #f0f0f0);
  background: var(--g-bg-card);
  padding: 6px;
}
.follow-card__name {
  margin-top: 10px;
  font-weight: 600;
  color: var(--g-text-1, #1a1a1a);
}
.follow-card__hint {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}
.follow-card__tag {
  margin-top: 8px;
  white-space: normal;
}
.follow-card__div {
  font-size: 13px;
  color: var(--g-text-2, #595959);
}
.follow-card__empty-icon {
  font-size: 40px;
  color: var(--g-text-3, #bfbfbf);
}
.follow-card__empty-sub {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  margin-top: 4px;
}
.prefs__tip {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  margin-bottom: 8px;
}
.prefs__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 0;
  border-bottom: 1px solid var(--g-border-light, #f5f5f5);
}
.prefs__row:last-child {
  border-bottom: none;
}
.prefs__label {
  font-size: 13px;
  color: var(--g-text-1, #1f1f1f);
}
@media (max-width: 768px) {
  .follow-card { min-height: auto; }
}
@media (max-width: 480px) {
  .academy { gap: var(--g-space-4); }
  .follow-card__img { width: min(180px, 66vw); height: auto; aspect-ratio: 1; }
  .prefs__row { align-items: flex-start; }
}
</style>
