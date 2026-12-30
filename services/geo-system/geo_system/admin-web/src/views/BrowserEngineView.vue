<template>
  <div class="be-page">
    <PageHeader title="浏览器引擎" eyebrow="运维监控">
      <template #subtitle>
        测评与自媒体的浏览器操作由独立 Python 服务(geo-pybrowser)执行;子进程不健康时自动回落内置 Go,不会让任务失败。
        本页查看运行状态、并按需切换由谁来执行。
      </template>
      <template #actions>
        <span class="be-poll">每 3 秒自动刷新</span>
        <a-button :loading="loading" @click="loadStats">
          <template #icon><ReloadOutlined /></template>
          刷新
        </a-button>
      </template>
    </PageHeader>

    <!-- 运行状态总览 -->
    <div class="be-hero" :class="heroClass">
      <span class="be-hero__dot" />
      <div class="be-hero__text">
        <strong>{{ heroTitle }}</strong>
        <span class="be-hero__sub">{{ heroSub }}</span>
      </div>
      <StatusTag v-if="stats" :tone="driverTone" :text="driverLabel" dot />
    </div>

    <!-- ① 引擎切换(主操作区,置前) -->
    <SectionCard title="引擎切换" class="be-card" featured>
      <template #actions><span class="be-card__hint">保存后约 5 秒内热生效,无需重启</span></template>

      <a-alert
        v-if="isNode"
        type="info"
        show-icon
        message="引擎策略由中心统一管控"
        description="独立节点只读引擎配置,不能在此修改;如需调整请在中心超管后台操作。"
        class="be-mb"
      />

      <a-spin :spinning="flagsLoading">
        <!-- 默认引擎:两个主开关,最常用,做大做清晰 -->
        <div class="be-defaults">
          <div class="be-default" v-for="d in defaultDefs" :key="d.key">
            <div class="be-default__label">
              <div class="be-default__title">{{ d.title }}</div>
              <div class="be-default__hint">{{ d.hint }}</div>
            </div>
            <a-radio-group v-model:value="model[d.key]" :disabled="isNode" button-style="solid" size="large">
              <a-radio-button value="python">Python(推荐)</a-radio-button>
              <a-radio-button value="go">Go(内置回落)</a-radio-button>
            </a-radio-group>
          </div>

          <div class="be-default">
            <div class="be-default__label">
              <div class="be-default__title">测评影子双跑</div>
              <div class="be-default__hint">同一问题用相反引擎再静默跑一次,只采集差异日志;不计费、不落库、不影响结果。仅供对比调试。</div>
            </div>
            <a-switch :checked="shadowOn" :disabled="isNode" checked-children="开" un-checked-children="关" @change="onShadowChange" />
          </div>
        </div>

        <!-- 精细覆盖:高级、选填,默认折叠收纳,保证主区清爽 -->
        <a-collapse v-model:activeKey="advancedKey" ghost class="be-advanced">
          <a-collapse-panel key="adv" header="精细覆盖(按企业 / 平台单独指定引擎 · 选填)">
            <a-alert
              type="info"
              show-icon
              class="be-mb"
              message="优先级:企业 × 平台 > 企业 > 平台 > 上方默认引擎"
              description="不配任何覆盖时,全部按上方「默认引擎」执行。需要给个别企业或平台单独灰度时才在这里加规则。"
            />
            <div v-for="def in overrideDefs" :key="def.key" class="be-override">
              <div class="be-override__head">
                <span class="be-override__title">{{ def.title }}</span>
                <span class="be-override__hint">{{ def.hint }}</span>
              </div>
              <div class="be-ov-rows">
                <div v-for="(row, i) in rows[def.key]" :key="i" class="be-ov-row">
                  <!-- 企业(tenant / tenantPlatform 维度):远程搜索下拉 -->
                  <a-select
                    v-if="def.scope !== 'platform'"
                    v-model:value="row.tenant"
                    class="be-ov-org"
                    show-search
                    placeholder="选择企业"
                    :disabled="isNode"
                    :options="orgOptions"
                    :filter-option="false"
                    :default-active-first-option="false"
                    @search="onOrgSearch"
                    @change="syncRows(def)"
                  />
                  <!-- 平台(platform / tenantPlatform 维度):中文名下拉 -->
                  <a-select
                    v-if="def.scope !== 'tenant'"
                    v-model:value="row.platform"
                    class="be-ov-plat"
                    show-search
                    placeholder="选择平台"
                    option-filter-prop="label"
                    :disabled="isNode"
                    :options="platformOptions(def.action)"
                    @change="syncRows(def)"
                  />
                  <a-radio-group v-model:value="row.engine" :disabled="isNode" size="small" button-style="solid" @change="syncRows(def)">
                    <a-radio-button value="python">Python</a-radio-button>
                    <a-radio-button value="go">Go</a-radio-button>
                  </a-radio-group>
                  <a-button type="text" danger size="small" :disabled="isNode" @click="removeRow(def, i)">
                    <template #icon><DeleteOutlined /></template>
                  </a-button>
                </div>
                <div class="be-ov-foot">
                  <a-button type="dashed" size="small" :disabled="isNode" @click="addRow(def)">
                    <template #icon><PlusOutlined /></template>
                    添加覆盖
                  </a-button>
                  <span v-if="!rows[def.key]?.length" class="be-ov-empty">未配置,走上方默认引擎</span>
                </div>
              </div>
            </div>
          </a-collapse-panel>
        </a-collapse>
      </a-spin>
    </SectionCard>

    <!-- ② 运行监控:常驻池 + Chromium -->
    <SectionCard title="常驻浏览器池" class="be-card">
      <a-alert
        v-if="stats && !stats.enabled"
        type="info"
        show-icon
        message="未启用 geo-pybrowser"
        description="config pybrowser.enabled = false。所有浏览器操作走内置 Go 引擎,本页仅作占位。启用后子进程拉起,池信息在此实时显示。"
      />
      <a-alert
        v-else-if="stats && stats.enabled && !stats.healthy"
        type="warning"
        show-icon
        message="子进程不健康,引擎已自动回落 Go"
        :description="stats.pool_error || '子进程 /healthz 探测失败;supervisor 退避重启中。期间选 Python 的任务一律回落 Go,不会失败。'"
      />
      <template v-else-if="pool">
        <div class="be-stats-grid">
          <StatCard label="池状态" :value="pool.available ? '就绪' : '不可用'" tone="mint" />
          <StatCard label="常驻浏览器" :value="pool.slot_count" :suffix="`/ ${pool.max_slots}`" sub="个" tone="sky" />
          <StatCard label="活跃上下文" :value="pool.context_count" :suffix="`/ ${pool.max_total_contexts}`" sub="个" tone="violet" />
          <StatCard label="浏览器驱动" :value="driverName" sub="driver" tone="amber" />
        </div>
        <a-table
          v-if="pool.slots.length"
          class="be-slot-table"
          size="small"
          :data-source="pool.slots"
          :columns="slotColumns"
          :pagination="false"
          row-key="id"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'state'">
              <StatusTag :tone="slotTone(record.state)" :text="slotLabel(record.state)" dot />
            </template>
          </template>
        </a-table>
        <a-empty v-else description="暂无常驻浏览器(懒启动:首个任务时拉起)" />
      </template>
      <a-skeleton v-else active :paragraph="{ rows: 2 }" />
    </SectionCard>

    <SectionCard title="Chromium 浏览器" class="be-card">
      <a-descriptions v-if="stats && stats.chromium" :column="1" size="small" bordered>
        <a-descriptions-item label="二进制路径">
          <code class="be-mono">{{ stats.chromium.chromium_path || '(playwright 默认)' }}</code>
        </a-descriptions-item>
        <a-descriptions-item label="池可用">
          <StatusTag :tone="stats.chromium.pool_available ? 'success' : 'neutral'" :text="stats.chromium.pool_available ? '是' : '否'" />
        </a-descriptions-item>
      </a-descriptions>
      <a-empty v-else description="子进程未就绪,无 Chromium 信息" :image="simpleEmpty" />
    </SectionCard>

    <!-- 保存条 -->
    <a-affix v-if="!isNode" :offset-bottom="16">
      <div v-if="dirtyKeys.length" class="be-savebar">
        <span class="be-savebar__count">{{ dirtyKeys.length }} 项未保存</span>
        <a-space>
          <a-button @click="reset">重置</a-button>
          <a-button type="primary" :loading="saving" @click="save">保存</a-button>
        </a-space>
      </div>
    </a-affix>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { Empty, Modal, message } from 'ant-design-vue'
import { ReloadOutlined, PlusOutlined, DeleteOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import StatCard from '@/components/StatCard.vue'
import StatusTag from '@/components/StatusTag.vue'
import SectionCard from '@/components/SectionCard.vue'
import { useServerStore } from '@/stores/server'
import { browserApi, ENGINE_KEYS, type PyBrowserStats } from '@/api/browser'
import { orgsApi } from '@/api/orgs'
import { adminMetricApi } from '@/api/metric'

const simpleEmpty = Empty.PRESENTED_IMAGE_SIMPLE

const server = useServerStore()
const isNode = computed(() => server.isNode)

// ── 池/子进程状态(3s 轮询)──────────────────────────────
const loading = ref(false)
const stats = ref<PyBrowserStats | null>(null)
const pool = computed(() => stats.value?.pool ?? null)
let timer: number | undefined

async function loadStats() {
  loading.value = true
  try {
    const { data } = await browserApi.stats()
    stats.value = data
  } catch {
    // client.ts 拦截器已统一 message.error;此处保留旧值避免闪烁
  } finally {
    loading.value = false
  }
}

const heroClass = computed(() => {
  const s = stats.value
  if (!s || !s.enabled) return 'be-hero--neutral'
  return s.healthy ? 'be-hero--ok' : 'be-hero--warn'
})
const heroTitle = computed(() => {
  const s = stats.value
  if (!s) return '加载中…'
  if (!s.enabled) return '未启用(走内置 Go 引擎)'
  return s.healthy ? 'geo-pybrowser 健康' : '子进程不健康(已回落 Go)'
})
const heroSub = computed(() => {
  const s = stats.value
  if (!s || !s.enabled) return 'config: pybrowser.enabled = false'
  return s.healthy ? '子进程已就绪,可承接 Python 引擎任务' : 'supervisor 退避重启中,期间任务回落 Go 不失败'
})
const driverName = computed(() => pool.value?.driver || stats.value?.pool?.driver || '—')
const driverLabel = computed(() => `驱动 ${driverName.value}`)
const driverTone = computed<'success' | 'neutral'>(() => (pool.value?.available ? 'success' : 'neutral'))

const slotColumns = [
  { title: 'Slot', dataIndex: 'id', key: 'id', width: 100 },
  { title: '状态', dataIndex: 'state', key: 'state', width: 140 },
  { title: '上下文数', dataIndex: 'contexts', key: 'contexts' },
]
function slotTone(state: string): 'success' | 'warning' | 'danger' | 'neutral' {
  if (state === 'ready') return 'success'
  if (state === 'launching' || state === 'draining') return 'warning'
  if (state === 'dead') return 'danger'
  return 'neutral'
}
// 子进程状态中文化(读起来一目了然)。
function slotLabel(state: string): string {
  switch (state) {
    case 'ready': return '就绪'
    case 'launching': return '启动中'
    case 'draining': return '排空中'
    case 'dead': return '已停止'
    default: return state
  }
}

// ── 引擎 flag(load once + 保存)──────────────────────────
const flagsLoading = ref(false)
const saving = ref(false)
const model = reactive<Record<string, string>>({})
const original = reactive<Record<string, string>>({})

// 默认引擎:两个主开关(测评 / 自媒体),最常用,置于主区。
const defaultDefs = [
  { key: ENGINE_KEYS.metricDefault, title: '测评默认引擎', hint: 'AI 测评询问默认用哪个执行器跑浏览器' },
  { key: ENGINE_KEYS.selfmediaDefault, title: '自媒体默认引擎', hint: '自媒体发文默认用哪个执行器跑浏览器' },
]

// ── 精细覆盖:下拉式行编辑器(不再手敲 JSON) ───────────────────────────────────────────────
// 后端存储仍是 JSON map 字符串(model[key] 作 dirty 追踪 + save 真源,后端校验不变);
// UI 用 rows[key] 行数组承载,load 时 JSON→rows(hydrateRows),任一行编辑后 rows→JSON 写回
// model[key](syncRows)。这样既给用户下拉式便捷配置,又不动后端单 key/JSON 校验契约。
type OvScope = 'platform' | 'tenant' | 'tenantPlatform'
type OvAction = 'metric' | 'selfmedia'
interface OverrideDef {
  key: string
  action: OvAction
  scope: OvScope
  title: string
  hint: string
}
const overrideDefs: OverrideDef[] = [
  { key: ENGINE_KEYS.metricPlatform, action: 'metric', scope: 'platform', title: '测评 · 平台覆盖', hint: '指定某测评平台用哪个引擎' },
  { key: ENGINE_KEYS.selfmediaPlatform, action: 'selfmedia', scope: 'platform', title: '自媒体 · 平台覆盖', hint: '指定某自媒体平台用哪个引擎' },
  { key: ENGINE_KEYS.metricTenant, action: 'metric', scope: 'tenant', title: '测评 · 企业覆盖', hint: '指定某企业的测评用哪个引擎(灰度白名单)' },
  { key: ENGINE_KEYS.selfmediaTenant, action: 'selfmedia', scope: 'tenant', title: '自媒体 · 企业覆盖', hint: '指定某企业的自媒体用哪个引擎' },
  { key: ENGINE_KEYS.metricTenantPlatform, action: 'metric', scope: 'tenantPlatform', title: '测评 · 企业 × 平台覆盖', hint: '最细粒度:某企业的某测评平台' },
  { key: ENGINE_KEYS.selfmediaTenantPlatform, action: 'selfmedia', scope: 'tenantPlatform', title: '自媒体 · 企业 × 平台覆盖', hint: '最细粒度:某企业的某自媒体平台' },
]

const advancedKey = ref<string[]>([]) // 精细覆盖默认折叠;有历史覆盖时 loadFlags 自动展开

interface OvRow {
  tenant?: number // 企业 ID(undefined = 未选)
  platform?: string // 平台 code(undefined = 未选)
  engine: string // go | python
}
const rows = reactive<Record<string, OvRow[]>>({})

// 平台下拉源:测评走动态规则表(/admin/metric/rules),自媒体走静态 spec(/sys/selfmedia-platforms)。
const metricPlatformOptions = ref<{ value: string; label: string }[]>([])
const selfmediaPlatformOptions = ref<{ value: string; label: string }[]>([])
function platformOptions(action: OvAction) {
  return action === 'metric' ? metricPlatformOptions.value : selfmediaPlatformOptions.value
}
async function loadPlatforms() {
  try {
    const { data } = await browserApi.selfmediaPlatforms()
    selfmediaPlatformOptions.value = (data.items || []).map((p) => ({ value: p.code, label: p.name }))
  } catch {
    // 拦截器已提示
  }
  try {
    const { data } = await adminMetricApi.listRules()
    const seen = new Set<string>()
    const opts: { value: string; label: string }[] = []
    for (const r of data.items || []) {
      if (!r.platform_code || seen.has(r.platform_code)) continue
      seen.add(r.platform_code)
      opts.push({ value: r.platform_code, label: r.platform_name || r.platform_code })
    }
    metricPlatformOptions.value = opts
  } catch {
    // 拦截器已提示
  }
}

// 企业下拉:远程搜索 + 已选 ID→名称缓存(让回显的历史覆盖显示企业名而非裸 ID)。
const orgSearchResults = ref<{ value: number; label: string }[]>([])
const orgCache = reactive<Record<number, string>>({})
let orgSearchTimer: ReturnType<typeof setTimeout> | null = null
const orgOptions = computed(() => {
  const map = new Map<number, string>()
  for (const o of orgSearchResults.value) map.set(o.value, o.label)
  // 已选企业可能不在当前搜索结果里,补上其缓存 label,避免下拉只显示裸 ID
  for (const def of overrideDefs) {
    if (def.scope === 'platform') continue
    for (const row of rows[def.key] || []) {
      const t = row.tenant
      if (t != null && !map.has(t)) map.set(t, orgCache[t] || `#${t}`)
    }
  }
  return Array.from(map, ([value, label]) => ({ value, label }))
})
function onOrgSearch(kw: string) {
  if (orgSearchTimer) clearTimeout(orgSearchTimer)
  orgSearchTimer = setTimeout(async () => {
    try {
      const { data } = await orgsApi.list({ keyword: kw.trim(), page_size: 20 })
      orgSearchResults.value = (data.items || []).map((o) => {
        const label = `${o.display_name || o.name} (#${o.id})`
        orgCache[o.id] = label
        return { value: o.id, label }
      })
    } catch {
      // 拦截器已提示
    }
  }, 300)
}
async function resolveOrgNames(ids: number[]) {
  for (const id of ids) {
    if (orgCache[id]) continue
    try {
      const { data } = await orgsApi.get(id)
      orgCache[id] = `${data.display_name || data.name} (#${id})`
    } catch {
      orgCache[id] = `#${id}` // 企业可能已删,退回裸 ID
    }
  }
}

function parseMap(raw: string): Record<string, string> {
  const s = (raw || '').trim()
  if (!s || s === '{}') return {}
  try {
    const o = JSON.parse(s)
    return o && typeof o === 'object' && !Array.isArray(o) ? (o as Record<string, string>) : {}
  } catch {
    return {}
  }
}
// JSON(model[key]) → rows[key]。loadFlags / reset 后调用。
function hydrateRows() {
  const tenantIds: number[] = []
  let hasAny = false
  for (const def of overrideDefs) {
    const m = parseMap(model[def.key] || '')
    const list: OvRow[] = []
    for (const [k, v] of Object.entries(m)) {
      const engine = v === 'python' ? 'python' : 'go'
      if (def.scope === 'platform') {
        list.push({ platform: k, engine })
      } else if (def.scope === 'tenant') {
        const tid = Number(k)
        const ok = Number.isFinite(tid)
        list.push({ tenant: ok ? tid : undefined, engine })
        if (ok) tenantIds.push(tid)
      } else {
        const idx = k.indexOf(':')
        const tid = Number(idx >= 0 ? k.slice(0, idx) : k)
        const ok = Number.isFinite(tid)
        list.push({ tenant: ok ? tid : undefined, platform: idx >= 0 ? k.slice(idx + 1) : '', engine })
        if (ok) tenantIds.push(tid)
      }
    }
    if (list.length) hasAny = true
    rows[def.key] = list
  }
  if (tenantIds.length) void resolveOrgNames([...new Set(tenantIds)])
  // 有历史覆盖就自动展开「精细覆盖」,让用户一眼看到;否则保持折叠让主区清爽。
  if (hasAny && !advancedKey.value.includes('adv')) advancedKey.value = ['adv']
}
// rows[key] → JSON 写回 model[key](规范化;不完整行跳过)。任一行编辑触发。
function syncRows(def: OverrideDef) {
  const m: Record<string, string> = {}
  for (const row of rows[def.key] || []) {
    const engine = row.engine === 'python' ? 'python' : 'go'
    if (def.scope === 'platform') {
      if (row.platform) m[row.platform] = engine
    } else if (def.scope === 'tenant') {
      if (row.tenant != null) m[String(row.tenant)] = engine
    } else if (row.tenant != null && row.platform) {
      m[`${row.tenant}:${row.platform}`] = engine
    }
  }
  // 空 map 写成 "{}"(与后端默认值一致,dirty 追踪据此判断是否真变更)
  model[def.key] = Object.keys(m).length ? JSON.stringify(m) : '{}'
}
function addRow(def: OverrideDef) {
  ;(rows[def.key] ||= []).push({ engine: 'python' })
}
function removeRow(def: OverrideDef, i: number) {
  rows[def.key]?.splice(i, 1)
  syncRows(def)
}

const shadowOn = computed(() => model[ENGINE_KEYS.metricShadow] === 'true')
function onShadowChange(checked: boolean | string | number) {
  model[ENGINE_KEYS.metricShadow] = checked ? 'true' : 'false'
}

async function loadFlags() {
  flagsLoading.value = true
  try {
    const { data } = await browserApi.getFlags()
    for (const [k, v] of Object.entries(data.items || {})) {
      model[k] = v ?? ''
      original[k] = v ?? ''
    }
    hydrateRows()
  } catch {
    // 拦截器已提示
  } finally {
    flagsLoading.value = false
  }
}

const dirtyKeys = computed(() => Object.keys(model).filter((k) => model[k] !== original[k]))

function reset() {
  for (const k of Object.keys(model)) model[k] = original[k]
  hydrateRows()
}

async function doSave() {
  saving.value = true
  try {
    for (const k of dirtyKeys.value) {
      const { data } = await browserApi.setFlag(k, (model[k] || '').trim())
      original[k] = data.value
      model[k] = data.value
    }
    message.success('已保存,引擎路由 5 秒内热生效')
  } catch {
    // 拦截器提示;保留 model 让用户重试
  } finally {
    saving.value = false
  }
}

function save() {
  // 切到 go 二次确认(把浏览器操作从默认 Python 改回内置 Go 执行器)
  const turningGo =
    (model[ENGINE_KEYS.metricDefault] === 'go' && original[ENGINE_KEYS.metricDefault] !== 'go') ||
    (model[ENGINE_KEYS.selfmediaDefault] === 'go' && original[ENGINE_KEYS.selfmediaDefault] !== 'go')
  if (turningGo) {
    Modal.confirm({
      title: '把默认引擎切回 Go?',
      content: 'Go 是内置熔断回落引擎,能力弱于 Python(geo-pybrowser)。仅在 Python 异常需临时兜底时才这么做;Python 子进程不健康时本就会自动回落,无需手动切。确认继续?',
      okText: '确认切换',
      cancelText: '取消',
      onOk: doSave,
    })
    return
  }
  void doSave()
}

onMounted(async () => {
  await server.load()
  await Promise.all([loadStats(), loadFlags(), loadPlatforms()])
  onOrgSearch('') // 预载一批企业,企业下拉一打开就有候选
  timer = window.setInterval(loadStats, 3000)
})
onBeforeUnmount(() => {
  if (timer) window.clearInterval(timer)
  if (orgSearchTimer) clearTimeout(orgSearchTimer)
})
</script>

<style scoped>
.be-page {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-4);
}
.be-poll {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.be-hero {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
  padding: var(--g-space-4) var(--g-space-5);
  border-radius: var(--g-radius-2xl);
  background: var(--g-bg-card);
  border: 1px solid var(--g-border);
  box-shadow: var(--g-shadow-sm);
}
.be-hero__dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--g-text-3);
}
.be-hero--ok {
  border-color: var(--g-success);
}
.be-hero--ok .be-hero__dot {
  background: var(--g-success);
}
.be-hero--warn {
  border-color: var(--g-warning);
}
.be-hero--warn .be-hero__dot {
  background: var(--g-warning);
}
.be-hero__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-right: auto;
}
.be-hero__sub {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.be-card {
  border-radius: var(--g-radius-xl);
}
.be-card__hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.be-mb {
  margin-bottom: var(--g-space-4);
}

/* 默认引擎:行式大开关,清晰可扫读 */
.be-defaults {
  display: flex;
  flex-direction: column;
}
.be-default {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--g-space-4);
  flex-wrap: wrap;
  padding: var(--g-space-3) 0;
  border-bottom: 1px dashed var(--g-border-light, #eef0f4);
}
.be-default:last-child {
  border-bottom: none;
}
.be-default__label {
  min-width: 0;
}
.be-default__title {
  font-size: var(--g-fs-md, 15px);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
}
.be-default__hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 2px;
  max-width: 560px;
}

/* 精细覆盖:折叠收纳的高级区 */
.be-advanced {
  margin-top: var(--g-space-3);
  border-top: 1px solid var(--g-border-light, #eef0f4);
}
.be-override {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: var(--g-space-3) 0;
}
.be-override__head {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
}
.be-override__title {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
}
.be-override__hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.be-ov-rows {
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-items: flex-start;
}
.be-ov-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.be-ov-org {
  width: 260px;
}
.be-ov-plat {
  width: 200px;
}
.be-ov-foot {
  display: flex;
  align-items: center;
  gap: 10px;
}
.be-ov-empty {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}

/* 监控 */
.be-stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--g-space-3);
  margin-bottom: var(--g-space-4);
}
.be-slot-table {
  margin-top: var(--g-space-2);
}
.be-mono {
  font-family: var(--g-font-mono, monospace);
  font-size: var(--g-fs-xs);
  word-break: break-all;
}
.be-savebar {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--g-space-4);
  padding: var(--g-space-3) var(--g-space-5);
  border-radius: var(--g-radius-xl);
  background: var(--g-bg-card);
  border: 1px solid var(--g-border);
  box-shadow: var(--g-shadow-lg);
}
.be-savebar__count {
  font-size: var(--g-fs-sm);
  color: var(--g-warning);
  font-weight: var(--g-fw-medium);
  margin-right: auto;
}
</style>
