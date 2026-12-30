<template>
  <div>
    <PageHeader
      eyebrow="AI ACCOUNTS"
      title="AI 账号管理"
      subtitle="平台运营账号由 GEO 体检报告和选择平台托管的企业测评共用。同一 AI 平台可登录多个账号，企业测评每次只选一个正常账号执行。"
    />

    <a-alert v-for="blocker in queueBlockers" :key="blocker.proxy_id" type="error" show-icon class="queue-alert">
      <template #message>代理 #{{ blocker.proxy_id }} 的询问队列已阻塞</template>
      <template #description>
        已结束询问 #{{ blocker.query_ids }} 仍占用 {{ blocker.held }} 个名额，账号 #{{ blocker.account_ids }}；
        {{ blocker.pending }} 条询问等待约 {{ blocker.wait_minutes }} 分钟。请运维核实旧执行器退出后使用审计命令释放占用。
      </template>
    </a-alert>

    <SectionCard flush>
    <div class="probe-config">
      <div class="probe-title">工作日询问巡检</div>
      <div class="account-hint">周一至周五北京时间 10:00，每个运营账号随机提问一次；任何无法取得正确回答的情况都会推送企业微信通知。</div>
      <a-space wrap class="probe-controls">
        <a-switch v-model:checked="probeEnabled" :disabled="probeSaving || !probeWebhookConfigured && !probeWebhookInput.trim()" />
        <span>{{ probeEnabled ? '已启用' : '未启用' }}</span>
        <a-input-password v-model:value="probeWebhookInput" class="probe-url" autocomplete="new-password" :placeholder="probeWebhookConfigured ? '机器人地址已配置，留空保持不变' : '粘贴企业微信机器人 webhook 地址'" />
        <a-button type="primary" :loading="probeSaving" @click="saveProbeSettings">保存巡检设置</a-button>
      </a-space>
    </div>
      <div class="account-toolbar">
        <a-button type="primary" @click="openLogin()">登录添加账号</a-button>
        <a-button :loading="rebalanceLoading" @click="openRebalancePreview">按健康代理平均分配</a-button>
        <a-button :loading="accountsLoading" @click="refreshPage">刷新</a-button>
        <span class="account-hint">请通过活性检测确认账号为「正常」；只有正常账号可供企业托管测评使用。</span>
      </div>
      <a-table
        :data-source="accounts"
        :columns="accountColumns"
        :loading="accountsLoading"
        row-key="id"
        size="small"
        :pagination="false"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'platform'">
            {{ platformNameOf(record.platform_code) }}
          </template>
          <template v-else-if="column.key === 'login_name'">
            {{ record.login_name || '未记录' }}
          </template>
          <template v-else-if="column.key === 'proxy'">
            <template v-if="proxyRouteOf(record.id)">
              <div class="proxy-cell">
                <span class="proxy-ip">#{{ proxyRouteOf(record.id)!.proxy_id }} · {{ proxyRouteOf(record.id)!.proxy_ip || '未解析' }}</span>
                <a-tag :color="proxyRouteOf(record.id)!.pinned ? 'blue' : 'default'" class="proxy-mode-tag">
                  {{ proxyRouteOf(record.id)!.pinned ? '固定' : '默认' }}
                </a-tag>
              </div>
              <div v-if="proxyRouteOf(record.id)!.proxy_location" class="probe-time">
                {{ proxyRouteOf(record.id)!.proxy_location }}
              </div>
            </template>
            <span v-else>—</span>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="ACC_STATUS[record.status]?.color || 'default'">
              {{ ACC_STATUS[record.status]?.label || record.status }}
            </a-tag>
            <a-tooltip v-if="record.last_check_note" :title="record.last_check_note">
              <QuestionCircleOutlined class="account-note-icon" />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'last_check_at'">
            {{ record.last_check_at ? formatDateTimeMinute(record.last_check_at) : '—' }}
          </template>
      <template v-else-if="column.key === 'last_probe'">
        <template v-if="record.last_probe">
          <a-tooltip :title="record.last_probe.failure_reason || ''">
            <a-tag :color="record.last_probe.status === 'success' ? 'green' : record.last_probe.status === 'failed' ? 'red' : 'blue'">
              {{ record.last_probe.status === 'success' ? '回答正常' : record.last_probe.status === 'failed' ? '询问失败' : '巡检中' }}
            </a-tag>
          </a-tooltip>
          <div class="probe-time">{{ formatDateTimeMinute(record.last_probe.checked_at) }}</div>
        </template>
        <span v-else>—</span>
      </template>
          <template v-else-if="column.key === 'action'">
            <a-space :size="2" wrap>
              <a-button type="link" size="small" @click="openPlatform(record)">打开平台</a-button>
              <a-button type="link" size="small" @click="openRelogin(record)">重新登录</a-button>
              <a-button type="link" size="small" :loading="checkingId === record.id" @click="onCheckAccount(record)">活性检测</a-button>
              <a-button type="link" size="small" @click="openProxyModal(record)">设置代理</a-button>
              <a-button type="link" size="small" @click="openRename(record)">重命名</a-button>
              <a-popconfirm title="删除后该账号登录态将被清除,确定?" @confirm="onDeleteAccount(record)">
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
        <template #emptyText>
          <a-empty description="还没有已登录的 AI 账号,先登录才能发起体检或使用平台托管测评">
            <a-button type="primary" size="small" @click="openLogin()">登录添加账号</a-button>
          </a-empty>
        </template>
      </a-table>
    </SectionCard>

    <MetricLoginModal v-model:open="loginOpen" :platforms="platforms" :relogin-account="reloginAccount" />
    <MetricPlatformModal
      v-model:open="platformOpen"
      :account="platformAccount"
      :platform-name="platformAccount ? platformNameOf(platformAccount.platform_code) : ''"
      @saved="reloadAccounts"
    />

    <a-modal v-model:open="renameOpen" title="重命名账号" :confirm-loading="renameSaving" ok-text="保存" @ok="doRename">
      <a-input v-model:value="renameValue" :maxlength="120" placeholder="给该账号起个好记的名字" @press-enter="doRename" />
    </a-modal>

    <a-modal
      v-model:open="proxyModalOpen"
      title="设置账号代理 IP"
      :confirm-loading="proxySaving"
      ok-text="保存"
      @ok="doSaveAccountProxy"
    >
      <a-alert
        type="warning"
        show-icon
        class="proxy-modal-alert"
        message="更换出口代理 IP 后，部分 AI 平台可能要求重新验证或登录；保存后建议执行一次活性检测。"
      />
      <div v-if="proxyTarget" class="proxy-target-info">
        账号：<strong>{{ platformNameOf(proxyTarget.platform_code) }}</strong> · #{{ proxyTarget.id }}
        <span v-if="proxyTarget.account_name">（{{ proxyTarget.account_name }}）</span>
      </div>
      <a-select
        v-model:value="selectedProxyId"
        style="width: 100%"
        placeholder="请选择健康启用的代理 IP"
        :options="proxySelectOptions"
      />
    </a-modal>

    <a-modal
      v-model:open="rebalanceOpen"
      title="按健康代理平均分配预览"
      width="720px"
      :confirm-loading="rebalanceApplying"
      :ok-button-props="{ disabled: !rebalancePreview || rebalanceChangedCount === 0 }"
      ok-text="确认执行平均分配"
      @ok="doApplyRebalance"
    >
      <template v-if="rebalancePreview">
        <a-alert
          type="warning"
          show-icon
          class="proxy-modal-alert"
          message="分配按「同平台优先打散、各代理总量均衡」计算；正在执行询问或登录会话中的账号会自动跳过。更换代理后建议复检账号活性。"
        />
        <div class="rebalance-summary-title">代理分布变化（共 {{ rebalancePreview.proxies.length }} 个健康代理）</div>
        <div class="rebalance-proxy-grid">
          <div v-for="p in rebalancePreview.proxies" :key="p.id" class="rebalance-proxy-chip">
            <div class="proxy-ip">#{{ p.id }} · {{ p.ip }}</div>
            <div class="probe-time">{{ p.before_count }} → <strong>{{ p.after_count }}</strong> 个账号</div>
          </div>
        </div>
        <div class="rebalance-summary-title">
          待变更账号（{{ rebalanceChangedCount }} 个变更，{{ rebalancePreview.unchanged_count }} 个保持不变，{{ rebalancePreview.skipped.length }} 个忙碌跳过）
        </div>
        <a-table
          :data-source="rebalanceChangedItems"
          :columns="rebalancePlanColumns"
          row-key="account_id"
          size="small"
          :pagination="{ pageSize: 8, hideOnSinglePage: true }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'platform'">
              {{ platformNameOf(record.platform_code) }}
            </template>
            <template v-else-if="column.key === 'route'">
              #{{ record.source_proxy_id || '无' }} → <strong>#{{ record.target_proxy_id }}</strong>
            </template>
          </template>
        </a-table>
        <div v-if="rebalancePreview.skipped.length > 0" class="rebalance-skipped">
          已自动跳过忙碌账号：
          {{ rebalancePreview.skipped.map((s) => `#${s.account_id}(${platformNameOf(s.platform_code)})`).join('、') }}
        </div>
      </template>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { QuestionCircleOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import MetricLoginModal from '@/components/metricops/MetricLoginModal.vue'
import MetricPlatformModal from '@/components/metricops/MetricPlatformModal.vue'
import {
  metricOpsApi,
  type AccountProxyRoute,
  type HealthyProxyOption,
  type MetricAccount,
  type PlatformInfo,
  type QueueBlocker,
  type RebalanceAccountProxiesResult,
} from '@/api/metricOps'
import { settingsApi } from '@/api/settings'
import { formatDateTimeMinute } from '@/utils/dateTime'

const ACC_STATUS: Record<string, { label: string; color: string }> = {
  healthy: { label: '正常', color: 'green' },
  expired: { label: '登录过期', color: 'orange' },
  banned: { label: '已封禁', color: 'red' },
  unknown: { label: '未检测', color: 'default' },
}
const accountColumns = [
  { title: '平台', key: 'platform', width: 130 },
  { title: '账号编号', dataIndex: 'id', key: 'id', width: 95 },
  { title: '账号名', dataIndex: 'account_name', key: 'account_name' },
  { title: '登录标识', dataIndex: 'login_name', key: 'login_name' },
  { title: '代理 IP', key: 'proxy', width: 210 },
  { title: '状态', key: 'status', width: 120 },
  { title: '最后检测', key: 'last_check_at', width: 145 },
  { title: '最后询问巡检', key: 'last_probe', width: 145 },
  { title: '操作', key: 'action', width: 400 },
]
const accounts = ref<MetricAccount[]>([])
const platformMap = ref<Record<string, string>>({})
const platforms = ref<PlatformInfo[]>([])
const accountsLoading = ref(false)
const queueBlockers = ref<QueueBlocker[]>([])
const proxyRoutes = ref<Record<string, AccountProxyRoute>>({})
const healthyProxies = ref<HealthyProxyOption[]>([])
const defaultProxyId = ref(0)
let blockerPoll: ReturnType<typeof setInterval> | null = null

function proxyRouteOf(accountId: number): AccountProxyRoute | null {
  return proxyRoutes.value[String(accountId)] || null
}

async function loadProxyRoutes() {
  try {
    const { data } = await metricOpsApi.listAccountProxyRoutes()
    defaultProxyId.value = data.default_proxy_id || 0
    healthyProxies.value = data.proxies || []
    proxyRoutes.value = data.routes || {}
  } catch {
    // 代理路由读取失败不阻塞账号列表展示
  }
}

async function loadQueueBlockers() {
  try {
    const { data } = await metricOpsApi.queueBlockers()
    queueBlockers.value = data.blockers || []
  } catch {
    // Account management remains usable when the operational summary fails.
  }
}

function refreshPage() {
  void reloadAccounts()
  void loadProxyRoutes()
  void loadQueueBlockers()
}
const probeEnabled = ref(false)
const probeWebhookConfigured = ref(false)
const probeWebhookInput = ref('')
const probeSaving = ref(false)

async function loadProbeSettings() {
  try {
    const { data } = await settingsApi.list()
    const enabled = data.items.find((it) => it.category === 'metric' && it.key === 'account_probe_enabled')
    const webhook = data.items.find((it) => it.category === 'metric' && it.key === 'account_probe_webhook_url')
    probeEnabled.value = enabled?.value === 'true'
    probeWebhookConfigured.value = !!webhook?.has_value
  } catch {
    message.error('加载询问巡检设置失败')
  }
}

async function saveProbeSettings() {
  const url = probeWebhookInput.value.trim()
  if (probeEnabled.value && !probeWebhookConfigured.value && !url) {
    message.warning('请先填写企业微信机器人地址')
    return
  }
  probeSaving.value = true
  try {
    const items = [{ category: 'metric', key: 'account_probe_enabled', value: String(probeEnabled.value) }]
    if (url) items.push({ category: 'metric', key: 'account_probe_webhook_url', value: url })
    await settingsApi.save(items)
    if (url) probeWebhookConfigured.value = true
    probeWebhookInput.value = ''
    message.success('巡检设置已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存巡检设置失败')
  } finally {
    probeSaving.value = false
  }
}

function platformNameOf(code: string): string {
  return platformMap.value[code] || code
}

async function reloadAccounts() {
  accountsLoading.value = true
  try {
    const { data } = await metricOpsApi.listAccounts()
    accounts.value = data.items || []
    platformMap.value = data.platforms || {}
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载账号失败')
  } finally {
    accountsLoading.value = false
  }
}
async function loadPlatforms() {
  try {
    const { data } = await metricOpsApi.listPlatforms()
    platforms.value = data.items || []
  } catch {
    /* 平台列表加载失败不阻断:登录弹窗内还会兜底 */
  }
}

// reloginAccount 空=新增账号;非空=重新登录只刷新该账号登录态。
const loginOpen = ref(false)
const platformOpen = ref(false)
const platformAccount = ref<MetricAccount | null>(null)
const reloginAccount = ref<{ id: number; platform_code: string; account_name: string } | null>(null)
function openLogin() {
  reloginAccount.value = null
  loginOpen.value = true
}
function openRelogin(record: MetricAccount) {
  reloginAccount.value = { id: record.id, platform_code: record.platform_code, account_name: record.account_name }
  loginOpen.value = true
}
function openPlatform(record: MetricAccount) {
  platformAccount.value = record
  platformOpen.value = true
}
watch(platformOpen, (v) => {
  if (!v) platformAccount.value = null
})
watch(loginOpen, (v) => {
  if (!v) {
    reloginAccount.value = null
    void reloadAccounts()
    void loadPlatforms()
  }
})

const checkingId = ref<number | null>(null)
async function onCheckAccount(record: MetricAccount) {
  checkingId.value = record.id
  try {
    const { data } = await metricOpsApi.checkAccountHealth(record.id)
    record.status = data.status || 'unknown'
    record.last_check_note = data.note || ''
    record.last_check_at = new Date().toISOString()
    message.success('检测完成:' + (ACC_STATUS[record.status]?.label || record.status))
  } catch (e) {
    const response = (e as { response?: { status?: number; data?: { error?: string } } }).response
    const detail = response?.data?.error || ''
    if (response?.status === 409) {
      message.info('该账号正在执行询问或被手动占用，结束后再进行活性检测')
    } else {
      message.error(detail || '检测失败')
    }
  } finally {
    checkingId.value = null
  }
}

async function onDeleteAccount(record: MetricAccount) {
  try {
    await metricOpsApi.deleteAccount(record.id)
    accounts.value = accounts.value.filter((a) => a.id !== record.id)
    message.success('已删除')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '删除失败')
  }
}

const renameOpen = ref(false)
const renameSaving = ref(false)
const renameValue = ref('')
const renameTarget = ref<MetricAccount | null>(null)
function openRename(record: MetricAccount) {
  renameTarget.value = record
  renameValue.value = record.account_name
  renameOpen.value = true
}
async function doRename() {
  if (!renameTarget.value) return
  const name = renameValue.value.trim()
  if (!name) {
    message.warning('账号名不能为空')
    return
  }
  renameSaving.value = true
  try {
    await metricOpsApi.renameAccount(renameTarget.value.id, name)
    renameTarget.value.account_name = name
    renameOpen.value = false
    message.success('已重命名')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '重命名失败')
  } finally {
    renameSaving.value = false
  }
}

const proxyModalOpen = ref(false)
const proxySaving = ref(false)
const proxyTarget = ref<MetricAccount | null>(null)
const selectedProxyId = ref<number>(0)

const proxySelectOptions = computed(() => {
  const opts: { label: string; value: number }[] = [
    {
      label: defaultProxyId.value > 0
        ? `恢复默认共享代理（当前默认 #${defaultProxyId.value}）`
        : '恢复默认共享代理',
      value: 0,
    },
  ]
  for (const p of healthyProxies.value) {
    const loc = p.location ? ` · ${p.location}` : ''
    opts.push({
      label: `#${p.id} · ${p.ip}${loc}（当前 ${p.account_count} 个账号）`,
      value: p.id,
    })
  }
  return opts
})

function openProxyModal(record: MetricAccount) {
  proxyTarget.value = record
  const current = proxyRouteOf(record.id)
  selectedProxyId.value = current?.pinned ? current.proxy_id : 0
  proxyModalOpen.value = true
  void loadProxyRoutes()
}

async function doSaveAccountProxy() {
  if (!proxyTarget.value) return
  proxySaving.value = true
  try {
    const { data } = await metricOpsApi.setAccountProxy(proxyTarget.value.id, selectedProxyId.value)
    proxyModalOpen.value = false
    const pendingHint = data.pending_queries_updated > 0
      ? `，同步更新了 ${data.pending_queries_updated} 条待执行询问`
      : ''
    message.success(
      data.pinned
        ? `已固定绑定至代理 #${data.target_proxy_id}${pendingHint}`
        : `已恢复默认共享代理 #${data.target_proxy_id}${pendingHint}`,
    )
    await loadProxyRoutes()
  } catch (e) {
    const resp = (e as { response?: { status?: number; data?: { error?: string } } }).response
    if (resp?.status === 409) {
      message.warning(resp.data?.error || '该账号当前正在执行询问或登录会话，请稍后再切换代理')
    } else {
      message.error(resp?.data?.error || '设置代理失败')
    }
  } finally {
    proxySaving.value = false
  }
}

const rebalanceOpen = ref(false)
const rebalanceLoading = ref(false)
const rebalanceApplying = ref(false)
const rebalancePreview = ref<RebalanceAccountProxiesResult | null>(null)
const rebalancePlanColumns = [
  { title: '账号编号', dataIndex: 'account_id', key: 'account_id', width: 95 },
  { title: '平台', key: 'platform', width: 110 },
  { title: '账号名', dataIndex: 'account_name', key: 'account_name' },
  { title: '代理变化', key: 'route', width: 150 },
]
const rebalanceChangedItems = computed(() => (rebalancePreview.value?.plan || []).filter((it) => it.changed))
const rebalanceChangedCount = computed(() => rebalanceChangedItems.value.length)

async function openRebalancePreview() {
  rebalanceLoading.value = true
  try {
    const { data } = await metricOpsApi.rebalanceAccountProxies(true)
    rebalancePreview.value = data
    rebalanceOpen.value = true
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '生成平均分配预览失败')
  } finally {
    rebalanceLoading.value = false
  }
}

async function doApplyRebalance() {
  rebalanceApplying.value = true
  try {
    const { data } = await metricOpsApi.rebalanceAccountProxies(false)
    rebalanceOpen.value = false
    rebalancePreview.value = null
    const skipHint = data.skipped.length > 0 ? `，跳过忙碌账号 ${data.skipped.length} 个` : ''
    message.success(`平均分配完成：已更新 ${data.applied_count} 个账号${skipHint}`)
    await Promise.all([reloadAccounts(), loadProxyRoutes()])
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '执行平均分配失败')
  } finally {
    rebalanceApplying.value = false
  }
}

onMounted(() => {
  void reloadAccounts()
  void loadProxyRoutes()
  void loadQueueBlockers()
  blockerPoll = setInterval(() => void loadQueueBlockers(), 60_000)
  void loadPlatforms()
  void loadProbeSettings()
})
onUnmounted(() => {
  if (blockerPoll) clearInterval(blockerPoll)
})
</script>

<style scoped>
.queue-alert { margin-bottom: 16px; }
.account-toolbar {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.probe-config {
  padding: 16px 20px;
  border-bottom: 1px solid var(--g-border, #e5e7eb);
}
.probe-title { font-weight: 600; margin-bottom: 4px; }
.probe-controls { margin-top: 10px; }
.probe-url { width: min(440px, 80vw); }
.probe-time { font-size: 12px; color: var(--g-text-3, #94a3b8); }
.account-hint {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  line-height: 1.7;
}
.account-note-icon {
  margin-left: 4px;
  color: var(--g-text-3, #94a3b8);
}
.proxy-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.proxy-ip {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
}
.proxy-mode-tag {
  margin-inline-end: 0;
}
.proxy-modal-alert {
  margin-bottom: 12px;
}
.proxy-target-info {
  margin-bottom: 10px;
  font-size: 13px;
}
.rebalance-summary-title {
  font-weight: 600;
  font-size: 13px;
  margin: 10px 0 8px;
}
.rebalance-proxy-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 8px;
  margin-bottom: 12px;
}
.rebalance-proxy-chip {
  padding: 8px 10px;
  border: 1px solid var(--g-border, #e5e7eb);
  border-radius: 6px;
  background: var(--g-bg-subtle, #fafafa);
}
.rebalance-skipped {
  margin-top: 10px;
  font-size: 12px;
  color: var(--g-text-3, #64748b);
}
</style>
