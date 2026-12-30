<!--
  MetricAccountsView — AI 测评账号管理(R4:仿自媒体账号管理)。

  替代原先散落在「新建测效果」页里的一个简单「管理 AI 账号登录」按钮:
  这里集中列出企业在各 AI 平台(豆包/文心/Kimi/千问/DeepSeek 等)登录的账号,
  支持 登录添加账号 / 重新登录 / 活性检测 / 重命名 / 删除,与自媒体账号管理体验一致。

  企业自有模式维持账号维护与租户级出口展示；平台托管模式只展示平台聚合可用性，
  不下发也不渲染公共账号身份、登录信息、凭据或出口信息。
-->
<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="06 效果监测"
      title="AI 账号"
      :subtitle="platformManaged ? '企业测评使用平台统一托管的 AI 账号' : '管理用于 AI 测评的各平台登录账号；登录与后续测评复用同一网络路径'"
    />

    <a-card :bordered="false">
      <div class="toolbar">
        <a-button v-if="!platformManaged" type="primary" @click="openLogin()">登录添加账号</a-button>
        <a-button :loading="loading" @click="refreshAccountMode">刷新</a-button>
      </div>

      <a-alert
        v-if="platformManaged"
        type="info"
        show-icon
        class="mb"
        message="AI 账号由平台统一托管"
        description="无需在企业端登录或维护账号。启动时会为有可用账号的 AI 平台选择账号；暂时没有可用账号的平台可保留在配置中，本轮省略，账号恢复后可在后续轮次参与。"
      />

      <a-alert
        v-else-if="desktopMonitorOnly"
        type="info"
        show-icon
        class="mb"
        message="当前 AI 监测走本地桌面客户端执行"
        :description="desktopOnlyReason || '请在本地桌面客户端中登录对应 AI 平台账号并开启「AI 自动监测」，监测结果将自动汇报给服务器并由服务器完成评分。'"
      />

      <a-alert
        v-else
        type="info"
        show-icon
        class="mb"
        message="已绑定代理时，同一企业所有 AI 平台的登录与后续询问复用该出口；未绑定且未开启强制代理时，使用服务器直连。同一平台可登录多个账号，测评时随机选号、失败自动换号。"
      />

      <!-- 本企业分配到的出口 IP(与扫码登录/任务执行同源 sticky;拉不到=暂未分配,首次使用时自动分配) -->
      <div v-if="!platformManaged && currentProxy" class="proxy-hint">
        <span class="proxy-label">本企业出口 IP</span>
        <span class="proxy-value">{{ currentProxy.ip }}</span>
        <span v-if="currentProxy.location" class="proxy-loc">· {{ currentProxy.location }}</span>
      </div>

      <a-table
        v-if="platformManaged"
        :data-source="platforms"
        :columns="managedColumns"
        :loading="loading"
        row-key="code"
        size="middle"
        :pagination="false"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'platform'">
            {{ record.name || platformName(record.code) }}
          </template>
          <template v-else-if="column.key === 'availability'">
            <a-tag :color="isManagedAvailable(record) ? 'green' : 'orange'">
              {{ isManagedAvailable(record) ? '可测' : '暂无可用账号' }}
            </a-tag>
            <span v-if="!isManagedAvailable(record) && record.bindable_reason" class="managed-reason">
              {{ record.bindable_reason }}
            </span>
          </template>
        </template>
        <template #emptyText>
          <a-empty description="暂无已启用的 AI 平台" />
        </template>
      </a-table>

      <a-table
        v-else
        :data-source="accounts"
        :columns="columns"
        :loading="loading"
        row-key="id"
        size="middle"
        :pagination="false"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'platform'">
            {{ platformName(record.platform_code) }}
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="STATUS[record.status]?.color || 'default'">
              {{ STATUS[record.status]?.label || record.status }}
            </a-tag>
            <a-tooltip v-if="record.last_check_note" :title="record.last_check_note">
              <QuestionCircleOutlined class="note-icon" />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'last_check_at'">
            {{ record.last_check_at ? fmt(record.last_check_at) : '—' }}
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space :size="2" wrap>
              <a-button type="link" size="small" @click="openPlatform(record)">打开平台</a-button>
              <a-button type="link" size="small" @click="openRelogin(record)">重新登录</a-button>
              <a-button type="link" size="small" :loading="checkingId === record.id" @click="onCheck(record)">活性检测</a-button>
              <a-button type="link" size="small" @click="openRename(record)">重命名</a-button>
              <a-popconfirm v-if="authStore.canManage" title="删除后该账号登录态将被清除,确定?" @confirm="onDelete(record)">
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
        <template #emptyText>
          <a-empty description="还没有已登录的 AI 账号">
            <a-button type="primary" size="small" @click="openLogin()">登录添加账号</a-button>
          </a-empty>
        </template>
      </a-table>
    </a-card>

    <!-- 复用测评交互式登录弹窗:reloginAccount 为空=新增账号(每次登录/贴 Cookie 都新建一行);
         非空=重新登录,仅刷新该账号登录态 -->
    <MetricLoginScanModal
      v-if="!platformManaged"
      v-model:open="loginOpen"
      :platforms="platforms"
      :relogin-account="reloginAccount"
    />

    <MetricPlatformModal
      v-if="!platformManaged"
      v-model:open="platformOpen"
      :account="platformAccount"
      :platform-name="platformAccount ? platformName(platformAccount.platform_code) : ''"
      @saved="reload"
    />

    <!-- 重命名 -->
    <a-modal v-if="!platformManaged" v-model:open="renameOpen" title="重命名账号" :confirm-loading="renameSaving" ok-text="保存" @ok="doRename">
      <a-input v-model:value="renameValue" :maxlength="120" placeholder="给该账号起个好记的名字" @press-enter="doRename" />
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { QuestionCircleOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import MetricLoginScanModal from './MetricLoginScanModal.vue'
import MetricPlatformModal from './MetricPlatformModal.vue'
import { metricApi, type MetricAccount, type PlatformInfo, type ProxyDisplay } from '@/api/metric'
import { useAuthStore } from '@/stores/auth'
import { formatDateTimeMinute } from '@/utils/dateTime'
import {
  managedPlatformAvailable,
  metricAccountSource,
  type MetricAccountSource,
} from '@/utils/metricAccountSource'

const authStore = useAuthStore()

const STATUS: Record<string, { label: string; color: string }> = {
  healthy: { label: '正常', color: 'green' },
  expired: { label: '登录过期', color: 'orange' },
  banned: { label: '已封禁', color: 'red' },
  unknown: { label: '未检测', color: 'default' },
}

const columns = [
  { title: '平台', key: 'platform' },
  { title: '账号名', dataIndex: 'account_name', key: 'account_name' },
  { title: '状态', key: 'status' },
  { title: '最后检测', key: 'last_check_at' },
  { title: '操作', key: 'action', width: 350 },
]
const managedColumns = [
  { title: '平台', key: 'platform' },
  { title: '托管状态', key: 'availability' },
]

const accounts = ref<MetricAccount[]>([])
const platformMap = ref<Record<string, string>>({})
const platforms = ref<PlatformInfo[]>([])
const loading = ref(false)
const accountSource = ref<MetricAccountSource>('tenant')
const desktopMonitorOnly = ref(false)
const desktopOnlyReason = ref('')
const platformManaged = computed(() => accountSource.value === 'platform')
const isManagedAvailable = (platform: PlatformInfo) => managedPlatformAvailable(platform)
// 本企业的出口代理 IP(租户级单 IP,与扫码登录/任务执行同源 sticky):展示给企业看,方便对账/排障
const currentProxy = ref<ProxyDisplay | null>(null)
async function reloadProxy() {
  try {
    const { data } = await metricApi.myProxy()
    currentProxy.value = data?.proxy ?? null
  } catch (e) {
    console.error('[metric] load my-proxy failed', e)
    currentProxy.value = null
  }
}

const fmt = (value: string) => formatDateTimeMinute(value)
function platformName(code: string): string {
  return platformMap.value[code] || code
}

async function reload() {
  loading.value = true
  try {
    const { data } = await metricApi.listAccounts()
    accountSource.value = metricAccountSource(data)
    accounts.value = platformManaged.value ? [] : (data.items || [])
    platformMap.value = data.platforms || {}
    if (platformManaged.value) {
      currentProxy.value = null
      loginOpen.value = false
      platformOpen.value = false
      renameOpen.value = false
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

async function loadPlatforms() {
  try {
    const { data } = await metricApi.listPlatforms()
    platforms.value = data.items || []
    desktopMonitorOnly.value = data.execution_channel === 'desktop'
    desktopOnlyReason.value = data.desktop_only_reason || ''
    if (metricAccountSource(data) === 'platform') accountSource.value = 'platform'
  } catch {
    /* 平台列表加载失败不阻断:登录弹窗内还会兜底 */
  }
}

async function refreshAccountMode() {
  await Promise.all([reload(), loadPlatforms()])
  if (!platformManaged.value) await reloadProxy()
}

function onManagedSourceChanged() {
  void refreshAccountMode()
}

// ── 登录弹窗 ──
const loginOpen = ref(false)
const platformOpen = ref(false)
const platformAccount = ref<MetricAccount | null>(null)
// 重登目标账号:空=新增模式(直接新账号登录,同平台可多账号);非空=只刷新该账号登录态
const reloginAccount = ref<{ id: number; platform_code: string; account_name: string } | null>(null)
function openLogin() {
  if (platformManaged.value) return
  reloginAccount.value = null
  loginOpen.value = true
}
function openRelogin(record: MetricAccount) {
  if (platformManaged.value) return
  reloginAccount.value = {
    id: record.id,
    platform_code: record.platform_code,
    account_name: record.account_name,
  }
  loginOpen.value = true
}
function openPlatform(record: MetricAccount) {
  if (platformManaged.value) return
  platformAccount.value = record
  platformOpen.value = true
}
// 弹窗关闭后刷新账号列表(可能新增/刷新了登录态)并清重登目标
watch(loginOpen, (v) => {
  if (!v) {
    reloginAccount.value = null
    reload()
  }
})
watch(platformOpen, (v) => {
  if (!v) platformAccount.value = null
})

// ── 活性检测 ──
const checkingId = ref<number | null>(null)
async function onCheck(record: MetricAccount) {
  if (platformManaged.value) return
  checkingId.value = record.id
  try {
    const { data } = await metricApi.checkAccountHealth(record.id)
    record.status = data.status || 'unknown'
    record.last_check_note = data.note || ''
    record.last_check_at = new Date().toISOString()
    message.success('检测完成:' + (STATUS[record.status]?.label || record.status))
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '检测失败')
  } finally {
    checkingId.value = null
  }
}

// ── 删除 ──
async function onDelete(record: MetricAccount) {
  if (!authStore.canManage || platformManaged.value) return
  try {
    await metricApi.deleteAccount(record.id)
    accounts.value = accounts.value.filter((a) => a.id !== record.id)
    message.success('已删除')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '删除失败')
  }
}

// ── 重命名 ──
const renameOpen = ref(false)
const renameSaving = ref(false)
const renameValue = ref('')
const renameTarget = ref<MetricAccount | null>(null)
function openRename(record: MetricAccount) {
  if (platformManaged.value) return
  renameTarget.value = record
  renameValue.value = record.account_name
  renameOpen.value = true
}
async function doRename() {
  if (!renameTarget.value || platformManaged.value) return
  const name = renameValue.value.trim()
  if (!name) { message.warning('账号名不能为空'); return }
  renameSaving.value = true
  try {
    await metricApi.renameAccount(renameTarget.value.id, name)
    renameTarget.value.account_name = name
    renameOpen.value = false
    message.success('已重命名')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '重命名失败')
  } finally {
    renameSaving.value = false
  }
}

onMounted(() => {
  window.addEventListener('geo:metric-account-source-changed', onManagedSourceChanged)
  void refreshAccountMode()
})
onBeforeUnmount(() => {
  window.removeEventListener('geo:metric-account-source-changed', onManagedSourceChanged)
})
</script>

<style scoped>
.toolbar {
  display: flex;
  gap: 8px;
  margin-bottom: 12px;
}
.mb {
  margin-bottom: 12px;
}
.note-icon {
  margin-left: 4px;
  color: var(--g-text-4, #94a3b8);
}
.managed-reason {
  margin-left: 8px;
  color: var(--g-text-3);
  font-size: var(--g-fs-sm, 12px);
}
/* 出口 IP 徽签:与 MetricTaskCreateView 的 proxy-hint 同款 */
.proxy-hint {
  margin-bottom: 12px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  background: var(--g-bg-2, #f4f6fa);
  border-radius: 4px;
  font-size: var(--g-fs-sm, 12px);
}
.proxy-hint .proxy-label {
  color: var(--g-text-3);
}
.proxy-hint .proxy-value {
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  color: var(--g-text-1);
  font-weight: 500;
}
.proxy-hint .proxy-loc {
  color: var(--g-text-2);
}
@media (max-width: 480px) {
  .toolbar { align-items: stretch; flex-direction: column; }
  .toolbar :deep(.ant-btn) { width: 100%; }
  .proxy-hint { align-items: flex-start; flex-wrap: wrap; }
}
</style>
