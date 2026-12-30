<template>
  <div class="desktop-acceptance-page">
    <PageHeader
      eyebrow="DESKTOP PUBLISHING"
      title="桌面平台验收"
      subtitle="登记真实后台 dry-run 的脱敏证据。0.2.94 起，用户手动开始的批次可逐条自动最终提交；旧客户端仍按平台级批准模式执行。"
    >
      <template #actions>
        <a-button :loading="loading" @click="reload">刷新状态</a-button>
      </template>
    </PageHeader>

    <a-alert
      type="info"
      show-icon
      class="mb-3"
      message="每个平台单独验收"
      description="只有服务端核验通过的验收报告、客户端版本和任务门禁才会生效；本页面不会创建任务或触发发布。0.2.94 的批次仍须在桌面客户端手动点击“开始发布”。"
    />
    <a-alert
      v-if="autoUnavailable"
      type="warning"
      show-icon
      class="mb-3"
      message="自动发布批准状态暂时无法读取"
      description="验收状态仍可查看。批准状态无法核验时，批次自动最终提交也会安全停止。"
    />

    <SectionCard title="平台状态" flush>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="platform_code"
        :pagination="false"
        :scroll="{ x: 1100 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'platform'">
            <strong>{{ platformLabel(record.platform_code) }}</strong>
            <div class="muted">{{ record.platform_code }}</div>
          </template>
          <template v-else-if="column.key === 'acceptance'">
            <a-tag :color="record.desktop_acceptance_status === 'accepted' ? 'green' : 'default'">
              {{ record.desktop_acceptance_status === 'accepted' ? '已验收' : '待验收' }}
            </a-tag>
            <span v-if="!record.desktop_capability" class="muted">客户端未支持</span>
          </template>
          <template v-else-if="column.key === 'revision'">
            <code>{{ record.minimum_executor_revision || '—' }}</code>
          </template>
          <template v-else-if="column.key === 'evidence'">
            <a v-if="safeEvidenceURL(record.evidence_url)" :href="safeEvidenceURL(record.evidence_url)" target="_blank" rel="noopener noreferrer">查看脱敏报告</a>
            <span v-else>—</span>
            <div v-if="record.evidence_sha256" class="hash" :title="record.evidence_sha256">
              SHA-256 {{ record.evidence_sha256 }}
            </div>
          </template>
          <template v-else-if="column.key === 'auto'">
            <template v-if="autoUnavailable">—</template>
            <template v-else-if="autoByCode[record.platform_code]">
              <a-tag :color="autoByCode[record.platform_code]?.status === 'approved' ? 'orange' : 'default'">
                {{ autoByCode[record.platform_code]?.status === 'approved' ? '已批准自动提交' : '未批准自动提交' }}
              </a-tag>
            </template>
            <span v-else class="muted">状态未返回</span>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button type="link" size="small" @click="openHistory(record.platform_code)">历史</a-button>
              <a-button
                v-if="record.desktop_capability"
                type="link"
                size="small"
                @click="openEditor(record)"
              >登记验收</a-button>
              <a-button
                v-if="record.desktop_acceptance_status === 'accepted'"
                type="link"
                size="small"
                danger
                @click="openRevocation(record)"
              >撤回</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <DesktopReceiptSupplement />

    <OrphanAccountGuards />

    <SectionCard title="平台级自动批准（旧客户端）" flush class="auto-section">
      <div class="auto-intro">
        这里的批准只影响桌面渠道的旧客户端；0.2.94 使用手动开始批次的独立授权。管理员显式撤销仍会阻止新版批次提交。原平台级批准继续要求首篇收稿对账与 24 小时观察。
      </div>
      <a-table
        :columns="autoColumns"
        :data-source="autoRows"
        :loading="loading"
        row-key="platform_code"
        :pagination="false"
        :scroll="{ x: 1240 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'platform'">
            <strong>{{ platformLabel(record.platform_code) }}</strong>
            <div class="muted">{{ record.platform_code }}</div>
          </template>
          <template v-else-if="column.key === 'autoStatus'">
            <a-tag :color="record.status === 'approved' ? 'orange' : 'default'">
              {{ !autoByCode[record.platform_code] ? '状态未返回' : record.status === 'approved' ? '已批准自动提交' : '默认未批准' }}
            </a-tag>
            <div v-if="autoObservationByCode[record.platform_code]" class="muted">
              本次登记观察起点：{{ formatTime(autoObservationByCode[record.platform_code]) }}
            </div>
          </template>
          <template v-else-if="column.key === 'canary'">
            <span v-if="record.canary_record_id">记录 #{{ record.canary_record_id }}</span>
            <span v-else class="muted">批准后显示确切灰度记录</span>
          </template>
          <template v-else-if="column.key === 'autoRevision'">
            <code>{{ record.minimum_executor_revision || '—' }}</code>
          </template>
          <template v-else-if="column.key === 'autoEvidence'">
            <a v-if="safeEvidenceURL(record.evidence_url)" :href="safeEvidenceURL(record.evidence_url)" target="_blank" rel="noopener noreferrer">查看批准报告</a>
            <span v-else>—</span>
            <div v-if="record.evidence_sha256" class="hash" :title="record.evidence_sha256">
              SHA-256 {{ record.evidence_sha256 }}
            </div>
          </template>
          <template v-else-if="column.key === 'autoActions'">
            <a-space wrap>
              <a-button type="link" size="small" :disabled="autoUnavailable || !autoByCode[record.platform_code]" @click="openAutoHistory(record.platform_code)">批准历史</a-button>
              <a-button
                v-if="record.status !== 'approved'"
                type="link"
                size="small"
                :disabled="autoUnavailable || !autoByCode[record.platform_code] || acceptanceByCode[record.platform_code]?.desktop_acceptance_status !== 'accepted'"
                @click="confirmCanaryObservation(record.platform_code)"
              >确认灰度观察</a-button>
              <a-button
                v-if="record.status !== 'approved'"
                type="link"
                size="small"
                :disabled="autoUnavailable || !autoByCode[record.platform_code] || acceptanceByCode[record.platform_code]?.desktop_acceptance_status !== 'accepted'"
                @click="openAutoEditor(record, 'approved')"
              >申请批准</a-button>
              <a-button
                v-else
                type="link"
                size="small"
                danger
                :disabled="autoUnavailable || !autoByCode[record.platform_code]"
                @click="openAutoEditor(record, 'revoked')"
              >撤销批准</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="historyOpen" :title="platformLabel(selectedCode) + ' · 验收历史'" width="900px" :footer="null">
      <a-spin :spinning="historyLoading">
        <a-table :columns="historyColumns" :data-source="history" row-key="id" size="small" :pagination="{ pageSize: 10 }" :scroll="{ x: 900 }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'status'">
              <a-tag :color="record.status === 'accepted' ? 'green' : 'default'">{{ record.status === 'accepted' ? '验收通过' : '撤回验收' }}</a-tag>
            </template>
            <template v-else-if="column.key === 'evidence'">
              <a v-if="safeEvidenceURL(record.evidence_url)" :href="safeEvidenceURL(record.evidence_url)" target="_blank" rel="noopener noreferrer">报告</a>
              <span v-else>—</span>
              <div v-if="record.evidence_sha256" class="hash" :title="record.evidence_sha256">{{ record.evidence_sha256 }}</div>
            </template>
            <template v-else-if="column.key === 'created_at'">{{ formatTime(record.created_at) }}</template>
          </template>
        </a-table>
      </a-spin>
    </a-modal>

    <a-modal v-model:open="autoHistoryOpen" :title="platformLabel(autoSelectedCode) + ' · 自动批准历史'" width="1040px" :footer="null">
      <a-spin :spinning="autoHistoryLoading">
        <a-table :columns="autoHistoryColumns" :data-source="autoHistory" row-key="id" size="small" :pagination="{ pageSize: 10 }" :scroll="{ x: 1100 }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'status'">
              <a-tag :color="record.status === 'approved' ? 'orange' : 'default'">{{ record.status === 'approved' ? '批准' : '撤销' }}</a-tag>
            </template>
            <template v-else-if="column.key === 'canary'">{{ record.canary_record_id ? '记录 #' + record.canary_record_id : '—' }}</template>
            <template v-else-if="column.key === 'evidence'">
              <a v-if="safeEvidenceURL(record.evidence_url)" :href="safeEvidenceURL(record.evidence_url)" target="_blank" rel="noopener noreferrer">报告</a>
              <span v-else>—</span>
              <div v-if="record.evidence_sha256" class="hash" :title="record.evidence_sha256">{{ record.evidence_sha256 }}</div>
            </template>
            <template v-else-if="column.key === 'created_at'">{{ formatTime(record.created_at) }}</template>
          </template>
        </a-table>
      </a-spin>
    </a-modal>

    <a-modal
      v-model:open="autoEditorOpen"
      :title="(autoForm.status === 'approved' ? '申请自动批准 · ' : '撤销自动批准 · ') + platformLabel(autoSelectedCode)"
      :footer="null"
      width="680px"
      :mask-closable="!autoSaving"
      :closable="!autoSaving"
    >
      <a-alert
        :type="autoForm.status === 'approved' ? 'warning' : 'error'"
        show-icon
        class="mb-3"
        :message="autoForm.status === 'approved' ? '批准后，旧客户端可按服务端签发模式自动最终提交' : '撤销后，旧客户端和新版手动批次均不能自动最终提交'"
        description="服务端会重新核对确切灰度记录、收稿凭证、24 小时观察、失败与重复记录、平台熔断及版本。线上发布门禁独立。"
      />
      <a-form layout="vertical">
        <template v-if="autoForm.status === 'approved'">
          <a-form-item label="自动提交最低客户端版本" required :validate-status="autoErrors.revision ? 'error' : ''" :help="autoErrors.revision">
            <a-input v-model:value="autoForm.minimum_executor_revision" placeholder="例如 0.2.44" maxlength="40" />
          </a-form-item>
          <a-form-item label="HTTPS 脱敏观察报告 URL" required :validate-status="autoErrors.url ? 'error' : ''" :help="autoErrors.url">
            <a-input v-model:value="autoForm.evidence_url" placeholder="https://…/auto-observation-report.md" maxlength="500" />
          </a-form-item>
          <a-form-item label="报告文件 SHA-256（小写）" required :validate-status="autoErrors.hash ? 'error' : ''" :help="autoErrors.hash">
            <a-input v-model:value="autoForm.evidence_sha256" placeholder="64 位小写十六进制摘要" maxlength="64" />
          </a-form-item>
          <a-form-item label="批准说明（可选）">
            <a-textarea v-model:value="autoForm.reason" :rows="2" maxlength="500" show-count />
          </a-form-item>
        </template>
        <a-form-item v-else label="撤销原因" required :validate-status="autoErrors.reason ? 'error' : ''" :help="autoErrors.reason">
          <a-textarea v-model:value="autoForm.reason" :rows="3" maxlength="500" show-count placeholder="说明撤销原因与后续处理" />
        </a-form-item>
      </a-form>
      <div class="modal-actions">
        <a-button :disabled="autoSaving" @click="autoEditorOpen = false">取消</a-button>
        <a-button :danger="autoForm.status === 'revoked'" type="primary" :loading="autoSaving" @click="confirmAutoSave">
          {{ autoForm.status === 'approved' ? '核对并申请批准' : '核对并撤销' }}
        </a-button>
      </div>
    </a-modal>

    <a-modal
      v-model:open="editorOpen"
      :title="(form.status === 'accepted' ? '登记验收 · ' : '撤回验收 · ') + platformLabel(selectedCode)"
      :footer="null"
      width="640px"
      :mask-closable="!saving"
      :closable="!saving"
    >
      <a-alert
        :type="form.status === 'accepted' ? 'warning' : 'error'"
        show-icon
        class="mb-3"
        :message="form.status === 'accepted' ? '通过验收会允许新建桌面任务进入后续灰度门禁' : '撤回验收会阻止该平台后续桌面任务领取'"
        description="仅登记平台验收，不改变线上发布策略，也不批准自动最终提交。"
      />
      <a-form layout="vertical">
        <template v-if="form.status === 'accepted'">
          <a-form-item label="最低客户端版本" required :validate-status="errors.revision ? 'error' : ''" :help="errors.revision">
            <a-input v-model:value="form.minimum_executor_revision" placeholder="例如 0.2.28" maxlength="40" />
          </a-form-item>
          <a-form-item label="HTTPS 脱敏报告 URL" required :validate-status="errors.url ? 'error' : ''" :help="errors.url">
            <a-input v-model:value="form.evidence_url" placeholder="https://…/acceptance-report.md" maxlength="500" />
          </a-form-item>
          <a-form-item label="报告文件 SHA-256（小写）" required :validate-status="errors.hash ? 'error' : ''" :help="errors.hash">
            <a-input v-model:value="form.evidence_sha256" placeholder="64 位小写十六进制摘要" maxlength="64" />
          </a-form-item>
          <a-form-item label="验收备注（可选）">
            <a-textarea v-model:value="form.reason" :rows="2" maxlength="500" show-count />
          </a-form-item>
        </template>
        <a-form-item v-else label="撤回原因" required :validate-status="errors.reason ? 'error' : ''" :help="errors.reason">
          <a-textarea v-model:value="form.reason" :rows="3" maxlength="500" show-count placeholder="说明阻断原因与后续处理" />
        </a-form-item>
      </a-form>
      <div class="modal-actions">
        <a-button :disabled="saving" @click="editorOpen = false">取消</a-button>
        <a-button :danger="form.status === 'pending'" type="primary" :loading="saving" @click="confirmSave">
          {{ form.status === 'accepted' ? '核对并登记' : '核对并撤回' }}
        </a-button>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { Modal, message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import OrphanAccountGuards from '@/components/OrphanAccountGuards.vue'
import DesktopReceiptSupplement from '@/components/DesktopReceiptSupplement.vue'
import { desktopAcceptanceApi, type DesktopAcceptance, type DesktopAcceptanceEvent, type DesktopAutoApproval, type DesktopAutoApprovalEvent, type AcceptanceStatus, type SetDesktopAutoApproval } from '@/api/desktopAcceptance'

const labels: Record<string, string> = {
  csdn: 'CSDN', baijiahao: '百家号', sohu: '搜狐号', toutiao: '今日头条', jianshu: '简书', zhihu: '知乎', eastmoney: '东方财富',
}
function platformLabel(code: string) { return labels[code] || code }
function formatTime(value?: string) { return value ? new Date(value).toLocaleString('zh-CN') : '—' }
function safeEvidenceURL(raw?: string): string | undefined {
  if (!raw) return undefined
  try {
    const url = new URL(raw)
    return url.protocol === 'https:' && !!url.hostname && !url.username && !url.password && !url.hash ? url.href : undefined
  } catch { return undefined }
}

const rows = ref<DesktopAcceptance[]>([])
const autoByCode = reactive<Record<string, DesktopAutoApproval>>({})
const autoObservationByCode = reactive<Record<string, string>>({})
const autoCodes = ['csdn', 'baijiahao', 'sohu', 'toutiao', 'jianshu', 'zhihu', 'eastmoney']
const autoRows = computed(() => autoCodes.map((code) => autoByCode[code] || { platform_code: code, status: 'revoked' as const }))
const acceptanceByCode = computed(() => Object.fromEntries(rows.value.map((row) => [row.platform_code, row])) as Record<string, DesktopAcceptance>)
const autoUnavailable = ref(false)
const loading = ref(false)
const columns = [
  { title: '平台', key: 'platform', width: 140 },
  { title: '桌面验收', key: 'acceptance', width: 150 },
  { title: '最低客户端版本', key: 'revision', width: 150 },
  { title: '证据', key: 'evidence', width: 290 },
  { title: '平台级自动批准', key: 'auto', width: 170 },
  { title: '操作', key: 'actions', width: 220, fixed: 'right' as const },
]
const historyColumns = [
  { title: '事件', dataIndex: 'id', key: 'id', width: 75 },
  { title: '状态', key: 'status', width: 110 },
  { title: '最低版本', dataIndex: 'minimum_executor_revision', key: 'minimum_executor_revision', width: 110 },
  { title: '证据', key: 'evidence', width: 260 },
  { title: '原因', dataIndex: 'reason', key: 'reason', width: 150 },
  { title: '操作人 ID', dataIndex: 'actor_user_id', key: 'actor_user_id', width: 100 },
  { title: '时间', key: 'created_at', width: 180 },
]
const autoColumns = [
  { title: '平台', key: 'platform', width: 120 },
  { title: '批准状态', key: 'autoStatus', width: 230 },
  { title: '灰度记录', key: 'canary', width: 180 },
  { title: '最低客户端版本', key: 'autoRevision', width: 130 },
  { title: '批准证据', key: 'autoEvidence', width: 250 },
  { title: '操作', key: 'autoActions', width: 370, fixed: 'right' as const },
]
const autoHistoryColumns = [
  { title: '事件', dataIndex: 'id', key: 'id', width: 70 },
  { title: '状态', key: 'status', width: 90 },
  { title: '灰度记录', key: 'canary', width: 120 },
  { title: '最低版本', dataIndex: 'minimum_executor_revision', key: 'minimum_executor_revision', width: 120 },
  { title: '证据', key: 'evidence', width: 260 },
  { title: '原因', dataIndex: 'reason', key: 'reason', width: 180 },
  { title: '操作人 ID', dataIndex: 'actor_user_id', key: 'actor_user_id', width: 100 },
  { title: '时间', key: 'created_at', width: 180 },
]

async function reload() {
  loading.value = true
  try {
    const { data } = await desktopAcceptanceApi.list()
    rows.value = data.items || []
    try {
      const auto = await desktopAcceptanceApi.listAutoApproval()
      for (const key of Object.keys(autoByCode)) delete autoByCode[key]
      for (const item of auto.data.items || []) autoByCode[item.platform_code] = item
      autoUnavailable.value = false
    } catch {
      for (const key of Object.keys(autoByCode)) delete autoByCode[key]
      autoUnavailable.value = true
    }
  } catch {
    rows.value = []
    autoUnavailable.value = true
  }
  finally { loading.value = false }
}
onMounted(reload)

const selectedCode = ref('')
const historyOpen = ref(false)
const historyLoading = ref(false)
const history = ref<DesktopAcceptanceEvent[]>([])
async function openHistory(code: string) {
  selectedCode.value = code
  history.value = []
  historyOpen.value = true
  historyLoading.value = true
  try {
    const { data } = await desktopAcceptanceApi.history(code)
    if (selectedCode.value === code) history.value = data.items || []
  } catch { history.value = [] }
  finally { historyLoading.value = false }
}

const autoSelectedCode = ref('')
const autoHistoryOpen = ref(false)
const autoHistoryLoading = ref(false)
const autoHistory = ref<DesktopAutoApprovalEvent[]>([])
async function openAutoHistory(code: string) {
  autoSelectedCode.value = code
  autoHistory.value = []
  autoHistoryOpen.value = true
  autoHistoryLoading.value = true
  try {
    const { data } = await desktopAcceptanceApi.autoApprovalHistory(code)
    if (autoSelectedCode.value === code) autoHistory.value = data.items || []
  } catch { autoHistory.value = [] }
  finally { autoHistoryLoading.value = false }
}

const autoConfirming = ref(false)
function confirmCanaryObservation(code: string) {
  if (autoUnavailable.value || autoConfirming.value) return
  Modal.confirm({
    title: '确认灰度收稿并登记观察？',
    content: platformLabel(code) + '：服务端将核对已配置的单条灰度记录、最终提交检查点、平台文章 ID 与链接、人工对账事件。仅确认观察起点，不批准自动提交；观察满 24 小时后仍须单独申请批准。',
    okText: '确认观察',
    cancelText: '取消',
    async onOk() {
      autoConfirming.value = true
      try {
        const { data } = await desktopAcceptanceApi.confirmAutoCanary(code)
        autoObservationByCode[code] = data.observation_started_at
        message.success('灰度观察已登记，自动最终提交仍未批准')
        await reload()
      } finally { autoConfirming.value = false }
    },
  })
}

const autoEditorOpen = ref(false)
const autoSaving = ref(false)
const autoForm = reactive({ status: 'approved' as SetDesktopAutoApproval['status'], minimum_executor_revision: '', evidence_url: '', evidence_sha256: '', reason: '' })
const autoErrors = reactive({ revision: '', url: '', hash: '', reason: '' })
function resetAutoErrors() { autoErrors.revision = autoErrors.url = autoErrors.hash = autoErrors.reason = '' }
function openAutoEditor(row: DesktopAutoApproval, status: SetDesktopAutoApproval['status']) {
  autoSelectedCode.value = row.platform_code
  Object.assign(autoForm, {
    status,
    minimum_executor_revision: status === 'approved' ? row.minimum_executor_revision || '' : '',
    evidence_url: status === 'approved' ? row.evidence_url || '' : '',
    evidence_sha256: status === 'approved' ? row.evidence_sha256 || '' : '',
    reason: '',
  })
  resetAutoErrors()
  autoEditorOpen.value = true
}
function validateAuto(): boolean {
  resetAutoErrors()
  if (autoForm.status === 'approved') {
    if (!/^\d+\.\d+\.\d+$/.test(autoForm.minimum_executor_revision.trim())) autoErrors.revision = '请输入 x.y.z 格式的客户端版本'
    if (!safeEvidenceURL(autoForm.evidence_url.trim())) autoErrors.url = '请输入不含账号、片段的 HTTPS 报告地址'
    if (!/^[0-9a-f]{64}$/.test(autoForm.evidence_sha256.trim())) autoErrors.hash = '请输入 64 位小写 SHA-256'
  } else if (!autoForm.reason.trim()) autoErrors.reason = '撤销批准必须说明原因'
  return !Object.values(autoErrors).some(Boolean)
}
function confirmAutoSave() {
  if (!validateAuto() || autoSaving.value || autoUnavailable.value) return
  const code = autoSelectedCode.value
  const status = autoForm.status
  const payload: SetDesktopAutoApproval = status === 'approved'
    ? { status, minimum_executor_revision: autoForm.minimum_executor_revision.trim(), evidence_url: autoForm.evidence_url.trim(), evidence_sha256: autoForm.evidence_sha256.trim(), reason: autoForm.reason.trim() }
    : { status, reason: autoForm.reason.trim() }
  Modal.confirm({
    title: status === 'approved' ? '确认申请桌面自动提交批准？' : '确认撤销桌面自动提交批准？',
    content: status === 'approved'
      ? platformLabel(code) + ' · 最低版本 ' + payload.minimum_executor_revision + ' · SHA-256 ' + payload.evidence_sha256 + '。若服务端核验通过，该平台所有租户的新桌面任务可按批准模式自动最终提交。'
      : platformLabel(code) + ' · ' + payload.reason + '。服务端将撤销该平台的桌面自动批准。',
    okText: status === 'approved' ? '申请批准' : '撤销',
    okType: status === 'approved' ? 'primary' : 'danger',
    cancelText: '取消',
    async onOk() {
      autoSaving.value = true
      try {
        const { data } = await desktopAcceptanceApi.setAutoApproval(code, payload)
        message.success(status === 'approved' ? '自动提交已批准，灰度记录 #' + data.canary_record_id : '自动提交批准已撤销')
        autoEditorOpen.value = false
        await reload()
      } finally { autoSaving.value = false }
    },
  })
}

const editorOpen = ref(false)
const saving = ref(false)
const form = reactive({ status: 'accepted' as AcceptanceStatus, minimum_executor_revision: '', evidence_url: '', evidence_sha256: '', reason: '' })
const errors = reactive({ revision: '', url: '', hash: '', reason: '' })
function resetErrors() { errors.revision = errors.url = errors.hash = errors.reason = '' }
function openEditor(row: DesktopAcceptance) {
  selectedCode.value = row.platform_code
  Object.assign(form, { status: 'accepted', minimum_executor_revision: row.minimum_executor_revision || '', evidence_url: row.evidence_url || '', evidence_sha256: row.evidence_sha256 || '', reason: '' })
  resetErrors()
  editorOpen.value = true
}
function openRevocation(row: DesktopAcceptance) {
  selectedCode.value = row.platform_code
  Object.assign(form, { status: 'pending', minimum_executor_revision: '', evidence_url: '', evidence_sha256: '', reason: '' })
  resetErrors()
  editorOpen.value = true
}
const selectedRow = computed(() => rows.value.find((row) => row.platform_code === selectedCode.value))
function validate(): boolean {
  resetErrors()
  if (form.status === 'accepted') {
    if (!/^\d+\.\d+\.\d+$/.test(form.minimum_executor_revision.trim())) errors.revision = '请输入 x.y.z 格式的客户端版本'
    if (!safeEvidenceURL(form.evidence_url.trim())) errors.url = '请输入不含账号、片段的 HTTPS 报告地址'
    if (!/^[0-9a-f]{64}$/.test(form.evidence_sha256.trim())) errors.hash = '请输入 64 位小写 SHA-256'
  } else if (!form.reason.trim()) errors.reason = '撤回验收必须说明原因'
  return !Object.values(errors).some(Boolean)
}
function confirmSave() {
  if (!validate() || saving.value) return
  const code = selectedCode.value
  const status = form.status
  const payload = status === 'accepted'
    ? { status, minimum_executor_revision: form.minimum_executor_revision.trim(), evidence_url: form.evidence_url.trim(), evidence_sha256: form.evidence_sha256.trim(), reason: form.reason.trim() }
    : { status, reason: form.reason.trim() }
  const stateChanged = selectedRow.value?.desktop_acceptance_status !== status
  Modal.confirm({
    title: status === 'accepted' ? '确认登记平台验收？' : '确认撤回平台验收？',
    content: status === 'accepted'
      ? platformLabel(code) + ' · 最低版本 ' + payload.minimum_executor_revision + ' · SHA-256 ' + payload.evidence_sha256 + (stateChanged ? '。新创建的桌面任务将受该验收门禁控制。' : '。此操作会追加一条新的审计事件。')
      : platformLabel(code) + ' · ' + payload.reason + '。该平台后续桌面任务将被阻断。',
    okText: status === 'accepted' ? '登记' : '撤回',
    okType: status === 'accepted' ? 'primary' : 'danger',
    cancelText: '取消',
    async onOk() {
      saving.value = true
      try {
        await desktopAcceptanceApi.set(code, payload)
        message.success(status === 'accepted' ? '验收已登记' : '验收已撤回')
        editorOpen.value = false
        await reload()
      } finally { saving.value = false }
    },
  })
}
</script>

<style scoped>
.desktop-acceptance-page .muted { color: #8c8c8c; font-size: 12px; }
.desktop-acceptance-page .hash { color: #8c8c8c; font-size: 11px; overflow-wrap: anywhere; max-width: 290px; }
.auto-section { margin-top: 16px; }
.auto-intro { padding: 14px 18px; color: #595959; line-height: 1.6; }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 20px; }
</style>
