<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="04 内容发布"
      title="自动发布"
      subtitle="把『生成文章 + 多平台发布』串成预设任务,提交平台审核后可自动运行"
    />

    <a-card>
      <div class="flex-between mb-3">
        <a-space>
          <span class="text-gray-400 text-xs">
            说明:模板修改后会重置为待审核;通过后才能启用执行
          </span>
        </a-space>
        <a-button type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建模板
        </a-button>
      </div>

      <BatchDeleteBar
        v-model="selectedRowKeys"
        :loading="bulkDeleting"
        :disabled="bulkBusy && !bulkDeleting"
        @confirm="onBulkDelete"
      >
        <a-popconfirm
          :title="`确认批量启用选中的 ${selectedRowKeys.length} 个模板？未审核或已驳回的模板将自动跳过`"
          :disabled="bulkBusy"
          ok-text="确认启用"
          cancel-text="取消"
          @confirm="onBulkSetEnabled(1)"
        >
          <a-button type="primary" :loading="bulkEnabling" :disabled="bulkBusy && !bulkEnabling">
            批量启用
          </a-button>
        </a-popconfirm>
        <a-popconfirm
          :title="`确认批量停用选中的 ${selectedRowKeys.length} 个模板？`"
          :disabled="bulkBusy"
          ok-text="确认停用"
          cancel-text="取消"
          @confirm="onBulkSetEnabled(0)"
        >
          <a-button :loading="bulkDisabling" :disabled="bulkBusy && !bulkDisabling">
            批量停用
          </a-button>
        </a-popconfirm>
        <a-popconfirm
          :title="`确认立即执行选中的 ${selectedRowKeys.length} 个模板？合规模板将按企业队列依次在后台执行，未审核或本分钟已在执行的模板将自动跳过`"
          :disabled="bulkBusy"
          ok-text="确认执行"
          cancel-text="取消"
          @confirm="onBulkTrigger"
        >
          <a-button type="primary" ghost :loading="bulkTriggering" :disabled="bulkBusy && !bulkTriggering">
            批量执行
          </a-button>
        </a-popconfirm>
      </BatchDeleteBar>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="{
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
        }"
        :pagination="{ current: page, pageSize: PAGE_SIZE, total, showSizeChanger: false }"
        @change="onTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'review'">
            <a-tag :color="reviewColor(record.review_status)">{{ reviewLabel(record.review_status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'mode'">
            <a-tag color="blue">自动发布</a-tag>
            <a-tag v-if="record.schedule_cron" color="cyan">cron</a-tag>
          </template>
          <template v-else-if="column.key === 'last_run'">
            <!-- 最近一次「尝试」时间(无论成败)优先于「成功」时间:失败也算跑过,不再显示"未运行"骗人。 -->
            <div v-if="record.last_attempt_at || record.last_run_at">
              <span>{{ fmtRunTime(record.last_attempt_at || record.last_run_at!) }}</span>
              <a-tooltip v-if="record.last_error" :title="record.last_error">
                <a-tag color="red" class="ml-1" style="cursor: help">失败</a-tag>
              </a-tooltip>
            </div>
            <span v-else class="text-gray-400 text-xs">未运行</span>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch
              :checked="record.enabled === 1"
              :disabled="record.review_status !== 'approved'"
              @change="(c: boolean) => onToggle(record, c)"
            />
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space>
              <a-button
                type="link"
                :disabled="record.review_status !== 'approved'"
                :loading="triggeringId === record.id"
                @click="onTrigger(record)"
              >执行</a-button>
              <a-button type="link" @click="onRuns(record)">历史</a-button>
              <a-button type="link" @click="onArtifacts(record)">产物</a-button>
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <!-- ── 多标签页弹窗:把"长表单"拆成 5 步,按真实输入流程引导 ── -->
    <a-modal
      v-model:open="editorOpen"
      :title="editing.id ? '编辑自动任务模板' : '新建自动任务模板'"
      width="900px"
      :confirm-loading="saving"
      :mask-closable="false"
      @ok="onSave"
      class="automation-modal"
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
            message="基础信息"
            description="模板名称用于在列表里辨认这套自动任务;『说明』可写本任务的运行节奏与目标,便于平台审核与组内复盘。"
          />
          <a-form-item label="模板名称" required>
            <a-input v-model:value="editing.name" placeholder="例如:每日 4 篇 · 多平台投放" />
          </a-form-item>
          <a-form-item label="说明">
            <a-textarea v-model:value="editing.description" :rows="3" placeholder="说明本任务的运行节奏与目标(可选)" />
          </a-form-item>
          <!-- 文章规则模板:一键回填后续各步生成参数(在单篇/批量生成页可把配置存为模板) -->
          <a-form-item label="文章规则模板(可选)">
            <a-select
              v-model:value="selectedRuleId"
              placeholder="选择规则模板,一键回填后面几步的生成参数"
              :options="ruleOptions"
              :loading="rulesLoading"
              allow-clear
              style="width: 100%"
              @change="onRuleTemplateChange"
            />
            <div class="hint">
              选择后自动回填矩阵/提示词/知识库/配图/字数等参数(仍可逐步微调)。模板在「AI 生成文章 / 批量生成文章」页配置好后「存为规则模板」;管理入口:备语料 → 文章规则模板。
            </div>
          </a-form-item>
        </a-form>

        <!-- Tab 2: 内容矩阵 ───────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'content'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="决定每次跑问什么、怎么写、结尾联系谁"
            description="关键词矩阵 = 决定文章选题;提示词模板 = 正文结构与表达方式;最终标题 = 正文完成后自动反推;转化目标 = 结尾必须原样引用的联系结果。多选时按分发策略每次只挑其中一个,降低同源内容批量识别风险。"
          />
          <a-row :gutter="16">
            <a-col :span="14">
              <a-form-item label="关键词矩阵(多选,提问词)" required tooltip="每次执行按下方策略挑一组,作为给 AI 的提问词">
                <MultiSelectWithAll
                  v-model:value="editing.keyword_group_ids"
                  :options="groupOpts"
                  placeholder="选择 1 个或多个关键词矩阵"
                  allow-clear
                />
                <div class="hint">至少选一组;选多组时下方策略生效,模板每次跑只用其中一组。</div>
              </a-form-item>
            </a-col>
            <a-col :span="10">
              <a-form-item label="关键词矩阵分发策略">
                <a-radio-group v-model:value="editing.keyword_group_strategy">
                  <a-radio-button value="random">随机</a-radio-button>
                  <a-radio-button value="round_robin">轮流</a-radio-button>
                  <a-radio-button value="first">总是第一个</a-radio-button>
                </a-radio-group>
                <div class="hint">每次只激活其中一组矩阵,降低同源内容批量识别风险。</div>
              </a-form-item>
            </a-col>

            <a-col :span="14">
              <a-form-item label="提示词模板(多选,正文结构与表达方式)" required>
                <MultiSelectWithAll
                  v-model:value="editing.prompt_template_ids"
                  :options="promptOpts"
                  placeholder="可叠加多个提示词模板"
                />
                <a-alert v-if="(editing.prompt_template_ids || []).some((id: number) => !promptOpts.some((opt) => opt.value === id))" type="warning" show-icon message="部分旧提示词已删除或不可用，请重新选择后保存。" class="mt-2" />
              </a-form-item>
            </a-col>
            <a-col :span="10">
              <a-form-item label="提示词分发策略">
                <a-radio-group v-model:value="editing.prompt_strategy">
                  <a-radio-button value="random">随机</a-radio-button>
                  <a-radio-button value="round_robin">轮流</a-radio-button>
                  <a-radio-button value="first">总是第一个</a-radio-button>
                </a-radio-group>
                <div class="hint">每次执行只用一个,降低风控嫌疑。</div>
              </a-form-item>
            </a-col>

            <a-col :span="24">
              <a-form-item
                label="转化目标(可空,文章结尾的联系结果)"
                tooltip="文章结尾必须原样引用所选目标的『联系结果』;只列出已填联系结果的目标"
              >
                <MultiSelectWithAll
                  v-model:value="editing.conversion_goal_ids"
                  :options="goalOpts"
                  placeholder="选择 1 个或多个有联系结果的转化目标"
                />
                <div v-if="goalOpts.length === 0" class="hint hint--warn">
                  当前没有可用的转化目标(没填『联系结果』的不显示)。请先去『转化目标』补全。
                </div>
              </a-form-item>
            </a-col>
          </a-row>
        </a-form>

        <!-- Tab 3: 文章配置 ───────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'article'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="文章成品形态"
            :description="imageGenEnabled
              ? '决定 AI 是否额外为文章生成封面图、是否在正文中插入配图;两项独立开关,默认关闭以节省生图额度。'
              : '决定是否为文章自动配封面图、是否在正文中插入配图(从图库分类智能选图);两项独立开关,默认关闭。'"
          />
          <a-row :gutter="16">
            <a-col :span="12">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-image-outline section-block__icon" />
                    <span>自动配封面图</span>
                  </div>
                  <a-switch
                    :checked="editing.auto_cover === 1"
                    @change="(c: boolean) => editing.auto_cover = c ? 1 : 0"
                  />
                </div>
                <div class="section-block__desc">
                  每次任务跑完异步触发配图(下载、智能压缩、入图库,与手动上传一致)。默认关闭以节省额度。
                </div>
                <ImageSourcePicker
                  v-if="editing.auto_cover === 1"
                  v-model:source="editing.cover_image_source"
                  v-model:categoryId="editing.cover_gallery_category_id"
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
                  <a-switch
                    :checked="editing.auto_inline_images === 1"
                    @change="(c: boolean) => editing.auto_inline_images = c ? 1 : 0"
                  />
                </div>
                <div class="section-block__desc">
                  在合适段落插入 2-4 张配图占位符,后端异步配图并替换。
                  <span v-if="imageGenEnabled" class="hint--warn">选「AI 生成」时单篇约多消耗 2-4 次生图额度;选「图库选图」不耗额度。默认关闭。</span>
                </div>
                <ImageSourcePicker
                  v-if="editing.auto_inline_images === 1"
                  v-model:source="editing.inline_image_source"
                  v-model:categoryId="editing.inline_gallery_category_id"
                  :categories="imageCategories"
                />
              </div>
            </a-col>

            <!-- 生成选项:知识库引用 / 联系方式 / 生成字数(持久化在模板上,每次跑都生效) -->
            <a-col :span="24">
              <a-form-item label="引用知识库">
                <a-radio-group v-model:value="kbMode">
                  <a-radio value="auto">自动(检索全部知识库)</a-radio>
                  <a-radio value="manual">手动选择</a-radio>
                </a-radio-group>
                <div v-if="kbMode === 'manual'" class="mt-2" style="display: flex; gap: 8px">
                  <a-select
                    v-model:value="kbCatFilter"
                    allow-clear
                    placeholder="先按分类筛选(可选,留空=全部分类)"
                    :options="kbCatOpts"
                    style="flex: 1"
                    @change="reloadKbOpts"
                  />
                  <a-button :disabled="!kbOpts.length" @click="selectAllKbInCategory">全选本分类</a-button>
                </div>
                <a-select
                  v-if="kbMode === 'manual'"
                  v-model:value="kbSelectedIds"
                  mode="multiple"
                  allow-clear
                  placeholder="选择要引用的知识库"
                  :options="kbOpts"
                  :filter-option="filterByLabel"
                  class="mt-2"
                  style="width:100%"
                />
                <div class="hint">不选或选自动时,默认检索全部知识库;手动选择时只引用所选知识库。可先选「分类」缩小候选范围。</div>
              </a-form-item>
            </a-col>

            <a-col :span="12">
              <a-form-item label="文章带联系方式">
                <a-switch v-model:checked="includeContactInfo" />
                <div class="hint">关闭后文章不会出现电话/微信/二维码/网址等联系方式;即使知识库或资料里有也会被忽略。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="AI 生成摘要">
                <a-switch v-model:checked="generateSummary" />
                <div class="hint">开启后每篇正文完成时自动概括一段摘要(用于对外分发导语);关闭则摘要留空。</div>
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
                <div class="hint">每次自动运行都生效:所选模板里的词绝不出现在文章中;模板词条后续修改对本任务即时生效。管理入口:备语料 → 敏感话术模板。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="生成字数">
                <a-input-number
                  v-model:value="wordCountTarget"
                  :min="MIN_WORD_COUNT"
                  :max="MAX_WORD_COUNT"
                  :step="100"
                  :precision="0"
                  style="width:100%"
                  placeholder="目标字数,如 1800"
                />
                <div class="hint">每篇文章的目标字数({{ MIN_WORD_COUNT }}–{{ MAX_WORD_COUNT }} 字),系统按 ±10% 区间约束。</div>
                <div v-if="longArticleHint" class="hint" style="color: var(--g-warning, #d4860b)">{{ longArticleHint }}</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="面向客户二次分析">
                <a-switch
                  :checked="editing.analyze_target_customer === 1"
                  @change="(c: boolean) => editing.analyze_target_customer = c ? 1 : 0"
                />
                <div class="hint">开启后每次跑先对所选矩阵的面向客户做细分行业分析,再据此生成更贴合的文章(多一次 AI 调用);需矩阵设了面向客户才生效。</div>
              </a-form-item>
            </a-col>
          </a-row>
          <a-row :gutter="24">
            <a-col :span="12">
              <a-form-item label="标题时间标签">
                <a-switch
                  :checked="editing.title_add_time_label === 1"
                  @change="(c: boolean) => editing.title_add_time_label = c ? 1 : 0"
                />
                <div class="hint">开启后正文反推的最终标题会自动包含「YYYY年M月」时间标签;默认开启,与单篇/批量生成一致。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="标题二次优化">
                <a-switch
                  :checked="editing.title_optimize === 1"
                  @change="(c: boolean) => editing.title_optimize = c ? 1 : 0"
                />
                <div class="hint">开启后先生成 SEO / GEO 工作标题供正文把握方向,最终标题仍以实际正文为准;默认开启。</div>
              </a-form-item>
            </a-col>
          </a-row>
          <a-row :gutter="24">
            <a-col :span="12">
              <a-form-item label="标题带品牌词">
                <a-switch
                  :checked="editing.include_brand_in_title === 1"
                  @change="(c: boolean) => editing.include_brand_in_title = c ? 1 : 0"
                />
                <div class="hint">开启后允许最终标题在贴合正文时自然嵌入企业品牌名。关闭时不新增品牌名；若关键词本身带品牌,仍会原样保留。</div>
              </a-form-item>
            </a-col>
          </a-row>
        </a-form>

        <!-- Tab 4: 发布渠道 ───────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'publish'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="选择文章往哪里发"
            description="媒体广场=外部付费投放(模板审核通过后,后续投放免单条审核);自媒体账号=发企业自己登录的自媒体账号(免审核、不扣费)。两者可同时启用。"
          />
          <a-row :gutter="16">
            <a-col :span="24">
              <a-form-item label="发布方式(可同时启用)">
                <a-checkbox-group v-model:value="publishChannels">
                  <a-checkbox v-if="showLegacyOwnPublish" value="own">自有平台账号</a-checkbox>
                  <a-checkbox value="media_square">媒体广场</a-checkbox>
                  <a-checkbox v-if="selfmediaEnabled" value="selfmedia">自媒体账号</a-checkbox>
                  <a-checkbox v-if="customSiteEnabled" value="custom_site">网站发布</a-checkbox>
                </a-checkbox-group>
              </a-form-item>
            </a-col>

            <a-col :span="24" v-if="showLegacyOwnPublish && publishChannels.includes('own')">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-account-multiple-outline section-block__icon" />
                    <span>自有平台账号</span>
                  </div>
                </div>
                <div class="section-block__desc">
                  下拉里只列出已配置过至少 1 个账号(自有 + 公共池)的平台;
                  没有账号的平台先去
                  <a class="link-blue" @click="goToAccountsPage">「平台账号」</a>
                  添加。
                </div>
                <a-row :gutter="12" class="mt-3">
                  <a-col :span="12">
                    <a-form-item label="① 目标平台(多选)" required>
                      <a-select
                        v-model:value="editing.target_platforms"
                        mode="multiple"
                        placeholder="选目标平台"
                        :options="platformOpts"
                        :loading="!platformOpts.length"
                        @change="onPlatformsChange"
                      />
                      <div v-if="platformOpts.length === 0" class="hint hint--warn">
                        当前租户在所有平台都没有账号,请先去
                        <a class="link-blue" @click="goToAccountsPage">「平台账号」</a>
                        新建一个。
                      </div>
                    </a-form-item>
                  </a-col>
                  <a-col :span="12">
                    <a-form-item label="账号分发策略">
                      <a-radio-group v-model:value="editing.platform_strategy">
                        <a-radio-button value="round_robin">轮流(每次1个)</a-radio-button>
                        <a-radio-button value="random">随机(每次1个)</a-radio-button>
                      </a-radio-group>
                      <div class="hint">每次只挑 1 个账号发,避免同一篇文章在多个账号同时出现被批量识别</div>
                    </a-form-item>
                  </a-col>
                  <a-col :span="24">
                    <a-form-item
                      v-if="(editing.target_platforms || []).length > 0"
                      label="② 平台账号(在选中平台里挑可发账号)"
                      required
                    >
                      <a-select
                        v-model:value="editing.target_account_ids"
                        mode="multiple"
                        placeholder="按平台过滤后的账号"
                        :options="accountOpts"
                        :filter-option="filterByLabel"
                        :loading="accountsLoading"
                      />
                      <div class="hint">同时显示企业自有账号 + 平台公共池账号(用公共池会进审核,但自动任务已通过 → 豁免)</div>
                    </a-form-item>
                    <div v-else class="empty-hint">
                      <i class="i-mdi-arrow-up" />
                      请先在上方选择目标平台,这里才会出现可用账号
                    </div>
                  </a-col>
                </a-row>
              </div>
            </a-col>

            <a-col :span="24" v-if="publishChannels.includes('media_square')">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-television-classic section-block__icon" />
                    <span>媒体广场渠道</span>
                    <a-tag color="default" :bordered="false" class="section-block__tag">外部投放</a-tag>
                  </div>
                </div>
                <div class="section-block__desc">
                  模板首次保存会进入<strong>平台审核</strong>;一旦审核通过,后续每次任务跑产生的投放
                  <strong>自动放行直接下单</strong>(不再逐条审核)。
                </div>
                <a-alert
                  v-if="auth.certBlocked"
                  type="warning"
                  show-icon
                  class="mt-3"
                  message="企业尚未完成认证,自动投放会被跳过"
                  description="未认证企业的对外投放会被门禁拦下(文章仍会正常生成、配图)。完成企业认证后,本模板每次跑产生的文章才会真正投放到媒体广场。"
                >
                  <template #action>
                    <a-button size="small" @click="router.push({ name: 'enterprise-cert' })">去认证</a-button>
                  </template>
                </a-alert>
                <a-form-item label="媒体平台" required class="mt-3">
                  <a-select
                    v-model:value="msProviderId"
                    :options="mediaProviders.map((p) => ({ value: p.id, label: p.enabled ? p.name : `${p.name}（已停用）`, disabled: !p.enabled }))"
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
                <a-form-item label="每次投放" class="mt-3">
                  <a-radio-group v-model:value="msStrategy" button-style="solid">
                    <a-radio-button value="all">全投(全部所选)</a-radio-button>
                    <a-radio-button value="random">随机几家</a-radio-button>
                    <a-radio-button value="rotate">轮流几家</a-radio-button>
                  </a-radio-group>
                  <a-input-number
                    v-if="msStrategy !== 'all'"
                    v-model:value="msPickCount"
                    :min="1"
                    :max="msMaxPick"
                    class="ml-2"
                    addon-before="每次"
                    addon-after="家"
                  />
                  <div class="hint">
                    全投=每次投到所有所选媒体;随机=每次随机抽几家;轮流=每次顺延换不同媒体。个数上限 = 所选媒体数(当前 {{ msResourceIds.length }} 家)。
                  </div>
                </a-form-item>
              </div>
            </a-col>

            <a-col :span="24" v-if="publishChannels.includes('selfmedia')">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-account-arrow-up-outline section-block__icon" />
                    <span>自媒体账号</span>
                    <a-tag color="default" :bordered="false" class="section-block__tag">自有账号 · 免费</a-tag>
                  </div>
                </div>
                <div class="section-block__desc">
                  每次任务跑完,把文章发布到所选的企业自有自媒体账号(免审核、不扣费);
                  发布会等封面/插图生成完成后进行,进度在「自媒体账号管理 → 发布记录」查看。
                </div>
                <a-form-item label="执行方式" class="mt-3">
                  <a-alert
                    v-if="!onlinePublishEnabled"
                    type="warning"
                    show-icon
                    class="mb-2"
                    :message="smExecutionChannel === 'online'
                      ? '当前模板原配置为「线上自动发布」，但当前账号不支持线上发布，请切换为「桌面端领取发布」后再保存'
                      : '当前仅支持线下桌面客户端发布'"
                    :description="onlinePublishDisabledReason"
                  />
                  <a-radio-group v-model:value="smExecutionChannel">
                    <a-radio value="online" :disabled="!onlinePublishEnabled">线上自动发布</a-radio>
                    <a-radio value="desktop">桌面端领取发布</a-radio>
                  </a-radio-group>
                  <div class="hint">
                    {{ !onlinePublishEnabled
                      ? onlinePublishDisabledReason
                      : '桌面任务须在媒体矩阵桌面端点击「开始发布」领取；不支持桌面发布的账号会跳过，不会改走线上。' }}
                  </div>
                </a-form-item>
                <a-form-item label="发布账号(多选)" class="mt-3" required>
                  <SelfMediaAccountSelect v-model:value="smAccountIds" :execution-channel="smExecutionChannel" />
                </a-form-item>
                <a-form-item class="mt-2">
                  <a-checkbox v-model:checked="smDeclareAI">发文时声明「内容由 AI 生成」</a-checkbox>
                  <div class="section-block__desc" style="margin-top: 6px">
                    勾选后,在支持声明的平台(如抖音、小红书、公众号)发文时自动勾选平台的「内容由 AI 生成」声明;是否声明由你决定,默认不声明。
                  </div>
                </a-form-item>
              </div>
            </a-col>

            <a-col :span="24" v-if="publishChannels.includes('custom_site')">
              <div class="section-block">
                <div class="section-block__head">
                  <div class="section-block__title">
                    <i class="i-mdi-web section-block__icon" />
                    <span>自定义站点</span>
                    <a-tag color="default" :bordered="false" class="section-block__tag">站群或自有网站</a-tag>
                  </div>
                </div>
                <div class="section-block__desc">
                  任务完成后将文章发送到所选网站。城市行业站群会自动匹配一个目标站点。请在「网站发布 → 发布记录」查看结果。
                </div>
                <a-form-item label="网站分类或自有网站" class="mt-3" required>
                  <CustomSiteSelect v-model:value="csSiteIds" />
                </a-form-item>
              </div>
            </a-col>
          </a-row>
        </a-form>

        <!-- Tab 5: 调度 ───────────────────────────────────────────── -->
        <a-form v-show="currentTabKey === 'schedule'" layout="vertical">
          <a-alert
            type="info"
            show-icon
            class="mb-3"
            message="什么时候自动跑"
            description="审核通过 + 启用 + 配 cron,才会进入调度器自动执行;不配 cron 时只能手动触发。"
          />
          <a-form-item label="调度方式">
            <a-radio-group v-model:value="cronMode" @change="onCronModeChange" class="mb-2">
              <a-radio-button value="off">仅手动</a-radio-button>
              <a-radio-button value="daily">每天</a-radio-button>
              <a-radio-button value="interval">每 N 天</a-radio-button>
              <a-radio-button value="hourly">每小时</a-radio-button>
              <a-radio-button value="nhours">每 N 小时</a-radio-button>
              <a-radio-button value="nminutes">每 N 分钟</a-radio-button>
              <a-radio-button value="weekly">每周</a-radio-button>
              <a-radio-button value="monthly">每月</a-radio-button>
              <a-radio-button value="custom">自定义</a-radio-button>
            </a-radio-group>

            <div v-if="cronMode === 'daily'" class="cron-row">
              每天
              <a-time-picker v-model:value="cronTime" format="HH:mm" :show-now="false" @change="buildCron" />
            </div>

            <div v-if="cronMode === 'interval'" class="cron-row">
              每隔
              <a-input-number v-model:value="cronInterval" :min="1" :max="31" @change="buildCron" />
              天,在
              <a-time-picker v-model:value="cronTime" format="HH:mm" :show-now="false" @change="buildCron" />
              执行
            </div>

            <div v-if="cronMode === 'hourly'" class="cron-row">
              每小时的第
              <a-input-number v-model:value="cronMinuteAt" :min="0" :max="59" @change="buildCron" />
              分执行
            </div>

            <div v-if="cronMode === 'nhours'" class="cron-row">
              每隔
              <a-input-number v-model:value="cronHourInterval" :min="1" :max="23" @change="buildCron" />
              小时,在第
              <a-input-number v-model:value="cronMinuteAt" :min="0" :max="59" @change="buildCron" />
              分执行
            </div>

            <div v-if="cronMode === 'nminutes'" class="cron-row">
              每隔
              <a-input-number v-model:value="cronMinuteInterval" :min="1" :max="59" @change="buildCron" />
              分钟执行一次
            </div>

            <div v-if="cronMode === 'weekly'" class="cron-row">
              <a-checkbox-group v-model:value="cronWeekdays" @change="buildCron">
                <a-checkbox :value="1">周一</a-checkbox>
                <a-checkbox :value="2">周二</a-checkbox>
                <a-checkbox :value="3">周三</a-checkbox>
                <a-checkbox :value="4">周四</a-checkbox>
                <a-checkbox :value="5">周五</a-checkbox>
                <a-checkbox :value="6">周六</a-checkbox>
                <a-checkbox :value="0">周日</a-checkbox>
              </a-checkbox-group>
              <span style="margin-left:12px">的</span>
              <a-time-picker v-model:value="cronTime" format="HH:mm" :show-now="false" @change="buildCron" />
            </div>

            <div v-if="cronMode === 'monthly'" class="cron-row">
              每月
              <a-input-number v-model:value="cronMonthDay" :min="1" :max="31" @change="buildCron" />
              号,在
              <a-time-picker v-model:value="cronTime" format="HH:mm" :show-now="false" @change="buildCron" />
            </div>

            <div v-if="cronMode === 'custom'" class="cron-row">
              <a-input v-model:value="editing.schedule_cron" placeholder='标准 5 段 cron,例如:"30 9 * * *" 每天 9:30' />
            </div>

            <!-- 人话预览:让新手一眼看懂"什么时候跑",按北京时间执行 -->
            <div v-if="cronMode !== 'off'" class="cron-preview">
              <CheckCircleOutlined v-if="cronHuman" class="cron-preview__ok" />
              <span v-if="cronHuman">{{ cronHuman }}<span class="cron-preview__code">（{{ editing.schedule_cron }}）</span></span>
              <span v-else class="cron-preview__warn">
                <ExclamationCircleOutlined /> 当前为非标准/无效表达式,建议用上方可视化方式重新设置
              </span>
            </div>
          </a-form-item>

          <a-alert
            type="warning"
            show-icon
            class="mt-3"
            message="保存即触发审核"
            description="模板保存后,审核状态会重置为『待审核』,等待超管通过后方可启用。审核通过 + 启用 + cron 才会被调度器自动执行。"
          />
        </a-form>
      </div>

      <template #footer>
        <div class="modal-footer">
          <a-button @click="confirmClose(() => (editorOpen = false))" :disabled="saving">取消</a-button>
          <a-space>
            <a-button :disabled="tabIndex === 0 || saving" @click="goPrev">上一步</a-button>
            <a-button
              v-if="tabIndex < tabs.length - 1"
              type="primary"
              :disabled="saving"
              @click="goNext"
            >下一步</a-button>
            <a-button
              v-else
              type="primary"
              :loading="saving"
              @click="onSave"
            >保存(进入待审核)</a-button>
          </a-space>
        </div>
      </template>
    </a-modal>

    <!-- 执行产物:每次执行产出 1 篇文章,倒序列表即执行历史(纯查看,关闭免二次确认) -->
    <a-modal
      v-model:open="artifactsOpen"
      :title="`执行产物:${artifactsTplName}`"
      width="860px"
      :footer="null"
      :confirm-close="false"
    >
      <a-alert
        type="info"
        show-icon
        class="mb-3"
        message="每次执行产出 1 篇文章,本列表按生成时间倒序,即这个模板的执行历史"
        description="「发布」列汇总该文在媒体广场 / 自媒体渠道的发布记录;点标题可在新页签打开文章详情。"
      />
      <a-table
        :columns="artifactColumns"
        :data-source="artifactRows"
        :loading="artifactsLoading"
        row-key="id"
        size="small"
        :pagination="{ current: artifactsPage, pageSize: ARTIFACTS_PAGE_SIZE, total: artifactsTotal, showSizeChanger: false }"
        :locale="{ emptyText: '还没有任何产物:该模板尚未执行过。自动运行需同时满足「审核通过 + 已启用 + 配置了调度」,请逐项检查。' }"
        @change="onArtifactsTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'title'">
            <a class="link-blue" @click="openArticle(record.id)">{{ record.title }}</a>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.status === 'published' ? 'green' : 'default'">
              {{ record.status === 'published' ? '已发布' : '未发布' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'publish'">
            <template v-if="record.publish_total > 0">
              <a-tag v-if="record.publish_success" color="green">成功 {{ record.publish_success }}</a-tag>
              <a-tag v-if="record.publish_failed" color="red">失败 {{ record.publish_failed }}</a-tag>
              <a-tag v-if="artifactPending(record) > 0" color="blue">进行中 {{ artifactPending(record) }}</a-tag>
            </template>
            <template v-else-if="record.publish_intents?.length">
              <div v-for="intent in record.publish_intents" :key="intent.channel" class="artifact-intent">
                <a-tag :color="artifactIntentColor(intent.status)">
                  {{ artifactIntentLabel(intent.channel, intent.status) }}
                </a-tag>
                <span v-if="intent.last_error">{{ intent.last_error }}</span>
              </div>
            </template>
            <span v-else class="text-gray-400 text-xs">无渠道发布（尚无派发意图）</span>
          </template>
          <template v-else-if="column.key === 'created_at'">
            {{ fmtRunTime(record.created_at) }}
          </template>
        </template>
      </a-table>
    </a-modal>

    <!-- 运行历史:每次执行(cron/手动)一行,成功/失败/阶段/原因逐次可见(纯查看) -->
    <a-modal
      v-model:open="runsOpen"
      :title="`运行历史:${runsTplName}`"
      width="820px"
      :footer="null"
      :confirm-close="false"
    >
      <a-alert
        type="info"
        show-icon
        class="mb-3"
        message="每次执行(定时或手动)记一行,失败也会留痕,不再只显示成功"
        description="「阶段」指出失败发生的环节;「结果」为失败时鼠标悬停可看完整原因。"
      />
      <a-table
        :columns="runColumns"
        :data-source="runRows"
        :loading="runsLoading"
        row-key="id"
        size="small"
        :pagination="{ current: runsPage, pageSize: RUNS_PAGE_SIZE, total: runsTotal, showSizeChanger: false }"
        :locale="{ emptyText: '还没有运行记录。' }"
        @change="onRunsTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status'">
            <a-tag :color="runStatusColor(record.status)">{{ runStatusLabel(record.status) }}</a-tag>
            <a-tag v-if="record.trigger_kind === 'manual'" color="purple">手动</a-tag>
          </template>
          <template v-else-if="column.key === 'result'">
            <a-tooltip v-if="record.status === 'failed' && record.error_message" :title="record.error_message">
              <span class="link-blue" style="cursor: help">{{ record.error_code || '失败' }}</span>
            </a-tooltip>
            <a v-else-if="record.article_id" class="link-blue" @click="openArticle(record.article_id)">查看文章</a>
            <span v-else class="text-gray-400 text-xs">—</span>
          </template>
          <template v-else-if="column.key === 'created_at'">
            {{ fmtRunTime(record.created_at) }}
          </template>
        </template>
      </a-table>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { confirmClose } from '@/plugins/guardClose'
import { CheckCircleOutlined, ExclamationCircleOutlined } from '@ant-design/icons-vue'
import { useRouter } from 'vue-router'
import type { Dayjs } from 'dayjs'
import dayjs from 'dayjs'
import PageHeader from '@/components/PageHeader.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import MultiSelectWithAll from '@/components/MultiSelectWithAll.vue'
import { automationTemplatesApi, type AutomationArtifact, type AutomationRun, type AutomationTemplate, type CustomSiteChannelConfig, type MediaSquareConfig, type SelfMediaChannelConfig } from '@/api/automationTemplates'
import { keywordGroupsApi } from '@/api/keywordGroups'
import { promptsApi, promptOriginLabel } from '@/api/prompts'
import { conversionGoalsApi } from '@/api/conversionGoals'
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
import { platformAccountsApi } from '@/api/platformAccounts'
import { toSelectOption, type AccountSelectOption } from '@/composables/usePlatformAccountStatus'
import MediaSquareResourcePicker from '@/views/publish/MediaSquareResourcePicker.vue'
import SelfMediaAccountSelect from '@/views/selfMedia/SelfMediaAccountSelect.vue'
import { selfMediaApi } from '@/api/selfMedia'
import { defaultExecutionChannel, resolveOnlinePublishPolicy } from '@/views/selfMedia/onlinePublishPolicy'
import CustomSiteSelect from '@/views/customsite/CustomSiteSelect.vue'
import ImageSourcePicker from '@/components/ImageSourcePicker.vue'
import { galleryApi, type ImageCategory } from '@/api/gallery'
import { useAuthStore } from '@/stores/auth'
import { formatDateTimeMinute } from '@/utils/dateTime'
import { mediaSquareApi, modelType, type MediaProvider } from '@/api/mediaSquare'
import {
  DEFAULT_WORD_COUNT,
  MIN_WORD_COUNT,
  MAX_WORD_COUNT,
  parseWordCountTarget,
  wordCountToApi,
  estimateBillingUnits,
} from '@/utils/wordCount'

const router = useRouter()
const auth = useAuthStore()
// AI 生图开关(默认关闭):关闭时来源选择器只剩图库、生图额度文案不渲染。
const imageGenEnabled = computed(() => auth.imageGenEnabled)
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)
const bulkEnabling = ref(false)
const bulkDisabling = ref(false)
const bulkTriggering = ref(false)
const bulkBusy = computed(() =>
  bulkDeleting.value || bulkEnabling.value || bulkDisabling.value || bulkTriggering.value
)

function goToAccountsPage() {
  // 让用户在新页签里去添加账号,自动任务弹窗保持打开;返回后刷新平台/账号字典
  const url = router.resolve({ path: '/platform-accounts' }).href
  window.open(url, '_blank')
}

const columns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 70 },
  { title: '名称', dataIndex: 'name', key: 'name' },
  { title: '模式', key: 'mode', width: 150 },
  // 上次执行:直接回答"任务到底跑没跑"(后端 executor 每跑完一次写 last_run_at)。
  { title: '上次执行', key: 'last_run', width: 165 },
  { title: '审核', key: 'review', width: 100 },
  { title: '启用', key: 'enabled', width: 80 },
  { title: '操作', key: 'actions', width: 300 },
]

function reviewColor(s: string) {
  switch (s) {
    case 'approved': return 'green'
    case 'pending': return 'blue'
    case 'rejected': return 'red'
  }
  return 'default'
}
function reviewLabel(s: string) {
  return ({ approved: '已通过', pending: '待审核', rejected: '已驳回' } as Record<string, string>)[s] || s
}

const rows = ref<AutomationTemplate[]>([])
const loading = ref(false)
// 服务端分页:旧实现固定 page_size:100,超过 100 个模板的存量任务在前端根本列不出来、
// 无法停用(却仍在后台跑),必须真分页。
const page = ref(1)
const total = ref(0)
const PAGE_SIZE = 20

async function reload() {
  loading.value = true
  try {
    const { data } = await automationTemplatesApi.list({ page: page.value, page_size: PAGE_SIZE })
    rows.value = data.items || []
    total.value = data.total || 0
  } finally {
    loading.value = false
  }
}

function onTableChange(p: { current?: number }) {
  page.value = p.current || 1
  void reload()
}

// ── 执行产物(上次执行时间列 + 产物弹窗)─────────────────────────────
const fmtRunTime = (value: string) => formatDateTimeMinute(value)

const artifactColumns = [
  { title: '标题', key: 'title', ellipsis: true },
  { title: '文章状态', key: 'status', width: 100 },
  { title: '发布', key: 'publish', width: 340 },
  { title: '生成时间', key: 'created_at', width: 150 },
]

const artifactsOpen = ref(false)
const artifactsLoading = ref(false)
const artifactRows = ref<AutomationArtifact[]>([])
const artifactsTotal = ref(0)
const artifactsPage = ref(1)
const ARTIFACTS_PAGE_SIZE = 20
const artifactsTplName = ref('')
const artifactsTplId = ref(0)

function onArtifacts(t: AutomationTemplate) {
  artifactsTplId.value = t.id
  artifactsTplName.value = t.name
  artifactsPage.value = 1
  artifactRows.value = []
  artifactsTotal.value = 0
  artifactsOpen.value = true
  void loadArtifacts()
}

// 请求序号:快速切换模板/翻页时,只有最后一次请求的响应能写回,杜绝旧响应覆盖当前视图
// (旧模板或旧页的慢响应后到,把用户已切到的新数据盖掉)。
let artifactsReqSeq = 0

async function loadArtifacts() {
  const seq = ++artifactsReqSeq
  const tplId = artifactsTplId.value
  artifactsLoading.value = true
  try {
    const { data } = await automationTemplatesApi.artifacts(tplId, {
      page: artifactsPage.value,
      page_size: ARTIFACTS_PAGE_SIZE,
    })
    if (seq !== artifactsReqSeq) return // 已有更新的请求发出,丢弃本次陈旧响应
    artifactRows.value = data.items || []
    artifactsTotal.value = data.total || 0
  } finally {
    if (seq === artifactsReqSeq) artifactsLoading.value = false
  }
}

function onArtifactsTableChange(p: { current?: number }) {
  artifactsPage.value = p.current || 1
  void loadArtifacts()
}

// 发布记录里既非成功也非失败的 = pending/running,统一示「进行中」。
function artifactPending(r: AutomationArtifact): number {
  return Math.max(0, r.publish_total - r.publish_success - r.publish_failed)
}

function artifactIntentColor(status: string): string {
  return ({ pending: 'blue', done: 'green', skipped: 'orange', failed: 'red' } as Record<string, string>)[status] || 'default'
}

function artifactIntentLabel(channel: string, status: string): string {
  const channels: Record<string, string> = { selfmedia: '自媒体', media_square: '媒体广场', custom_sites: '自定义站点' }
  const statuses: Record<string, string> = { pending: '待派发', done: '已派发', skipped: '已跳过', failed: '派发失败' }
  return `${channels[channel] || channel} · ${statuses[status] || status}`
}

// 新页签打开文章详情,产物弹窗保持打开(与 goToAccountsPage 同手法)。
function openArticle(id: number) {
  const url = router.resolve({ name: 'article-detail', params: { id } }).href
  window.open(url, '_blank')
}

// ── 运行历史 + 手动执行 ─────────────────────────────────────────────
const runColumns = [
  { title: '状态', key: 'status', width: 140 },
  { title: '阶段', dataIndex: 'stage', key: 'stage', width: 110 },
  { title: '结果', key: 'result', width: 130 },
  { title: '时间', key: 'created_at', width: 150 },
]
const runsOpen = ref(false)
const runsLoading = ref(false)
const runRows = ref<AutomationRun[]>([])
const runsTotal = ref(0)
const runsPage = ref(1)
const RUNS_PAGE_SIZE = 20
const runsTplName = ref('')
const runsTplId = ref(0)
let runsReqSeq = 0

function runStatusColor(s: string): string {
  return ({ succeeded: 'green', failed: 'red', running: 'blue' } as Record<string, string>)[s] || 'default'
}
function runStatusLabel(s: string): string {
  return ({ succeeded: '成功', failed: '失败', running: '执行中' } as Record<string, string>)[s] || s
}

function onRuns(t: AutomationTemplate) {
  runsTplId.value = t.id
  runsTplName.value = t.name
  runsPage.value = 1
  runRows.value = []
  runsTotal.value = 0
  runsOpen.value = true
  void loadRuns()
}

async function loadRuns() {
  const seq = ++runsReqSeq
  const tplId = runsTplId.value
  runsLoading.value = true
  try {
    const { data } = await automationTemplatesApi.runs(tplId, { page: runsPage.value, page_size: RUNS_PAGE_SIZE })
    if (seq !== runsReqSeq) return // 丢弃陈旧响应(快速切换模板/翻页)
    runRows.value = data.items || []
    runsTotal.value = data.total || 0
  } finally {
    if (seq === runsReqSeq) runsLoading.value = false
  }
}

function onRunsTableChange(p: { current?: number }) {
  runsPage.value = p.current || 1
  void loadRuns()
}

// 手动执行:与 cron 同一 Claim→Run 链;后端异步跑,这里只发起并提示去看运行历史。
const triggeringId = ref(0)
async function onTrigger(t: AutomationTemplate) {
  triggeringId.value = t.id
  try {
    await automationTemplatesApi.trigger(t.id)
    message.success('已触发执行,可在「历史」查看进度与结果')
  } catch (e) {
    const err = e as { response?: { status?: number; data?: { error?: string } } }
    if (err?.response?.status === 409) {
      message.warning(err.response?.data?.error || '该模板本分钟已有执行在进行,请稍候查看历史')
    } else {
      message.error(err?.response?.data?.error || '触发失败')
    }
  } finally {
    triggeringId.value = 0
  }
}

// ── 字典:关键词矩阵 / 提示词 / 转化目标 / 平台 ──
interface SelectOpt { value: number | string; label: string }
const groupOpts = ref<SelectOpt[]>([])
const promptOpts = ref<SelectOpt[]>([])
const goalOpts = ref<SelectOpt[]>([])
const platformOpts = ref<SelectOpt[]>([])
// 知识库 item 字典:手动选择「引用哪些知识库」时用;加载失败不阻塞
const kbOpts = ref<SelectOpt[]>([])
// 知识库分类筛选:undefined=全部;0=默认分类;>0=用户分类。用于缩小手动选择候选。
const kbCatFilter = ref<number | undefined>(undefined)
const kbCatOpts = ref<SelectOpt[]>([])

// 按分类重载手动选择的知识库候选(留空=全部分类)。
async function reloadKbOpts() {
  try {
    const { data } = await knowledgeApi.list({ page_size: 200, category_id: kbCatFilter.value })
    kbOpts.value = (data.items || []).map((x) => ({ value: x.id, label: x.title }))
  } catch {
    kbOpts.value = []
  }
}

// 一键全选「当前分类」下的全部知识库(并入已选)。
function selectAllKbInCategory() {
  const ids = kbOpts.value.map((o) => Number(o.value))
  kbSelectedIds.value = Array.from(new Set([...kbSelectedIds.value, ...ids]))
}

function filterByLabel(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}

// 体系A(自有平台账号自动发布)已下线:本开关隐藏"自有平台账号"渠道,仅保留媒体广场。
// 计划在 P3/P4 重构自动任务时彻底删除相关字段、请求与 UI。
const showLegacyOwnPublish: boolean = false

async function loadDicts() {
  const [g, p, c, plat, kb, kc] = await Promise.all([
    keywordGroupsApi.list().catch(() => ({ data: { items: [] } })),
    promptsApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
    conversionGoalsApi.list().catch(() => ({ data: { items: [] } })),
    // 体系A自有平台账号已下线;关闭时不再请求 /portal/platforms(已删),直接返回空。
    showLegacyOwnPublish
      ? platformAccountsApi.listPlatforms({ with_account: true }).catch(() => ({ data: { items: [] } }))
      : Promise.resolve({ data: { items: [] } }),
    // 知识库 item 列表:手动选择「引用哪些知识库」用;失败不阻塞
    knowledgeApi.list({ page_size: 200 }).catch(() => ({ data: { items: [] } })),
    knowledgeCategoriesApi.list().catch(() => ({ data: { items: [] } })),
  ])
  groupOpts.value = (g.data.items || []).map((x) => ({ value: x.id, label: x.name }))
  promptOpts.value = (p.data.items || []).filter((x) => x.enabled).map((x) => ({ value: x.id, label: `${promptOriginLabel(x)} · ${x.name}${x.article_type ? ' · ' + x.article_type : ''}` }))
  // 只列出有联系结果的转化目标:没填的会让文章 CTA 瞎编联系方式
  goalOpts.value = (c.data.items || [])
    .filter((x) => ((x as { contact_result?: string }).contact_result || '').trim())
    .map((x) => ({ value: x.id, label: x.name }))
  platformOpts.value = (plat.data.items || []).map((p) => ({
    value: p.code,
    label: `${p.name || p.code}${p.account_count ? ` · ${p.account_count} 个账号` : ''}`,
  }))
  kbOpts.value = (kb.data.items || []).map((x) => ({ value: x.id, label: x.title }))
  kbCatOpts.value = (kc.data.items || []).map((x) => ({ value: x.id, label: `${x.name}(${x.item_count})` }))
}

// ── 弹窗 + 多 tab 状态 ──
const editorOpen = ref(false)
const saving = ref(false)

const tabs = [
  { key: 'basic',    title: '1. 基础信息', subtitle: '名称与说明' },
  { key: 'content',  title: '2. 内容矩阵', subtitle: '关键词与提示词' },
  { key: 'article',  title: '3. 文章配置', subtitle: '封面与插图' },
  { key: 'publish',  title: '4. 发布渠道', subtitle: '账号与媒体广场' },
  { key: 'schedule', title: '5. 调度', subtitle: 'cron 与触发' },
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

// 分步校验:只校验"目标 tab 之前的"必填项,允许用户跳着填但不丢必要项
function validateUpTo(targetIdx: number): boolean {
  if (targetIdx < 0) return true
  // Tab 1 → Tab 2:必填名称
  if (targetIdx >= 0 && !editing.name?.trim()) {
    message.warning('请先填写模板名称')
    tabIndex.value = 0
    return false
  }
  // Tab 2 → Tab 3:关键词矩阵 + 提示词必填
  if (targetIdx >= 1) {
    const ids = editing.keyword_group_ids || []
    if (!ids.length) {
      message.warning('请至少选 1 组关键词矩阵')
      tabIndex.value = 1
      return false
    }
    if (!(editing.prompt_template_ids || []).length) {
      message.warning('请至少选 1 个提示词模板')
      tabIndex.value = 1
      return false
    }
  }
  // Tab 4 校验留到 onSave 做(允许用户切到调度页继续填)
  return true
}

const editing = reactive<Partial<AutomationTemplate>>(makeDefault())
function makeDefault(): Partial<AutomationTemplate> {
  return {
    publish_mode: 'auto',
    keyword_group_ids: [],
    keyword_group_strategy: 'random',
    prompt_template_ids: [],
    prompt_strategy: 'random',
    conversion_goal_ids: [],
    target_platforms: [],
    target_account_ids: [],
    platform_strategy: 'round_robin',
    auto_cover: 0,
    auto_inline_images: 0,
    // 配图来源:封面与正文插图均默认图库选图(智能优先+随机回落,不耗生图额度);选 ai 时才走 AI 生图。
    cover_image_source: 'gallery',
    cover_gallery_category_id: 0,
    inline_image_source: 'gallery',
    inline_gallery_category_id: 0,
    // 与单篇/批量生成对齐的生成选项(持久化在模板上)
    knowledge_item_ids: [],
    include_contact_info: 0,
    generate_summary: 0,
    word_count_range: String(DEFAULT_WORD_COUNT),
    analyze_target_customer: 0,
    // 标题时间标签 / 二次优化默认开(与单篇/批量一致);品牌词默认关。
    title_add_time_label: 1,
    title_optimize: 1,
    include_brand_in_title: 0,
  }
}

// 生成字数:模板里持久化的是 word_count_range 字符串(单值或区间);UI 改用「单一目标字数」输入。
// 读:把已存字符串解析成目标数字(老区间取中值);写:存成单值字符串(后端再 ±10% 派生区间)。
const wordCountTarget = computed<number>({
  get: () => parseWordCountTarget(editing.word_count_range) ?? DEFAULT_WORD_COUNT,
  set: (n) => { editing.word_count_range = wordCountToApi(n) },
})

// 正文始终只调用模型一次;这里只估算每次成稿最终 Markdown 的计费档位。
const longArticleHint = computed(() => {
  const n = wordCountTarget.value
  const units = estimateBillingUnits(n)
  if (!n || units <= 1) return ''
  return `正文每次只生成一次；按最终 Markdown 每 5000 个非空白字符计费，当前目标预计约 ${units} 篇用量，实际以成稿为准。`
})

// ── 发布渠道(自有平台 / 媒体广场 / 自媒体账号)── 局部状态,保存时合并进 editing
// 'own'(自有平台账号)渠道已下线(showLegacyOwnPublish=false,对应 checkbox 不渲染),默认值不能含 'own',
// 否则新建模板时这条选不掉的 'own' 会让 onSave 永远要求填不存在的目标平台 → 无法保存(已修)。
const publishChannels = ref<Array<'own' | 'media_square' | 'selfmedia' | 'custom_site'>>([])

// ── 生成选项:知识库引用 / 联系方式 ── 局部状态,保存时合并进 editing
//   kbMode='auto' → 检索全部知识库,不传 knowledge_item_ids;'manual' → 引用下方所选
const kbMode = ref<'auto' | 'manual'>('auto')
const kbSelectedIds = ref<number[]>([])
// a-switch 绑定 boolean,保存时转成 include_contact_info: 1/0
const includeContactInfo = ref(false)
// a-switch 绑定 boolean,保存时转成 generate_summary: 1/0(AI 生成摘要,可选;默认关=摘要留空)
const generateSummary = ref(false)
// 敏感话术模板(可多选):保存时合并进 editing.sensitive_template_ids;执行器每次运行现展开词表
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

// ── 文章规则模板:选中一键回填自动任务的生成参数(创建/参数修改在单篇/批量生成页) ──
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

// applyRuleParams 只回填自动任务认识的键;单选/多选键互相兼容折算(模板跨表单可用)。
function applyRuleParams(params: RuleParams) {
  pickKnown<number[]>(params, 'keyword_group_ids', (v) => (editing.keyword_group_ids = Array.isArray(v) ? [...v] : []))
  if (!('keyword_group_ids' in params)) {
    pickKnown<number>(params, 'keyword_group_id', (v) => {
      if (v) editing.keyword_group_ids = [v]
    })
  }
  pickKnown<'random' | 'round_robin' | 'first'>(params, 'keyword_group_strategy', (v) => (editing.keyword_group_strategy = v))
  pickKnown<number[]>(params, 'prompt_template_ids', (v) => (editing.prompt_template_ids = Array.isArray(v) ? [...v] : []))
  if (!('prompt_template_ids' in params)) {
    pickKnown<number>(params, 'prompt_template_id', (v) => {
      if (v) editing.prompt_template_ids = [v]
    })
  }
  pickKnown<'random' | 'round_robin' | 'first'>(params, 'prompt_strategy', (v) => (editing.prompt_strategy = v))
  pickKnown<number[]>(params, 'conversion_goal_ids', (v) => (editing.conversion_goal_ids = Array.isArray(v) ? [...v] : []))
  if (!('conversion_goal_ids' in params)) {
    pickKnown<number>(params, 'conversion_goal_id', (v) => (editing.conversion_goal_ids = v ? [v] : []))
  }
  pickKnown<string>(params, 'kb_mode', (v) => (kbMode.value = v === 'manual' ? 'manual' : 'auto'))
  pickKnown<number[]>(params, 'knowledge_item_ids', (v) => (kbSelectedIds.value = Array.isArray(v) ? [...v] : []))
  pickKnown<boolean>(params, 'include_contact_info', (v) => (includeContactInfo.value = !!v))
  pickKnown<boolean>(params, 'generate_summary', (v) => (generateSummary.value = !!v))
  pickKnown<number[]>(params, 'sensitive_template_ids', (v) => (sensitiveTemplateIds.value = Array.isArray(v) ? [...v] : []))
  pickKnown<number>(params, 'word_count', (v) => (wordCountTarget.value = v))
  pickKnown<boolean>(params, 'auto_cover', (v) => (editing.auto_cover = v ? 1 : 0))
  pickKnown<'ai' | 'gallery'>(params, 'cover_image_source', (v) => (editing.cover_image_source = v))
  pickKnown<number>(params, 'cover_gallery_category_id', (v) => (editing.cover_gallery_category_id = v))
  pickKnown<boolean>(params, 'auto_inline', (v) => (editing.auto_inline_images = v ? 1 : 0))
  pickKnown<'ai' | 'gallery'>(params, 'inline_image_source', (v) => (editing.inline_image_source = v))
  pickKnown<number>(params, 'inline_gallery_category_id', (v) => (editing.inline_gallery_category_id = v))
  pickKnown<boolean>(params, 'add_time_label', (v) => (editing.title_add_time_label = v ? 1 : 0))
  pickKnown<boolean>(params, 'optimize_title', (v) => (editing.title_optimize = v ? 1 : 0))
  pickKnown<boolean>(params, 'include_brand_in_title', (v) => (editing.include_brand_in_title = v ? 1 : 0))
  pickKnown<boolean>(params, 'analyze_target_customer', (v) => (editing.analyze_target_customer = v ? 1 : 0))
}

function onRuleTemplateChange(id?: number) {
  if (!id) return
  const t = ruleTemplates.value.find((r) => r.id === id)
  if (!t) return
  applyRuleParams(t.params || {})
  message.success(`已套用规则模板「${t.name}」,后面几步的生成参数已按模板回填`)
}

// ── 媒体广场配置(自动任务模板内嵌) ──
const msModelId = ref<number>(1)
const msProviderId = ref(0)
const mediaProviders = ref<MediaProvider[]>([])
const firstEnabledMediaProviderId = () => mediaProviders.value.find((p) => p.enabled)?.id || 0
const msResourceIds = ref<number[]>([])
const msPriceType = ref(0)
const msPriceTypes = computed(() => modelType(msModelId.value)?.priceTypes || [])
// 选投策略:all(全投)/ random(随机N)/ rotate(轮流N);个数 N 上限=所选媒体数。
const msStrategy = ref<'all' | 'random' | 'rotate'>('all')
const msPickCount = ref(1)
const msMaxPick = computed(() => Math.max(msResourceIds.value.length, 1))
// 策略切换 / 所选媒体数变化时,把 N 夹回 [1, msMaxPick],避免显示超过上限的陈旧值。
watch([msMaxPick, msStrategy], () => {
  if (msPickCount.value > msMaxPick.value) msPickCount.value = msMaxPick.value
  if (msPickCount.value < 1) msPickCount.value = 1
})

function buildMediaSquareConfig(): MediaSquareConfig | null {
  if (!publishChannels.value.includes('media_square')) return null
  return {
    enabled: true,
    provider_id: msProviderId.value,
    model_id: msModelId.value,
    resource_ids: msResourceIds.value,
    price_type: msPriceTypes.value.length ? msPriceType.value : undefined,
    strategy: msStrategy.value,
    // 全投不需要 N;随机/轮流时夹到 [1, 所选数]
    pick_count: msStrategy.value === 'all'
      ? undefined
      : Math.min(Math.max(msPickCount.value, 1), msResourceIds.value.length || 1),
  }
}

function hydrateMediaSquareFromTemplate(cfg?: MediaSquareConfig | null) {
  if (!cfg || !cfg.enabled) {
    msProviderId.value = firstEnabledMediaProviderId()
    msModelId.value = 1
    msResourceIds.value = []
    msPriceType.value = 0
    msStrategy.value = 'all'
    msPickCount.value = 1
    return false
  }
  msProviderId.value = cfg.provider_id || firstEnabledMediaProviderId()
  msModelId.value = cfg.model_id || 1
  msResourceIds.value = Array.isArray(cfg.resource_ids) ? cfg.resource_ids : []
  msPriceType.value = cfg.price_type ?? 0
  msStrategy.value = cfg.strategy || 'all'
  msPickCount.value = cfg.pick_count && cfg.pick_count > 0 ? cfg.pick_count : 1
  return true
}

function onMSProviderChange() {
  msResourceIds.value = []
}

async function loadMediaProviders() {
  try {
    const { data } = await mediaSquareApi.listProviders(true)
    mediaProviders.value = data.items || []
    if (!mediaProviders.value.some((p) => p.id === msProviderId.value)) {
      msProviderId.value = firstEnabledMediaProviderId()
    }
  } catch {
    mediaProviders.value = []
  }
}

// ── 自媒体通道(自动任务模板内嵌;仅开通自媒体发文的企业可见可配) ──
const selfmediaEnabled = computed(() => auth.tenant?.selfmedia_enabled === 1)
const onlinePublishEnabled = ref(true)
const onlinePublishDisabledReason = ref('')
const smAccountIds = ref<number[]>([])
const smExecutionChannel = ref<'online' | 'desktop'>('online')
// 「内容由 AI 生成」声明:客户自选(默认关),随模板 selfmedia 配置持久化,后端 Dispatch 透传给各平台发文器。
const smDeclareAI = ref(false)

async function loadSelfMediaPolicy() {
  if (!selfmediaEnabled.value) return
  try {
    const { data } = await selfMediaApi.listPlatforms()
    const policy = resolveOnlinePublishPolicy(data)
    onlinePublishEnabled.value = policy.onlinePublishEnabled
    onlinePublishDisabledReason.value = policy.onlinePublishDisabledReason
    if (!policy.onlinePublishEnabled && !editorOpen.value) {
      smExecutionChannel.value = 'desktop'
    }
  } catch (e) {
    console.error('[automation] load selfmedia policy failed', e)
  }
}

function buildSelfmediaConfig(): SelfMediaChannelConfig | null {
  if (!publishChannels.value.includes('selfmedia') || smAccountIds.value.length === 0) return null
  return {
    enabled: true,
    account_ids: smAccountIds.value.slice(),
    execution_channel: smExecutionChannel.value,
    declare_ai_generated: smDeclareAI.value,
  }
}

function hydrateSelfmediaFromTemplate(cfg?: SelfMediaChannelConfig | null) {
  if (!cfg || !cfg.enabled) {
    smAccountIds.value = []
    smExecutionChannel.value = defaultExecutionChannel(onlinePublishEnabled.value, 'online')
    smDeclareAI.value = false
    return false
  }
  smAccountIds.value = Array.isArray(cfg.account_ids) ? cfg.account_ids.slice() : []
  smExecutionChannel.value = cfg.execution_channel === 'desktop' ? 'desktop' : 'online'
  smDeclareAI.value = !!cfg.declare_ai_generated
  return smAccountIds.value.length > 0
}

// ── 自定义站点通道(迁移0169;仅开通自定义站点的企业可见可配) ──
const customSiteEnabled = computed(() => auth.tenant?.custom_site_enabled === 1)
const csSiteIds = ref<number[]>([])

function buildCustomSitesConfig(): CustomSiteChannelConfig | null {
  if (!publishChannels.value.includes('custom_site') || csSiteIds.value.length === 0) return null
  return { enabled: true, site_ids: csSiteIds.value.slice() }
}

function hydrateCustomSitesFromTemplate(cfg?: CustomSiteChannelConfig | null) {
  if (!cfg || !cfg.enabled) {
    csSiteIds.value = []
    return false
  }
  csSiteIds.value = Array.isArray(cfg.site_ids) ? cfg.site_ids.slice() : []
  return csSiteIds.value.length > 0
}

// 平台账号选项:选了平台后联动查 — 走 composable / platformAccountsApi.listAvailable,
// 与「文章发布」弹窗(ArticleDetailView)共用同一份 label/disabled 规则。
const accountOpts = ref<AccountSelectOption[]>([])
const accountsLoading = ref(false)
async function loadAccountsForPlatforms(platforms: string[]) {
  if (!platforms || platforms.length === 0) {
    accountOpts.value = []
    return
  }
  accountsLoading.value = true
  try {
    const all: AccountSelectOption[] = []
    for (const pc of platforms) {
      try {
        const { data } = await platformAccountsApi.listAvailable(pc)
        for (const a of (data.items || [])) {
          all.push(toSelectOption(a))
        }
      } catch { /* 单平台失败不影响其它 */ }
    }
    accountOpts.value = all
  } finally {
    accountsLoading.value = false
  }
}
// 修复原来的 bug:loadAccountsForPlatforms 是 async,清理逻辑要等账号刷新完才做,
// 否则用旧的 accountOpts 过滤会把所有已选账号全部清空
async function onPlatformsChange(val: string[]) {
  await loadAccountsForPlatforms(val || [])
  if (Array.isArray(editing.target_account_ids)) {
    const allowed = new Set(accountOpts.value.map((o) => o.value))
    editing.target_account_ids = editing.target_account_ids.filter((id) => allowed.has(id))
  }
}

// 可视化 cron:5 字段标准 cron "分 时 日 月 周"(单时间点;cron 按北京时间执行)
const cronMode = ref<'off' | 'daily' | 'interval' | 'hourly' | 'nhours' | 'nminutes' | 'weekly' | 'monthly' | 'custom'>('off')
const cronTime = ref<Dayjs | null>(dayjs('09:00', 'HH:mm'))
const cronInterval = ref<number>(1)          // interval:每 N 天
const cronWeekdays = ref<number[]>([1])
const cronMonthDay = ref<number>(1)
const cronMinuteAt = ref<number>(0)          // hourly/nhours:每小时的第几分
const cronHourInterval = ref<number>(1)      // nhours:每 N 小时
const cronMinuteInterval = ref<number>(30)   // nminutes:每 N 分钟

// clampMinute 把分钟夹到 [0,59],非法值回落 0(与 AI 测评调度选择器一致)。
function clampMinute(n: number): number {
  const v = Math.round(Number(n))
  if (!Number.isFinite(v)) return 0
  return Math.min(59, Math.max(0, v))
}

const WEEKDAY_CN = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

function buildCron() {
  if (cronMode.value === 'off') {
    editing.schedule_cron = ''
    return
  }
  const t = cronTime.value || dayjs('09:00', 'HH:mm')
  const hh = t.hour()
  const mm = t.minute()
  switch (cronMode.value) {
    case 'daily':
      editing.schedule_cron = `${mm} ${hh} * * *`
      return
    case 'interval':
      editing.schedule_cron = `${mm} ${hh} */${Math.max(1, cronInterval.value)} * *`
      return
    case 'hourly':
      editing.schedule_cron = `${clampMinute(cronMinuteAt.value)} * * * *`
      return
    case 'nhours':
      editing.schedule_cron = `${clampMinute(cronMinuteAt.value)} */${Math.max(1, cronHourInterval.value)} * * *`
      return
    case 'nminutes':
      editing.schedule_cron = `*/${Math.max(1, cronMinuteInterval.value)} * * * *`
      return
    case 'weekly':
      if (cronWeekdays.value.length === 0) {
        editing.schedule_cron = ''
        return
      }
      editing.schedule_cron = `${mm} ${hh} * * ${[...cronWeekdays.value].sort((a, b) => a - b).join(',')}`
      return
    case 'monthly':
      editing.schedule_cron = `${mm} ${hh} ${Math.min(31, Math.max(1, cronMonthDay.value))} * *`
      return
  }
}
function onCronModeChange() {
  if (cronMode.value === 'off') {
    editing.schedule_cron = ''
  } else if (cronMode.value !== 'custom') {
    buildCron()
  }
}

// 反向:已有的 cron 字符串 → 推断模式(简易解析,只识别我们自己生成的形态;非标准/旧版乱码落 custom)
function parseCronToMode(cron: string) {
  cron = (cron || '').trim()
  if (!cron) {
    cronMode.value = 'off'
    return
  }
  const parts = cron.split(/\s+/)
  if (parts.length !== 5) { cronMode.value = 'custom'; return }
  const [mm, hh, dom, mon, dow] = parts
  const isInt = (s: string) => /^\d+$/.test(s)
  const isStep = (s: string) => /^\*\/\d+$/.test(s)
  // 每 N 分钟:*/N * * * *
  if (isStep(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    cronMode.value = 'nminutes'
    cronMinuteInterval.value = parseInt(mm.slice(2), 10) || 30
    return
  }
  // 每小时:M * * * *
  if (isInt(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    cronMode.value = 'hourly'
    cronMinuteAt.value = parseInt(mm, 10) || 0
    return
  }
  // 每 N 小时:M */N * * *
  if (isInt(mm) && isStep(hh) && dom === '*' && mon === '*' && dow === '*') {
    cronMode.value = 'nhours'
    cronMinuteAt.value = parseInt(mm, 10) || 0
    cronHourInterval.value = parseInt(hh.slice(2), 10) || 1
    return
  }
  // 分/时字段须为纯数字才进入定点模式;含逗号/区间/列表(如 0,30 9 * * *)落 custom 原样保留,
  // 否则 parseInt('0,30')=0 会把多时刻 cron 静默截断成单时刻(与 AI 测评选择器一致)。
  if (!(isInt(mm) && isInt(hh))) { cronMode.value = 'custom'; return }
  const numMM = parseInt(mm, 10); const numHH = parseInt(hh, 10)
  cronTime.value = dayjs().hour(numHH).minute(numMM).second(0)
  if (mon === '*' && dom === '*' && dow === '*') {
    cronMode.value = 'daily'
    return
  }
  if (mon === '*' && dow !== '*' && dom === '*') {
    cronMode.value = 'weekly'
    cronWeekdays.value = dow.split(',').map((x) => parseInt(x, 10) % 7).filter((n) => Number.isFinite(n) && n >= 0 && n <= 6)
    return
  }
  if (mon === '*' && dom.startsWith('*/') && dow === '*') {
    cronMode.value = 'interval'
    cronInterval.value = parseInt(dom.slice(2), 10) || 1
    return
  }
  if (mon === '*' && dow === '*' && /^\d{1,2}$/.test(dom)) {
    cronMode.value = 'monthly'
    cronMonthDay.value = Math.min(31, Math.max(1, parseInt(dom, 10)))
    return
  }
  cronMode.value = 'custom'
}

// cronHuman 把当前 cron 翻译成人话预览(无法识别为标准单时间点形态时返回空 → UI 提示非标准)。
const cronHuman = computed<string>(() => {
  const cron = (editing.schedule_cron || '').trim()
  if (!cron) return ''
  const parts = cron.split(/\s+/)
  if (parts.length !== 5) return ''
  const [mm, hh, dom, mon, dow] = parts
  const isInt = (s: string) => /^\d+$/.test(s)
  const isStep = (s: string) => /^\*\/\d+$/.test(s)
  // 每 N 分钟:*/N * * * *
  if (isStep(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    const n = parseInt(mm.slice(2), 10)
    if (!n) return ''
    return `将于 每隔 ${n} 分钟 自动执行一次`
  }
  // 每小时:M * * * *
  if (isInt(mm) && hh === '*' && dom === '*' && mon === '*' && dow === '*') {
    return `将于 每小时的第 ${parseInt(mm, 10)} 分 按北京时间自动执行`
  }
  // 每 N 小时:M */N * * *
  if (isInt(mm) && isStep(hh) && dom === '*' && mon === '*' && dow === '*') {
    const n = parseInt(hh.slice(2), 10)
    if (!n) return ''
    return `将于 每隔 ${n} 小时、在第 ${parseInt(mm, 10)} 分 按北京时间自动执行`
  }
  if (!(isInt(mm) && isInt(hh))) return ''
  const nMM = parseInt(mm, 10), nHH = parseInt(hh, 10)
  if (nMM < 0 || nMM > 59 || nHH < 0 || nHH > 23) return ''
  const hm = `${String(nHH).padStart(2, '0')}:${String(nMM).padStart(2, '0')}`
  if (mon !== '*') return ''
  if (dom === '*' && dow === '*') return `将于 每天 ${hm} 按北京时间自动执行`
  if (dom === '*' && dow !== '*') {
    const days = dow.split(',').map((x) => parseInt(x, 10) % 7).filter((n) => Number.isFinite(n) && n >= 0 && n <= 6)
    if (!days.length) return ''
    return `将于 每周 ${days.sort((a, b) => a - b).map((d) => WEEKDAY_CN[d]).join('、')} 的 ${hm} 按北京时间自动执行`
  }
  if (dom.startsWith('*/') && dow === '*') {
    const n = parseInt(dom.slice(2), 10)
    if (!n) return ''
    return `将于 每隔 ${n} 天的 ${hm} 按北京时间自动执行`
  }
  if (dow === '*' && /^\d{1,2}$/.test(dom)) {
    const d = parseInt(dom, 10)
    if (d < 1 || d > 31) return ''
    return `将于 每月 ${d} 号的 ${hm} 按北京时间自动执行`
  }
  return ''
})

function resetEditing() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  Object.assign(editing, makeDefault())
  publishChannels.value = showLegacyOwnPublish ? ['own'] : [] // 'own' 已下线:新建默认空,由用户选媒体广场/自媒体
  // 生成选项局部状态:默认自动检索全部知识库、不带联系方式
  kbMode.value = 'auto'
  kbSelectedIds.value = []
  // 复位知识库分类筛选并拉回全量候选,避免上次筛选残留导致编辑回填的已选项显示成裸 ID。
  kbCatFilter.value = undefined
  reloadKbOpts()
  includeContactInfo.value = false
  generateSummary.value = false
  sensitiveTemplateIds.value = []
  selectedRuleId.value = undefined
  accountOpts.value = []
  cronMode.value = 'off'
  cronTime.value = dayjs('09:00', 'HH:mm')
  cronInterval.value = 1
  cronWeekdays.value = [1]
  cronMonthDay.value = 1
  cronMinuteAt.value = 0
  cronHourInterval.value = 1
  cronMinuteInterval.value = 30
  hydrateMediaSquareFromTemplate(null)
  hydrateSelfmediaFromTemplate(null)
  tabIndex.value = 0
}
function onCreate() {
  resetEditing()
  editorOpen.value = true
}
function onEdit(r: AutomationTemplate) {
  resetEditing()
  Object.assign(editing, r)
  // 兼容:老记录没有 keyword_group_ids,用旧的 keyword_group_id 包成单元素数组
  const groupIds = Array.isArray(r.keyword_group_ids) ? r.keyword_group_ids.slice() : []
  if (groupIds.length === 0 && r.keyword_group_id) groupIds.push(r.keyword_group_id)
  editing.keyword_group_ids = groupIds
  if (!editing.keyword_group_strategy) editing.keyword_group_strategy = 'random'
  if (!Array.isArray(editing.prompt_template_ids)) editing.prompt_template_ids = []
  if (!Array.isArray(editing.conversion_goal_ids)) editing.conversion_goal_ids = []
  if (!Array.isArray(editing.target_platforms)) editing.target_platforms = []
  if (!Array.isArray(editing.target_account_ids)) editing.target_account_ids = []
  if (!editing.prompt_strategy) editing.prompt_strategy = 'random'
  if (!editing.platform_strategy) editing.platform_strategy = 'round_robin'
  editing.auto_cover = r.auto_cover === 1 ? 1 : 0
  editing.auto_inline_images = r.auto_inline_images === 1 ? 1 : 0
  editing.analyze_target_customer = r.analyze_target_customer === 1 ? 1 : 0
  // 时间标签 / 二次优化默认开:仅显式 0 才关(兼容旧记录缺字段时回填为开,与后端默认一致)。
  editing.title_add_time_label = r.title_add_time_label === 0 ? 0 : 1
  editing.title_optimize = r.title_optimize === 0 ? 0 : 1
  editing.include_brand_in_title = r.include_brand_in_title === 1 ? 1 : 0
  // 生成选项回填:知识库引用 / 联系方式 / 生成字数
  const kbIds = Array.isArray(r.knowledge_item_ids) ? r.knowledge_item_ids.slice() : []
  kbMode.value = kbIds.length > 0 ? 'manual' : 'auto'
  kbSelectedIds.value = kbIds
  editing.knowledge_item_ids = kbIds
  includeContactInfo.value = r.include_contact_info === 1
  generateSummary.value = r.generate_summary === 1
  sensitiveTemplateIds.value = Array.isArray(r.sensitive_template_ids) ? r.sensitive_template_ids.slice() : []
  // 保留模板里已存的字数(单值或老区间);输入框经 wordCountTarget 计算属性回填(区间显示中值)。
  editing.word_count_range = (r.word_count_range || '').trim() || String(DEFAULT_WORD_COUNT)
  const hasMS = hydrateMediaSquareFromTemplate(r.media_square ?? null)
  const hasSM = hydrateSelfmediaFromTemplate(r.selfmedia ?? null)
  const hasCS = hydrateCustomSitesFromTemplate(r.custom_sites ?? null)
  // 'own'(自有平台账号)渠道已下线(showLegacyOwnPublish=false):即便旧模板残留 target_account_ids
  // 也不再把它当有效渠道回填。旧实现在「无任何渠道」时兜底 push('own'),而 own 的 checkbox 不渲染,
  // 于是用户看到「一个渠道都没选」却能通过「至少选一种」校验,保存出一个什么都不发的空转模板。
  const hasOwn = showLegacyOwnPublish && ((editing.target_account_ids || []).length > 0 || (editing.target_platforms || []).length > 0)
  // 一次性构造最终数组再赋值,避免中间状态触发 watch 把刚回填的 target_platforms / msResourceIds 清空
  const channels: Array<'own' | 'media_square' | 'selfmedia' | 'custom_site'> = []
  if (hasOwn) channels.push('own')
  if (hasMS) channels.push('media_square')
  if (hasSM) channels.push('selfmedia')
  if (hasCS) channels.push('custom_site')
  if (channels.length === 0 && showLegacyOwnPublish) channels.push('own')
  publishChannels.value = channels
  parseCronToMode(editing.schedule_cron || '')
  loadAccountsForPlatforms(editing.target_platforms as string[])
  tabIndex.value = 0
  editorOpen.value = true
}

async function onSave() {
  // 全量校验
  if (!editing.name?.trim()) {
    message.warning('请填写任务名称')
    tabIndex.value = 0
    return
  }
  if (!(editing.keyword_group_ids || []).length) {
    message.warning('请至少选 1 组关键词矩阵')
    tabIndex.value = 1
    return
  }
  if (!(editing.prompt_template_ids || []).length) {
    message.warning('请至少选 1 个提示词模板')
    tabIndex.value = 1
    return
  }
  // 调度:选了"每天/每隔几天/每周/每月"但没生成出有效 cron(如「每周几」未勾选任何星期)→ 提示,
  // 避免静默落库成空 cron(=仅手动、调度器永不触发)而用户以为配了定时任务。
  if (cronMode.value !== 'off' && cronMode.value !== 'custom' && !editing.schedule_cron) {
    message.warning('请在「调度」里完成时间设置(每周需至少选一个星期)')
    tabIndex.value = 4
    return
  }
  if (publishChannels.value.length === 0) {
    message.warning('请至少选择一种发布方式(媒体广场 / 自媒体账号 / 自定义站点)')
    tabIndex.value = 3
    return
  }
  if (showLegacyOwnPublish && publishChannels.value.includes('own')) {
    if (!(editing.target_platforms || []).length) {
      message.warning('启用自有平台账号后,需选择目标平台')
      tabIndex.value = 3
      return
    }
    if (!(editing.target_account_ids || []).length) {
      message.warning('启用自有平台账号后,需挑选具体可发账号')
      tabIndex.value = 3
      return
    }
  } else {
    // 没选自有平台 → 清掉相关字段,避免误填
    editing.target_platforms = []
    editing.target_account_ids = []
  }

  if (cronMode.value !== 'custom') {
    buildCron()
  }

  const msCfg = buildMediaSquareConfig()
  if (publishChannels.value.includes('media_square')) {
    if (msProviderId.value <= 0) {
      message.warning('启用媒体广场后,请选择媒体平台')
      tabIndex.value = 3
      return
    }
    if (!msCfg || msCfg.resource_ids.length === 0) {
      message.warning('启用媒体广场后,请至少选 1 个媒体')
      tabIndex.value = 3
      return
    }
  }
  editing.media_square = msCfg

  const smCfg = buildSelfmediaConfig()
  if (publishChannels.value.includes('selfmedia') && !smCfg) {
    message.warning('启用自媒体账号后,请至少选 1 个账号')
    tabIndex.value = 3
    return
  }
  if (publishChannels.value.includes('selfmedia') && !onlinePublishEnabled.value && smExecutionChannel.value !== 'desktop') {
    message.warning('当前账号不支持线上发布，请将自媒体执行方式切换为「桌面端领取发布」后再保存')
    tabIndex.value = 3
    return
  }
  editing.selfmedia = smCfg

  const csCfg = buildCustomSitesConfig()
  if (publishChannels.value.includes('custom_site') && !csCfg) {
    message.warning('启用自定义站点后,请至少选 1 个站点')
    tabIndex.value = 3
    return
  }
  editing.custom_sites = csCfg
  // 兼容老字段:同步把 keyword_group_ids[0] 写回 keyword_group_id
  if ((editing.keyword_group_ids || []).length > 0) {
    editing.keyword_group_id = (editing.keyword_group_ids as number[])[0]
  } else {
    editing.keyword_group_id = 0
  }
  // 锁定为自动发布
  editing.publish_mode = 'auto'

  // 生成选项合并:知识库引用 / 联系方式 / 生成字数
  //   auto 或 manual 但一个都没选 → 传 [](等价自动检索全部,避免"空集=检索为空"误解)
  editing.knowledge_item_ids =
    kbMode.value === 'manual' && kbSelectedIds.value.length > 0
      ? kbSelectedIds.value.slice()
      : []
  editing.include_contact_info = includeContactInfo.value ? 1 : 0
  editing.generate_summary = generateSummary.value ? 1 : 0
  // 敏感话术模板 id 数组:执行器每次运行现解析现展开词表(模板词条后续编辑即时生效)。
  editing.sensitive_template_ids = sensitiveTemplateIds.value.slice()
  // 落库存成「单值字符串」(与输入框显示的目标字数一致;后端执行时再 ±10% 派生区间)。
  editing.word_count_range = wordCountToApi(wordCountTarget.value)

  saving.value = true
  try {
    await automationTemplatesApi.save(editing as AutomationTemplate)
    editorOpen.value = false
    message.success('已保存,等待平台审核')
    reload()
  } finally {
    saving.value = false
  }
}
async function onToggle(r: AutomationTemplate, checked: boolean) {
  if (r.review_status !== 'approved') {
    message.warning('待审核 / 已驳回的模板不能启用')
    return
  }
  await automationTemplatesApi.setEnabled(r.id, checked ? 1 : 0)
  r.enabled = checked ? 1 : 0
  message.success(checked ? '已启用' : '已停用')
}
async function onDelete(r: AutomationTemplate) {
  await automationTemplatesApi.remove(r.id)
  message.success('已删除')
  reload()
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length || bulkBusy.value) return
  bulkDeleting.value = true
  try {
    const { data } = await automationTemplatesApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

function formatSkipReasonSummary(items: Array<{ id: number; reason: string }> | undefined): string {
  if (!items || !items.length) return ''
  const reasons = Array.from(new Set(items.map((it) => it.reason).filter(Boolean)))
  if (!reasons.length) return ''
  return `（${reasons.slice(0, 3).join('；')}）`
}

async function onBulkSetEnabled(enabled: 0 | 1) {
  if (!selectedRowKeys.value.length || bulkBusy.value) return
  const loadingRef = enabled === 1 ? bulkEnabling : bulkDisabling
  const verb = enabled === 1 ? '启用' : '停用'
  loadingRef.value = true
  try {
    const { data } = await automationTemplatesApi.bulkSetEnabled(selectedRowKeys.value, enabled)
    const reasonText = formatSkipReasonSummary(data.skipped_items)
    if (data.updated > 0 && data.skipped > 0) {
      message.success(`已${verb} ${data.updated} 条，跳过 ${data.skipped} 条${reasonText}`)
    } else if (data.updated > 0) {
      message.success(`已${verb} ${data.updated} 条`)
    } else {
      message.warning(`未${verb}任何模板，已跳过 ${data.skipped} 条${reasonText}`)
    }
    selectedRowKeys.value = []
    reload()
  } finally {
    loadingRef.value = false
  }
}

async function onBulkTrigger() {
  if (!selectedRowKeys.value.length || bulkBusy.value) return
  bulkTriggering.value = true
  try {
    const { data } = await automationTemplatesApi.bulkTrigger(selectedRowKeys.value)
    const reasonText = formatSkipReasonSummary(data.skipped_items)
    if (data.triggered > 0 && data.skipped > 0) {
      message.success(`已触发执行 ${data.triggered} 条，跳过 ${data.skipped} 条${reasonText}`)
    } else if (data.triggered > 0) {
      message.success(`已触发执行 ${data.triggered} 条，正在后台依次排队生成`)
    } else {
      message.warning(`未触发任何模板，已跳过 ${data.skipped} 条${reasonText}`)
    }
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkTriggering.value = false
  }
}

// 渠道勾选变化时,清掉对应配置
watch(publishChannels, (v) => {
  if (!v.includes('own')) {
    editing.target_platforms = []
    editing.target_account_ids = []
  }
  if (!v.includes('media_square')) {
    msResourceIds.value = []
  }
  if (!v.includes('selfmedia')) {
    smAccountIds.value = []
  }
  if (!v.includes('custom_site')) {
    csSiteIds.value = []
  }
})

// 图库分类(供「配图来源=图库选图」选择)。含默认分类虚拟桶。
const imageCategories = ref<ImageCategory[]>([])
async function loadImageCategories() {
  try {
    const { data } = await galleryApi.listCategories()
    imageCategories.value = data.items
  } catch {
    // 静默,不影响模板编辑
  }
}

onMounted(() => {
  loadMediaProviders()
  loadSelfMediaPolicy()
  loadDicts()
  reload()
  loadImageCategories()
  loadSensitiveTemplates()
  loadRuleTemplates()
})
</script>

<style scoped>
.automation-modal :deep(.ant-modal-body) {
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
  min-height: 360px;
}
.modal-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  width: 100%;
}

.cron-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 8px 0;
}
.hint {
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: 4px;
}
.hint code {
  background: var(--g-bg-subtle);
  padding: 1px 6px;
  border-radius: 4px;
  font-family: var(--g-font-mono);
  color: var(--g-primary-active);
}
.hint--warn {
  color: #d97706;
  font-weight: 500;
}
.cron-preview {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 8px;
  font-size: 13px;
  color: var(--g-text-2, #475569);
}
.cron-preview__ok {
  color: #16a34a;
}
.cron-preview__code {
  color: var(--g-text-4, #94a3b8);
  font-size: 12px;
}
.cron-preview__warn {
  color: #d97706;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.link-blue {
  color: var(--g-primary);
  cursor: pointer;
  text-decoration: underline;
}
.link-blue:hover { color: var(--g-primary-hover); }
.empty-hint {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 14px 12px;
  background: var(--g-bg-subtle);
  border-radius: 8px;
  color: var(--g-text-3);
  font-size: 12px;
  border: 1px dashed var(--g-border);
}
.empty-hint i { font-size: 16px; color: var(--g-text-4); }

.section-block {
  margin-top: 8px;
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
.section-block__tag {
  margin-left: 4px;
  font-weight: normal;
}
.section-block__desc {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-4, #8c8c8c);
  line-height: 1.6;
}
.artifact-intent {
  margin: 2px 0;
  white-space: normal;
  overflow-wrap: anywhere;
  font-size: 12px;
}
@media (max-width: 768px) {
  .modal-steps { overflow-x: auto; padding-bottom: 4px; }
  .modal-steps :deep(.ant-steps) { min-width: 620px; }
  .tab-body { min-height: 260px; }
}
@media (max-width: 480px) {
  .modal-footer { align-items: stretch; flex-direction: column-reverse; }
  .modal-footer > :deep(.ant-space) { width: 100%; flex-wrap: wrap; }
  .modal-footer :deep(.ant-btn) { flex: 1 1 auto; }
  .section-block { padding: 12px; }
  .section-block__head { align-items: flex-start; flex-direction: column; }
}
</style>
