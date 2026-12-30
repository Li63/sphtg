<template>
  <main class="sg-page" aria-labelledby="sg-title">
    <PageHeader title="站群运营" title-id="sg-title" description="维护站群实例、企业分配与子站配额，并查看最近发布任务与失败项目。" eyebrow="SITE NETWORK OPS">
      <template #actions><a-button :loading="refreshing" @click="refreshPage">
        <template #icon><ReloadOutlined /></template>
        刷新状态
      </a-button></template>
    </PageHeader>

    <div class="sr-live" role="status" aria-live="polite" aria-atomic="true">{{ liveMessage }}</div>

    <a-alert v-if="pageError" type="error" show-icon closable :message="pageError" class="state-alert" @close="pageError = ''">
      <template #action><a-button size="small" @click="refreshPage">重新加载</a-button></template>
    </a-alert>

    <SectionCard class="sg-card" title="站群实例" description="访问凭据仅在新增或轮换时提交，保存后不再回显">
      <template #extra>
        <a-button type="primary" @click="openCreate">
          <template #icon><PlusOutlined /></template>
          新增实例
        </a-button>
      </template>

      <p class="section-copy">连接信息只用于服务端通信。访问凭据仅在新增或轮换时提交，保存后不再回显。</p>
      <a-skeleton v-if="loading && !accounts.length" active :paragraph="{ rows: 4 }" />
      <a-result v-else-if="accountsError && !accounts.length" status="error" title="实例列表加载失败" :sub-title="accountsError" class="compact-result">
        <template #extra><a-button @click="loadAccounts">重新加载</a-button></template>
      </a-result>
      <a-table
        v-else
        :columns="accountColumns"
        :data-source="accounts"
        :loading="loading"
        :pagination="false"
        :scroll="{ x: 900 }"
        row-key="id"
        size="small"
        class="dense-table"
      >
        <template #emptyText><a-empty :image="simpleEmptyImg" description="尚未接入站群实例" /></template>
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <strong>{{ record.name }}</strong>
            <span class="cell-sub">{{ safeHost(record.base_url) }}</span>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-badge :status="record.status === 1 ? 'success' : 'default'" :text="record.status === 1 ? '启用' : '停用'" />
          </template>
          <template v-else-if="column.key === 'health'">
            <span v-if="record.last_health_at" class="health-time">{{ formatDateTime(record.last_health_at, '-') }}</span>
            <span v-else class="muted">尚未探活</span>
            <span v-if="pingErrors[record.id]" class="cell-error">{{ pingErrors[record.id] }}</span>
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space wrap>
              <a-button type="link" size="small" :loading="pingingId === record.id" @click="pingAccount(record)">测试连接</a-button>
              <a-button type="link" size="small" @click="openEdit(record)">编辑</a-button>
              <a-popconfirm
                title="删除后将无法再同步该实例；企业已有镜像记录不会自动删除。确认删除？"
                ok-text="删除实例"
                cancel-text="保留"
                @confirm="deleteAccount(record)"
              >
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <SectionCard class="sg-card" title="企业运营诊断" description="选择企业后检查分配、配额、子站和发布任务">
      <div class="tenant-toolbar">
        <label class="toolbar-label" for="tenant-picker">企业</label>
        <a-select
          id="tenant-picker"
          v-model:value="selectedTenantId"
          show-search
          allow-clear
          :filter-option="false"
          :options="tenantOptions"
          :loading="tenantSearching"
          placeholder="输入企业名称搜索"
          class="tenant-select"
          @search="queueTenantSearch"
          @change="selectTenant"
        />
        <a-button :disabled="!selectedTenantId" :loading="detailLoading" @click="loadTenantWorkspace">刷新企业</a-button>
      </div>

      <a-empty v-if="!selectedTenantId" :image="simpleEmptyImg" description="选择企业后查看分配、配额、子站与任务诊断" class="pick-empty" />
      <template v-else>
        <a-alert
          v-if="detailError"
          type="error"
          show-icon
          :message="detailError"
          description="企业基础数据未能加载，请重试后再执行分配或开站。"
          class="state-alert"
        >
          <template #action><a-button size="small" @click="loadTenantWorkspace">重新加载</a-button></template>
        </a-alert>
        <a-alert
          v-if="diagnosticError"
          type="warning"
          show-icon
          message="部分诊断暂不可用"
          :description="diagnosticError"
          class="state-alert"
        />

        <a-spin :spinning="detailLoading">
          <section class="ops-strip" aria-label="企业站群概览">
            <div class="ops-stat"><span>子站配额</span><strong>{{ quotaTotal }}</strong></div>
            <div class="ops-stat"><span>已用子站</span><strong>{{ subsites.length }}</strong></div>
            <div class="ops-stat"><span>累计任务</span><strong>{{ statValue('total_tasks') }}</strong></div>
            <div class="ops-stat"><span>执行中任务</span><strong>{{ statValue('active_tasks') }}</strong></div>
            <div class="ops-stat"><span>成功项目</span><strong>{{ statValue('succeeded_items') }}</strong></div>
            <div class="ops-stat"><span>失败项目</span><strong>{{ statValue('failed_items') }}</strong></div>
          </section>

          <section class="config-grid" aria-label="企业分配与开站">
            <div class="panel">
              <div class="panel-head">
                <div>
                  <h2>账号分配与配额</h2>
                  <p>重复分配同一实例会更新配额，并重新同步企业状态。</p>
                </div>
                <a-tag>{{ assigns.length }} 个</a-tag>
              </div>
              <a-empty v-if="!assigns.length" :image="simpleEmptyImg" description="尚未分配站群实例" class="compact-empty" />
              <ul v-else class="assign-list">
                <li v-for="assign in assigns" :key="assign.id">
                  <div class="assign-main">
                    <strong>{{ accountName(assign.account_id) }}</strong>
                    <span>配额 {{ assign.subsite_quota }}，已用 {{ usedByAccount(assign.account_id) }}</span>
                    <span v-if="assign.sync_error" class="cell-error">{{ assign.sync_error }}</span>
                  </div>
                  <div class="assign-state">
                    <a-tag :color="syncMeta(assign).color">{{ syncMeta(assign).label }}</a-tag>
                    <a-button v-if="assign.sync_status === 'error'" type="link" size="small" @click="prepareRetryAssign(assign)">重新同步</a-button>
                  </div>
                </li>
              </ul>
              <a-divider />
              <a-form layout="vertical" @submit.prevent="assignTenant">
                <a-form-item label="站群实例" required>
                  <a-select v-model:value="assignForm.account_id" :options="activeAccountOptions" placeholder="选择已启用实例" />
                </a-form-item>
                <a-form-item label="子站配额" required extra="配额为 0 时企业不能继续开通子站。">
                  <a-input-number v-model:value="assignForm.quota" :min="0" :precision="0" class="full-control" />
                </a-form-item>
                <a-button type="primary" html-type="submit" :loading="assigning" :disabled="!activeAccountOptions.length">保存分配</a-button>
              </a-form>
            </div>

            <div class="panel">
              <div class="panel-head">
                <div>
                  <h2>开通地域子站</h2>
                  <p>地域从所选实例实时读取，避免使用失效或错误的内部编号。</p>
                </div>
              </div>
              <a-form layout="vertical" @submit.prevent="provisionTenant">
                <a-form-item label="已分配实例" required>
                  <a-select
                    v-model:value="provisionForm.account_id"
                    :options="assignedAccountOptions"
                    placeholder="选择同步正常的实例"
                    @change="changeProvisionAccount"
                  />
                </a-form-item>
                <a-form-item label="主站域名" required extra="填写已在该实例创建并绑定到此账号的主站域名。">
                  <a-input v-model:value="provisionForm.master_domain" placeholder="example.com" autocomplete="off" />
                </a-form-item>
                <div class="form-grid">
                  <a-form-item label="命名方案" required>
                    <a-select v-model:value="provisionForm.schemes" mode="multiple" :options="schemeOptions" />
                  </a-form-item>
                  <a-form-item label="开通数量" required>
                    <a-input-number v-model:value="provisionForm.count" :min="1" :precision="0" class="full-control" />
                  </a-form-item>
                </div>
                <a-form-item label="地域" required :validate-status="regionError ? 'error' : ''" :help="regionError">
                  <a-select
                    v-model:value="provisionForm.region_ids"
                    mode="multiple"
                    show-search
                    :filter-option="false"
                    :options="regionOptions"
                    :loading="regionLoading"
                    :disabled="!provisionForm.account_id"
                    placeholder="输入省、市或区县名称搜索"
                    @search="queueRegionSearch"
                  />
                </a-form-item>
                <a-button type="primary" html-type="submit" :loading="provisioning" :disabled="!canProvision">开通子站</a-button>
              </a-form>
            </div>
          </section>

          <section class="diagnostic-grid" aria-label="子站和任务诊断">
            <div class="panel panel--wide">
              <div class="panel-head">
                <div><h2>子站状态</h2><p>仅展示企业镜像记录；域名可在新标签页打开核验。</p></div>
                <a-input-search v-model:value="subsiteKeyword" allow-clear placeholder="筛选域名、地域或主站" class="table-search" />
              </div>
              <a-table
                :columns="subsiteColumns"
                :data-source="filteredSubsites"
                :pagination="filteredSubsites.length > 8 ? { pageSize: 8, size: 'small' } : false"
                :scroll="{ x: 720 }"
                row-key="id"
                size="small"
                class="dense-table"
              >
                <template #emptyText><a-empty :image="simpleEmptyImg" description="尚未开通子站" /></template>
                <template #bodyCell="{ column, record }">
                  <template v-if="column.key === 'url'">
                    <a :href="safeUrl(record.subsite_url)" target="_blank" rel="noopener noreferrer">{{ record.subsite_url }}</a>
                  </template>
                  <template v-else-if="column.key === 'account'">{{ accountName(record.account_id) }}</template>
                  <template v-else-if="column.key === 'status'">
                    <a-badge :status="record.status === 1 ? 'success' : 'default'" :text="record.status === 1 ? '启用' : '停用'" />
                  </template>
                </template>
              </a-table>
            </div>

            <div class="panel panel--wide">
              <div class="panel-head">
                <div><h2>最近发布任务</h2><p>查看真实执行进度与失败数量，具体恢复由企业发布工作台执行。</p></div>
                <span class="muted">共 {{ taskTotal }} 个</span>
              </div>
              <a-table
                :columns="taskColumns"
                :data-source="tasks"
                :loading="diagnosticsLoading"
                :pagination="false"
                :scroll="{ x: 760 }"
                row-key="id"
                size="small"
                class="dense-table"
              >
                <template #emptyText><a-empty :image="simpleEmptyImg" description="尚无发布任务" /></template>
                <template #bodyCell="{ column, record }">
                  <template v-if="column.key === 'task'">
                    <strong>{{ record.seq_no ? `任务 ${record.seq_no}` : `任务 #${record.id}` }}</strong>
                    <span class="cell-sub">{{ record.keyword }}</span>
                  </template>
                  <template v-else-if="column.key === 'status'"><a-tag :color="taskStatusMeta(record.status).color">{{ taskStatusMeta(record.status).label }}</a-tag></template>
                  <template v-else-if="column.key === 'progress'">{{ record.success_count }} 成功 / {{ record.failed_count }} 失败 / {{ record.total_count }} 目标</template>
                  <template v-else-if="column.key === 'created'">{{ formatDateTime(record.created_at, '-') }}</template>
                </template>
              </a-table>
              <a-pagination
                v-if="taskTotal > taskPageSize"
                v-model:current="taskPage"
                :total="taskTotal"
                :page-size="taskPageSize"
                size="small"
                show-less-items
                class="pagination"
                @change="loadDiagnostics"
              />
            </div>
          </section>
        </a-spin>
      </template>
    </SectionCard>

    <a-modal
      v-model:open="modalOpen"
      :title="accountForm.id ? '编辑站群实例' : '新增站群实例'"
      :confirm-loading="saving"
      ok-text="保存实例"
      cancel-text="取消"
      @ok="saveAccount"
    >
      <a-form layout="vertical" @submit.prevent="saveAccount">
        <a-form-item label="实例名称" required>
          <a-input v-model:value="accountForm.name" placeholder="例如：华东站群" maxlength="80" />
        </a-form-item>
        <a-form-item label="安全连接地址" required :validate-status="baseUrlError ? 'error' : ''" :help="baseUrlError || '生产环境仅允许 HTTPS，不能包含账号、查询参数或内网地址。'">
          <a-input v-model:value="accountForm.base_url" placeholder="https://station.example.com" autocomplete="url" @blur="validateBaseUrl" />
        </a-form-item>
        <a-form-item :label="accountForm.id ? '访问凭据（留空则不轮换）' : '访问凭据'" :required="!accountForm.id" extra="凭据保存后不会再次显示。">
          <a-input-password v-model:value="accountForm.api_key" autocomplete="new-password" />
        </a-form-item>
        <a-form-item label="实例状态">
          <a-switch v-model:checked="accountEnabled" checked-children="启用" un-checked-children="停用" />
        </a-form-item>
      </a-form>
    </a-modal>
  </main>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { Empty, message } from 'ant-design-vue'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { agentApi, type Customer } from '@/api/agent'
import {
  stationGroupApi,
  type SgAccount,
  type SgSavePayload,
  type StationGroupStats,
  type StationPublishDiagnostic,
  type StationRegion,
  type TenantAssignRow,
  type TenantSubsite,
} from '@/api/stationGroup'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

const simpleEmptyImg = Empty.PRESENTED_IMAGE_SIMPLE
const accounts = ref<SgAccount[]>([])
const assigns = ref<TenantAssignRow[]>([])
const subsites = ref<TenantSubsite[]>([])
const tasks = ref<StationPublishDiagnostic[]>([])
const stats = ref<StationGroupStats | null>(null)
const tenantOptions = ref<{ label: string; value: number }[]>([])
const regionOptions = ref<{ label: string; value: number }[]>([])
const selectedTenantId = ref<number>()
const selectedTenantLabel = ref('')
const taskTotal = ref(0)
const taskPage = ref(1)
const taskPageSize = 8
const subsiteKeyword = ref('')

const loading = ref(false)
const refreshing = ref(false)
const tenantSearching = ref(false)
const detailLoading = ref(false)
const diagnosticsLoading = ref(false)
const regionLoading = ref(false)
const assigning = ref(false)
const provisioning = ref(false)
const saving = ref(false)
const pingingId = ref<number | null>(null)
const modalOpen = ref(false)
const accountsError = ref('')
const pageError = ref('')
const detailError = ref('')
const diagnosticError = ref('')
const regionError = ref('')
const baseUrlError = ref('')
const liveMessage = ref('')
const pingErrors = reactive<Record<number, string>>({})

let tenantTimer: ReturnType<typeof setTimeout> | null = null
let regionTimer: ReturnType<typeof setTimeout> | null = null

const accountForm = reactive<SgSavePayload>({ name: '', base_url: '', api_key: '', status: 1 })
const assignForm = reactive<{ account_id?: number; quota: number }>({ quota: 3 })
const provisionForm = reactive<{ account_id?: number; master_domain: string; schemes: string[]; region_ids: number[]; count: number }>({
  master_domain: '',
  schemes: ['pinyin'],
  region_ids: [],
  count: 3,
})
const accountEnabled = computed({
  get: () => accountForm.status !== 0,
  set: (value: boolean) => { accountForm.status = value ? 1 : 0 },
})

const accountColumns = [
  { title: '实例', key: 'name', width: 260 },
  { title: '状态', key: 'status', width: 100 },
  { title: '最近探活', key: 'health', width: 240 },
  { title: '创建时间', dataIndex: 'created_at', width: 180, customRender: ({ text }: { text: string }) => formatDateTime(text, '-') },
  { title: '操作', key: 'action', width: 240, fixed: 'right' as const },
]
const subsiteColumns = [
  { title: '子站域名', key: 'url', width: 240, ellipsis: true },
  { title: '地域', dataIndex: 'region_name', width: 110 },
  { title: '主站', dataIndex: 'master_domain', width: 180, ellipsis: true },
  { title: '实例', key: 'account', width: 150 },
  { title: '状态', key: 'status', width: 90 },
]
const taskColumns = [
  { title: '任务', key: 'task', width: 210 },
  { title: '状态', key: 'status', width: 110 },
  { title: '执行结果', key: 'progress', width: 230 },
  { title: '创建时间', key: 'created', width: 180 },
]
const schemeOptions = [
  { label: '拼音', value: 'pinyin' },
  { label: '区号', value: 'areacode' },
  { label: '拼音 + shi', value: 'pinyin_suffix' },
  { label: '区号 + 拼音', value: 'areacode_pinyin' },
  { label: '首字母', value: 'abbr' },
]

const activeAccountOptions = computed(() => accounts.value.filter((item) => item.status === 1).map((item) => ({ label: item.name, value: item.id })))
const assignedAccountOptions = computed(() => assigns.value
  .filter((item) => item.status === 1 && item.sync_status === 'active' && accounts.value.some((account) => account.id === item.account_id && account.status === 1))
  .map((item) => ({ label: `${accountName(item.account_id)}（剩余 ${Math.max(0, item.subsite_quota - usedByAccount(item.account_id))}）`, value: item.account_id })))
const quotaTotal = computed(() => assigns.value.filter((item) => item.status === 1).reduce((sum, item) => sum + item.subsite_quota, 0))
const filteredSubsites = computed(() => {
  const keyword = subsiteKeyword.value.trim().toLowerCase()
  if (!keyword) return subsites.value
  return subsites.value.filter((item) => [item.subsite_url, item.region_name, item.master_domain].some((value) => value.toLowerCase().includes(keyword)))
})
const canProvision = computed(() => Boolean(
  selectedTenantId.value && provisionForm.account_id && provisionForm.master_domain.trim() && provisionForm.schemes.length && provisionForm.region_ids.length && !regionError.value,
))

function errorText(error: unknown, fallback: string): string {
  const err = error as { response?: { data?: { error?: string } }; message?: string }
  return err.response?.data?.error || err.message || fallback
}
function safeHost(value: string): string {
  try { return new URL(value).host } catch { return value }
}
function safeUrl(value: string): string {
  const candidate = /^https?:\/\//i.test(value) ? value : `https://${value}`
  try {
    const url = new URL(candidate)
    return ['http:', 'https:'].includes(url.protocol) ? url.href : '#'
  } catch { return '#' }
}
function accountName(id: number): string { return accounts.value.find((item) => item.id === id)?.name || `实例 #${id}` }
function usedByAccount(id: number): number { return subsites.value.filter((item) => item.account_id === id).length }
function statValue(key: keyof StationGroupStats): number | string {
  const value = stats.value?.[key]
  return typeof value === 'number' ? value : '未提供'
}
function syncMeta(assign: TenantAssignRow): { label: string; color: string } {
  if (assign.status !== 1) return { label: '已停用', color: 'default' }
  if (assign.sync_status === 'active') return { label: '同步正常', color: 'green' }
  if (assign.sync_status === 'syncing') return { label: '同步中', color: 'processing' }
  if (assign.sync_status === 'error') return { label: '同步失败', color: 'red' }
  return { label: assign.sync_status || '状态未知', color: 'default' }
}
function taskStatusMeta(status: string): { label: string; color: string } {
  const map: Record<string, { label: string; color: string }> = {
    pending: { label: '待执行', color: 'default' }, running: { label: '执行中', color: 'processing' },
    canceling: { label: '取消中', color: 'orange' }, succeeded: { label: '已成功', color: 'green' },
    partial_failed: { label: '部分失败', color: 'orange' }, failed: { label: '已失败', color: 'red' }, canceled: { label: '已取消', color: 'default' },
  }
  return map[status] || { label: status || '未知', color: 'default' }
}
function regionLabel(region: StationRegion): string {
  const path = [...new Set([region.province, region.city, region.name].filter(Boolean))]
  const level = region.level ? `${region.level}级` : ''
  return `${path.join(' / ') || region.name}${level ? `（${level}）` : ''}`
}
function tenantLabel(org: Customer): string {
  return org.display_name || org.name
}

async function loadAccounts() {
  loading.value = true
  accountsError.value = ''
  try {
    const { data } = await stationGroupApi.list()
    accounts.value = data.items || []
  } catch (error) {
    accountsError.value = errorText(error, '实例列表加载失败')
  } finally { loading.value = false }
}
async function searchTenants(keyword = '') {
  tenantSearching.value = true
  try {
    const { data } = await agentApi.listCustomers({ keyword: keyword || undefined, status: 1, page: 1, page_size: 30 })
    const options = (data.items || []).map((item) => ({ label: tenantLabel(item), value: item.id }))
    if (selectedTenantId.value && selectedTenantLabel.value && !options.some((item) => item.value === selectedTenantId.value)) {
      options.unshift({ label: selectedTenantLabel.value, value: selectedTenantId.value })
    }
    tenantOptions.value = options
  } finally { tenantSearching.value = false }
}
function queueTenantSearch(keyword: string) {
  if (tenantTimer) clearTimeout(tenantTimer)
  tenantTimer = setTimeout(() => searchTenants(keyword), 250)
}
function selectTenant(value?: number) {
  selectedTenantId.value = value
  selectedTenantLabel.value = tenantOptions.value.find((item) => item.value === value)?.label || ''
  assigns.value = []
  subsites.value = []
  tasks.value = []
  stats.value = null
  taskTotal.value = 0
  taskPage.value = 1
  assignForm.account_id = undefined
  provisionForm.account_id = undefined
  provisionForm.master_domain = ''
  provisionForm.region_ids = []
  regionOptions.value = []
  detailError.value = ''
  diagnosticError.value = ''
  if (value) loadTenantWorkspace()
}
async function loadTenantWorkspace() {
  if (!selectedTenantId.value) return
  detailLoading.value = true
  detailError.value = ''
  try {
    const { data } = await stationGroupApi.tenantSubsites(selectedTenantId.value)
    assigns.value = data.assigns || []
    subsites.value = data.subsites || []
    await loadDiagnostics()
  } catch (error) {
    detailError.value = errorText(error, '企业分配与子站加载失败')
  } finally { detailLoading.value = false }
}
async function loadDiagnostics() {
  if (!selectedTenantId.value) return
  diagnosticsLoading.value = true
  diagnosticError.value = ''
  const [taskResult, statsResult] = await Promise.allSettled([
    stationGroupApi.tenantTasks(selectedTenantId.value, { page: taskPage.value, page_size: taskPageSize }),
    stationGroupApi.tenantStats(selectedTenantId.value),
  ])
  const errors: string[] = []
  if (taskResult.status === 'fulfilled') {
    tasks.value = taskResult.value.data.items || []
    taskTotal.value = taskResult.value.data.total || 0
  } else { errors.push(errorText(taskResult.reason, '发布任务诊断加载失败')) }
  if (statsResult.status === 'fulfilled') stats.value = statsResult.value.data.task_stats
  else errors.push(errorText(statsResult.reason, '运行统计加载失败'))
  diagnosticError.value = [...new Set(errors)].join('；')
  diagnosticsLoading.value = false
}
async function searchRegions(keyword = '') {
  if (!provisionForm.account_id) return
  regionLoading.value = true
  regionError.value = ''
  try {
    const { data } = await stationGroupApi.regions(provisionForm.account_id, { keyword: keyword || undefined, page: 1, page_size: 100 })
    regionOptions.value = (data.list || []).map((item) => ({ label: regionLabel(item), value: item.id }))
    if (!regionOptions.value.length) regionError.value = '没有找到匹配地域，请更换关键词。'
  } catch (error) {
    regionOptions.value = []
    regionError.value = errorText(error, '地域列表加载失败，请检查实例连接后重试。')
  } finally { regionLoading.value = false }
}
function queueRegionSearch(keyword: string) {
  if (regionTimer) clearTimeout(regionTimer)
  regionTimer = setTimeout(() => searchRegions(keyword), 250)
}
function changeProvisionAccount() {
  provisionForm.region_ids = []
  regionOptions.value = []
  regionError.value = ''
  if (provisionForm.account_id) searchRegions()
}
async function assignTenant() {
  if (!selectedTenantId.value || !assignForm.account_id) return message.warning('请选择企业和站群实例')
  assigning.value = true
  try {
    await stationGroupApi.assignTenant({ tenant_id: selectedTenantId.value, account_id: assignForm.account_id, quota: assignForm.quota })
    message.success('分配已保存，正在同步企业状态')
    liveMessage.value = '企业站群分配已保存'
    await loadTenantWorkspace()
  } finally { assigning.value = false }
}
function prepareRetryAssign(assign: TenantAssignRow) {
  assignForm.account_id = assign.account_id
  assignForm.quota = assign.subsite_quota
  assignTenant()
}
async function provisionTenant() {
  if (!canProvision.value || !selectedTenantId.value || !provisionForm.account_id) {
    message.warning('请完整填写实例、主站、命名方案、地域和数量')
    return
  }
  provisioning.value = true
  try {
    const { data } = await stationGroupApi.provisionTenant({
      tenant_id: selectedTenantId.value,
      account_id: provisionForm.account_id,
      master_domain: provisionForm.master_domain.trim(),
      schemes: provisionForm.schemes,
      region_ids: provisionForm.region_ids,
      count: provisionForm.count,
    })
    message.success(`已开通 ${data.created} 个子站，剩余配额 ${data.quota_left}`)
    liveMessage.value = `已开通 ${data.created} 个地域子站`
    provisionForm.region_ids = []
    await loadTenantWorkspace()
  } finally { provisioning.value = false }
}
function openCreate() {
  Object.assign(accountForm, { id: undefined, name: '', base_url: '', api_key: '', status: 1 })
  baseUrlError.value = ''
  modalOpen.value = true
}
function openEdit(account: SgAccount) {
  Object.assign(accountForm, { id: account.id, name: account.name, base_url: account.base_url, api_key: '', status: account.status })
  baseUrlError.value = ''
  modalOpen.value = true
}
function validateBaseUrl(): boolean {
  baseUrlError.value = ''
  try {
    const url = new URL(accountForm.base_url.trim())
    if (url.protocol !== 'https:') baseUrlError.value = '连接地址必须使用 HTTPS。'
    else if (url.username || url.password || url.search || url.hash) baseUrlError.value = '连接地址不能包含账号、密码、查询参数或锚点。'
  } catch { baseUrlError.value = '请输入完整的 HTTPS 地址。' }
  return !baseUrlError.value
}
async function saveAccount() {
  if (!accountForm.name.trim() || !validateBaseUrl()) return message.warning('请填写有效的实例名称和安全连接地址')
  if (!accountForm.id && !accountForm.api_key) return message.warning('新增实例必须填写访问凭据')
  saving.value = true
  try {
    await stationGroupApi.save({ ...accountForm, name: accountForm.name.trim(), base_url: accountForm.base_url.trim() })
    message.success('站群实例已保存')
    modalOpen.value = false
    await loadAccounts()
  } finally { saving.value = false }
}
async function pingAccount(account: SgAccount) {
  pingingId.value = account.id
  delete pingErrors[account.id]
  try {
    const { data } = await stationGroupApi.ping(account.id)
    if (!data.ok) {
      pingErrors[account.id] = data.error || '连接失败'
      message.error(`连接失败：${pingErrors[account.id]}`)
      return
    }
    message.success('连接正常')
    liveMessage.value = `${account.name}连接正常`
    await loadAccounts()
  } finally { pingingId.value = null }
}
async function deleteAccount(account: SgAccount) {
  await stationGroupApi.remove(account.id)
  message.success('实例已删除')
  await loadAccounts()
}
async function refreshPage() {
  refreshing.value = true
  pageError.value = ''
  try {
    await loadAccounts()
    if (selectedTenantId.value) await loadTenantWorkspace()
  } catch (error) { pageError.value = errorText(error, '页面刷新失败') }
  finally { refreshing.value = false }
}

onMounted(async () => { await Promise.all([loadAccounts(), searchTenants()]) })
onBeforeUnmount(() => {
  if (tenantTimer) clearTimeout(tenantTimer)
  if (regionTimer) clearTimeout(regionTimer)
})
</script>

<style scoped>
.sg-page { display: flex; flex-direction: column; gap: var(--g-space-4, 16px); padding: 4px; color: var(--g-text-1, #0f172a); }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; }
.page-head h1 { margin: 0; font-size: var(--g-fs-xl, 22px); line-height: 1.3; }
.page-head p, .section-copy, .panel-head p { max-width: 760px; margin: 5px 0 0; color: var(--g-text-3, #64748b); font-size: var(--g-fs-sm, 13px); line-height: 1.55; }
.sr-live { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
.state-alert { border-radius: var(--g-radius-md, 10px); }
.section-title { font-size: var(--g-fs-md, 15px); font-weight: 600; }
.section-copy { margin: 0 0 14px; }
.compact-result { padding: 24px 8px; }
.compact-empty, .pick-empty { padding: 28px 12px; }
.tenant-toolbar { display: flex; align-items: center; gap: 10px; margin-bottom: 16px; }
.toolbar-label { font-weight: 600; }
.tenant-select { width: min(520px, 100%); }
.ops-strip { display: grid; grid-template-columns: repeat(6, minmax(110px, 1fr)); margin-bottom: 16px; border: 1px solid var(--g-border, #e2e8f0); border-radius: var(--g-radius-md, 10px); overflow: hidden; }
.ops-stat { min-width: 0; display: flex; flex-direction: column; gap: 3px; padding: 11px 13px; border-right: 1px solid var(--g-border-light, #f1f5f9); }
.ops-stat:last-child { border-right: 0; }
.ops-stat span { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.ops-stat strong { font-size: var(--g-fs-lg, 17px); font-variant-numeric: tabular-nums; }
.config-grid, .diagnostic-grid { display: grid; grid-template-columns: minmax(280px, .8fr) minmax(360px, 1.2fr); gap: 16px; }
.diagnostic-grid { margin-top: 16px; grid-template-columns: 1fr 1fr; }
.panel { min-width: 0; padding: 16px; background: var(--g-bg-subtle, #f8fafc); border: 1px solid var(--g-border, #e2e8f0); border-radius: var(--g-radius-md, 10px); }
.panel--wide { background: var(--g-bg-card, #fff); }
.panel-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; margin-bottom: 14px; }
.panel-head h2 { margin: 0; font-size: var(--g-fs-md, 15px); }
.assign-list { display: flex; flex-direction: column; gap: 8px; margin: 0; padding: 0; list-style: none; }
.assign-list li { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; padding: 10px 0; border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
.assign-list li:last-child { border-bottom: 0; }
.assign-main { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.assign-main span, .cell-sub, .muted { color: var(--g-text-3, #64748b); font-size: var(--g-fs-xs, 12px); }
.assign-state { display: flex; align-items: flex-end; flex-direction: column; }
.form-grid { display: grid; grid-template-columns: minmax(0, 1fr) 150px; gap: 12px; }
.full-control { width: 100%; }
.table-search { width: min(280px, 100%); }
.cell-sub, .cell-error { display: block; margin-top: 3px; }
.cell-error { max-width: 360px; color: var(--g-danger, #dc2626); font-size: var(--g-fs-xs, 12px); line-height: 1.45; overflow-wrap: anywhere; }
.health-time { font-variant-numeric: tabular-nums; }
.pagination { display: flex; justify-content: flex-end; margin-top: 12px; }
.dense-table :deep(.ant-table-cell) { vertical-align: top; }

@media (max-width: 1180px) {
  .ops-strip { grid-template-columns: repeat(3, 1fr); }
  .ops-stat:nth-child(3) { border-right: 0; }
  .ops-stat:nth-child(-n+3) { border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
  .diagnostic-grid { grid-template-columns: 1fr; }
}
@media (max-width: 900px) { .config-grid { grid-template-columns: 1fr; } }
@media (max-width: 760px) {
  .sg-page { padding: 0; }
  .page-head, .tenant-toolbar, .panel-head { align-items: stretch; flex-direction: column; }
  .page-head > .ant-btn, .tenant-toolbar > .ant-btn { min-height: 44px; align-self: flex-start; }
  .tenant-select, .table-search { width: 100%; }
  .ops-strip { grid-template-columns: 1fr 1fr; }
  .ops-stat, .ops-stat:nth-child(3) { min-height: 58px; border-right: 1px solid var(--g-border-light, #f1f5f9); border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
  .ops-stat:nth-child(even) { border-right: 0; }
  .ops-stat:nth-last-child(-n+2) { border-bottom: 0; }
  .form-grid { grid-template-columns: 1fr; gap: 0; }
  .panel { padding: 13px; }
}
@media (max-width: 420px) {
  .ops-strip { grid-template-columns: 1fr; }
  .ops-stat, .ops-stat:nth-child(3), .ops-stat:nth-child(even), .ops-stat:nth-last-child(-n+2) { border-right: 0; border-bottom: 1px solid var(--g-border-light, #f1f5f9); }
  .ops-stat:last-child { border-bottom: 0; }
}
@media (prefers-reduced-motion: reduce) { :deep(*) { scroll-behavior: auto !important; } }
</style>
