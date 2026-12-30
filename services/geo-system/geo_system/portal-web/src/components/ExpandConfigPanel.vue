<template>
  <div class="expand-config">
    <div class="ecp-label">拓词方式</div>
    <a-radio-group v-model:value="expandMode" button-style="solid" size="small" :disabled="viewOnly">
      <a-radio-button value="ai">AI 智能拓词</a-radio-button>
      <a-radio-button value="mechanical">机械组合拓词</a-radio-button>
      <a-radio-button value="manual">手动拓词</a-radio-button>
    </a-radio-group>
    <div class="hint">
      <template v-if="viewOnly">当前弹窗仅展示已保存的拓词配置、生成结果和预览，成员不能修改或重新生成。</template>
      <template v-else>
        AI:交给大模型生成自然长尾词(像真实搜索),后台异步生成、可手动重生。
        机械:像旧版那样选哪几维、定顺序、可建多组,确定性拼接(下方实时预览)。
        手动:完全由你掌控,逐条增删改;也可从 AI / 机械结果导入后再编辑。
      </template>
    </div>

    <!-- AI 拓词:数量可配(按词量自动上限)+ 异步生成 + 预览 -->
    <div v-if="expandMode === 'ai'" class="ecp-ai">
      <div class="ecp-ai__row">
        <span class="ecp-ai__cnt">
          生成数量
          <strong v-if="viewOnly">{{ aiCountInput || '自动' }}</strong>
          <a-input-number
            v-else
            v-model:value="aiCountInput" :min="0" :max="Math.max(effectiveCap, 1)" :step="10"
            placeholder="自动" size="small" style="width: 110px"
          />
        </span>
        <span class="hint">
          0 / 留空 = 自动(默认 {{ defaultCount }})。
          <template v-if="effectiveCap > 0">本矩阵自动上限 <b>{{ effectiveCap }}</b> 条(按各维度词数自动算)。</template>
          <template v-else>请先填产品/服务词与商家类型词。</template>
        </span>
      </div>
      <div class="ecp-ai__row">
        <a-button v-if="!viewOnly" type="primary" size="small" :loading="generating" :disabled="groupId <= 0 || generating" @click="onRegenerate">
          <template #icon><i class="i-mdi-creation" /></template>
          {{ generating ? '生成中…' : (aiWords.length ? '重新生成拓词' : '生成拓词') }}
        </a-button>
        <span v-if="!viewOnly && groupId <= 0" class="hint">保存矩阵后可生成</span>
        <span v-else-if="generating" class="hint">后台生成中(十几秒到一两分钟),可不必一直等,完成后自动刷新。</span>
        <span v-else-if="aiWords.length" class="hint">已生成 {{ aiWords.length }} 条长尾词</span>
      </div>
      <div v-if="aiWords.length" class="ecp-words">
        <a-tag v-for="w in aiWords" :key="w" color="blue">{{ w }}</a-tag>
      </div>
      <a-empty v-else :image="false" :description="generating ? '正在生成…' : '尚未生成 AI 拓词(下游临时用机械组合兜底)'" />
    </div>

    <!-- 机械组合:有序芯片构建器 + 实时预览 -->
    <div v-else-if="expandMode === 'mechanical'" class="combine-editor">
      <div v-for="(group, gi) in combineModes" :key="gi" class="ce-group">
        <div class="ce-group__head">
          <span class="ce-group__title">组合 {{ gi + 1 }}</span>
          <a-button v-if="!viewOnly" type="link" size="small" danger class="ce-group__del" @click="removeGroup(gi)">删除</a-button>
        </div>
        <div class="ce-chips">
          <span v-for="(key, ki) in group" :key="key" class="ce-chip">
            <button v-if="!viewOnly" type="button" class="ce-chip__mv" :disabled="ki === 0" title="左移" @click="moveChip(gi, ki, -1)">‹</button>
            <span class="ce-chip__label">{{ dimLabel(key) }}<i v-if="dimEmpty(key)" class="ce-chip__warn"> ·未填</i></span>
            <button v-if="!viewOnly" type="button" class="ce-chip__mv" :disabled="ki === group.length - 1" title="右移" @click="moveChip(gi, ki, 1)">›</button>
            <button v-if="!viewOnly" type="button" class="ce-chip__x" title="移除" @click="removeChip(gi, ki)">×</button>
          </span>
          <a-dropdown v-if="!viewOnly && availableDims(group).length" :trigger="['click']">
            <a-button size="small" type="dashed">
              <template #icon><i class="i-mdi-plus" /></template>
              加维度
            </a-button>
            <template #overlay>
              <a-menu>
                <a-menu-item v-for="k in availableDims(group)" :key="k" @click="addChip(gi, k)">
                  {{ dimLabel(k) }}<span v-if="dimEmpty(k)" class="hint">(未填词)</span>
                </a-menu-item>
              </a-menu>
            </template>
          </a-dropdown>
        </div>
        <div class="ce-sample">
          样例:<span v-if="groupSample(group)">{{ groupSample(group) }}</span>
          <span v-else class="hint">该组所选维度尚无词</span>
        </div>
      </div>

      <div v-if="!viewOnly" class="ce-actions">
        <a-button type="dashed" size="small" @click="addGroup()">
          <template #icon><i class="i-mdi-plus" /></template>
          添加组合
        </a-button>
        <span class="ce-presets">
          预设:
          <a-button size="small" type="link" @click="addGroup(['core', 'industry'])">产品/服务+商家类型</a-button>
          <a-button size="small" type="link" @click="addGroup(['region', 'core', 'industry'])">地区+产品/服务+商家类型</a-button>
          <a-button size="small" type="link" @click="addGroup(['core', 'suffix'])">产品/服务+后缀</a-button>
        </span>
      </div>
      <div v-if="!combineModes.length" class="hint">
        未配置任何组合时,系统以「产品/服务词」为中心,按产品/服务、产品/服务+商家类型、地区+产品/服务、产品/服务+后缀等自然组合自动展开。
      </div>

      <div class="ce-preview">
        <div class="ce-preview__head">
          <span>
            机械拓词预览（去重后
            <template v-if="mechanicalResult.capped">可用 {{ mechanicalResult.words.length }} 条，已达系统上限</template>
            <template v-else>共 {{ mechanicalResult.words.length }} 条</template>）
          </span>
          <span v-if="mechanicalResult.words.length > previewDisplayLimit" class="hint">
            下方仅展示前 {{ previewDisplayLimit }} 条
          </span>
        </div>
        <div v-if="mechanicalPreview.length" class="ecp-words">
          <a-tag v-for="w in mechanicalPreview" :key="w">{{ w }}</a-tag>
        </div>
        <div v-else class="hint">配齐产品/服务词和商家类型词后,这里会实时显示组合结果。</div>
      </div>
    </div>

    <!-- 手动拓词:完全由用户掌控的长尾词清单(增 / 删 / 改 / 查)-->
    <div v-else class="manual-editor">
      <div class="hint">
        <template v-if="viewOnly">以下为当前已保存的手动拓词清单，仅供查看。</template>
        <template v-else>
          每行一个长尾词，最多保存 1000 条;可逐条编辑、粘贴多行批量添加;重复与空行自动忽略。
          也可从 AI / 机械结果导入作为起点再修改。这些词将直接作为本矩阵的拓词结果。
        </template>
      </div>
      <a-textarea
        :value="manualText"
        :rows="8"
        :placeholder="manualPlaceholder"
        :readonly="viewOnly"
        @update:value="onManualInput"
      />
      <div class="me-actions">
        <span class="me-count">
          共 <b>{{ manualWords.length }}</b> 条
          <span v-if="manualIgnored" class="me-ignored">(已忽略 {{ manualIgnored }} 个重复/空行)</span>
        </span>
        <a-button v-if="!viewOnly" size="small" type="dashed" :disabled="!mechanicalImportable.length" @click="importFromMechanical">
          <template #icon><i class="i-mdi-import" /></template>
          导入机械组合结果
        </a-button>
        <a-button v-if="!viewOnly" size="small" type="dashed" :disabled="!aiWords.length" @click="importFromAI">
          <template #icon><i class="i-mdi-import" /></template>
          导入 AI 拓词
        </a-button>
        <a-button v-if="!viewOnly" size="small" type="link" danger :disabled="!manualWords.length" @click="clearManual">清空</a-button>
      </div>
      <div v-if="manualWords.length" class="ecp-words">
        <a-tag v-for="w in manualWords" :key="w" :closable="!viewOnly" @close="(e: Event) => onManualTagClose(e, w)">{{ w }}</a-tag>
      </div>
      <a-empty v-else :image="false" description="尚未添加手动拓词(下游临时用机械组合兜底)" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { keywordGroupsApi, type Dimensions, type ExpandMode } from '@/api/keywordGroups'

type DimKey = 'region' | 'prefix' | 'core' | 'industry' | 'suffix'
const DIM_LABEL: Record<string, string> = {
  region: '地区词',
  prefix: '前缀词',
  core: '产品/服务词',
  industry: '商家类型词',
  suffix: '后缀词',
}
// 与后端规范拼接顺序一致;下拉菜单、自动插入位置和样例都以此为准。
const ALL_DIM_KEYS: DimKey[] = ['region', 'prefix', 'core', 'industry', 'suffix']
const defaultCount = 60
const capFloor = 20
const capCeil = 500
// 后端单次最多使用 5000 条机械拓词；页面只渲染前 500 条，避免大量标签拖慢弹窗。
const mechanicalResultLimit = 5000
const previewDisplayLimit = 500
const manualResultLimit = 1000

const props = withDefaults(defineProps<{
  groupId: number // 0=未保存(AI 生成按钮禁用)
  dims: Dimensions
  viewOnly?: boolean
}>(), {
  viewOnly: false,
})

const expandMode = defineModel<ExpandMode>('expandMode', { default: 'ai' })
const combineModes = defineModel<DimKey[][]>('combineModes', { default: () => [] })
const aiWords = defineModel<string[]>('aiWords', { default: () => [] })
// manualWords 手动拓词清单(manual 模式直接作为展开结果);随矩阵保存回传后端。
const manualWords = defineModel<string[]>('manualWords', { default: () => [] })
// a-input-number 清空时发 null;用 number|null 准确表达,使用处一律按「0/空=自动」处理。
const aiCount = defineModel<number | null>('aiCount', { default: 0 })

// a-input-number 绑定代理:清空(null)归一为 0。
const aiCountInput = computed<number>({
  get: () => aiCount.value ?? 0,
  set: (v) => { aiCount.value = v == null ? 0 : v },
})

// ── 自动上限:按各维度词数客户端实时计算(与后端 AutoKeywordCap 同算法)──────────────
function dimWords(key: string): string[] {
  if (!ALL_DIM_KEYS.includes(key as DimKey)) return []
  return (props.dims?.[key as DimKey]) || []
}
function dimEmpty(key: string): boolean {
  return dimWords(key).length === 0
}
function dimLabel(key: string): string {
  return DIM_LABEL[key] || key
}
// 各非空维度词数相乘 = 矩阵能组合出的不同长尾话题数;空维度按 ×1;夹到 [capFloor, capCeil]。
const effectiveCap = computed<number>(() => {
  const c = dimWords('core').length, i = dimWords('industry').length
  if (c === 0 && i === 0) return 0
  const combos = Math.max(c, 1) * Math.max(i, 1) *
    Math.max(dimWords('region').length, 1) * Math.max(dimWords('prefix').length, 1) * Math.max(dimWords('suffix').length, 1)
  return Math.min(Math.max(combos, capFloor), capCeil)
})

// ── 机械拓词实时预览(与后端 mechanicalExpand 同逻辑)──────────────────────────────
function defaultModes(): DimKey[][] {
  const modes: DimKey[][] = []
  const add = (...keys: DimKey[]) => { if (keys.every((k) => dimWords(k).length > 0)) modes.push(keys) }
  add('core'); add('core', 'industry'); add('region', 'core'); add('prefix', 'core'); add('core', 'suffix')
  add('region', 'core', 'industry'); add('prefix', 'core', 'industry'); add('core', 'industry', 'suffix'); add('region', 'core', 'industry', 'suffix')
  if (!modes.length) add('industry')
  return modes
}
interface MechanicalResult {
  words: string[]
  capped: boolean
}

function runModes(modes: DimKey[][]): MechanicalResult {
  const seen = new Set<string>()
  const out: string[] = []
  let capped = false
  for (const mode of modes) {
    const slices = mode.map(dimWords)
    if (!slices.length || slices.some((s) => s.length === 0)) continue

    // 深度优先逐条生成，达到系统上限后只再探测一条，用来准确判断是否被截断。
    // 不预先构造完整笛卡尔积，避免大矩阵占用过多内存。
    const parts: string[] = []
    const walk = (depth: number) => {
      if (capped) return
      if (depth === slices.length) {
        const word = parts.join('')
        if (!word || seen.has(word)) return
        seen.add(word)
        if (out.length < mechanicalResultLimit) out.push(word)
        else capped = true
        return
      }
      for (const word of slices[depth]) {
        parts.push(word)
        walk(depth + 1)
        parts.pop()
        if (capped) return
      }
    }
    walk(0)
    if (capped) break
  }
  return { words: out, capped }
}
// computeMechanical 跑机械组合(不受当前 expandMode 限制),供机械预览与「手动模式导入机械结果」共用。
function computeMechanical(): MechanicalResult {
  const userModes = combineModes.value.filter((m) => m.length) as DimKey[][]
  let result = runModes(userModes.length ? userModes : defaultModes())
  if (!result.words.length && userModes.length) result = runModes(defaultModes()) // 用户组合全空维度 → 回落默认(同后端)
  return result
}
const mechanicalResult = computed<MechanicalResult>(() => computeMechanical())
const mechanicalPreview = computed<string[]>(() => (
  expandMode.value === 'mechanical' ? mechanicalResult.value.words.slice(0, previewDisplayLimit) : []
))
// 手动模式「导入机械组合结果」的可用源(与当前模式无关,只要维度配齐就有值)。
const mechanicalImportable = computed<string[]>(() => mechanicalResult.value.words)

// ── 机械组合芯片操作 ────────────────────────────────────────────────────────────
function availableDims(group: DimKey[]): DimKey[] {
  return ALL_DIM_KEYS.filter((k) => !group.includes(k))
}
function validGi(gi: number): boolean {
  return gi >= 0 && gi < combineModes.value.length
}
function addGroup(preset?: DimKey[]) {
  if (props.viewOnly) return
  combineModes.value = [...combineModes.value, preset ? [...preset] : []]
}
function removeGroup(gi: number) {
  if (props.viewOnly) return
  combineModes.value = combineModes.value.filter((_, i) => i !== gi)
}
function addChip(gi: number, key: string) {
  if (props.viewOnly) return
  if (!validGi(gi)) return
  const k = key as DimKey
  if (!ALL_DIM_KEYS.includes(k) || combineModes.value[gi].includes(k)) return
  const next = combineModes.value.map((g) => [...g])
  // 新增维度按自然语序插入,但保留已有芯片的相对顺序;用户仍可用左右按钮自定义。
  const order = ALL_DIM_KEYS.indexOf(k)
  const insertAt = next[gi].findIndex((existing) => ALL_DIM_KEYS.indexOf(existing) > order)
  if (insertAt === -1) next[gi].push(k)
  else next[gi].splice(insertAt, 0, k)
  combineModes.value = next
}
function removeChip(gi: number, ki: number) {
  if (props.viewOnly) return
  if (!validGi(gi)) return
  const next = combineModes.value.map((g) => [...g])
  next[gi].splice(ki, 1)
  combineModes.value = next
}
function moveChip(gi: number, ki: number, dir: -1 | 1) {
  if (props.viewOnly) return
  if (!validGi(gi)) return
  const to = ki + dir
  const group = combineModes.value[gi]
  if (to < 0 || to >= group.length) return
  const next = combineModes.value.map((g) => [...g])
  ;[next[gi][ki], next[gi][to]] = [next[gi][to], next[gi][ki]]
  combineModes.value = next
}
function groupSample(group: DimKey[]): string {
  if (!group.length) return ''
  return group.map((k) => dimWords(k)[0] || '?').join('')
}

// ── 手动拓词:textarea(逐行) ↔ manualWords 同步 + 增删改 + 导入 ─────────────────────
// manualText 是 textarea 的本地原文(用户编辑的「源」),输入时单向解析进 manualWords;
// chip 删除 / 导入 / 清空等离散操作回写 manualText(不在打字途中重写 textarea,避免光标跳动)。
const manualText = ref('')
// manualPlaceholder 用【本矩阵自己的维度词】拼几条示例(白标:绝不写死任何行业/产品示例词);
// 维度还没填时给结构化提示。仅作 textarea 占位,不写入数据。
const manualPlaceholder = computed<string>(() => {
  const core = dimWords('core')[0]
  if (!core) return '一行一个长尾词;请先在上方填好产品/服务词和商家类型词,或点下方「导入」按现有结果起步'
  const region = dimWords('region')[0] || ''
  const industry = dimWords('industry')[0] || ''
  const prefix = dimWords('prefix')[0] || ''
  const suffix = dimWords('suffix')[0] || ''
  const samples = [region + core + suffix, prefix + core + industry, core + industry]
    .map((s) => s.trim())
    .filter(Boolean)
  const uniq = [...new Set(samples.length ? samples : [core])]
  return '一行一个长尾词,例如:\n' + uniq.join('\n')
})
// manualIgnored 输入的非空行数与去重后有效条数之差(=被忽略的重复行数),供实时提示,消除「行数≠计数」困惑。
const manualIgnored = computed<number>(() => {
  const nonEmpty = manualText.value.split(/\r?\n/).filter((l) => l.trim()).length
  return Math.max(0, nonEmpty - manualWords.value.length)
})

// parseManualLines 按行拆分:trim、去空、去重(保序),与后端 cleanManualKeywords 同口径。
function parseManualLines(text: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of text.split(/\r?\n/)) {
    const w = raw.trim()
    if (!w || seen.has(w)) continue
    seen.add(w)
    out.push(w)
  }
  return out
}
function seedManualText() {
  manualText.value = manualWords.value.join('\n')
}
function onManualInput(val: string) {
  if (props.viewOnly) return
  manualText.value = val
  manualWords.value = parseManualLines(val)
}
function onManualTagClose(e: Event, w: string) {
  if (props.viewOnly) return
  e.preventDefault() // 阻止 a-tag 自带隐藏,统一由 manualWords 驱动渲染
  manualWords.value = manualWords.value.filter((x) => x !== w)
  seedManualText()
}
function clearManual() {
  if (props.viewOnly) return
  manualWords.value = []
  seedManualText()
}
// mergeManual 把 words 合并进现有手动清单(去重保序,不覆盖用户已有编辑)。
function mergeManual(words: string[]): { added: number; skipped: number } {
  if (props.viewOnly) return { added: 0, skipped: 0 }
  const seen = new Set(manualWords.value)
  const out = [...manualWords.value]
  const before = out.length
  let skipped = 0
  for (const raw of words) {
    const w = raw.trim()
    if (!w || seen.has(w)) continue
    seen.add(w)
    if (out.length < manualResultLimit) out.push(w)
    else skipped++
  }
  manualWords.value = out
  seedManualText()
  return { added: out.length - before, skipped }
}
function importFromMechanical() {
  if (props.viewOnly) return
  const words = mechanicalImportable.value
  if (!words.length) { message.warning('机械组合暂无结果,请先配置维度词'); return }
  const result = mergeManual(words)
  if (result.skipped) message.warning(`已导入 ${result.added} 条，另有 ${result.skipped} 条因手动清单上限 ${manualResultLimit} 未导入`)
  else message.success(`已导入 ${result.added} 条机械组合结果(合并去重后)`)
}
function importFromAI() {
  if (props.viewOnly) return
  if (!aiWords.value.length) { message.warning('暂无 AI 拓词,请先在「AI 智能拓词」里生成'); return }
  const result = mergeManual(aiWords.value)
  if (result.skipped) message.warning(`已导入 ${result.added} 条，另有 ${result.skipped} 条因手动清单上限 ${manualResultLimit} 未导入`)
  else message.success(`已导入 ${result.added} 条 AI 拓词(合并去重后)`)
}

// ── AI 拓词:异步触发 + 轮询状态 ──────────────────────────────────────────────────
const generating = ref(false)
let pollTimer: ReturnType<typeof setTimeout> | undefined
function stopPoll() {
  if (pollTimer) { clearTimeout(pollTimer); pollTimer = undefined }
}
async function pollOnce() {
  if (props.groupId <= 0) { generating.value = false; return }
  try {
    const { data } = await keywordGroupsApi.expandStatus(props.groupId)
    if (data.error) {
      message.error('AI 拓词失败:' + data.error)
      generating.value = false; stopPoll(); return
    }
    if (!data.generating) {
      aiWords.value = data.words || []
      generating.value = false; stopPoll()
      message.success(`已生成 ${aiWords.value.length} 条长尾词`)
      return
    }
    pollTimer = setTimeout(pollOnce, 2500) // 还在生成 → 继续轮询
  } catch {
    pollTimer = setTimeout(pollOnce, 3500) // 网络抖动 → 稍后重试
  }
}
async function onRegenerate() {
  if (props.viewOnly || props.groupId <= 0 || generating.value) return
  generating.value = true
  stopPoll()
  try {
    await keywordGroupsApi.refreshExpand(props.groupId, aiCount.value || undefined)
    pollTimer = setTimeout(pollOnce, 1500)
  } catch (e) {
    generating.value = false
    console.error('AI 拓词启动失败', e)
    const apiErr = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(apiErr || (e instanceof Error ? e.message : 'AI 拓词启动失败'))
  }
}
// 打开/切换矩阵时:若后台已有任务在跑则接管轮询,否则同步当前词。
async function syncStatus() {
  if (props.groupId <= 0) { generating.value = false; return }
  try {
    const { data } = await keywordGroupsApi.expandStatus(props.groupId)
    if (data.generating) {
      generating.value = true
      stopPoll(); pollTimer = setTimeout(pollOnce, 2000)
    } else {
      generating.value = false
      if (data.words?.length) aiWords.value = data.words
    }
  } catch { /* 忽略:状态查询失败不影响编辑 */ }
}
watch(() => props.groupId, () => { stopPoll(); generating.value = false; seedManualText(); syncStatus() }, { immediate: true })
onBeforeUnmount(stopPoll)
</script>

<style scoped>
.expand-config { display: flex; flex-direction: column; gap: 8px; }
.ecp-label { font-size: 13px; font-weight: var(--g-fw-semibold); color: var(--g-text-2); }
.hint { font-size: 12px; color: var(--g-text-4); }
.ecp-ai { display: flex; flex-direction: column; gap: 8px; }
.ecp-ai__row { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.ecp-ai__cnt { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; color: var(--g-text-2); }
.ecp-words { display: flex; flex-wrap: wrap; gap: 6px; max-height: 240px; overflow-y: auto; }

.combine-editor { display: flex; flex-direction: column; gap: 12px; }
.ce-group {
  border: 1px solid var(--g-border, #eee);
  border-radius: var(--g-radius-md, 8px);
  padding: 10px 12px;
  background: var(--g-bg-subtle);
}
.ce-group__head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px; }
.ce-group__title { font-size: 12px; font-weight: var(--g-fw-semibold); color: var(--g-text-3); letter-spacing: 0.04em; }
.ce-group__del { padding: 0; height: auto; }
.ce-chips { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.ce-chip {
  display: inline-flex; align-items: center;
  border: 1px solid var(--g-primary, #1677ff);
  border-radius: 999px;
  padding: 0 2px 0 4px; height: 28px;
  background: color-mix(in srgb, var(--g-primary, #1677ff) 8%, transparent);
}
.ce-chip__label { font-size: 13px; padding: 0 2px; color: var(--g-text-1); }
.ce-chip__warn { font-style: normal; font-size: 11px; color: var(--g-warning, #d48806); }
.ce-chip__mv, .ce-chip__x {
  border: none; background: transparent; cursor: pointer;
  width: 20px; height: 24px; line-height: 1; color: var(--g-text-3); font-size: 15px; padding: 0;
}
.ce-chip__mv:disabled { color: var(--g-text-5, #ccc); cursor: not-allowed; }
.ce-chip__mv:hover:not(:disabled), .ce-chip__x:hover { color: var(--g-primary, #1677ff); }
.ce-chip__x { font-size: 16px; }
.ce-chip__x:hover { color: var(--g-danger, #ff4d4f); }
.ce-sample { margin-top: 8px; font-size: 12px; color: var(--g-text-2); }
.ce-actions { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.ce-presets { font-size: 12px; color: var(--g-text-3); }
.ce-preview { margin-top: 4px; padding-top: 10px; border-top: 1px dashed var(--g-border, #eee); }
.ce-preview__head { font-size: 12px; color: var(--g-text-3); margin-bottom: 6px; font-weight: var(--g-fw-semibold); }

.manual-editor { display: flex; flex-direction: column; gap: 8px; }
.me-actions { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.me-count { font-size: 13px; color: var(--g-text-2); margin-right: auto; }
.me-count b { color: var(--g-text-1); }
.me-ignored { color: var(--g-warning, #d48806); font-size: 12px; }
@media (max-width: 480px) {
  .expand-config > :deep(.ant-radio-group) { display: grid; grid-template-columns: 1fr; }
  .expand-config > :deep(.ant-radio-button-wrapper) { border-left-width: 1px; border-radius: 0; text-align: center; }
  .expand-config > :deep(.ant-radio-button-wrapper:first-child) { border-radius: var(--g-radius-sm) var(--g-radius-sm) 0 0; }
  .expand-config > :deep(.ant-radio-button-wrapper:last-child) { border-radius: 0 0 var(--g-radius-sm) var(--g-radius-sm); }
  .ce-group__head { align-items: flex-start; }
}
</style>
