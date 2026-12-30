<!--
  MetricAutomationConfigView 我的自动评测配置。

  设计:**每个企业唯一一条**(后端按 tenant_id upsert)。
  - 未配置:展示"启用自动评测"引导,点击 → 进入编辑模式(可选 AI 自动填)
  - 已配置:直接编辑现有配置
  - 保存后审核状态自动重置为 pending,需超管 approve 才能勾"启用"

  与 MetricTaskCreateView 共用同一组品牌信息字段(用户填一次即可)。
-->
<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="06 效果监测"
      title="自动监测"
      subtitle="设定一份持续监测的品牌测效果任务,审核通过后由系统按周期自动跑"
    >
      <template #actions>
        <a-space>
          <a-button @click="$router.push('/metric-dashboard')">
            <template #icon><LeftOutlined /></template>
            返回看板
          </a-button>
          <a-button v-if="existing && authStore.canManage" type="primary" :loading="aiFilling" @click="onAIPrefill">
            <template #icon><ThunderboltOutlined /></template>
            AI 重新填写
          </a-button>
        </a-space>
      </template>
    </PageHeader>

    <a-alert
      v-if="desktopMonitorOnly"
      type="info"
      show-icon
      class="mt-3"
      message="自动监测任务将由本地桌面客户端领取执行，服务器负责最终评分"
      :description="desktopOnlyReason || '请保持本地桌面客户端在线并开启「AI 自动监测」，定时触发的监测任务会自动下发到本地执行并回传结果评分。'"
    />

    <!-- 已配置时:状态总览 -->
    <a-card v-if="existing" class="mt-3 status-card">
      <a-row :gutter="16" align="middle">
        <a-col :xs="24" :sm="6">
          <div class="status-block">
            <div class="status-label">审核状态</div>
            <a-tag :color="reviewColor[existing.review_status]" class="status-tag">
              {{ reviewLabel[existing.review_status] }}
            </a-tag>
          </div>
        </a-col>
        <a-col :xs="24" :sm="6">
          <div class="status-block">
            <div class="status-label">启用状态</div>
            <a-switch
              v-if="authStore.canManage"
              :checked="existing.enabled === 1"
              :disabled="existing.review_status !== 'approved'"
              @change="(c: boolean) => onToggle(c)"
            />
            <a-tag v-else :color="existing.enabled === 1 ? 'green' : 'default'">
              {{ existing.enabled === 1 ? '运行中' : '已暂停' }}
            </a-tag>
            <span v-if="authStore.canManage" class="hint ml-2">{{ existing.enabled === 1 ? '运行中' : '已暂停' }}</span>
          </div>
        </a-col>
        <a-col :xs="24" :sm="6">
          <div class="status-block">
            <div class="status-label">下次计划时间</div>
            <span class="value">{{ existing.next_run_at ? fmtTime(existing.next_run_at) : '—' }}</span>
          </div>
        </a-col>
        <a-col :xs="24" :sm="6">
          <div class="status-block">
            <div class="status-label">最近运行</div>
            <span class="value">{{ existing.last_run_at ? fmtTime(existing.last_run_at) : '尚未运行' }}</span>
          </div>
        </a-col>
      </a-row>
      <a-alert
        v-if="existing.review_status === 'rejected' && existing.review_note"
        type="error"
        class="mt-3"
        show-icon
        :message="`已驳回:${existing.review_note}`"
      />
      <a-alert
        v-else-if="existing.review_status === 'pending'"
        type="info"
        class="mt-3"
        show-icon
        message="已提交,等待超管审核。审核通过后可启用执行。"
      />
    </a-card>

    <!-- 未配置时:引导 + AI 一键 -->
    <a-card v-else class="mt-3">
      <a-empty description="尚未配置自动评测">
        <a-space v-if="authStore.canManage">
          <a-button type="primary" :loading="aiFilling" @click="onAIPrefill">
            <template #icon><ThunderboltOutlined /></template>
            AI 一键自动生成
          </a-button>
          <a-button @click="initEmpty">手动填写</a-button>
        </a-space>
      </a-empty>
    </a-card>

    <!-- 表单(初始化后展示) -->
    <SectionCard v-if="formReady" title="配置内容" class="mt-3">
      <a-form layout="vertical" :disabled="authStore.readOnly">
        <a-row :gutter="16">
          <a-col :span="12">
            <a-form-item label="配置名称" required>
              <a-input v-model:value="form.name" placeholder="例如:每周一 GEO 健康度" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="备注">
              <a-input v-model:value="form.description" />
            </a-form-item>
          </a-col>

          <a-col :span="24">
            <a-divider orientation="left">品牌信息</a-divider>
          </a-col>
          <a-col :span="12">
            <a-form-item label="品牌名称" required>
              <a-input v-model:value="form.brand_name" />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="品牌别名(英文名/简称/产品名)">
              <a-select v-model:value="form.brand_aliases" mode="tags" placeholder="回车分隔" />
              <div class="hint">
                <template v-if="form.eval_kind === 'branded'">口碑测评:别名与品牌名一样,可出现在提问里</template>
                <template v-else>仅用于测曝光与从提问里排除品牌名;提问内容由下方 关键词矩阵/知识库/标题 智能生成</template>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="24">
            <a-form-item label="测评类型" required>
              <a-radio-group v-model:value="form.eval_kind" button-style="solid">
                <a-radio-button value="unbranded">可见度测评</a-radio-button>
                <a-radio-button value="branded">口碑 / 品牌词测评</a-radio-button>
              </a-radio-group>
              <div class="hint">
                <template v-if="form.eval_kind === 'branded'">直接问 AI 对本品牌的评价(提问<b>带品牌名</b>),测口碑情感(正/中/负)。</template>
                <template v-else>默认。问泛需求问题(提问<b>不带品牌名</b>),测 AI 是否<b>主动推荐</b>你 —— 衡量可见度/曝光率。</template>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="关联企业知识库(可选)">
              <div style="display: flex; gap: 8px; margin-bottom: 8px">
                <a-select
                  v-model:value="kbCatFilter"
                  allow-clear
                  :options="kbCatOpts"
                  placeholder="先按分类筛选(可选,留空=全部分类)"
                  style="flex: 1"
                  @change="reloadKbOpts"
                />
                <a-button :disabled="authStore.readOnly || !kbOpts.length" @click="selectAllKbInCategory">全选本分类</a-button>
              </div>
              <a-select
                v-model:value="form.knowledge_base_ids"
                mode="multiple"
                :options="kbOpts"
                placeholder="不选 = 从全部知识库 RAG"
                :filter-option="filterByLabel"
              />
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item :label="`关键词矩阵(可多选,最多 ${MAX_MATRICES} 个;不选=用全部)`">
              <a-select
                v-model:value="form.keyword_group_ids"
                mode="multiple"
                :options="kwOpts"
                placeholder="不选 = 用本企业全部矩阵"
                :filter-option="filterByLabel"
              />
              <div class="hint">
                <span class="pool-badge">本词池共 <b>{{ poolCapped ? '≥' : '' }}{{ poolTotal }}</b> 个词</span>
                所选矩阵展开 + 去重后的关键词总量;每个词由 AI 改写成 1 条自然提问(不出现品牌名)。
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="选词方式 + 每次条数">
              <a-radio-group v-model:value="form.keyword_strategy">
                <a-radio-button value="rotate">轮询·推荐</a-radio-button>
                <a-radio-button value="random">随机</a-radio-button>
                <a-radio-button value="all">顺序</a-radio-button>
              </a-radio-group>
              <a-input-number
                v-model:value="form.question_count"
                :min="1"
                :max="QUESTION_CAP"
                class="ml-2"
                addon-before="每次"
                addon-after="条"
              />
              <a-button
                v-if="poolTotal > 0"
                size="small"
                class="ml-2"
                @click="form.question_count = Math.min(poolTotal, QUESTION_CAP)"
              >全选词池(≤{{ QUESTION_CAP }})</a-button>
              <div class="hint">
                <template v-if="form.keyword_strategy === 'rotate'">每次取「最久没做 / 从没做过」的 N 个词,定时多跑几次自动<b>覆盖全池</b> + 周期复测(持续监测推荐)。</template>
                <template v-else-if="form.keyword_strategy === 'random'">每次从词池随机取 N 个词(抽样)。</template>
                <template v-else>每次取词池<b>前 N 个</b>词(矩阵靠前=优先,确定性)。</template>
                <span class="eff-badge">每次生成 <b>{{ effectiveQuestions }}</b> 条 = 覆盖 {{ effectiveQuestions }} 个词</span>
                <span
                  v-if="form.keyword_strategy === 'rotate' && poolTotal > effectiveQuestions"
                  class="pool-badge"
                >词池 {{ poolCapped ? '≥' : '' }}{{ poolTotal }} 词 · 约 {{ Math.ceil(poolTotal / Math.max(1, effectiveQuestions)) }} 次覆盖一遍</span>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="出题方式">
              <a-radio-group v-model:value="form.question_mode">
                <a-radio-button value="ai">AI 改写提问</a-radio-button>
                <a-radio-button value="direct">直接用拓词</a-radio-button>
              </a-radio-group>
              <div class="hint">
                <template v-if="form.question_mode === 'ai'">每个拓词交 AI 改写成一条自然口吻的提问(默认)。</template>
                <template v-else>直接把拓词原文当提问去问,不经 AI 二次改写 —— 更贴你配的词(需有关键词矩阵)。</template>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="检测平台" required>
              <a-checkbox-group v-model:value="form.platforms" class="plat-group">
                <div v-for="p in platforms" :key="p.code" class="plat-row">
                  <a-tooltip
                    :title="platformHint(p)"
                    placement="top"
                  >
                    <a-checkbox :value="p.code" :disabled="!isPlatformSelectable(p)">
                      {{ p.name }}
                      <span v-if="platformManaged && !isPlatformAvailable(p)" class="plat-unbound">·暂无可用账号（本轮省略）</span>
                      <span v-else-if="!isPlatformSelectable(p)" class="plat-unbound">·未登录</span>
                    </a-checkbox>
                  </a-tooltip>
                </div>
              </a-checkbox-group>
              <div v-if="platforms.length > 0" class="hint">
                已选平台会保留在自动配置中；每轮只问询当时有可用账号的平台。缺号平台本轮省略，账号恢复后可在后续轮次参与。
              </div>
              <div
                v-if="platformManaged && platforms.length > 0 && platforms.every((p) => !isPlatformAvailable(p))"
                class="hint"
              >
                当前所有平台都暂无可用账号；可以保存配置。若执行时仍全部不可用，本轮不会启动。
              </div>
              <div
                v-else-if="!platformManaged && platforms.length > 0 && platforms.every((p) => !isPlatformSelectable(p))"
                class="hint"
              >
                所有平台均未登录,请先在"新建测效果"页绑定账号
              </div>
            </a-form-item>
          </a-col>

          <a-col :span="24">
            <a-divider orientation="left">调度</a-divider>
            <a-alert
              type="info"
              show-icon
              message="自动监测统一在北京时间 18:00～次日 06:00 启动；同一时间到期的任务全站错峰，每 10 分钟启动一个。下方时间用于确定监测周期，白天到期的任务将在当晚执行。"
              class="mb-3"
            />
          </a-col>
          <a-col :span="24">
            <a-form-item label="执行周期" required>
              <a-radio-group
                v-model:value="scheduleMode"
                button-style="solid"
                class="mb-2 sched-modes"
                @change="onScheduleModeChange"
              >
                <a-radio-button value="daily">每天</a-radio-button>
                <a-radio-button value="ndays">每 N 天</a-radio-button>
                <a-radio-button value="hourly">每小时</a-radio-button>
                <a-radio-button value="nhours">每 N 小时</a-radio-button>
                <a-radio-button value="nminutes">每 N 分钟</a-radio-button>
                <a-radio-button value="weekly">每周</a-radio-button>
                <a-radio-button value="monthly">每月</a-radio-button>
                <a-radio-button value="custom">自定义</a-radio-button>
              </a-radio-group>

              <div v-if="scheduleMode === 'daily'" class="cron-row">
                每天
                <a-time-picker
                  v-model:value="schedTime"
                  format="HH:mm"
                  :show-now="false"
                  :allow-clear="false"
                  @change="buildScheduleCron"
                />
                产生一次计划
              </div>

              <div v-else-if="scheduleMode === 'ndays'" class="cron-row">
                每隔
                <a-input-number v-model:value="schedDayInterval" :min="1" :max="31" @change="buildScheduleCron" />
                天,在
                <a-time-picker
                  v-model:value="schedTime"
                  format="HH:mm"
                  :show-now="false"
                  :allow-clear="false"
                  @change="buildScheduleCron"
                />
                执行
              </div>

              <div v-else-if="scheduleMode === 'hourly'" class="cron-row">
                每小时的第
                <a-input-number v-model:value="schedMinuteAt" :min="0" :max="59" @change="buildScheduleCron" />
                分执行
              </div>

              <div v-else-if="scheduleMode === 'nhours'" class="cron-row">
                每隔
                <a-input-number v-model:value="schedHourInterval" :min="1" :max="23" @change="buildScheduleCron" />
                小时,在第
                <a-input-number v-model:value="schedMinuteAt" :min="0" :max="59" @change="buildScheduleCron" />
                分执行
              </div>

              <div v-else-if="scheduleMode === 'nminutes'" class="cron-row">
                每隔
                <a-input-number v-model:value="schedMinuteInterval" :min="1" :max="59" @change="buildScheduleCron" />
                分钟执行一次
              </div>

              <div v-else-if="scheduleMode === 'weekly'" class="cron-row">
                <a-checkbox-group v-model:value="schedWeekdays" @change="buildScheduleCron">
                  <a-checkbox :value="1">周一</a-checkbox>
                  <a-checkbox :value="2">周二</a-checkbox>
                  <a-checkbox :value="3">周三</a-checkbox>
                  <a-checkbox :value="4">周四</a-checkbox>
                  <a-checkbox :value="5">周五</a-checkbox>
                  <a-checkbox :value="6">周六</a-checkbox>
                  <a-checkbox :value="0">周日</a-checkbox>
                </a-checkbox-group>
                <span class="sched-sep">的</span>
                <a-time-picker
                  v-model:value="schedTime"
                  format="HH:mm"
                  :show-now="false"
                  :allow-clear="false"
                  @change="buildScheduleCron"
                />
              </div>

              <div v-else-if="scheduleMode === 'monthly'" class="cron-row">
                每月
                <a-input-number v-model:value="schedMonthDay" :min="1" :max="31" @change="buildScheduleCron" />
                号
                <a-time-picker
                  v-model:value="schedTime"
                  format="HH:mm"
                  :show-now="false"
                  :allow-clear="false"
                  @change="buildScheduleCron"
                />
                执行
              </div>

              <div v-else-if="scheduleMode === 'custom'" class="cron-row">
                <a-input
                  v-model:value="form.schedule_cron"
                  placeholder="0 18 * * 1 = 每周一 18:00 计划"
                  style="max-width: 320px"
                />
                <span class="hint">5 段:分 时 日 月 周</span>
              </div>

              <div v-if="scheduleMode === 'weekly' && schedWeekdays.length === 0" class="hint sched-warn">
                请至少选择一天
              </div>
              <div v-else-if="form.schedule_cron && scheduleMode !== 'custom'" class="hint mt-1">
                按<b>北京时间</b>生成计划 · cron:<code>{{ form.schedule_cron }}</code>
              </div>
            </a-form-item>
          </a-col>
        </a-row>
      </a-form>

      <div v-if="authStore.canManage" class="text-right mt-3">
        <a-space>
          <a-popconfirm v-if="existing" title="确认删除?该自动评测停止执行" @confirm="onDelete">
            <a-button danger>删除配置</a-button>
          </a-popconfirm>
          <a-button type="primary" :loading="saving" :disabled="!canSave" @click="onSave">
            <template #icon><SaveOutlined /></template>
            {{ existing ? '保存(重置审核)' : '提交审核' }}
          </a-button>
        </a-space>
      </div>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { LeftOutlined, SaveOutlined, ThunderboltOutlined } from '@ant-design/icons-vue'
import dayjs, { type Dayjs } from 'dayjs'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import {
  metricApi,
  reviewColor,
  reviewLabel,
  splitPlatforms,
  type MetricAutomationTemplate,
  type PlatformInfo,
} from '@/api/metric'
import { knowledgeApi } from '@/api/knowledge'
import { knowledgeCategoriesApi } from '@/api/knowledgeCategories'
import { keywordGroupsApi } from '@/api/keywordGroups'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/dateTime'
import {
  managedPlatformAvailable,
  metricAccountSource,
  platformSelectable,
  type MetricAccountSource,
} from '@/utils/metricAccountSource'

const authStore = useAuthStore()

const existing = ref<MetricAutomationTemplate | null>(null)
const platforms = ref<PlatformInfo[]>([])
const accountSource = ref<MetricAccountSource>('tenant')
const desktopMonitorOnly = ref(false)
const desktopOnlyReason = ref('')
const platformManaged = computed(() => accountSource.value === 'platform')
const formReady = ref(false)

// 跟 MetricTaskCreateView 同步：企业自有账号需健康，平台托管允许选择暂无账号的平台。
function isPlatformSelectable(p: PlatformInfo): boolean {
  return platformSelectable(p, accountSource.value)
}
function isPlatformAvailable(p: PlatformInfo): boolean {
  return managedPlatformAvailable(p)
}
function platformHint(p: PlatformInfo): string {
  if (platformManaged.value && !isPlatformAvailable(p)) {
    return `${p.bindable_reason ? `${p.bindable_reason}；` : ''}启动时若仍无可用账号，本轮省略该平台；配置保留，账号恢复后可在后续轮次参与`
  }
  return !isPlatformSelectable(p) ? p.bindable_reason || '未绑定该平台账号' : ''
}

const aiFilling = ref(false)
const saving = ref(false)

// ── 宝塔式调度选择器(纯前端生成标准 5 段 cron;服务器时区已是 Asia/Shanghai,
//    故直接按北京时间生成、无需任何时区换算) ──────────────────────────────
type ScheduleMode = 'daily' | 'ndays' | 'hourly' | 'nhours' | 'nminutes' | 'weekly' | 'monthly' | 'custom'
const scheduleMode = ref<ScheduleMode>('daily')
const schedTime = ref<Dayjs>(dayjs('18:00', 'HH:mm')) // daily/ndays/weekly/monthly 的「时:分」
const schedMinuteAt = ref<number>(0) // hourly/nhours 的「第几分」
const schedDayInterval = ref<number>(1)
const schedHourInterval = ref<number>(1)
const schedMinuteInterval = ref<number>(30)
const schedWeekdays = ref<number[]>([1])
const schedMonthDay = ref<number>(1)

function clampMinute(n: number): number {
  const v = Math.round(Number(n))
  if (!Number.isFinite(v)) return 0
  return Math.min(59, Math.max(0, v))
}

// buildScheduleCron 把当前选择写回 form.schedule_cron(custom 模式不覆盖,由用户直接编辑)。
function buildScheduleCron() {
  const t = schedTime.value || dayjs('18:00', 'HH:mm')
  const hh = t.hour()
  const mm = t.minute()
  switch (scheduleMode.value) {
    case 'daily':
      form.schedule_cron = `${mm} ${hh} * * *`
      break
    case 'ndays':
      form.schedule_cron = `${mm} ${hh} */${Math.max(1, schedDayInterval.value || 1)} * *`
      break
    case 'hourly':
      form.schedule_cron = `${clampMinute(schedMinuteAt.value)} * * * *`
      break
    case 'nhours':
      form.schedule_cron = `${clampMinute(schedMinuteAt.value)} */${Math.max(1, schedHourInterval.value || 1)} * * *`
      break
    case 'nminutes':
      form.schedule_cron = `*/${Math.max(1, schedMinuteInterval.value || 1)} * * * *`
      break
    case 'weekly':
      if (!schedWeekdays.value.length) {
        form.schedule_cron = '' // 没选任何一天 → 置空,canSave 会拦住保存
        break
      }
      form.schedule_cron = `${mm} ${hh} * * ${[...schedWeekdays.value].sort((a, b) => a - b).join(',')}`
      break
    case 'monthly':
      form.schedule_cron = `${mm} ${hh} ${Math.min(31, Math.max(1, schedMonthDay.value || 1))} * *`
      break
    case 'custom':
      // 用户在输入框直接编辑 form.schedule_cron,这里不动
      break
  }
}

function onScheduleModeChange() {
  if (scheduleMode.value !== 'custom') buildScheduleCron()
}

// parseScheduleCron 反向:把已有 cron 串推断成可视模式(只识别本组件生成的形态,
// 识别不了的一律落 custom,保证任意合法 cron 都能编辑)。
function parseScheduleCron(cron: string) {
  const c = (cron || '').trim()
  const parts = c.split(/\s+/)
  if (parts.length !== 5) {
    scheduleMode.value = c ? 'custom' : 'daily'
    return
  }
  const [mm, hh, dom, mon, dow] = parts
  const isInt = (s: string) => /^\d+$/.test(s)
  const isStep = (s: string) => /^\*\/\d+$/.test(s)
  // 每 N 分钟:*/N * * * *
  if (isStep(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    scheduleMode.value = 'nminutes'
    schedMinuteInterval.value = parseInt(mm.slice(2), 10) || 30
    return
  }
  // 每小时:M * * * *
  if (isInt(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    scheduleMode.value = 'hourly'
    schedMinuteAt.value = parseInt(mm, 10) || 0
    return
  }
  // 每 N 小时:M */N * * *
  if (isInt(mm) && isStep(hh) && dom === '*' && mon === '*' && dow === '*') {
    scheduleMode.value = 'nhours'
    schedMinuteAt.value = parseInt(mm, 10) || 0
    schedHourInterval.value = parseInt(hh.slice(2), 10) || 1
    return
  }
  if (isInt(mm) && isInt(hh)) {
    schedTime.value = dayjs().hour(parseInt(hh, 10)).minute(parseInt(mm, 10)).second(0)
    // 每周:M H * * dow
    if (dom === '*' && mon === '*' && dow !== '*') {
      scheduleMode.value = 'weekly'
      schedWeekdays.value = dow
        .split(',')
        .map((x) => parseInt(x, 10))
        .filter((n) => !Number.isNaN(n) && n >= 0 && n <= 6)
      return
    }
    // 每 N 天:M H */N * *
    if (isStep(dom) && mon === '*' && dow === '*') {
      scheduleMode.value = 'ndays'
      schedDayInterval.value = parseInt(dom.slice(2), 10) || 1
      return
    }
    // 每月:M H D * *
    if (isInt(dom) && mon === '*' && dow === '*') {
      scheduleMode.value = 'monthly'
      schedMonthDay.value = parseInt(dom, 10) || 1
      return
    }
    // 每天:M H * * *
    if (dom === '*' && mon === '*' && dow === '*') {
      scheduleMode.value = 'daily'
      return
    }
  }
  scheduleMode.value = 'custom'
}

const form = reactive({
  name: '',
  description: '',
  brand_name: '',
  brand_aliases: [] as string[],
  schedule_cron: '0 18 * * *',
  platforms: [] as string[],
  knowledge_base_ids: [] as number[],
  // 选词配置(词驱动 0092,与手动测评同一套):候选矩阵(空=全选)+ 策略 all/random/rotate(作用在【词】层)。
  keyword_group_ids: [] as number[],
  // 选词方式默认轮询(推荐):自动任务=持续监测,靠词级覆盖台账跨次推进、最终覆盖全池 + 周期复测。
  keyword_strategy: 'rotate' as 'all' | 'random' | 'rotate',
  // 每次定时跑生成多少题(=取多少词);三种选词方式都用它,夹到 [1,20]。
  question_count: 5,
  // 出题方式(0106):ai=每个拓词交 AI 改写成自然提问(默认);direct=直接用拓词原文当提问(跳过 AI)。
  question_mode: 'ai' as 'ai' | 'direct',
  // 测评类型(0113 双轨):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)。
  eval_kind: 'unbranded' as 'unbranded' | 'branded',
})
const kbOpts = ref<{ value: number; label: string }[]>([])
// 知识库分类筛选:undefined=全部;0=默认分类;>0=用户分类。用于缩小候选范围。
const kbCatFilter = ref<number | undefined>(undefined)
const kbCatOpts = ref<{ value: number; label: string }[]>([])
async function reloadKbOpts() {
  try {
    const { data } = await knowledgeApi.list({ page_size: 200, category_id: kbCatFilter.value })
    kbOpts.value = (data.items || []).map((k) => ({ value: k.id, label: k.title }))
  } catch {
    kbOpts.value = []
  }
}
// 一键全选「当前分类」下的全部知识库(并入已选)。
function selectAllKbInCategory() {
  const ids = kbOpts.value.map((o) => o.value)
  form.knowledge_base_ids = Array.from(new Set([...form.knowledge_base_ids, ...ids]))
}
const kwOpts = ref<{ value: number; label: string }[]>([])
function filterByLabel(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}
// 矩阵多选上限:与后端 MaxMatricesPerTask 一致(提问条数由所选矩阵自动决定)。
const MAX_MATRICES = 5
watch(() => form.keyword_group_ids.length, (n) => {
  if (n > MAX_MATRICES) {
    form.keyword_group_ids = form.keyword_group_ids.slice(0, MAX_MATRICES)
    message.warning(`最多选择 ${MAX_MATRICES} 个关键词矩阵`)
  }
})
// 词池大小(诉求5):选好矩阵后实时拉取去重词数,展示"涉及多少词"并推导每次将做几词。
const QUESTION_CAP = 20 // 与后端 maxWordQuestionsPerTask 一致
const poolTotal = ref(0)
const poolCapped = ref(false)
let poolReqSeq = 0
async function reloadPoolSize() {
  const seq = ++poolReqSeq
  try {
    const { data } = await metricApi.keywordPoolSize(form.keyword_group_ids)
    if (seq !== poolReqSeq) return
    poolTotal.value = data.total || 0
    poolCapped.value = !!data.capped
  } catch {
    if (seq === poolReqSeq) { poolTotal.value = 0; poolCapped.value = false }
  }
}
watch(() => form.keyword_group_ids.slice(), reloadPoolSize)
// 每次定时跑实际生成的提问数(=覆盖词数):all 用整池封顶 20;random/rotate 用 N 封顶池大小。
// 每次实际生成数(=覆盖词数):三种选词方式统一 = min(每次条数 N, 词池大小);无矩阵兜底=N。
const effectiveQuestions = computed(() => {
  if (poolTotal.value <= 0) return form.question_count
  return Math.min(form.question_count, poolTotal.value)
})
watch(() => form.question_count, (n) => {
  if (n > QUESTION_CAP) form.question_count = QUESTION_CAP
  else if (!n || n < 1) form.question_count = 1
})

const canSave = computed(() => {
  return !!form.name.trim() && !!form.brand_name.trim() &&
    form.platforms.length > 0 && !!form.schedule_cron.trim()
})

const fmtTime = (value?: string) => formatDateTime(value)

function fillForm(t: MetricAutomationTemplate) {
  form.name = t.name
  form.description = t.description || ''
  form.brand_name = t.brand_name
  form.brand_aliases = (t.brand_aliases as string[]) || []
  form.schedule_cron = t.schedule_cron
  parseScheduleCron(t.schedule_cron) // 回填可视调度选择器
  form.platforms = splitPlatforms(t.platforms)
  form.knowledge_base_ids = (t.knowledge_base_ids as number[]) || []
  form.keyword_group_ids = (t.keyword_group_ids as number[]) || []
  form.keyword_strategy = (t.keyword_strategy as 'all' | 'random' | 'rotate') || 'all'
  form.question_count = t.question_count && t.question_count > 0 ? t.question_count : 5
  form.question_mode = t.question_mode === 'direct' ? 'direct' : 'ai'
  form.eval_kind = t.eval_kind === 'branded' ? 'branded' : 'unbranded'
}

function initEmpty() {
  if (authStore.readOnly) return
  // 用户点"手动填写",展开空表单
  parseScheduleCron(form.schedule_cron) // 让可视选择器与默认 cron 对齐
  formReady.value = true
}

async function onAIPrefill() {
  if (authStore.readOnly) return
  aiFilling.value = true
  try {
    const { data } = await metricApi.aiPrefill('')
    if (data.name && !form.name) form.name = data.name
    if (data.brand_name && !form.brand_name) form.brand_name = data.brand_name
    if (data.brand_aliases?.length && form.brand_aliases.length === 0) form.brand_aliases = data.brand_aliases
    if (data.suggested_platforms?.length && form.platforms.length === 0) {
      // 只保留已启用且已绑定健康的平台
      const selectable = new Set(
        platforms.value.filter(isPlatformSelectable).map((p) => p.code),
      )
      form.platforms = data.suggested_platforms.filter((c) => selectable.has(c))
    }
    formReady.value = true
    message.success('AI 已自动填写,请审视后调整')
  } catch (e) {
    console.error('[metric] ai prefill failed', e)
  } finally {
    aiFilling.value = false
  }
}

async function onSave() {
  if (authStore.readOnly) return
  saving.value = true
  try {
    const payload = {
      ...(existing.value ? { id: existing.value.id } : {}),
      name: form.name,
      description: form.description,
      brand_name: form.brand_name,
      brand_aliases: form.brand_aliases,
      schedule_cron: form.schedule_cron,
      platforms: form.platforms,
      knowledge_base_ids: form.knowledge_base_ids,
      keyword_group_ids: form.keyword_group_ids,
      keyword_strategy: form.keyword_strategy,
      question_count: form.question_count,
      question_mode: form.question_mode,
      eval_kind: form.eval_kind,
    }
    const { data } = await metricApi.saveMyAutomation(payload)
    existing.value = data
    fillForm(data)
    message.success(existing.value ? '已保存,已重新提交审核' : '已提交审核')
  } catch (e) {
    console.error('[metric] save automation failed', e)
  } finally {
    saving.value = false
  }
}

async function onToggle(enabled: boolean) {
  if (authStore.readOnly) return
  if (!existing.value) return
  try {
    await metricApi.setTemplateEnabled(existing.value.id, enabled)
    existing.value.enabled = enabled ? 1 : 0
  } catch (e) {
    console.error(e)
  }
}

async function onDelete() {
  if (authStore.readOnly) return
  if (!existing.value) return
  try {
    await metricApi.deleteTemplate(existing.value.id)
    existing.value = null
    formReady.value = false
    message.success('已删除')
  } catch (e) {
    console.error(e)
  }
}

async function reload() {
  try {
    const [confRes, platRes, accountRes, kbRes, kwRes, kbCatRes] = await Promise.all([
      metricApi.myAutomation(),
      metricApi.listPlatforms(),
      metricApi.listAccounts().catch(() => ({
        data: { items: [], platforms: {}, account_source: 'tenant' as const },
      })),
      knowledgeApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
      keywordGroupsApi.list().catch(() => ({ data: { items: [] } })),
      knowledgeCategoriesApi.list().catch(() => ({ data: { items: [] } })),
    ])
    accountSource.value = metricAccountSource(accountRes.data)
    if (metricAccountSource(platRes.data) === 'platform') accountSource.value = 'platform'
    desktopMonitorOnly.value = platRes.data.execution_channel === 'desktop'
    desktopOnlyReason.value = platRes.data.desktop_only_reason || ''
    platforms.value = platRes.data.items || []
    kbOpts.value = (kbRes.data.items || []).map((k: { id: number; title: string }) => ({
      value: k.id,
      label: k.title,
    }))
    kbCatOpts.value = (kbCatRes.data.items || []).map((c: { id: number; name: string; item_count: number }) => ({
      value: c.id,
      label: `${c.name}(${c.item_count})`,
    }))
    kwOpts.value = (kwRes.data.items || []).map((g: { id: number; name: string }) => ({
      value: g.id,
      label: g.name,
    }))
    existing.value = confRes.data.config
    if (existing.value) {
      fillForm(existing.value)
      formReady.value = true
    }
    // 初始化词池大小(默认"不选=全部"也展示总词数)
    reloadPoolSize()
  } catch (e) {
    console.error('[metric] load my-automation failed', e)
  }
}

onMounted(reload)
</script>

<style scoped>
.status-card :deep(.ant-card-body) {
  padding: var(--g-space-4) var(--g-space-5);
}
.status-block {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.status-label {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.status-tag {
  font-size: var(--g-fs-sm);
  align-self: flex-start;
}
.value {
  font-weight: var(--g-fw-semibold);
  font-variant-numeric: tabular-nums;
}
.hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
/* 宝塔式调度选择器 */
.sched-modes {
  flex-wrap: wrap;
}
.cron-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 8px 0;
}
.cron-row code {
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--g-bg-2, #eef2fb);
}
.sched-sep {
  margin: 0 4px;
}
.sched-warn {
  color: #cf1322;
}
.hint .pool-badge,
.hint .eff-badge {
  display: inline-block;
  padding: 1px 7px;
  margin-right: 6px;
  border-radius: 4px;
  background: var(--g-bg-2, #eef2fb);
  color: var(--g-text-2, #475569);
}
.hint .eff-badge {
  margin-right: 0;
  margin-left: 6px;
  background: color-mix(in srgb, #1e40af 10%, transparent);
  color: #1e40af;
}
.hint .pool-badge b,
.hint .eff-badge b { color: #1e40af; }
.plat-group {
  display: flex;
  flex-wrap: wrap;
  gap: var(--g-space-2);
}
.plat-row {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.plat-unbound {
  margin-left: 4px;
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.w-full {
  width: 100%;
}
/* 不再 override AI 按钮颜色 - 用项目主色 #1e40af 跟其它 primary 按钮一致 */
@media (max-width: 480px) {
  .status-block { align-items: flex-start; flex-direction: column; }
  .sched-modes { display: grid; grid-template-columns: 1fr; }
  .cron-row { align-items: stretch; flex-direction: column; }
  .plat-row { align-items: flex-start; flex-direction: column; }
}
</style>
