<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="企业设置"
      title="开放接口与 MCP"
      subtitle="创建与吊销企业 API Key，快速对接 MCP 客户端或通过 REST API 集成企业业务能力"
    />

    <a-card class="section-card">
      <div class="apikey-toolbar">
        <a-alert
          type="info"
          show-icon
          message="API Key 自动复用绑定成员的企业角色权限"
          description="绑定管理员（org_admin）时拥有企业全权限；绑定只读成员（org_user）时仅具备只读查询权限。成员停用或密钥吊销后立即失效。"
        />
        <a-space>
          <a-button :loading="loading" @click="loadKeys">刷新</a-button>
          <a-button type="primary" @click="openCreate">创建 API Key</a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="keys"
        :loading="loading"
        row-key="id"
        :pagination="false"
        :scroll="{ x: 960 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <strong>{{ record.name }}</strong>
          </template>
          <template v-else-if="column.key === 'prefix'">
            <code class="key-prefix">{{ record.key_prefix }}…</code>
          </template>
          <template v-else-if="column.key === 'member'">
            <div class="member-cell">
              <div class="member-main">
                <span>{{ record.user_name || '—' }}</span>
                <a-tag :color="roleTagColor(record.user_role)" :bordered="false">
                  {{ roleLabel(record.user_role) }}
                </a-tag>
              </div>
              <div v-if="record.user_email" class="cell-sub">{{ record.user_email }}</div>
            </div>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusMeta(record).color" :bordered="false">
              {{ statusMeta(record).label }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'lastUsed'">
            <template v-if="record.last_used_at">
              <div>{{ fmtTime(record.last_used_at) }}</div>
              <div v-if="record.last_used_ip" class="cell-sub">{{ record.last_used_ip }}</div>
            </template>
            <span v-else class="cell-sub">尚未使用</span>
          </template>
          <template v-else-if="column.key === 'expiresAt'">
            <span>{{ record.expires_at ? fmtTime(record.expires_at) : '永不过期' }}</span>
          </template>
          <template v-else-if="column.key === 'createdAt'">
            <span>{{ fmtTime(record.created_at) }}</span>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-popconfirm
              v-if="record.status === 1"
              title="吊销后使用该密钥的 MCP 与 REST 请求将立即失效，确认吊销？"
              ok-text="确认吊销"
              cancel-text="取消"
              @confirm="revokeKey(record)"
            >
              <a-button type="link" size="small" danger :loading="busyIds.includes(record.id)">
                吊销
              </a-button>
            </a-popconfirm>
            <span v-else class="cell-sub">已吊销</span>
          </template>
        </template>
      </a-table>
    </a-card>

    <a-card class="section-card" title="MCP 与 REST 快速接入">
      <div class="endpoint-box">
        <div class="endpoint-row">
          <span class="endpoint-label">MCP Endpoint</span>
          <code class="endpoint-url">{{ mcpEndpoint }}</code>
          <a-button size="small" @click="copyText(mcpEndpoint, '已复制 MCP 地址')">复制地址</a-button>
        </div>
        <div class="endpoint-row">
          <span class="endpoint-label">REST Base URL</span>
          <code class="endpoint-url">{{ restBase }}</code>
          <a-button size="small" @click="copyText(restBase, '已复制 REST 基址')">复制地址</a-button>
        </div>
      </div>

      <div class="module-filter">
        <div class="module-filter-head">
          <span class="module-filter-title">MCP 模块裁剪（可选）</span>
          <span class="cell-sub">勾选部分模块可生成带 <code>?modules=...</code> 参数的最小权限地址；不勾选则默认开放全部模块。</span>
          <a-button v-if="selectedModules.length > 0" type="link" size="small" @click="selectedModules = []">
            重置为全部
          </a-button>
        </div>
        <a-checkbox-group v-model:value="selectedModules" :options="moduleOptions" />
      </div>

      <a-tabs v-model:activeKey="activeGuideTab" class="guide-tabs">
        <a-tab-pane key="mcp" tab="MCP 客户端配置">
          <div class="snippet-header">
            <span class="cell-sub">适用于 Cursor、Claude Desktop 及所有支持 Streamable HTTP 的 MCP 客户端。</span>
            <a-button size="small" type="primary" ghost @click="copyText(mcpConfigSnippet, '已复制 MCP 配置')">
              一键复制
            </a-button>
          </div>
          <pre class="code-block"><code>{{ mcpConfigSnippet }}</code></pre>
        </a-tab-pane>

        <a-tab-pane key="rest" tab="REST API 调用示例">
          <div class="snippet-header">
            <span class="cell-sub">支持 <code>X-API-Key</code> 与 <code>Authorization: Bearer</code> 两种认证头。</span>
            <a-button size="small" type="primary" ghost @click="copyText(curlSnippet, '已复制 curl 示例')">
              一键复制
            </a-button>
          </div>
          <pre class="code-block"><code>{{ curlSnippet }}</code></pre>
        </a-tab-pane>

        <a-tab-pane key="security" tab="安全与幂等说明">
          <a-descriptions bordered :column="1" size="small">
            <a-descriptions-item label="认证方式">
              支持两种请求头：<code>X-API-Key: &lt;YOUR_API_KEY&gt;</code> 或
              <code>Authorization: Bearer &lt;YOUR_API_KEY&gt;</code>。请勿在前端公开代码或代码仓库中明文提交密钥。
            </a-descriptions-item>
            <a-descriptions-item label="角色权限复用">
              API Key 严格继承所绑定企业成员的角色权限：绑定 <code>org_admin</code> 时可执行读写、生成与发布操作；绑定
              <code>org_user</code> 时仅允许只读查询。建议按业务场景为只读分析任务分配只读成员密钥。
            </a-descriptions-item>
            <a-descriptions-item label="幂等与防重发">
              对文章创建、发布等写操作，建议在请求头携带唯一 <code>Idempotency-Key: &lt;uuid&gt;</code>。服务端会基于幂等键拦截超时重试产生的重复请求，避免重复扣费或重复发布。
            </a-descriptions-item>
            <a-descriptions-item label="MCP 模块隔离">
              可通过上方模块筛选生成 <code>/mcp/v1?modules=knowledge,articles</code> 格式地址，按需暴露工具集，缩小 AI 客户端的调用范围。
            </a-descriptions-item>
          </a-descriptions>
        </a-tab-pane>
      </a-tabs>
    </a-card>

    <a-modal
      v-model:open="createOpen"
      title="创建 API Key"
      ok-text="创建"
      cancel-text="取消"
      :confirm-loading="creating"
      @ok="createKey"
    >
      <a-form layout="vertical">
        <a-form-item label="密钥名称" required>
          <a-input
            v-model:value="draft.name"
            :maxlength="100"
            show-count
            placeholder="例如：Cursor 内容助手 / CI 同步脚本"
          />
        </a-form-item>
        <a-form-item label="绑定成员" required>
          <a-select
            v-model:value="draft.user_id"
            :loading="membersLoading"
            placeholder="选择密钥归属成员"
          >
            <a-select-option v-for="m in memberOptions" :key="m.id" :value="m.id">
              <div class="member-option">
                <span>{{ m.displayName }}</span>
                <span v-if="m.email" class="cell-sub">{{ m.email }}</span>
                <a-tag :color="roleTagColor(m.role)" :bordered="false">{{ roleLabel(m.role) }}</a-tag>
              </div>
            </a-select-option>
          </a-select>
          <div class="field-tip">密钥将复用所选成员的企业角色权限，默认绑定当前登录账号。</div>
        </a-form-item>
        <a-form-item label="有效期">
          <a-select v-model:value="draft.expires_in_days" :options="expiryOptions" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal
      v-model:open="revealOpen"
      title="API Key 已创建"
      :footer="null"
      :closable="false"
      :mask-closable="false"
    >
      <a-alert
        type="warning"
        show-icon
        message="请立即复制保存完整密钥，关闭弹窗后将无法再次查看"
        description="系统仅保存密钥哈希值。若密钥遗失，请吊销旧密钥并重新创建。"
      />
      <div class="reveal-key-box">
        <code class="reveal-key-text">{{ createdPlainKey }}</code>
      </div>
      <div class="reveal-actions">
        <a-button @click="copyText(createdPlainKey, '已复制 API Key')">一键复制</a-button>
        <a-button type="primary" @click="closeReveal">我已保存</a-button>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { apiKeysApi, type PortalAPIKey } from '@/api/apiKeys'
import { membersApi, type PortalMember } from '@/api/members'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/dateTime'

interface MemberOption {
  id: number
  displayName: string
  email: string
  role: string
}

const authStore = useAuthStore()

const keys = ref<PortalAPIKey[]>([])
const loading = ref(false)
const busyIds = ref<number[]>([])

const members = ref<PortalMember[]>([])
const membersLoading = ref(false)

const createOpen = ref(false)
const creating = ref(false)
const draft = reactive<{ name: string; user_id?: number; expires_in_days: number }>({
  name: '',
  user_id: undefined,
  expires_in_days: 0,
})

const revealOpen = ref(false)
const createdPlainKey = ref('')

const activeGuideTab = ref('mcp')
const selectedModules = ref<string[]>([])

const columns = [
  { title: '名称', key: 'name', width: 180 },
  { title: '密钥前缀', key: 'prefix', width: 150 },
  { title: '绑定成员', key: 'member', width: 220 },
  { title: '状态', key: 'status', width: 100 },
  { title: '最后使用', key: 'lastUsed', width: 180 },
  { title: '有效期', key: 'expiresAt', width: 170 },
  { title: '创建时间', key: 'createdAt', width: 170 },
  { title: '操作', key: 'actions', width: 90, fixed: 'right' as const },
]

const expiryOptions = [
  { label: '永不过期', value: 0 },
  { label: '30 天', value: 30 },
  { label: '90 天', value: 90 },
  { label: '180 天', value: 180 },
  { label: '365 天', value: 365 },
]

const moduleOptions = [
  { label: 'workspace（工作台）', value: 'workspace' },
  { label: 'knowledge（知识库）', value: 'knowledge' },
  { label: 'articles（文章创作）', value: 'articles' },
  { label: 'gallery（图片素材）', value: 'gallery' },
  { label: 'publish（内容发布）', value: 'publish' },
  { label: 'sites（官网与获客）', value: 'sites' },
  { label: 'metric（效果监测）', value: 'metric' },
]

const origin = typeof window !== 'undefined' ? window.location.origin : ''
const restBase = computed(() => `${origin}/api/v1/portal`)
const mcpEndpoint = computed(() => {
  const base = `${origin}/mcp/v1`
  if (selectedModules.value.length === 0) return base
  return `${base}?modules=${selectedModules.value.join(',')}`
})

const mcpConfigSnippet = computed(() =>
  JSON.stringify(
    {
      mcpServers: {
        'geo-portal': {
          url: mcpEndpoint.value,
          headers: {
            Authorization: 'Bearer <YOUR_API_KEY>',
          },
        },
      },
    },
    null,
    2,
  ),
)

const curlSnippet = computed(() => [
  '# 1. 使用 X-API-Key 查询文章列表',
  `curl -s "${restBase.value}/articles?page=1&page_size=10" \\`,
  '  -H "X-API-Key: <YOUR_API_KEY>"',
  '',
  '# 2. 使用 Bearer Token + Idempotency-Key 执行写操作（防重发）',
  `curl -s -X POST "${restBase.value}/articles" \\`,
  '  -H "Authorization: Bearer <YOUR_API_KEY>" \\',
  '  -H "Content-Type: application/json" \\',
  '  -H "Idempotency-Key: 550e8400-e29b-41d4-a716-446655440000" \\',
  '  -d \'{"title":"示例文章","content":"正文内容"}\'',
].join('\n'))

const memberOptions = computed<MemberOption[]>(() => {
  const list: MemberOption[] = []
  const seen = new Set<number>()
  if (authStore.user?.id) {
    seen.add(authStore.user.id)
    list.push({
      id: authStore.user.id,
      displayName: authStore.user.display_name || authStore.user.username || authStore.user.email || '当前账号',
      email: authStore.user.email || '',
      role: authStore.user.role || 'org_admin',
    })
  }
  for (const m of members.value) {
    if (seen.has(m.id)) continue
    if (m.status !== 1) continue
    seen.add(m.id)
    list.push({
      id: m.id,
      displayName: m.display_name || m.username || m.email || `成员 #${m.id}`,
      email: m.email || '',
      role: m.role || 'org_user',
    })
  }
  return list
})

function errText(err: unknown, fallback: string): string {
  return (err as { response?: { data?: { error?: string } } })?.response?.data?.error || fallback
}

const fmtTime = (value?: string | null) => formatDateTime(value)

function roleLabel(role?: string): string {
  return role === 'org_admin' ? '管理员' : '只读成员'
}

function roleTagColor(role?: string): string {
  return role === 'org_admin' ? 'purple' : 'blue'
}

function isExpired(record: PortalAPIKey): boolean {
  if (!record.expires_at) return false
  const ts = Date.parse(record.expires_at)
  return !Number.isNaN(ts) && ts <= Date.now()
}

function statusMeta(record: PortalAPIKey): { label: string; color: string } {
  if (record.status !== 1) return { label: '已吊销', color: 'default' }
  if (isExpired(record)) return { label: '已过期', color: 'orange' }
  return { label: '启用', color: 'green' }
}

async function copyText(text: string, successMsg = '已复制到剪贴板') {
  if (!text) return
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
    } else {
      const textarea = document.createElement('textarea')
      textarea.value = text
      textarea.style.position = 'fixed'
      textarea.style.opacity = '0'
      document.body.appendChild(textarea)
      textarea.select()
      document.execCommand('copy')
      document.body.removeChild(textarea)
    }
    message.success(successMsg)
  } catch {
    message.error('复制失败，请手动选中文本复制')
  }
}

async function loadKeys() {
  loading.value = true
  try {
    const { data } = await apiKeysApi.list()
    keys.value = data.items || []
  } catch (err) {
    message.error(errText(err, 'API Key 列表加载失败'))
  } finally {
    loading.value = false
  }
}

async function loadMembers() {
  membersLoading.value = true
  try {
    const { data } = await membersApi.list()
    members.value = data.items || []
  } catch {
    // 成员列表加载失败时不阻塞当前管理员创建自己的 API Key
  } finally {
    membersLoading.value = false
  }
}

function openCreate() {
  draft.name = ''
  draft.user_id = authStore.user?.id
  draft.expires_in_days = 0
  createOpen.value = true
  if (members.value.length === 0) {
    loadMembers()
  }
}

async function createKey() {
  const name = draft.name.trim()
  if (!name) {
    message.warning('请填写密钥名称')
    return
  }
  creating.value = true
  try {
    const { data } = await apiKeysApi.create({
      name,
      user_id: draft.user_id,
      expires_in_days: draft.expires_in_days > 0 ? draft.expires_in_days : undefined,
    })
    createOpen.value = false
    createdPlainKey.value = data.key
    revealOpen.value = true
    message.success('API Key 已创建')
    await loadKeys()
  } catch (err) {
    message.error(errText(err, '创建 API Key 失败'))
  } finally {
    creating.value = false
  }
}

function closeReveal() {
  revealOpen.value = false
  createdPlainKey.value = ''
}

async function revokeKey(record: PortalAPIKey) {
  busyIds.value.push(record.id)
  try {
    await apiKeysApi.revoke(record.id)
    message.success('API Key 已吊销')
    await loadKeys()
  } catch (err) {
    message.error(errText(err, '吊销失败'))
  } finally {
    busyIds.value = busyIds.value.filter((id) => id !== record.id)
  }
}

onMounted(() => {
  loadKeys()
  loadMembers()
})
</script>

<style scoped>
.section-card + .section-card { margin-top: 20px; }
.apikey-toolbar { display: flex; align-items: flex-start; justify-content: space-between; gap: 24px; margin-bottom: 20px; }
.apikey-toolbar :deep(.ant-alert) { flex: 1; }
.key-prefix { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; padding: 2px 6px; border-radius: 4px; background: var(--g-primary-bg); color: var(--g-text-1); }
.member-cell { display: flex; flex-direction: column; gap: 2px; }
.member-main { display: inline-flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.member-option { display: inline-flex; align-items: center; gap: 8px; }
.cell-sub { color: var(--g-text-3); font-size: 12px; }
.field-tip { color: var(--g-text-3); font-size: 12px; margin-top: 6px; }
.endpoint-box { display: flex; flex-direction: column; gap: 10px; padding: 14px 16px; border-radius: var(--g-radius-md); border: 1px solid var(--g-tone-border); background: var(--g-bg-subtle, rgba(15, 23, 42, 0.02)); margin-bottom: 18px; }
.endpoint-row { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.endpoint-label { width: 112px; font-weight: 600; color: var(--g-text-2); font-size: 13px; }
.endpoint-url { flex: 1; min-width: 220px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 13px; word-break: break-all; color: var(--g-text-1); }
.module-filter { margin-bottom: 16px; }
.module-filter-head { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
.module-filter-title { font-weight: 600; color: var(--g-text-1); font-size: 13px; }
.guide-tabs { margin-top: 4px; }
.snippet-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 10px; flex-wrap: wrap; }
.code-block { margin: 0; padding: 14px 16px; border-radius: var(--g-radius-md); background: #0f172a; color: #e2e8f0; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12.5px; line-height: 1.6; overflow-x: auto; user-select: all; }
.reveal-key-box { margin-top: 16px; padding: 14px 16px; border-radius: var(--g-radius-md); border: 1px solid var(--g-tone-border); background: var(--g-bg-subtle, rgba(15, 23, 42, 0.03)); }
.reveal-key-text { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 13px; font-weight: 600; word-break: break-all; user-select: all; color: var(--g-text-1); }
.reveal-actions { display: flex; justify-content: flex-end; gap: 10px; margin-top: 20px; }
@media (max-width: 720px) { .apikey-toolbar { flex-direction: column; } }
</style>
