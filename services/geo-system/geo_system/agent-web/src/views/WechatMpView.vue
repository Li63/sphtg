<!--
  WechatMpView(代理)— 微信公众号(运营学堂)配置。

  公众号是【代理配置 → 下发给旗下企业客户(运营学堂)】的能力:企业客户关注本代理号、扫带参码绑定本企业,
  接收业务通知(文章/媒体/自动任务/AI 测评…)与运营知识。本页:公众号接入 / 自定义菜单 / 自动回复 /
  推送规则 / 关注者。⚠ 带参二维码 + 模板消息 + 自定义菜单需微信认证服务号。
-->
<template>
  <div class="page">
    <PageHeader v-if="!embedded" title="微信公众号 · 运营学堂" description="配置公众号、菜单、自动回复和业务通知，供企业客户关注绑定。" eyebrow="WECHAT CHANNEL" />

    <SectionCard flush>
      <a-tabs v-model:active-key="tab" class="wechat-tabs">
        <!-- 公众号接入 -->
        <a-tab-pane key="account" tab="公众号接入">
          <a-alert
            type="info" show-icon class="mb-4"
            message="需微信认证服务号"
            description="带参二维码、模板消息、自定义菜单要求已认证服务号;请在微信公众平台后台「开发-基本配置」配置服务器地址(URL)与 Token。"
          />
          <a-form layout="vertical" :model="form" style="max-width: 640px">
            <a-form-item label="公众号名称">
              <a-input v-model:value="form.name" autocomplete="off" />
            </a-form-item>
            <a-row :gutter="16">
              <a-col :span="12">
                <a-form-item label="AppID" required>
                  <a-input v-model:value="form.app_id" placeholder="wx 开头" autocomplete="off" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="AppSecret">
                  <a-input-password
                    v-model:value="form.app_secret" autocomplete="new-password"
                    :placeholder="account?.has_secret ? '已配置,留空表示不修改' : '从公众号后台获取'"
                  />
                </a-form-item>
              </a-col>
            </a-row>
            <a-row :gutter="16">
              <a-col :span="12">
                <a-form-item label="服务器配置 Token">
                  <a-input v-model:value="form.mp_token" autocomplete="off" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="账号类型">
                  <a-select v-model:value="form.account_type">
                    <a-select-option value="service">认证服务号</a-select-option>
                    <a-select-option value="subscription">订阅号</a-select-option>
                  </a-select>
                </a-form-item>
              </a-col>
            </a-row>
            <a-form-item label="EncodingAESKey(可选,安全模式)">
              <a-input-password
                v-model:value="form.encoding_aes_key" autocomplete="new-password"
                :placeholder="account?.has_aes_key ? '已配置,留空表示不修改' : '仅安全模式需要,可留空'"
              />
            </a-form-item>
            <a-form-item label="静态二维码图 URL(可选,回落用)">
              <a-input v-model:value="form.qr_image_url" autocomplete="off" />
            </a-form-item>
            <a-form-item label="启用">
              <a-switch :checked="form.enabled === 1" @change="(v: boolean) => form.enabled = v ? 1 : 0" />
            </a-form-item>

            <a-alert v-if="account?.callback_url" type="success" show-icon class="mb-4">
              <template #message>把下面的「服务器地址(URL)」填进微信公众平台后台:</template>
              <template #description>
                <div class="cb">
                  <code class="callback">{{ account.callback_url }}</code>
                  <a-button size="small" @click="copy(account.callback_url)">复制</a-button>
                </div>
              </template>
            </a-alert>

            <a-button type="primary" :loading="saving" @click="onSave">保存</a-button>
          </a-form>
        </a-tab-pane>

        <a-tab-pane key="menu" tab="自定义菜单">
          <WechatMenuEditor v-if="hasAccount" />
          <a-empty v-else description="请先在「公众号接入」保存公众号配置" />
        </a-tab-pane>

        <a-tab-pane key="reply" tab="自动回复">
          <WechatAutoReplyEditor v-if="hasAccount" />
          <a-empty v-else description="请先在「公众号接入」保存公众号配置" />
        </a-tab-pane>

        <a-tab-pane key="push" tab="推送规则">
          <WechatPushRules v-if="hasAccount" />
          <a-empty v-else description="请先在「公众号接入」保存公众号配置" />
        </a-tab-pane>

        <a-tab-pane key="followers" tab="关注者">
          <p class="hint mb-4">关注者 = 关注本代理号并绑定企业的运营者(按来源企业归属)。</p>
          <a-table
            :data-source="followers" :columns="followerColumns" :loading="loadingFollowers"
            row-key="id" size="small"
            :pagination="{ current: fPage, pageSize: 20, total: fTotal, onChange: (p: number) => { fPage = p; loadFollowers() } }"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'subscribed'">
                <a-tag :color="record.subscribed === 1 ? 'green' : 'default'">{{ record.subscribed === 1 ? '已关注' : '已取关' }}</a-tag>
              </template>
              <template v-else-if="column.key === 'bound_tenant_id'">{{ record.bound_tenant_id || '—' }}</template>
              <template v-else-if="column.key === 'subscribed_at'">{{ formatDateTime(record.subscribed_at) }}</template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import WechatMenuEditor from '@/views/wechatMp/WechatMenuEditor.vue'
import WechatAutoReplyEditor from '@/views/wechatMp/WechatAutoReplyEditor.vue'
import WechatPushRules from '@/views/wechatMp/WechatPushRules.vue'
import { wechatMpApi, type WechatMpAccount, type WechatMpFollower } from '@/api/wechatMp'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

// embedded=true:被「商学院」聚合页作为「推送渠道」Tab 复用,隐藏自身页头。
defineProps<{ embedded?: boolean }>()

const tab = ref('account')
const account = ref<WechatMpAccount | null>(null)
const hasAccount = computed(() => !!account.value?.app_id)
const saving = ref(false)
const form = reactive({
  name: '', app_id: '', app_secret: '', mp_token: '', encoding_aes_key: '',
  account_type: 'service', qr_image_url: '', enabled: 0,
})

const followerColumns = [
  { title: 'OpenID', dataIndex: 'open_id', key: 'open_id', ellipsis: true },
  { title: '昵称', dataIndex: 'nickname', key: 'nickname' },
  { title: '来源企业', key: 'bound_tenant_id' },
  { title: '状态', key: 'subscribed' },
  { title: '关注时间', dataIndex: 'subscribed_at', key: 'subscribed_at' },
]
const followers = ref<WechatMpFollower[]>([])
const loadingFollowers = ref(false)
const fPage = ref(1)
const fTotal = ref(0)

async function load() {
  try {
    const { data } = await wechatMpApi.get()
    account.value = data.account
    if (data.account) {
      form.name = data.account.name
      form.app_id = data.account.app_id
      form.mp_token = data.account.mp_token
      form.account_type = data.account.account_type || 'service'
      form.qr_image_url = data.account.qr_image_url
      form.enabled = data.account.enabled
    }
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  }
}

async function loadFollowers() {
  loadingFollowers.value = true
  try {
    const { data } = await wechatMpApi.followers({ page: fPage.value, page_size: 20 })
    followers.value = data.items || []
    fTotal.value = data.total || 0
  } catch {
    /* 无公众号时返回空,忽略 */
  } finally {
    loadingFollowers.value = false
  }
}

async function onSave() {
  if (!form.app_id.trim()) { message.warning('请填写 AppID'); return }
  saving.value = true
  try {
    const { data } = await wechatMpApi.save({
      app_id: form.app_id.trim(),
      app_secret: form.app_secret || undefined,
      mp_token: form.mp_token.trim(),
      encoding_aes_key: form.encoding_aes_key || undefined,
      account_type: form.account_type,
      name: form.name.trim(),
      qr_image_url: form.qr_image_url.trim(),
      enabled: form.enabled,
    })
    account.value = data.account
    form.app_secret = ''
    form.encoding_aes_key = ''
    message.success('已保存')
    loadFollowers()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

function copy(text: string) {
  navigator.clipboard?.writeText(text).then(() => message.success('已复制'))
}

onMounted(() => { load(); loadFollowers() })
</script>

<style scoped>
.page { padding: 4px; }
.wechat-tabs { padding: 0 var(--g-space-5) var(--g-space-5); }
.head { margin-bottom: 16px; }
.head h2 { margin: 0 0 4px; font-size: 20px; }
.hint { color: var(--g-text-3, #8c8c8c); font-size: 13px; margin: 0; }
.mb-4 { margin-bottom: 16px; }
.cb { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.callback { word-break: break-all; background: rgba(0,0,0,0.04); padding: 2px 6px; border-radius: 4px; }
@media (max-width: 520px) {
  .wechat-tabs { padding: 0 var(--g-space-3) var(--g-space-3); }
  .page :deep(.ant-row > .ant-col-12) { max-width: 100%; flex: 0 0 100%; }
}
</style>
