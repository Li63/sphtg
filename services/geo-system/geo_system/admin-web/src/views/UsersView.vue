<template>
  <div class="page-wrap">
    <PageHeader eyebrow="ACCESS GOVERNANCE" title="用户管理" subtitle="跨租户:可指定 tenant_id 过滤。tenant_id=0 是平台超管">
      <template #actions>
        <a-button type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建用户
        </a-button>
      </template>
    </PageHeader>
    <SectionCard flush>
      <!-- 筛选工具条:左对齐置于卡片内顶部(此前放在 header #actions 会被 space-between 挤到最右、左侧大片空白) -->
      <FilterToolbar>
        <a-space wrap>
          <a-select
            v-model:value="tenantFilter"
            allow-clear
            show-search
            placeholder="所属企业"
            style="width: 220px"
            :options="tenantFilterOptions"
            :filter-option="filterTenantOption"
            :loading="orgsLoading"
          />
          <a-select v-model:value="roleFilter" allow-clear placeholder="角色" style="width: 160px">
            <a-select-option value="super_admin">super_admin</a-select-option>
            <a-select-option value="org_admin">org_admin</a-select-option>
            <a-select-option value="org_user">org_user</a-select-option>
          </a-select>
          <a-input v-model:value="keyword" placeholder="账号/邮箱/姓名" allow-clear style="width: 200px" @press-enter="reload" />
          <a-button type="primary" @click="reload">查询</a-button>
        </a-space>
      </FilterToolbar>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
        row-key="id"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'role'">
            <a-tag :color="roleColor(record.role)">{{ record.role }}</a-tag>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.status === 1 ? 'green' : 'default'">
              {{ record.status === 1 ? '启用' : '停用' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" @click="openResetPwd(record)">重置密码</a-button>
              <a-button v-if="record.status === 1" type="link" @click="onToggle(record, 0)">停用</a-button>
              <a-button v-else type="link" @click="onToggle(record, 1)">启用</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <!-- 新建用户 -->
    <a-modal v-model:open="editorOpen" title="新建用户" width="560px" @ok="onSave" :confirm-loading="saving">
      <a-form layout="vertical">
        <a-form-item label="所属企业" required tooltip="super_admin 必须选「平台超管」;org_admin/org_user 必须选具体企业">
          <a-select
            v-model:value="form.tenant_id"
            show-search
            placeholder="选择企业"
            :options="tenantSelectOptions"
            :filter-option="filterTenantOption"
            :loading="orgsLoading"
            :disabled="form.role === 'super_admin'"
            @change="onTenantChange"
          />
          <div class="hint">
            <a-button type="link" size="small" style="padding: 0" :loading="orgsLoading" @click="loadOrgs">刷新企业列表</a-button>
            <span v-if="orgsError" class="text-xs" style="color: var(--g-danger, #f5222d); margin-left: 8px">{{ orgsError }}</span>
          </div>
        </a-form-item>
        <a-form-item label="角色" required>
          <a-select v-model:value="form.role" @change="onRoleChange">
            <a-select-option v-if="!srv.isNode" value="super_admin">super_admin(平台超管)</a-select-option>
            <a-select-option value="org_admin">org_admin(企业管理员)</a-select-option>
            <a-select-option value="org_user">org_user(企业成员)</a-select-option>
          </a-select>
          <div v-if="srv.isNode" class="hint text-xs" style="color: var(--g-text-3, #999)">
            节点超管由安装向导创建,此处仅可新建企业管理员 / 成员
          </div>
        </a-form-item>
        <a-form-item label="账号" required>
          <a-input v-model:value="form.username" />
        </a-form-item>
        <a-form-item label="邮箱" required>
          <a-input v-model:value="form.email" placeholder="user@example.com" />
        </a-form-item>
        <a-form-item label="密码" required tooltip="至少 8 位">
          <a-input-password v-model:value="form.password" />
        </a-form-item>
        <a-form-item label="显示名">
          <a-input v-model:value="form.display_name" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 重置密码 -->
    <a-modal v-model:open="resetOpen" title="重置密码" @ok="onResetPwd" :confirm-loading="resetting">
      <a-form layout="vertical">
        <a-form-item label="目标用户">
          <a-input :value="resetTarget?.username" disabled />
        </a-form-item>
        <a-form-item label="新密码" required>
          <a-input-password v-model:value="newPassword" placeholder="至少 8 位" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { usersApi, type User } from '@/api/users'
import { orgsApi, type Organization } from '@/api/orgs'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import { useServerStore } from '@/stores/server'
import { formatDateTime } from '@/utils/dateTime'

const srv = useServerStore()
const route = useRoute()
const router = useRouter()

const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: 'tenant_id', dataIndex: 'tenant_id', key: 'tenant_id', width: 90 },
  { title: '账号', dataIndex: 'username', key: 'username' },
  { title: '邮箱', dataIndex: 'email', key: 'email' },
  { title: '角色', key: 'role', width: 110 },
  { title: '状态', key: 'status', width: 90 },
  { title: '上次登录', dataIndex: 'last_login_at', key: 'last_login_at', width: 180, customRender: ({ text }: { text?: string | null }) => formatDateTime(text, '从未登录') },
  { title: '操作', key: 'actions', width: 240 },
]

const rows = ref<User[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const tenantFilter = ref<number | undefined>()
const roleFilter = ref<string | undefined>()
const loading = ref(false)

// 企业候选列表(用于"所属企业"下拉)。一次拉满,后续靠 show-search 客户端过滤。
const orgs = ref<Organization[]>([])
const orgsLoading = ref(false)
const orgsError = ref('')

async function loadOrgs() {
  orgsLoading.value = true
  orgsError.value = ''
  try {
    const { data } = await orgsApi.list({ page: 1, page_size: 500 })
    orgs.value = data.items || []
    if (data.total > orgs.value.length) {
      orgsError.value = `仅展示前 ${orgs.value.length}/${data.total} 家,如缺企业请改用关键字查询`
    }
  } catch (e) {
    orgsError.value = '企业列表加载失败,可重试'
    throw e
  } finally {
    orgsLoading.value = false
  }
}

interface TenantOption { value: number; label: string; searchText: string }

// 新建用户的"所属企业"选项: 0(平台超管) + 各企业。
const tenantSelectOptions = computed<TenantOption[]>(() => {
  const list: TenantOption[] = [
    { value: 0, label: '0 · 平台超管(super_admin)', searchText: '0 平台超管 super_admin' },
  ]
  for (const o of orgs.value) {
    const name = o.display_name || o.name || `企业 #${o.id}`
    list.push({
      value: o.id,
      label: `${o.id} · ${name}`,
      searchText: `${o.id} ${o.name || ''} ${o.display_name || ''}`,
    })
  }
  return list
})

// 顶部过滤的"所属企业",含"全部"(undefined,由 allow-clear 给出)
const tenantFilterOptions = computed<TenantOption[]>(() => tenantSelectOptions.value)

function filterTenantOption(input: string, option: { searchText?: string; label?: string }) {
  const kw = (input || '').trim().toLowerCase()
  if (!kw) return true
  const hay = (option.searchText || option.label || '').toString().toLowerCase()
  return hay.includes(kw)
}

const editorOpen = ref(false)
const saving = ref(false)
const form = reactive({
  tenant_id: 1,
  role: 'org_admin',
  username: '',
  email: '',
  password: '',
  display_name: '',
})

const resetOpen = ref(false)
const resetting = ref(false)
const newPassword = ref('')
const resetTarget = ref<User | null>(null)

function roleColor(r: string): string {
  switch (r) {
    case 'super_admin': return 'red'
    case 'org_admin': return 'blue'
    case 'org_user': return 'default'
  }
  return 'default'
}

async function reload() {
  loading.value = true
  try {
    const { data } = await usersApi.list({
      tenant_id: tenantFilter.value,
      role: roleFilter.value,
      keyword: keyword.value || undefined,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

function onCreate() {
  // 默认选第一家企业(若已加载);否则提示后续手动选择
  const firstOrgId = orgs.value[0]?.id
  form.tenant_id = firstOrgId ?? 0
  form.role = firstOrgId ? 'org_admin' : 'super_admin'
  form.username = ''
  form.email = ''
  form.password = ''
  form.display_name = ''
  editorOpen.value = true
  if (!orgs.value.length && !orgsLoading.value) {
    loadOrgs()
  }
}

function onRoleChange(role: string) {
  if (role === 'super_admin') {
    form.tenant_id = 0
  } else if (form.tenant_id === 0) {
    // 切回企业角色: 默认带上第一家企业
    form.tenant_id = orgs.value[0]?.id ?? 0
  }
}

function onTenantChange(val: number) {
  // 选择 0 时同步切角色为 super_admin,反之亦然
  if (val === 0 && form.role !== 'super_admin') {
    form.role = 'super_admin'
  } else if (val !== 0 && form.role === 'super_admin') {
    form.role = 'org_admin'
  }
}

async function onSave() {
  if (!form.username || !form.email || !form.password) {
    message.warning('账号/邮箱/密码必填')
    return
  }
  if (form.password.length < 8) {
    message.warning('密码至少 8 位')
    return
  }
  // 客户端做一致性校验,避免后端 400
  if (form.role === 'super_admin' && form.tenant_id !== 0) {
    message.warning('super_admin 的 tenant_id 必须为 0')
    return
  }
  if (form.role !== 'super_admin' && form.tenant_id <= 0) {
    message.warning('org_admin / org_user 的 tenant_id 必须 > 0')
    return
  }
  saving.value = true
  try {
    await usersApi.create({
      tenant_id: form.tenant_id,
      username: form.username,
      email: form.email,
      password: form.password,
      role: form.role,
      display_name: form.display_name || undefined,
    })
    editorOpen.value = false
    message.success('已新建')
    reload()
  } finally {
    saving.value = false
  }
}

function openResetPwd(u: User) {
  resetTarget.value = u
  newPassword.value = ''
  resetOpen.value = true
}

async function onResetPwd() {
  if (!resetTarget.value || !newPassword.value) {
    message.warning('新密码必填')
    return
  }
  if (newPassword.value.length < 8) {
    message.warning('密码至少 8 位')
    return
  }
  resetting.value = true
  try {
    await usersApi.resetPassword(resetTarget.value.id, newPassword.value)
    resetOpen.value = false
    message.success('已重置')
  } finally {
    resetting.value = false
  }
}

async function onToggle(u: User, status: 0 | 1) {
  await usersApi.setStatus(u.id, status)
  message.success(status === 1 ? '已启用' : '已停用')
  reload()
}

async function onDelete(u: User) {
  await usersApi.remove(u.id)
  message.success('已删除')
  reload()
}

// 从「企业管理」带 tenant_id 跳转过来时:预选该企业并直接打开建用户弹窗(?new=1),
// 打通"新建企业 → 建管理员"链路,免去再切页重选企业。
async function applyRouteIntent() {
  const qTenant = Number(route.query.tenant_id)
  const wantNew = route.query.new === '1'
  if (!qTenant && !wantNew) return
  // 清掉 query,避免刷新/返回时重复触发
  router.replace({ query: {} }).catch(() => undefined)
  if (wantNew) {
    onCreate()
    if (qTenant > 0) {
      form.tenant_id = qTenant
      form.role = 'org_admin'
    }
  } else if (qTenant > 0) {
    tenantFilter.value = qTenant
    reload()
  }
}

onMounted(async () => {
  reload()
  await loadOrgs()
  applyRouteIntent()
})
</script>

<style scoped>
/* 列表筛选工具条:左对齐,内边距与卡片横向一致,table 仍 flush 撑满卡片。
   顶距用 space-7(28px)给筛选条与上方页头标题留出呼吸空间,避免贴顶显得拥挤。
   底距用 space-4(16px)给筛选条与下方 a-table 留出清晰留白:表头(.ant-table-thead)
   为 sticky/top:0,留白不足时滚动会贴住/压住工具条,故 ≥16px。 */
.list-toolbar {
  padding: var(--g-space-7) var(--g-space-6) var(--g-space-4);
}
</style>
