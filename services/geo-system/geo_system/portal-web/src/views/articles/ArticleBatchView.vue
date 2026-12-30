<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="03 文章创作"
      title="批量生成"
      subtitle="关键词矩阵=文章选题 · 提示词模板=正文结构与表达方式 · 正文完成后自动反推最终标题。提交后后台异步跑,无需停留"
    >
      <template #actions>
        <a-space>
          <a-button :loading="refreshing" @click="reload">
            <template #icon><i class="i-mdi-refresh" /></template>
            刷新
          </a-button>
          <a-button type="primary" @click="openCreate">
            <template #icon><i class="i-mdi-plus" /></template>
            新建批量任务
          </a-button>
        </a-space>
      </template>
    </PageHeader>

    <!-- ── 任务列表 ── -->
    <a-card>
      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :pagination="tablePagination"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'progress'">
            <div class="progress-cell">
              <a-progress
                :percent="progressPct(record)"
                :status="record.status === 'failed' ? 'exception' : record.status === 'done' ? 'success' : 'active'"
                :stroke-width="6"
              />
              <div class="progress-meta">
                成功 <strong>{{ record.succeeded }}</strong> ·
                失败 <strong>{{ record.failed }}</strong> ·
                总计 <strong>{{ record.total }}</strong>
              </div>
            </div>
          </template>
          <template v-else-if="column.key === 'publish'">
            <span v-if="record.auto_publish !== 1" class="text-gray-400 text-xs">—</span>
            <span v-else-if="!record.publish_summary || record.publish_summary.total === 0" class="text-gray-400 text-xs">等待生成…</span>
            <div v-else class="publish-cell">
              <a-space :size="4" wrap>
                <a-tag v-if="record.publish_summary.placed" color="green">已投 {{ record.publish_summary.placed }}</a-tag>
                <a-tag v-if="record.publish_summary.pending" color="blue">待发 {{ record.publish_summary.pending }}</a-tag>
                <a-tag v-if="record.publish_summary.skipped" color="orange">跳过 {{ record.publish_summary.skipped }}</a-tag>
                <a-tag v-if="record.publish_summary.failed" color="red">失败 {{ record.publish_summary.failed }}</a-tag>
              </a-space>
              <a class="publish-cell__detail" @click="openPublishDetail(record)">明细</a>
            </div>
          </template>
          <template v-else-if="column.key === 'created_at'">
            <span class="text-gray-500 text-xs">{{ fmtTime(record.created_at) }}</span>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space :size="4" class="action-cell">
              <a-button
                v-if="record.status === 'pending' || record.status === 'running'"
                type="link"
                danger
                @click="confirmClose(() => onCancel(record), { title: '确认取消该批量任务?', content: '任务将停止排队与生成,已生成的文章会保留。', okText: '确认取消' })"
              >取消</a-button>
              <a-button
                v-if="isTerminalBatch(record.status) && record.failed_article_count > 0"
                type="link"
                danger
                @click="openFailedArticles(record)"
              >查看失败文章（{{ record.failed_article_count }}）</a-button>
              <a-button
                type="link"
                @click="$router.push({ name: 'articles', query: { batch_task_id: String(record.id) } })"
              >查看产物</a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <!-- ── 新建批量任务弹窗(多步,语义对齐自动任务模板) ── -->
    <a-modal
      v-model:open="createOpen"
      :title="'新建批量生成任务'"
      width="880px"
      :confirm-loading="submitting"
      :mask-closable="false"
      class="batch-modal"
    >
      <a-steps :current="tabIndex" size="small" class="modal-steps" @change="onStepChange">
        <a-step v-for="t in tabs" :key="t.key" :title="t.title" :description="t.subtitle" />
      </a-steps>

      <div class="tab-body">
        <!-- Tab 1: 基础信息 ───────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'basic'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="给本批文章一个能在列表里识别的名字"
            description="只用于运维识别(例如『智能制造-5月种子文章』)。不影响文章本身。"
          />
          <a-form-item label="任务名称" required>
            <a-input v-model:value="form.name" placeholder="例如:智能制造-5月种子文章" />
          </a-form-item>
          <!-- 文章规则模板:一键回填后续各步的全部参数(备语料·内容五阶体系) -->
          <a-form-item label="文章规则模板(可选)">
            <div class="rule-bar">
              <a-select
                v-model:value="selectedRuleId"
                placeholder="选择规则模板,一键回填后面几步的全部参数"
                :options="ruleOptions"
                :loading="rulesLoading"
                allow-clear
                style="flex: 1"
                @change="onRuleTemplateChange"
              />
            </div>
            <div class="hint">
              选择后自动回填矩阵/提示词/知识库/配图/字数等参数(仍可逐步微调)。管理入口:备语料 → 文章规则模板。
            </div>
          </a-form-item>
        </a-form>

        <!-- Tab 2: 内容矩阵 ───────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'content'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="决定每篇文章问什么、怎么写、结尾联系谁"
            description="关键词矩阵 → 决定文章选题;提示词模板 → 正文结构与表达方式;最终标题 → 由实际正文完成后反推;转化目标 → 结尾必须原样引用的联系结果。"
          />
          <a-row :gutter="16">
            <a-col :span="14">
              <a-form-item label="关键词矩阵(多选,给 AI 的提问词)" required>
                <MultiSelectWithAll
                  v-model:value="form.keyword_group_ids"
                  :options="groupOpts"
                  placeholder="选 1 组或多组"
                  :loading="dictLoading"
                />
                <div class="hint">每篇文章按下方分发策略挑一组矩阵,再取一个展开词作为正文选题和工作标题方向。</div>
              </a-form-item>
            </a-col>
            <a-col :span="10">
              <a-form-item label="关键词矩阵分发策略" tooltip="多个矩阵时按此策略给每篇文章分配一组">
                <a-radio-group v-model:value="form.keyword_group_strategy">
                  <a-radio-button value="random">随机</a-radio-button>
                  <a-radio-button value="round_robin">轮流</a-radio-button>
                  <a-radio-button value="first">总是第一个</a-radio-button>
                </a-radio-group>
                <div class="hint">每批从矩阵完整词池随机取词,同一矩阵内用尽前不重复。</div>
              </a-form-item>
            </a-col>

            <a-col :span="14">
              <a-form-item label="提示词模板(多选,正文结构与表达方式)" required>
                <MultiSelectWithAll
                  v-model:value="form.prompt_template_ids"
                  :options="promptOpts"
                  placeholder="选 1 个或多个"
                  :loading="dictLoading"
                />
              </a-form-item>
            </a-col>
            <a-col :span="10">
              <a-form-item label="提示词分发策略">
                <a-radio-group v-model:value="form.prompt_strategy">
                  <a-radio-button value="random">随机</a-radio-button>
                  <a-radio-button value="round_robin">轮流</a-radio-button>
                  <a-radio-button value="first">总是第一个</a-radio-button>
                </a-radio-group>
                <div class="hint">多个模板时按此策略给每篇文章分配一个。</div>
              </a-form-item>
            </a-col>

            <a-col :span="14">
              <a-form-item label="本批文章总数" required>
                <a-input-number
                  v-model:value="form.total_count"
                  :min="1"
                  :max="1000"
                  style="width: 100%"
                  placeholder="例如 20"
                />
                <div class="hint">单批最多 1000 篇;由分发策略决定怎么从矩阵×提示词里挑组合。</div>
              </a-form-item>
            </a-col>
            <a-col :span="10">
              <a-form-item label="转化目标(可选)">
                <a-select
                  v-model:value="form.conversion_goal_id"
                  placeholder="选择转化目标(可不选)"
                  :options="goalOpts"
                  :loading="dictLoading"
                  show-search
                  allow-clear
                  :filter-option="filterByLabel"
                />
                <div class="hint">可选。全批文章结尾的联系结果(电话/微信/链接等);只列出已填联系结果的目标。不选则文章结尾不带转化引导。</div>
              </a-form-item>
            </a-col>
          </a-row>
        </a-form>

        <!-- Tab 3: 文章配置 ──────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'article'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="决定本批文章的分类、知识库参考与配图"
            :description="imageGenEnabled
              ? '开启 RAG 会让生成时检索本企业知识库;开启自动配图与正文插图会消耗生图额度。'
              : '开启 RAG 会让生成时检索本企业知识库;自动配图与正文插图从图库分类智能选图。'"
          />
          <a-row :gutter="16">
            <a-col :span="12">
              <a-form-item label="文章分类(可空)">
                <a-select
                  v-model:value="form.category_id"
                  placeholder="选择分类(可不选)"
                  :options="categoryOpts"
                  :loading="dictLoading"
                  allow-clear
                  show-search
                  :filter-option="filterByLabel"
                />
                <div class="hint">本批文章统一落到同一分类,便于「立门面 → 文章集合」按分类筛选。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="检索企业知识库(RAG)">
                <a-switch v-model:checked="form.use_rag" />
                <div class="hint">开启后每篇文章生成时会先用关键词查询本企业知识库,把相关片段拼进 prompt;响应时间略有增加。</div>
              </a-form-item>
            </a-col>

            <a-col :span="24">
              <a-form-item label="知识库选择">
                <a-radio-group v-model:value="knowledgeMode" :disabled="!form.use_rag">
                  <a-radio value="auto">自动(检索全部知识库)</a-radio>
                  <a-radio value="manual">手动选择</a-radio>
                </a-radio-group>
                <div v-if="knowledgeMode === 'manual'" style="display: flex; gap: 8px; margin-top: 8px">
                  <a-select
                    v-model:value="knowledgeCatFilter"
                    style="flex: 1"
                    placeholder="先按分类筛选(可选,留空=全部分类)"
                    :options="knowledgeCatOpts"
                    :disabled="!form.use_rag"
                    allow-clear
                    @change="reloadKnowledgeOpts"
                  />
                  <a-button :disabled="!form.use_rag || !knowledgeOpts.length" @click="selectAllKnowledgeInCategory">全选本分类</a-button>
                </div>
                <a-select
                  v-if="knowledgeMode === 'manual'"
                  v-model:value="form.knowledge_item_ids"
                  mode="multiple"
                  style="width: 100%; margin-top: 8px"
                  placeholder="选择要引用的知识库"
                  :options="knowledgeOpts"
                  :disabled="!form.use_rag"
                  allow-clear
                />
                <div class="hint">仅在开启 RAG 时生效。手动选择时只检索选中的知识库;不选则等同自动检索全部。可先选「分类」缩小候选范围。</div>
              </a-form-item>
            </a-col>

            <a-col :span="12">
              <a-form-item label="生成字数">
                <a-input-number
                  v-model:value="wordCount"
                  :min="MIN_WORD_COUNT"
                  :max="MAX_WORD_COUNT"
                  :step="100"
                  :precision="0"
                  style="width: 100%"
                  placeholder="目标字数,如 1800"
                />
                <div class="hint">每篇文章的目标字数({{ MIN_WORD_COUNT }}–{{ MAX_WORD_COUNT }} 字),系统按 ±10% 区间约束;会记住上次输入。</div>
                <div v-if="longArticleHint" class="hint" style="color: var(--g-warning, #d4860b)">{{ longArticleHint }}</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="文章带联系方式">
                <div class="title-opt-row">
                  <a-switch v-model:checked="form.include_contact_info" />
                  <span class="title-opt-row__label">允许文章出现电话/微信/二维码/网址等联系方式</span>
                </div>
                <div class="hint">关闭后文章不出现任何联系方式:企业资料 / 知识库 / 转化目标里出现的电话、微信、邮箱、网址等都会被自动去除;若「转化目标」是预约、下载等非联系方式动作,仍会保留在文末 CTA。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="AI 生成摘要">
                <div class="title-opt-row">
                  <a-switch v-model:checked="form.generate_summary" />
                  <span class="title-opt-row__label">每篇正文完成后自动概括一段摘要</span>
                </div>
                <div class="hint">摘要用于文章列表与对外分发的导语;关闭则摘要留空,也可在文章详情页随时手动添加。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="敏感话术模板(可多选)">
                <a-select
                  v-model:value="sensitiveTemplateIds"
                  mode="multiple"
                  allow-clear
                  placeholder="选择要启用的禁词模板(可不选)"
                  :options="sensitiveOptions"
                  :loading="sensitiveLoading"
                  style="width: 100%"
                />
                <div class="hint">全批统一生效:所选模板里的词(如医疗禁词、广告法极限词)绝不出现在任何一篇文章中。管理入口:备语料 → 敏感话术模板。</div>
              </a-form-item>
            </a-col>

            <a-col :span="24">
              <a-form-item label="标题时间标签">
                <div class="title-opt-row">
                  <a-switch v-model:checked="form.add_time_label" />
                  <span class="title-opt-row__label">让每篇最终标题包含「{{ batchOptYearMonth }}」时间标签</span>
                </div>
                <div class="hint">
                  最终标题由正文反推后确定性校正年月标签,不增加模型调用。
                </div>
              </a-form-item>
            </a-col>

            <a-col :span="24">
              <div class="secondary-opt-group">
                <div class="secondary-opt-group__head">
                  <div>
                    <div class="secondary-opt-group__title">AI 二次优化</div>
                    <div class="secondary-opt-group__subtitle">标题优化与文章全文优化可分别开启</div>
                  </div>
                </div>

                <div class="secondary-opt-card secondary-opt-card--title">
                  <div class="secondary-opt-card__head">
                    <div class="secondary-opt-card__name">
                      <span class="secondary-opt-card__type secondary-opt-card__type--title">标题</span>
                      <span>标题二次优化</span>
                    </div>
                    <a-switch v-model:checked="form.optimize_title" />
                  </div>
                  <div class="secondary-opt-card__desc">
                    <template v-if="form.optimize_title">
                      生成 SEO / GEO 工作标题，并指导正文反推最终标题；按 20 条一批分摊调用，
                      {{ form.total_count }} 篇预计需要 {{ estimateOptDuration }}。
                    </template>
                    <template v-else>
                      已关闭：直接以关键词词条作为标题方向送入生成，不额外调用 AI。
                    </template>
                  </div>
                </div>

                <div class="secondary-opt-card secondary-opt-card--article">
                  <div class="secondary-opt-card__head">
                    <div class="secondary-opt-card__name">
                      <span class="secondary-opt-card__type secondary-opt-card__type--article">全文</span>
                      <span>表达优化（保留事实）</span>
                      <span class="feature-new-badge">NEW · 新功能</span>
                    </div>
                    <a-switch
                      v-model:checked="form.optimize_for_llm"
                      :disabled="!rewriteAvailable || submitting"
                    />
                  </div>
                  <div class="secondary-opt-card__desc secondary-opt-card__desc--article">
                    先生成初稿，再润色空话、重复和模板化表达；保留事实与语气。每篇增加一次模型调用，额外消耗 1 个文章生成单位。
                    <template v-if="!rewriteAvailable">
                      平台暂未启用或当前节点尚未同步二次优化提示词。
                    </template>
                    <template v-else>
                      默认关闭且不会保存到文章规则模板；重写失败会保留初稿并转人工复核，不会自动发布。
                    </template>
                  </div>
                </div>
              </div>
            </a-col>

            <a-col :span="24">
              <a-form-item label="标题品牌词">
                <div class="title-opt-row">
                  <a-switch v-model:checked="form.include_brand_in_title" :disabled="!form.optimize_title" />
                  <span class="title-opt-row__label">允许最终标题自然带上企业品牌词</span>
                </div>
                <div class="hint">
                  默认关闭,最终标题不新增品牌名；关键词本身已有品牌时仍会保留。
                </div>
              </a-form-item>
            </a-col>

            <a-col :span="24">
              <a-form-item label="面向客户二次分析">
                <div class="title-opt-row">
                  <a-switch v-model:checked="form.analyze_target_customer" />
                  <span class="title-opt-row__label">按所选矩阵的「面向客户」先做细分行业分析,再据此生成更贴合的文章</span>
                </div>
                <div class="hint">
                  每个所选矩阵只分析一次(组内文章复用),按矩阵数额外调用 AI;未设面向客户的矩阵自动跳过。
                </div>
              </a-form-item>
            </a-col>

            <a-col :span="12">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-image-outline section-block__icon" />
                    <span>自动配封面图</span>
                  </div>
                  <a-switch v-model:checked="form.auto_cover" />
                </div>
                <div class="section-block__desc">
                  每篇文章入库后异步触发配图(下载、压缩、入图库)。关闭后可在文章详情页手动选图或单独触发。
                </div>
                <ImageSourcePicker
                  v-if="form.auto_cover"
                  v-model:source="form.cover_image_source"
                  v-model:categoryId="form.cover_gallery_category_id"
                  :categories="imageCategories"
                />
              </div>
            </a-col>
            <a-col :span="12">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-image-multiple-outline section-block__icon" />
                    <span>正文自动插图</span>
                  </div>
                  <a-switch v-model:checked="form.auto_inline" />
                </div>
                <div class="section-block__desc">
                  正文里按段落语境插入 2-4 张配图占位符,后端异步配图并替换。
                  <span v-if="imageGenEnabled" class="hint--warn">选「AI 生成」时单篇约多消耗 2-4 次生图额度;选「图库选图」不耗额度。</span>
                </div>
                <ImageSourcePicker
                  v-if="form.auto_inline"
                  v-model:source="form.inline_image_source"
                  v-model:categoryId="form.inline_gallery_category_id"
                  :categories="imageCategories"
                />
              </div>
            </a-col>

            <!-- 生成完成后自动发布(媒体广场 / 自媒体账号,可单开或同开) -->
            <a-col :span="24">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-send-outline section-block__icon" />
                    <span>生成完成后自动发布</span>
                    <a-tag color="default" :bordered="false" class="section-block__tag">媒体广场</a-tag>
                    <a-tag v-if="selfmediaEnabled" color="default" :bordered="false" class="section-block__tag">自媒体账号</a-tag>
                  </div>
                  <a-switch v-model:checked="form.auto_publish" />
                </div>
                <div class="section-block__desc">
                  每篇文章「正文 + 配图」都完成后,自动发布到所选渠道(每篇独立,谁先齐先发)。
                  媒体广场:企业被授权免审则直接下单,否则挂「待审核」等超管放行,未认证企业会跳过投放;
                  自媒体账号:发企业自有账号,免审核、不扣费。两个渠道可单开也可同开。
                </div>
                <template v-if="form.auto_publish">
                  <!-- 渠道一:媒体广场 -->
                  <div class="pub-channel">
                    <div class="pub-channel__head">
                      <a-checkbox v-model:checked="msChannelOn">投放媒体广场</a-checkbox>
                    </div>
                    <template v-if="msChannelOn">
                      <a-alert
                        v-if="auth.certBlocked"
                        type="warning"
                        show-icon
                        class="mt-3"
                        message="企业尚未完成认证,媒体广场自动投放会被跳过"
                        description="未认证企业的对外投放会被门禁拦下(文章仍会正常生成、配图)。完成企业认证后,本批生成的文章才会真正投放到媒体广场。"
                      >
                        <template #action>
                          <a-button size="small" @click="$router.push({ name: 'enterprise-cert' })">去认证</a-button>
                        </template>
                      </a-alert>
                      <a-form-item label="媒体平台" required class="mt-3">
                        <a-select
                          v-model:value="msProviderId"
                          :options="mediaProviders.map((p) => ({ value: p.id, label: p.name }))"
                          placeholder="请选择媒体平台"
                          @change="onMSProviderChange"
                        />
                      </a-form-item>
                      <a-row :gutter="12" v-if="msPriceTypes.length" class="mt-3">
                        <a-col :span="24">
                          <a-form-item label="价格类型">
                            <a-radio-group v-model:value="msPriceType" button-style="solid">
                              <a-radio-button v-for="p in msPriceTypes" :key="p.value" :value="p.value">{{ p.label }}</a-radio-button>
                            </a-radio-group>
                          </a-form-item>
                        </a-col>
                      </a-row>
                      <MediaSquareResourcePicker
                        :provider-id="msProviderId"
                        v-model:modelId="msModelId"
                        v-model="msResourceIds"
                      />
                      <a-form-item label="每篇投放" class="mt-3">
                        <a-radio-group v-model:value="msStrategy" button-style="solid">
                          <a-radio-button value="all">全投(全部所选)</a-radio-button>
                          <a-radio-button value="random">随机几家</a-radio-button>
                        </a-radio-group>
                        <a-input-number
                          v-if="msStrategy !== 'all'"
                          v-model:value="msPickCount"
                          :min="1"
                          :max="msMaxPick"
                          class="ml-2"
                          addon-before="每篇"
                          addon-after="家"
                        />
                        <div class="hint">
                          全投=每篇投到所有所选媒体;随机=每篇随机抽几家。个数上限 = 所选媒体数(当前 {{ msResourceIds.length }} 家)。
                        </div>
                      </a-form-item>
                    </template>
                  </div>

                  <!-- 渠道二:自媒体账号(未开通自媒体发文的企业整块隐藏) -->
                  <div v-if="selfmediaEnabled" class="pub-channel">
                    <div class="pub-channel__head">
                      <a-checkbox v-model:checked="smChannelOn">发布到自媒体账号</a-checkbox>
                      <span class="pub-channel__hint">免审核、不扣费;每篇文章发到全部所选账号,进度在「自媒体账号管理 → 发布记录」查看</span>
                    </div>
                    <template v-if="smChannelOn">
                      <a-form-item label="自媒体执行方式" class="mt-2">
                        <a-alert
                          v-if="!onlinePublishEnabled"
                          type="warning"
                          show-icon
                          class="mb-2"
                          message="当前仅支持线下桌面客户端发布"
                          :description="onlinePublishDisabledReason"
                        />
                        <a-radio-group v-model:value="smExecutionChannel">
                          <a-radio value="online" :disabled="!onlinePublishEnabled">线上发布</a-radio>
                          <a-radio value="desktop">桌面端领取发布</a-radio>
                        </a-radio-group>
                        <div class="hint">
                          {{ !onlinePublishEnabled
                            ? onlinePublishDisabledReason
                            : '桌面任务须在媒体矩阵桌面端点击「开始发布」领取；不支持桌面发布的账号会跳过，不会改走线上。' }}
                        </div>
                      </a-form-item>
                      <a-form-item class="mt-2">
                        <SelfMediaAccountSelect v-model:value="smAccountIds" :execution-channel="smExecutionChannel" />
                      </a-form-item>
                      <a-form-item class="mt-2">
                        <a-checkbox v-model:checked="smDeclareAI">发文时声明「内容由 AI 生成」</a-checkbox>
                        <span class="pub-channel__hint">勾选后,在支持声明的平台(如抖音、小红书、公众号)发文时自动勾选平台的「内容由 AI 生成」声明;默认不声明。</span>
                      </a-form-item>
                    </template>
                  </div>

                  <!-- 渠道三:自定义站点(未开通的企业整块隐藏,迁移0169) -->
                  <div v-if="customSiteEnabled" class="pub-channel">
                    <div class="pub-channel__head">
                      <a-checkbox v-model:checked="csChannelOn">网站发布</a-checkbox>
                      <span class="pub-channel__hint">选择站群分类或自有网站，在「网站发布 → 发布记录」查看进度。</span>
                    </div>
                    <a-form-item v-if="csChannelOn" class="mt-2">
                      <CustomSiteSelect v-model:value="csSiteIds" />
                    </a-form-item>
                  </div>
                </template>
              </div>
            </a-col>
          </a-row>

          <a-alert
            v-if="estimateText"
            type="success"
            show-icon
            :message="estimateText"
            class="mt-3"
          />
        </a-form>
      </div>

      <template #footer>
        <div class="modal-footer">
          <a-button @click="confirmClose(() => (createOpen = false))" :disabled="submitting">取消</a-button>
          <a-space>
            <a-button :disabled="tabIndex === 0 || submitting" @click="goPrev">上一步</a-button>
            <a-button
              v-if="tabIndex < tabs.length - 1"
              type="primary"
              :disabled="submitting"
              @click="goNext"
            >下一步</a-button>
            <a-button
              v-else
              type="primary"
              :loading="submitting"
              @click="onSubmit"
            >提交任务</a-button>
          </a-space>
        </div>
      </template>
    </a-modal>

    <!-- ── 自动发布明细:每篇投到哪些媒体 ── -->
    <a-modal v-model:open="detailOpen" title="自动发布明细" :footer="null" width="760px">
      <a-spin :spinning="detailLoading">
        <a-empty v-if="!detailLoading && detailItems.length === 0" description="该任务暂无自动发布记录" />
        <div v-for="it in detailPageItems" :key="it.article_id" class="pub-detail">
          <div class="pub-detail__head">
            <span class="pub-detail__title" :title="it.article_title">{{ it.article_title || ('文章 #' + it.article_id) }}</span>
            <a-tag :color="intentColor(it.status)">{{ intentLabel(it.status) }}</a-tag>
          </div>
          <div v-if="it.error_message" class="pub-detail__err">{{ it.error_message }}</div>
          <div v-if="it.placements.length" class="pub-detail__media">
            <div v-for="p in it.placements" :key="p.id" class="pub-detail__media-row">
              <span class="pub-detail__media-name">{{ mediaName(p) }}</span>
              <a-tag :color="orderColor(p)" :bordered="false">{{ orderLabel(p) }}</a-tag>
              <a v-if="safeUrl(p.published_url)" :href="safeUrl(p.published_url)" target="_blank" rel="noopener">查看稿件</a>
              <span v-if="p.error_message" class="pub-detail__media-err">{{ p.error_message }}</span>
            </div>
          </div>
          <div v-else-if="it.status === 'placed'" class="pub-detail__hint">已发起投放,媒体订单生成中…</div>
        </div>
        <div v-if="detailItems.length > DETAIL_PAGE_SIZE" style="display:flex;justify-content:flex-end;margin-top:12px">
          <a-pagination
            :current="detailPage"
            :page-size="DETAIL_PAGE_SIZE"
            :total="detailItems.length"
            :show-size-changer="false"
            show-less-items
            :show-total="(t: number) => `共 ${t} 篇`"
            @change="(p: number) => (detailPage = p)"
          />
        </div>
      </a-spin>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { isInsufficientCreditsError } from '@/api/client'
import { computed, onMounted, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { message, notification } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import { confirmClose } from '@/plugins/guardClose'
import PageHeader from '@/components/PageHeader.vue'
import MultiSelectWithAll from '@/components/MultiSelectWithAll.vue'
import ImageSourcePicker from '@/components/ImageSourcePicker.vue'
import MediaSquareResourcePicker from '@/views/publish/MediaSquareResourcePicker.vue'
import SelfMediaAccountSelect from '@/views/selfMedia/SelfMediaAccountSelect.vue'
import { selfMediaApi, type ExecutionChannel } from '@/api/selfMedia'
import { defaultExecutionChannel, resolveOnlinePublishPolicy } from '@/views/selfMedia/onlinePublishPolicy'
import CustomSiteSelect from '@/views/customsite/CustomSiteSelect.vue'
import { galleryApi, type ImageCategory } from '@/api/gallery'
import { mediaSquareApi, modelType, type MediaProvider } from '@/api/mediaSquare'
import {
  batchTasksApi,
  type BatchInputIssue,
  type BatchPublishConfig,
  type BatchTask,
  type BulkCreateReq,
  type PublishDetailItem,
} from '@/api/batchTasks'
import type { PublishRecord } from '@/api/publishRecords'
import { keywordGroupsApi } from '@/api/keywordGroups'
import { promptsApi, promptOriginLabel } from '@/api/prompts'
import { articlesApi } from '@/api/articles'
import { conversionGoalsApi } from '@/api/conversionGoals'
import { articleCategoriesApi } from '@/api/articleCategories'
import { knowledgeApi } from '@/api/knowledge'
import { knowledgeCategoriesApi } from '@/api/knowledgeCategories'
import { sensitiveTemplatesApi } from '@/api/sensitiveTemplates'
import {
  articleRuleTemplatesApi,
  ruleSelectGroups,
  type ArticleRuleTemplate,
  type RuleCategory,
  type RuleParams,
} from '@/api/articleRuleTemplates'
import { pickKnown } from '@/utils/ruleParams'
import { formatDateTime } from '@/utils/dateTime'
import { useAuthStore } from '@/stores/auth'
import {
  MIN_WORD_COUNT,
  MAX_WORD_COUNT,
  loadLastWordCount,
  saveLastWordCount,
  wordCountToApi,
  estimateBillingUnits,
} from '@/utils/wordCount'

const router = useRouter()
const auth = useAuthStore()
// AI 生图开关(默认关闭):关闭时来源选择器只剩图库、生图额度文案不渲染。
const imageGenEnabled = computed(() => auth.imageGenEnabled)
// 生成字数:手动输入的「单一目标字数」,初值取该租户上次输入(无则默认 1800)。
const wordCount = ref<number>(loadLastWordCount(auth.user?.tenant_id))

// 按每篇目标字数估算正文档位；二次优化开启时每篇固定另计 1 个单位。
const longArticleHint = computed(() => {
  const n = wordCount.value
  const units = estimateBillingUnits(n)
  if (!n || units <= 1) return ''
  const rewrite = form.optimize_for_llm ? '；二次优化每篇另计 1 个文章生成单位' : ''
  return `按最终 Markdown 每 5000 个非空白字符计费，当前目标每篇预计约 ${units} 篇用量${rewrite}，实际以成稿为准。`
})

const rewriteAvailable = ref(false)
async function loadGenerationCapabilities() {
  try {
    const { data } = await articlesApi.getGenerationCapabilities()
    rewriteAvailable.value = !!data.llm_rewrite_available
  } catch {
    rewriteAvailable.value = false
  }
  if (!rewriteAvailable.value) form.optimize_for_llm = false
}

interface SelectOpt { value: number; label: string }
const groupOpts = ref<SelectOpt[]>([])
const promptOpts = ref<SelectOpt[]>([])
const goalOpts = ref<SelectOpt[]>([])
const categoryOpts = ref<SelectOpt[]>([])
const knowledgeOpts = ref<SelectOpt[]>([])
// 知识库分类筛选:undefined=全部;0=默认分类;>0=用户分类。用于缩小手动选择候选。
const knowledgeCatFilter = ref<number | undefined>(undefined)
const knowledgeCatOpts = ref<SelectOpt[]>([])
const dictLoading = ref(false)

// 按分类重载手动选择的知识库候选(留空=全部分类)。
async function reloadKnowledgeOpts() {
  try {
    const { data } = await knowledgeApi.list({ page_size: 200, category_id: knowledgeCatFilter.value })
    knowledgeOpts.value = (data.items || []).map((x) => ({ value: x.id, label: x.title }))
  } catch {
    knowledgeOpts.value = []
  }
}

// 一键全选「当前分类」下的全部知识库(并入已选)。
function selectAllKnowledgeInCategory() {
  const ids = knowledgeOpts.value.map((o) => o.value)
  form.knowledge_item_ids = Array.from(new Set([...(form.knowledge_item_ids || []), ...ids]))
}

// 知识库选择模式:auto=检索全部知识库;manual=只检索手动选中的知识库
const knowledgeMode = ref<'auto' | 'manual'>('auto')

const rows = ref<BatchTask[]>([])
const loading = ref(false)
const refreshing = ref(false)
// 批量任务列表服务端分页:此前 :pagination="false" 写死 page_size:50 → 任务累积超 50 条后更早任务被静默丢弃,
// 50 行也撑长页面。后端 /batch-tasks 已回传 total。轮询刷新会带上当前页码,翻页不被打断。
const TABLE_PAGE_SIZE = 20
const tablePage = ref(1)
const tableTotal = ref(0)
const tablePagination = computed(() => ({
  current: tablePage.value,
  pageSize: TABLE_PAGE_SIZE,
  total: tableTotal.value,
  showSizeChanger: false,
  showTotal: (t: number) => `共 ${t} 个任务`,
  onChange: (p: number) => { tablePage.value = p; reload() },
}))

const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 80, ellipsis: true },
  { title: '任务名', dataIndex: 'name', key: 'name', width: 170, ellipsis: true },
  { title: '状态', key: 'status', width: 80 },
  { title: '进度', key: 'progress', width: 185 },
  { title: '发布', key: 'publish', width: 75 },
  { title: '创建时间', key: 'created_at', width: 125 },
  { title: '操作', key: 'actions', width: 215 },
]

function statusColor(s: string) {
  return ({ pending: 'default', running: 'blue', done: 'green', failed: 'red', canceled: 'orange' } as Record<string, string>)[s] || 'default'
}
function statusLabel(s: string) {
  return ({ pending: '排队中', running: '运行中', done: '已完成', failed: '失败', canceled: '已取消' } as Record<string, string>)[s] || s
}
function isTerminalBatch(s: string): boolean {
  return s === 'done' || s === 'failed' || s === 'canceled'
}
function openFailedArticles(r: BatchTask) {
  router.push({
    name: 'articles',
    query: { batch_task_id: String(r.id), generation_review: '1' },
  })
}
function progressPct(r: BatchTask): number {
  if (!r.total) return 0
  return Math.min(100, Math.round(((r.succeeded + r.failed) / r.total) * 100))
}
const fmtTime = (value?: string) => formatDateTime(value)

function filterByLabel(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}

async function reload() {
  refreshing.value = true
  loading.value = !rows.value.length
  try {
    const { data } = await batchTasksApi.list({ page: tablePage.value, page_size: TABLE_PAGE_SIZE })
    rows.value = data.items || []
    tableTotal.value = data.total ?? rows.value.length
    if (rows.value.length === 0 && tablePage.value > 1) {
      tablePage.value -= 1
      await reload()
    }
  } finally {
    loading.value = false
    refreshing.value = false
  }
}

async function loadDicts() {
  dictLoading.value = true
  try {
    const [g, p, goals, cats, kbs, kcats] = await Promise.all([
      keywordGroupsApi.list().catch(() => ({ data: { items: [] } })),
      promptsApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
      conversionGoalsApi.list().catch(() => ({ data: { items: [] } })),
      articleCategoriesApi.list().catch(() => ({ data: { items: [] } })),
      // 知识库列表用于手动选择;加载失败不阻塞整页
      knowledgeApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
      knowledgeCategoriesApi.list().catch(() => ({ data: { items: [] } })),
    ])
    groupOpts.value = (g.data.items || []).map((x) => ({ value: x.id, label: x.name }))
    promptOpts.value = (p.data.items || [])
      .filter((x) => x.enabled)
      .map((x) => ({ value: x.id, label: `${promptOriginLabel(x)} · ${x.name}${x.article_type ? ' · ' + x.article_type : ''}` }))
    // 转化目标必须有 contact_result;没填的会让文章 CTA 瞎编,这里直接从可选列表里剔除
    goalOpts.value = (goals.data.items || [])
      .filter((x) => (x.contact_result || '').trim())
      .map((x) => ({ value: x.id, label: x.name }))
    categoryOpts.value = (cats.data.items || []).map((x) => ({ value: x.id, label: x.name }))
    knowledgeOpts.value = (kbs.data.items || []).map((x) => ({ value: x.id, label: x.title }))
    knowledgeCatOpts.value = (kcats.data.items || []).map((x) => ({ value: x.id, label: `${x.name}(${x.item_count})` }))
  } finally {
    dictLoading.value = false
  }
}

// ── 创建弹窗:多步 ───────────────────────────────────────────────
const createOpen = ref(false)
const submitting = ref(false)
const form = reactive<BulkCreateReq>({
  name: '',
  keyword_group_ids: [],
  total_count: 10,
  keyword_group_strategy: 'random',
  prompt_template_ids: [],
  prompt_strategy: 'random',
  use_rag: false,
  conversion_goal_id: undefined,
  category_id: undefined,
  // 与单篇生成一致:封面默认开,正文插图默认关(多耗 2-4 次生图额度)
  auto_cover: true,
  auto_inline: false,
  // 配图来源(封面 / 正文插图各自独立):均默认图库选图(智能优先+随机回落,不耗生图额度);选 ai 时才走 AI 生图。
  cover_image_source: 'gallery',
  cover_gallery_category_id: 0,
  inline_image_source: 'gallery',
  inline_gallery_category_id: 0,
  // 生成完成后自动投放媒体广场;默认关闭(开启需在下方选媒体)。
  auto_publish: false,
  // 默认开启「时间标签 + 二次优化」,与单篇生成对齐;两者独立可关
  add_time_label: true,
  optimize_title: true,
  // 品牌词:标题是否带企业品牌词,默认【关】(标题不带品牌名);仅二次优化开启时生效
  include_brand_in_title: false,
  // 面向客户二次分析:默认开(每个所选矩阵分析一次,组内复用);未设面向客户的矩阵自动跳过
  analyze_target_customer: true,
  // 手动选中的知识库 item id(默认空=自动检索全部)
  knowledge_item_ids: [],
  // 默认不带联系方式,抑制泄露
  include_contact_info: false,
  // AI 生成摘要(可选);默认关闭=摘要留空(无机械兜底),可在详情页手动添加
  generate_summary: false,
  // 二次全文优化默认关闭，且不写入文章规则模板。
  optimize_for_llm: false,
  // 生成字数:不放进 form,改由独立的 wordCount(单一目标字数)在提交时转成 word_count_range。
})

// ─── 敏感话术模板(备语料):全批统一生效 ───
const sensitiveTemplateIds = ref<number[]>([])
const sensitiveLoading = ref(false)
const sensitiveOptions = ref<{ value: number; label: string }[]>([])

async function loadSensitiveTemplates() {
  sensitiveLoading.value = true
  try {
    const { data } = await sensitiveTemplatesApi.list()
    sensitiveOptions.value = (data.items || [])
      .filter((t) => t.enabled === 1)
      .map((t) => ({ value: t.id, label: `${t.name}(${t.phrases.length} 条)` }))
  } catch {
    sensitiveOptions.value = []
  } finally {
    sensitiveLoading.value = false
  }
}

// ─── 文章规则模板:选中一键回填(批量表单字段集),当前配置可存为模板 ───
const ruleTemplates = ref<ArticleRuleTemplate[]>([])
// 分类字典(内置五阶固定序 + 企业自定义其后,0163),随 list() 一并下发。
const ruleCategories = ref<RuleCategory[]>([])
const rulesLoading = ref(false)
const selectedRuleId = ref<number | undefined>(undefined)
// 分组下拉:每个分类各成一组,顺序=字典顺序(内置五阶在前、自定义其后)。
const ruleOptions = computed(() => ruleSelectGroups(ruleCategories.value, ruleTemplates.value))

async function loadRuleTemplates() {
  rulesLoading.value = true
  try {
    const { data } = await articleRuleTemplatesApi.list()
    ruleTemplates.value = data.items || []
    ruleCategories.value = data.categories || []
  } catch {
    ruleTemplates.value = []
  } finally {
    rulesLoading.value = false
  }
}

// applyRuleParams 只回填批量表单认识的键;单篇专属键(如 keyword_group_id 单选)做兼容折算。
function applyRuleParams(params: RuleParams) {
  pickKnown<number[]>(params, 'keyword_group_ids', (v) => (form.keyword_group_ids = Array.isArray(v) ? [...v] : []))
  // 单篇模板存的是单选矩阵:折算成单元素多选,模板跨表单可用。
  if (!('keyword_group_ids' in params)) {
    pickKnown<number>(params, 'keyword_group_id', (v) => {
      if (v) form.keyword_group_ids = [v]
    })
  }
  pickKnown<string>(params, 'keyword_group_strategy', (v) => (form.keyword_group_strategy = v as BulkCreateReq['keyword_group_strategy']))
  pickKnown<number>(params, 'total_count', (v) => (form.total_count = v))
  pickKnown<number[]>(params, 'prompt_template_ids', (v) => (form.prompt_template_ids = Array.isArray(v) ? [...v] : []))
  if (!('prompt_template_ids' in params)) {
    pickKnown<number>(params, 'prompt_template_id', (v) => {
      if (v) form.prompt_template_ids = [v]
    })
  }
  pickKnown<string>(params, 'prompt_strategy', (v) => (form.prompt_strategy = v as BulkCreateReq['prompt_strategy']))
  pickKnown<number>(params, 'conversion_goal_id', (v) => (form.conversion_goal_id = v || undefined))
  pickKnown<number>(params, 'category_id', (v) => (form.category_id = v || undefined))
  pickKnown<boolean>(params, 'use_rag', (v) => (form.use_rag = !!v))
  pickKnown<string>(params, 'kb_mode', (v) => (knowledgeMode.value = v === 'manual' ? 'manual' : 'auto'))
  pickKnown<number[]>(params, 'knowledge_item_ids', (v) => (form.knowledge_item_ids = Array.isArray(v) ? [...v] : []))
  pickKnown<boolean>(params, 'include_contact_info', (v) => (form.include_contact_info = !!v))
  pickKnown<boolean>(params, 'generate_summary', (v) => (form.generate_summary = !!v))
  pickKnown<number[]>(params, 'sensitive_template_ids', (v) => (sensitiveTemplateIds.value = Array.isArray(v) ? [...v] : []))
  pickKnown<number>(params, 'word_count', (v) => (wordCount.value = v))
  pickKnown<boolean>(params, 'auto_cover', (v) => (form.auto_cover = !!v))
  pickKnown<'ai' | 'gallery'>(params, 'cover_image_source', (v) => (form.cover_image_source = v))
  pickKnown<number>(params, 'cover_gallery_category_id', (v) => (form.cover_gallery_category_id = v))
  pickKnown<boolean>(params, 'auto_inline', (v) => (form.auto_inline = !!v))
  pickKnown<'ai' | 'gallery'>(params, 'inline_image_source', (v) => (form.inline_image_source = v))
  pickKnown<number>(params, 'inline_gallery_category_id', (v) => (form.inline_gallery_category_id = v))
  pickKnown<boolean>(params, 'add_time_label', (v) => (form.add_time_label = !!v))
  pickKnown<boolean>(params, 'optimize_title', (v) => (form.optimize_title = !!v))
  pickKnown<boolean>(params, 'include_brand_in_title', (v) => (form.include_brand_in_title = !!v))
  pickKnown<boolean>(params, 'analyze_target_customer', (v) => (form.analyze_target_customer = !!v))
}

function onRuleTemplateChange(id?: number) {
  if (!id) return
  const t = ruleTemplates.value.find((r) => r.id === id)
  if (!t) return
  applyRuleParams(t.params || {})
  message.success(`已套用规则模板「${t.name}」,后面几步的参数已按模板回填`)
}

// 文案展示:当前年月 + 估算优化耗时(按每批 20 条、单批约 3-5 秒推算)
const batchOptYearMonth = computed(() => {
  const d = new Date()
  return `${d.getFullYear()}年${d.getMonth() + 1}月`
})
const estimateOptDuration = computed(() => {
  const total = form.total_count || 0
  if (total <= 0) return '约几秒'
  const batches = Math.ceil(total / 20)
  const lo = batches * 3
  const hi = batches * 5
  if (hi <= 60) return `约 ${lo}-${hi} 秒`
  return `约 ${Math.ceil(lo / 60)}-${Math.ceil(hi / 60)} 分钟`
})

const tabs = [
  { key: 'basic', title: '1. 基础信息', subtitle: '任务名称' },
  { key: 'content', title: '2. 内容矩阵', subtitle: '关键词 / 提示词 / 转化目标' },
  { key: 'article', title: '3. 文章配置', subtitle: '分类 / RAG / 配图' },
] as const
const tabIndex = ref(0)
const currentTabKey = computed(() => tabs[tabIndex.value].key)

function onStepChange(i: number) {
  if (validateUpTo(i - 1)) {
    tabIndex.value = i
  }
}
function goNext() {
  if (!validateUpTo(tabIndex.value)) return
  if (tabIndex.value < tabs.length - 1) tabIndex.value++
}
function goPrev() {
  if (tabIndex.value > 0) tabIndex.value--
}

function validateUpTo(targetIdx: number): boolean {
  if (targetIdx < 0) return true
  if (targetIdx >= 0 && !form.name?.trim()) {
    message.warning('请先填写任务名称')
    tabIndex.value = 0
    return false
  }
  if (targetIdx >= 1) {
    if (!form.keyword_group_ids.length) {
      message.warning('请至少选 1 组关键词矩阵')
      tabIndex.value = 1
      return false
    }
    if (!form.prompt_template_ids.length) {
      message.warning('请至少选 1 个提示词模板')
      tabIndex.value = 1
      return false
    }
    if (!form.total_count || form.total_count <= 0) {
      message.warning('请填写本批文章总数')
      tabIndex.value = 1
      return false
    }
    // 转化目标可选:不选则全批文章结尾不带转化引导(后端已对空目标安全降级)。
  }
  return true
}

const estimateText = computed(() => {
  if (!form.total_count) return ''
  const parts = [`预计入队 ${form.total_count} 篇文章`, '后台异步执行']
  // 生图额度提示仅在「AI 生成」来源下才成立(图库选图不耗额度;未开通生图的企业恒为图库)。
  if (form.auto_inline && form.inline_image_source === 'ai') {
    parts.push(`正文插图约多消耗 ${form.total_count * 2}~${form.total_count * 4} 次生图额度`)
  }
  if (form.optimize_for_llm) {
    parts.push(`二次优化额外消耗 ${form.total_count} 个文章生成单位`)
  }
  return parts.join(' · ')
})

function openCreate() {
  form.name = ''
  form.keyword_group_ids = []
  form.total_count = 10
  form.keyword_group_strategy = 'random'
  form.prompt_template_ids = []
  form.prompt_strategy = 'random'
  form.use_rag = false
  form.conversion_goal_id = undefined
  form.category_id = undefined
  form.auto_cover = true
  form.auto_inline = false
  form.cover_image_source = 'gallery' // 封面/插图均默认图库选图(智能优先+随机回落;免每次手动切、省生图额度)
  form.cover_gallery_category_id = 0
  form.inline_image_source = 'gallery'
  form.inline_gallery_category_id = 0
  form.auto_publish = false
  msChannelOn.value = true
  msProviderId.value = mediaProviders.value[0]?.id || 0
  msModelId.value = 1
  msResourceIds.value = []
  msPriceType.value = 0
  msStrategy.value = 'all'
  msPickCount.value = 1
  smChannelOn.value = false
  smAccountIds.value = []
  smExecutionChannel.value = defaultExecutionChannel(onlinePublishEnabled.value, 'online')
  smDeclareAI.value = false
  form.add_time_label = true
  form.optimize_title = true
  form.include_brand_in_title = false
  form.analyze_target_customer = true
  form.knowledge_item_ids = []
  form.include_contact_info = false
  form.generate_summary = false
  form.optimize_for_llm = false
  sensitiveTemplateIds.value = []
  selectedRuleId.value = undefined
  // 生成字数:重新拉取该租户上次输入作为本次默认。
  wordCount.value = loadLastWordCount(auth.user?.tenant_id)
  knowledgeMode.value = 'auto'
  // 复位知识库分类筛选并拉回全量候选,避免上次筛选残留。
  knowledgeCatFilter.value = undefined
  reloadKnowledgeOpts()
  tabIndex.value = 0
  createOpen.value = true
}

async function onSubmit() {
  if (!validateUpTo(tabs.length - 1)) return
  // 自动发布开启则至少要配置一个有效渠道,否则任务建出来也无处可发。
  // 自定义站点是与媒体广场/自媒体平级的合法渠道:旧校验漏了它,导致「只发自定义站点」被误拦。
  if (form.auto_publish) {
    const msOK = msChannelOn.value && msResourceIds.value.length > 0
    const smOK = selfmediaEnabled.value && smChannelOn.value && smAccountIds.value.length > 0
    const csOK = customSiteEnabled.value && csChannelOn.value && csSiteIds.value.length > 0
    if (!msOK && !smOK && !csOK) {
      message.warning('开启自动发布后,请至少配置一个发布渠道(媒体广场媒体 / 自媒体账号 / 自定义站点)')
      return
    }
    if (msChannelOn.value && msResourceIds.value.length === 0 && !smOK && !csOK) {
      message.warning('已勾选媒体广场但未选媒体,请选择媒体或改用自媒体账号 / 自定义站点')
      return
    }
    if (msChannelOn.value && msProviderId.value <= 0) {
      message.warning('已勾选媒体广场但未选择媒体平台')
      return
    }
  }
  submitting.value = true
  try {
    // 知识库:仅在「启用 RAG + manual + 已选」时传选中 id 数组;否则传 [](等价自动检索全部)。
    // 带 use_rag 守卫与单篇生成入口口径对齐:避免「关了 RAG 却残留下发 id 数组」的不一致(后端 use_rag=false 时本就不消费)。
    // 记住该租户本次输入的字数。
    saveLastWordCount(auth.user?.tenant_id, wordCount.value)
    const payload: BulkCreateReq = {
      ...form,
      // 敏感话术模板:全批统一生效(后端入队前展开成词表快照)
      sensitive_template_ids: sensitiveTemplateIds.value.length ? sensitiveTemplateIds.value.slice() : undefined,
      // 生成字数:手动输入的单一目标字数转成字符串(空=用后端默认 1500-2000)
      word_count_range: wordCountToApi(wordCount.value),
      knowledge_item_ids:
        form.use_rag && knowledgeMode.value === 'manual' && (form.knowledge_item_ids?.length ?? 0) > 0
          ? form.knowledge_item_ids
          : [],
      // 自动发布配置:开启时打包媒体广场投放参数,关闭则为 undefined(后端不建出箱)。
      publish_config: buildPublishConfig(),
    }
    const { data } = await batchTasksApi.bulkCreate(payload)
    message.success(`已提交,后台开始生成 ${data.enqueued} 篇`)
    createOpen.value = false
    reload()
  } catch (e: unknown) {
    if (isInsufficientCreditsError(e)) return
    const data = (e as { response?: { data?: { error?: string; issues?: BatchInputIssue[] } } })?.response?.data
    if (data?.issues?.length) {
      notification.error({
        message: '批量生成配置未通过',
        description: data.issues.map((issue) => issue.message).join('；'),
        placement: 'topRight',
        duration: 8,
      })
      return
    }
    const msg = data?.error
      || (e as Error)?.message
      || '提交失败'
    message.error(msg)
  } finally {
    submitting.value = false
  }
}

async function onCancel(r: BatchTask) {
  try {
    await batchTasksApi.cancel(r.id)
    message.success('已请求取消')
    reload()
  } catch (e) {
    message.error((e as Error).message || '取消失败')
  }
}

// 轻量轮询:有任意 pending/running 任务时 8s 刷新一次;全部终态则停掉
let pollTimer: ReturnType<typeof setInterval> | null = null
function startPolling() {
  if (pollTimer) return
  pollTimer = setInterval(() => {
    // 生成中,或自动发布出箱里还有待发的(对账 loop 仍在投放),都继续刷新让发布状态实时更新。
    const hasActive = rows.value.some(
      (r) =>
        r.status === 'pending' ||
        r.status === 'running' ||
        (r.auto_publish === 1 && (r.publish_summary?.pending ?? 0) > 0),
    )
    if (hasActive) reload()
  }, 8000)
}
function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

// ── 自动发布明细弹窗 ──
const detailOpen = ref(false)
const detailLoading = ref(false)
const detailItems = ref<PublishDetailItem[]>([])
// 明细弹窗客户端分页:单批可达 1000 篇文章(每篇还嵌套若干媒体投放行),全量渲染会把弹窗撑到极长且卡顿。
// 明细是单任务内一次性返回的数据,无需服务端分页,直接对已加载的 detailItems 切页。
const DETAIL_PAGE_SIZE = 20
const detailPage = ref(1)
const detailPageItems = computed(() =>
  detailItems.value.slice((detailPage.value - 1) * DETAIL_PAGE_SIZE, detailPage.value * DETAIL_PAGE_SIZE),
)
async function openPublishDetail(record: BatchTask) {
  detailOpen.value = true
  detailLoading.value = true
  detailItems.value = []
  detailPage.value = 1
  try {
    const { data } = await batchTasksApi.publishDetail(record.id)
    detailItems.value = data.items || []
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '加载明细失败')
  } finally {
    detailLoading.value = false
  }
}
function intentColor(s: string) {
  return ({ pending: 'blue', placed: 'green', skipped: 'orange', failed: 'red' } as Record<string, string>)[s] || 'default'
}
function intentLabel(s: string) {
  return ({ pending: '待发', placed: '已投放', skipped: '已跳过', failed: '失败' } as Record<string, string>)[s] || s
}
// 媒体广场订单状态(publish.Record):综合 status + review_status 给一个可读标签。
function orderLabel(p: PublishRecord) {
  if (p.review_status === 'pending') return '待审核'
  if (p.review_status === 'rejected') return '审核驳回'
  if (p.status === 'success') return '已发布'
  if (p.status === 'failed') return '投放失败'
  if (p.status === 'running') return '投放中'
  return '待投放'
}
function orderColor(p: PublishRecord) {
  if (p.review_status === 'rejected' || p.status === 'failed') return 'red'
  if (p.status === 'success') return 'green'
  if (p.review_status === 'pending' || p.status === 'running') return 'blue'
  return 'default'
}
function mediaName(p: PublishRecord): string {
  const ex = p.extra
  if (ex && typeof ex === 'object') {
    const name = (ex as Record<string, unknown>).resource_name
    if (typeof name === 'string' && name) return name
  }
  return '媒体 #' + p.id
}
// 只允许 http(s) 链接,杜绝 javascript: 等危险协议。
function safeUrl(url?: string): string {
  if (!url) return ''
  return /^https?:\/\//i.test(url) ? url : ''
}

// 图库分类(供「配图来源=图库选图」选择)。含默认分类虚拟桶。
const imageCategories = ref<ImageCategory[]>([])
async function loadImageCategories() {
  try {
    const { data } = await galleryApi.listCategories()
    imageCategories.value = data.items
  } catch {
    // 静默,不影响批量生成
  }
}

// ── 自动发布:媒体广场 / 自媒体账号 双通道配置(form.auto_publish 总开关 + 各通道复选) ──
const msChannelOn = ref(true) // 媒体广场通道,保持旧默认(开总开关即配媒体)
const msProviderId = ref(0)
const mediaProviders = ref<MediaProvider[]>([])
const msModelId = ref<number>(1)
const msResourceIds = ref<number[]>([])
const msPriceType = ref(0)
const msPriceTypes = computed(() => modelType(msModelId.value)?.priceTypes || [])
// 一次性批量无定时轮转语义,只提供 all(全投)/ random(每篇随机 N)两种。
const msStrategy = ref<'all' | 'random'>('all')
const msPickCount = ref(1)
const msMaxPick = computed(() => Math.max(msResourceIds.value.length, 1))
watch([msMaxPick, msStrategy], () => {
  if (msPickCount.value > msMaxPick.value) msPickCount.value = msMaxPick.value
  if (msPickCount.value < 1) msPickCount.value = 1
})

function onMSProviderChange() {
  msResourceIds.value = []
}

async function loadMediaProviders() {
  try {
    const { data } = await mediaSquareApi.listProviders()
    mediaProviders.value = data.items || []
    if (!mediaProviders.value.some((p) => p.id === msProviderId.value)) {
      msProviderId.value = mediaProviders.value[0]?.id || 0
    }
  } catch {
    mediaProviders.value = []
  }
}
// 自媒体通道:仅开通了自媒体发文的企业可见(隐藏式门控,与其它入口一致)。
const selfmediaEnabled = computed(() => auth.tenant?.selfmedia_enabled === 1)
const onlinePublishEnabled = ref(true)
const onlinePublishDisabledReason = ref('')
const smChannelOn = ref(false)
const smAccountIds = ref<number[]>([])
const smExecutionChannel = ref<ExecutionChannel>('online')
// 「内容由 AI 生成」声明:客户自选(默认关),随批量任务 selfmedia 配置下发,后端 Dispatch 透传给各平台发文器。
const smDeclareAI = ref(false)

async function loadSelfMediaPolicy() {
  if (!selfmediaEnabled.value) return
  try {
    const { data } = await selfMediaApi.listPlatforms()
    const policy = resolveOnlinePublishPolicy(data)
    onlinePublishEnabled.value = policy.onlinePublishEnabled
    onlinePublishDisabledReason.value = policy.onlinePublishDisabledReason
    if (!policy.onlinePublishEnabled) {
      smExecutionChannel.value = 'desktop'
    }
  } catch (e) {
    console.error('[batch] load selfmedia policy failed', e)
  }
}

// 自定义站点通道(迁移0169;仅开通的企业可见可配)。
const customSiteEnabled = computed(() => auth.tenant?.custom_site_enabled === 1)
const csChannelOn = ref(false)
const csSiteIds = ref<number[]>([])

// buildPublishConfig 把多通道配置打包成后端期望的结构(batchpublish.Config:
// 媒体广场字段平铺 + selfmedia / custom_sites 子对象)。未勾的通道按未启用打包。
function buildPublishConfig(): BatchPublishConfig | undefined {
  if (!form.auto_publish) return undefined
  const msOn = msChannelOn.value && msResourceIds.value.length > 0
  const smOn = selfmediaEnabled.value && smChannelOn.value && smAccountIds.value.length > 0
  const csOn = customSiteEnabled.value && csChannelOn.value && csSiteIds.value.length > 0
  const smChannel: ExecutionChannel | undefined = smOn
    ? defaultExecutionChannel(onlinePublishEnabled.value, smExecutionChannel.value)
    : undefined
  return {
    enabled: msOn,
    provider_id: msProviderId.value,
    model_id: msModelId.value,
    resource_ids: msOn ? msResourceIds.value : [],
    price_type: msOn && msPriceTypes.value.length ? msPriceType.value : undefined,
    strategy: msStrategy.value,
    pick_count: msStrategy.value === 'all'
      ? undefined
      : Math.min(Math.max(msPickCount.value, 1), msResourceIds.value.length || 1),
    selfmedia: smOn
      ? {
          enabled: true,
          account_ids: smAccountIds.value,
          execution_channel: smChannel,
          declare_ai_generated: smDeclareAI.value,
        }
      : undefined,
    selfmedia_execution_channel: smChannel,
    custom_sites: csOn ? { enabled: true, site_ids: csSiteIds.value } : undefined,
  }
}

onMounted(async () => {
  await Promise.all([loadDicts(), reload(), loadImageCategories(), loadSensitiveTemplates(), loadRuleTemplates(), loadMediaProviders(), loadGenerationCapabilities(), loadSelfMediaPolicy()])
  startPolling()
})
onBeforeUnmount(() => stopPolling())
</script>

<style scoped>
/* 文章规则模板选择条:下拉占满剩余宽度 + 存为模板按钮 */
.rule-bar {
  display: flex;
  gap: 8px;
  align-items: center;
}
.progress-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 165px;
}
.action-cell :deep(.ant-btn-link) {
  padding-inline: 4px;
}
.progress-meta {
  font-size: 11px;
  color: var(--g-text-4);
}
.progress-meta strong {
  color: var(--g-text-1);
  font-weight: 600;
  margin: 0 2px;
}
.pub-channel {
  margin-top: 12px;
  padding: 12px 14px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-bg-2, #fafbfc);
}
.pub-channel__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.pub-channel__hint {
  font-size: 12px;
  color: var(--g-text-4, #8c8c8c);
}
.hint {
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: 4px;
}
.hint--warn {
  color: #d97706;
  font-weight: 500;
}

.batch-modal :deep(.ant-modal-body) {
  padding-top: 12px;
}
.modal-steps {
  margin: 4px 4px 18px;
}
.modal-steps :deep(.ant-steps-item-title) {
  font-size: 13px;
}
.modal-steps :deep(.ant-steps-item-description) {
  font-size: 11px;
  color: var(--g-text-4);
}
.tab-body {
  min-height: 320px;
}
.modal-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  width: 100%;
}

.section-block {
  margin-top: 4px;
  padding: 14px 16px 12px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 8px;
  background: var(--g-bg-subtle, #fafbfc);
}
.section-block__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.section-block__title {
  display: inline-flex;
  align-items: center;
  font-size: 14px;
  font-weight: 600;
  color: var(--g-text-1, #1f1f1f);
  gap: 6px;
}
.section-block__icon {
  font-size: 18px;
  color: var(--g-primary, #535bf2);
}
.section-block__desc {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-4, #8c8c8c);
  line-height: 1.6;
}

.title-opt-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.title-opt-row__label {
  font-size: 13px;
  color: var(--g-text-1, #1f1f1f);
  font-weight: 500;
}

.secondary-opt-group {
  margin: 4px 0 8px;
  padding: 14px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 10px;
  background: var(--g-bg-subtle, #fafbfc);
}
.secondary-opt-group__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}
.secondary-opt-group__title {
  color: var(--g-text-1, #1f1f1f);
  font-size: 14px;
  font-weight: 700;
}
.secondary-opt-group__subtitle {
  margin-top: 2px;
  color: var(--g-text-4, #8c8c8c);
  font-size: 12px;
}
.secondary-opt-card {
  padding: 12px 14px;
  border: 1px solid transparent;
  border-left-width: 4px;
  border-radius: 8px;
}
.secondary-opt-card + .secondary-opt-card {
  margin-top: 10px;
}
.secondary-opt-card--title {
  border-color: #bfdbfe;
  border-left-color: #2563eb;
  background: linear-gradient(135deg, #eff6ff 0%, #f8fbff 100%);
}
.secondary-opt-card--article {
  border-color: #ddd6fe;
  border-left-color: #7c3aed;
  background: linear-gradient(135deg, #faf5ff 0%, #f5f3ff 58%, #fff7ed 100%);
  box-shadow: 0 4px 14px rgb(124 58 237 / 8%);
}
.secondary-opt-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.secondary-opt-card__name {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  color: var(--g-text-1, #1f1f1f);
  font-size: 13px;
  font-weight: 650;
}
.secondary-opt-card__type {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
}
.secondary-opt-card__type--title {
  color: #1d4ed8;
  background: #dbeafe;
}
.secondary-opt-card__type--article {
  color: #6d28d9;
  background: #ede9fe;
}
.feature-new-badge {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: 999px;
  color: #fff;
  background: linear-gradient(135deg, #f97316, #ec4899 55%, #7c3aed);
  box-shadow: 0 2px 8px rgb(236 72 153 / 24%);
  font-size: 10px;
  font-weight: 800;
  letter-spacing: 0.04em;
}
.secondary-opt-card__desc {
  margin-top: 7px;
  color: #475569;
  font-size: 12px;
  line-height: 1.65;
}
.secondary-opt-card__desc--article {
  color: #6b21a8;
}

/* 发布列 + 明细弹窗 */
.publish-cell { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.publish-cell__detail { font-size: 12px; cursor: pointer; white-space: nowrap; }
.pub-detail { padding: 10px 0; border-bottom: 1px solid var(--g-border-light, #eee); }
.pub-detail:last-child { border-bottom: none; }
.pub-detail__head { display: flex; align-items: center; gap: 8px; }
.pub-detail__title {
  font-size: 13px; font-weight: 600; color: var(--g-text-1, #1f1f1f);
  flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.pub-detail__err { font-size: 12px; color: var(--g-danger, #ef4444); margin-top: 4px; }
.pub-detail__hint { font-size: 12px; color: var(--g-text-3, #94a3b8); margin-top: 4px; }
.pub-detail__media { margin-top: 6px; display: flex; flex-direction: column; gap: 4px; }
.pub-detail__media-row { display: flex; align-items: center; gap: 8px; font-size: 12px; flex-wrap: wrap; }
.pub-detail__media-name { color: var(--g-text-2, #4b5563); min-width: 120px; }
.pub-detail__media-err { color: var(--g-danger, #ef4444); }
@media (max-width: 768px) {
  .modal-steps { overflow-x: auto; padding-bottom: 4px; }
  .modal-steps :deep(.ant-steps) { min-width: 620px; }
  .tab-body { min-height: 260px; }
}
@media (max-width: 480px) {
  .rule-bar { align-items: stretch; flex-direction: column; }
  .modal-footer { align-items: stretch; flex-direction: column-reverse; }
  .modal-footer :deep(.ant-space) { width: 100%; flex-wrap: wrap; }
  .section-block { padding: 12px; }
  .section-block__head { align-items: flex-start; flex-direction: column; }
}
</style>
