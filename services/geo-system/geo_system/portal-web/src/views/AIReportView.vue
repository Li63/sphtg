<!--
  AIReportView.vue 企业「AI 搜索可见度 · 数据看板」公开分享页(免登录,/ai-report?code=<token>)。

  v4 改版(对标 geo.zxaigc.com/geo-dashboard/index-1 的亮面科技风):
    · 亮面玻璃卡 + 蓝紫科技底,ECharts 全套图表(按需树摇),数字递增(v-count)。
    · 顶栏清爽:左品牌(白标 resp.brand.logo/name)+ 标题,右更新时间 + 导出。
    · KPI 浅底品牌色线性图标;趋势默认按日(d.trend_daily)可切日/周/月;
    · 平台筛选胶囊 + 可翻页测评明细表;信源「域名榜 + 被引用文章链接」(不争官网)。
  不变量:真实数据驱动;不暴露模型/token;品牌全程取 resp.brand(白标随归属:中心代理/节点代理均覆盖);
  空面板自动隐藏;尊重 reduce-motion;平台图标走 aiPlatform.platformIcon(真实图标,无则品牌色块,不用首字占位)。
-->
<template>
  <div class="ai-board" :class="{ 'force-desktop': forceDesktop }" :style="rootStyle">
    <div v-if="loading" class="state-box"><span class="boot">读取测评数据…</span></div>
    <div v-else-if="errorMsg" class="state-box"><a-result status="404" :title="errorMsg" sub-title="链接可能已失效,或看板未开启。" /></div>

    <template v-else-if="resp">
      <div class="spot" ref="spotEl" aria-hidden="true"></div>
      <div class="wrap">
      <!-- 顶栏:左=出品方(代理/中心)品牌;右=企业客户(被测主体)logo+名+更新时间 -->
      <header class="top">
        <div class="brand">
          <img v-if="resp.brand.logo_url" :src="resp.brand.logo_url" class="blogo" :alt="resp.brand.name" />
          <span v-else class="bmark">{{ (resp.brand.name || '·').slice(0, 1) }}</span>
          <div>
            <div class="bname">{{ resp.brand.name }}</div>
            <div class="bsub">AI 可见度数据看板</div>
          </div>
        </div>
        <div class="topctl">
          <div class="subject">
            <div class="subj-meta">
              <div class="subj-name">{{ resp.subject_name }}</div>
              <span class="cdate num">数据更新 {{ formatDate(resp.generated_at) }}</span>
            </div>
            <img v-if="resp.subject_logo" :src="resp.subject_logo" class="subj-logo" :alt="resp.subject_name" />
          </div>
          <button class="cta" @click="onExport"><span><span v-html="ic('download', 13)"></span>导出报告</span></button>
        </div>
      </header>

      <!-- KPI -->
      <div class="grid g6 kpi-grid">
        <div v-for="k in kpis" :key="k.label" class="kpi">
          <div class="kpi-h">
            <span class="kpi-ic" :style="{ background: k.color + '18', color: k.color }" v-html="ic(k.ic)"></span>
            <div><div class="kpi-v num"><span v-count="{ to: k.value }">0</span><small>{{ k.suffix }}</small></div><div class="kpi-l">{{ k.label }}</div></div>
          </div>
          <div v-if="k.delta !== null && k.delta !== undefined" class="kpi-d">
            <span>{{ deltaWindow }}</span><b :class="deltaClass(k.delta)"><span class="num">{{ fmtDelta(k.delta) }}</span> {{ k.deltaUnit }}</b>
          </div>
        </div>
      </div>

      <!-- 趋势 + 综合分 -->
      <div class="grid g3 mt">
        <div class="card s2">
          <div class="ct">可见度趋势
            <div class="seg">
              <button v-for="p in trendPeriods" :key="p.k" :class="{ on: trendKey === p.k }" @click="setTrend(p.k)">{{ p.label }}</button>
            </div>
          </div>
          <div class="cs">{{ trendSub }}</div>
          <div ref="elTrend" class="ec" style="height:230px"></div>
        </div>
        <div class="card">
          <div class="ct">综合分</div><div class="cs">AI 可见度综合分(0-100)</div>
          <div ref="elScore" class="ec" style="height:230px"></div>
        </div>
      </div>

      <!-- 平台与竞争 -->
      <div class="sl mt"><span class="bar"></span>平台与竞争<small>· 哪个 AI 表现好 · 谁在抢位</small></div>
      <div class="grid g3">
        <div class="card"><div class="ct">各 AI 平台曝光矩阵</div><div class="cs">可见占比 vs Top1</div>
          <div v-if="d.platforms.length && platHasData" ref="elPlat" class="ec" style="height:210px"></div>
          <div v-else class="ph">暂无平台数据</div>
        </div>
        <div class="card"><div class="ct">竞品声量榜</div><div class="cs">被提及声量占比</div>
          <div v-if="d.competitors.length" ref="elComp" class="ec" style="height:210px"></div>
          <div v-else class="ph">暂无竞品数据</div>
        </div>
        <div class="card"><div class="ct">品牌舆情正向率</div><div class="cs">正面 / 中性 / 负面</div>
          <div v-if="sentiTotal > 0" ref="elSenti" class="ec" style="height:210px"></div>
          <div v-else class="ph">暂无舆情数据</div>
        </div>
        <div class="card s2">
          <div class="ct">竞品 × 平台 能见度热力</div><div class="cs">数字 = 各平台可见占比(%);颜色越深能见度越高</div>
          <div v-if="d.competitor_heat && d.competitor_heat.rows.length" class="heat-wrap">
            <table class="heat">
              <thead><tr><th></th><th v-for="p in d.competitor_heat.platforms" :key="p">{{ p }}</th></tr></thead>
              <tbody>
                <tr v-for="row in d.competitor_heat.rows" :key="row.name">
                  <td class="heat-name" :class="{ self: row.is_self }">{{ row.name }}</td>
                  <td v-for="(val, i) in row.values" :key="i" class="heat-cell num" :style="heatCell(val)">{{ pctN(val) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="ph">暂无竞品对比数据</div>
        </div>
        <div class="card"><div class="ct">维度雷达<small class="dim2"> · GEO 十维</small></div><div class="cs">多维能力评分</div>
          <div v-if="d.dimensions.length >= 3" ref="elRadar" class="ec" style="height:210px"></div>
          <div v-else class="ph">暂无维度评分</div>
        </div>
      </div>

      <!-- 测评记录明细(筛选 + 翻页) -->
      <div class="sl mt"><span class="bar"></span>测评记录明细<small>· 拓词 → 提问 → 命中/情感 → 对话回放</small></div>
      <div class="card">
        <template v-if="d.answer_details.length">
          <div class="notice"><span v-html="ic('info', 15)"></span>{{ recNotice }}</div>
          <div class="pills">
            <span class="pill" :class="{ on: platFilter === '' }" @click="setFilter('')">全部<span class="pc num">{{ d.answer_details.length }}</span></span>
            <span v-for="p in platCounts" :key="p.name" class="pill" :class="{ on: platFilter === p.name }" @click="setFilter(p.name)">
              <img v-if="platformIcon(p.name)" :src="platformIcon(p.name)" class="pico" :alt="p.name" /><span v-else class="pdot" :style="{ background: platformColor(p.name) }"></span>{{ p.name }}<span class="pc num">{{ p.count }}</span>
            </span>
          </div>
          <div class="tbl-wrap">
            <table class="tbl">
              <thead><tr><th>序号</th><th>拓词 / 提问</th><th>平台</th><th>命中 / 名次</th><th>情感</th><th>查询时间</th><th>操作</th></tr></thead>
              <tbody>
                <tr v-for="(a, i) in pagedRecords" :key="recStart + i">
                  <td class="num dim">{{ recStart + i + 1 }}</td>
                  <td>
                    <span v-if="a.keyword" class="kwt"><span v-html="ic('words', 10)"></span>{{ a.keyword }}</span>
                    <div class="q">{{ a.question }}</div>
                    <div v-if="a.excerpt" class="ex">{{ a.excerpt }}</div>
                  </td>
                  <td><span class="pf"><img v-if="platformIcon(a.platform)" :src="platformIcon(a.platform)" class="pico" :alt="a.platform" /><span v-else class="pdot" :style="{ background: platformColor(a.platform) }"></span>{{ a.platform }}</span></td>
                  <td>
                    <template v-if="a.mentioned"><span class="bdg hit">命中</span> <span v-if="a.rank >= 1 && a.rank <= 5" class="bdg rk">Top{{ a.rank }}</span></template>
                    <span v-else class="bdg miss">未命中</span>
                  </td>
                  <td><span v-if="a.mentioned && a.sentiment" class="bdg" :class="sentiClass(a.sentiment)">{{ sentiLabel(a.sentiment) }}</span><span v-else class="dim">—</span></td>
                  <td class="num dim2">{{ formatDateTime(a.queried_at) }}</td>
                  <td><a v-if="a.share_url" class="op" :href="a.share_url" target="_blank" rel="noopener noreferrer" v-html="ic('external', 12) + '查看对话'"></a><span v-else class="dim">暂无回放</span></td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="pager">
            <span class="meta">共 {{ filteredRecords.length }} 条</span>
            <template v-if="recPages > 1">
              <button :disabled="recPage <= 1" @click="recPage--">‹</button>
              <button v-for="n in recPages" :key="n" :class="{ on: n === recPage }" @click="recPage = n">{{ n }}</button>
              <button :disabled="recPage >= recPages" @click="recPage++">›</button>
            </template>
          </div>
        </template>
        <div v-else class="ph">暂无测评记录,完成测评后将逐条展示拓词 / 提问 / 命中 / 情感 / 对话回放</div>
      </div>

      <!-- 信源洞察 -->
      <div class="sl mt"><span class="bar"></span>信源洞察<small>· AI 联网搜索引用了哪些站点和文章 · 指引内容投放</small></div>
      <div class="grid g2">
          <div class="card">
            <div class="ct">信源域名榜 · AI 取材来源</div><div class="cs">各站点被引用占比与次数</div>
            <div v-if="ci && ci.domains.length" class="doms">
              <div v-for="dm in ci.domains" :key="dm.domain" class="dom">
                <div class="dom-top"><img class="fav" :src="favicon(dm.domain)" :alt="dm.site_name" @error="onImgErr" /><span class="dom-n">{{ dm.site_name }}</span><span class="dom-s num">{{ pctN(dm.share) }}%</span></div>
                <div class="dom-bar"><i :style="{ width: barW(dm.share) }"></i></div>
                <div class="dom-meta"><span>{{ dm.platforms.join(' · ') }}</span><span class="num">{{ dm.count }} 次引用</span></div>
              </div>
            </div>
            <!-- 回退:无真实链接(citation_intel)但有 LLM 抽取的来源名统计 → 显示来源名分布,保证信源块不空 -->
            <div v-else-if="d.citation_sources.length" class="doms">
              <div v-for="s in d.citation_sources.slice(0, 8)" :key="s.source" class="dom">
                <div class="dom-top"><span class="dom-n">{{ s.source }}</span><span class="dom-s num">{{ pctN(s.share) }}%</span></div>
                <div class="dom-bar"><i :style="{ width: srcW(s.share) }"></i></div>
                <div class="dom-meta"><span></span><span class="num">{{ s.count }} 次引用</span></div>
              </div>
            </div>
            <div v-else class="ph">暂无信源数据</div>
            <div v-if="ci && (ci.summary || ci.hints.length)" class="hints">
              <div v-if="ci.summary" class="ci-sum"><span v-html="ic('bulb', 16)"></span>{{ ci.summary }}</div>
              <div v-for="(hh, i) in ci.hints" :key="i" class="hint"><span class="hdot"></span><span>{{ hh.text }}</span></div>
            </div>
          </div>
          <div class="card">
            <div class="ct">被引用的文章<small class="dim2"> · 真实可点链接</small></div><div class="cs">AI 联网搜索实际引用到的具体文章</div>
            <div v-if="citedArticles.length" class="arts">
              <a v-for="(art, i) in citedArticles" :key="i" class="art" :href="art.link" target="_blank" rel="noopener noreferrer">
                <img class="af" :src="favicon(art.host)" :alt="art.site" @error="onImgErr" />
                <span class="art-body"><span class="at">{{ art.title }}</span><span class="au"><span v-html="ic('link', 12)"></span>{{ art.host }}</span><span class="ap">{{ art.site }} 引用</span></span>
              </a>
            </div>
            <div v-else class="empty">本轮未抓到可展示的文章链接</div>
          </div>
        </div>

      <!-- 内容与词 -->
      <div class="sl mt"><span class="bar"></span>内容与词<small>· 拓词覆盖 · AI 怎么描述我</small></div>
      <div class="grid g2">
        <div class="card"><div class="ct">拓词 × 测评 覆盖进度</div><div class="cs">词池 vs 已测覆盖</div>
          <div v-if="kp && kp.pool_size > 0" ref="elKw" class="ec" style="height:190px"></div>
          <div v-else class="ph">暂无拓词覆盖数据</div>
        </div>
        <div class="card"><div class="ct">关键词覆盖台账</div><div class="cs">各词命中率与覆盖平台</div>
          <div v-if="d.keyword_coverage.length" class="kwcov">
            <div v-for="k in d.keyword_coverage.slice(0, 8)" :key="k.keyword" class="kc-row">
              <span class="kc-n">{{ k.keyword }}</span>
              <div class="track"><div class="me" :style="{ width: pctN(k.hit_rate) + '%' }"></div></div>
              <span class="kc-tag" :class="k.covered ? 'on' : 'off'">{{ k.covered ? '已覆盖' : '待提升' }}</span>
              <span class="kc-v num">{{ pctN(k.hit_rate) }}%</span>
            </div>
          </div>
          <div v-else class="ph">暂无关键词台账</div>
        </div>
        <div class="card s2"><div class="ct">品牌印象词<small class="dim2"> · AI 如何描述本品牌</small></div>
          <div v-if="d.brand_attributes.length" class="cloud"><span v-for="a in d.brand_attributes" :key="a.word" class="bub" :style="attrStyle(a.weight)">{{ a.word }}</span></div>
          <div v-else class="ph">暂无品牌印象词</div>
        </div>
      </div>

      <!-- 优化建议 -->
      <div class="sl mt"><span class="bar"></span>优化建议</div>
      <div v-if="d.suggestions.length" class="grid g3">
        <div v-for="(s, i) in d.suggestions" :key="i" class="card adv">
          <div class="adv-h"><span class="adv-p" :class="'p-' + s.priority">{{ priorityLabel(s.priority) }}</span><span class="adv-t">{{ s.title }}</span></div>
          <p class="adv-d">{{ s.detail }}</p>
        </div>
      </div>
      <div v-else class="card"><div class="ph">暂无优化建议</div></div>

      <footer class="footer">
        <span>由 {{ resp.brand.name }} 提供</span>
        <template v-if="resp.brand.icp_number"><span class="sep">·</span><a v-if="resp.brand.icp_link" :href="resp.brand.icp_link" target="_blank" rel="noopener noreferrer">{{ resp.brand.icp_number }}</a><span v-else>{{ resp.brand.icp_number }}</span></template>
        <template v-if="resp.brand.gongan_beian"><span class="sep">·</span><a v-if="resp.brand.gongan_link" :href="resp.brand.gongan_link" target="_blank" rel="noopener noreferrer">{{ resp.brand.gongan_beian }}</a><span v-else>{{ resp.brand.gongan_beian }}</span></template>
      </footer>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import * as echarts from 'echarts/core'
import { GaugeChart, LineChart, BarChart, PieChart, RadarChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { aiReportApi, type AIReportResponse, type AIDashboard, type AITrend } from '@/api/aiReport'
import { platformIcon, platformColor } from '@/utils/aiPlatform'
import { scaleCoveredWords } from '@/utils/coverageDisplay'
import { formatDate, formatDateTime } from '@/utils/dateTime'

echarts.use([GaugeChart, LineChart, BarChart, PieChart, RadarChart, GridComponent, TooltipComponent, LegendComponent, CanvasRenderer])

const route = useRoute()
const loading = ref(true)
const errorMsg = ref('')
const resp = ref<AIReportResponse | null>(null)
const d = computed<AIDashboard>(() => resp.value!.dashboard)
const h = computed(() => d.value.headline)
const ci = computed(() => d.value.citation_intel)
const kp = computed(() => d.value.keyword_progress)

const reduceMotion = typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches

// 白标主色(经校验,默认蓝紫)
function safeColor(c?: string | null): string {
  const v = (c || '').trim()
  if (/^#([0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})$/i.test(v)) return v
  if (/^(rgb|hsl)a?\([0-9.,%/\s]+\)$/i.test(v)) return v
  return '#5258ff'
}
const primary = computed(() => safeColor(resp.value?.brand.primary_color))
const BASE = import.meta.env.BASE_URL || '/'

// ── 白标安全渐变:从 primary 派生「信号渐变」(品牌色 → 邻近色相,模拟原型蓝→紫科技感) ──
// 仅处理 #RRGGBB(品牌主色的常见形态);非 hex 时各档回退为纯 primary(渐变退化为纯色,仍安全)。
function hexToHsl(hex: string): [number, number, number] | null {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return null
  const n = parseInt(m[1], 16)
  const r = ((n >> 16) & 255) / 255, g = ((n >> 8) & 255) / 255, b = (n & 255) / 255
  const mx = Math.max(r, g, b), mn = Math.min(r, g, b), dd = mx - mn
  const l = (mx + mn) / 2
  const s = dd === 0 ? 0 : dd / (1 - Math.abs(2 * l - 1))
  let hh = 0
  if (dd !== 0) {
    if (mx === r) hh = ((g - b) / dd) % 6
    else if (mx === g) hh = (b - r) / dd + 2
    else hh = (r - g) / dd + 4
    hh *= 60
    if (hh < 0) hh += 360
  }
  return [hh, s, l]
}
function hslToHex(h: number, s: number, l: number): string {
  h = ((h % 360) + 360) % 360; s = Math.min(1, Math.max(0, s)); l = Math.min(1, Math.max(0, l))
  const c = (1 - Math.abs(2 * l - 1)) * s, x = c * (1 - Math.abs(((h / 60) % 2) - 1)), m = l - c / 2
  let r = 0, g = 0, b = 0
  if (h < 60) { r = c; g = x } else if (h < 120) { r = x; g = c } else if (h < 180) { g = c; b = x }
  else if (h < 240) { g = x; b = c } else if (h < 300) { r = x; b = c } else { r = c; b = x }
  const to = (v: number) => Math.round((v + m) * 255).toString(16).padStart(2, '0')
  return '#' + to(r) + to(g) + to(b)
}
// 给任意 CSS 颜色注入 alpha:hex3/6/8 → rgba();rgb()/hsl() → rgba()/hsla();其余原样回退。
// 用于 ECharts 面积填充等需要"主色 + 透明度"的场景(裸字符串拼 hex alpha 对非 6 位 hex 主色会产生非法颜色)。
function toRgba(color: string, a: number): string {
  const c = color.trim()
  let m = /^#([0-9a-f]{8})$/i.exec(c) || /^#([0-9a-f]{6})$/i.exec(c)
  if (m) { const n = parseInt(m[1].slice(0, 6), 16); return `rgba(${(n >> 16) & 255},${(n >> 8) & 255},${n & 255},${a})` }
  m = /^#([0-9a-f]{3})$/i.exec(c)
  if (m) { const s = m[1]; return `rgba(${parseInt(s[0] + s[0], 16)},${parseInt(s[1] + s[1], 16)},${parseInt(s[2] + s[2], 16)},${a})` }
  // rgb()/rgba():抽前三通道(容忍逗号或空格分隔),用新 alpha 重组(不沿用旧 alpha、不产出非法 CSS)。
  m = /^rgba?\(\s*([0-9.]+)[\s,]+([0-9.]+)[\s,]+([0-9.]+)/i.exec(c)
  if (m) return `rgba(${+m[1]},${+m[2]},${+m[3]},${a})`
  // hsl()/hsla():抽 h / s% / l%。
  m = /^hsla?\(\s*([0-9.]+)(?:deg)?[\s,]+([0-9.]+)%[\s,]+([0-9.]+)%/i.exec(c)
  if (m) return `hsla(${+m[1]},${+m[2]}%,${+m[3]}%,${a})`
  return c // 未知:原样(safeColor 已保证合法)
}
// c0=品牌色 / c1=中段 / c2=端点(色相旋转,更亮) / light=同色相浅色(单色渐变条) / num=同色相压暗(强调大数字,高对比)。
const gradStops = computed(() => {
  const hsl = hexToHsl(primary.value)
  if (!hsl) return { c0: primary.value, c1: primary.value, c2: primary.value, light: primary.value, num: primary.value }
  const [h, s, l] = hsl
  return {
    c0: primary.value,
    c1: hslToHex(h + 22, Math.min(1, s * 0.98), Math.min(0.62, l + 0.04)),
    c2: hslToHex(h + 46, Math.min(1, s * 0.92), Math.min(0.66, l + 0.08)),
    // 消色让步:纯灰/近灰主色(s<0.08)浅端保持灰,不被 0.35 饱和度下限反噬出红相。
    light: hslToHex(h, s < 0.08 ? 0 : Math.max(0.35, s * 0.7), Math.min(0.78, l + 0.2)),
    // 强调数字用同色相压暗(l≤0.5),保证对白底高对比,不取渐变亮端点 c2。
    num: hslToHex(h, s, Math.min(0.5, l)),
  }
})
const gradCss = computed(() => `linear-gradient(96deg, ${gradStops.value.c0} 0%, ${gradStops.value.c1} 52%, ${gradStops.value.c2} 100%)`)
const rootStyle = computed(() => ({
  '--ai-primary': primary.value,
  '--ai-accent': gradStops.value.c2,
  '--ai-grad': gradCss.value,
  '--ai-bg': `url(${BASE}ai-board-bg.svg)`,
} as Record<string, string>))
// ECharts 线性渐变(水平 / 垂直),供各图表系列描边/填充用品牌渐变。
function gH(a: string, b: string) { return new echarts.graphic.LinearGradient(0, 0, 1, 0, [{ offset: 0, color: a }, { offset: 1, color: b }]) }
function gV(a: string, b: string) { return new echarts.graphic.LinearGradient(0, 0, 0, 1, [{ offset: 0, color: a }, { offset: 1, color: b }]) }
const FONT = 'Oxanium,"Noto Sans SC",system-ui,sans-serif'
const TIP = { backgroundColor: 'rgba(255,255,255,.97)', borderColor: '#e6e6f5', borderWidth: 1, textStyle: { color: '#1c2030' }, extraCssText: 'box-shadow:0 8px 24px -8px rgba(54,46,140,.3);border-radius:9px;' }

function pctN(v: number): number { return Math.round((v || 0) * 100) }

// ── 数字滚动指令 ──
type CountEl = HTMLElement & { __raf?: number }
const vCount = {
  mounted(el: CountEl, b: { value: { to: number } }) {
    const to = b.value.to || 0
    if (reduceMotion) { el.textContent = String(to); return }
    const t0 = performance.now()
    const step = (now: number) => {
      const t = Math.min(1, (now - t0) / 1100)
      el.textContent = String(Math.round(to * (1 - Math.pow(1 - t, 3))))
      if (t < 1) el.__raf = requestAnimationFrame(step)
    }
    el.__raf = requestAnimationFrame(step)
  },
  unmounted(el: CountEl) { if (el.__raf) cancelAnimationFrame(el.__raf) },
}

// ── KPI ──
const kpis = computed(() => {
  const v = h.value
  const dl = d.value.deltas // 近7日真实环比(基线不足时缺省 → delta=null,不显页脚)
  const list = [
    { ic: 'gauge', color: primary.value, value: v.visibility_score, suffix: '', label: 'AI 可见度综合分', delta: dl ? dl.visibility_score : null, deltaUnit: '分' },
    { ic: 'eye', color: '#0b63f6', value: pctN(v.visibility_rate), suffix: '%', label: '品牌可见占比', delta: dl ? dl.visibility_rate : null, deltaUnit: '个百分点' },
    { ic: 'medal', color: '#f5a623', value: pctN(v.top1_rate), suffix: '%', label: 'Top1 首选占比', delta: dl ? dl.top1_rate : null, deltaUnit: '个百分点' },
    { ic: 'quote', color: '#14b8a6', value: pctN(v.citation_rate), suffix: '%', label: '信源引用率', delta: dl ? dl.citation_rate : null, deltaUnit: '个百分点' },
    { ic: 'star', color: '#b95cff', value: pctN(v.recommend_rate), suffix: '%', label: '推荐率', delta: dl ? dl.recommend_rate : null, deltaUnit: '个百分点' },
  ]
  if (v.keywords_covered > 0) list.push({ ic: 'words', color: '#4a90e2', value: scaleCoveredWords(v.keywords_covered), suffix: '', label: '累计覆盖词', delta: null, deltaUnit: '词' })
  else list.push({ ic: 'answers', color: '#4a90e2', value: v.monitored_answers, suffix: '', label: 'AI 回答总数', delta: dl ? dl.keywords : null, deltaUnit: '条' })
  return list
})
// KPI 环比页脚:窗口说明 + 带符号格式化;heatCell:热力单元按值归一着色(品牌主色,深=能见度高)。
const deltaWindow = computed(() => d.value.deltas?.window_label || '')
function deltaRound(v: number): number { return Math.round(v * 10) / 10 }
// 符号与涨跌色都取【四舍五入后】同一个值;舍入后为 0(含 ±0)按持平处理,不带符号、配中性色。
function fmtDelta(v: number): string {
  const r = deltaRound(v)
  if (r === 0) return '0'
  return (r > 0 ? '+' : '') + (Number.isInteger(r) ? String(r) : r.toFixed(1))
}
function deltaClass(v: number): string { const r = deltaRound(v); return r > 0 ? 'up' : r < 0 ? 'down' : 'flat' }
// WCAG 相对亮度(0=黑,1=白),仅接受 #rrggbb。用于按【真实感知亮度】选热力字色——
// HSL 的 lightness 不等于相对亮度(对蓝色高估、对黄/青低估),不能拿来判字色对比。
function relLum(hex: string): number {
  const n = parseInt(hex.slice(1), 16)
  const lin = (v: number) => { const c = v / 255; return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4) }
  return 0.2126 * lin((n >> 16) & 255) + 0.7152 * lin((n >> 8) & 255) + 0.0722 * lin(n & 255)
}
const HEAT_DARK = '#16181d' // 近黑深字,缩小白/深字对比交叉区,逼近 AA
function heatCell(val: number): Record<string, string> {
  const max = Math.max(0.0001, d.value.competitor_heat?.max || 1) // 真实峰值(后端不含 ratio 美化)
  const r = Math.min(1, Math.max(0, val) / max) // 本品牌展示值超真实峰值则饱和(美化态最深)
  const hsl = hexToHsl(primary.value)
  // 非 hex 主色:alpha 叠白底(浅),恒用深字最稳。
  if (!hsl) return { background: toRgba(primary.value, +(0.1 + r * 0.5).toFixed(2)), color: HEAT_DARK }
  const bg = hslToHex(hsl[0], hsl[1] < 0.08 ? 0 : hsl[1], 0.95 - r * 0.6) // 浅(低能见)→深(高能见)
  // 字色按合成后真实相对亮度选:暗底白字、亮底深字,各主色相(蓝/amber/青/灰)都达标。
  return { background: bg, color: relLum(bg) < 0.2 ? '#fff' : HEAT_DARK }
}

// ── Lucide 内联描边图标 ──
const ICP: Record<string, string> = {
  gauge: '<path d="m12 14l4-4M3.34 19a10 10 0 1 1 17.32 0"/>',
  eye: '<path d="M2.06 12.35a1 1 0 0 1 0-.7a10.75 10.75 0 0 1 19.88 0a1 1 0 0 1 0 .7a10.75 10.75 0 0 1-19.88 0"/><circle cx="12" cy="12" r="3"/>',
  medal: '<path d="M7.21 15L2.66 7.14a2 2 0 0 1 .13-2.2L4.4 2.8A2 2 0 0 1 6 2h12a2 2 0 0 1 1.6.8l1.6 2.14a2 2 0 0 1 .14 2.2L16.79 15"/><circle cx="12" cy="17" r="5"/>',
  quote: '<path d="M16 8h-2v4a2 2 0 0 0 2 2"/><path d="M22 17a2 2 0 0 1-2 2H6.83a2 2 0 0 0-1.42.59l-2.2 2.2A.71.71 0 0 1 2 21.29V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/><path d="M10 8H8v4a2 2 0 0 0 2 2"/>',
  star: '<path d="M11.5 2.3a.53.53 0 0 1 .95 0l2.31 4.68a2.12 2.12 0 0 0 1.6 1.16l5.16.76a.53.53 0 0 1 .3.9l-3.74 3.64a2.12 2.12 0 0 0-.61 1.88l.88 5.14a.53.53 0 0 1-.77.56l-4.62-2.43a2.12 2.12 0 0 0-1.97 0L6.4 21a.53.53 0 0 1-.77-.56l.88-5.14a2.12 2.12 0 0 0-.61-1.88L2.16 9.8a.53.53 0 0 1 .29-.9l5.17-.76a2.12 2.12 0 0 0 1.6-1.16z"/>',
  words: '<path d="M4 9h16M4 15h16M10 3L8 21m8-18l-2 18"/>',
  answers: '<path d="M22 17a2 2 0 0 1-2 2H6.83a2 2 0 0 0-1.42.59l-2.2 2.2A.71.71 0 0 1 2 21.29V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"/>',
  external: '<path d="M15 3h6v6m-11 5L21 3m-3 10v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>',
  link: '<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>',
  bulb: '<path d="M15 14c.2-1 .7-1.7 1.5-2.5c1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5c.7.7 1.3 1.5 1.5 2.5m0 4h6m-5 4h4"/>',
  download: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="M7 10l5 5 5-5"/><path d="M12 15V3"/>',
  info: '<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>',
}
function ic(n: string, sz = 16): string {
  return `<svg class="ic-svg" width="${sz}" height="${sz}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${ICP[n] || ''}</svg>`
}

// ── 趋势(日/周/月) ──
type TrendKey = 'day' | 'week' | 'month'
const trendKey = ref<TrendKey>('day')
const trendPeriods = [{ k: 'day' as TrendKey, label: '日' }, { k: 'week' as TrendKey, label: '周' }, { k: 'month' as TrendKey, label: '月' }]
function trendData(k: TrendKey): AITrend {
  const dd = d.value
  if (k === 'day' && dd.trend_daily && dd.trend_daily.buckets.length >= 2) return dd.trend_daily
  if (k === 'week' && dd.trend_weekly && dd.trend_weekly.buckets.length >= 2) return dd.trend_weekly
  return dd.trend
}
const trendSub = computed(() => {
  const t = trendData(trendKey.value)
  const lbl = trendKey.value === 'day' ? '按日' : trendKey.value === 'week' ? '按周' : '按月'
  return `近 ${t.buckets.length} 个数据点 · ${lbl}`
})

// ── ECharts 实例管理 ──
const elTrend = ref<HTMLElement>(); const elScore = ref<HTMLElement>(); const elPlat = ref<HTMLElement>()
const elComp = ref<HTMLElement>(); const elSenti = ref<HTMLElement>(); const elKw = ref<HTMLElement>(); const elRadar = ref<HTMLElement>()
const insts: ReturnType<typeof echarts.init>[] = []
function init(el: HTMLElement | undefined, opt: echarts.EChartsCoreOption): ReturnType<typeof echarts.init> | null {
  if (!el) return null
  const c = echarts.init(el)
  c.setOption({ animationDuration: reduceMotion ? 0 : 900, animationDurationUpdate: reduceMotion ? 0 : 300, animationEasing: 'cubicOut', textStyle: { fontFamily: FONT }, ...opt })
  insts.push(c); return c
}
let trendChart: ReturnType<typeof echarts.init> | null = null
function renderTrend() {
  const t = trendData(trendKey.value)
  const opt: echarts.EChartsCoreOption = {
    grid: { left: 36, right: 18, top: 16, bottom: 26 },
    tooltip: { trigger: 'axis', ...TIP },
    xAxis: { type: 'category', boundaryGap: false, data: t.buckets, axisLine: { lineStyle: { color: '#e2e1f0' } }, axisTick: { show: false }, axisLabel: { color: '#7a8194', fontSize: 10, interval: trendKey.value === 'day' ? 4 : 0 } },
    yAxis: { max: 100, splitLine: { lineStyle: { color: '#f0eff8' } }, axisLabel: { color: '#7a8194', fontSize: 10 } },
    series: [{ type: 'line', smooth: true, symbol: 'circle', symbolSize: 6, data: t.visibility, lineStyle: { width: 3, color: gH(gradStops.value.c0, gradStops.value.c2) }, itemStyle: { color: primary.value, borderColor: '#fff', borderWidth: 2 }, areaStyle: { color: gV(toRgba(primary.value, 0.25), toRgba(primary.value, 0.01)) } }],
  }
  if (!trendChart) trendChart = init(elTrend.value, opt)
  else trendChart.setOption(opt)
}
function setTrend(k: TrendKey) { trendKey.value = k; renderTrend() }

function renderAll() {
  renderTrend()
  // 综合分 gauge
  init(elScore.value, { series: [{ type: 'gauge', startAngle: 210, endAngle: -30, radius: '82%', center: ['50%', '58%'], progress: { show: true, width: 14, roundCap: true, itemStyle: { color: gH(gradStops.value.c0, gradStops.value.c2) } }, axisLine: { lineStyle: { width: 14, color: [[1, '#ecebf8']] } }, pointer: { show: false }, axisTick: { show: false }, splitLine: { show: false }, axisLabel: { show: false }, title: { show: true, offsetCenter: [0, '36%'], fontSize: 11, color: '#7a8194' }, detail: { valueAnimation: true, offsetCenter: [0, '-2%'], fontSize: 44, fontWeight: 800, fontFamily: FONT, color: gradStops.value.num, formatter: '{value}' }, data: [{ value: h.value.visibility_score, name: `Top1 首选占比 ${pctN(h.value.top1_rate)}%` }], min: 0, max: 100 }] })
  // 平台矩阵
  const ps = [...d.value.platforms].slice(0, 6).reverse()
  if (ps.length) {
    init(elPlat.value, { grid: { left: 70, right: 20, top: 8, bottom: 22 }, tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' }, ...TIP }, legend: { bottom: 0, itemWidth: 11, itemHeight: 7, textStyle: { fontSize: 10, color: '#7a8194' } }, xAxis: { max: 100, splitLine: { lineStyle: { color: '#f0eff8' } }, axisLabel: { show: false }, axisLine: { show: false }, axisTick: { show: false } }, yAxis: { type: 'category', data: ps.map(p => p.name), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: '#3b4151', fontSize: 11 } }, series: [{ name: '可见占比', type: 'bar', barWidth: 7, itemStyle: { borderRadius: 4, color: gH(gradStops.value.c0, gradStops.value.light) }, data: ps.map(p => pctN(p.mention_rate)) }, { name: 'Top1', type: 'bar', barWidth: 7, itemStyle: { borderRadius: 4, color: gH('#14b8a6', '#7fded0') }, data: ps.map(p => pctN(p.top1_rate)) }] })
  }
  // 竞品
  if (d.value.competitors.length) {
    const cs = [...d.value.competitors].sort((a, b) => (b.is_self ? 1 : 0) - (a.is_self ? 1 : 0) || b.visibility_rate - a.visibility_rate).slice(0, 6).reverse()
    init(elComp.value, { grid: { left: 64, right: 40, top: 6, bottom: 6 }, tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' }, ...TIP }, xAxis: { max: 100, splitLine: { show: false }, axisLabel: { show: false }, axisLine: { show: false }, axisTick: { show: false } }, yAxis: { type: 'category', data: cs.map(c => c.name), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: '#3b4151', fontSize: 11, fontWeight: 600 } }, series: [{ type: 'bar', barWidth: 13, label: { show: true, position: 'right', formatter: (p: { value: number }) => p.value + '%', color: '#3b4151', fontFamily: FONT, fontWeight: 700 }, itemStyle: { borderRadius: 6, color: (p: { dataIndex: number }) => (cs[p.dataIndex].is_self ? gH(gradStops.value.c0, gradStops.value.c2) : '#c3c6f0') }, data: cs.map(c => pctN(c.visibility_rate)) }] })
  }
  // 舆情
  if (sentiTotal.value > 0) {
    const s = d.value.sentiment
    init(elSenti.value, { tooltip: { trigger: 'item', ...TIP }, legend: { orient: 'vertical', right: 4, top: 'center', itemWidth: 9, itemHeight: 9, textStyle: { fontSize: 11, color: '#3b4151' } }, series: [{ type: 'pie', radius: ['56%', '78%'], center: ['34%', '50%'], label: { show: true, position: 'center', formatter: `{a|${pctN(sentiPos.value)}%}\n{b|正向率}`, rich: { a: { fontSize: 26, fontWeight: 800, fontFamily: FONT, color: '#1c2030' }, b: { fontSize: 11, color: '#7a8194', padding: [3, 0, 0, 0] } } }, emphasis: { scale: true, scaleSize: 5 }, itemStyle: { borderColor: '#fff', borderWidth: 2 }, data: [{ value: s.positive, name: '正面', itemStyle: { color: gH('#14b8a6', '#5cdcc6') } }, { value: s.neutral, name: '中性', itemStyle: { color: '#f5a623' } }, { value: s.negative, name: '负面', itemStyle: { color: '#f56c6c' } }] }] })
  }
  // 拓词进度
  if (kp.value && kp.value.pool_size > 0) {
    init(elKw.value, { series: [{ type: 'gauge', startAngle: 90, endAngle: -270, radius: '86%', center: ['50%', '50%'], progress: { show: true, width: 13, roundCap: true, itemStyle: { color: gH(gradStops.value.c0, gradStops.value.c2) } }, axisLine: { lineStyle: { width: 13, color: [[1, '#ecebf8']] } }, pointer: { show: false }, axisTick: { show: false }, splitLine: { show: false }, axisLabel: { show: false }, title: { show: true, offsetCenter: [0, '28%'], fontSize: 11, color: '#7a8194' }, detail: { valueAnimation: true, offsetCenter: [0, '-6%'], fontSize: 26, fontWeight: 800, fontFamily: FONT, color: gradStops.value.num, formatter: '{value}%' }, data: [{ value: pctN(kp.value.rate), name: `${scaleCoveredWords(kp.value.covered)} / ${scaleCoveredWords(kp.value.pool_size)} 词` }], min: 0, max: 100 }] })
  }
  // 雷达
  if (d.value.dimensions.length >= 3) {
    init(elRadar.value, { tooltip: TIP, radar: { indicator: d.value.dimensions.map(dm => ({ name: dm.dimension, max: 100 })), radius: '62%', center: ['50%', '52%'], splitNumber: 4, axisName: { color: '#7a8194', fontSize: 9 }, splitLine: { lineStyle: { color: '#e6e5f5' } }, splitArea: { areaStyle: { color: ['#fbfbff', '#f4f4fc'] } }, axisLine: { lineStyle: { color: '#e6e5f5' } } }, series: [{ type: 'radar', data: [{ value: d.value.dimensions.map(dm => dm.score), areaStyle: { color: toRgba(primary.value, 0.22) }, lineStyle: { color: primary.value, width: 2 }, itemStyle: { color: primary.value } }] }] })
  }
}

// ── 平台筛选 + 记录翻页 ──
const platFilter = ref('')
const platCounts = computed(() => {
  const m = new Map<string, number>()
  for (const a of d.value.answer_details) m.set(a.platform, (m.get(a.platform) || 0) + 1)
  return [...m.entries()].map(([name, count]) => ({ name, count })).sort((a, b) => b.count - a.count)
})
// 空守卫:resp 为 null 时也返回空数组——否则 watch(recPages) 在 setup 同步阶段解引用 d.value(resp.value!)会抛错中断 setup,onMounted 不注册 → 大屏白屏。
const filteredRecords = computed(() => {
  const list = resp.value?.dashboard.answer_details ?? []
  return platFilter.value ? list.filter(a => a.platform === platFilter.value) : list
})
const REC_PER = 10
const recPage = ref(1)
const recPages = computed(() => Math.max(1, Math.ceil(filteredRecords.value.length / REC_PER)))
const recStart = computed(() => (recPage.value - 1) * REC_PER)
const pagedRecords = computed(() => filteredRecords.value.slice(recStart.value, recStart.value + REC_PER))
function setFilter(name: string) { platFilter.value = name; recPage.value = 1 }
watch(recPages, () => { if (recPage.value > recPages.value) recPage.value = recPages.value })
// 明细动态学习提示(条数随真实记录;空守卫同 filteredRecords)。
const recNotice = computed(() => {
  const n = resp.value?.dashboard.answer_details.length ?? 0
  return `AI 大模型具有动态学习、千人千面特性,同一问题在不同时间或地区查询可能略有差异;下表为最近 ${n} 条真实测评记录,可点「查看对话」回看原始答复。`
})

function sentiClass(s: string) { return s === 'positive' ? 'pos' : s === 'negative' ? 'neg' : 'neu' }
function sentiLabel(s: string) { return s === 'positive' ? '😊 正面' : s === 'negative' ? '😞 负面' : '😐 中性' }

// ── 舆情 ──
const sentiTotal = computed(() => { const s = d.value.sentiment; return (s.positive || 0) + (s.neutral || 0) + (s.negative || 0) })
const sentiPos = computed(() => (sentiTotal.value ? d.value.sentiment.positive / sentiTotal.value : 0))
// 平台矩阵:有平台但值全 0(纯真实无美化的空态)时,渲染出来是条形全空的"破图",改显占位。
const platHasData = computed(() => d.value.platforms.some(p => p.mention_rate > 0 || p.top1_rate > 0))

// ── 信源 ──
function barW(share: number): string {
  const max = Math.max(0.0001, ...(ci.value?.domains.map(x => x.share) || [1]))
  return Math.max(8, Math.round((share / max) * 100)) + '%'
}
// 来源名榜(citation_sources 回退)条宽:相对该组最大 share 归一化。
function srcW(share: number): string {
  const max = Math.max(0.0001, ...d.value.citation_sources.map(x => x.share))
  return Math.max(8, Math.round((share / max) * 100)) + '%'
}
// 信源站点图标:用真实 favicon(失败则隐藏,不退化成首字/空白占位);域名站不属于 AI 平台,故不用 platformIcon。
function favicon(domain: string): string { return domain ? `https://${domain}/favicon.ico` : '' }
function onImgErr(e: Event) { const t = e.target as HTMLElement | null; if (t) t.style.display = 'none' }
const citedArticles = computed(() => {
  if (!ci.value) return [] as { title: string; link: string; host: string; site: string }[]
  const out: { title: string; link: string; host: string; site: string }[] = []
  for (const dm of ci.value.domains) {
    for (const s of dm.samples || []) {
      let host = ''
      try { host = new URL(s.link).hostname.replace(/^www\./, '') } catch { host = dm.domain }
      out.push({ title: s.title || s.link, link: s.link, host, site: dm.site_name })
    }
  }
  return out.slice(0, 8)
})

// ── 词云 ──
const maxAttr = computed(() => Math.max(1, ...d.value.brand_attributes.map(a => a.weight)))
function attrStyle(w: number): Record<string, string> { return { fontSize: 13 + Math.round((w / maxAttr.value) * 10) + 'px' } }

function priorityLabel(p: string): string { return p === 'high' ? '高优先' : p === 'medium' ? '中优先' : '建议' }

// ── 导出 PDF:无论在什么设备/分辨率打开,导出件一律【标准桌面版】布局 ──
// window.print() 会把当前响应式视图(手机上是单列)打进 PDF。故导出前强制套上 force-desktop(固定桌面宽度+
// 桌面列数+顶栏横排),并 resize 所有 ECharts 到新的桌面宽度,待布局/重绘稳定再 print;afterprint 还原。
const forceDesktop = ref(false)
function resizeCharts() { insts.forEach(c => c.resize()); trendChart?.resize() }
async function onExport() {
  forceDesktop.value = true
  await nextTick()
  resizeCharts()
  await new Promise(r => setTimeout(r, 280)) // 等桌面宽度布局 + ECharts 重绘到位
  window.print()
  // 兜底:部分浏览器(尤其取消打印)afterprint 不触发,延时还原一次。
  setTimeout(() => { if (forceDesktop.value) { forceDesktop.value = false; nextTick(resizeCharts) } }, 1200)
}
function onAfterPrint() { if (forceDesktop.value) { forceDesktop.value = false; nextTick(resizeCharts) } }
// ── 鼠标跟随光晕(科技感、克制):仅在精确指针(非触屏)且未要求减少动态时启用;rAF 节流直接改 style(不走响应式)。──
const spotEl = ref<HTMLElement>()
let spotRaf = 0, spotX = 0, spotY = 0
function onPointerMove(e: MouseEvent) {
  spotX = e.clientX; spotY = e.clientY
  if (spotRaf) return
  spotRaf = requestAnimationFrame(() => {
    spotRaf = 0
    const el = spotEl.value
    if (el) { el.style.transform = `translate(${spotX}px, ${spotY}px) translate(-50%, -50%)`; el.style.opacity = '.6' }
  })
}
const finePointer = typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia('(hover: hover) and (pointer: fine)').matches

let ro: ResizeObserver | null = null
onMounted(async () => {
  const code = String(route.query.code || '').trim()
  if (!code) { errorMsg.value = '缺少分享码'; loading.value = false; return }
  try {
    const { data } = await aiReportApi.get(code)
    resp.value = data
    document.title = `${data.subject_name} · AI 可见度数据看板`
    // 默认趋势:有日数据用日,否则月
    trendKey.value = data.dashboard.trend_daily && data.dashboard.trend_daily.buckets.length >= 2 ? 'day' : 'month'
    // ⚠ 必须先关 loading,让含图表容器的 wrap(v-else-if="resp")先渲染出来;否则 renderAll 时
    // 容器还在 loading 分支下未挂载,各 ref 为 undefined → init() 全返回 null → 6 个图表永久空白。
    loading.value = false
    await nextTick()
    renderAll()
    ro = new ResizeObserver(() => insts.forEach(c => c.resize()))
    if (typeof document !== 'undefined') ro.observe(document.body)
    if (finePointer && !reduceMotion) window.addEventListener('mousemove', onPointerMove, { passive: true })
    window.addEventListener('afterprint', onAfterPrint)
  } catch { errorMsg.value = '看板不存在或已关闭'; loading.value = false }
})
onUnmounted(() => {
  ro?.disconnect(); insts.forEach(c => c.dispose())
  window.removeEventListener('mousemove', onPointerMove); if (spotRaf) cancelAnimationFrame(spotRaf)
  window.removeEventListener('afterprint', onAfterPrint)
})
</script>

<style scoped>
.ai-board {
  --ai-primary: #5258ff; --ink: #1c2030; --ink-2: #3b4151; --muted: #6b7280; --faint: #9aa0b4;
  --line: #e9e7f5; --line-soft: #eef0f6; --shadow: 0 8px 26px -16px rgba(54,46,140,.28), 0 1px 3px -1px rgba(54,46,140,.08);
  --r: 16px; --num: 'Oxanium', ui-monospace, system-ui, sans-serif;
  min-height: 100vh; color: var(--ink); font-variant-numeric: tabular-nums;
  font-family: 'Noto Sans SC', system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif;
  /* 中性网格/水印叠层(svg)在上,品牌派生的氛围光晕在下——随主色变化,非蓝品牌也协调 */
  background:
    var(--ai-bg, none) top center / 100% auto no-repeat fixed,
    radial-gradient(1100px 520px at 16% -8%, color-mix(in srgb, var(--ai-primary) 14%, transparent) 0%, transparent 60%),
    radial-gradient(1000px 560px at 100% 0%, color-mix(in srgb, var(--ai-accent) 14%, transparent) 0%, transparent 55%),
    linear-gradient(176deg, color-mix(in srgb, var(--ai-primary) 9%, #fcfbff) 0%, #f6f7fc 42%, color-mix(in srgb, var(--ai-accent) 9%, #fcfbff) 100%) fixed;
}
.num { font-family: var(--num); }
.state-box { display: flex; align-items: center; justify-content: center; min-height: 100vh; }
.boot { color: var(--muted); }
.wrap { max-width: 1320px; margin: 0 auto; padding: 18px 26px 70px; position: relative; z-index: 1; }
:deep(.ic-svg) { flex-shrink: 0; vertical-align: -.18em; }

.top { display: flex; align-items: center; justify-content: space-between; gap: 20px; padding: 8px 4px 16px; border-bottom: 1px solid var(--line); margin-bottom: 20px; }
.brand { display: flex; align-items: center; gap: 12px; }
.blogo { height: 38px; border-radius: 10px; }
.bmark { width: 38px; height: 38px; border-radius: 11px; background: var(--ai-grad); display: grid; place-items: center; color: #fff; font-family: var(--num); font-weight: 800; font-size: 18px; }
.bname { font-weight: 900; font-size: 17px; letter-spacing: .01em; }
.bsub { font-size: 12px; color: var(--muted); margin-top: 1px; }
.topctl { display: flex; align-items: center; gap: 16px; }
.cdate { font-size: 12px; color: var(--muted); }
/* 企业客户(被测主体)块:名+更新时间右对齐 + 客户自有 logo */
.subject { display: flex; align-items: center; gap: 10px; }
.subj-meta { display: flex; flex-direction: column; gap: 2px; align-items: flex-end; }
.subj-name { font-size: 13px; font-weight: 700; color: var(--ink-2); line-height: 1.2; }
.subj-logo { height: 32px; max-width: 120px; object-fit: contain; border-radius: 7px; border: 1px solid var(--line-soft); padding: 2px 4px; background: #fff; }
.cta { padding: 2px; border-radius: 999px; background: var(--ai-grad); border: 0; cursor: pointer; box-shadow: 0 8px 18px -10px color-mix(in srgb, var(--ai-primary) 55%, transparent); transition: transform .2s; }
.cta:hover { transform: translateY(-1px); }
.cta span { display: inline-flex; align-items: center; gap: 6px; background: #fff; color: var(--ink-2); font-weight: 700; font-size: 12.5px; border-radius: 999px; padding: 8px 16px; }
.cta span :deep(.ic-svg) { color: var(--ai-primary); }

.sl { display: flex; align-items: center; gap: 8px; margin: 0 2px 12px; font-weight: 800; font-size: 15px; }
.sl .bar { width: 4px; height: 15px; border-radius: 2px; background: var(--ai-grad); }
.sl small { font-weight: 500; font-size: 12px; color: var(--muted); }
.mt { margin-top: 22px; }
.grid { display: grid; gap: 14px; }
/* minmax(0,1fr):防止 ECharts canvas / 热力表的 min-content 把等宽轨道撑破导致列宽不均、图表/表格溢出被裁 */
.g6 { grid-template-columns: repeat(6, minmax(0, 1fr)); } .g3 { grid-template-columns: repeat(3, minmax(0, 1fr)); } .g2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.s2 { grid-column: span 2; }
.card { background: #fff; border: 1px solid var(--line); border-radius: var(--r); padding: 16px; box-shadow: var(--shadow); }
.ct { font-size: 13px; font-weight: 700; color: var(--ink-2); display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.cs { font-size: 11.5px; color: var(--muted); margin: 3px 0 10px; }
.dim { color: var(--faint); } .dim2 { font-weight: 500; color: var(--muted); }
.ec { width: 100%; }

.kpi-grid { margin-bottom: 0; }
.kpi { background: #fff; border: 1px solid var(--line); border-radius: var(--r); padding: 15px 16px; box-shadow: var(--shadow); }
.kpi-h { display: flex; align-items: center; gap: 11px; }
.kpi-ic { width: 42px; height: 42px; border-radius: 12px; display: grid; place-items: center; flex-shrink: 0; }
.kpi-ic :deep(.ic-svg) { width: 21px; height: 21px; }
.kpi-v { font-family: var(--num); font-weight: 800; font-size: 27px; line-height: 1; }
.kpi-v small { font-size: 15px; color: var(--muted); font-weight: 600; }
.kpi-l { font-size: 12px; color: var(--muted); margin-top: 3px; }
.kpi-d { margin-top: 10px; padding-top: 9px; border-top: 1px dashed var(--line-soft); font-size: 11px; color: var(--muted); display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: center; }
.kpi-d b { font-family: var(--num); font-weight: 700; }
.kpi-d b.up { color: #0e9384; } .kpi-d b.down { color: #c0392b; } .kpi-d b.flat { color: var(--muted); }

.seg { display: inline-flex; background: #f1f1fb; border: 1px solid var(--line); border-radius: 8px; padding: 2px; }
.seg button { border: 0; background: none; font-family: inherit; font-size: 11.5px; font-weight: 600; color: var(--muted); padding: 3px 11px; border-radius: 6px; cursor: pointer; }
.seg button.on { background: #fff; color: var(--ai-primary); box-shadow: 0 1px 3px rgba(0,0,0,.08); }

.notice { display: flex; gap: 9px; align-items: center; padding: 10px 14px; background: #fff8ec; border: 1px solid #f3d999; border-radius: 10px; font-size: 12px; color: #7a5d1c; line-height: 1.5; margin-bottom: 12px; }
.notice :deep(.ic-svg) { color: #d39a2a; flex-shrink: 0; }
.pills { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 14px; }
.pill { display: inline-flex; align-items: center; gap: 7px; padding: 6px 12px; border-radius: 9px; border: 1px solid var(--line); background: #fff; font-size: 12px; color: var(--ink-2); cursor: pointer; transition: all .15s; }
.pill:hover { border-color: #c9c8ee; }
.pill.on { background: var(--ai-primary); border-color: var(--ai-primary); color: #fff; }
.pico { width: 16px; height: 16px; border-radius: 4px; object-fit: contain; background: #fff; }
.pdot { width: 14px; height: 14px; border-radius: 4px; }
.pc { font-family: var(--num); font-size: 11px; opacity: .7; }
.pill.on .pc { opacity: .85; }

.tbl-wrap { overflow-x: auto; }
.tbl { width: 100%; border-collapse: collapse; font-size: 12.5px; }
.tbl thead th { text-align: left; font-weight: 600; color: var(--muted); font-size: 11.5px; padding: 9px 10px; border-bottom: 1px solid var(--line); background: #fafaff; white-space: nowrap; }
.tbl tbody td { padding: 11px 10px; border-bottom: 1px solid var(--line-soft); vertical-align: middle; }
.tbl tbody tr:hover { background: #f7f7fd; }
.kwt { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; font-weight: 700; color: #0e9384; background: #14b8a614; border: 1px solid #14b8a636; border-radius: 99px; padding: 1px 8px; }
.q { font-weight: 600; margin-top: 4px; }
.ex { font-size: 11px; color: var(--muted); margin-top: 3px; max-width: 360px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pf { display: inline-flex; align-items: center; gap: 7px; font-weight: 600; }
.bdg { display: inline-flex; align-items: center; gap: 3px; font-size: 11px; font-weight: 700; padding: 2px 8px; border-radius: 99px; white-space: nowrap; }
.bdg.hit { color: #0e9384; background: #14b8a618; } .bdg.miss { color: var(--faint); background: #f1f1f6; }
.bdg.rk { color: var(--ai-primary); background: color-mix(in srgb, var(--ai-primary) 8%, transparent); } .bdg.pos { color: #0e9384; background: #14b8a614; } .bdg.neu { color: #9a7322; background: #f5a62314; } .bdg.neg { color: #c0392b; background: #f56c6c14; }
.op { color: var(--ai-primary); font-weight: 600; display: inline-flex; align-items: center; gap: 4px; }
.pager { display: flex; align-items: center; justify-content: flex-end; gap: 6px; margin-top: 14px; font-size: 12px; }
.pager .meta { color: var(--muted); margin-right: 8px; }
.pager button { min-width: 30px; height: 30px; border: 1px solid var(--line); background: #fff; border-radius: 7px; cursor: pointer; color: var(--ink-2); font-family: var(--num); font-weight: 600; }
.pager button.on { background: var(--ai-primary); border-color: var(--ai-primary); color: #fff; }
.pager button:disabled { opacity: .4; cursor: not-allowed; }

.doms { margin-top: 6px; }
.dom { padding: 10px 8px; margin: 0 -6px; border-radius: 9px; border-bottom: 1px solid var(--line-soft); }
.dom:hover { background: #f7f7fd; } .dom:last-child { border-bottom: 0; }
.dom-top { display: flex; align-items: center; gap: 10px; }
.fav { width: 26px; height: 26px; border-radius: 7px; object-fit: contain; background: #fff; border: 1px solid var(--line-soft); padding: 3px; flex-shrink: 0; }
.dom-n { font-weight: 700; font-size: 13px; flex: 1; }
.dom-s { font-family: var(--num); font-weight: 800; color: var(--ai-primary); font-size: 14px; }
.dom-bar { height: 6px; border-radius: 99px; background: #edecf8; margin: 7px 0 5px; overflow: hidden; }
.dom-bar i { display: block; height: 100%; border-radius: 99px; background: var(--ai-grad); }
.dom-meta { display: flex; justify-content: space-between; font-size: 10.5px; color: var(--faint); }
.hints { margin-top: 12px; padding-top: 12px; border-top: 1px dashed var(--line); }
.ci-sum { display: flex; gap: 9px; align-items: flex-start; padding: 11px 13px; background: #fff7e8; border: 1px solid #f0cd86; border-radius: 10px; font-size: 12.5px; color: #5a4a20; line-height: 1.6; margin-bottom: 10px; }
.ci-sum :deep(.ic-svg) { color: #c9892a; margin-top: 2px; }
.hint { display: flex; align-items: flex-start; gap: 9px; font-size: 12.5px; color: var(--ink-2); padding: 5px 0; }
.hint .hdot { width: 6px; height: 6px; border-radius: 50%; background: #f5a623; margin-top: 7px; flex-shrink: 0; }
.arts { display: flex; flex-direction: column; gap: 9px; margin-top: 4px; }
.art { display: flex; gap: 10px; padding: 9px 10px; border: 1px solid var(--line-soft); border-radius: 9px; background: #fcfcff; text-decoration: none; }
.art:hover { border-color: #c9c8ee; background: #f8f8ff; }
.af { width: 24px; height: 24px; border-radius: 6px; object-fit: contain; background: #fff; border: 1px solid var(--line-soft); padding: 3px; flex-shrink: 0; }
.art-body { min-width: 0; }
.at { display: block; font-size: 12.5px; font-weight: 600; color: var(--ink); line-height: 1.4; }
.au { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; color: var(--ai-primary); margin-top: 3px; }
.au :deep(.ic-svg) { color: var(--faint); }
.ap { display: block; font-size: 10.5px; color: var(--faint); margin-top: 2px; }
.empty { color: var(--faint); font-size: 12.5px; padding: 20px 0; text-align: center; }
/* 通用空态占位:组件无数据时留白显示图标 +「暂无…」;min-height 与图表卡接近,同行不再高低不齐 */
.ph { display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 196px; color: var(--faint); font-size: 12.5px; text-align: center; padding: 16px; line-height: 1.6; }
.ph::before { content: ""; display: block; width: 34px; height: 34px; margin-bottom: 10px; opacity: .5; background: center / contain no-repeat url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%239aa0b4' stroke-width='1.5' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M22 12h-6l-2 3h-4l-2-3H2'/%3E%3Cpath d='M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z'/%3E%3C/svg%3E"); }

.cloud { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-top: 8px; }
.bub { border-radius: 99px; padding: 5px 13px; font-weight: 600; color: var(--ai-primary); background: color-mix(in srgb, var(--ai-primary) 9%, #fff); border: 1px solid color-mix(in srgb, var(--ai-primary) 22%, #fff); }

/* 共享进度条(行业对标 / 排名分布 / 关键词台账) */
.track { position: relative; height: 7px; border-radius: 99px; background: #edecf8; }
.track .me { height: 100%; border-radius: 99px; background: var(--ai-grad); transition: width .9s cubic-bezier(.4,0,.2,1); }
.track .avg { position: absolute; top: -3px; width: 2px; height: 13px; background: #f5a623; border-radius: 2px; transform: translateX(-1px); }
/* 行业对标 */
.bench { display: flex; flex-direction: column; gap: 14px; margin-top: 8px; }
.bench-row .bl { display: flex; justify-content: space-between; font-size: 12px; margin-bottom: 6px; color: var(--ink-2); }
.bench-row .bl b { font-family: var(--num); color: var(--ai-primary); font-weight: 800; }
.bench-row .bd { font-size: 11px; margin-top: 5px; }
.bench-row .bd.up { color: #0e9384; } .bench-row .bd.down { color: #c0392b; }
/* 诊断 */
.diag { display: flex; flex-direction: column; gap: 11px; margin-top: 4px; padding: 0; }
.diag li { display: flex; gap: 9px; font-size: 12.5px; color: var(--ink-2); line-height: 1.6; list-style: none; }
.diag .ddot { width: 6px; height: 6px; border-radius: 50%; background: var(--ai-primary); margin-top: 7px; flex-shrink: 0; }
/* 竞品×平台 能见度热力 */
.heat-wrap { overflow-x: auto; margin-top: 6px; }
.heat { border-collapse: separate; border-spacing: 5px; width: 100%; }
.heat th { font-size: 11px; font-weight: 600; color: var(--muted); text-align: center; padding: 2px 4px; white-space: nowrap; }
.heat th:first-child { text-align: left; }
.heat-name { font-size: 12px; font-weight: 600; color: var(--ink-2); white-space: nowrap; padding: 4px 8px 4px 2px; }
.heat-name.self { color: var(--ai-primary); font-weight: 800; }
.heat-cell { text-align: center; border-radius: 7px; padding: 9px 4px; font-weight: 700; font-size: 12px; min-width: 40px; }
/* 排名分布 */
.rankbars { display: flex; flex-direction: column; gap: 12px; margin-top: 8px; }
.rb-row { display: grid; grid-template-columns: 44px 1fr 46px; align-items: center; gap: 10px; }
.rb-k { font-size: 12px; color: var(--muted); }
.rb-v { text-align: right; font-size: 12px; font-weight: 700; font-family: var(--num); color: var(--ink-2); }
/* 关键词台账 */
.kwcov { display: flex; flex-direction: column; gap: 11px; margin-top: 6px; }
.kc-row { display: grid; grid-template-columns: 1.4fr 1fr auto 46px; align-items: center; gap: 12px; }
.kc-n { font-size: 12.5px; font-weight: 600; color: var(--ink); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.kc-tag { font-size: 10.5px; font-weight: 700; padding: 1px 8px; border-radius: 99px; }
.kc-tag.on { color: #0e9384; background: #14b8a614; } .kc-tag.off { color: #9a7322; background: #f5a62314; }
.kc-v { text-align: right; font-size: 12px; font-weight: 700; font-family: var(--num); color: var(--ai-primary); }

.adv-h { display: flex; align-items: center; gap: 8px; }
.adv-p { font-size: 10.5px; font-weight: 700; padding: 1px 8px; border-radius: 99px; }
.adv-p.p-high { color: #c0392b; background: #f56c6c18; } .adv-p.p-medium { color: #9a7322; background: #f5a62318; } .adv-p.p-low { color: #3b3fae; background: #5258ff14; }
.adv-t { font-weight: 700; font-size: 13.5px; }
.adv-d { font-size: 12.5px; color: var(--muted); line-height: 1.6; margin: 8px 0 0; }

.footer { margin-top: 34px; padding-top: 16px; border-top: 1px solid var(--line); text-align: center; color: var(--faint); font-size: 11.5px; }
.footer a { color: var(--muted); }
.footer .sep { margin: 0 8px; }

/* ── 入场动效:区块级错落淡入上浮。animation 自动播放 + backwards 填充 ——
   动画被禁用(reduce-motion)时回到自然可见态(opacity:1),绝不留白(不靠 class 触发的 transition 门控可见性)。 ── */
@keyframes ai-rise { from { opacity: 0; transform: translateY(16px); } }
.wrap > * { animation: ai-rise .6s cubic-bezier(.16, 1, .3, 1) backwards; }
.wrap > *:nth-child(1) { animation-delay: .02s; } .wrap > *:nth-child(2) { animation-delay: .07s; }
.wrap > *:nth-child(3) { animation-delay: .12s; } .wrap > *:nth-child(4) { animation-delay: .17s; }
.wrap > *:nth-child(5) { animation-delay: .21s; } .wrap > *:nth-child(6) { animation-delay: .25s; }
.wrap > *:nth-child(7) { animation-delay: .29s; } .wrap > *:nth-child(8) { animation-delay: .32s; }
.wrap > *:nth-child(n+9) { animation-delay: .35s; }

/* 卡片悬停"变焦"上浮 + 品牌光晕(只动 transform/shadow,不动布局;指数 ease-out) */
.card, .kpi { transition: transform .28s cubic-bezier(.16, 1, .3, 1), box-shadow .28s ease; }
.card:hover, .kpi:hover { transform: translateY(-4px); box-shadow: 0 18px 44px -22px color-mix(in srgb, var(--ai-primary) 42%, rgba(54, 46, 140, .32)), 0 2px 6px -2px rgba(54, 46, 140, .1); }

/* 鼠标跟随光晕(JS 设 transform/opacity;垫在内容下,仅在缝隙/底色处透出,克制不晃眼) */
.spot { position: fixed; left: 0; top: 0; width: 460px; height: 460px; border-radius: 50%; pointer-events: none; z-index: 0; opacity: 0; background: radial-gradient(circle, color-mix(in srgb, var(--ai-primary) 16%, transparent) 0%, transparent 66%); filter: blur(6px); transition: opacity .5s ease; will-change: transform, opacity; }

/* ── 响应式:平板(2 列)/ 手机(单列 + 顶栏堆叠)/ 大屏(更宽容器) ── */
@media (max-width: 1080px) and (min-width: 561px) {
  .g6 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .g3 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .g2 { grid-template-columns: 1fr; }
  .s2 { grid-column: span 2; }
}
@media (max-width: 560px) {
  .wrap { padding: 14px 14px 56px; }
  .top { flex-direction: column; align-items: stretch; gap: 12px; }
  .topctl { width: 100%; justify-content: space-between; gap: 10px; }
  .subject { flex: 1; min-width: 0; }
  .subj-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .g6 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .g3, .g2 { grid-template-columns: 1fr; }
  .s2 { grid-column: span 1; }
  .sl { font-size: 14px; }
  .kpi-v { font-size: 24px; }
  .tbl-wrap,
  .heat-wrap { margin-inline: -4px; padding-inline: 4px; }
}
@media (max-width: 390px) {
  .wrap { padding: 10px 10px 44px; }
  .topctl { align-items: flex-end; flex-wrap: wrap; }
  .subject { width: 100%; }
  .cta { margin-left: auto; }
  .kpi { padding: 12px; }
  .kpi-ic { width: 36px; height: 36px; border-radius: 10px; }
  .kpi-v { font-size: 21px; }
  .card { padding: 13px; }
  .kc-row { grid-template-columns: minmax(0, 1fr) 52px; }
  .kc-row .track,
  .kc-tag { display: none; }
  .pager { justify-content: flex-start; flex-wrap: wrap; }
}
@media (min-width: 1600px) { .wrap { max-width: 1480px; } }

/* 导出 PDF 强制【标准桌面版】:无论设备宽度,套上 force-desktop 即固定桌面宽度 + 桌面列数 + 顶栏横排,
   覆盖一切响应式断点(类选择器特异性高于媒体查询里的单类选择器)。导出件因此恒为桌面布局,不随手机变单列。 */
.ai-board.force-desktop .wrap { width: 1040px; max-width: 1040px; margin: 0 auto; }
.ai-board.force-desktop .top { flex-direction: row; align-items: center; }
.ai-board.force-desktop .topctl { width: auto; }
.ai-board.force-desktop .g6 { grid-template-columns: repeat(6, minmax(0, 1fr)); }
.ai-board.force-desktop .g3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.ai-board.force-desktop .g2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.ai-board.force-desktop .s2 { grid-column: span 2; }
.ai-board.force-desktop .spot { display: none; }

/* 导出/打印用横向纸面,给桌面多列布局足够宽度;1040px 内容恰好落在 A4 横向可打印区(10mm 边距)内 */
@page { size: A4 landscape; margin: 10mm; }
@media print {
  .ai-board { background: #fff; print-color-adjust: exact; -webkit-print-color-adjust: exact; }
  .cta, .seg, .pager, .pills, .spot { display: none !important; }
  /* 打印态分页时避免在卡片中间断开 */
  .card, .kpi { break-inside: avoid; }
  /* 打印/导出【一律桌面布局】:不随设备或纸张宽度退化成窄屏单列(!important 覆盖响应式断点) */
  .wrap { width: 1040px !important; max-width: 1040px !important; }
  .top { flex-direction: row !important; align-items: center !important; }
  .topctl { width: auto !important; }
  .g6 { grid-template-columns: repeat(6, minmax(0, 1fr)) !important; }
  .g3 { grid-template-columns: repeat(3, minmax(0, 1fr)) !important; }
  .g2 { grid-template-columns: repeat(2, minmax(0, 1fr)) !important; }
  .s2 { grid-column: span 2 !important; }
}
@media (prefers-reduced-motion: reduce) { *, .wrap > * { animation: none !important; transition: none !important; } .spot { display: none !important; } }
</style>
