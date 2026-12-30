<template>
  <div class="node-deploy page-wrap">
    <PageHeader
      eyebrow="NODE OPERATIONS"
      title="独立部署"
      subtitle="为代理签发节点授权(license),代理用它在自己的服务器/域名上独立部署一套(白标、内容数据本地)。资金与能力仍以中心为唯一权威:节点的算力/媒体/支付/分账都回调中心计量。"
    />

    <!-- 三块内容用标签页组织(默认激活「节点授权」);弹窗为浮层,放在模板根层。
         用 SectionCard 承托,与同批 MediaSquareReview/Announcements 的卡片化内容区一致(评审 #30)。 -->
    <SectionCard>
    <a-tabs v-model:active-key="activeTab" class="sec">
      <!-- ① 节点授权 -->
      <a-tab-pane key="licenses" tab="节点授权">
        <div class="tab-toolbar">
          <a-button type="primary" size="small" @click="openIssue">签发授权</a-button>
        </div>
        <a-table
          :data-source="licenses"
          :columns="columns"
          :loading="loading"
          row-key="id"
          size="small"
          :pagination="{
            current: licPage,
            pageSize: licPageSize,
            total: licTotal,
            showSizeChanger: true,
            showTotal: (t: number) => `共 ${t} 条`,
            onChange: (p: number, ps: number) => { licPage = p; licPageSize = ps; load() },
          }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'agent'">
              {{ agentName(record.agent_tenant_id) }}
            </template>
            <template v-else-if="column.key === 'status'">
              <a-tag :color="record.status === 'active' ? 'green' : 'default'">
                {{ record.status === 'active' ? '生效中' : '已吊销' }}
              </a-tag>
            </template>
            <template v-else-if="column.key === 'last_seen'">
              <span v-if="record.last_seen_at">{{ formatDateTimeMinute(record.last_seen_at) }}</span>
              <span v-else class="muted">从未回连</span>
              <span v-if="record.node_version" class="ver">v{{ record.node_version }}</span>
            </template>
            <template v-else-if="column.key === 'action'">
              <!-- 生效中:可吊销 -->
              <a-popconfirm
                v-if="record.status === 'active'"
                title="吊销后该节点将无法再向中心鉴权,确定?"
                @confirm="revoke(record.id)"
              >
                <a-button type="link" danger size="small">吊销</a-button>
              </a-popconfirm>
              <!-- 已吊销:可删除(仅 revoked 可删,后端会再校验) -->
              <a-popconfirm
                v-else-if="record.status === 'revoked'"
                title="删除后将从列表彻底移除,确定?"
                @confirm="removeLicense(record.id)"
              >
                <a-button type="link" danger size="small">删除</a-button>
              </a-popconfirm>
              <span v-else class="muted">—</span>
            </template>
          </template>
        </a-table>
      </a-tab-pane>

      <!-- ② 发布包(中心现编现打) -->
      <a-tab-pane key="releases" tab="发布包">
        <div class="tab-toolbar">
          <a-button type="primary" size="small" :disabled="!releaseReady" :loading="building" @click="openBuild">
            打包新版本
          </a-button>
        </div>

        <template v-if="!releaseReady">
          <a-alert
            type="warning"
            show-icon
            class="mb"
            :message="'当前中心暂不能打包:' + releaseReason"
            :description="
              toolchain && !toolchain.installed
                ? '宿主未检测到 Go 工具链。可在下方选择镜像源一键自动安装(免手动配置 PATH),装好即可打包。'
                : '需在中心 config 的 release.source_dir 指向 server 源码目录,且宿主装有 Go 工具链(release.go_bin)。'
            "
          />

          <!-- Go 工具链一键自动安装。installBusy 期间始终保留面板:安装到“验证”阶段 go 文件已落地,
               后端 installed 会先于 done 翻 true,若仅以 !installed 判定会让进度面板提前消失。 -->
          <div v-if="toolchain && (!toolchain.installed || installBusy)" class="tc-panel">
            <div class="tc-row">
              <span class="tc-label">主机平台</span>
              <span class="mono">{{ toolchain.host_os }}/{{ toolchain.host_arch }}</span>
            </div>
            <div class="tc-row">
              <span class="tc-label">镜像源</span>
              <a-select
                v-model:value="installMirror"
                :options="mirrorOptions"
                style="width: 300px"
                :disabled="installBusy"
              />
            </div>
            <div class="tc-row">
              <span class="tc-label">Go 版本</span>
              <a-input
                v-model:value="installVersion"
                :placeholder="versionPlaceholder"
                style="width: 200px"
                :disabled="installBusy"
              />
              <span class="tc-hint">留空=自动跟随源码 go.mod</span>
            </div>
            <div class="tc-row">
              <a-button type="primary" :loading="installBusy" @click="doInstallToolchain">
                {{ installBusy ? '安装中…' : '自动安装 Go 工具链' }}
              </a-button>
            </div>
            <div v-if="installState && installState.status !== 'idle'" class="tc-progress">
              <a-progress
                :percent="installState.percent"
                :status="
                  installState.status === 'failed'
                    ? 'exception'
                    : installState.status === 'done'
                      ? 'success'
                      : 'active'
                "
                size="small"
              />
              <div class="tc-msg" :class="{ err: installState.status === 'failed' }">
                {{ stageLabel(installState.status) }} · {{ installState.message }}
                <span v-if="installState.total_mb > 0">
                  ({{ installState.downloaded_mb.toFixed(1) }}/{{ installState.total_mb.toFixed(1) }} MB)
                </span>
              </div>
            </div>
          </div>
        </template>
        <p v-else class="sec-sub">
          目标平台:{{ releaseTarget }}<span v-if="toolchain && toolchain.go_version"> · {{ toolchain.go_version }}<span v-if="toolchain.managed">(自动安装)</span></span>。点击「打包新版本」即在中心现场编译并组包。<strong>打包完成后需开启下方「分发」开关,节点才会收到此版本更新</strong>(默认停发,便于先内部验证再统一放量)。
        </p>
        <a-table
          :data-source="releases"
          :columns="releaseColumns"
          :loading="loadingRel"
          row-key="id"
          size="small"
          :pagination="{
            current: relPage,
            pageSize: relPageSize,
            total: relTotal,
            showSizeChanger: true,
            showTotal: (t: number) => `共 ${t} 条`,
            onChange: (p: number, ps: number) => { relPage = p; relPageSize = ps; loadReleases() },
          }"
        >
          <template #headerCell="{ column }">
            <template v-if="column.key === 'distributable'">
              分发
              <a-tooltip title="仅开启「分发」的就绪版本,节点才会拉取并提示更新;默认停发,便于先内部验证再统一放量">
                <QuestionCircleOutlined class="hint-icon" />
              </a-tooltip>
            </template>
            <template v-else>{{ column.title }}</template>
          </template>
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'status'">
              <a-tag v-if="record.status === 'ready'" color="green">就绪</a-tag>
              <a-tag v-else-if="record.status === 'building'" color="blue">
                <a-spin size="small" /> 构建中
              </a-tag>
              <a-tooltip v-else :title="record.error_msg"><a-tag color="red">失败</a-tag></a-tooltip>
            </template>
            <template v-else-if="column.key === 'size'">
              {{ record.size_bytes ? fmtSize(record.size_bytes) : '—' }}
            </template>
            <template v-else-if="column.key === 'sha256'">
              <span class="mono">{{ record.sha256 ? record.sha256.slice(0, 12) + '…' : '—' }}</span>
            </template>
            <template v-else-if="column.key === 'distributable'">
              <a-switch
                v-if="record.status === 'ready'"
                :checked="record.distributable"
                :loading="togglingDist === record.version"
                checked-children="分发"
                un-checked-children="停发"
                size="small"
                @change="(v: boolean) => toggleDistributable(record.version, v)"
              />
              <span v-else class="muted">—</span>
            </template>
            <template v-else-if="column.key === 'changelog'">
              <div class="changelog-cell">
                <a-tooltip v-if="record.changelog" :title="record.changelog" placement="topLeft">
                  <span class="changelog-text">{{ record.changelog }}</span>
                </a-tooltip>
                <span v-else class="muted">—</span>
                <a class="changelog-edit" @click="openChangelogEdit(record)">编辑</a>
              </div>
            </template>
            <template v-else-if="column.key === 'built_at'">
              {{ record.built_at ? formatDateTimeMinute(record.built_at) : '—' }}
            </template>
            <template v-else-if="column.key === 'action'">
              <a v-if="record.status === 'ready'" :href="downloadUrl(record.version)" target="_blank">下载</a>
              <!-- 删除:构建中不可删(后端亦会拒绝);其余状态可删 -->
              <a-popconfirm
                title="删除后磁盘产物与记录一并移除,确定?"
                :disabled="record.status === 'building'"
                @confirm="removeRelease(record.version)"
              >
                <a-button
                  type="link"
                  danger
                  size="small"
                  :disabled="record.status === 'building'"
                >
                  删除
                </a-button>
              </a-popconfirm>
            </template>
          </template>
        </a-table>
      </a-tab-pane>

      <!-- ③ 节点内容概况(节点上报) -->
      <a-tab-pane key="content" tab="节点内容">
        <p class="sec-sub">独立节点的内容(企业客户/文章/知识库/图片)存于节点本地,节点周期上报统计供查阅。</p>
        <a-table
          :data-source="reports"
          :columns="reportColumns"
          :loading="loadingReports"
          row-key="id"
          size="small"
          :pagination="{
            current: repPage,
            pageSize: repPageSize,
            total: repTotal,
            showSizeChanger: true,
            showTotal: (t: number) => `共 ${t} 条`,
            onChange: (p: number, ps: number) => { repPage = p; repPageSize = ps; loadReports() },
          }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'agent'">{{ agentName(record.agent_tenant_id) }}</template>
            <template v-else-if="column.key === 'reported_at'">{{ record.reported_at ? formatDateTimeMinute(record.reported_at) : '—' }}</template>
          </template>
        </a-table>
      </a-tab-pane>
    </a-tabs>
    </SectionCard>

    <!-- 打包弹窗 -->
    <a-modal v-model:open="buildOpen" title="打包新版本" :confirm-loading="building" ok-text="开始打包" @ok="doBuild">
      <a-form layout="vertical">
        <a-form-item label="版本号(留空=按时间自动生成)">
          <a-input v-model:value="buildForm.version" placeholder="如 1.2.0" />
        </a-form-item>
        <a-form-item label="备注(内部,仅超管可见)">
          <a-input v-model:value="buildForm.notes" placeholder="内部备注,不下发给节点/代理" />
        </a-form-item>
        <a-form-item label="更新内容(对外,下发给节点/代理在更新时展示)">
          <a-textarea v-model:value="buildForm.changelog" :rows="4"
            placeholder="本次更新了什么,可分条写,例如:&#10;1. 新增 XXX 功能&#10;2. 修复 XXX 问题" />
        </a-form-item>
        <a-form-item label="中心对接地址(编译进节点,代理不可改)">
          <a-input v-model:value="buildForm.central_api" placeholder="https://www.yxjai.cn" />
        </a-form-item>
      </a-form>
      <a-alert type="info" show-icon message="编译+组包需要约 30 秒到数分钟,可关闭弹窗,列表会显示构建进度。中心地址由超管在此固化进二进制,节点端无法修改。" />
    </a-modal>

    <!-- 编辑更新内容弹窗(构建后修订对外更新日志) -->
    <a-modal v-model:open="changelogOpen" :title="`编辑更新内容 · ${changelogForm.version}`"
      :confirm-loading="changelogSaving" ok-text="保存" @ok="doSaveChangelog">
      <a-form layout="vertical">
        <a-form-item label="更新内容(下发给节点/代理在更新时展示)">
          <a-textarea v-model:value="changelogForm.changelog" :rows="6"
            placeholder="本次更新了什么,可分条写" />
        </a-form-item>
      </a-form>
      <a-alert type="info" show-icon message="更新内容是对外展示文案,节点「一键更新」与代理下载页会看到;请勿写入内部信息。" />
    </a-modal>

    <!-- 签发弹窗 -->
    <a-modal v-model:open="issueOpen" title="签发节点授权" :confirm-loading="issuing" ok-text="签发" @ok="doIssue">
      <a-form layout="vertical">
        <a-form-item label="归属代理" required>
          <a-select
            v-model:value="issueForm.agent_tenant_id"
            placeholder="选择代理"
            :options="agentOptions"
            show-search
            :filter-option="filterAgent"
          />
        </a-form-item>
        <a-form-item label="备注(部署名/用途)">
          <a-input v-model:value="issueForm.label" placeholder="如:某某营销云·华东节点" />
        </a-form-item>
        <a-form-item label="到期时间(可选,留空=永久)">
          <a-date-picker v-model:value="issueForm.expires" show-time style="width: 100%" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 新签发的明文 key(仅此一次) -->
    <a-modal v-model:open="keyOpen" title="授权密钥(仅显示一次)" :footer="null">
      <a-alert
        type="warning"
        show-icon
        message="请立即复制并交给代理。关闭后将无法再次查看完整密钥。"
        class="mb"
      />
      <a-input-group compact>
        <a-input :value="newKey" readonly style="width: calc(100% - 80px)" />
        <a-button type="primary" style="width: 80px" @click="copyKey">复制</a-button>
      </a-input-group>
      <p class="hint">
        代理在节点 config 中填入:<code>central.license_key = {{ newKey }}</code>
      </p>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { QuestionCircleOutlined } from '@ant-design/icons-vue'
import type { Dayjs } from 'dayjs'
import {
  nodeApi,
  type NodeLicenseView,
  type NodeRelease,
  type NodeContentReport,
  type ToolchainInfo,
} from '@/api/node'
import { agentsApi, type Agent } from '@/api/agents'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { formatDateTimeMinute } from '@/utils/dateTime'

// 当前激活的标签页(默认「节点授权」)。标签页仅做视觉组织,数据仍在 onMounted 全量加载。
const activeTab = ref('licenses')

const loading = ref(false)
const licenses = ref<NodeLicenseView[]>([])
const agents = ref<Agent[]>([])
// 节点授权:服务端分页
const licPage = ref(1)
const licPageSize = ref(20)
const licTotal = ref(0)

const columns = [
  { title: '代理', key: 'agent' },
  { title: '备注', dataIndex: 'label', key: 'label' },
  { title: '密钥', dataIndex: 'key_masked', key: 'key_masked' },
  { title: '状态', key: 'status' },
  { title: '最近回连', key: 'last_seen' },
  { title: '操作', key: 'action' },
]

const agentOptions = computed(() =>
  agents.value.map((a) => ({ value: a.id, label: `${a.display_name || a.name}(#${a.id})` })),
)

function agentName(id: number): string {
  const a = agents.value.find((x) => x.id === id)
  return a ? `${a.display_name || a.name}(#${id})` : `#${id}`
}
function filterAgent(input: string, option: { label: string }) {
  return option.label.toLowerCase().includes(input.toLowerCase())
}
async function load() {
  loading.value = true
  try {
    const [licRes, agRes] = await Promise.all([
      nodeApi.listLicenses({ page: licPage.value, page_size: licPageSize.value }),
      agentsApi.list({ page: 1, page_size: 200 }),
    ])
    licenses.value = licRes.data.items
    licTotal.value = licRes.data.total
    agents.value = agRes.data.items
  } finally {
    loading.value = false
  }
}

// ── 签发 ──
const issueOpen = ref(false)
const issuing = ref(false)
const issueForm = reactive<{ agent_tenant_id: number | undefined; label: string; expires: Dayjs | null }>({
  agent_tenant_id: undefined,
  label: '',
  expires: null,
})
function openIssue() {
  issueForm.agent_tenant_id = undefined
  issueForm.label = ''
  issueForm.expires = null
  issueOpen.value = true
}
async function doIssue() {
  if (!issueForm.agent_tenant_id) {
    message.warning('请选择归属代理')
    return
  }
  issuing.value = true
  try {
    const { data } = await nodeApi.issueLicense({
      agent_tenant_id: issueForm.agent_tenant_id,
      label: issueForm.label.trim(),
      expires_at: issueForm.expires ? issueForm.expires.toISOString() : undefined,
    })
    issueOpen.value = false
    newKey.value = data.license_key
    keyOpen.value = true
    await load()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '签发失败')
  } finally {
    issuing.value = false
  }
}

// ── 明文 key 展示 ──
const keyOpen = ref(false)
const newKey = ref('')
async function copyKey() {
  try {
    await navigator.clipboard.writeText(newKey.value)
    message.success('已复制')
  } catch {
    message.warning('复制失败,请手动选择复制')
  }
}

async function revoke(id: number) {
  try {
    await nodeApi.revokeLicense(id)
    message.success('已吊销')
    await load()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '吊销失败')
  }
}

// 物理删除一张【已吊销】的授权;后端会再校验仅 revoked 可删。
async function removeLicense(id: number) {
  try {
    await nodeApi.deleteLicense(id)
    message.success('已删除')
    await load()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '删除失败')
  }
}

// ── 发布包 ──
const loadingRel = ref(false)
const releases = ref<NodeRelease[]>([])
// 发布包:服务端分页
const relPage = ref(1)
const relPageSize = ref(20)
const relTotal = ref(0)
const releaseReady = ref(false)
const releaseReason = ref('')
const releaseTarget = ref('')
const defaultCentralApi = ref('')
const building = ref(false)
const buildOpen = ref(false)
const buildForm = reactive({ version: '', notes: '', changelog: '', central_api: '' })
let pollTimer: ReturnType<typeof setInterval> | undefined

// 编辑更新内容(changelog)弹窗
const changelogOpen = ref(false)
const changelogSaving = ref(false)
const changelogForm = reactive({ version: '', changelog: '' })

// ── Go 工具链(自动安装 + 镜像源) ──
const toolchain = ref<ToolchainInfo | null>(null)
const installMirror = ref('')
const installVersion = ref('')
let installTimer: ReturnType<typeof setInterval> | undefined

const mirrorOptions = computed(() =>
  (toolchain.value?.mirrors || []).map((m) => ({ value: m.key, label: m.name })),
)
const installState = computed(() => toolchain.value?.install)
const installBusy = computed(() => {
  const st = installState.value?.status
  return st === 'downloading' || st === 'extracting' || st === 'verifying'
})
const versionPlaceholder = computed(() =>
  toolchain.value?.required_go ? `自动 (${toolchain.value.required_go})` : '自动',
)

const STAGE_LABELS: Record<string, string> = {
  downloading: '下载中',
  extracting: '解压中',
  verifying: '校验中',
  done: '已完成',
  failed: '失败',
  idle: '',
}
function stageLabel(s: string): string {
  return STAGE_LABELS[s] ?? s
}

function applyToolchain(info: ToolchainInfo) {
  toolchain.value = info
  if (!installMirror.value) installMirror.value = info.default_mirror || ''
  if (installBusy.value) startInstallPoll()
  else stopInstallPoll()
}

function startInstallPoll() {
  if (!installTimer) installTimer = setInterval(refreshToolchain, 1500)
}
function stopInstallPoll() {
  if (installTimer) {
    clearInterval(installTimer)
    installTimer = undefined
  }
}

async function refreshToolchain() {
  try {
    const { data } = await nodeApi.toolchainStatus()
    const prevStatus = installState.value?.status
    applyToolchain(data.toolchain)
    // 安装一结束就停轮询并刷新打包就绪态(由 building → ready)。
    const st = data.toolchain.install.status
    if (st === 'done' || st === 'failed') {
      stopInstallPoll()
      if (prevStatus !== st) {
        if (st === 'done') message.success('Go 工具链安装完成,现可打包')
        else message.error('Go 工具链安装失败:' + data.toolchain.install.message)
      }
      if (data.toolchain.installed) await loadReleaseStatus()
    }
  } catch {
    /* 轮询失败忽略,下次再试 */
  }
}

async function doInstallToolchain() {
  try {
    const { data } = await nodeApi.installToolchain({
      mirror: installMirror.value || undefined,
      version: installVersion.value.trim() || undefined,
    })
    applyToolchain(data.toolchain)
    message.success('已开始安装 Go 工具链,请稍候')
    startInstallPoll()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '安装失败')
  }
}

const releaseColumns = [
  { title: '版本', dataIndex: 'version', key: 'version' },
  { title: '平台', dataIndex: 'target', key: 'target' },
  { title: '状态', key: 'status' },
  { title: '大小', key: 'size' },
  { title: 'SHA256', key: 'sha256' },
  { title: '分发', key: 'distributable', width: 96 },
  { title: '更新内容', key: 'changelog', width: 220 },
  { title: '完成时间', key: 'built_at' },
  { title: '操作', key: 'action' },
]

// 是否分发:开启后该 ready 版本才会被节点拉取并提示更新(需求3)。
const togglingDist = ref<string | null>(null)
async function toggleDistributable(version: string, next: boolean) {
  // 开启分发=向【所有节点】放量(节点将拉取并被提示更新),与吊销/删除同属高危,先二次确认;
  // 关闭分发即时无需确认。:checked 单向绑定 record.distributable,取消时开关自动复位。
  if (next) {
    const ok = await new Promise<boolean>((resolve) => {
      Modal.confirm({
        title: '确认开启分发?',
        content: `开启后所有节点都将可拉取并被提示更新到 v${version},确认放量?`,
        okText: '确认放量',
        cancelText: '取消',
        onOk: () => resolve(true),
        onCancel: () => resolve(false),
      })
    })
    if (!ok) return
  }
  togglingDist.value = version
  try {
    await nodeApi.setReleaseDistributable(version, next)
    message.success(next ? '已开启分发,节点将可拉取此版本' : '已停止分发')
    await loadReleases()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    togglingDist.value = null
  }
}

function downloadUrl(version: string): string {
  return nodeApi.downloadReleaseUrl(version)
}
function fmtSize(n: number): string {
  if (n >= 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' MB'
  if (n >= 1024) return (n / 1024).toFixed(0) + ' KB'
  return n + ' B'
}

async function loadReleaseStatus() {
  try {
    const { data } = await nodeApi.releaseStatus()
    releaseReady.value = data.ready
    releaseReason.value = data.reason
    releaseTarget.value = data.target
    defaultCentralApi.value = data.default_central_api
    if (data.toolchain) applyToolchain(data.toolchain)
  } catch {
    releaseReady.value = false
  }
}

async function loadReleases() {
  loadingRel.value = true
  try {
    const { data } = await nodeApi.listReleases({ page: relPage.value, page_size: relPageSize.value })
    releases.value = data.items
    relTotal.value = data.total
    // 当前页有构建中的就开轮询(轮询重载当前页直到 ready/failed),否则停。
    if (data.items.some((r) => r.status === 'building')) {
      startPoll()
    } else {
      stopPoll()
    }
  } finally {
    loadingRel.value = false
  }
}

function startPoll() {
  if (pollTimer) return
  pollTimer = setInterval(loadReleases, 4000)
}
function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = undefined
  }
}

function openBuild() {
  buildForm.version = ''
  buildForm.notes = ''
  buildForm.changelog = ''
  buildForm.central_api = defaultCentralApi.value
  buildOpen.value = true
}
async function doBuild() {
  building.value = true
  try {
    await nodeApi.buildRelease({
      version: buildForm.version.trim(),
      notes: buildForm.notes.trim(),
      changelog: buildForm.changelog.trim(),
      central_api: buildForm.central_api.trim(),
    })
    buildOpen.value = false
    message.success('已开始打包,稍候在列表查看进度')
    await loadReleases()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '打包失败')
  } finally {
    building.value = false
  }
}

// 构建后编辑「更新内容」
function openChangelogEdit(record: NodeRelease) {
  changelogForm.version = record.version
  changelogForm.changelog = record.changelog || ''
  changelogOpen.value = true
}
async function doSaveChangelog() {
  changelogSaving.value = true
  try {
    await nodeApi.setReleaseChangelog(changelogForm.version, changelogForm.changelog.trim())
    changelogOpen.value = false
    message.success('更新内容已保存')
    await loadReleases()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    changelogSaving.value = false
  }
}

// 删除发布包(磁盘产物 + 记录);构建中的不可删(前端禁用,后端亦会拒绝)。按 version 删除。
async function removeRelease(version: string) {
  try {
    await nodeApi.deleteRelease(version)
    message.success('已删除')
    await loadReleases()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '删除失败')
  }
}

// ── 节点内容概况 ──
const loadingReports = ref(false)
const reports = ref<NodeContentReport[]>([])
// 节点内容:服务端分页
const repPage = ref(1)
const repPageSize = ref(20)
const repTotal = ref(0)
const reportColumns = [
  { title: '代理', key: 'agent' },
  { title: '企业客户', dataIndex: 'tenants', key: 'tenants' },
  { title: '文章', dataIndex: 'articles', key: 'articles' },
  { title: '知识库', dataIndex: 'knowledge_items', key: 'knowledge_items' },
  { title: '图片', dataIndex: 'images', key: 'images' },
  { title: '最近上报', key: 'reported_at' },
]
async function loadReports() {
  loadingReports.value = true
  try {
    const { data } = await nodeApi.listContentReports({ page: repPage.value, page_size: repPageSize.value })
    reports.value = data.items
    repTotal.value = data.total
  } finally {
    loadingReports.value = false
  }
}

onMounted(() => {
  load()
  loadReleaseStatus()
  loadReleases()
  loadReports()
})
onUnmounted(() => {
  stopPoll()
  stopInstallPoll()
})
</script>

<style scoped>
/* 不再叠加 padding:外层 .admin-content 已统一提供四周留白,本页与同批 page-wrap 页面左边界对齐(评审 #29)。 */
.sec {
  margin-bottom: 16px;
}
/* 标签页内的工具栏(签发/打包按钮),右对齐贴近表格上方 */
.tab-toolbar {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 12px;
}
/* 灰阶统一走设计令牌,与全站 slate 灰阶一致(评审 #28)。 */
.muted {
  color: var(--g-text-4);
}
.changelog-cell {
  display: flex;
  align-items: center;
  gap: 8px;
}
.changelog-text {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  white-space: pre-wrap;
  font-size: 12px;
  color: var(--g-text-2);
  flex: 1;
  min-width: 0;
}
.changelog-edit {
  flex: 0 0 auto;
  font-size: 12px;
}
.ver {
  margin-left: 8px;
  font-size: 12px;
  color: var(--g-text-3);
}
.hint-icon {
  margin-left: 4px;
  color: var(--g-text-3);
}
.mb {
  margin-bottom: 12px;
}
.hint {
  margin-top: 12px;
  font-size: 13px;
  color: var(--g-text-3);
}
.hint code {
  background: var(--g-bg-hover);
  padding: 2px 6px;
  border-radius: var(--g-radius-sm);
  word-break: break-all;
}

/* Go 工具链自动安装面板 */
.tc-panel {
  border: 1px solid var(--g-border-light);
  background: var(--g-bg-subtle);
  border-radius: 8px;
  padding: 14px 16px;
  margin-bottom: 12px;
}
.tc-row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 10px;
}
.tc-row:last-child {
  margin-bottom: 0;
}
.tc-label {
  width: 64px;
  color: var(--g-text-2);
  font-size: 13px;
  flex: none;
}
.tc-hint {
  color: var(--g-text-3);
  font-size: 12px;
}
.tc-progress {
  margin-top: 4px;
}
.tc-msg {
  font-size: 12px;
  color: var(--g-text-3);
  margin-top: 2px;
}
.tc-msg.err {
  color: var(--g-danger);
}
.mono {
  font-family: 'SFMono-Regular', Consolas, 'Liberation Mono', Menlo, monospace;
}
</style>
