<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="企业设置"
      title="媒体矩阵设备"
      subtitle="在本机同步平台登录态，并接收明确选择为桌面渠道的发布任务"
    />

    <a-alert
      type="info"
      show-icon
      message="每个企业只保留一台有效发布设备"
      description="浏览器始终可见，普通人工操作可与 Agent 并行；导航、关闭页面或切换账号等破坏性操作会暂停并重新校验。桌面离线时任务继续等待，不会自动切换线上发布。替换或撤销设备后，旧设备不能继续领取和上报任务。"
      class="intro"
    />

    <a-card title="已授权设备">
      <template #extra><a-button :loading="loading" @click="load()">刷新</a-button></template>
      <a-table :columns="columns" :data-source="devices" :loading="loading" row-key="id" :pagination="false">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'device'">
            <strong>{{ record.name }}</strong>
            <div class="muted">用户 #{{ record.user_id }} · {{ record.os || 'Windows' }} · {{ record.client_version || '未知版本' }}</div>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.revoked_at ? 'default' : isOnline(record) ? 'green' : 'orange'" :bordered="false">
              {{ record.revoked_at ? '已撤销' : isOnline(record) ? '在线' : '离线' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'lastSeen'">{{ fmt(record.last_seen_at, '尚未使用') }}</template>
          <template v-else-if="column.key === 'refreshExpiry'">{{ fmt(record.refresh_expires_at) }}</template>
          <template v-else-if="column.key === 'actions'">
            <a-popconfirm
              v-if="!record.revoked_at"
              title="撤销后该设备必须重新输入企业邮箱和密码，确认继续？"
              @confirm="revoke(record.id)"
            >
              <a-button type="link" danger :loading="busyId === record.id">撤销设备</a-button>
            </a-popconfirm>
            <span v-else class="muted">—</span>
          </template>
        </template>
      </a-table>
    </a-card>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { desktopDevicesApi, type DesktopDevice } from '@/api/desktopDevices'
import { formatDateTime } from '@/utils/dateTime'

const devices = ref<DesktopDevice[]>([])
const loading = ref(false)
const busyId = ref('')
const columns = [
  { title: '设备', key: 'device' },
  { title: '状态', key: 'status', width: 110 },
  { title: '最近使用', key: 'lastSeen', width: 190 },
  { title: '设备授权到期', key: 'refreshExpiry', width: 190 },
  { title: '操作', key: 'actions', width: 120 },
]

const fmt = (value?: string, fallback = '—') => formatDateTime(value, fallback)
const isOnline = (device: DesktopDevice) => {
  if (device.revoked_at || !device.last_seen_at) return false
  const lastSeen = Date.parse(device.last_seen_at)
  return Number.isFinite(lastSeen) && Date.now() - lastSeen < 30_000
}

async function load(silent = false) {
  if (!silent) loading.value = true
  try {
    const { data } = await desktopDevicesApi.list()
    devices.value = data.items || []
  } catch {
    if (!silent) message.error('桌面设备列表加载失败')
  } finally {
    if (!silent) loading.value = false
  }
}

async function revoke(id: string) {
  busyId.value = id
  try {
    await desktopDevicesApi.revoke(id)
    message.success('设备已撤销')
    await load()
  } catch {
    message.error('撤销设备失败')
  } finally {
    busyId.value = ''
  }
}

let refreshTimer: ReturnType<typeof setInterval> | null = null
onMounted(async () => {
  await load()
  // 执行器约每 5 秒心跳；10 秒静默刷新兼顾在线状态时效和接口压力。
  refreshTimer = setInterval(() => void load(true), 10_000)
})
onBeforeUnmount(() => {
  if (refreshTimer) clearInterval(refreshTimer)
  refreshTimer = null
})
</script>

<style scoped>
.intro { margin-bottom: 16px; }
.muted { color: var(--g-text-3); font-size: 12px; margin-top: 3px; }
</style>
