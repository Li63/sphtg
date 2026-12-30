<!--
  MetricTaskDetailView 任务详情 + 多维分析报告。

  状态分支:
    - running/analyzing: 显示进度条 + 已完成 query 列表(可点缩略图看截图)
    - done:              显示完整报告(评分卡 + 雷达 + 平台可见度 + 情感 + 竞品 + 决策旅程 + 建议 + markdown)
    - failed/cancelled:  显示错误原因

  图表:全部用 SVG 自绘(不引入 echarts,体积可控)
    - 雷达图(dimensions)
    - 横向柱状图(visibility per platform / brand sentiment)
    - 饼图(brand_sentiment)
    - 堆叠柱(stage_per_platform)
-->
<template>
  <div class="page-wrap">
    <PageHeader
      :eyebrow="task?.brand_name || '06 效果监测'"
      :title="task?.name || '任务详情'"
      :subtitle="subtitleText"
    >
      <template #back>
        <a-button @click="$router.push('/metric-dashboard')">
          <template #icon><LeftOutlined /></template>
          返回看板
        </a-button>
      </template>
      <template #actions>
        <a-space>
          <a-tag v-if="task" :color="isBranded ? 'purple' : 'geekblue'">{{ isBranded ? '口碑 / 品牌词测评' : '可见度测评' }}</a-tag>
          <a-tag v-if="task?.execution_channel === 'desktop'" color="blue">本地客户端监测</a-tag>
          <a-tag v-if="task" :color="taskStatusColor[task.status]">{{ taskStatusLabel[task.status] }}</a-tag>
          <a-button
            v-if="task && task.status === 'done'"
            type="primary"
            :loading="exportLoading"
            @click="exportSummary"
          >
            <template #icon><DownloadOutlined /></template>
            导出 PDF 报告
          </a-button>
        </a-space>
      </template>
    </PageHeader>

    <a-skeleton v-if="loading" :paragraph="{ rows: 8 }" />

    <!-- 进行中 -->
    <SectionCard v-if="task && (task.status === 'running' || task.status === 'analyzing' || task.status === 'queued' || task.status === 'waiting_account')" title="任务进行中" subtitle="可以离开此页面,完成后回看板查看">
      <a-progress :percent="task.progress" status="active" />
      <div class="hint mt-2">
        当前阶段:<strong>{{ stageHint(task.stage) }}</strong>；
        <template v-if="task.execution_channel === 'desktop' && task.stage !== 'analyzing'">
          当前任务由本地桌面客户端自动领取执行，请在桌面端保持「AI 自动监测」开启；全部结果回传后服务器将自动完成评分。
        </template>
        <template v-else>
          {{ task.status === 'waiting_account' ? '当前询问正在排队，满足账号和代理的执行条件后会自动继续。' : '系统正按账号和代理的安全间隔询问各平台。' }}
        </template>
      </div>
      <a-row :gutter="16" class="mt-3">
        <a-col :xs="12" :md="6">
          <StatCard tone="violet" label="总询问数" :value="queries.length" />
        </a-col>
        <a-col :xs="12" :md="6">
          <StatCard tone="mint" label="已完成" :value="queries.filter(q => q.status === 'done').length" />
        </a-col>
        <a-col :xs="12" :md="6">
          <StatCard tone="rose" label="失败" :value="queries.filter(q => q.status === 'failed').length" />
        </a-col>
        <a-col :xs="12" :md="6">
          <StatCard tone="amber" label="检测平台" :value="platformList.length" />
        </a-col>
      </a-row>
    </SectionCard>

    <!-- 失败 -->
    <a-alert
      v-if="task && task.status === 'failed'"
      type="error"
      :message="task.error || '任务失败'"
      show-icon
      class="mt-3"
    />

    <!-- 编辑中(pending):任务已建、提问词已生成但还没开跑。
         没有这一支时整页正文会空白(只剩页头)。给:提示 + 继续编辑 + 直接开始。 -->
    <SectionCard
      v-if="task && task.status === 'pending'"
      title="任务尚未开始"
      subtitle="确认提问词后即可开始测评"
      class="mt-3"
    >
      <a-alert
        type="info"
        show-icon
        class="mb-3"
        :message="authStore.readOnly ? '此测评任务还在编辑中，只读成员可查看已生成的提问词。' : '此测评任务还在编辑中。你可以继续编辑提问词,或直接开始测效果(系统将按下方提问词逐个询问各 AI 平台)。'"
      />
      <a-space v-if="authStore.canManage" class="mb-3">
        <a-button @click="goEditQuestions">
          <template #icon><EditOutlined /></template>
          继续编辑提问词
        </a-button>
        <a-button
          type="primary"
          :loading="starting"
          :disabled="questions.length === 0"
          @click="onStartTask"
        >
          <template #icon><PlayCircleOutlined /></template>
          开始测效果
        </a-button>
      </a-space>
      <a-table
        v-if="questions.length"
        :columns="pendingQuestionCols"
        :data-source="questions"
        :pagination="false"
        size="small"
        row-key="id"
      >
        <template #bodyCell="{ column, index, record }">
          <template v-if="column.key === 'idx'">{{ index + 1 }}</template>
          <template v-else-if="column.key === 'dimension'">
            <a-tag :bordered="false">{{ record.dimension || '—' }}</a-tag>
          </template>
          <template v-else-if="column.key === 'question'">{{ record.question }}</template>
          <template v-else-if="column.key === 'intent'">
            <span class="hint">{{ record.intent || '—' }}</span>
          </template>
        </template>
      </a-table>
      <a-empty v-else description="尚未生成提问词,点'继续编辑提问词'补充后即可开始" />
    </SectionCard>

    <!-- 已取消 -->
    <a-alert
      v-if="task && task.status === 'cancelled'"
      type="warning"
      :message="task.error || '任务已取消'"
      show-icon
      class="mt-3"
    />

    <!-- 报告:.geo-report 承载"编辑部/咨询研报"设计系统(暖纸面+海军蓝+鎏金+衬线),与导出 PDF 统一。 -->
    <div v-if="task && task.status === 'done' && report" class="geo-report mt-3">
      <!-- 研报刊头:按租户归属(代理/平台)带 logo + 品牌名 + 鎏金小眉 + 双分隔线 -->
      <ReportBrandHeader :meta="reportMetaText" />
      <a-row :gutter="[16, 16]" class="mt-3 g-stagger-in equal-rows">
        <a-col :xs="24" :md="8">
          <div class="score-hero card-equal" :class="`score-hero--${scoreGrade(report.overall_score).key}`">
            <div class="score-hero__head">
              <div class="score-hero__label">{{ isBranded ? '口碑综合评分' : '综合可见度评分' }}</div>
              <div class="score-hero__grade">{{ scoreGrade(report.overall_score).label }}</div>
            </div>

            <!-- SVG 半圆环:viewBox 220x140,起点 -180°,数据弧长按 score/100。
                 入场动画:stroke-dashoffset 从 283(完全藏) → 目标值,有"扫描就位"的智能感 -->
            <div class="score-hero__visual">
              <svg viewBox="0 0 220 140" class="score-arc">
                <!-- 底色弧 -->
                <path
                  d="M 20 120 A 90 90 0 0 1 200 120"
                  fill="none"
                  stroke="var(--g-border-light)"
                  stroke-width="10"
                  stroke-linecap="round"
                />
                <!-- 数据弧:stroke-dasharray 固定 283,stroke-dashoffset 控制可见长度 -->
                <path
                  class="score-arc__data"
                  d="M 20 120 A 90 90 0 0 1 200 120"
                  fill="none"
                  :stroke="scoreGrade(report.overall_score).stroke"
                  stroke-width="10"
                  stroke-linecap="round"
                  stroke-dasharray="283 283"
                  :stroke-dashoffset="arcDashOffset"
                />
                <!-- 端点装饰:小白圆指示当前进度位置 — 智能感细节 -->
                <circle
                  v-if="report.overall_score > 0"
                  class="score-arc__cap"
                  :cx="arcCapX"
                  :cy="arcCapY"
                  r="4"
                  fill="#fff"
                  :stroke="scoreGrade(report.overall_score).stroke"
                  stroke-width="2"
                />
              </svg>
              <div class="score-hero__num-wrap">
                <span class="score-hero__num tabular-nums">{{ animatedScore }}</span>
                <span class="score-hero__total">/ 100</span>
              </div>
            </div>

            <div class="score-hero__caption">{{ scoreCaption }}</div>
            <!-- 评分透明:可见度是综合分的硬上限,质量系数在上限内调节(可见度 0 ⇒ 0 分)。让客户看懂分数怎么来。 -->
            <div
              v-if="scoreBreakdown && !isBranded && (scoreBreakdown.total_queries || 0) > 0"
              class="score-hero__chips"
            >
              <span class="score-chip" title="可见度命中率 = 提及本品牌的答复 ÷ 有效答复;它是综合分的上限">
                可见度<b class="tabular-nums">{{ Math.round((scoreBreakdown.visibility || 0) * 100) }}%</b>
              </span>
              <span class="score-chip" title="本品牌出现时的位置 / 情感质量系数,只在可见度上限内调节分数">
                质量系数<b class="tabular-nums">{{ (scoreBreakdown.quality_multiplier || 0).toFixed(2) }}</b>
              </span>
              <span
                v-if="scoreBreakdown.sufficient === false"
                class="score-chip score-chip--warn"
                title="有效答复样本偏少,该评分置信度较低"
              >样本偏少</span>
            </div>
          </div>
        </a-col>
        <a-col :xs="24" :md="16">
          <SectionCard title="维度评分(雷达)" subtitle="数值越靠外越好" class="card-equal">
            <!-- || []:老报告/分析无结果时 dimensions 可能为 null,RadarChart 直接读 .length 会崩整页,
                 与下方 competitors/suggestions 的 || [] 守卫保持一致 -->
            <RadarChart :data="report.dimensions || []" />
          </SectionCard>
        </a-col>
      </a-row>

      <a-row :gutter="[16, 16]" class="mt-3 g-stagger-in equal-rows">
        <!-- 可见度卡仅可见度测评展示:口碑测评里提问都带品牌名,曝光率恒 ~100% 无意义,故隐藏。 -->
        <a-col v-if="!isBranded" :xs="24" :md="12">
          <SectionCard title="大模型可见度" subtitle="本品牌在各 AI 平台被提到的占比" class="card-equal">
            <VisibilityBar :data="report.brand_visibility?.visibility || []" />
          </SectionCard>
        </a-col>
        <a-col :xs="24" :md="isBranded ? 24 : 12">
          <SectionCard :title="isBranded ? '品牌口碑情感' : '品牌情感分布'" subtitle="正面 / 中性 / 负面 占比" class="card-equal">
            <SentimentPie :data="report.brand_visibility?.brand_sentiment || report.sentiment" />
          </SectionCard>
        </a-col>
      </a-row>

      <SectionCard :title="isBranded ? '各平台口碑分布' : '各平台决策旅程'" subtitle="评估期 / 质疑期 / 决策期 的品牌曝光" class="mt-3">
        <StageStacked :data="report.brand_visibility?.stage_per_platform || []" />
      </SectionCard>

      <a-row v-if="hasRankOrRec" :gutter="[16, 16]" class="mt-3 g-stagger-in equal-rows">
        <a-col v-if="(rankDist?.mentioned ?? 0) > 0" :xs="24" :md="12">
          <SectionCard title="竞争名次分布" subtitle="本品牌在多品牌答复里的排名" class="card-equal">
            <RankBars :data="rankDist" />
          </SectionCard>
        </a-col>
        <a-col v-if="(recDist?.total ?? 0) > 0" :xs="24" :md="12">
          <SectionCard title="推荐强度分布" subtitle="AI 对本品牌的推荐力度" class="card-equal">
            <RecommendBar :data="recDist" />
          </SectionCard>
        </a-col>
      </a-row>

      <a-row v-if="hasCiteOrAttr" :gutter="[16, 16]" class="mt-3 g-stagger-in equal-rows">
        <a-col v-if="citationSources.length > 0" :xs="24" :md="12">
          <SectionCard title="信源溯源" subtitle="AI 答复引用的来源 Top10" class="card-equal">
            <CitationBars :data="citationSources" />
          </SectionCard>
        </a-col>
        <a-col v-if="brandAttributes.length > 0" :xs="24" :md="12">
          <SectionCard title="品牌属性词" subtitle="AI 如何描述本品牌" class="card-equal">
            <AttributeCloud :data="brandAttributes" />
          </SectionCard>
        </a-col>
      </a-row>

      <!-- 信源洞察:真实联网搜索链接按域名聚合(回答「AI 从哪儿取材、我该去哪发」)。
           citation_intel 任务级聚合,仅当本任务抓到真实信源时后端才下发 → 无则整卡隐藏。 -->
      <SectionCard
        v-if="citationIntel && citationIntel.domains.length"
        title="信源洞察"
        subtitle="AI 联网搜索引用了哪些站点 · 指引内容投放方向"
        class="mt-3"
      >
        <CitationIntelPanel :intel="citationIntel" />
      </SectionCard>

      <SectionCard title="竞品格局" subtitle="按提及次数排序" class="mt-3">
        <CompetitorList :data="report.competitors || []" />
      </SectionCard>

      <SectionCard title="改进建议" subtitle="按优先级排序" class="mt-3">
        <SuggestionList :data="report.suggestions || []" />
      </SectionCard>

      <SectionCard title="GEO 价值与前景" subtitle="完整分析报告" class="mt-3">
        <div class="md-report" v-html="renderedSummary" />
      </SectionCard>
    </div>

    <!-- 已完成查询的回答与证据 -->
    <SectionCard v-if="task && queries.length > 0" title="询问记录与结果" :subtitle="`${queries.length} 条`" class="mt-3" flush>
      <a-collapse v-model:active-key="openQueryKeys" :bordered="false" @change="onQueryPanelChange">
        <a-collapse-panel v-for="q in queries" :key="String(q.id)">
          <template #header>
            <div class="query-head">
              <PlatformChip :code="q.platform_code" />
              <span v-if="authStore.user?.role === 'org_admin'" class="query-account" :title="`登录标识：${q.account_login_name || '未记录'}`">
                {{ q.account_source === 'platform' ? '平台账号' : q.account_source === 'enterprise' ? '企业账号' : '历史账号' }}
                <template v-if="q.account_reference_id"> #{{ q.account_reference_id }}</template>：{{ q.account_name || '—' }}
                · 登录标识：{{ q.account_login_name || '未记录' }}
                 <template v-if="q.retry_count">· 已换号 {{ q.retry_count }} 次</template>
              </span>
              <span class="query-question">{{ questionOf(q.question_id) }}</span>
              <span class="query-meta">
                <!-- insight 已加载且有效时,把品牌情感/推荐力度/完整性等关键信号塞到 head,
                     用户不展开就能扫一眼看到核心结论 -->
                <template v-if="insightsByQuery[q.id] && !insightsByQuery[q.id]?.error">
                  <a-tag v-if="insightsByQuery[q.id]?.brand_mentioned"
                    :color="sentimentMeta[insightsByQuery[q.id]?.brand_sentiment || 'neutral']?.color">
                    {{ sentimentMeta[insightsByQuery[q.id]?.brand_sentiment || 'neutral']?.label }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]?.competitors_mentioned?.length"
                    color="purple">
                    竞品 {{ insightsByQuery[q.id]?.competitors_mentioned?.length }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]?.answer_completeness === 'off_topic'" color="red">
                    答非所问
                  </a-tag>
                </template>
                <a-tag v-else-if="q.mentioned_brand" color="green">提到品牌</a-tag>
                <a-tag v-if="q.captcha_passed_count > 0" color="cyan">
                  出现人机验证，已通过
                </a-tag>
                <a-tag :color="queryStatusColor(q.status)">{{ queryStatusLabel(q.status) }}</a-tag>
                <a-tag v-if="q.status === 'pending' && q.wait_reason" color="orange">{{ queryWaitLabel(q) }}</a-tag>
                <span v-if="q.status !== 'pending'" class="text-gray-400">{{ queryElapsedSeconds(q) }}s</span>
              </span>
            </div>
          </template>
          <div class="query-body">
            <a-alert
              v-if="q.status === 'pending' && q.wait_reason"
              type="info"
              show-icon
              :message="queryWaitLabel(q)"
              :description="queryWaitDescription(q)"
              class="mb-3"
            />
            <a-alert
              v-if="q.status === 'skipped'"
              type="warning"
              show-icon
              message="未测 / 暂无可用账号"
              description="该平台在任务执行时没有可用的托管账号，因此本条未执行；这不属于执行失败，也不影响其他平台的结果。"
              class="query-skipped"
            />
            <!-- 优先使用执行器诊断归类登录错误；旧记录只显示待确认提示。 -->
            <div v-if="q.status === 'failed' && q.error" class="query-error">
              <a-alert
                :type="failureKind(q).level"
                :message="failureKind(q).title"
                show-icon
              >
                <template #description>
                  <div>{{ visibleFailureHint(q) }}</div>
                  <div v-if="q.failure_stage || q.failure_reason" class="muted">诊断：{{ queryFailureDiagnostic(q) }}</div>
                  <!-- 引导结果不展示原始错误，避免暴露内部轮次、提示词或执行细节。 -->
                  <div v-if="q.result_mode !== 'guided_snapshot' && !q.failure_reason?.startsWith('captcha_')" class="muted query-error-raw">原始错误:{{ q.error }}</div>
                  <div v-if="failureKind(q).rescannable" class="mt-2">
                    <a-button type="primary" size="small" @click="onRescanFromQuery(q)">
                      重新登录 {{ platformLabel(q.platform_code) }}
                    </a-button>
                  </div>
                  <!-- 引导结果即使异常返回 debug_bundle_available 也禁止下载,避免泄露两轮过程。 -->
                  <div
                    v-if="authStore.canManage && q.result_mode !== 'guided_snapshot' && q.debug_bundle_available"
                    class="mt-2"
                  >
                    <a-button
                      size="small"
                      :loading="debugDownloading === q.id"
                      @click="onDownloadDebug(q)"
                    >
                      下载调试包
                    </a-button>
                  </div>
                </template>
              </a-alert>
            </div>
            <div v-if="q.status !== 'skipped' && !isGuidedSnapshotResult(q.result_mode)" class="query-text">
              <h4>AI 答复</h4>
              <pre class="answer">{{ q.response_text || '(无答复)' }}</pre>
            </div>
            <!-- 引导结果只允许查看系统快照。即使异常数据同时带有 share_url / screenshot_path,
                 也必须命中这一支且永不回退,避免暴露第一轮或引导过程。 -->
            <div v-if="q.status !== 'skipped' && isGuidedSnapshotResult(q.result_mode)" class="query-share guided-snapshot-entry">
              <h4>查询结果</h4>
              <a-button
                type="primary"
                size="small"
                :disabled="!q.result_snapshot_id"
                @click="openGuidedSnapshot(q.result_snapshot_id)"
              >
                {{ q.result_snapshot_id ? '查询截图' : '查询结果暂不可用' }}
              </a-button>
            </div>
            <!-- 自然结果维持原证据 UI:优先平台分享链接,老数据无 share_url 时回退截图。 -->
            <div v-else-if="q.status !== 'skipped' && visibleMetricShareURL(q.result_mode, q.share_url)" class="query-share">
              <h4>AI 对话分享链接</h4>
              <div class="share-actions">
                <a-button type="primary" size="small" @click="openShareModal(visibleMetricShareURL(q.result_mode, q.share_url))">
                  在弹窗内查看对话
                </a-button>
                <a-button size="small" @click="copyShareLink(visibleMetricShareURL(q.result_mode, q.share_url))">复制链接</a-button>
                <a :href="visibleMetricShareURL(q.result_mode, q.share_url)" target="_blank" rel="noopener noreferrer" class="share-open-new">
                  新标签打开
                </a>
              </div>
              <a :href="visibleMetricShareURL(q.result_mode, q.share_url)" target="_blank" rel="noopener noreferrer" class="share-url-text">
                {{ visibleMetricShareURL(q.result_mode, q.share_url) }}
              </a>
            </div>
            <div v-else-if="q.status !== 'skipped' && visibleMetricScreenshotPath(q.result_mode, q.screenshot_path)" class="query-shot">
              <h4>AI 页面截图</h4>
              <!-- a-image 自带遮罩 + 放大/缩小/旋转工具栏,
                   原先 <img> 不可点击放大,长截图被强压成缩略图细节看不清。 -->
              <a-image
                :src="resolveShotURL(visibleMetricScreenshotPath(q.result_mode, q.screenshot_path))"
                :alt="`AI 页面截图 #${q.id}`"
                :preview="{ src: resolveShotURL(visibleMetricScreenshotPath(q.result_mode, q.screenshot_path)) }"
              />
            </div>

            <!-- 参考来源:本条询问联网搜索引用的真实链接(q.citations,引擎从搜索结果卡片抓取)。
                 与下方 insight 的「AI 引用源」裸来源名互补——这里是可点的真实文章链接。空则不渲染。 -->
            <div v-if="q.status !== 'skipped' && visibleMetricCitations(q.result_mode, q.citations).length" class="query-citations">
              <h4>参考来源 · {{ visibleMetricCitations(q.result_mode, q.citations).length }} 条</h4>
              <ul class="cite-link-list">
                <li v-for="(c, ci) in visibleMetricCitations(q.result_mode, q.citations)" :key="ci" class="cite-link-item">
                  <LinkOutlined class="cite-link-icon" />
                  <a :href="c.link" target="_blank" rel="noopener noreferrer" class="cite-link-a">
                    {{ c.title || c.link }}
                  </a>
                  <span class="cite-link-host">{{ citeHost(c.link) }}</span>
                </li>
              </ul>
            </div>

            <!-- per-query AI 分析:展开 panel 时懒加载;404 显示占位,
                 已加载显示维度命中/品牌情感/竞品/内容缺口等,并提供重跑按钮 -->
            <div v-if="q.status === 'done'" class="query-insight">
              <div class="insight-head">
                <h4>本次询问的分析</h4>
                <a-button
                  v-if="authStore.canManage"
                  size="small"
                  :loading="rebuildingInsight[q.id]"
                  @click="onRebuildInsight(q.id)"
                >
                  重新分析
                </a-button>
              </div>

              <!-- 加载中 -->
              <div v-if="loadingInsight[q.id]" class="insight-loading">
                <a-spin /> <span class="muted">分析加载中…</span>
              </div>

              <!-- 未加载到(404 / 后端关闭 / LLM 失败) -->
              <a-empty
                v-else-if="insightsByQuery[q.id] === null"
                :image="undefined"
                description="此询问尚未生成分析,可点击右上角'重新分析'触发"
              />

              <!-- 后端落了带 error 的占位行 -->
              <a-alert
                v-else-if="insightsByQuery[q.id]?.error"
                type="warning"
                show-icon
                :message="`分析失败:${insightsByQuery[q.id]?.error}`"
                class="mt-2"
              />

              <!-- 正常 insight 展示 -->
              <div v-else-if="insightsByQuery[q.id]" class="insight-body">
                <!-- 横排关键指标 -->
                <div class="insight-tags">
                  <a-tag :color="completenessMeta[insightsByQuery[q.id]!.answer_completeness]?.color">
                    {{ completenessMeta[insightsByQuery[q.id]!.answer_completeness]?.label }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]!.answer_stage"
                    color="cyan">
                    {{ stageMetaCN[insightsByQuery[q.id]!.answer_stage] }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]!.brand_mentioned"
                    :color="sentimentMeta[insightsByQuery[q.id]!.brand_sentiment || 'neutral']?.color">
                    品牌情感:{{ sentimentMeta[insightsByQuery[q.id]!.brand_sentiment || 'neutral']?.label }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]!.brand_mentioned"
                    :color="strengthMeta[insightsByQuery[q.id]!.recommendation_strength]?.color">
                    推荐力度:{{ strengthMeta[insightsByQuery[q.id]!.recommendation_strength]?.label }}
                  </a-tag>
                  <a-tag v-if="insightsByQuery[q.id]!.brand_mentioned && insightsByQuery[q.id]!.brand_position_rank > 0">
                    品牌排名:第 {{ insightsByQuery[q.id]!.brand_position_rank }} 位
                  </a-tag>
                </div>

                <!-- 维度命中 -->
                <div v-if="insightsByQuery[q.id]!.dimension_hits?.length" class="insight-block">
                  <div class="insight-block-title">维度命中</div>
                  <ul class="insight-dim-list">
                    <li v-for="d in insightsByQuery[q.id]!.dimension_hits" :key="d.dimension">
                      <span class="insight-dim-name">{{ d.dimension }}</span>
                      <a-progress
                        :percent="d.score"
                        size="small"
                        :stroke-color="d.score >= 75 ? '#52c41a' : d.score >= 50 ? '#faad14' : '#ff4d4f'"
                      />
                      <div v-if="d.evidence" class="insight-dim-evidence">{{ d.evidence }}</div>
                    </li>
                  </ul>
                </div>

                <!-- 品牌画像 -->
                <div v-if="insightsByQuery[q.id]!.brand_attributes?.length" class="insight-block">
                  <div class="insight-block-title">品牌画像</div>
                  <a-tag v-for="a in insightsByQuery[q.id]!.brand_attributes" :key="a" color="blue">{{ a }}</a-tag>
                </div>

                <!-- 竞品提及 -->
                <div v-if="insightsByQuery[q.id]!.competitors_mentioned?.length" class="insight-block">
                  <div class="insight-block-title">提及竞品</div>
                  <ul class="insight-comp-list">
                    <li v-for="c in insightsByQuery[q.id]!.competitors_mentioned" :key="c.name">
                      <span class="insight-comp-name">{{ c.name }}</span>
                      <a-tag :color="sentimentMeta[c.sentiment]?.color">
                        {{ sentimentMeta[c.sentiment]?.label }}
                      </a-tag>
                      <span v-if="c.position_rank > 0" class="muted"> 排名第 {{ c.position_rank }} 位</span>
                      <span v-if="c.advantages?.length" class="insight-comp-adv">
                        优势:{{ c.advantages.join('、') }}
                      </span>
                    </li>
                  </ul>
                </div>

                <!-- 引用源 -->
                <div v-if="insightsByQuery[q.id]!.citation_sources?.length" class="insight-block">
                  <div class="insight-block-title">AI 引用源</div>
                  <a-tag v-for="s in insightsByQuery[q.id]!.citation_sources" :key="s">{{ s }}</a-tag>
                </div>

                <!-- 内容缺口 -->
                <div v-if="insightsByQuery[q.id]!.content_gaps?.length" class="insight-block">
                  <div class="insight-block-title">信息缺口(GEO 优化方向)</div>
                  <ul class="insight-gap-list">
                    <li v-for="g in insightsByQuery[q.id]!.content_gaps" :key="g">{{ g }}</li>
                  </ul>
                </div>

                <!-- 原文证据 -->
                <div v-if="insightsByQuery[q.id]!.evidence_quotes?.length" class="insight-block">
                  <div class="insight-block-title">关键原文片段</div>
                  <blockquote
                    v-for="(quote, idx) in insightsByQuery[q.id]!.evidence_quotes"
                    :key="idx"
                    class="insight-quote"
                  >
                    {{ quote }}
                  </blockquote>
                </div>
              </div>
            </div>
          </div>
          <!-- Debug 时间线:仅 task.debug_enabled=1 时展示,展开时懒加载 -->
          <div v-if="task?.debug_enabled === 1 && q.result_mode !== 'guided_snapshot'" class="debug-timeline-wrap">
            <a-collapse v-model:active-key="openSnapKeys[q.id]" ghost @change="onSnapPanelChange(q.id, $event)">
              <a-collapse-panel :key="`snap-${q.id}`" header="调试时间线(Ask 流程中间快照)">
                <a-spin v-if="loadingSnap[q.id]" />
                <ul v-else-if="snapshotsByQuery[q.id]?.length" class="debug-timeline">
                  <li v-for="s in snapshotsByQuery[q.id]" :key="s.id" class="snap-row" :class="`snap-${s.stage}`">
                    <div class="snap-head">
                      <a-tag :color="stageColor(s.stage)">{{ stageLabel(s.stage) }}</a-tag>
                      <span class="snap-time">{{ fmtTime(s.created_at) }}</span>
                      <span v-if="s.note" class="snap-note">{{ s.note }}</span>
                    </div>
                    <div v-if="s.url" class="snap-url">{{ s.url }}</div>
                    <!-- 调试快照:用 a-image 实现 lightbox 预览,
                         原先 <a target="_blank"> 仅能跳页打开图片,缩放/旋转/对比都没有。 -->
                    <a-image
                      v-if="s.screenshot_path"
                      :src="resolveShotURL(s.screenshot_path)"
                      :alt="`${s.stage} 截图`"
                      :preview="{ src: resolveShotURL(s.screenshot_path) }"
                      class="snap-thumb"
                    />
                    <span v-else class="muted snap-no-shot">(此节点未保存截图)</span>
                  </li>
                </ul>
                <div v-else class="muted">尚无中间快照(可能任务还没跑到该 query,或该 query 被跳过)</div>
              </a-collapse-panel>
            </a-collapse>
          </div>
        </a-collapse-panel>
      </a-collapse>
    </SectionCard>

    <!-- 重新扫码登录 modal(失败 query 点"重新扫码登录XX"按钮触发,
         打开时按 platformCode 预选对应平台) -->
    <MetricLoginScanModal
      v-model:open="rescanModalOpen"
      :platforms="platforms"
      :initial-platform="rescanPlatform"
    />

    <!-- AI 对话分享链接弹窗:iframe 内嵌打开分享链接内容。
         部分平台分享页设了 X-Frame-Options/CSP 禁止内嵌,此时 iframe 可能空白,
         顶部工具条始终提供「复制链接 / 新标签打开」作为可靠兜底。 -->
    <a-modal
      v-model:open="shareModalOpen"
      title="AI 对话分享内容"
      :footer="null"
      width="82vw"
      :body-style="{ padding: 0, height: '78vh', display: 'flex', flexDirection: 'column' }"
      destroy-on-close
    >
      <div class="share-modal-toolbar">
        <a :href="shareModalUrl" target="_blank" rel="noopener noreferrer" class="share-modal-link">
          {{ shareModalUrl }}
        </a>
        <a-space>
          <a-button size="small" @click="copyShareLink(shareModalUrl)">复制链接</a-button>
          <a-button size="small" type="primary" @click="openInNewTab(shareModalUrl)">新标签打开</a-button>
        </a-space>
      </div>
      <iframe
        v-if="shareModalEmbeddable"
        :src="shareModalUrl"
        class="share-iframe"
        referrerpolicy="no-referrer"
        sandbox="allow-scripts allow-same-origin allow-popups allow-forms"
      ></iframe>
      <!-- 已知禁止内嵌的平台(通义千问等):不渲染 iframe,直接给干净的「新标签打开」面板,避免露出错误页 -->
      <div v-else class="share-noembed">
        <div class="share-noembed-icon">🔗</div>
        <p class="share-noembed-title">该平台分享页不支持在弹窗内嵌预览</p>
        <p class="share-noembed-desc">通义千问等平台出于安全策略禁止被跨站内嵌,请在新标签打开查看完整对话(内容完全一致)。</p>
        <a-button type="primary" @click="openInNewTab(shareModalUrl)">在新标签打开对话 →</a-button>
      </div>
      <div v-if="shareModalEmbeddable" class="share-modal-hint">
        若内嵌内容空白或报错,多为该平台分享页禁止内嵌,请点上方「新标签打开」查看。
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { isInsufficientCreditsError } from '@/api/client'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { LeftOutlined, DownloadOutlined, EditOutlined, PlayCircleOutlined, LinkOutlined } from '@ant-design/icons-vue'
import { marked } from 'marked'
import { sanitizeHtml } from '@/utils/sanitizeHtml'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import StatCard from '@/components/StatCard.vue'
import ReportBrandHeader from '@/components/ReportBrandHeader.vue'
import { useCountUp } from '@/composables/useCountUp'
import { useAuthStore } from '@/stores/auth'
import MetricLoginScanModal from './MetricLoginScanModal.vue'
import RadarChart from './charts/RadarChart.vue'
import VisibilityBar from './charts/VisibilityBar.vue'
import SentimentPie from './charts/SentimentPie.vue'
import StageStacked from './charts/StageStacked.vue'
import CompetitorList from './charts/CompetitorList.vue'
import SuggestionList from './charts/SuggestionList.vue'
import RankBars from './charts/RankBars.vue'
import RecommendBar from './charts/RecommendBar.vue'
import CitationBars from './charts/CitationBars.vue'
import CitationIntelPanel from './charts/CitationIntelPanel.vue'
import AttributeCloud from './charts/AttributeCloud.vue'
import PlatformChip from '@/components/PlatformChip.vue'
import { platformName } from '@/utils/aiPlatform'
import { formatClockTime, formatDate } from '@/utils/dateTime'
import { safeHttpHref } from '@/utils/safeHttpHref'
import { metricFailureKind } from '@/utils/metricFailure'
import {
  isGuidedSnapshotResult,
  visibleMetricCitations,
  visibleMetricScreenshotPath,
  visibleMetricShareURL,
} from '@/utils/metricEvidence'
import {
  metricApi,
  splitPlatforms,
  taskStatusColor,
  taskStatusLabel,
  type MetricQuery,
  type MetricQuestion,
  type MetricReport,
  type MetricTask,
  type PlatformInfo,
  type QueryInsight,
  type QueryStatus,
  type QuerySnapshot,
  type AICitationIntel,
} from '@/api/metric'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const taskId = computed(() => Number(route.params.id) || 0)

const task = ref<MetricTask | null>(null)
const questions = ref<MetricQuestion[]>([])
const queries = ref<MetricQuery[]>([])
const report = ref<MetricReport | null>(null)
// 任务级真实信源洞察(后端 TaskDetail.citation_intel);无真实信源时为 null → 面板隐藏。
const citationIntel = ref<AICitationIntel | null>(null)
const loading = ref(false)
const openQueryKeys = ref<string[]>([])

// 重扫救援:平台列表 + modal 开关 + 预选 platformCode。
// 失败 query 点"重新扫码登录XX"按钮 → 设 rescanPlatform 后弹 modal,
// LoginScanModal 内 watch open 触发时自动 selectedPlatform = initialPlatform。
const platforms = ref<PlatformInfo[]>([])
const rescanModalOpen = ref(false)
const rescanPlatform = ref<string>('')

// AI 对话分享链接弹窗:iframe 内嵌打开分享链接内容。
const shareModalOpen = ref(false)
const shareModalUrl = ref<string>('')
// 部分平台分享页强制 X-Frame-Options / CSP frame-ancestors 禁止跨站内嵌(确认:通义千问 qianwen.com),
// iframe 会直接报错而非空白。跨站 iframe 的加载失败 JS 无法可靠探测,故用 host 名单:命中的不渲染 iframe、
// 改给「新标签打开」面板,避免弹窗里露出平台的错误页。后续确认更多平台拦截再往这里加 host 即可。
const FRAME_BLOCKED_HOSTS = ['qianwen.com', 'tongyi.com', 'tongyi.aliyun.com']
const shareModalEmbeddable = computed(() => {
  const u = shareModalUrl.value
  if (!u) return false
  try {
    const host = new URL(u).hostname.toLowerCase()
    return !FRAME_BLOCKED_HOSTS.some((h) => host === h || host.endsWith('.' + h))
  } catch {
    return false
  }
})
function openShareModal(url: string) {
  const safeURL = safeHttpHref(url)
  if (!safeURL) return
  shareModalUrl.value = safeURL
  shareModalOpen.value = true
}
function openGuidedSnapshot(snapshotId?: number) {
  if (!snapshotId) return
  router.push(`/metric/snapshots/${snapshotId}`)
}
function openInNewTab(url: string) {
  const safeURL = safeHttpHref(url)
  if (!safeURL) return
  window.open(safeURL, '_blank', 'noopener,noreferrer')
}
async function copyShareLink(url: string) {
  const safeURL = safeHttpHref(url)
  if (!safeURL) return
  try {
    await navigator.clipboard.writeText(safeURL)
    message.success('已复制分享链接')
  } catch {
    message.warning('复制失败,请手动选择链接复制')
  }
}

// 执行器结构化诊断优先；托管账号的登录错误交由平台管理员处理。
function failureKind(q: MetricQuery): {
  level: 'warning' | 'error' | 'info'
  title: string
  hint: string
  rescannable: boolean
} {
  return metricFailureKind(q.error, q.failure_reason, q.account_source)
}

function visibleFailureHint(q: MetricQuery): string {
  const kind = failureKind(q)
  if (q.result_mode === 'guided_snapshot' && kind.title === '执行失败') {
    return '本次查询结果未能完成。如反复出现，请联系客服。'
  }
  return kind.hint
}

function onRescanFromQuery(q: MetricQuery) {
  rescanPlatform.value = q.platform_code
  rescanModalOpen.value = true
}

// 下载失败现场调试包(仅超管代入时按钮才显示 + 后端二次鉴权)。arraybuffer → Blob → <a download>。
const debugDownloading = ref<number>(0)
async function onDownloadDebug(q: MetricQuery) {
  if (debugDownloading.value) return
  debugDownloading.value = q.id
  try {
    const resp = await metricApi.downloadDebugBundle(taskId.value, q.id)
    const blob = new Blob([resp.data as unknown as ArrayBuffer], { type: 'application/zip' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `metric-debug-${q.id}.zip`
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(url)
    message.success('调试包已开始下载')
  } catch (e) {
    message.error('下载调试包失败(包可能已被清理或无权限)')
    console.error('[metric] download debug bundle failed', e)
  } finally {
    debugDownloading.value = 0
  }
}

// Debug 时间线状态:每个 query 一份快照数组,展开 panel 时懒加载。
// 用对象 key=queryID 而不是 Map,Vue 3 reactive 对原生 Map 不友好。
const snapshotsByQuery = ref<Record<number, QuerySnapshot[]>>({})
const loadingSnap = ref<Record<number, boolean>>({})
const openSnapKeys = ref<Record<number, string[]>>({})

// per-query insight 状态:展开 query panel 时懒加载,key=queryID。
// 三态:undefined=未加载;null=已加载但 404 / 失败(显示占位);QueryInsight=成功。
const insightsByQuery = ref<Record<number, QueryInsight | null>>({})
const loadingInsight = ref<Record<number, boolean>>({})
const rebuildingInsight = ref<Record<number, boolean>>({})

let pollTimer: ReturnType<typeof setInterval> | null = null

// Debug 时间线辅助函数 — stage 中文标签和色彩。
// 颜色规则:中间节点蓝/紫,done 绿,error 红,失败/异常都更醒目。
const stageMeta: Record<string, { label: string; color: string }> = {
  navigated: { label: '导航完成', color: 'blue' },
  input_ready: { label: '输入框就绪', color: 'cyan' },
  sent: { label: '已发送', color: 'purple' },
  streaming: { label: '等待完成', color: 'gold' },
  share: { label: '抓取分享链接', color: 'geekblue' },
  done: { label: '正常完成', color: 'green' },
  error: { label: '失败', color: 'red' },
}
function stageLabel(s: string) {
  return stageMeta[s]?.label ?? s
}
function stageColor(s: string) {
  return stageMeta[s]?.color ?? 'default'
}
const fmtTime = (value: string) => formatClockTime(value, '')

// 用户展开"调试时间线"折叠时调:懒加载该 query 的快照列表。
// 只在第一次展开时拉,后续展开/关闭走缓存。
async function onSnapPanelChange(queryId: number, _key: string | string[]) {
  if (snapshotsByQuery.value[queryId] !== undefined) return
  if (loadingSnap.value[queryId]) return
  loadingSnap.value[queryId] = true
  try {
    const { data } = await metricApi.listQuerySnapshots(taskId.value, queryId)
    snapshotsByQuery.value[queryId] = data.items || []
  } catch (e) {
    console.error('[metric] load query snapshots failed', e)
    snapshotsByQuery.value[queryId] = []
  } finally {
    loadingSnap.value[queryId] = false
  }
}

// 用户展开主 query panel 时调:懒加载该 query 的 insight。
// 404 (insight 还没跑完 / 后端未启用) 落 null,前端按"分析中"占位渲染。
async function loadInsight(queryId: number) {
  if (insightsByQuery.value[queryId] !== undefined) return
  if (loadingInsight.value[queryId]) return
  loadingInsight.value[queryId] = true
  try {
    const { data } = await metricApi.getQueryInsight(taskId.value, queryId)
    insightsByQuery.value[queryId] = data
  } catch (e: any) {
    if (e?.response?.status !== 404) {
      console.error('[metric] load query insight failed', e)
    }
    insightsByQuery.value[queryId] = null
  } finally {
    loadingInsight.value[queryId] = false
  }
}

// 主 collapse 展开/收起 query panel 时触发(active-key change),
// 对每个当前展开的 query 都尝试加载 insight(已缓存的会跳过)。
function onQueryPanelChange(keys: string | string[]) {
  const list = Array.isArray(keys) ? keys : [keys]
  for (const k of list) {
    const id = Number(k)
    if (id > 0) loadInsight(id)
  }
}

// 手动重跑 insight:重置缓存 → 调 rebuild API → 刷新视图。
async function onRebuildInsight(queryId: number) {
  if (rebuildingInsight.value[queryId]) return
  rebuildingInsight.value[queryId] = true
  try {
    const { data } = await metricApi.rebuildQueryInsight(taskId.value, queryId)
    insightsByQuery.value[queryId] = data
    message.success('已重新生成分析')
  } catch (e) {
    console.error('[metric] rebuild insight failed', e)
    message.error('重新生成失败,请稍后再试')
  } finally {
    rebuildingInsight.value[queryId] = false
  }
}

// insight UI 辅助:把 sentiment / strength / completeness / stage 翻译成中文 + 配色。
const sentimentMeta: Record<string, { label: string; color: string }> = {
  positive: { label: '正面', color: 'green' },
  neutral: { label: '中性', color: 'default' },
  negative: { label: '负面', color: 'red' },
}
const strengthMeta: Record<string, { label: string; color: string }> = {
  strong: { label: '强推荐', color: 'green' },
  weak: { label: '弱推荐', color: 'gold' },
  none: { label: '未推荐', color: 'default' },
  negative: { label: '反推荐', color: 'red' },
}
const completenessMeta: Record<string, { label: string; color: string }> = {
  full: { label: '完整回答', color: 'green' },
  partial: { label: '部分回答', color: 'gold' },
  off_topic: { label: '答非所问', color: 'red' },
}
const stageMetaCN: Record<string, string> = {
  evaluation: '评估期',
  questioning: '质疑期',
  decision: '决策期',
}

const platformList = computed(() => (task.value ? splitPlatforms(task.value.platforms) : []))

const subtitleText = computed(() => {
  if (!task.value) return ''
  const parts = []
  if (task.value.product_description) parts.push(task.value.product_description)
  if (task.value.region) parts.push(task.value.region)
  if (task.value.brand_name) parts.unshift(task.value.brand_name)
  return parts.join(' · ')
})

const renderedSummary = computed(() => {
  if (!report.value || !report.value.summary_md) return ''
  // 报告摘要是 AI 生成的 markdown,marked 默认透传原始 HTML;v-html 前必须 DOMPurify 消毒,防存储型 XSS。
  return sanitizeHtml(marked.parse(report.value.summary_md) as string)
})

// 研报刊头右上角的"生成于"日期(取任务完成/更新时间,回落创建时间)。
const reportMetaText = computed(() => {
  const t = task.value
  const raw = t?.updated_at || t?.created_at
  if (!raw) return ''
  return `生成于 ${formatDate(raw, '')}`
})

// 口径统一(2026-06-06):四维面板从 brand_visibility 读;老报告无此字段 → 计算属性兜空,
// 模板按"有数据才显示"守卫,避免老报告露空面板。
const rankDist = computed(() => report.value?.brand_visibility?.rank_distribution)
const recDist = computed(() => report.value?.brand_visibility?.recommendation_strength)
const citationSources = computed(() => report.value?.brand_visibility?.citation_sources ?? [])
const brandAttributes = computed(() => report.value?.brand_visibility?.brand_attributes ?? [])
// 综合分明细(可解释性):后端按可见度硬上限模型算出,含人类可读 note + 可见度命中率/质量系数/分档。
// 老报告无此字段 → 兜 null,模板按"有才显示",并回落到客户端 scoreGrade 文案。
const scoreBreakdown = computed(() => report.value?.brand_visibility?.score_breakdown ?? null)
// 综合分说明:优先用后端 note(权威、解释为什么是这个分),无则回落客户端 hint。
const scoreCaption = computed(
  () => scoreBreakdown.value?.note || scoreGrade(report.value?.overall_score ?? 0).hint,
)
// 测评类型(0113 双轨):branded=口碑/品牌词测评。详情页据此切换 KPI 展示:
// 口碑测评里"大模型可见度"恒 ~100% 无意义 → 隐藏该卡、改以情感为主;综合分标签也改"口碑综合评分"。
const isBranded = computed(() => task.value?.eval_kind === 'branded')
const hasRankOrRec = computed(() => (rankDist.value?.mentioned ?? 0) > 0 || (recDist.value?.total ?? 0) > 0)
const hasCiteOrAttr = computed(() => citationSources.value.length > 0 || brandAttributes.value.length > 0)

// 综合分滚动入场:report 加载完成时数字从 0 滚到目标值,有"实时算分"的智能感
// 1100ms 比默认 900 稍慢,让视觉锚点能停留;数字滚动期间 SVG 弧线也在同步扩展
const animatedScore = useCountUp(() => report.value?.overall_score ?? 0, { duration: 1100 })

// 半圆弧动画几何:
//   path "M 20 120 A 90 90 0 0 1 200 120" 是从 -180° 到 0° 的上半圆,长度 ≈ 90 × π ≈ 283
//   dashoffset 从 283(完全藏)平滑过渡到 (283 - score/100 * 283),CSS transition 跑曲线
//   端点圆 cap 跟着移动 — 给"实时定位"的感觉,角度 = -π + score/100 * π
const arcDashOffset = computed(() => {
  const s = report.value?.overall_score
  if (s == null) return 283
  return 283 - (Math.min(100, Math.max(0, s)) / 100) * 283
})
const arcCapX = computed(() => {
  const s = report.value?.overall_score ?? 0
  const angle = -Math.PI + (Math.min(100, Math.max(0, s)) / 100) * Math.PI
  return 110 + 90 * Math.cos(angle)
})
const arcCapY = computed(() => {
  const s = report.value?.overall_score ?? 0
  const angle = -Math.PI + (Math.min(100, Math.max(0, s)) / 100) * Math.PI
  return 120 + 90 * Math.sin(angle)
})

// 评级映射:分数段 → {标签 / 配色 / 一句话定性}。
// 弧线颜色用 token 主色 (primary / success / warning / danger),不再硬编码紫色。
function scoreGrade(s: number) {
  if (s >= 85) {
    return { key: 'excellent', label: '优秀', stroke: 'var(--g-success)', hint: '品牌曝光突出,继续保持当前内容策略' }
  }
  if (s >= 70) {
    return { key: 'good', label: '良好', stroke: 'var(--g-primary)', hint: '整体表现稳定,部分维度仍有提升空间' }
  }
  if (s >= 50) {
    return { key: 'fair', label: '一般', stroke: 'var(--g-warning)', hint: '存在明显短板,建议优先补足低分维度' }
  }
  return { key: 'poor', label: '待改进', stroke: 'var(--g-danger)', hint: '曝光不足,需要系统性 GEO 内容投入' }
}

function stageHint(stage: string) {
  return {
    questions: '生成提问词',
    asking: '询问各 AI 平台',
    analyzing: '生成分析报告',
    done: '已完成',
  }[stage] || stage
}

function questionOf(qid: number) {
  return questions.value.find((q) => q.id === qid)?.question || '(已删除)'
}

function platformLabel(code: string) {
  return platformName(code)
}

function queryWaitLabel(q: MetricQuery) {
  switch (q.wait_reason) {
    case 'account_busy': return '等待账号空闲'
    case 'account_cooldown': return '账号冷却中'
    case 'manual_session': return '账号正在人工操作'
    case 'proxy_cooldown': return '等待网络路线间隔'
    case 'capacity': return '等待执行名额'
    default: return '等待执行'
  }
}

function queryWaitDescription(q: MetricQuery) {
  const position = q.queue_position ? `当前排队第 ${q.queue_position} 位。` : ''
  return `${position}系统会在资源可用时自动继续，无需重新启动任务。`
}

function queryStatusLabel(s: QueryStatus) {
  return {
    pending: '待处理',
    running: '询问中',
    done: '完成',
    failed: '失败',
    skipped: '未测',
  }[s]
}
function queryStatusColor(s: QueryStatus) {
  return { pending: 'default', running: 'processing', done: 'green', failed: 'red', skipped: 'orange' }[s]
}

function queryElapsedSeconds(q: MetricQuery) {
  if (q.duration_ms > 0) return (q.duration_ms / 1000).toFixed(1)
  if (q.started_at && q.completed_at) {
    const elapsed = Date.parse(q.completed_at) - Date.parse(q.started_at)
    if (Number.isFinite(elapsed) && elapsed > 0) return (elapsed / 1000).toFixed(1)
  }
  return '0.0'
}

function queryFailureDiagnostic(q: MetricQuery) {
  const stages: Record<string, string> = {
    browser_start: '浏览器启动',
    input_wait: '等待输入框',
    browser_execution: '浏览器执行',
    captcha_entry: '进入页面时验证',
    captcha_before_send: '发送问题前验证',
    account_selection: '账号选择',
    proxy_check: '代理检查',
    after_send: '发送后处理',
    transport: '执行器通信',
  }
  const reasons: Record<string, string> = {
    input_not_found: '页面输入框不可用',
    proxy_unavailable: '代理故障，未能切换到可用出口',
    proxy_check_unknown: '代理状态暂无法确认，已停止重试',
    pool_unavailable: '浏览器资源不可用',
    python_unavailable: '验证码处理引擎不可用，未发送问题',
    watchdog_timeout: '浏览器执行超时',
    result_unknown: '执行结果不明确',
    executor_http_error: '浏览器执行器返回 HTTP 错误，无法确认问题是否已发送',
    executor_transport_unknown: '浏览器执行器连接中断，无法确认问题是否已发送',
    captcha_unsupported: '验证码类型暂不支持',
    captcha_solver_unavailable: '验证码识别服务不可用',
    captcha_recognition_failed: '验证码图片识别失败',
    captcha_action_failed: '验证码操作失败',
    captcha_not_cleared: '平台未放行验证码',
    unclassified: '执行失败，原因待排查',
    login_required: '平台要求重新登录',
    account_banned: '平台账号受限',
    no_eligible_replacement: '没有可切换的同平台账号',
    replacement_lookup_failed: '暂无法读取同平台账号池',
    account_switch_disabled: '系统设置为不自动换号',
    replacement_limit_reached: '本次已换号一次',
  }
  const state = q.dispatch_state === 'not_started'
    ? '问题尚未发送'
    : q.dispatch_state === 'started' ? '已尝试发送，不会自动重发' : '无法确认是否发送'
  const stage = stages[q.failure_stage || ''] || '阶段待确认'
  return `${stage}：${reasons[q.failure_reason || ''] || '执行失败'}；${state}`
}

function resolveShotURL(path: string) {
  // server 端 query.screenshot_path 存的是相对路径 "<taskID>/<filename>.png"
  // (老数据可能有 "storage/metric-screenshots/" 前缀,做一层兜底兼容)。
  //
  // 截图走鉴权 API:/api/v1/portal/metric/tasks/:id/screenshots/:filename
  // 这条 URL 由 portal Auth 中间件保护,且 service 端做了 tenantID 双重校验,
  // 不会出现"猜 URL 看别家截图"的越权问题。
  if (!path) return ''
  if (path.startsWith('http')) return path
  // 兼容老格式
  const clean = path.replace(/^storage\/metric-screenshots\//, '').replace(/^storage\//, '')
  const [tid, fname] = clean.split(/[\\/]/, 2)
  if (!tid || !fname) return ''
  return `/api/v1/portal/metric/tasks/${tid}/screenshots/${encodeURIComponent(fname)}`
}

// citeHost 从信源链接抽 host(去 www),给「参考来源」列表右侧标注来源域名。
function citeHost(link: string): string {
  if (!link) return ''
  try {
    return new URL(link).hostname.replace(/^www\./, '')
  } catch {
    return ''
  }
}

async function load() {
  if (taskId.value <= 0) {
    message.error('任务 ID 非法')
    router.push('/metric-dashboard')
    return
  }
  loading.value = true
  try {
    const { data } = await metricApi.getTask(taskId.value)
    task.value = data.task
    questions.value = data.questions
    queries.value = data.queries
    report.value = data.report || null
    citationIntel.value = data.citation_intel || null
  } catch (e) {
    console.error('[metric] load detail failed', e)
  } finally {
    loading.value = false
  }
}

// ── 编辑中(pending)任务:详情页内继续编辑 / 直接开始 ──────────────
const pendingQuestionCols = [
  { title: '#', key: 'idx', width: 50 },
  { title: '维度', key: 'dimension', width: 120 },
  { title: '提问词', key: 'question' },
  { title: '意图', key: 'intent', width: 220 },
]
const starting = ref(false)

// 继续编辑:跳到新建/编辑流程的"确认提问词"步骤(按 id 续编,复用完整编辑器)。
function goEditQuestions() {
  if (authStore.readOnly) return
  if (!task.value) return
  router.push(`/metric/${task.value.id}/edit`)
}

// 直接开始:提问词在生成时已落库,StartTask 直接读取,无需再走 updateQuestions。
async function onStartTask() {
  if (authStore.readOnly) return
  if (!task.value || starting.value) return
  starting.value = true
  try {
    await metricApi.startTask(task.value.id)
    message.success('任务已加入排队,正在按防封号节奏询问各平台')
    await load()
    startPolling()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    if (!isInsufficientCreditsError(e)) message.error(err?.response?.data?.error || '启动失败,请检查提问词是否已生成')
  } finally {
    starting.value = false
  }
}

function startPolling() {
  stopPolling()
  pollTimer = setInterval(() => {
    if (!task.value) return
    if (task.value.status !== 'running' && task.value.status !== 'analyzing' && task.value.status !== 'queued' && task.value.status !== 'waiting_account') {
      stopPolling()
      return
    }
    load()
  }, 3000)
}
function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

// 单任务 PDF 报告导出。后端通过 chromium 把模板 HTML(带 logo / 版权)渲染为 PDF,
// 同时按 tenant 维度做频率限制(60s 内 3 次),触发限流时给出冷却提示。
//
// axios responseType=arraybuffer 时,错误响应体也是 arraybuffer,需要手动解码 JSON。
const exportLoading = ref(false)
function decodeErrorPayload(data: unknown): { error?: string; retry_after?: number } | null {
  if (!data) return null
  if (data instanceof ArrayBuffer) {
    try {
      const text = new TextDecoder('utf-8').decode(data)
      return JSON.parse(text)
    } catch {
      return null
    }
  }
  if (typeof data === 'string') {
    try {
      return JSON.parse(data)
    } catch {
      return null
    }
  }
  return data as { error?: string; retry_after?: number }
}

async function exportSummary() {
  if (!report.value || !task.value || exportLoading.value) return
  exportLoading.value = true
  try {
    const resp = await metricApi.exportTaskPDF(task.value.id)
    const blob = new Blob([resp.data as unknown as ArrayBuffer], { type: 'application/pdf' })
    const link = document.createElement('a')
    link.href = URL.createObjectURL(blob)
    const safeName = (task.value.name || 'metric-report').replace(/[\\/:*?"<>|]/g, '_')
    link.download = `${safeName}.pdf`
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(link.href)
    message.success('报告已生成')
  } catch (e: any) {
    const code = e?.response?.status
    const payload = decodeErrorPayload(e?.response?.data)
    if (code === 429) {
      const wait = payload?.retry_after || 60
      message.warning(`下载过于频繁,请 ${wait} 秒后再试`)
    } else {
      message.error(payload?.error || '导出报告失败,请稍后重试')
    }
  } finally {
    exportLoading.value = false
  }
}

onMounted(async () => {
  // 并行拉任务详情 + 平台列表(给重扫 modal 用)
  await Promise.all([
    load(),
    metricApi.listPlatforms().then((r) => {
      platforms.value = r.data.items || []
    }).catch((e) => {
      console.error('[metric] load platforms failed', e)
    }),
  ])
  startPolling()
})
onBeforeUnmount(stopPolling)
</script>

<style scoped>
.hint {
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
}

/* ── 等高行:让同一 a-row 内的两块卡(雷达/score-hero, 可见度/情感)高度对齐,
   消除"右卡比左卡矮一截"造成的底部大块空白 */
.equal-rows :deep(.ant-col) {
  display: flex;
}
.equal-rows :deep(.ant-col) > .card-equal {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 320px;
}
.equal-rows :deep(.ant-col) > .card-equal > :deep(.g-section-card__body) {
  flex: 1;
  display: flex;
  flex-direction: column;
  justify-content: center;
}
/* ── 综合 GEO 评分卡(B 端仪表盘 hero) ──────────────────
   设计:
     - 白底 + 1px 边框,与 SectionCard 视觉同源(去掉紫渐变,避免脱离系统风格)
     - 顶部 label / 评级 tag 水平排列;中部 SVG 半圆环 + 中心大数字(tabular-nums)
     - 弧线颜色随评级走 token (success / primary / warning / danger)
     - 卡片左边一条 3px 等级色条,作为分类标识
   尺寸与 240px 旧版保持一致,避免影响右侧雷达图卡的高度 */
.score-hero {
  background: var(--g-bg-card);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-lg);
  padding: var(--g-space-6);
  position: relative;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  align-items: center;
  min-height: 240px;
  transition: all var(--g-trans-base);
  box-shadow: var(--g-shadow-xs);
}
.score-hero::before {
  content: '';
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  width: 3px;
  background: var(--score-accent, var(--g-primary));
}
.score-hero:hover {
  border-color: var(--g-border);
  box-shadow: var(--g-shadow-md);
}
.score-hero--excellent { --score-accent: var(--g-success); }
.score-hero--good      { --score-accent: var(--g-primary); }
.score-hero--fair      { --score-accent: var(--g-warning); }
.score-hero--poor      { --score-accent: var(--g-danger); }

.score-hero__head {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--g-space-3);
}
.score-hero__label {
  font-size: 11.5px;
  color: var(--r-gold-deep, #9a7322);
  font-weight: 700;
  letter-spacing: 0.14em;
}
.score-hero__grade {
  font-family: var(--r-serif, Georgia, serif);
  font-size: 12px;
  color: var(--score-accent, var(--g-primary));
  font-weight: 700;
  padding: 2px 10px;
  border-radius: var(--g-radius-pill);
  background: color-mix(in srgb, var(--score-accent, var(--g-primary)) 8%, transparent);
  border: 1px solid color-mix(in srgb, var(--score-accent, var(--g-primary)) 35%, transparent);
  letter-spacing: 0.05em;
}

.score-hero__visual {
  position: relative;
  width: 100%;
  display: flex;
  justify-content: center;
  margin: var(--g-space-3) 0 var(--g-space-2);
}
.score-arc {
  width: 100%;
  max-width: 220px;
  height: auto;
  display: block;
}
/* 数据弧线:挂载时 dashoffset=283 完全隐藏,数据到位后过渡到目标 offset */
.score-arc__data {
  transition: stroke-dashoffset 1.2s cubic-bezier(0.4, 0, 0.2, 1);
}
/* 端点圆指示:跟着弧线终点平滑移动,给"实时定位"感 */
.score-arc__cap {
  transition: cx 1.2s cubic-bezier(0.4, 0, 0.2, 1), cy 1.2s cubic-bezier(0.4, 0, 0.2, 1);
  filter: drop-shadow(0 1px 2px rgba(15, 23, 42, 0.18));
}
.score-hero__num-wrap {
  position: absolute;
  bottom: 4px;
  left: 50%;
  transform: translateX(-50%);
  display: flex;
  align-items: baseline;
  gap: 4px;
}
.score-hero__num {
  font-family: var(--r-serif, Georgia, 'Times New Roman', serif);
  font-size: 58px;
  font-weight: 700;
  color: var(--g-text-1);
  letter-spacing: 0;
  line-height: 1;
  font-variant-numeric: lining-nums tabular-nums;
}
.score-hero__total {
  font-size: var(--g-fs-sm);
  color: var(--g-text-4);
  font-weight: var(--g-fw-medium);
}
.score-hero__caption {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  text-align: center;
  line-height: 1.5;
  max-width: 260px;
  margin-top: auto;
}
.score-hero__chips {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 6px;
  margin-top: 8px;
}
.score-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  font-size: var(--g-fs-xs);
  color: var(--g-text-2);
  background: var(--g-bg-2, #f7f8fa);
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-pill, 999px);
  cursor: help;
}
.score-chip b {
  color: var(--g-text-1);
  font-weight: var(--g-fw-semibold, 600);
}
.score-chip--warn {
  color: var(--g-warning, #d46b08);
  background: var(--g-warning-bg, #fff7e6);
  border-color: var(--g-warning-border, #ffe7ba);
}
.query-head {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: center;
  column-gap: var(--g-space-2);
  row-gap: 4px;
}
.query-account {
  grid-column: 2 / 4;
  grid-row: 2;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--g-text-3);
  font-size: var(--g-fs-sm);
}
.query-question {
  grid-column: 2;
  grid-row: 1;
  min-width: 0;
  font-weight: var(--g-fw-medium);
}
.query-meta {
  grid-column: 3;
  grid-row: 1;
  display: inline-flex;
  align-items: center;
  gap: var(--g-space-2);
  white-space: nowrap;
}
.query-body {
  display: grid;
  grid-template-columns: 1fr 320px;
  gap: var(--g-space-4);
}
.query-body h4 {
  margin: 0 0 var(--g-space-2);
  font-size: var(--g-fs-sm);
  color: var(--g-text-3);
}
.answer {
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-md);
  padding: var(--g-space-3);
  white-space: pre-wrap;
  font-size: var(--g-fs-sm);
  color: var(--g-text-1);
  max-height: 400px;
  overflow-y: auto;
}
.query-shot :deep(.ant-image),
.query-shot :deep(.ant-image-img) {
  width: 100%;
  display: block;
}
.query-shot :deep(.ant-image-img) {
  border-radius: var(--g-radius-md);
  border: 1px solid var(--g-border-light);
  cursor: zoom-in;
}
/* 参考来源(per-query 真实信源链接) */
.query-citations {
  margin-top: var(--g-space-3);
}
.cite-link-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.cite-link-item {
  display: flex;
  align-items: baseline;
  gap: 7px;
  font-size: var(--g-fs-sm);
  min-width: 0;
}
.cite-link-icon {
  color: var(--g-text-4, #94a3b8);
  font-size: 12px;
  flex-shrink: 0;
}
.cite-link-a {
  color: var(--g-text-2, #334155);
  word-break: break-all;
}
.cite-link-a:hover {
  color: var(--g-primary);
  text-decoration: underline;
}
.cite-link-host {
  flex-shrink: 0;
  font-family: var(--g-font-mono, monospace);
  font-size: 11px;
  color: var(--g-text-4, #94a3b8);
}

/* AI 对话分享链接区 */
.guided-snapshot-entry {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  padding: var(--g-space-3);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-md);
  background: var(--g-bg-subtle);
}
.guided-snapshot-entry h4 { margin-bottom: 0; }
.share-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.share-open-new {
  font-size: 13px;
  color: var(--g-primary);
}
.share-url-text {
  display: block;
  word-break: break-all;
  font-size: 12px;
  color: var(--g-text-secondary, #888);
  background: var(--g-bg-soft, #f7f8fa);
  border: 1px solid var(--g-border-light);
  border-radius: var(--g-radius-sm, 6px);
  padding: 6px 8px;
  line-height: 1.5;
}
/* 分享弹窗 */
.share-modal-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--g-border-light);
  background: var(--g-bg-soft, #f7f8fa);
}
.share-modal-link {
  flex: 1;
  min-width: 0;
  font-size: 12px;
  color: var(--g-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.share-iframe {
  flex: 1;
  width: 100%;
  border: 0;
  background: var(--g-bg-card);
}
.share-modal-hint {
  padding: 6px 12px;
  font-size: 12px;
  color: var(--g-text-secondary, #999);
  border-top: 1px solid var(--g-border-light);
  background: var(--g-bg-soft, #f7f8fa);
}
/* 禁止内嵌平台(通义千问等)的兜底面板:取代会报错的 iframe */
.share-noembed {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  padding: 24px;
  text-align: center;
  background: var(--g-bg-card);
}
.share-noembed-icon {
  font-size: 40px;
  line-height: 1;
  opacity: 0.8;
}
.share-noembed-title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--g-text-primary, #1f2329);
}
.share-noembed-desc {
  margin: 0;
  max-width: 460px;
  font-size: 13px;
  line-height: 1.7;
  color: var(--g-text-secondary, #8a9099);
}
.query-error {
  grid-column: 1 / -1; /* 错误 alert 横跨整个 query-body */
  margin-bottom: var(--g-space-2);
}
.query-error-raw {
  margin-top: 4px;
  font-size: var(--g-fs-xs);
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
  word-break: break-all;
}
/* Debug 时间线 */
.debug-timeline-wrap {
  margin-top: var(--g-space-3);
  border-top: 1px dashed var(--g-border-light);
  padding-top: var(--g-space-2);
}
.debug-timeline {
  list-style: none;
  margin: 0;
  padding: 0;
}
.snap-row {
  padding: var(--g-space-2) 0;
  border-bottom: 1px dashed var(--g-border-light);
}
.snap-row:last-child {
  border-bottom: none;
}
.snap-row.snap-error {
  background: rgba(220, 53, 69, 0.04);
  padding-left: var(--g-space-2);
  border-radius: 4px;
}
.snap-head {
  display: flex;
  gap: var(--g-space-2);
  align-items: center;
  margin-bottom: 4px;
}
.snap-time {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  font-variant-numeric: tabular-nums;
}
.snap-note {
  font-size: var(--g-fs-xs);
  color: var(--g-text-2);
  font-family: var(--g-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace);
}
.snap-url {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  word-break: break-all;
  margin-bottom: 4px;
}
.snap-thumb {
  max-width: 360px;
  width: 100%;
  display: block;
}
.snap-thumb :deep(.ant-image-img) {
  border: 1px solid var(--g-border-light);
  border-radius: 4px;
  cursor: zoom-in;
  width: 100%;
  height: auto;
  display: block;
}
.snap-no-shot {
  font-size: var(--g-fs-xs);
}
/* ── 完整分析报告 markdown 高端版式 ───────────────────────────
   编辑风阅读体验:精致标题层级 + 鎏金强调线(呼应导出 PDF)+ 舒适行距 +
   完整覆盖 marked 输出(标题/段落/列表/引用/代码/表格/分割线/强调/链接)。 */
.md-report {
  /* 强调色读报告作用域的单一强调色(钴蓝);独立使用时回落同色 */
  --report-gold: var(--r-gold, #2b50e0);
  color: var(--g-text-2);
  font-size: 15px;
  line-height: 1.85;
  /* 宽度权衡:此前 78ch(≈655px)在宽屏只占卡片约一半、右侧大片留白(用户报障);
     但完全不限宽在超宽屏(2K/工作站)会到 100+ 字/行、中文可读性差。
     取一个充裕的阅读宽度:窄屏铺满卡片(min 取 100%),宽屏封顶 ~70 字/行(1100px),两头兼顾。 */
  max-width: min(100%, 1100px);
}
.md-report :deep(h1),
.md-report :deep(h2),
.md-report :deep(h3),
.md-report :deep(h4) {
  /* 研报版式:标题衬线化(呼应导出 PDF 的编辑风);作用域内 --r-serif 由 .geo-report 提供 */
  font-family: var(--r-serif, Georgia, 'Times New Roman', 'Source Han Serif SC', serif);
  color: var(--g-text-1);
  font-weight: var(--g-fw-bold);
  line-height: 1.4;
  letter-spacing: 0.2px;
}
.md-report :deep(h1) {
  font-size: 22px;
  margin: var(--g-space-5) 0 var(--g-space-3);
}
.md-report :deep(h2) {
  font-size: 18px;
  margin: var(--g-space-6) 0 var(--g-space-3);
  padding-bottom: 8px;
  display: inline-block;
  border-bottom: 2px solid var(--report-gold);
}
.md-report :deep(h2:first-child) {
  margin-top: var(--g-space-1);
}
.md-report :deep(h3) {
  font-size: 15.5px;
  margin: var(--g-space-4) 0 var(--g-space-2);
  padding-left: 10px;
  border-left: 3px solid var(--g-primary);
}
.md-report :deep(h4) {
  font-size: 14px;
  margin: var(--g-space-3) 0 var(--g-space-1);
  color: var(--g-text-2);
}
.md-report :deep(p) {
  margin: var(--g-space-2) 0 var(--g-space-3);
  color: var(--g-text-2);
}
.md-report :deep(strong) {
  color: var(--g-text-1);
  font-weight: var(--g-fw-bold);
}
.md-report :deep(em) {
  color: var(--g-text-3);
}
.md-report :deep(a) {
  color: var(--g-primary);
  text-decoration: none;
  /* 兜底色给不支持 color-mix 的旧浏览器(否则整条 border 声明失效→链接丢下划线);新浏览器用下一行覆盖。 */
  border-bottom: 1px solid #c7d2fe;
  border-bottom-color: color-mix(in srgb, var(--g-primary) 35%, transparent);
}
.md-report :deep(ul),
.md-report :deep(ol) {
  margin: var(--g-space-2) 0 var(--g-space-3);
  padding-left: 1.4em;
}
.md-report :deep(li) {
  margin: 6px 0;
  line-height: 1.8;
}
.md-report :deep(li::marker) {
  color: var(--report-gold);
}
.md-report :deep(blockquote) {
  margin: var(--g-space-3) 0;
  padding: 10px 16px;
  background: #faf8f2;
  border-left: 3px solid var(--report-gold);
  border-radius: 0 8px 8px 0;
  color: var(--g-text-3);
  font-style: italic;
}
.md-report :deep(blockquote p) {
  margin: 0;
}
.md-report :deep(code) {
  background: var(--g-bg-subtle);
  border: 1px solid var(--g-border-light);
  border-radius: 4px;
  padding: 1px 6px;
  font-size: 0.88em;
  font-family: 'SFMono-Regular', Consolas, 'Courier New', monospace;
  color: #9a3412;
}
.md-report :deep(pre) {
  margin: var(--g-space-3) 0;
  padding: 14px 16px;
  background: #0f172a;
  border-radius: var(--g-radius-md);
  overflow-x: auto;
}
.md-report :deep(pre code) {
  background: none;
  border: none;
  padding: 0;
  color: #e2e8f0;
  font-size: 0.85em;
}
.md-report :deep(hr) {
  border: none;
  border-top: 1px dashed var(--g-border-light);
  margin: var(--g-space-5) 0;
}
.md-report :deep(table) {
  width: 100%;
  border-collapse: collapse;
  margin: var(--g-space-3) 0;
  font-size: 13px;
}
.md-report :deep(th),
.md-report :deep(td) {
  border: 1px solid var(--g-border-light);
  padding: 8px 12px;
  text-align: left;
  vertical-align: top;
}
.md-report :deep(th) {
  background: var(--g-bg-subtle);
  color: var(--g-text-1);
  font-weight: var(--g-fw-semibold);
  font-size: 12.5px;
}
.md-report :deep(tbody tr:nth-child(odd) td) {
  background: color-mix(in srgb, var(--g-bg-subtle) 52%, transparent);
}
.md-report :deep(img) {
  max-width: 100%;
  border-radius: var(--g-radius-md);
}
@media (max-width: 768px) {
  .query-body {
    grid-template-columns: 1fr;
  }
}

/* ── per-query insight 详情区 ─────────────────────────────── */
.query-insight {
  grid-column: 1 / -1;
  margin-top: 16px;
  padding: 16px;
  background: var(--g-bg-subtle);
  border-radius: 8px;
  border: 1px solid var(--g-border-light);
}
.insight-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 12px;
}
.insight-head h4 {
  margin: 0;
  font-size: 14px;
  color: #1f2329;
}
.insight-loading {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 0;
}
.insight-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 12px;
}
.insight-block {
  margin-top: 14px;
}
.insight-block-title {
  font-size: 13px;
  font-weight: 600;
  color: #4e5969;
  margin-bottom: 6px;
}
.insight-dim-list {
  list-style: none;
  padding: 0;
  margin: 0;
}
.insight-dim-list li {
  margin-bottom: 10px;
}
.insight-dim-name {
  display: inline-block;
  width: 90px;
  font-size: 13px;
  color: #1f2329;
}
.insight-dim-evidence {
  margin-left: 90px;
  font-size: 12px;
  color: #86909c;
  margin-top: 2px;
}
.insight-comp-list {
  list-style: none;
  padding: 0;
  margin: 0;
}
.insight-comp-list li {
  padding: 4px 0;
  font-size: 13px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.insight-comp-name {
  font-weight: 600;
  color: #1f2329;
}
.insight-comp-adv {
  font-size: 12px;
  color: #86909c;
}
.insight-gap-list {
  padding-left: 20px;
  margin: 0;
  font-size: 13px;
  color: #4e5969;
}
.insight-gap-list li {
  line-height: 1.7;
}
.insight-quote {
  margin: 6px 0;
  padding: 8px 12px;
  font-size: 13px;
  color: #4e5969;
  background: #fff;
  border-left: 3px solid #c9cdd4;
  border-radius: 4px;
}
</style>
