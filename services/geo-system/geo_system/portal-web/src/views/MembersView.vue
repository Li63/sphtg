<template>
  <div class="page-wrap">
    <PageHeader eyebrow="企业设置" title="成员管理" subtitle="创建只读成员并管理其登录状态；成员无法修改企业业务数据" />

    <a-card>
      <div class="member-toolbar">
        <a-alert
          type="info"
          show-icon
          message="新成员固定为只读角色"
          description="成员可查看企业内容并绑定自己的自媒体账号，不能新增、编辑、删除、发布或查看费用。"
        />
        <a-space>
          <a-button :loading="loading" @click="loadMembers">刷新</a-button>
          <a-button type="primary" @click="openCreate">创建成员</a-button>
        </a-space>
      </div>

      <a-table :columns="columns" :data-source="members" :loading="loading" row-key="id" :pagination="false">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <strong>{{ record.display_name || record.username || '—' }}</strong>
          </template>
          <template v-else-if="column.key === 'role'">
            <a-tag color="blue" :bordered="false">只读成员</a-tag>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.status === 1 ? 'green' : 'default'" :bordered="false">
              {{ record.status === 1 ? '已启用' : '已停用' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'createdAt'">{{ fmtTime(record.created_at) }}</template>
          <template v-else-if="column.key === 'actions'">
            <a-space :size="4" wrap>
              <a-popconfirm
                :title="record.status === 1 ? '停用后该成员的已有会话将立即失效，确认停用？' : '确认重新启用该成员？'"
                @confirm="toggleStatus(record)"
              >
                <a-button type="link" size="small" :danger="record.status === 1" :loading="busyIds.includes(record.id)">
                  {{ record.status === 1 ? '停用' : '启用' }}
                </a-button>
              </a-popconfirm>
              <a-popconfirm title="重置后旧密码及已有会话立即失效，确认继续？" @confirm="resetPassword(record)">
                <a-button type="link" size="small" :loading="busyIds.includes(record.id)">重置密码</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-modal
      v-model:open="createOpen"
      title="创建只读成员"
      ok-text="创建"
      cancel-text="取消"
      :confirm-loading="creating"
      @ok="createMember"
    >
      <a-form layout="vertical">
        <a-form-item label="姓名" required>
          <a-input v-model:value="draft.display_name" maxlength="80" placeholder="用于企业端展示" />
        </a-form-item>
        <a-form-item label="登录邮箱" required>
          <a-input v-model:value="draft.email" type="email" maxlength="190" placeholder="member@example.com" />
        </a-form-item>
        <a-form-item label="初始密码">
          <a-input-password v-model:value="draft.password" maxlength="128" placeholder="留空则由系统生成安全密码" />
          <div class="field-tip">系统生成的密码只会显示一次，请及时交给成员。</div>
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal v-model:open="credentialOpen" title="一次性登录凭据" :footer="null" :closable="false" :mask-closable="false">
      <a-alert type="warning" show-icon message="请现在复制密码" description="关闭后将无法再次查看；请通过安全渠道交给成员。" />
      <a-descriptions bordered :column="1" class="credential-box">
        <a-descriptions-item label="登录邮箱">{{ credential.email }}</a-descriptions-item>
        <a-descriptions-item label="初始密码">
          <a-typography-text copyable class="credential-password">{{ credential.password }}</a-typography-text>
        </a-descriptions-item>
      </a-descriptions>
      <div class="credential-actions"><a-button type="primary" @click="credentialOpen = false">我已保存</a-button></div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { membersApi, type PortalMember } from '@/api/members'
import { formatDateTime } from '@/utils/dateTime'

const members = ref<PortalMember[]>([])
const loading = ref(false)
const busyIds = ref<number[]>([])
const createOpen = ref(false)
const creating = ref(false)
const credentialOpen = ref(false)
const credential = reactive({ email: '', password: '' })
const draft = reactive({ email: '', display_name: '', password: '' })

const columns = [
  { title: '姓名', key: 'name' },
  { title: '邮箱', dataIndex: 'email', key: 'email' },
  { title: '角色', key: 'role', width: 120 },
  { title: '状态', key: 'status', width: 100 },
  { title: '创建时间', key: 'createdAt', width: 180 },
  { title: '操作', key: 'actions', width: 180 },
]

function errText(err: unknown, fallback: string): string {
  return (err as { response?: { data?: { error?: string } } })?.response?.data?.error || fallback
}

const fmtTime = (value?: string) => formatDateTime(value)

async function loadMembers() {
  loading.value = true
  try {
    const { data } = await membersApi.list()
    members.value = data.items || []
  } catch (err) {
    message.error(errText(err, '成员列表加载失败'))
  } finally {
    loading.value = false
  }
}

function openCreate() {
  Object.assign(draft, { email: '', display_name: '', password: '' })
  createOpen.value = true
}

function showCredential(email: string, password?: string) {
  if (!password) return
  credential.email = email
  credential.password = password
  credentialOpen.value = true
}

async function createMember() {
  if (!draft.display_name.trim() || !draft.email.trim()) {
    message.warning('请填写姓名和登录邮箱')
    return
  }
  if (draft.password && draft.password.length < 8) {
    message.warning('初始密码至少 8 位；也可留空由系统生成')
    return
  }
  creating.value = true
  try {
    const { data } = await membersApi.create({
      display_name: draft.display_name.trim(),
      email: draft.email.trim(),
      password: draft.password || undefined,
    })
    createOpen.value = false
    message.success('成员已创建')
    showCredential(draft.email.trim(), data.generated_password || data.initial_password || data.password || draft.password)
    await loadMembers()
  } catch (err) {
    message.error(errText(err, '创建失败'))
  } finally {
    creating.value = false
  }
}

async function toggleStatus(member: PortalMember) {
  busyIds.value.push(member.id)
  try {
    await membersApi.setStatus(member.id, member.status === 1 ? 0 : 1)
    message.success(member.status === 1 ? '成员已停用' : '成员已启用，请重新登录')
    await loadMembers()
  } catch (err) {
    message.error(errText(err, '状态修改失败'))
  } finally {
    busyIds.value = busyIds.value.filter((id) => id !== member.id)
  }
}

async function resetPassword(member: PortalMember) {
  busyIds.value.push(member.id)
  try {
    const { data } = await membersApi.resetPassword(member.id)
    const password = data.generated_password || data.initial_password || data.password
    if (!password) throw new Error('服务端未返回新密码')
    showCredential(member.email, password)
    message.success('密码已重置，旧会话已失效')
  } catch (err) {
    message.error(errText(err, '密码重置失败'))
  } finally {
    busyIds.value = busyIds.value.filter((id) => id !== member.id)
  }
}

onMounted(loadMembers)
</script>

<style scoped>
.member-toolbar { display: flex; align-items: flex-start; justify-content: space-between; gap: 24px; margin-bottom: 20px; }
.member-toolbar :deep(.ant-alert) { flex: 1; }
.field-tip { color: var(--g-text-3); font-size: 12px; margin-top: 6px; }
.credential-box { margin-top: 18px; }
.credential-password { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-weight: 600; }
.credential-actions { display: flex; justify-content: flex-end; margin-top: 20px; }
@media (max-width: 720px) { .member-toolbar { flex-direction: column; } }
</style>
