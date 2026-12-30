<!--
  WechatPushRules — 微信公众号「业务通知推送规则」配置(以本号为单位)。

  白痴化设计:
   · 模板用【下拉选择】(拉取微信已申请模板,显示标题);非认证号/拉取失败时回落手填 template_id。
   · 通知文字用【自定义内容】弹窗:每个字段一行大白话标签 + 预填默认 + 变量标签一键插入 +
     右侧「微信通知所见即所得实时预览」+ 一键恢复默认。不写 JSON、不记语法。
   · 完全不动也能用:留空=用系统内置默认文案。
-->
<template>
  <div class="pr">
    <a-alert
      type="info"
      show-icon
      class="pr__notice"
      message="勾选要推送给客户的通知,选好模板即可生效。想改文字?点「自定义内容」边改边看预览,所见即所得。"
    />

    <div class="pr__bar">
      <a-button :loading="loadingTpl" @click="loadTemplates">刷新模板列表</a-button>
      <span v-if="templatesLoaded && templates.length" class="pr__ok">已加载 {{ templates.length }} 个微信模板,直接下拉选择即可</span>
      <span v-else-if="templatesLoaded" class="pr__warn">该号暂无已申请模板,请先到微信公众平台后台「模板消息 → 模板库」添加,或在下方手动填写 template_id</span>
      <span v-else class="pr__warn">未能自动获取模板列表(需认证服务号):{{ templatesMsg }} —— 可在下方手动填写 template_id</span>
    </div>

    <a-table
      :data-source="rows"
      :columns="columns"
      row-key="event_type"
      size="small"
      :pagination="false"
      :loading="loading"
      :scroll="{ x: 940 }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'label'">
          <div class="pr__evt">{{ labelOf(record.event_type) }}</div>
          <div class="pr__desc">{{ descOf(record.event_type) }}</div>
        </template>
        <template v-else-if="column.key === 'enabled'">
          <a-switch :checked="record.enabled === 1" @change="(v: boolean) => { record.enabled = v ? 1 : 0 }" />
        </template>
        <template v-else-if="column.key === 'template_id'">
          <a-select
            v-if="templatesLoaded && templates.length"
            v-model:value="record.template_id"
            :options="templateOptions(record)"
            placeholder="选择已申请的模板"
            show-search
            option-filter-prop="label"
            allow-clear
            style="width: 100%; min-width: 200px"
            @change="() => onTemplateChange(record)"
          />
          <a-input v-else v-model:value="record.template_id" placeholder="微信已审核 template_id" allow-clear />
        </template>
        <template v-else-if="column.key === 'content'">
          <a-space>
            <a-button size="small" @click="openCustomize(record)">自定义内容</a-button>
            <a-tag :color="isCustomized(record) ? 'blue' : 'default'">
              {{ isCustomized(record) ? '已自定义' : '默认' }}
            </a-tag>
          </a-space>
        </template>
        <template v-else-if="column.key === 'threshold'">
          <a-input-number
            v-if="record.event_type === 'metric_alarm'"
            v-model:value="record.threshold_int"
            :min="1"
            :max="100"
            style="width: 100px"
          />
          <span v-else class="pr__dash">—</span>
        </template>
        <template v-else-if="column.key === 'op'">
          <a-button size="small" type="primary" :loading="record._saving" @click="save(record)">保存</a-button>
        </template>
      </template>
    </a-table>

    <div class="pr__tip">
      提示:评分告警阈值=综合评分低于该值时才推送(如填 60)。企业客户也能在自己的「运营学堂」里关掉不想收的通知。
    </div>

    <!-- 自定义内容弹窗:边改边预览 -->
    <a-modal
      v-model:open="modalOpen"
      :title="`自定义通知内容 · ${labelOf(modalRow?.event_type || '')}`"
      :width="800"
      :footer="null"
      destroy-on-close
    >
      <div class="cm">
        <div class="cm__help">
          下面就是客户在微信里收到的通知。直接改文字即可,蓝色
          <a-tag color="blue" style="margin: 0 2px">变量</a-tag>
          点一下就能插入,发送时自动替换成真实数据(右侧预览是示例效果)。
        </div>
        <a-row :gutter="20">
          <a-col :xs="24" :md="13">
            <div v-for="f in editFields" :key="f.key" class="cm-field">
              <div class="cm-field__label">{{ f.label }}</div>
              <a-textarea v-model:value="f.value" :auto-size="{ minRows: 1, maxRows: 3 }" />
              <div v-if="availableVars.length" class="cm-field__vars">
                <span class="cm-field__hint">可插入:</span>
                <a-tag
                  v-for="v in availableVars"
                  :key="v.key"
                  color="blue"
                  class="cm-chip"
                  @click="insertVar(f, v.key)"
                >
                  {{ v.desc }}
                </a-tag>
              </div>
            </div>
            <a-button size="small" @click="restoreDefaults">恢复默认文案</a-button>
          </a-col>
          <a-col :xs="24" :md="11">
            <div class="cm-preview__title">微信通知预览(示例)</div>
            <div class="cm-card">
              <div class="cm-card__head">服务通知</div>
              <div class="cm-card__body">
                <div
                  v-for="(ln, i) in previewLines"
                  :key="i"
                  :class="['cm-card__line', { 'cm-card__line--first': i === 0 }]"
                >{{ ln || ' ' }}</div>
              </div>
              <div class="cm-card__foot">查看详情 ›</div>
            </div>
            <div class="cm-preview__note">点击通知会跳转到对应页面(报告/文章/明细)。</div>
          </a-col>
        </a-row>
        <div class="cm__actions">
          <a-button @click="confirmClose(() => (modalOpen = false))">取消</a-button>
          <a-button type="primary" :loading="modalRow?._saving" @click="applyAndSave">保存并应用</a-button>
        </div>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import {
  wechatMpApi,
  type WechatMpPushRule,
  type WechatMpEventMeta,
  type WechatMpEventVar,
  type WechatMpTemplate,
} from '@/api/wechatMp'

interface Row extends WechatMpPushRule {
  _saving?: boolean
}
interface EditField {
  key: string
  label: string
  value: string
}

const EVENT_LABELS: Record<string, string> = {
  article_generated: '文章生成成功',
  selfmedia_result: '自媒体发文结果',
  media_square_status: '媒体广场订单状态',
  publish_batch_done: '批量发布完成',
  automation_done: '自动任务完成',
  metric_report: 'AI 测评报告生成',
  metric_alarm: 'AI 可见度评分告警',
  school_new: '运营学堂上新',
}
// 大白话说明:这条通知「什么时候」会发出去。
const EVENT_DESC: Record<string, string> = {
  article_generated: '系统帮客户生成好一篇文章时',
  selfmedia_result: '一篇文章发到某个自媒体平台、有结果时',
  media_square_status: '媒体广场投放订单状态变化时',
  publish_batch_done: '一批文章批量发布全部跑完时',
  automation_done: '客户的自动任务跑完一轮时',
  metric_report: '客户的 AI 测评报告生成好时',
  metric_alarm: '客户的 AI 可见度评分低于预警线时',
  school_new: '你在运营学堂发布了新内容时',
}
// 模板字段 → 大白话标签(微信经典字段;陌生字段名原样显示)。
const FIELD_LABELS: Record<string, string> = {
  first: '开头',
  keyword1: '第 1 行',
  keyword2: '第 2 行',
  keyword3: '第 3 行',
  keyword4: '第 4 行',
  keyword5: '第 5 行',
  remark: '结尾备注',
}
// 预览用的示例变量值(仅预览,不影响真实发送)。
const SAMPLE: Record<string, string> = {
  kind: '单篇文章',
  title: '示例文章标题',
  time: '2026-06-30 14:30',
  platform: '百家号',
  result: '发布成功',
  statusText: '已发布',
  total: '10',
  success: '8',
  failed: '2',
  taskName: '示例任务',
  articleTitle: '示例文章标题',
  brandName: '示例品牌',
  score: '86',
  category: '运营学堂',
}

const columns = [
  { title: '业务事件', key: 'label', width: 240 },
  { title: '推送', key: 'enabled', width: 70 },
  { title: '模板', key: 'template_id', width: 240 },
  { title: '通知内容', key: 'content', width: 180 },
  { title: '告警阈值', key: 'threshold', width: 110 },
  { title: '操作', key: 'op', width: 80 },
]

const rows = ref<Row[]>([])
const loading = ref(false)
const eventMetaMap = ref<Record<string, WechatMpEventMeta>>({})

const templates = ref<WechatMpTemplate[]>([])
const templatesLoaded = ref(false)
const templatesMsg = ref('')
const loadingTpl = ref(false)

const modalOpen = ref(false)
const modalRow = ref<Row | null>(null)
const editFields = ref<EditField[]>([])

function labelOf(t: string): string {
  return EVENT_LABELS[t] || t
}
function descOf(t: string): string {
  return EVENT_DESC[t] || ''
}
function fieldLabel(key: string): string {
  return FIELD_LABELS[key] || key
}
function defaultFieldsOf(ev: string): Record<string, string> {
  return eventMetaMap.value[ev]?.default_fields || {}
}
function isCustomized(row: Row): boolean {
  return !!(row.field_map && row.field_map.trim())
}

// 从微信模板 content 里解析出真实字段名(顺序保留,去重);解析不到时退回经典五字段。
function parseTemplateFields(content: string): string[] {
  const out: string[] = []
  const re = /\{\{(\w+)\.DATA\}\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(content)) !== null) {
    if (!out.includes(m[1])) out.push(m[1])
  }
  return out.length ? out : ['first', 'keyword1', 'keyword2', 'keyword3', 'remark']
}
// 把内容里的 {变量} 替换成给定值;未知变量原样保留。
function substitute(val: string, vars: Record<string, string>): string {
  if (!val) return ''
  return val.replace(/\{(\w+)\}/g, (_m, k: string) => (k in vars ? vars[k] : `{${k}}`))
}
function sampleVarsForEvent(ev: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const v of eventMetaMap.value[ev]?.vars || []) {
    out[v.key] = SAMPLE[v.key] ?? `「${v.desc}」`
  }
  return out
}

const availableVars = computed<WechatMpEventVar[]>(
  () => eventMetaMap.value[modalRow.value?.event_type || '']?.vars || [],
)
const modalTemplate = computed<WechatMpTemplate | null>(() => {
  const row = modalRow.value
  if (!row) return null
  return templates.value.find((t) => t.template_id === row.template_id) || null
})
// 实时预览:有所选模板则用模板骨架(含「类型:」等固定文案)替换;否则按字段顺序堆叠。
const previewLines = computed<string[]>(() => {
  const ev = modalRow.value?.event_type || ''
  const sv = sampleVarsForEvent(ev)
  const valueOf = (k: string) => {
    const f = editFields.value.find((x) => x.key === k)
    return substitute(f ? f.value : '', sv)
  }
  const tpl = modalTemplate.value
  if (tpl && tpl.content) {
    return tpl.content.replace(/\{\{(\w+)\.DATA\}\}/g, (_m, k: string) => valueOf(k)).split('\n')
  }
  return editFields.value.map((f) => substitute(f.value, sv))
})

function templateOptions(row: Row) {
  const opts = templates.value.map((t) => ({ label: t.title || t.template_id, value: t.template_id }))
  if (row.template_id && !opts.some((o) => o.value === row.template_id)) {
    opts.unshift({ label: `${row.template_id}(当前)`, value: row.template_id })
  }
  return opts
}
// 切换模板:不同模板字段名可能不同,清空自定义内容回到默认,避免发出与模板对不上的字段。
function onTemplateChange(row: Row) {
  row.field_map = ''
}

function openCustomize(row: Row) {
  modalRow.value = row
  const defs = defaultFieldsOf(row.event_type)
  const tpl = templates.value.find((t) => t.template_id === row.template_id) || null
  const keys = tpl ? parseTemplateFields(tpl.content) : Object.keys(defs)
  let existing: Record<string, string> = {}
  if (row.field_map && row.field_map.trim()) {
    try {
      existing = JSON.parse(row.field_map)
    } catch {
      existing = {}
    }
  }
  editFields.value = keys.map((k) => ({ key: k, label: fieldLabel(k), value: existing[k] ?? defs[k] ?? '' }))
  modalOpen.value = true
}
function restoreDefaults() {
  const defs = defaultFieldsOf(modalRow.value?.event_type || '')
  editFields.value = editFields.value.map((f) => ({ ...f, value: defs[f.key] ?? '' }))
}
function insertVar(field: EditField, key: string) {
  field.value = (field.value || '') + `{${key}}`
}

function sameAsDefault(map: Record<string, string>, defs: Record<string, string>): boolean {
  const mk = Object.keys(map)
  const dk = Object.keys(defs)
  if (mk.length !== dk.length) return false
  return mk.every((k) => map[k] === defs[k])
}

async function applyAndSave() {
  const row = modalRow.value
  if (!row) return
  const defs = defaultFieldsOf(row.event_type)
  const map: Record<string, string> = {}
  editFields.value.forEach((f) => {
    map[f.key] = f.value
  })
  // 与默认完全一致 → 存空(继续用内置默认,未来默认改进自动跟随)。
  row.field_map = sameAsDefault(map, defs) ? '' : JSON.stringify(map)
  const ok = await save(row)
  if (ok) modalOpen.value = false
}

async function save(row: Row): Promise<boolean> {
  const tid = (row.template_id || '').trim() // a-select allow-clear 清空后值为 undefined,统一兜底
  if (row.enabled === 1 && !tid) {
    message.warning('启用推送需先选择(或填写)已审核的模板')
    return false
  }
  row._saving = true
  try {
    await wechatMpApi.savePushRule({
      event_type: row.event_type,
      enabled: row.enabled,
      template_id: tid,
      field_map: row.field_map || '',
      threshold_int: row.threshold_int || 0,
    })
    message.success('已保存')
    return true
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
    return false
  } finally {
    row._saving = false
  }
}

async function load() {
  loading.value = true
  try {
    const { data } = await wechatMpApi.listPushRules()
    const byEvent = new Map<string, WechatMpPushRule>()
    for (const it of data.items || []) byEvent.set(it.event_type, it)
    const metaMap: Record<string, WechatMpEventMeta> = {}
    for (const m of data.event_meta || []) metaMap[m.event_type] = m
    eventMetaMap.value = metaMap
    const events = data.events && data.events.length ? data.events : Object.keys(EVENT_LABELS)
    rows.value = events.map((ev) => {
      const cur = byEvent.get(ev)
      return {
        event_type: ev,
        enabled: cur?.enabled === 1 ? 1 : 0,
        template_id: cur?.template_id || '',
        field_map: cur?.field_map || '',
        threshold_int: cur?.threshold_int ?? (ev === 'metric_alarm' ? 60 : 0),
      } as Row
    })
  } catch {
    /* 未配置公众号/无权限 */
  } finally {
    loading.value = false
  }
}

async function loadTemplates() {
  loadingTpl.value = true
  try {
    const { data } = await wechatMpApi.listTemplates()
    templates.value = data.items || []
    templatesLoaded.value = true
    templatesMsg.value = ''
  } catch (e) {
    templatesLoaded.value = false
    templates.value = []
    templatesMsg.value = (e as { response?: { data?: { error?: string } } }).response?.data?.error || '未能获取模板列表'
  } finally {
    loadingTpl.value = false
  }
}

onMounted(() => {
  load()
  loadTemplates()
})
</script>

<style scoped>
.pr__notice {
  margin-bottom: 16px;
}
.pr__bar {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}
.pr__ok {
  font-size: 12px;
  color: #389e6f;
}
.pr__warn {
  font-size: 12px;
  color: #d4860a;
}
.pr__evt {
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
}
.pr__desc {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  margin-top: 2px;
}
.pr__dash {
  color: var(--g-text-3, #bfbfbf);
}
.pr__tip {
  margin-top: 10px;
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  line-height: 1.6;
}

/* 自定义内容弹窗 */
.cm__help {
  font-size: 13px;
  color: var(--g-text-2, #595959);
  background: var(--g-primary-bg-2);
  border: 1px solid var(--g-primary-border);
  border-radius: 8px;
  padding: 10px 12px;
  margin-bottom: 16px;
  line-height: 1.7;
}
.cm-field {
  margin-bottom: 14px;
}
.cm-field__label {
  font-size: 13px;
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  margin-bottom: 6px;
}
.cm-field__vars {
  margin-top: 6px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}
.cm-field__hint {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
}
.cm-chip {
  cursor: pointer;
  user-select: none;
  margin: 0;
}
.cm-chip:hover {
  opacity: 0.82;
}
.cm-preview__title {
  font-size: 12px;
  color: var(--g-text-3, #8c8c8c);
  margin-bottom: 8px;
}
.cm-preview__note {
  font-size: 12px;
  color: var(--g-text-3, #a0a6b0);
  margin-top: 8px;
  line-height: 1.6;
}
.cm-card {
  background: var(--g-surface-card);
  border: 1px solid var(--g-border-light, #ebedf0);
  border-radius: 10px;
  overflow: hidden;
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.06);
}
.cm-card__head {
  background: var(--g-surface-inset);
  padding: 8px 14px;
  font-size: 12px;
  color: var(--g-text-3);
  border-bottom: 1px solid var(--g-border-light);
}
.cm-card__body {
  padding: 14px;
}
.cm-card__line {
  font-size: 13px;
  color: var(--g-text-2);
  line-height: 1.9;
  white-space: pre-wrap;
  word-break: break-word;
}
.cm-card__line--first {
  font-size: 15px;
  font-weight: 600;
  color: var(--g-text-1);
  margin-bottom: 4px;
}
.cm-card__foot {
  padding: 10px 14px;
  border-top: 1px solid var(--g-border-light);
  font-size: 13px;
  color: var(--g-text-4);
}
.cm__actions {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 20px;
}
@media (max-width: 700px) {
  .pr__bar { align-items: stretch; }
  .pr__bar :deep(.ant-select),
  .pr__bar :deep(.ant-input-number) { width: 100% !important; }
  .cm__actions { flex-wrap: wrap; }
  .cm__actions :deep(.ant-btn) { flex: 1; }
}
</style>
