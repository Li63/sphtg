<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="02 创作准备"
      title="问卷问答 · 快速建知识库"
      subtitle="像聊天一样回答几组问题,AI 自动整理成企业知识库;答不上来的标「待补」,运营会帮你查证补齐"
    />

    <a-spin :spinning="loading">
      <template v-if="view">
        <!-- 回看历史轮:只读提示 -->
        <a-alert v-if="viewingHistory" type="info" show-icon class="mb-3">
          <template #message>
            正在回看第 {{ qnr.seq_no }} 轮问卷(只读,已归档)
            <a-button size="small" type="link" @click="backToCurrent">返回当前问卷</a-button>
          </template>
        </a-alert>

        <!-- 顶部:状态 + 进度 + 行业 -->
        <a-card :bordered="false" class="mb-3">
          <div class="qnr-top">
            <div class="qnr-top__left">
              <a-steps :current="stepIndex" size="small" class="qnr-steps">
                <a-step title="答必答题" />
                <a-step title="行业选答" />
                <a-step title="AI 拼装预览" />
                <a-step title="确认入库" />
              </a-steps>
            </div>
            <div class="qnr-top__right">
              <a-tag color="blue">第 {{ qnr.seq_no }} 轮</a-tag>
              <span class="qnr-progress" :class="{ 'qnr-progress--done': view.required_done === view.required_total }">
                必答 {{ view.required_done }}/{{ view.required_total }}
              </span>
              <a-tag v-if="view.pending_keys.length" color="orange">待补 {{ view.pending_keys.length }} 项</a-tag>
              <a-tag v-if="qnr.status === 'confirmed'" color="green">本轮已入库</a-tag>
              <a-button size="small" @click="openHistory">历史轮次</a-button>
            </div>
          </div>
          <div class="qnr-industry">
            <span class="qnr-industry__label">所在行业</span>
            <a-input
              v-model:value="industry"
              placeholder="如:口腔医疗 / 装修装饰 / 少儿编程培训(选答题按它出)"
              style="max-width: 360px"
              :disabled="readonly"
              @blur="saveIndustry"
            />
            <span class="qnr-hint">写具体一点,AI 会按这个行业给你出更贴的选答题、补默认内容。</span>
          </div>
          <a-alert
            v-if="view.pending_keys.length && !readonly"
            type="warning"
            show-icon
            class="mt-2"
            message="有标记「待补」的硬事实"
            description="答不上来的问题(精确成立时间、资质编号等)已标待补,我们的运营会通过公开渠道查证后帮你补齐;补齐前也可以先提交、先拼装,入库前核对即可。"
          />
        </a-card>

        <!-- 已入库完成态:保留本轮内容可回看;不满意可显式开新一轮(改填/重新填) -->
        <a-card v-if="qnr.status === 'confirmed' && !viewingHistory" :bordered="false" class="mb-3">
          <a-result status="success" title="本轮问卷内容已入库"
            sub-title="拼装的知识内容已进入企业知识库(按板块自动归类),文章生成会自动引用。如对生成效果不满意,可重新填写问卷:本轮的答案和结果都会保留,新一轮入库时会自动替换本轮生成的同板块内容,不会重复堆积。">
            <template #extra>
              <a-button type="primary" :loading="renewing" @click="onRenew(true)">改填:基于本轮答案调整(推荐)</a-button>
              <a-popconfirm
                title="确定不带本轮答案、从空白开始重新填?开启后本轮答案仍可在「历史轮次」里回看。"
                ok-text="从空白开始"
                cancel-text="再想想"
                @confirm="onRenew(false)"
              >
                <a-button :loading="renewing">从空白重新填</a-button>
              </a-popconfirm>
              <a-button @click="$router.push({ name: 'knowledge' })">去知识库查看</a-button>
            </template>
          </a-result>
        </a-card>

        <!-- 必答区:按板块分组(confirmed/历史轮以只读态展示,答案与结果保持可回看) -->
          <a-card :bordered="false" class="mb-3">
            <template #title>
              必答区({{ view.required_total }} 题)
              <span class="card-sub">都是张嘴能答的问题,不用写成文章;每题「作答」或「答不上来标待补」二选一,全部处理完才能提交</span>
            </template>
            <div v-for="group in requiredByBoard" :key="group.board.key" class="qnr-board">
              <div class="qnr-board__head">
                <span class="qnr-board__label">{{ group.board.label }}</span>
                <span class="qnr-board__count">{{ doneInGroup(group) }}/{{ group.questions.length }}</span>
              </div>
              <div v-for="qu in group.questions" :key="qu.key" class="qnr-q" :class="{ 'qnr-q--missing': view.missing_keys.includes(qu.key) }">
                <div class="qnr-q__text">
                  {{ qu.text }}
                  <a-tag v-if="qu.hard" color="orange" class="qnr-q__hard">硬事实·可待补</a-tag>
                </div>
                <a-textarea
                  v-model:value="answersLocal[qu.key].answer"
                  :placeholder="qu.hint || '随口答就行'"
                  :auto-size="{ minRows: 1, maxRows: 5 }"
                  :disabled="readonly"
                  @blur="saveAnswer(qu.key)"
                />
                <label class="qnr-q__pending">
                  <a-checkbox
                    :checked="answersLocal[qu.key].pending && !answersLocal[qu.key].answer"
                    :disabled="readonly || !!answersLocal[qu.key].answer"
                    @change="(e: any) => togglePending(qu.key, e.target.checked)"
                  />
                  <span>答不上来,标记待补(由运营查证补齐)</span>
                  <a-tag v-if="answersLocal[qu.key].pending && !answersLocal[qu.key].answer" color="orange">待补</a-tag>
                </label>
              </div>
            </div>
          </a-card>

          <!-- 选答区:AI 按行业出题 -->
          <a-card :bordered="false" class="mb-3">
            <template #title>
              选答区(按行业出题,可不答)
              <span class="card-sub">答得越多,知识库越厚;同行业共用一套题</span>
            </template>
            <template #extra>
              <a-space>
                <a-button :loading="optLoading" :disabled="readonly" @click="genOptional(false)">
                  {{ qnr.optional_questions.length ? '重新拉取行业题' : 'AI 生成行业选答题' }}
                </a-button>
                <a-tooltip title="不用行业缓存,强制让 AI 重新出一套(会覆盖当前选答题,已答的同题号答案保留)">
                  <a-button v-if="qnr.optional_questions.length" size="small" type="text" :loading="optLoading" :disabled="readonly" @click="genOptional(true)">
                    换一套
                  </a-button>
                </a-tooltip>
              </a-space>
            </template>
            <a-empty v-if="!qnr.optional_questions.length" :image="undefined" description="先填好上面的「所在行业」,再点右上「AI 生成行业选答题」" />
            <template v-else>
              <div v-for="qu in qnr.optional_questions" :key="qu.key" class="qnr-q">
                <div class="qnr-q__text">
                  {{ qu.text }}
                  <a-tag class="qnr-q__board">{{ boardLabel(qu.board) }}</a-tag>
                </div>
                <a-textarea
                  v-model:value="answersLocal[qu.key].answer"
                  :placeholder="qu.hint || '可不答'"
                  :auto-size="{ minRows: 1, maxRows: 5 }"
                  :disabled="readonly"
                  @blur="saveAnswer(qu.key)"
                />
              </div>
            </template>
          </a-card>

          <!-- 提交 / 拼装(只读态不显示动作) -->
          <a-card v-if="!readonly" :bordered="false" class="mb-3">
            <div class="qnr-actions">
              <template v-if="qnr.status === 'draft'">
                <a-tooltip :title="view.can_submit ? '' : `必答区还有 ${view.missing_keys.length} 题未处理(作答或标待补)`">
                  <a-button type="primary" size="large" :disabled="!view.can_submit" :loading="submitting" @click="onSubmit">
                    提交问卷
                  </a-button>
                </a-tooltip>
                <span class="qnr-hint">提交后即可让 AI 拼装知识内容;提交前必答区每题都要「作答」或「标待补」。</span>
              </template>
              <template v-else>
                <a-button type="primary" size="large" :loading="assembling" @click="onAssemble">
                  {{ qnr.drafts.length ? '重新拼装(按最新答案)' : 'AI 拼装知识内容' }}
                </a-button>
                <span class="qnr-hint">
                  按 8 个知识板块逐个拼装,约 1-2 分钟;没有答案的板块会按行业默认内容兜底并明确标注。拼装后仍可回头改答案再重拼。
                </span>
              </template>
            </div>
          </a-card>

          <!-- 草稿预览:确认无误再入库 -->
          <a-card v-if="qnr.drafts.length" :bordered="false" class="mb-3">
            <template #title>
              拼装结果预览({{ qnr.drafts.length }} 个板块)
              <span class="card-sub">可直接修改标题与内容;确认无误后一键入库,进入企业知识库供文章生成引用</span>
            </template>
            <div class="draft-grid">
              <div v-for="(d, i) in draftsLocal" :key="d.board" class="draft-card" :class="{ 'draft-card--fallback': d.fallback }">
                <div class="draft-card__head">
                  <a-tag :color="d.fallback ? 'orange' : 'blue'">{{ d.board_label }}</a-tag>
                  <a-tag v-if="d.fallback" color="orange">行业默认兜底 · 请核实</a-tag>
                  <a-tag v-if="d.knowledge_id" color="green">已入库 #{{ d.knowledge_id }}</a-tag>
                </div>
                <a-input v-model:value="d.title" class="mt-2" :maxlength="60" :disabled="readonly" @blur="saveDrafts" />
                <a-textarea
                  v-model:value="d.content"
                  class="mt-2"
                  :auto-size="{ minRows: 4, maxRows: 12 }"
                  :disabled="readonly"
                  @blur="saveDrafts"
                />
                <div v-if="d.fallback" class="draft-card__warn">
                  该板块问卷里没有可用答案,以上为按「{{ qnr.industry || '所在行业' }}」常识生成的通用内容 —— 入库前请核实改写,或回到上方补答后重新拼装。
                </div>
                <span class="sr-only">{{ i }}</span>
              </div>
            </div>
            <div v-if="!readonly" class="qnr-actions mt-3">
              <a-popconfirm
                title="确认把以上全部板块内容正式写入企业知识库?此前问卷入库的同板块内容将被本轮内容替换。"
                ok-text="确认入库"
                cancel-text="再看看"
                @confirm="onConfirm"
              >
                <a-button type="primary" size="large" :loading="confirming">确认无误,正式入库</a-button>
              </a-popconfirm>
              <span class="qnr-hint">入库后本轮问卷完成;效果不满意可开新一轮改填,重新入库会替换本轮内容。</span>
            </div>
          </a-card>
      </template>
    </a-spin>

    <!-- 历史轮次:全部保留,随时回看 -->
    <a-drawer v-model:open="historyOpen" title="历史轮次" placement="right" :width="440">
      <a-spin :spinning="historyLoading">
        <a-empty v-if="!historyLoading && !rounds.length" description="还没有问卷记录" />
        <div v-for="r in rounds" :key="r.id" class="round-item">
          <div class="round-item__main">
            <div class="round-item__title">
              第 {{ r.seq_no }} 轮
              <a-tag :color="ROUND_STATUS_META[r.status]?.color">{{ ROUND_STATUS_META[r.status]?.label || r.status }}</a-tag>
              <a-tag v-if="r.id === currentViewId" color="blue">当前查看</a-tag>
            </div>
            <div class="round-item__meta">
              已答 {{ r.answered }} 题 · 入库 {{ r.stored }} 条
              <template v-if="r.industry"> · {{ r.industry }}</template>
            </div>
            <div class="round-item__meta">
              {{ r.confirmed_at ? `入库于 ${fmtTime(r.confirmed_at)}` : `创建于 ${fmtTime(r.created_at)}` }}
            </div>
          </div>
          <a-button size="small" :disabled="r.id === currentViewId" @click="viewRound(r.id)">查看</a-button>
        </div>
      </a-spin>
    </a-drawer>
  </div>
</template>

<script setup lang="ts">
// 知识库「问卷问答」向导页:必答(板块分组)→ 行业选答(AI 出题)→ 提交 → AI 拼装 → 预览修订 → 确认入库。
// 答案失焦即存(部分保存),运营经「代入企业」在同一页面补「待补」项 —— 不做单独的运营端页面。
// 可重复填写:入库后本轮保留可回看;效果不满意可开新一轮(改填=带上一轮答案 / 重新填=空白),
// 新一轮入库时替换上一轮生成的同板块内容;历史轮次全部保留、抽屉里随时只读回看。
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import {
  knowledgeQnrApi,
  type QnrAnswer,
  type QnrDraft,
  type QnrQuestion,
  type QnrRound,
  type QnrStatus,
  type QnrView,
} from '@/api/knowledgeQnr'
import { useAIReadinessStore } from '@/stores/aiReadiness'
import { formatDateTimeMinute } from '@/utils/dateTime'

const loading = ref(false)
const view = ref<QnrView | null>(null)
const qnr = computed(() => view.value!.questionnaire)
// 只读:已入库的轮次(含回看的历史轮——历史轮必然 confirmed)
const readonly = computed(() => qnr.value?.status === 'confirmed')
// 最新一轮 id;当前展示的不是它 = 在回看历史
const latestId = ref(0)
const viewingHistory = computed(() => !!view.value && qnr.value.id !== latestId.value)
// 当前展示轮 id(抽屉在 v-if="view" 之外,不能经 qnr 取——qnr 内部有 view 非空断言)
const currentViewId = computed(() => view.value?.questionnaire.id ?? 0)

// 本地答案缓存(v-model 直绑;失焦时逐题保存)。用 reactive 映射保证每个 key 都有对象可绑。
const answersLocal = reactive<Record<string, QnrAnswer>>({})
const industry = ref('')
const draftsLocal = ref<QnrDraft[]>([])

const stepIndex = computed(() => {
  switch (qnr.value?.status) {
    case 'submitted':
      return 2
    case 'assembled':
      return 2
    case 'confirmed':
      return 3
    default:
      return 0
  }
})

function boardLabel(key: string) {
  return view.value?.boards.find((b) => b.key === key)?.label || key
}

const requiredByBoard = computed(() => {
  if (!view.value) return []
  return view.value.boards
    .map((b) => ({
      board: b,
      questions: qnr.value.required_questions.filter((q) => q.board === b.key),
    }))
    .filter((g) => g.questions.length > 0)
})

function doneInGroup(g: { questions: QnrQuestion[] }) {
  return g.questions.filter((q) => {
    const a = answersLocal[q.key]
    return a && (a.answer.trim() !== '' || a.pending)
  }).length
}

function hydrate(v: QnrView) {
  view.value = v
  industry.value = v.questionnaire.industry
  // 先清残留 key:切换轮次时,上一轮的选答题 key(opt_N)与新轮同名不同题,残留答案会串轮
  for (const k of Object.keys(answersLocal)) delete answersLocal[k]
  const all = [...v.questionnaire.required_questions, ...v.questionnaire.optional_questions]
  for (const q of all) {
    const saved = v.questionnaire.answers[q.key]
    answersLocal[q.key] = { answer: saved?.answer || '', pending: saved?.pending || false }
  }
  draftsLocal.value = v.questionnaire.drafts.map((d) => ({ ...d }))
}

async function reload() {
  loading.value = true
  try {
    const { data } = await knowledgeQnrApi.get()
    hydrate(data)
    latestId.value = data.questionnaire.id
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

// ── 重复填写:开新一轮(改填/重新填)+ 历史轮次回看 ──────────────
const renewing = ref(false)
async function onRenew(inherit: boolean) {
  renewing.value = true
  try {
    const { data } = await knowledgeQnrApi.renew(inherit)
    hydrate(data)
    latestId.value = data.questionnaire.id
    message.success(
      inherit
        ? `已开启第 ${data.questionnaire.seq_no} 轮:上一轮的答案已带入,修改后重新提交、拼装即可`
        : `已开启第 ${data.questionnaire.seq_no} 轮空白问卷`,
    )
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '开启新一轮失败')
  } finally {
    renewing.value = false
  }
}

const ROUND_STATUS_META: Record<QnrStatus, { label: string; color: string }> = {
  draft: { label: '填写中', color: 'default' },
  submitted: { label: '已提交', color: 'processing' },
  assembled: { label: '待确认入库', color: 'purple' },
  confirmed: { label: '已入库', color: 'green' },
}

const fmtTime = (value?: string) => formatDateTimeMinute(value)

const historyOpen = ref(false)
const historyLoading = ref(false)
const rounds = ref<QnrRound[]>([])
async function openHistory() {
  historyOpen.value = true
  historyLoading.value = true
  try {
    rounds.value = (await knowledgeQnrApi.history()).data.rounds
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '历史轮次加载失败')
  } finally {
    historyLoading.value = false
  }
}

async function viewRound(id: number) {
  historyOpen.value = false
  if (id === currentViewId.value) return
  loading.value = true
  try {
    hydrate((await knowledgeQnrApi.getOne(id)).data)
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

function backToCurrent() {
  void viewRound(latestId.value)
}

// ── 逐题保存(失焦即存,轻量无感) ─────────────────────────────
async function saveAnswer(key: string) {
  if (readonly.value) return
  const a = answersLocal[key]
  if (!a) return
  try {
    const { data } = await knowledgeQnrApi.saveAnswers(qnr.value.id, {
      answers: { [key]: { answer: a.answer, pending: a.pending && !a.answer.trim() ? true : false } },
    })
    // 只刷进度类派生字段,不整体 hydrate(避免打断用户输入焦点)
    view.value!.missing_keys = data.missing_keys
    view.value!.pending_keys = data.pending_keys
    view.value!.can_submit = data.can_submit
    view.value!.required_done = data.required_done
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  }
}

function togglePending(key: string, checked: boolean) {
  const a = answersLocal[key]
  if (!a) return
  a.pending = checked
  if (checked) a.answer = ''
  void saveAnswer(key)
}

async function saveIndustry() {
  if (readonly.value) return
  if ((industry.value || '') === (qnr.value.industry || '')) return
  try {
    const { data } = await knowledgeQnrApi.saveAnswers(qnr.value.id, { industry: industry.value, answers: {} })
    view.value!.questionnaire.industry = data.questionnaire.industry
    message.success('行业已保存')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  }
}

// ── AI 出选答题 / 提交 / 拼装 / 入库 ──────────────────────────
const optLoading = ref(false)
async function genOptional(force: boolean) {
  if (!industry.value.trim()) {
    message.warning('请先填写「所在行业」,选答题按行业动态生成')
    return
  }
  await saveIndustry()
  optLoading.value = true
  try {
    const { data } = await knowledgeQnrApi.generateOptional(qnr.value.id, force)
    hydrate(data)
    message.success(`已生成 ${data.questionnaire.optional_questions.length} 道「${industry.value}」行业选答题`)
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || 'AI 出题失败')
  } finally {
    optLoading.value = false
  }
}

const submitting = ref(false)
async function onSubmit() {
  submitting.value = true
  try {
    const { data } = await knowledgeQnrApi.submit(qnr.value.id)
    hydrate(data)
    message.success('问卷已提交,现在可以让 AI 拼装知识内容了')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '提交失败')
  } finally {
    submitting.value = false
  }
}

const assembling = ref(false)
async function onAssemble() {
  assembling.value = true
  try {
    const { data } = await knowledgeQnrApi.assemble(qnr.value.id)
    hydrate(data)
    message.success('拼装完成,请在下方逐板块预览确认')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '拼装失败,请重试')
  } finally {
    assembling.value = false
  }
}

let draftSaveTimer: number | undefined
function saveDrafts() {
  if (readonly.value || !draftsLocal.value.length) return
  // 失焦触发,轻防抖合并连续编辑
  window.clearTimeout(draftSaveTimer)
  draftSaveTimer = window.setTimeout(async () => {
    try {
      await knowledgeQnrApi.saveDrafts(qnr.value.id, draftsLocal.value)
    } catch (e) {
      message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '草稿保存失败')
    }
  }, 400)
}

const confirming = ref(false)
async function onConfirm() {
  confirming.value = true
  try {
    // 确认前把最后的编辑落库
    await knowledgeQnrApi.saveDrafts(qnr.value.id, draftsLocal.value)
    const { data } = await knowledgeQnrApi.confirm(qnr.value.id)
    hydrate(data.detail)
    // 知识库有新内容:让 AI 准备度徽章下次重新拉
    useAIReadinessStore().invalidate()
    message.success(
      data.replaced > 0
        ? `已入库:替换上一轮内容 ${data.replaced} 条、新增 ${data.created} 条,文章生成将自动引用`
        : `已入库 ${data.created} 条知识内容,文章生成将自动引用`,
    )
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '入库失败')
  } finally {
    confirming.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }
.mt-2 { margin-top: 8px; }
.mt-3 { margin-top: 12px; }
.card-sub {
  margin-left: 10px;
  font-size: 12px;
  font-weight: 400;
  color: var(--g-text-3, #94a3b8);
}
.qnr-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
}
.qnr-steps { max-width: 620px; }
.qnr-top__right {
  display: flex;
  align-items: center;
  gap: 8px;
}
.qnr-progress {
  font-weight: 600;
  color: var(--g-warning, #d4860b);
}
.qnr-progress--done { color: #16a34a; }
.qnr-industry {
  margin-top: 12px;
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.qnr-industry__label { font-weight: 600; }
.qnr-hint {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.qnr-board { margin-bottom: 6px; }
.qnr-board__head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 0;
  border-bottom: 1px dashed var(--g-border-2, #e2e8f0);
  margin-bottom: 8px;
}
.qnr-board__label { font-weight: 600; }
.qnr-board__count {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.qnr-q {
  padding: 8px 10px;
  border-radius: 8px;
  margin-bottom: 8px;
}
.qnr-q--missing { background: #fffbeb; }
.qnr-q__text {
  margin-bottom: 6px;
  font-size: 13px;
}
.qnr-q__hard { margin-left: 6px; }
.qnr-q__board { margin-left: 6px; font-size: 11px; }
.qnr-q__pending {
  margin-top: 6px;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  cursor: pointer;
}
.qnr-actions {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
}
.draft-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(340px, 1fr));
  gap: 12px;
}
.draft-card {
  border: 1px solid var(--g-border-2, #e2e8f0);
  border-radius: 10px;
  padding: 12px;
}
.draft-card--fallback { border-color: #ffd591; background: #fffcf5; }
.draft-card__head {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}
.draft-card__warn {
  margin-top: 8px;
  font-size: 12px;
  color: #d4860b;
}
.round-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 4px;
  border-bottom: 1px solid var(--g-border-2, #e2e8f0);
}
.round-item:last-child { border-bottom: none; }
.round-item__title {
  font-weight: 600;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.round-item__meta {
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.sr-only { display: none; }
@media (max-width: 768px) {
  .qnr-top { align-items: stretch; }
  .qnr-steps { width: 100%; max-width: none; }
  .qnr-top__right { flex-wrap: wrap; }
  .draft-grid { grid-template-columns: 1fr; }
}
@media (max-width: 480px) {
  .qnr-actions { align-items: stretch; flex-direction: column; gap: 8px; }
  .round-item { align-items: flex-start; flex-direction: column; }
}
</style>
