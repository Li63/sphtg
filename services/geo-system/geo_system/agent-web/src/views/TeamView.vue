<template>
  <div class="page">
    <PageHeader title="团队成员" description="管理代理团队登录账号；管理员可新增、重置密码和启停账号。" eyebrow="ACCESS CONTROL">
      <template #actions><a-space wrap>
        <a-input-search v-model:value="keyword" placeholder="搜索邮箱 / 名称" style="width: 220px" allow-clear @search="reload" />
        <a-button v-if="isAdmin" type="primary" @click="openCreate">
          <template #icon><PlusOutlined /></template>
          新增成员
        </a-button>
      </a-space></template>
    </PageHeader>

    <a-alert
      v-if="!isAdmin"
      type="info"
      show-icon
      class="mb"
      message="你是团队成员账号,仅可查看团队列表;新增/重置/启停需代理管理员操作。"
    />

    <SectionCard flush><a-table
      :columns="cols"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :pagination="pagination"
      @change="onTableChange"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'email'">
          <div class="cell-name">
            <span class="cell-name__title">
              {{ record.display_name || record.email }}
              <a-tag v-if="record.id === myId" color="blue" class="me-tag">我</a-tag>
            </span>
            <span class="cell-name__id">{{ record.email }}</span>
          </div>
        </template>
        <template v-else-if="column.key === 'role'">
          <a-tag :color="record.role === 'agent_admin' ? 'gold' : 'default'">
            {{ record.role === 'agent_admin' ? '管理员' : '成员' }}
          </a-tag>
        </template>
        <template v-else-if="column.key === 'status'">
          <StatusTag :tone="record.status === 1 ? 'success' : 'danger'" :label="record.status === 1 ? '正常' : '停用'" />
        </template>
        <template v-else-if="column.key === 'last_login_at'">
          <span class="text-muted">{{ formatDateTime(record.last_login_at, '从未登录') }}</span>
        </template>
        <template v-else-if="column.key === 'op'">
          <a-space v-if="isAdmin" :size="2">
            <a-button type="link" size="small" @click="openReset(record)">重置密码</a-button>
            <template v-if="record.id !== myId">
              <a-popconfirm
                :title="`确认${record.status === 1 ? '停用' : '启用'}「${record.display_name || record.email}」?`"
                ok-text="确认"
                cancel-text="取消"
                @confirm="toggle(record)"
              >
                <a-button type="link" size="small" :danger="record.status === 1">
                  {{ record.status === 1 ? '停用' : '启用' }}
                </a-button>
              </a-popconfirm>
            </template>
          </a-space>
          <span v-else class="text-muted">—</span>
        </template>
      </template>
    </a-table></SectionCard>

    <!-- 新增成员 -->
    <a-modal v-model:open="createOpen" title="新增团队成员" :confirm-loading="creating" ok-text="创建" @ok="doCreate">
      <a-form layout="vertical">
        <a-form-item label="登录邮箱" required>
          <a-input v-model:value="form.email" placeholder="用于登录代理控制台" />
        </a-form-item>
        <a-form-item label="初始密码(≥6 位)" required>
          <a-input-password v-model:value="form.password" />
        </a-form-item>
        <a-form-item label="显示名称">
          <a-input v-model:value="form.display_name" placeholder="如:运营小王" />
        </a-form-item>
        <a-form-item label="角色">
          <a-select v-model:value="form.role" :options="roleOptions" />
        </a-form-item>
        <div class="hint">管理员可管理客户、钱包、品牌等全部功能;成员同样可操作,但不能管理团队成员。</div>
      </a-form>
    </a-modal>

    <!-- 重置密码 -->
    <a-modal v-model:open="resetOpen" :title="`重置密码 — ${current?.display_name || current?.email || ''}`" :confirm-loading="resetting" ok-text="重置" @ok="doReset">
      <a-form layout="vertical">
        <a-form-item label="新密码(≥6 位)" required>
          <a-input-password v-model:value="resetPwd" placeholder="重置后请通知该成员" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined } from '@ant-design/icons-vue'
import { agentApi, type CustomerUser } from '@/api/agent'
import { useAuthStore } from '@/stores/auth'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusTag from '@/components/ui/StatusTag.vue'
import { formatDateTime } from '@/utils/dateTime'

const auth = useAuthStore()
const isAdmin = computed(() => auth.me?.role === 'agent_admin')
const myId = computed(() => auth.me?.user_id)

const rows = ref<CustomerUser[]>([])
const total = ref(0)
const loading = ref(false)
const keyword = ref('')
const page = ref(1)
const pageSize = ref(20)
const current = ref<CustomerUser | null>(null)

const cols = [
  { title: '成员', key: 'email' },
  { title: '角色', key: 'role', width: 100, align: 'center' as const },
  { title: '状态', key: 'status', width: 90, align: 'center' as const },
  { title: '最后登录', key: 'last_login_at', width: 180 },
  { title: '操作', key: 'op', width: 170 },
]

const roleOptions = [
  { value: 'agent_user', label: '成员' },
  { value: 'agent_admin', label: '管理员' },
]

const pagination = computed(() => ({
  current: page.value,
  pageSize: pageSize.value,
  total: total.value,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 人`,
}))

async function load() {
  loading.value = true
  try {
    const { data } = await agentApi.listTeam({ keyword: keyword.value, page: page.value, page_size: pageSize.value })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}
function reload() {
  page.value = 1
  load()
}
function onTableChange(p: { current?: number; pageSize?: number }) {
  page.value = p.current || 1
  pageSize.value = p.pageSize || 20
  load()
}

// ── 新增 ──
const createOpen = ref(false)
const creating = ref(false)
const form = reactive({ email: '', password: '', display_name: '', role: 'agent_user' as 'agent_admin' | 'agent_user' })
function openCreate() {
  form.email = ''
  form.password = ''
  form.display_name = ''
  form.role = 'agent_user'
  createOpen.value = true
}
async function doCreate() {
  if (!form.email || form.password.length < 6) {
    message.warning('请填写邮箱,密码至少 6 位')
    return
  }
  creating.value = true
  try {
    await agentApi.createTeamMember({ ...form })
    message.success('已新增成员')
    createOpen.value = false
    reload()
  } finally {
    creating.value = false
  }
}

// ── 重置密码 ──
const resetOpen = ref(false)
const resetting = ref(false)
const resetPwd = ref('')
function openReset(r: CustomerUser) {
  current.value = r
  resetPwd.value = ''
  resetOpen.value = true
}
async function doReset() {
  if (!current.value) return
  if (resetPwd.value.length < 6) {
    message.warning('密码至少 6 位')
    return
  }
  resetting.value = true
  try {
    await agentApi.resetTeamPassword(current.value.id, resetPwd.value)
    message.success('已重置密码')
    resetOpen.value = false
  } finally {
    resetting.value = false
  }
}

// ── 启停 ──
async function toggle(r: CustomerUser) {
  try {
    await agentApi.setTeamStatus(r.id, r.status === 1 ? 0 : 1)
    message.success(r.status === 1 ? '已停用' : '已启用')
    load()
  } catch {
    /* 拦截器已提示 */
  }
}

onMounted(load)
</script>

<style scoped>
.page {
  padding: 16px;
}
.head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  margin-bottom: 16px;
}
.head h2 {
  font-size: 20px;
  margin: 0 0 4px;
}
.sub {
  color: var(--g-tone-muted);
  font-size: 13px;
  margin: 0;
  max-width: 620px;
}
.mb {
  margin-bottom: 16px;
}
.cell-name {
  display: flex;
  flex-direction: column;
  line-height: 1.3;
}
.cell-name__title {
  font-weight: 600;
}
.cell-name__id {
  font-size: 12px;
  color: var(--g-tone-muted);
}
.me-tag {
  margin-left: 6px;
}
.text-muted {
  color: var(--g-tone-muted);
  font-size: 12px;
}
.hint {
  color: var(--g-tone-muted);
  font-size: 12px;
  line-height: 1.6;
}
@media (max-width: 520px) { .head :deep(.ant-space) { width: 100%; } }
</style>
