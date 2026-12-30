<!--
  MetricRulesView 测效果平台规则维护(超管端)。

  规则数据驱动:
    - 内置规则(is_system=1)豆包/DeepSeek 有默认值,可编辑保留改动
    - 删除内置规则后,服务端启动期会幂等再 seed 回来
    - 新增规则 = 加一个新平台,无需改 Go 代码

  规则字段全部是 JSON DSL,这里给一个"selectors 列表 + JSON 折叠区" 的简化编辑器。
  复杂 DSL(prepare_steps / done_detection / screenshot_config)用 JSON textarea 直接编辑。
-->
<template>
  <div>
    <PageHeader
      eyebrow="GEO GOVERNANCE"
      title="平台规则"
      subtitle="豆包/DeepSeek 等 AI 平台的询问规则。新增平台只需在这里加一条记录,无需改后端代码"
    >
      <template #actions>
        <a-space>
          <a-button @click="reload">
            <template #icon><ReloadOutlined /></template>
            刷新
          </a-button>
          <a-popconfirm
            v-if="!srv.isNode"
            title="重置会用代码内置版本(8 个内置平台)覆盖所有同名规则。你手动改过的字段会丢失。"
            ok-text="确认重置"
            cancel-text="取消"
            @confirm="onResetDefaults"
          >
            <a-button danger :loading="resetting">
              <template #icon><RedoOutlined /></template>
              重置默认规则
            </a-button>
          </a-popconfirm>
        </a-space>
      </template>
    </PageHeader>

    <!-- 独立节点(node):平台规则由中心统一维护,本节点仅查看。 -->
    <a-alert
      v-if="srv.isNode"
      type="info"
      show-icon
      class="mb-3"
      message="测效果平台规则由中心统一维护,本节点使用内置默认规则,仅供查看。"
    />

    <!-- 诊断 banner:DB 缺内置规则时显眼提示。
         **所有访问都用 ?. 防御**:后端某些情况(Go nil slice)可能返回 null,
         直接 .length 会让整个 Vue 组件 throw → 页面变白。 -->
    <a-alert
      v-if="missingCount > 0"
      type="warning"
      show-icon
      class="mb-3"
      :message="`检测到 ${missingCount} 个内置规则未在 DB 中:${missingList}`"
      :description="diagSummary"
    >
      <template v-if="!srv.isNode" #action>
        <a-button size="small" type="primary" :loading="resetting" @click="onResetDefaults">
          一键修复(重置默认规则)
        </a-button>
      </template>
    </a-alert>

    <a-alert
      v-else-if="diagnose"
      type="success"
      show-icon
      class="mb-3"
      :message="`已加载 ${diagnose.db_count ?? 0} 条规则(启用 ${diagnose.enabled_count ?? 0} / 系统内置 ${diagnose.system_count ?? 0}),内置 ${diagnose.builtin_count ?? 0} 个全部在 DB`"
    />

    <!-- 最近一次 seed 报告(出错时展开) -->
    <a-card
      v-if="lastSeedHasError"
      size="small"
      class="mb-3 seed-error-card"
    >
      <template #title>
        <span class="title-err">
          <WarningOutlined /> 最近 seed 失败明细
        </span>
      </template>
      <ul class="seed-err-list">
        <li v-for="it in (diagnose?.last_seed_report?.items || [])" :key="it.platform_code">
          <a-tag :color="it.ok ? 'green' : 'red'">{{ it.platform_code }}</a-tag>
          <span v-if="!it.ok" class="err-msg">{{ it.error }}</span>
          <span v-else class="muted">OK</span>
        </li>
      </ul>
    </a-card>

    <SectionCard flush>
      <template #actions>
        <a-space>
          <a-input v-model:value="keyword" placeholder="搜索 platform_code/name" style="width: 220px" @press-enter="reload" />
          <a-button v-if="!srv.isNode" type="primary" @click="onCreate">
            <template #icon><PlusOutlined /></template>
            新增平台
          </a-button>
        </a-space>
      </template>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :pagination="false"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <div class="plat-cell">
              <span class="plat-logo" :style="{ background: platformColor(record.platform_code) }">
                {{ platformInitial(record) }}
              </span>
              <div class="plat-info">
                <div class="plat-name">
                  {{ record.platform_name }}
                  <a-tag v-if="record.is_system" color="blue" class="plat-badge">系统内置</a-tag>
                </div>
                <div class="plat-code">{{ record.platform_code }}</div>
              </div>
            </div>
          </template>
          <template v-else-if="column.key === 'urls'">
            <div class="url-line">
              <span class="url-tag">询问</span>
              <code class="url-code">{{ record.home_url }}</code>
            </div>
            <div v-if="record.login_url" class="url-line muted">
              <span class="url-tag url-tag--soft">扫码</span>
              <code class="url-code">{{ record.login_url }}</code>
            </div>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <div class="enabled-cell">
              <a-switch :checked="record.enabled === 1" @change="(c: boolean) => onToggle(record, c)" />
              <span class="enabled-label" :class="{ on: record.enabled === 1 }">
                {{ record.enabled === 1 ? '已启用' : '已暂停' }}
              </span>
            </div>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space v-if="!srv.isNode">
              <a-button type="link" size="small" @click="onEdit(record)">
                <template #icon><EditOutlined /></template>
                编辑
              </a-button>
              <a-popconfirm
                :title="record.is_system ? '内置规则删除后,启动期会自动 reseed 回来。确认删除?' : '确认删除?'"
                @confirm="onDelete(record)"
              >
                <a-button type="link" size="small" danger>
                  <template #icon><DeleteOutlined /></template>
                  删除
                </a-button>
              </a-popconfirm>
            </a-space>
            <span v-else class="muted">仅查看</span>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal
      v-if="!srv.isNode"
      v-model:open="editorOpen"
      :title="editing.id ? `编辑规则 · ${editing.platform_name}` : '新增平台规则'"
      width="900px"
      @ok="onSave"
      :confirm-loading="saving"
      :body-style="{ maxHeight: '70vh', overflow: 'auto' }"
    >
      <a-tabs>
        <a-tab-pane key="basic" tab="基本">
          <a-form layout="vertical">
            <a-row :gutter="16">
              <a-col :span="12">
                <a-form-item label="Platform Code (英文,唯一)" required>
                  <a-input v-model:value="editing.platform_code" :disabled="!!editing.id" placeholder="如 doubao / deepseek" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="平台显示名" required>
                  <a-input v-model:value="editing.platform_name" placeholder="如 豆包 / DeepSeek" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="主询问页 URL" required>
                  <a-input v-model:value="editing.home_url" placeholder="https://www.doubao.com/chat" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="扫码登录页 URL">
                  <a-input v-model:value="editing.login_url" placeholder="https://www.doubao.com/login" />
                </a-form-item>
              </a-col>
              <a-col :span="12">
                <a-form-item label="询问超时(秒)">
                  <a-input-number v-model:value="editing.ask_timeout_sec" :min="30" :max="600" />
                </a-form-item>
              </a-col>
            </a-row>
          </a-form>
        </a-tab-pane>

        <a-tab-pane key="selectors" tab="选择器">
          <SelectorList v-model="editing.input_selectors" label="输入框 CSS 候选(按顺序找,先命中为准)" />
          <SelectorList v-model="editing.send_selectors" label="发送按钮 CSS 候选(可空 → 回车发送)" />
          <SelectorList v-model="editing.response_selectors" label="AI 答复容器 CSS 候选" />
          <SelectorList v-model="editing.logged_in_selectors" label="已登录态特征 CSS(出现 = 登录成功)" />
          <SelectorList v-model="editing.qrcode_selectors" label="二维码图片元素 CSS" />
          <SelectorList
            v-model="editing.citation_selectors"
            label="联网搜索信源 CSS(命中答复里搜索结果卡片/引用区的 <a> 链接;留空 = 不抓信源)"
          />
        </a-tab-pane>

        <a-tab-pane key="advanced" tab="高级 DSL">
          <!-- 任务 #11:9 个 JSON DSL 字段按使用频率分 3 组折叠,登录态相关默认展开。
               每个 JSON textarea 即时校验:非法时在 form-item 上显示 error 状态与 help。
               说明:logged_in_check_js 是裸 JS 代码(非 JSON),归入登录态组保持可见,
               但不参与 JSON 校验,避免把合法 JS 误判为非法。 -->
          <a-collapse v-model:activeKey="dslActiveKeys">
            <!-- 第 1 组:登录态相关(最常用,默认展开) -->
            <a-collapse-panel key="login" header="登录态相关(最常用)">
              <a-form-item
                label="登录态判定(login_check,DSL,优先级最高)"
                :validate-status="jsonErrors.login_check ? 'error' : ''"
                :help="jsonErrors.login_check"
              >
                <a-textarea
                  :value="jsonOf(editing.login_check)"
                  :rows="6"
                  @change="(e: any) => onJsonFieldInput('login_check', e.target.value, null)"
                />
                <div class="hint">
                  all_of / any_of 数组,每项 kind 取:no_text / has_text / has_visible /
                  not_on_url;或者 js 字段塞自定义 JS。<br />
                  示例(豆包):{ "all_of":[{"kind":"no_text","texts":["登录","登入"]},
                  {"kind":"has_visible","selectors":["textarea"],"min_width":100,"min_height":10}] }
                </div>
              </a-form-item>
              <a-form-item
                label="二维码抓取(qr_capture,DSL,留空走默认)"
                :validate-status="jsonErrors.qr_capture ? 'error' : ''"
                :help="jsonErrors.qr_capture"
              >
                <a-textarea
                  :value="jsonOf(editing.qr_capture)"
                  :rows="8"
                  @change="(e: any) => onJsonFieldInput('qr_capture', e.target.value, null)"
                />
                <div class="hint">
                  text_anchors 二维布尔(外层 OR / 内层 AND);strategies 按顺序尝试:
                  selector / text_anchor / canvas / svg_circles / img_base64 /
                  iframe_traverse / iframe_rect。<br />
                  示例(豆包):{ "text_anchors":[["豆包App"],["豆包","扫一扫"]],
                  "strategies":["text_anchor","svg_circles"], "svg_min_circles":80 }
                </div>
              </a-form-item>
              <a-form-item
                label="登录页预备步骤(login_prepare_steps,JSON 数组)"
                :validate-status="jsonErrors.login_prepare_steps ? 'error' : ''"
                :help="jsonErrors.login_prepare_steps"
              >
                <a-textarea
                  :value="jsonOf(editing.login_prepare_steps)"
                  :rows="4"
                  @change="(e: any) => onJsonFieldInput('login_prepare_steps', e.target.value, [])"
                />
                <div class="hint">
                  打开登录页后,截二维码前要做的动作。豆包要点"登录"按钮弹 modal。
                  action 与 prepare_steps 相同。
                </div>
              </a-form-item>
              <a-form-item label="登录态判定 JS 兜底(logged_in_check_js)">
                <a-textarea
                  v-model:value="editing.logged_in_check_js"
                  :rows="4"
                  placeholder="(function(){ return document.querySelector('xxx') != null; })()"
                />
                <div class="hint">
                  历史字段,login_check 为空时才用。新规则建议直接配 login_check。
                  (此处是裸 JS,非 JSON,不做 JSON 校验)
                </div>
              </a-form-item>
            </a-collapse-panel>

            <!-- 第 2 组:应答检测 -->
            <a-collapse-panel key="response" header="应答检测">
              <a-form-item
                label="流式完成检测(done_detection)"
                :validate-status="jsonErrors.done_detection ? 'error' : ''"
                :help="jsonErrors.done_detection"
              >
                <a-textarea
                  :value="jsonOf(editing.done_detection)"
                  :rows="6"
                  @change="(e: any) => onJsonFieldInput('done_detection', e.target.value, { mode: 'both' })"
                />
                <div class="hint">mode: content_stable / extra_js / both;extra_js 返回 true 立即视为完成</div>
              </a-form-item>
              <a-form-item
                label="截图(screenshot_config)"
                :validate-status="jsonErrors.screenshot_config ? 'error' : ''"
                :help="jsonErrors.screenshot_config"
              >
                <a-textarea
                  :value="jsonOf(editing.screenshot_config)"
                  :rows="4"
                  @change="(e: any) => onJsonFieldInput('screenshot_config', e.target.value, { mode: 'fullpage' })"
                />
                <div class="hint">mode: fullpage / long_expand / element</div>
              </a-form-item>
              <a-form-item
                label="分享链接抓取(share_config)"
                :validate-status="jsonErrors.share_config ? 'error' : ''"
                :help="jsonErrors.share_config"
              >
                <a-textarea
                  :value="jsonOf(editing.share_config)"
                  :rows="6"
                  @change="(e: any) => onJsonFieldInput('share_config', e.target.value, null)"
                />
                <div class="hint">
                  enabled=true 后答复完成自动「点分享→全选→复制链接」抓回官方分享链接(取代截图)。
                  steps 复用 prepare_steps DSL;link_selector 从元素读 URL,否则 from_clipboard 走剪贴板钩子。
                  留空 / enabled=false = 不抓,继续走截图。<br />
                  示例(豆包):{ "enabled":true, "steps":[{"action":"hover","selector":"..."},
                  {"action":"click_by_text","texts":["全选"],"ensure_active":true},
                  {"action":"click_by_text","texts":["复制链接"]}], "from_clipboard":true }
                </div>
              </a-form-item>
            </a-collapse-panel>

            <!-- 第 3 组:信源 / 账号网络层抽取(仅 Python 引擎):答案/信源/账号名不在 DOM、只走流式 API 的平台用 -->
            <a-collapse-panel key="netlayer" header="信源 / 账号(网络层抽取 · 仅 Python 引擎)">
              <a-form-item
                label="网络层答案抽取(answer_api)"
                :validate-status="jsonErrors.answer_api ? 'error' : ''"
                :help="jsonErrors.answer_api"
              >
                <a-textarea
                  :value="jsonOf(editing.answer_api)"
                  :rows="6"
                  @change="(e: any) => onJsonFieldInput('answer_api', e.target.value, null)"
                />
                <div class="hint">
                  答案不进 light DOM、只走流式 API 的平台(如纳米AI)。format: sse / jsonl / json。
                  render_via_reload=true 抽完重载会话 URL 让 DOM 渲染(供截图/分享)。<br />
                  示例(纳米AI):{ "url_pattern":"nami_ai/chat", "format":"sse",
                  "text_path":"message.content", "type_path":"message.type",
                  "type_value":"toolStatus", "prefer_longest":true, "render_via_reload":true }
                </div>
              </a-form-item>
              <a-form-item
                label="网络层信源抽取(citation_api)"
                :validate-status="jsonErrors.citation_api ? 'error' : ''"
                :help="jsonErrors.citation_api"
              >
                <a-textarea
                  :value="jsonOf(editing.citation_api)"
                  :rows="6"
                  @change="(e: any) => onJsonFieldInput('citation_api', e.target.value, null)"
                />
                <div class="hint">
                  信源 URL 不在 DOM、只走对话流 API 的平台(如元宝)。按 docs_path 数组逐条取
                  url_field / title_field 得 {link,title}。DOM citation_selectors 拿不到时的网络层来源。<br />
                  示例(元宝):{ "url_pattern":"/api/chat/", "format":"sse", "type_path":"type",
                  "type_value":"searchGuid", "docs_path":"docs", "url_field":"url", "title_field":"title" }
                </div>
              </a-form-item>
              <a-form-item label="账号显示名抓取 JS(account_name_js)">
                <a-textarea
                  v-model:value="editing.account_name_js"
                  :rows="4"
                  placeholder="(function(){ return (document.querySelector('...')||{}).innerText || ''; })()"
                />
                <div class="hint">
                  登录后抓平台用户名,存为账号备注。空 = Python 走通用启发式(头像邻近短文本)。
                  (此处是裸 JS,非 JSON,不做 JSON 校验)
                </div>
              </a-form-item>
              <a-form-item
                label="网络层账号名抽取(account_name_api)"
                :validate-status="jsonErrors.account_name_api ? 'error' : ''"
                :help="jsonErrors.account_name_api"
              >
                <a-textarea
                  :value="jsonOf(editing.account_name_api)"
                  :rows="4"
                  @change="(e: any) => onJsonFieldInput('account_name_api', e.target.value, null)"
                />
                <div class="hint">
                  profile API 带鉴权裸 fetch 取不到 → 被动捕获页面登录后自身请求的响应,按 name_path 取昵称。<br />
                  示例(豆包):{ "url_pattern":"/alice/profile/self", "name_path":"data.profile_brief.nickname" }
                </div>
              </a-form-item>
            </a-collapse-panel>

            <!-- 第 4 组:其它 -->
            <a-collapse-panel key="other" header="其它(验证码 / 预备步骤 / 健康检查)">
              <a-form-item
                label="验证码识别(captcha_config)"
                :validate-status="jsonErrors.captcha_config ? 'error' : ''"
                :help="jsonErrors.captcha_config"
              >
                <a-textarea
                  :value="jsonOf(editing.captcha_config)"
                  :rows="4"
                  @change="(e: any) => onJsonFieldInput('captcha_config', e.target.value, {})"
                />
                <div class="hint">JSON: {"selectors":["..."], "keywords":["..."]}</div>
              </a-form-item>
              <a-form-item
                label="询问前预备步骤(prepare_steps,JSON 数组)"
                :validate-status="jsonErrors.prepare_steps ? 'error' : ''"
                :help="jsonErrors.prepare_steps"
              >
                <a-textarea
                  :value="jsonOf(editing.prepare_steps)"
                  :rows="5"
                  @change="(e: any) => onJsonFieldInput('prepare_steps', e.target.value, [])"
                />
                <div class="hint">action: click_by_text / click / wait_ms / eval</div>
              </a-form-item>
              <a-form-item
                label="健康检查(health_check)"
                :validate-status="jsonErrors.health_check ? 'error' : ''"
                :help="jsonErrors.health_check"
              >
                <a-textarea
                  :value="jsonOf(editing.health_check)"
                  :rows="4"
                  @change="(e: any) => onJsonFieldInput('health_check', e.target.value, {})"
                />
              </a-form-item>
            </a-collapse-panel>
          </a-collapse>
        </a-tab-pane>
      </a-tabs>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import {
  PlusOutlined,
  ReloadOutlined,
  RedoOutlined,
  WarningOutlined,
  EditOutlined,
  DeleteOutlined,
} from '@ant-design/icons-vue'

// 平台 logo 主色 + 首字符,跟 portal-web dashboard 保持一致
const PLATFORM_COLORS: Record<string, string> = {
  doubao: '#FF7F00',
  deepseek: '#4F46E5',
  tencent_yuanbao: '#0086FF',
  wenxin: '#E54D2E',
  qianwen: '#7B61FF',
  kimi: '#1F1F1F',
  baidu_ai: '#3370FF',
  douyin_ai: '#000000',
  quark_ai: '#22A6F1',
  nano_ai: '#00B4D8',
  xunfei_xinghuo: '#FF6B35',
}
const PLATFORM_INITIALS: Record<string, string> = {
  doubao: '豆',
  deepseek: 'DS',
  tencent_yuanbao: '元',
  wenxin: '文',
  qianwen: '通',
  kimi: 'K',
  baidu_ai: '百',
  douyin_ai: '抖',
  quark_ai: '夸',
  nano_ai: 'N',
  xunfei_xinghuo: '讯',
}
function platformColor(code: string): string {
  if (PLATFORM_COLORS[code]) return PLATFORM_COLORS[code]
  let h = 0
  for (let i = 0; i < code.length; i++) h = (h << 5) - h + code.charCodeAt(i)
  // 平台头像配色:对齐设计令牌图表色板,去紫保持各色相可区分
  const palette = ['#1e40af', '#06b6d4', '#f59e0b', '#0d9488', '#ef4444', '#f472b6']
  return palette[Math.abs(h) % palette.length]
}
function platformInitial(rec: { platform_code: string; platform_name?: string }): string {
  return PLATFORM_INITIALS[rec.platform_code] || rec.platform_name?.[0] || rec.platform_code[0]?.toUpperCase() || '?'
}
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { adminMetricApi, type MetricRule, type RulesDiagnose } from '@/api/metric'
import { useServerStore } from '@/stores/server'

// 独立节点(node)模式下平台规则只读:节点用内置默认规则,不能增删改/重置。
// MainLayout 已全局 load,这里直接读 srv.isNode。
const srv = useServerStore()

// 子组件 SelectorList:本文件内联简化版,接受 string[] v-model + label
const SelectorList = {
  props: ['modelValue', 'label'],
  emits: ['update:modelValue'],
  setup(props: { modelValue: string[]; label: string }, { emit }: { emit: (e: 'update:modelValue', v: string[]) => void }) {
    return () =>
      h('div', { class: 'sel-list' }, [
        h('div', { class: 'sel-label' }, props.label),
        h(
          'a-select',
          {
            mode: 'tags',
            value: props.modelValue || [],
            placeholder: '回车分隔多个 CSS 选择器',
            style: 'width: 100%',
            'onUpdate:value': (v: string[]) => emit('update:modelValue', v),
          },
        ),
      ])
  },
}

const keyword = ref('')
const rows = ref<MetricRule[]>([])
const loading = ref(false)
const editorOpen = ref(false)
const saving = ref(false)
const resetting = ref(false)
const diagnose = ref<RulesDiagnose | null>(null)

// 任务 #11:JSON DSL 字段的即时校验错误表(field → 错误文案),非空即代表该字段当前 JSON 非法
const jsonErrors = ref<Record<string, string>>({})
// 高级 DSL 折叠分组的展开项:默认只展开「登录态相关」
const dslActiveKeys = ref<string[]>(['login'])

const missingCount = computed(() => {
  return diagnose.value?.missing_builtins?.length ?? 0
})
const missingList = computed(() => {
  const arr = diagnose.value?.missing_builtins ?? []
  return arr.length > 0 ? arr.join(', ') : ''
})
const lastSeedHasError = computed(() => {
  const items = diagnose.value?.last_seed_report?.items ?? []
  return items.some((it) => !it.ok)
})
const diagSummary = computed(() => {
  if (!diagnose.value) return ''
  return `点"一键修复"会重新执行 seed,如果失败,下面会展开具体错误。也可以打开 server 日志看 "seed metric rules failed" 行。`
})

async function onResetDefaults() {
  resetting.value = true
  try {
    await adminMetricApi.resetDefaults()
    message.success('已触发重置,正在拉取最新规则...')
    await reload()
    if (missingCount.value === 0) {
      message.success(`已加载 ${diagnose.value?.db_count ?? 0} 条规则`)
    } else if (lastSeedHasError.value) {
      message.error('部分规则 seed 失败,详情见下方"最近 seed 失败明细"卡')
    }
  } catch (e) {
    console.error(e)
  } finally {
    resetting.value = false
  }
}

const editing = reactive<Partial<MetricRule>>({
  input_selectors: [],
  send_selectors: [],
  response_selectors: [],
  logged_in_selectors: [],
  qrcode_selectors: [],
  ask_timeout_sec: 240,
})

const columns = [
  { title: '平台', key: 'name' },
  { title: 'URL', key: 'urls', width: 280 },
  { title: '启用', key: 'enabled', width: 80 },
  { title: '操作', key: 'actions', width: 140 },
]

function jsonOf(v: unknown) {
  if (!v) return ''
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return ''
  }
}
// 任务 #11:JSON textarea 即时校验。
// 空字符串视为合法(=不配置),写回默认值并清除错误;
// 非法 JSON:只记录错误文案(form-item 显示 error+help),不写回 editing,
//   故不会用默认值悄悄覆盖原有合法配置;onSave 时统一拦截不提交;
// 合法 JSON 写回解析结果并清除该字段错误。
function onJsonFieldInput<T>(field: keyof MetricRule, raw: string, emptyValue: T) {
  const errs = { ...jsonErrors.value }
  const text = (raw ?? '').trim()
  if (text === '') {
    delete errs[field as string]
    jsonErrors.value = errs
    ;(editing as Record<string, unknown>)[field as string] = emptyValue
    return
  }
  try {
    const parsed = JSON.parse(text)
    delete errs[field as string]
    jsonErrors.value = errs
    ;(editing as Record<string, unknown>)[field as string] = parsed
  } catch {
    // 解析失败:不再悄悄回退默认值覆盖输入,仅标记错误,onSave 时统一拦截
    errs[field as string] = 'JSON 非法,未保存'
    jsonErrors.value = errs
  }
}

// defaultRule 一份「全字段默认值」工厂,新建/编辑前都先用它铺底。
// 关键(脏字段泄漏修复):editing 是 module 级 reactive 单例,且后端对 share_config / answer_api /
// citation_api / account_name_api / login_check / qr_capture 等用 json omitempty —— 这些字段为空时
// 响应直接省略该 key。若编辑时只 Object.assign(editing, data) 而不先铺默认值,上一个平台残留的值会被
// 当成当前平台的配置保存(把平台A的 DSL 写进平台B)。故新建/编辑都必须 Object.assign(editing, defaultRule(), data)。
function defaultRule(): Partial<MetricRule> {
  return {
    id: undefined,
    platform_code: '',
    platform_name: '',
    home_url: '',
    login_url: '',
    input_selectors: [],
    send_selectors: [],
    response_selectors: [],
    logged_in_selectors: [],
    logged_in_check_js: '',
    qrcode_selectors: [],
    captcha_config: { selectors: [], keywords: [] },
    prepare_steps: [],
    login_prepare_steps: [],
    qr_capture: null,
    login_check: null,
    done_detection: { mode: 'both', stable_for_ms: 4500, interval_ms: 1200, min_length: 20, extra_js: '' },
    screenshot_config: { mode: 'fullpage' },
    citation_selectors: [],
    share_config: null,
    answer_api: null,
    citation_api: null,
    account_name_js: '',
    account_name_api: null,
    health_check: {
      url: '',
      all_of: [],
      any_of: [],
      expired_selector: '',
      banned_selector: '',
      success_selector: '',
    },
    ask_timeout_sec: 240,
  } as Partial<MetricRule>
}

function onCreate() {
  Object.assign(editing, defaultRule())
  // 新建:清空上一次遗留的 JSON 校验错误,折叠区只展开登录态组
  jsonErrors.value = {}
  dslActiveKeys.value = ['login']
  editorOpen.value = true
}

async function onEdit(r: MetricRule) {
  // 拉详情,避免列表只带摘要
  try {
    const { data } = await adminMetricApi.getRule(r.id)
    // 先铺默认值再覆盖,确保后端 omitempty 省略的字段被显式归位为默认值,而非残留上一个平台的脏值。
    Object.assign(editing, defaultRule(), data)
    // 编辑:清空上一次遗留的 JSON 校验错误,折叠区只展开登录态组
    jsonErrors.value = {}
    dslActiveKeys.value = ['login']
    editorOpen.value = true
  } catch (e) {
    console.error(e)
  }
}

async function onSave() {
  // 任务 #11:保存前统一拦截,任一 JSON 字段非法则不提交
  if (Object.values(jsonErrors.value).some((msg) => !!msg)) {
    message.error('有字段 JSON 非法,请先修正')
    return
  }
  saving.value = true
  try {
    await adminMetricApi.saveRule(editing)
    message.success('已保存')
    editorOpen.value = false
    reload()
  } catch (e) {
    console.error(e)
  } finally {
    saving.value = false
  }
}

async function onToggle(r: MetricRule, enabled: boolean) {
  try {
    await adminMetricApi.setRuleEnabled(r.id, enabled)
    r.enabled = enabled ? 1 : 0
  } catch (e) {
    console.error(e)
  }
}

async function onDelete(r: MetricRule) {
  try {
    await adminMetricApi.deleteRule(r.id)
    rows.value = rows.value.filter((x) => x.id !== r.id)
    message.success('已删除')
  } catch (e) {
    console.error(e)
  }
}

async function reload() {
  loading.value = true
  try {
    const [listRes, diagRes] = await Promise.all([
      adminMetricApi.listRules(keyword.value || undefined).catch((e) => {
        console.error('[metric] listRules failed', e)
        return { data: { items: [] as MetricRule[] } }
      }),
      adminMetricApi.diagnose().catch((e) => {
        console.error('[metric] diagnose failed', e)
        return { data: null }
      }),
    ])
    rows.value = listRes.data.items || []
    // 防御:即便后端返回的字段缺失,也填上默认值,避免模板访问 .length 时 throw
    const d = diagRes.data as RulesDiagnose | null
    if (d) {
      diagnose.value = {
        db_count: d.db_count ?? 0,
        enabled_count: d.enabled_count ?? 0,
        system_count: d.system_count ?? 0,
        builtin_count: d.builtin_count ?? 0,
        builtin_codes: Array.isArray(d.builtin_codes) ? d.builtin_codes : [],
        missing_builtins: Array.isArray(d.missing_builtins) ? d.missing_builtins : [],
        last_seed_report: d.last_seed_report
          ? {
              at: d.last_seed_report.at || '',
              items: Array.isArray(d.last_seed_report.items)
                ? d.last_seed_report.items
                : [],
            }
          : undefined,
      }
    } else {
      diagnose.value = null
    }
  } catch (e) {
    // 顶层异常也要 swallow,避免整页 unmount
    console.error('[metric] reload failed', e)
  } finally {
    loading.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.code {
  color: var(--g-text-3);
  font-family: var(--g-font-mono);
  font-size: var(--g-fs-xs);
}
.muted {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.hint {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 2px;
}
.mb-3 { margin-bottom: 12px; }
.seed-error-card {
  border-left: 4px solid #ef4444;
}
.title-err {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: #b91c1c;
  font-weight: 600;
}
.seed-err-list {
  list-style: none;
  padding: 0;
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
}
.seed-err-list li {
  display: flex;
  align-items: baseline;
  gap: 8px;
}
.err-msg {
  color: #b91c1c;
  font-family: var(--g-font-mono);
  word-break: break-all;
}
.muted { color: var(--g-text-3); }

/* ── 平台 cell ── */
.plat-cell {
  display: flex;
  align-items: center;
  gap: 12px;
}
.plat-logo {
  width: 38px;
  height: 38px;
  border-radius: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-weight: 600;
  font-size: 14px;
  letter-spacing: 0;
  box-shadow: 0 2px 6px rgba(15, 23, 42, 0.08);
  flex-shrink: 0;
}
.plat-info { min-width: 0; }
.plat-name {
  font-weight: 600;
  font-size: 14px;
  color: var(--g-text-1);
  display: flex;
  align-items: center;
  gap: 6px;
}
.plat-badge {
  font-size: 11px !important;
  line-height: 1.4 !important;
  padding: 0 6px !important;
  border-radius: 4px !important;
  margin: 0 !important;
}
.plat-code {
  font-family: 'SF Mono', Consolas, Menlo, monospace;
  font-size: 11px;
  color: var(--g-text-3);
  margin-top: 2px;
  letter-spacing: 0.02em;
}

/* ── URL cell ── */
.url-line {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  line-height: 22px;
}
.url-line + .url-line { margin-top: 4px; }
.url-tag {
  display: inline-block;
  min-width: 32px;
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 10px;
  background: #e0e7ff;
  color: #1e40af;
  text-align: center;
  font-weight: 500;
  letter-spacing: 0.04em;
}
.url-tag--soft {
  background: var(--g-surface-inset);
  color: var(--g-text-3);
}
.url-code {
  font-family: 'SF Mono', Consolas, Menlo, monospace;
  font-size: 12px;
  color: var(--g-text-2);
  word-break: break-all;
}
.url-line.muted .url-code { color: var(--g-text-3); }

/* ── 启用 cell ── */
.enabled-cell {
  display: flex;
  align-items: center;
  gap: 8px;
}
.enabled-label {
  font-size: 12px;
  color: var(--g-text-3);
}
.enabled-label.on { color: #10b981; font-weight: 500; }

/* ── 表格 row hover ── */
:deep(.ant-table-tbody > tr > td) {
  padding: 16px 16px !important;
}
:deep(.ant-table-tbody > tr:hover > td) {
  background: var(--g-surface-inset) !important;
}
.sel-list {
  margin-bottom: 16px;
}
.sel-label {
  font-size: 14px;
  margin-bottom: 6px;
  color: var(--g-text-1);
}
</style>
