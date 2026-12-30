<template>
  <div class="page-wrap">
    <PageHeader eyebrow="NODE OPERATIONS" title="系统更新" subtitle="从中心一键拉取最新可分发版本,自动校验并替换重启(保留数据与配置)" />

    <SectionCard>
      <div class="ver-row">
        <div>
          <div class="ver-label">当前版本</div>
          <div class="ver-value mono">{{ status.current_version || check?.current_version || '—' }}</div>
        </div>
        <a-button :loading="checking" @click="() => doCheck()">检查更新</a-button>
      </div>

      <!-- 连接中心失败/未配 license:常驻错误引导,不随 toast 一闪而过(评审 #22) -->
      <a-alert
        v-if="lastError && !busy"
        class="mt"
        type="error"
        show-icon
        :message="lastError"
        description="请确认本节点的授权 license_key 已正确配置且中心地址可达,排查后点「检查更新」重试。"
      />

      <!-- 有更新 -->
      <a-alert
        v-if="check && check.has_update && !busy"
        class="mt"
        type="success"
        show-icon
        :message="`发现新版本 ${check.latest_version}`"
      >
        <template #description>
          <div class="upd-meta">目标平台 {{ check.target || '—' }} · 体积约 {{ fmtSize(check.size_bytes) }}</div>
          <div v-if="check.changelog" class="upd-changelog">
            <div class="upd-changelog__title">更新内容</div>
            <div class="upd-changelog__body">{{ check.changelog }}</div>
          </div>
        </template>
        <template #action>
          <a-button type="primary" size="small" :loading="applying" @click="confirmApply">立即更新</a-button>
        </template>
      </a-alert>

      <!-- 已最新 -->
      <a-alert
        v-else-if="check && !check.has_update && !busy"
        class="mt"
        type="info"
        show-icon
        :message="check.message || '已是最新版本'"
      />

      <!-- 更新进度 -->
      <div v-if="busy || isResultPhase" class="progress-box mt" :class="toneClass">
        <div class="progress-head">
          <span class="progress-stage">{{ phaseLabel }}</span>
          <span v-if="status.target_version" class="muted">目标 {{ status.target_version }}</span>
        </div>
        <a-progress
          v-if="status.phase === 'downloading'"
          :percent="status.progress || 0"
          :stroke-width="6"
        />
        <a-progress
          v-else-if="busy"
          :percent="100"
          :show-info="false"
          status="active"
          :stroke-width="6"
        />
        <div class="progress-msg" :style="{ whiteSpace: 'pre-wrap' }">{{ manualNote }}</div>
        <div v-if="status.error" class="progress-err">{{ status.error }}</div>

        <!-- Windows 半自动:命令单独走等宽可复制块,避免灰字 break-all 抄错(评审 #18) -->
        <template v-if="status.phase === 'manual' && manualCommand">
          <div class="cmd-head mt">
            <span class="muted">需在节点服务器上以管理员身份执行:</span>
            <a-button size="small" @click="copyManualCmd">复制命令</a-button>
          </div>
          <pre class="cmd-pre">{{ manualCommand }}</pre>
          <a-alert
            class="mt"
            type="warning"
            show-icon
            message="Windows 节点需人工完成最后一步"
            description="新版本已下载并校验完毕。Windows 前台运行的程序无法在运行中替换,请复制上方命令在节点服务器执行(停止服务后替换并重启)。"
          />
        </template>
      </div>

      <p class="hint mt">
        说明:更新过程会短暂停机重启(通常数秒至一分钟),期间页面会暂时无法访问,完成后自动恢复。
        Linux 节点全自动完成「下载 → 校验 → 备份 → 替换 → 重启」,失败自动回滚到旧版本,数据与配置不受影响。
      </p>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { nodeApi, type NodeUpdateCheck, type NodeUpdateStatus } from '@/api/node'

const checking = ref(false)
const applying = ref(false)
const check = ref<NodeUpdateCheck | null>(null)
const lastError = ref('') // 连接中心失败/未配 license 的常驻错误(评审 #22)
const status = ref<NodeUpdateStatus>({
  phase: 'idle',
  current_version: '',
  target_version: '',
  message: '',
  progress: 0,
  error: '',
  updated_at: '',
})

let pollTimer: ReturnType<typeof setInterval> | undefined
let pollMisses = 0 // 重启期间请求会失败,累计失败次数;过多失败也不算彻底失败(服务正在重启)

const BUSY_PHASES = ['downloading', 'verifying', 'staging', 'restarting']
const busy = computed(() => BUSY_PHASES.includes(status.value.phase))
const isResultPhase = computed(() => ['succeeded', 'failed', 'manual'].includes(status.value.phase))

const PHASE_LABELS: Record<string, string> = {
  idle: '空闲',
  downloading: '下载中…',
  verifying: '校验完整性…',
  staging: '解压并备份…',
  restarting: '停机替换并重启中…',
  manual: '待人工执行',
  succeeded: '更新成功 ✓',
  failed: '更新失败',
}
const phaseLabel = computed(() => PHASE_LABELS[status.value.phase] || status.value.phase)
const toneClass = computed(() => {
  if (status.value.phase === 'succeeded') return 'tone-ok'
  if (status.value.phase === 'failed') return 'tone-err'
  return 'tone-run'
})

function fmtSize(n: number): string {
  if (!n) return '—'
  if (n >= 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' MB'
  if (n >= 1024) return (n / 1024).toFixed(0) + ' KB'
  return n + ' B'
}

// Windows manual 态:message 形如「说明…\npowershell …」,把说明与命令拆开,命令单独走可复制等宽块。
const manualNote = computed(() => {
  if (status.value.phase !== 'manual') return status.value.message
  const m = status.value.message || ''
  const i = m.indexOf('\n')
  return i >= 0 ? m.slice(0, i) : m
})
const manualCommand = computed(() => {
  if (status.value.phase !== 'manual') return ''
  const m = status.value.message || ''
  const i = m.indexOf('\n')
  return i >= 0 ? m.slice(i + 1).trim() : ''
})
async function copyManualCmd() {
  try {
    await navigator.clipboard.writeText(manualCommand.value)
    message.success('命令已复制')
  } catch {
    message.warning('复制失败,请手动选择命令')
  }
}

async function loadStatus() {
  const { data } = await nodeApi.updateStatus()
  status.value = data
}

// silent=true(进页面自动检查)只刷新内联结果,不弹 toast,避免重复打扰(评审 #23)。
async function doCheck(silent = false) {
  checking.value = true
  try {
    const { data } = await nodeApi.checkUpdate()
    check.value = data
    lastError.value = ''
    if (!silent) {
      if (data.has_update) message.success(data.message)
      else message.info(data.message || '已是最新版本')
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    const msg = err.response?.data?.error || '检查更新失败'
    lastError.value = msg
    if (!silent) message.error(msg)
  } finally {
    checking.value = false
  }
}

function confirmApply() {
  Modal.confirm({
    title: `确认更新到 ${check.value?.latest_version}?`,
    content: '更新会短暂停机并自动重启,期间页面将暂时无法访问。Linux 节点失败会自动回滚。确认继续?',
    okText: '立即更新',
    cancelText: '取消',
    onOk: doApply,
  })
}

async function doApply() {
  applying.value = true
  try {
    const { data } = await nodeApi.applyUpdate()
    status.value = data.status
    lastError.value = ''
    startPolling()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    const msg = err.response?.data?.error || '发起更新失败'
    lastError.value = msg
    message.error(msg)
  } finally {
    applying.value = false
  }
}

let pollStart = 0
let sawGap = false // 是否经历过「服务不可达」窗口(=已停机重启)

function startPolling() {
  stopPolling()
  pollMisses = 0
  sawGap = false
  pollStart = Date.now()
  pollTimer = setInterval(async () => {
    // 总时长兜底:超过 5 分钟无论可达与否都停轮询,避免可达但非终态时无限空转(评审 #25)。
    if (Date.now() - pollStart > 5 * 60_000) {
      stopPolling()
      message.warning('更新耗时较长,请手动刷新页面确认当前版本')
      check.value = null
      doCheck(true)
      return
    }
    try {
      await loadStatus()
      pollMisses = 0
      // 终态:成功/失败/待人工。
      if (isResultPhase.value) {
        stopPolling()
        if (status.value.phase === 'succeeded') {
          message.success('更新成功,当前版本 ' + status.value.current_version)
          check.value = null
          await doCheck(true)
        } else if (status.value.phase === 'failed') {
          message.error('更新失败:' + (status.value.error || status.value.message))
        }
        return
      }
      // 重启后服务恢复、但结果文件尚未写入的短暂窗口内,内存态会回落 idle;
      // 经历过断连(sawGap)后再见 idle,视为更新已应用,停轮询并刷新版本(评审 #25)。
      if (sawGap && status.value.phase === 'idle') {
        stopPolling()
        message.success('更新完成,当前版本 ' + status.value.current_version)
        check.value = null
        await doCheck(true)
      }
    } catch {
      // 重启期间服务不可达属正常,标记已断连,继续等待恢复。
      sawGap = true
      pollMisses += 1
      if (pollMisses > 120) {
        stopPolling()
        message.warning('服务重启时间较长,请稍后手动刷新页面确认版本')
      }
    }
  }, 2000)
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = undefined
  }
}

onMounted(async () => {
  try {
    await loadStatus()
    // 若上次更新留有结果(重启后回显),或正处于进行中,则自动续上轮询
    if (busy.value) startPolling()
  } catch {
    /* 忽略 */
  }
  doCheck(true) // 自动检查走静默,只刷内联结果不弹 toast
})

onBeforeUnmount(stopPolling)
</script>

<style scoped>
.ver-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.ver-label {
  font-size: 12px;
  color: var(--g-text-3);
}
.ver-value {
  font-size: 18px;
  font-weight: 600;
  color: var(--g-text-1);
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}
.mt {
  margin-top: 16px;
}
.upd-changelog {
  margin-top: 8px;
  padding: 8px 10px;
  background: var(--g-surface-inset);
  border-radius: 6px;
}
.upd-changelog__title {
  font-weight: 600;
  margin-bottom: 4px;
}
.upd-changelog__body {
  white-space: pre-wrap;
  line-height: 1.6;
}
.cmd-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}
.cmd-pre {
  margin: 0;
  padding: 10px 12px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: normal;
  overflow-x: auto;
  color: var(--g-text-1);
  background: var(--g-bg-hover);
  border-radius: var(--g-radius-sm);
}
.progress-box {
  padding: 14px 16px;
  border-radius: 8px;
  border: 1px solid var(--g-border-light);
  background: var(--g-bg-subtle);
}
.tone-ok {
  background: var(--g-success-bg);
  border-color: var(--g-success);
}
.tone-err {
  background: var(--g-danger-bg);
  border-color: var(--g-danger);
}
.progress-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}
.progress-stage {
  font-weight: 600;
  color: var(--g-text-1);
}
.progress-msg {
  margin-top: 6px;
  font-size: 13px;
  color: var(--g-text-2);
  word-break: break-all;
}
.progress-err {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-danger);
  word-break: break-all;
}
.muted {
  color: var(--g-text-3);
  font-size: 12px;
}
.hint {
  font-size: 12px;
  color: var(--g-text-3);
  line-height: 1.7;
}
</style>
