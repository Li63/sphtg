<template>
  <SectionCard title="账号保护恢复" flush>
    <div class="guard-intro">
      远端浏览器响应中断或执行器退出后，账号会保持保护状态。先核对关联发布记录与旧浏览器进程，再解除确切的一条保护；解除不会重试或修改稿件。
      <a-button type="link" size="small" :loading="loading" @click="load">刷新</a-button>
    </div>
    <a-table
      :columns="columns"
      :data-source="guards"
      :loading="loading"
      row-key="id"
      :pagination="{ pageSize: 10 }"
      :scroll="{ x: 900 }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'reason'">{{ reasonLabel(record.reason) }}</template>
        <template v-else-if="column.key === 'record'">
          {{ record.record_id ? `#${record.record_id}` : '—' }}
          <div v-if="record.record_status" class="record-state">{{ record.record_status }} · {{ record.submit_started ? '已开始最终提交' : '未开始最终提交' }}</div>
        </template>
        <template v-else-if="column.key === 'action'">
          <a-button type="link" danger @click="openRecovery(record)">强制恢复</a-button>
        </template>
      </template>
    </a-table>
  </SectionCard>

  <a-modal :open="!!selected" title="强制恢复账号使用" :footer="null" @cancel="closeRecovery">
    <template v-if="selected">
      <a-alert
        type="warning"
        show-icon
        :message="`企业 #${selected.tenant_id} · 账号 #${selected.account_id} · 保护会话 #${selected.id}`"
        :description="`关联发布记录 ${selected.record_id ? `#${selected.record_id}` : '未知'}。必须先确认旧浏览器进程已停止，并核对该记录的收稿结果；仅解除账号占用，不会重发。`"
      />
      <div class="guard-confirm">
        <a-checkbox v-model:checked="oldBrowserStopped">我已确认旧浏览器进程停止，并已核对关联发布记录</a-checkbox>
      </div>
      <div class="guard-actions">
        <a-button @click="closeRecovery">取消</a-button>
        <a-button danger type="primary" :disabled="!oldBrowserStopped" :loading="clearing" @click="clear">确认强制恢复</a-button>
      </div>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import SectionCard from '@/components/SectionCard.vue'
import { desktopAcceptanceApi, type OrphanAccountGuard } from '@/api/desktopAcceptance'

const guards = ref<OrphanAccountGuard[]>([])
const loading = ref(false)
const clearing = ref(false)
const selected = ref<OrphanAccountGuard | null>(null)
const oldBrowserStopped = ref(false)
const columns = [
  { title: '保护会话', dataIndex: 'id', key: 'id' },
  { title: '企业 ID', dataIndex: 'tenant_id', key: 'tenant_id' },
  { title: '账号 ID', dataIndex: 'account_id', key: 'account_id' },
  { title: '平台', dataIndex: 'platform_code', key: 'platform_code' },
  { title: '关联记录', key: 'record' },
  { title: '原因', key: 'reason' },
  { title: '更新时间', dataIndex: 'updated_at', key: 'updated_at' },
  { title: '操作', key: 'action' },
]

function reasonLabel(reason: string): string {
  return {
    transport_ambiguous: '远端响应中断',
    worker_hard_timeout: '执行器硬超时',
    desktop_lease_expired: '桌面租约过期',
    manual_window_orphaned: '平台窗口遗留',
    executor_exit_unconfirmed: '执行器退出未确认',
  }[reason] || '执行器退出未确认'
}

async function load() {
  loading.value = true
  try {
    const { data } = await desktopAcceptanceApi.listOrphanAccountGuards()
    guards.value = data.items || []
  } catch {
    message.error('读取账号保护状态失败')
  } finally {
    loading.value = false
  }
}

function openRecovery(guard: OrphanAccountGuard) {
  selected.value = guard
  oldBrowserStopped.value = false
}

function closeRecovery() {
  if (clearing.value) return
  selected.value = null
  oldBrowserStopped.value = false
}

async function clear() {
  if (!selected.value || !oldBrowserStopped.value || clearing.value) return
  clearing.value = true
  try {
    await desktopAcceptanceApi.clearOrphanAccountGuard(selected.value)
    message.success(`保护会话 #${selected.value.id} 已解除`)
    selected.value = null
    oldBrowserStopped.value = false
    await load()
  } catch {
    message.error('解除失败；请刷新并核对旧进程与保护状态')
  } finally {
    clearing.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.guard-intro { padding: 16px; color: #595959; }
.record-state { color: #8c8c8c; font-size: 12px; }
.guard-confirm { margin: 20px 0; }
.guard-actions { display: flex; justify-content: flex-end; gap: 8px; }
</style>
