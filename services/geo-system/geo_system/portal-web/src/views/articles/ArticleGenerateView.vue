<template>
  <div class="page-wrap">
    <PageHeader eyebrow="03 文章创作" title="生成文章" subtitle="SSE 流式输出 + 可选 RAG 检索企业知识库" />

    <div class="splitter-wrap" ref="splitterWrap">
      <div class="splitter-pane splitter-pane--left" :style="{ width: stack ? '100%' : leftWidth + '%' }">
        <a-card title="生成参数" class="pane-card pane-card--scroll">
          <a-form layout="vertical">
            <!-- 文章规则模板:一键回填下方全部参数(备语料·内容五阶体系) -->
            <a-form-item>
              <template #label>
                文章规则模板(可选)
                <a-tooltip title="把配置好的全部参数存成模板;之后单篇/批量/自动任务只选模板即可按配置生成。模板按用户从起念到成交的五个阶段分类:认知种草/竞品对标/信任背书/临门转化/口碑护城。">
                  <QuestionCircleOutlined class="label-help" />
                </a-tooltip>
              </template>
              <div class="rule-bar">
                <a-select
                  v-model:value="selectedRuleId"
                  placeholder="选择规则模板,一键回填全部参数"
                  :options="ruleOptions"
                  :loading="rulesLoading"
                  allow-clear
                  style="flex: 1"
                  @change="onRuleTemplateChange"
                />
                <a-button :disabled="running" @click="openSaveRule">存为规则模板</a-button>
              </div>
              <div class="text-xs text-gray-400 mt-1">
                选择后自动回填下方参数(仍可微调);把当前配置「存为规则模板」即可复用。管理入口:备语料 →
                <a class="link-blue" @click="$router.push({ name: 'article-rule-templates' })">文章规则模板</a>
              </div>
            </a-form-item>
            <a-form-item label="工作标题（可选）">
              <a-input-group compact style="display: flex">
                <a-input
                  v-model:value="form.title"
                  placeholder="可留空；正文生成完成后系统会自动确定最终标题"
                  style="flex: 1"
                />
                <a-button
                  type="default"
                  :loading="titleGenLoading"
                  :title="canGenerateTitle ? 'AI 根据当前关键词、提示词模板和知识库生成 5 个工作标题候选' : '需先在下方「生成参数明细」设置关键词来源与提示词模板;点击会为你展开'"
                  @click="onGenerateTitle"
                >
                  <template #icon><i class="i-mdi-creation" /></template>
                  AI 生成
                </a-button>
              </a-input-group>
              <div class="title-opt-row">
                <a-switch v-model:checked="titleAddTimeLabel" size="small" />
                <span class="title-opt-row__label">时间标签</span>
                <span class="title-opt-row__hint">
                  工作标题候选和最终标题使用「{{ titleOptYearMonth }}」年月标签。
                </span>
              </div>
              <div class="title-opt-row">
                <a-switch v-model:checked="titleOptimize" size="small" />
                <span class="title-opt-row__label">二次优化</span>
                <span class="title-opt-row__hint">
                  最终标题按正文内容做 SEO / GEO 润色；关闭时采用更保守的检索表达。
                </span>
              </div>
              <div class="title-opt-row">
                <a-switch v-model:checked="titleIncludeBrand" size="small" />
                <span class="title-opt-row__label">品牌词</span>
                <span class="title-opt-row__hint">
                  最终标题可自然带企业品牌词；默认关闭，不新增品牌名。
                </span>
              </div>
              <div v-if="titleCandidates.length" class="title-candidates">
                <div class="title-candidates__hint">
                  <span v-if="titleFocusKeyword">本组工作标题与正文都围绕长尾词「<b>{{ titleFocusKeyword }}</b>」(重新生成可换一个)。</span>
                  点击候选可作为写作方向；最终标题会在正文完成后重新确定。
                </div>
                <a-tag
                  v-for="(t, i) in titleCandidates"
                  :key="i"
                  class="title-candidate-tag"
                  :color="form.title === t ? 'blue' : 'default'"
                  @click="onPickTitle(t)"
                >{{ t }}</a-tag>
              </div>
              <div v-else-if="titleGenError" class="text-xs text-red-500 mt-1">{{ titleGenError }}</div>
              <div v-else class="text-xs text-gray-400 mt-1">
                可留空直接生成；也可手动输入工作标题，或让 AI 提供写作方向。最终标题以实际正文为准。
              </div>
            </a-form-item>
            <!-- 生成参数明细:以下参数全部可被「文章规则模板」一键覆盖,默认折叠 ——
                 常规用法是选模板+定标题即可生成;需要微调时再展开逐项改。 -->
            <a-collapse v-model:activeKey="paramsPanelKey" ghost class="params-collapse">
              <a-collapse-panel key="params">
                <template #header>
                  <span class="params-collapse__title">生成参数明细</span>
                  <span class="params-collapse__hint">{{ paramsSummary }}</span>
                </template>
            <a-form-item label="关键词来源" required>
              <a-radio-group v-model:value="keywordSource" button-style="solid">
                <a-radio-button value="matrix">关键词矩阵</a-radio-button>
                <a-radio-button value="custom">自定义关键词</a-radio-button>
              </a-radio-group>
              <div class="text-xs text-gray-400 mt-1">
                关键词矩阵会自动挑选一个长尾词；自定义关键词只用于当前这篇文章，不会保存到矩阵或规则模板。
              </div>
            </a-form-item>
            <a-form-item
              v-if="keywordSource === 'matrix'"
              label="关键词矩阵"
              required
              tooltip="选择「关键词矩阵」页里的一组,系统会自动展开为关键词带入生成"
            >
              <a-select
                v-model:value="form.keyword_group_id"
                placeholder="选择关键词矩阵"
                show-search
                :options="groupOptions"
                :filter-option="filterGroup"
                :loading="groupsLoading"
                style="width: 100%"
                @change="onGroupChange"
              >
                <template #option="opt">
                  <div class="prompt-opt">
                    <div class="prompt-opt__title">{{ opt.label }}</div>
                    <div v-if="opt.desc" class="prompt-opt__desc">{{ opt.desc }}</div>
                  </div>
                </template>
              </a-select>
              <div v-if="!previewWords.length" class="text-xs text-gray-400 mt-1">
                还没有矩阵?去
                <a class="link-blue" @click="$router.push({ name: 'keyword-groups' })">关键词矩阵</a>
                创建一组(支持 AI 生成)
              </div>
            </a-form-item>
            <a-form-item
              v-else
              label="自定义关键词"
              required
              tooltip="本篇标题、正文和知识库检索都会围绕这个核心词；生成后不会保存供下次复用"
            >
              <a-input
                v-model:value="customKeyword"
                allow-clear
                :maxlength="200"
                show-count
                placeholder="输入本篇文章的一次性核心关键词"
              />
              <div class="text-xs text-gray-400 mt-1">
                仅本次有效，不写入关键词矩阵，也不保存到文章规则模板。
              </div>
            </a-form-item>
            <a-form-item
              v-if="keywordSource === 'matrix' && previewWords.length"
              label="拓词选取方式"
              tooltip="单篇只围绕矩阵里的一个长尾词;系统按下面方式从展开词里自动挑一个。"
            >
              <a-radio-group v-model:value="keywordPick" button-style="solid">
                <a-radio-button value="random">随机</a-radio-button>
                <a-radio-button value="rotate">轮询</a-radio-button>
              </a-radio-group>
              <div class="text-xs text-gray-400 mt-1">
                这里仅预览前 {{ previewWords.length }} 个长尾词。生成时随机从完整词池挑一个，或按顺序轮询完整词池。
              </div>
            </a-form-item>
            <a-form-item v-if="keywordSource === 'matrix' && form.keyword_group_id" label="面向客户(二次分析)">
              <template v-if="selectedGroupTC">
                <div class="text-xs text-gray-500 mb-1">
                  该矩阵面向:
                  <a-tag v-if="selectedGroupTC.category" color="geekblue">{{ selectedGroupTC.category }}</a-tag>
                  <a-tag v-for="w in (selectedGroupTC.industries || [])" :key="w" color="green">{{ w }}</a-tag>
                </div>
                <a-switch v-model:checked="form.analyze_target_customer" />
                <span class="text-xs text-gray-400 ml-2">默认开启:先对面向客户做细分行业分析,让 AI 生成标题与正文都站在该细分行业客户视角(多一次 AI 调用)</span>
              </template>
              <template v-else>
                <span class="text-xs text-gray-400">
                  所选矩阵未设「面向客户」,无法做细分行业二次分析。可去
                  <a class="link-blue" @click="$router.push({ name: 'keyword-groups' })">关键词矩阵</a>
                  给它补充面向客户(或用 AI 重新生成)。
                </span>
              </template>
            </a-form-item>
            <a-form-item label="提示词模板" required>
              <a-select
                v-model:value="form.prompt_template_id"
                placeholder="选择或搜索提示词模板"
                show-search
                :options="promptOptions"
                :filter-option="filterPrompt"
                :loading="promptsLoading"
                style="width: 100%"
              >
                <template #option="opt">
                  <div class="prompt-opt">
                    <div class="prompt-opt__title">{{ opt.label }}</div>
                    <div v-if="opt.desc" class="prompt-opt__desc">{{ opt.desc }}</div>
                  </div>
                </template>
              </a-select>
              <div class="text-xs text-gray-400 mt-1">
                没有合适的?可在「提示词模板」页用 AI 生成属于本企业的模板。
              </div>
            </a-form-item>
            <a-form-item label="转化目标(可选)" tooltip="选择本次文章末尾要推动的用户行为(留资 / 加微 / 试用 等);不选则文章结尾不带转化引导。若列表为空,可先在「转化目标」页新增。">
              <a-select
                v-model:value="form.conversion_goal_id"
                placeholder="选择转化目标"
                :options="goalOptions"
                :loading="goalsLoading"
                style="width: 100%"
                allow-clear
              >
                <template #option="opt">
                  <div class="prompt-opt">
                    <div class="prompt-opt__title">{{ opt.label }}</div>
                    <div v-if="opt.desc" class="prompt-opt__desc">{{ opt.desc }}</div>
                  </div>
                </template>
              </a-select>
              <div v-if="!goalOptions.length && !goalsLoading" class="text-xs text-gray-400 mt-1">
                还没有转化目标?去
                <a class="link-blue" @click="$router.push({ name: 'conversion-goals' })">转化目标</a>
                创建一条(支持 AI 建议候选)
              </div>
            </a-form-item>
            <a-form-item label="文章分类(可空)" tooltip="选择本文所属的自定义分类,用于后续在「立门面 → 文章集合」按分类过滤展示">
              <a-select
                v-model:value="form.category_id"
                placeholder="选择分类(可不选)"
                :options="categoryOptions"
                :loading="categoriesLoading"
                allow-clear
                style="width: 100%"
              />
              <div v-if="!categoryOptions.length && !categoriesLoading" class="text-xs text-gray-400 mt-1">
                还没有分类?去
                <a class="link-blue" @click="$router.push({ name: 'article-categories' })">文章分类</a>
                创建一个
              </div>
            </a-form-item>
            <a-form-item>
              <a-checkbox v-model:checked="form.use_rag">使用 RAG 检索企业知识库</a-checkbox>
            </a-form-item>
            <a-form-item v-if="form.use_rag" label="RAG topK">
              <a-input-number v-model:value="form.top_k" :min="1" :max="20" />
            </a-form-item>
            <a-form-item v-if="form.use_rag" label="知识库范围">
              <a-radio-group v-model:value="knowledgeMode">
                <a-radio value="auto">自动(检索全部知识库)</a-radio>
                <a-radio value="manual">手动选择</a-radio>
              </a-radio-group>
              <div v-if="knowledgeMode === 'manual'" style="display: flex; gap: 8px; margin-top: 8px">
                <a-select
                  v-model:value="knowledgeCatFilter"
                  allow-clear
                  placeholder="先按分类筛选(可选,留空=全部分类)"
                  :options="knowledgeCatOptions"
                  style="flex: 1"
                  @change="loadKnowledge"
                />
                <a-button :disabled="!knowledgeOptions.length" @click="selectAllKnowledgeInCategory">全选本分类</a-button>
              </div>
              <a-select
                v-if="knowledgeMode === 'manual'"
                v-model:value="selectedKnowledgeIds"
                mode="multiple"
                allow-clear
                placeholder="选择要引用的知识库"
                :options="knowledgeOptions"
                :loading="knowledgeLoading"
                style="width: 100%; margin-top: 8px"
              />
              <div class="text-xs text-gray-400 mt-1">
                自动模式会检索企业全部知识库;手动模式只引用所选条目,留空则等同自动。可先选「分类」缩小候选范围。
              </div>
            </a-form-item>
            <a-form-item label="文章带联系方式">
              <a-switch v-model:checked="form.include_contact_info" />
              <div class="text-xs text-gray-400 mt-1">
                关闭后文章不出现任何联系方式:企业资料 / 知识库 / 转化目标里出现的电话、微信、邮箱、网址等都会被自动去除;若「转化目标」是预约、下载等非联系方式动作,仍会保留在文末 CTA。
              </div>
            </a-form-item>
            <a-form-item label="AI 生成摘要">
              <a-switch v-model:checked="form.generate_summary" />
              <div class="text-xs text-gray-400 mt-1">
                开启后正文完成时自动概括一段摘要,用于文章列表与对外分发的导语;关闭则摘要留空,也可在文章详情页随时手动添加。
              </div>
            </a-form-item>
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
              <div class="text-xs text-gray-400 mt-1">
                启用后所选模板里的词(如医疗禁词、广告法极限词)绝不出现在文章中:写作前 AI 被明确禁用 + 成稿出口机械删除双保险。
                <template v-if="!sensitiveOptions.length && !sensitiveLoading">
                  还没有模板?去
                  <a class="link-blue" @click="$router.push({ name: 'sensitive-templates' })">敏感话术模板</a>
                  创建。
                </template>
              </div>
            </a-form-item>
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
              <div class="text-xs text-gray-400 mt-1">
                直接输入目标字数({{ MIN_WORD_COUNT }}–{{ MAX_WORD_COUNT }} 字),系统按 ±10% 区间约束;会自动记住你上次输入的值。
              </div>
              <div v-if="longArticleHint" class="text-xs mt-1" style="color: var(--g-warning, #d4860b)">
                {{ longArticleHint }}
              </div>
            </a-form-item>
            <a-form-item>
              <a-checkbox v-model:checked="form.auto_cover">
                生成完成后自动配封面图
              </a-checkbox>
              <div class="text-xs text-gray-400 mt-1">
                <template v-if="imageGenEnabled">
                  后台会异步生成封面、智能压缩后落地到本地图库,与手动上传走同一套压缩规则。<br />
                  关闭后,可在文章详情页手动选图或单独触发 AI 生图。
                </template>
                <template v-else>
                  从所选图库分类按文章主题智能选一张作封面;关闭后,可在文章详情页手动选图。
                </template>
              </div>
              <ImageSourcePicker
                v-if="form.auto_cover"
                v-model:source="form.cover_image_source"
                v-model:categoryId="form.cover_gallery_category_id"
                :categories="imageCategories"
              />
            </a-form-item>
            <a-form-item>
              <a-checkbox v-model:checked="form.auto_inline">
                让 AI 在正文里自动插入 2-4 张配图
              </a-checkbox>
              <div class="text-xs text-gray-400 mt-1">
                开启后,文章里会按段落语境插入合适位置的插图(用本地生成图替换 markdown 占位符)。<br />
                <span v-if="imageGenEnabled" class="text-orange-500">注意:选「AI 生成」时单篇大约会多消耗 2-4 次生图额度;选「图库选图」则不耗额度。</span>
                插图任务异步跑,可在文章详情页继续编辑;失败的占位符会留在正文里方便排查。
              </div>
              <ImageSourcePicker
                v-if="form.auto_inline"
                v-model:source="form.inline_image_source"
                v-model:categoryId="form.inline_gallery_category_id"
                :categories="imageCategories"
              />
            </a-form-item>
              </a-collapse-panel>
            </a-collapse>
            <a-form-item label="表达优化（保留事实）">
              <a-switch
                v-model:checked="form.optimize_for_llm"
                :disabled="!rewriteAvailable || running || bgSubmitting"
              />
              <span class="text-xs text-gray-500 ml-2">
                先生成初稿，再润色空话、重复和模板化表达；保留事实与语气。会增加一次模型调用，额外消耗 1 个文章生成单位。
              </span>
              <div v-if="!rewriteAvailable" class="text-xs text-gray-400 mt-1">
                平台暂未启用或当前节点尚未同步二次优化提示词。
              </div>
              <div v-else class="text-xs text-gray-400 mt-1">
                默认关闭且不会记住本次选择。重写失败时会保留初稿并转为待人工复核。
              </div>
            </a-form-item>
            <a-form-item>
              <a-space wrap>
                <a-button type="primary" :loading="running" :disabled="bgSubmitting" @click="onStart">
                  <template #icon><i class="i-mdi-play" /></template>
                  开始生成
                </a-button>
                <a-button :disabled="!running" @click="onStop">
                  <template #icon><i class="i-mdi-stop" /></template>
                  停止
                </a-button>
                <a-button :loading="bgSubmitting" :disabled="running" @click="onStartAsync">
                  <template #icon><i class="i-mdi-cloud-upload-outline" /></template>
                  后台生成(可关页)
                </a-button>
              </a-space>
              <div class="text-xs text-gray-400 mt-1">
                「后台生成」提交后可关闭本页,系统在后台生成,稍后到文章列表查看;「开始生成」则在本页实时逐字展示。
              </div>
            </a-form-item>
          </a-form>
        </a-card>

        <!-- 本次生成卡:按产品要求不再暴露模型/token/template 这种内部技术细节,
             只保留对用户有意义的"是否检索了知识库 + 文章已保存到哪里"。
             模型/token 信息会在文章列表里展示(用于成本核算)。 -->
        <a-card v-if="meta" title="本次生成" class="mt-3" size="small">
          <a-descriptions :column="1" size="small">
            <a-descriptions-item label="使用知识库">
              <a-tag :color="meta.rag_used ? 'green' : 'default'">{{ meta.rag_used ? '已检索' : '未使用' }}</a-tag>
            </a-descriptions-item>
            <a-descriptions-item v-if="savedID" label="已保存">
              <a-button type="link" @click="$router.push({ name: 'article-detail', params: { id: savedID } })">
                文章 #{{ savedID }}
              </a-button>
            </a-descriptions-item>
          </a-descriptions>
        </a-card>

        <!-- 后台生成进度卡:提交后展示当前后台任务状态;客户离开页面也不影响后台生成,
             回到本页/文章列表即可看到结果。 -->
        <a-card v-if="bgTask" title="后台生成" class="mt-3" size="small">
          <a-space direction="vertical" :size="6" style="width: 100%">
            <div>
              <a-tag :color="bgStatusColor">{{ bgStatusText }}</a-tag>
              <span class="text-xs text-gray-400">可关闭本页,生成完成后在文章列表查看</span>
            </div>
            <a-button
              v-if="bgArticleID"
              type="link"
              style="padding: 0"
              @click="$router.push({ name: 'article-detail', params: { id: bgArticleID } })"
            >
              查看生成的文章 #{{ bgArticleID }}
            </a-button>
            <a-button
              type="link"
              style="padding: 0"
              @click="$router.push({ name: 'articles' })"
            >
              前往文章列表
            </a-button>
          </a-space>
        </a-card>
      </div>

      <div v-if="!stack"
           class="splitter-bar"
           :class="{ active: dragging }"
           role="separator"
           aria-orientation="vertical"
           tabindex="0"
           @mousedown="onSplitterDown"
           @dblclick="resetSplitter"
           @keydown="onSplitterKey">
        <span class="splitter-grip"></span>
      </div>

      <div class="splitter-pane splitter-pane--right" :style="{ width: stack ? '100%' : (100 - leftWidth) + '%' }">
        <a-card
          :body-style="{ padding: 0 }"
          :class="['pane-card', { 'ai-running-card': running }]"
        >
          <template #title>
            <div class="output-head">
              <span>实时输出</span>
              <span v-if="running" class="output-status">
                <span class="ai-pulse" />
                <span>{{ currentStage === 'rewrite' ? '二次优化中' : '初稿生成中' }}</span>
              </span>
              <span v-else-if="finishReason || savedID" class="output-status output-status--done">
                {{ generationResult?.status === 'draft' ? '已保存草稿' : '✓ 已完成' }}
              </span>
            </div>
          </template>

          <div ref="outputEl" class="output-pane">
            <!-- 思考态:start 事件之后但还没收到 delta 的间隙 -->
            <div v-if="running && tokens.length === 0" class="thinking-row">
              <span class="ai-thinking">
                <span class="ai-thinking-dots"><span /><span /><span /></span>
                GEO 正在准备 · {{ meta?.rag_used ? '检索企业知识库' : '组织 prompt' }}
              </span>
            </div>

            <!-- token 流(每片淡入) -->
            <div v-if="tokens.length > 0" class="stream-text">
              <span
                v-for="(tk, i) in tokens"
                :key="i"
                class="ai-tk"
              >{{ tk }}</span>
              <span v-if="running" class="ai-caret" />
            </div>

            <a-alert
              v-if="generationResult && !running"
              class="generation-result"
              show-icon
              :type="!generationResult.complete ? 'error' : (generationResult.within_range ? 'success' : 'warning')"
              :message="`实际正文 ${generationResult.visible_word_count} 字 · 目标 ${generationResult.target_min}–${generationResult.target_max} 字`"
              :description="generationResult.warning || `文章完整，最终 Markdown 计费 ${generationResult.billing_units} 篇用量。`"
            />

            <a-empty v-else-if="!running && !output" description="点击「开始生成」后,内容会在这里逐字流式出现" />
          </div>
        </a-card>

        <a-alert
          v-if="errorMsg"
          type="error"
          show-icon
          class="mt-3"
          :message="'生成失败'"
          :description="errorMsg"
        />
      </div>
    </div>

    <!-- 存为规则模板:把当前表单全部参数打包保存(同名覆盖) -->
    <a-modal
      v-model:open="saveRuleOpen"
      title="存为文章规则模板"
      :confirm-loading="savingRule"
      ok-text="保存"
      cancel-text="取消"
      @ok="onSaveRule"
    >
      <a-form layout="vertical">
        <a-form-item label="模板名称" required>
          <a-input v-model:value="ruleDraft.name" placeholder="如:近视科普·种草模板" :maxlength="60" show-count />
        </a-form-item>
        <a-form-item required>
          <template #label>
            所属分类
            <a-tooltip title="按这篇文章面向的用户阶段归入内置五类:刚意识到问题=认知种草;货比三家=竞品对标;动心但不放心=信任背书;准备行动=临门转化;负面/细分/地域=口碑护城。也可归入您在「文章规则模板」页自建的分类。">
              <QuestionCircleOutlined class="label-help" />
            </a-tooltip>
          </template>
          <a-radio-group v-model:value="ruleDraft.category">
            <a-radio-button v-for="c in ruleCategories" :key="c.key" :value="c.key">{{ c.label }}</a-radio-button>
          </a-radio-group>
          <div class="text-xs text-gray-400 mt-1">{{ ruleCategoryHint }}</div>
        </a-form-item>
        <a-form-item label="说明(可选)">
          <a-input v-model:value="ruleDraft.description" placeholder="这套参数适合写什么" :maxlength="200" />
        </a-form-item>
        <div class="text-xs text-gray-400">将保存当前表单的全部生成参数(标题除外);与已有模板同名时覆盖其参数。</div>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { message, notification } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import ImageSourcePicker from '@/components/ImageSourcePicker.vue'
import { galleryApi, type ImageCategory } from '@/api/gallery'
import { articlesApi, generateArticleStream, generateArticleAsync, type GenerateReq, type SseEvent } from '@/api/articles'
import { batchTasksApi, type BatchTask } from '@/api/batchTasks'
import { promptsApi, promptOriginLabel } from '@/api/prompts'
import { conversionGoalsApi, type ConversionGoal } from '@/api/conversionGoals'
import { articleCategoriesApi } from '@/api/articleCategories'
import { knowledgeApi } from '@/api/knowledge'
import { knowledgeCategoriesApi } from '@/api/knowledgeCategories'
import { sensitiveTemplatesApi } from '@/api/sensitiveTemplates'
import {
  articleRuleTemplatesApi,
  ruleCategoryDisplay,
  ruleSelectGroups,
  type ArticleRuleTemplate,
  type RuleCategory,
  type RuleCategoryKey,
  type RuleParams,
} from '@/api/articleRuleTemplates'
import { pickIdArray, pickKnown } from '@/utils/ruleParams'
import { QuestionCircleOutlined } from '@ant-design/icons-vue'
import http, { isInsufficientCreditsError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import {
  MIN_WORD_COUNT,
  MAX_WORD_COUNT,
  loadLastWordCount,
  saveLastWordCount,
  wordCountToApi,
  estimateBillingUnits,
} from '@/utils/wordCount'

const auth = useAuthStore()
// AI 生图开关(默认关闭):关闭时来源选择器只剩图库、额度提示等生图文案不渲染。
const imageGenEnabled = computed(() => auth.imageGenEnabled)
// 生成字数:手动输入的「单一目标字数」,初值取该租户上次输入(无则默认 1800)。
const wordCount = ref<number>(loadLastWordCount(auth.user?.tenant_id))

// 按目标上限估算最终 Markdown 计费档位;二次优化额外计 1 个单位。
const longArticleHint = computed(() => {
  const n = wordCount.value
  const units = estimateBillingUnits(n)
  if (!n || units <= 1) return ''
  const rewrite = form.optimize_for_llm ? '；二次优化另计 1 个文章生成单位' : ''
  return `按最终 Markdown 每 5000 个非空白字符计费，当前目标预计约 ${units} 篇用量${rewrite}，实际以成稿为准。`
})

// ── splitter ──
const LS_SPLIT = 'geo:portal:article-gen-split'
const MIN_LEFT = 22
const MAX_LEFT = 60
const stack = ref(false)
const leftWidth = ref<number>(loadLeftWidth())
const dragging = ref(false)
const splitterWrap = ref<HTMLDivElement | null>(null)

function loadLeftWidth(): number {
  try {
    const v = Number(localStorage.getItem(LS_SPLIT))
    if (Number.isFinite(v) && v >= MIN_LEFT && v <= MAX_LEFT) return v
  } catch { /* ignore */ }
  return 38
}
function saveLeftWidth(v: number) {
  try { localStorage.setItem(LS_SPLIT, String(v)) } catch { /* ignore */ }
}
function clampWidth(n: number) {
  if (n < MIN_LEFT) return MIN_LEFT
  if (n > MAX_LEFT) return MAX_LEFT
  return n
}
function onSplitterDown(e: MouseEvent) {
  if (!splitterWrap.value) return
  dragging.value = true
  e.preventDefault()
  const rect = splitterWrap.value.getBoundingClientRect()
  const move = (ev: MouseEvent) => {
    const pct = ((ev.clientX - rect.left) / rect.width) * 100
    leftWidth.value = clampWidth(pct)
  }
  const up = () => {
    dragging.value = false
    saveLeftWidth(leftWidth.value)
    window.removeEventListener('mousemove', move)
    window.removeEventListener('mouseup', up)
  }
  window.addEventListener('mousemove', move)
  window.addEventListener('mouseup', up)
}
function onSplitterKey(e: KeyboardEvent) {
  let delta = 0
  if (e.key === 'ArrowLeft') delta = -2
  else if (e.key === 'ArrowRight') delta = 2
  else return
  e.preventDefault()
  leftWidth.value = clampWidth(leftWidth.value + delta)
  saveLeftWidth(leftWidth.value)
}
function resetSplitter() {
  leftWidth.value = 38
  saveLeftWidth(38)
}
function updateStack() {
  stack.value = window.matchMedia('(max-width: 900px)').matches
}

// 单篇关键词来源:矩阵沿用现有拓词逻辑;自定义词只存在于本页当前状态,不持久化。
type KeywordSource = 'matrix' | 'custom'
const keywordSource = ref<KeywordSource>('matrix')
const customKeyword = ref('')

const form = reactive<GenerateReq>({
  title: '',
  keyword_group_id: undefined,
  prompt_template_id: undefined,
  conversion_goal_id: undefined,
  category_id: undefined,
  use_rag: false,
  top_k: 5,
  // 默认开启自动配图,与历史行为一致;用户可主动关闭来跳过本次生图
  auto_cover: true,
  // 正文插图默认关闭:多消耗 2-4 次额度,要用户显式打开
  auto_inline: false,
  // 配图来源(封面 / 正文插图各自独立):均默认图库选图(智能优先+随机回落,不耗生图额度);选 ai 时才走 AI 生图。
  cover_image_source: 'gallery',
  cover_gallery_category_id: 0,
  inline_image_source: 'gallery',
  inline_gallery_category_id: 0,
  // 文章是否带联系方式;默认关闭(不带),避免无意中泄露电话/微信等
  include_contact_info: false,
  // AI 生成摘要(可选);默认关闭=摘要留空(无机械兜底),可在详情页手动添加
  generate_summary: false,
  // 生成字数:不放进 form,改由独立的 wordCount(单一目标字数)在提交时转成 word_count_range。
  // 面向客户二次分析:默认开(标题与正文都站在细分行业客户视角);所选矩阵未设面向客户时自动无效
  analyze_target_customer: true,
  // 二次全文优化默认关闭且不写入 localStorage / 文章规则模板。
  optimize_for_llm: false,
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

// ─── 生成参数明细折叠区:这些参数都能被规则模板覆盖,默认收起(选模板+定标题即可生成) ───
// 空数组=收起;校验发现缺必填参数时自动展开,避免用户对着收起的面板找不到要填什么。
const paramsPanelKey = ref<string[]>([])

function expandParamsPanel() {
  if (!paramsPanelKey.value.includes('params')) paramsPanelKey.value = ['params']
}

// 折叠头摘要:收起时也能看清当前关键选择,不用展开确认。
const paramsSummary = computed(() => {
  const parts: string[] = []
  if (keywordSource.value === 'custom') {
    const keyword = customKeyword.value.trim()
    parts.push(keyword ? `自定义「${keyword}」` : '自定义词未填')
  } else {
    const g = allGroups.value.find((x) => x.id === form.keyword_group_id)
    parts.push(g ? `矩阵「${g.name}」` : '矩阵未选')
  }
  const p = promptOptions.value.find((x) => x.value === form.prompt_template_id)
  parts.push(p ? `提示词「${p.label}」` : '提示词未选')
  if (wordCount.value) parts.push(`${wordCount.value} 字`)
  return parts.join(' · ') + ' · 点开微调'
})

// ─── 知识库范围:自动检索全部 / 手动选择引用条目 ───
// 仅在启用 RAG 时有意义;manual 模式选中的 item id 在提交时带入 knowledge_item_ids。
const knowledgeMode = ref<'auto' | 'manual'>('auto')
const selectedKnowledgeIds = ref<number[]>([])
const knowledgeLoading = ref(false)
const knowledgeOptions = ref<{ value: number; label: string }[]>([])
// 知识库分类筛选:undefined=全部;0=默认分类;>0=用户分类。仅用于缩小手动选择的候选范围。
const knowledgeCatFilter = ref<number | undefined>(undefined)
const knowledgeCatOptions = ref<{ value: number; label: string }[]>([])

async function loadKnowledge() {
  knowledgeLoading.value = true
  try {
    const { data } = await knowledgeApi.list({ page_size: 200, category_id: knowledgeCatFilter.value })
    knowledgeOptions.value = (data.items || []).map((item) => ({ value: item.id, label: item.title }))
  } catch {
    // 加载失败不阻塞生成:手动选择列表为空,用户仍可走自动模式
    knowledgeOptions.value = []
  } finally {
    knowledgeLoading.value = false
  }
}

async function loadKnowledgeCategories() {
  try {
    const { data } = await knowledgeCategoriesApi.list()
    knowledgeCatOptions.value = (data.items || []).map((c) => ({ value: c.id, label: `${c.name}(${c.item_count})` }))
  } catch {
    knowledgeCatOptions.value = []
  }
}

// 一键全选「当前分类」下的全部知识库(并入已选,不覆盖跨分类的已选项)。
function selectAllKnowledgeInCategory() {
  const ids = knowledgeOptions.value.map((o) => o.value)
  selectedKnowledgeIds.value = Array.from(new Set([...selectedKnowledgeIds.value, ...ids]))
}

// ─── 敏感话术模板(备语料):多选启用,后端展开词表做 prompt 硬约束 + 出口删除 ───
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
    sensitiveOptions.value = [] // 加载失败不阻塞生成:只是无法选择禁词模板
  } finally {
    sensitiveLoading.value = false
  }
}

// ─── 文章规则模板(备语料·内容五阶体系):选中一键回填,当前配置可存为模板 ───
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

// applyRuleParams 把模板参数包回填到本表单(只回填本表单认识的键;缺的键保持现值)。
function applyRuleParams(params: RuleParams) {
  // 一次性自定义词不属于规则模板。套用任何规则时都回到模板支持的矩阵来源。
  keywordSource.value = 'matrix'
  customKeyword.value = ''
  // 管理页/批量页保存的是多选数组;单篇生成按约定稳定取第一项。旧单值模板继续兼容。
  if ('keyword_group_ids' in params) {
    pickIdArray(params, 'keyword_group_ids', (ids) => {
      const v = ids[0]
      form.keyword_group_id = v
      if (v) onGroupChange(v)
    })
  } else {
    pickKnown<number>(params, 'keyword_group_id', (v) => {
      form.keyword_group_id = v
      onGroupChange(v)
    })
  }
  pickKnown<'random' | 'rotate'>(params, 'keyword_pick', (v) => (keywordPick.value = v))
  if ('prompt_template_ids' in params) {
    pickIdArray(params, 'prompt_template_ids', (ids) => (form.prompt_template_id = ids[0]))
  } else {
    pickKnown<number>(params, 'prompt_template_id', (v) => (form.prompt_template_id = v))
  }
  pickKnown<number>(params, 'conversion_goal_id', (v) => (form.conversion_goal_id = v || undefined))
  pickKnown<number>(params, 'category_id', (v) => (form.category_id = v || undefined))
  pickKnown<boolean>(params, 'use_rag', (v) => (form.use_rag = !!v))
  pickKnown<number>(params, 'top_k', (v) => (form.top_k = v))
  pickKnown<string>(params, 'kb_mode', (v) => (knowledgeMode.value = v === 'manual' ? 'manual' : 'auto'))
  pickKnown<number[]>(params, 'knowledge_item_ids', (v) => (selectedKnowledgeIds.value = Array.isArray(v) ? [...v] : []))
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
  pickKnown<boolean>(params, 'add_time_label', (v) => (titleAddTimeLabel.value = !!v))
  pickKnown<boolean>(params, 'optimize_title', (v) => (titleOptimize.value = !!v))
  pickKnown<boolean>(params, 'include_brand_in_title', (v) => (titleIncludeBrand.value = !!v))
  pickKnown<boolean>(params, 'analyze_target_customer', (v) => (form.analyze_target_customer = !!v))
}

function onRuleTemplateChange(id?: number) {
  if (!id) return
  const t = ruleTemplates.value.find((r) => r.id === id)
  if (!t) return
  applyRuleParams(t.params || {})
  message.success(`已套用规则模板「${t.name}」;需微调可展开「生成参数明细」`)
}

// collectRuleParams 把当前表单打包成参数包(标题除外:标题随每篇变化,不属于"规则")。
function collectRuleParams(): RuleParams {
  return {
    keyword_group_id: form.keyword_group_id ?? 0,
    keyword_pick: keywordPick.value,
    prompt_template_id: form.prompt_template_id ?? 0,
    conversion_goal_id: form.conversion_goal_id ?? 0,
    category_id: form.category_id ?? 0,
    use_rag: !!form.use_rag,
    top_k: form.top_k ?? 5,
    kb_mode: knowledgeMode.value,
    knowledge_item_ids: selectedKnowledgeIds.value.slice(),
    include_contact_info: !!form.include_contact_info,
    generate_summary: !!form.generate_summary,
    sensitive_template_ids: sensitiveTemplateIds.value.slice(),
    word_count: wordCount.value,
    auto_cover: !!form.auto_cover,
    cover_image_source: form.cover_image_source,
    cover_gallery_category_id: form.cover_gallery_category_id ?? 0,
    auto_inline: !!form.auto_inline,
    inline_image_source: form.inline_image_source,
    inline_gallery_category_id: form.inline_gallery_category_id ?? 0,
    add_time_label: titleAddTimeLabel.value,
    optimize_title: titleOptimize.value,
    include_brand_in_title: titleIncludeBrand.value,
    analyze_target_customer: !!form.analyze_target_customer,
  }
}

const saveRuleOpen = ref(false)
const savingRule = ref(false)
const ruleDraft = reactive<{ name: string; category: RuleCategoryKey; description: string }>({
  name: '',
  category: 'seed',
  description: '',
})
const ruleCategoryHint = computed(() => {
  const c = ruleCategories.value.find((x) => x.key === ruleDraft.category)
  if (!c) return ''
  const d = ruleCategoryDisplay(c)
  return `用户这时在搜:${d.search};这类怎么写:${d.howto}`
})

function openSaveRule() {
  const cur = ruleTemplates.value.find((r) => r.id === selectedRuleId.value)
  ruleDraft.name = cur?.name || ''
  ruleDraft.category = cur?.category || 'seed'
  ruleDraft.description = cur?.description || ''
  saveRuleOpen.value = true
}

async function onSaveRule() {
  const name = ruleDraft.name.trim()
  if (!name) {
    message.warning('请填写模板名称')
    return
  }
  savingRule.value = true
  try {
    const params = collectRuleParams()
    const existing = ruleTemplates.value.find((r) => r.name === name)
    if (existing) {
      await articleRuleTemplatesApi.update(existing.id, {
        category: ruleDraft.category,
        description: ruleDraft.description,
        params,
      })
      message.success(`已覆盖更新规则模板「${name}」`)
    } else {
      await articleRuleTemplatesApi.create({
        name,
        category: ruleDraft.category,
        description: ruleDraft.description,
        params,
      })
      message.success(`已保存规则模板「${name}」,批量生成与自动任务也可直接选用`)
    }
    saveRuleOpen.value = false
    await loadRuleTemplates()
    const saved = ruleTemplates.value.find((r) => r.name === name)
    if (saved) selectedRuleId.value = saved.id
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    savingRule.value = false
  }
}

const categoriesLoading = ref(false)
const categoryOptions = ref<{ value: number; label: string }[]>([])

async function loadCategories() {
  categoriesLoading.value = true
  try {
    const { data } = await articleCategoriesApi.list()
    categoryOptions.value = (data.items || []).map((c) => ({ value: c.id, label: c.name }))
  } finally {
    categoriesLoading.value = false
  }
}

// 标题候选生成:依赖当前关键词来源 + 提示词模板,可选用 RAG
const titleGenLoading = ref(false)
const titleCandidates = ref<string[]>([])
const titleGenError = ref('')
let titleGenSeq = 0

// 标题相关开关:
//   titleAddTimeLabel — 时间标签:候选加入「YYYY年M月」年月标签(默认开)
//   titleOptimize     — 二次优化:对候选再润色一次,更具传播力(默认开)
//   titleIncludeBrand — 品牌词:标题是否带企业品牌词(默认【关】,标题不带品牌名)
// 标签展示用前端当前时间,实际写入标题的年月由后端按服务器时间生成。
const titleAddTimeLabel = ref(true)
const titleOptimize = ref(true)
const titleIncludeBrand = ref(false)
const titleOptYearMonth = computed(() => {
  const d = new Date()
  return `${d.getFullYear()}年${d.getMonth() + 1}月`
})

const hasValidKeywordSource = computed(() =>
  keywordSource.value === 'custom' ? !!customKeyword.value.trim() : !!form.keyword_group_id,
)
const canGenerateTitle = computed(() =>
  hasValidKeywordSource.value && !!form.prompt_template_id && !titleGenLoading.value,
)

async function onGenerateTitle() {
  if (titleGenLoading.value) return
  // 参数区默认折叠:缺前置参数时自动展开并提示,而不是让用户对着禁用按钮猜原因。
  if (!hasValidKeywordSource.value || !form.prompt_template_id) {
    expandParamsPanel()
    const keywordHint = keywordSource.value === 'custom' ? '填写自定义关键词' : '选择关键词矩阵'
    message.warning(`AI 生成标题前,请先在「生成参数明细」里${keywordHint}并选择提示词模板(已为你展开)`)
    return
  }
  const requestSeq = ++titleGenSeq
  titleGenLoading.value = true
  titleGenError.value = ''
  try {
    const { data } = await articlesApi.aiGenerateTitle({
      keyword_group_id: keywordSource.value === 'matrix' ? form.keyword_group_id : undefined,
      keywords: keywordSource.value === 'custom' ? [customKeyword.value.trim()] : undefined,
      prompt_template_id: form.prompt_template_id!,
      use_rag: !!form.use_rag,
      top_k: form.top_k,
      add_time_label: titleAddTimeLabel.value,
      optimize_title: titleOptimize.value,
      include_brand_in_title: titleIncludeBrand.value,
      // 标题也用面向客户:开了二次分析则站在细分行业客户视角拟标题
      analyze_target_customer: keywordSource.value === 'matrix' && !!form.analyze_target_customer,
      // 标题与文章围绕同一个长尾词:用同一选取方式
      keyword_pick: keywordSource.value === 'matrix' ? keywordPick.value : undefined,
    })
    // 请求期间若用户切换来源、换矩阵或修改自定义词,丢弃旧关键词返回的候选。
    if (requestSeq !== titleGenSeq) return
    titleCandidates.value = data.titles || []
    // 记下本批标题围绕的长尾词,生成文章时复用(标题与正文一致)。
    titleFocusKeyword.value = data.focus_keyword || ''
    if (!titleCandidates.value.length) {
      titleGenError.value = data.parse_error || 'AI 未返回有效标题,请重试或调整关键词'
    } else if (!form.title) {
      // 默认填第一条,用户可继续选其它候选
      form.title = titleCandidates.value[0]
    }
  } catch (e: unknown) {
    if (requestSeq !== titleGenSeq) return
    titleGenError.value =
      (e as { response?: { data?: { error?: string } } })?.response?.data?.error ||
      (e as Error)?.message ||
      'AI 标题生成失败'
  } finally {
    titleGenLoading.value = false
  }
}

function onPickTitle(t: string) {
  form.title = t
}

const running = ref(false)
const output = ref('')
const tokens = ref<string[]>([])      // 流式分片数组,每个独立动画
const finishReason = ref('')
const errorMsg = ref('')
const finalTitleMarkerSeen = ref(false)
const currentStage = ref<'draft' | 'rewrite'>('draft')
type GenerationDoneEvent = Extract<SseEvent, { type: 'done' }>
const generationResult = ref<GenerationDoneEvent | null>(null)
// 仅保留"是否检索了知识库"这一对外信号;不展示模型/provider/token 等内部细节。
const meta = ref<{ rag_used: boolean } | null>(null)
const savedID = ref(0)
const outputEl = ref<HTMLDivElement | null>(null)

// ── 后台生成(异步)状态 ───────────────────────────────────────────────────
const bgSubmitting = ref(false)
const bgTask = ref<BatchTask | null>(null)
const bgArticleID = ref(0)
let bgPollTimer: ReturnType<typeof setInterval> | null = null

const bgStatusText = computed(() => {
  switch (bgTask.value?.status) {
    case 'pending':
      return '已提交,排队中…'
    case 'running':
      return '正在后台生成…'
    case 'done':
      return bgTask.value && bgTask.value.failed > 0 ? '已完成(生成失败,可重试)' : '已完成'
    case 'failed':
      return '生成失败,请重试'
    case 'canceled':
      return '已取消'
    default:
      return '提交中…'
  }
})
const bgStatusColor = computed(() => {
  switch (bgTask.value?.status) {
    case 'done':
      return bgTask.value && bgTask.value.failed > 0 ? 'orange' : 'green'
    case 'failed':
      return 'red'
    case 'canceled':
      return 'default'
    default:
      return 'blue'
  }
})

function stopBgPoll() {
  if (bgPollTimer) {
    clearInterval(bgPollTimer)
    bgPollTimer = null
  }
}
let aborter: AbortController | null = null

// ─── 关键词矩阵下拉 ───
interface KeywordGroupBrief {
  id: number; name: string; description?: string
  primary_keywords?: string[]; sub_keywords?: string[]; combine_mode?: string
  target_customer?: { category?: string; industries?: string[] }
}
const groupsLoading = ref(false)
const allGroups = ref<KeywordGroupBrief[]>([])
const groupOptions = computed(() => allGroups.value.map((g) => ({
  value: g.id,
  label: g.name,
  desc: g.description || `${g.primary_keywords?.length || 0} 主词 · ${g.sub_keywords?.length || 0} 副词`,
})))
// 当前所选矩阵的「面向客户」(用于展示 + 决定是否能做二次分析)
const selectedGroupTC = computed(() => {
  const g = allGroups.value.find((x) => x.id === form.keyword_group_id)
  const tc = g?.target_customer
  if (!tc || (!tc.category && !(tc.industries?.length))) return null
  return tc
})
const previewWords = ref<string[]>([])
// 单篇聚焦:整篇文章只围绕【一个】长尾词;由后端按 random/rotate 从矩阵展开词里挑一个。
const keywordPick = ref<'random' | 'rotate'>('random')
// AI 生成标题时后端挑定的那个长尾词:记下来,生成文章时复用,保证标题与正文围绕同一个词。
const titleFocusKeyword = ref<string>('')

// 关键词来源或内容变化后,旧候选与旧聚焦词都已失效。若工作标题正是旧候选,
// 一并清空;用户自己手填/改写过的工作标题则保留。
function clearGeneratedTitleContext() {
  titleGenSeq += 1
  if (form.title && titleCandidates.value.includes(form.title)) form.title = ''
  titleCandidates.value = []
  titleFocusKeyword.value = ''
  titleGenError.value = ''
}

watch(keywordSource, () => clearGeneratedTitleContext())
watch(customKeyword, () => {
  if (keywordSource.value === 'custom') clearGeneratedTitleContext()
})

async function loadGroups() {
  groupsLoading.value = true
  try {
    const { data } = await http.get<{ items: KeywordGroupBrief[] }>('/api/v1/portal/keyword-groups')
    allGroups.value = data.items || []
  } finally {
    groupsLoading.value = false
  }
}

function filterGroup(input: string, opt: { label?: string; desc?: string }): boolean {
  const kw = input.toLowerCase()
  return (opt.label || '').toLowerCase().includes(kw) || (opt.desc || '').toLowerCase().includes(kw)
}

async function onGroupChange(id: number | undefined) {
  previewWords.value = []
  clearGeneratedTitleContext() // 换矩阵 → 旧的标题候选与聚焦词作废
  if (!id) return
  try {
    // 仅用于展示「共展开多少词」;具体挑哪个词在生成时由后端按 keyword_pick 决定。
    const { data } = await http.post<{ words: string[] }>(`/api/v1/portal/keyword-groups/${id}/expand`, { max: 100 })
    previewWords.value = data.words || []
  } catch {
    previewWords.value = []
  }
}

const promptsLoading = ref(false)
const promptOptions = ref<{ value: number; label: string; desc?: string }[]>([])

const goalsLoading = ref(false)
const goalOptions = ref<{ value: number; label: string; desc?: string }[]>([])

async function loadGoals() {
  goalsLoading.value = true
  try {
    const { data } = await conversionGoalsApi.list()
    // 只列出已填 contact_result 的目标:空联系结果会让文章 CTA 瞎编联系方式,
    // 与 ArticleBatchView / AutomationTemplatesView 的口径保持一致。
    goalOptions.value = (data.items || [])
      .filter((g: ConversionGoal) => (g.contact_result || '').trim())
      .map((g: ConversionGoal) => ({
        value: g.id,
        label: g.name,
        desc: g.description,
      }))
  } finally {
    goalsLoading.value = false
  }
}

async function loadPrompts() {
  promptsLoading.value = true
  try {
    const { data } = await promptsApi.list({ page: 1, page_size: 200 })
    promptOptions.value = data.items
      .filter((p) => p.enabled)
      .map((p) => ({
        value: p.id,
        label: `${promptOriginLabel(p)} · ${p.name}${p.article_type ? ' · ' + p.article_type : ''}`,
        desc: p.description,
      }))
  } finally {
    promptsLoading.value = false
  }
}

function filterPrompt(input: string, opt: { label?: string; desc?: string }): boolean {
  const kw = input.toLowerCase()
  return (opt.label || '').toLowerCase().includes(kw) || (opt.desc || '').toLowerCase().includes(kw)
}

// 图库分类(供「配图来源=图库选图」选择)。含默认分类虚拟桶。
const imageCategories = ref<ImageCategory[]>([])
async function loadImageCategories() {
  try {
    const { data } = await galleryApi.listCategories()
    imageCategories.value = data.items
  } catch {
    // 静默,不影响生成
  }
}

onMounted(() => {
  loadPrompts()
  loadGroups()
  loadGoals()
  loadCategories()
  loadKnowledge()
  loadKnowledgeCategories()
  loadImageCategories()
  loadSensitiveTemplates()
  loadRuleTemplates()
  loadGenerationCapabilities()
  updateStack()
  window.addEventListener('resize', updateStack)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', updateStack)
})

// 单篇生成的输入校验(实时/后台共用)。标题可选，最终标题由正文完成后反推；
// 参数区缺必填时自动展开折叠面板，用户不用自己去找收起的表单项。
function validateInputs(): boolean {
  if (keywordSource.value === 'custom' && !customKeyword.value.trim()) {
    expandParamsPanel()
    message.warning('请在「生成参数明细」里填写一个自定义关键词(已为你展开)')
    return false
  }
  if (keywordSource.value === 'matrix' && !form.keyword_group_id) {
    expandParamsPanel()
    message.warning('请在「生成参数明细」里选择一个关键词矩阵(已为你展开)')
    return false
  }
  if (!form.prompt_template_id) {
    expandParamsPanel()
    message.warning('请在「生成参数明细」里选择一个提示词模板(已为你展开)')
    return false
  }
  return true
}

// 组装生成请求体(实时/后台共用),并记住本次字数。
function buildReq(): GenerateReq {
  // 知识库手动选择:仅 manual 且确实选了条目才带 id 数组;manual 但一个都没选 → 不传,等同自动。
  const knowledgeItemIds =
    form.use_rag && knowledgeMode.value === 'manual' && selectedKnowledgeIds.value.length
      ? selectedKnowledgeIds.value.slice()
      : undefined
  // 记住该租户本次输入的字数,下次进页面自动回填。
  saveLastWordCount(auth.user?.tenant_id, wordCount.value)
  // 自定义来源始终直接使用本次输入;矩阵来源若刚生成过工作标题,则复用那批标题
  // 围绕的长尾词,否则交给后端按随机/轮询从矩阵展开词里挑一个。
  const keywords = keywordSource.value === 'custom'
    ? [customKeyword.value.trim()]
    : (titleFocusKeyword.value ? [titleFocusKeyword.value] : undefined)
  return {
    ...form,
    keyword_group_id: keywordSource.value === 'matrix' ? form.keyword_group_id : undefined,
    keywords,
    keyword_pick: keywordSource.value === 'matrix' ? keywordPick.value : undefined,
    add_time_label: titleAddTimeLabel.value,
    optimize_title: titleOptimize.value,
    include_brand_in_title: titleIncludeBrand.value,
    // 显式带上 boolean,避免 undefined 落到 JSON 时被 Go pointer 解析成"不传"
    auto_cover: !!form.auto_cover,
    auto_inline: !!form.auto_inline,
    // 是否带联系方式:显式 boolean,默认 false
    include_contact_info: !!form.include_contact_info,
    // AI 生成摘要(可选):显式 boolean,默认 false=摘要留空
    generate_summary: !!form.generate_summary,
    // 敏感话术模板:所选模板 id,后端展开词表做 prompt 硬约束 + 出口确定性删除
    sensitive_template_ids: sensitiveTemplateIds.value.length ? sensitiveTemplateIds.value.slice() : undefined,
    // 生成字数:手动输入的单一目标字数转成字符串(空=用后端默认 1500-2000)
    word_count_range: wordCountToApi(wordCount.value),
    knowledge_item_ids: knowledgeItemIds,
    // 面向客户二次分析:显式 boolean
    analyze_target_customer: keywordSource.value === 'matrix' && !!form.analyze_target_customer,
    optimize_for_llm: !!form.optimize_for_llm,
  }
}

async function onStart() {
  if (!validateInputs()) {
    return
  }
  // 转化目标可选:不选则文章结尾不插入 CTA(后端 generation 已对空目标安全降级)。
  output.value = ''
  tokens.value = []
  finishReason.value = ''
  errorMsg.value = ''
  finalTitleMarkerSeen.value = false
  currentStage.value = 'draft'
  generationResult.value = null
  meta.value = null
  savedID.value = 0
  running.value = true
  aborter = new AbortController()

  const req = buildReq()

  try {
    const result = await generateArticleStream(req, onEvent, aborter.signal)
    if (result.queued && result.batch_task_id) {
      notification.info({
        message: '已进入企业生成队列',
        description: '同一企业一次只生成一篇，当前任务将在前序文章完成后自动开始。',
        placement: 'topRight',
        duration: 5,
      })
      startBgPoll(result.batch_task_id)
    }
  } catch (e) {
    if ((e as Error).name === 'AbortError') {
      message.info('已停止')
    } else {
      errorMsg.value = (e as Error).message
    }
  } finally {
    running.value = false
    aborter = null
  }
}

function onStop() {
  aborter?.abort()
}

// 后台生成:提交后立即返回,客户可关闭页面;后台 worker 异步生成,完成后文章进入文章列表。
async function onStartAsync() {
  if (!validateInputs()) {
    return
  }
  bgSubmitting.value = true
  bgArticleID.value = 0
  try {
    const { data } = await generateArticleAsync(buildReq())
    notification.success({
      message: '已提交后台生成',
      description: '可关闭本页,系统将在后台生成,稍后到文章列表查看。',
      placement: 'topRight',
      duration: 4.5,
    })
    startBgPoll(data.batch_task_id)
  } catch (e) {
    if (!isInsufficientCreditsError(e)) {
      notification.error({
        message: '提交失败',
        description: (e as Error)?.message || '请稍后重试',
        placement: 'topRight',
        duration: 6,
      })
    }
  } finally {
    bgSubmitting.value = false
  }
}

// 轮询后台任务状态(仅在本页时;离开页面不影响后台生成,回来/去文章列表即可看到结果)。
function startBgPoll(id: number) {
  stopBgPoll()
  bgTask.value = null
  bgArticleID.value = 0
  let ticks = 0
  const poll = async () => {
    ticks++
    try {
      const { data } = await batchTasksApi.get(id)
      bgTask.value = data
      if (data.status === 'done' || data.status === 'failed' || data.status === 'canceled') {
        stopBgPoll()
        // 非空但疑似截断/计费暂缓的结果会计入任务失败，却仍保留为草稿；终态都尝试取回文章。
        try {
          const r = await articlesApi.list({ batch_task_id: id, page: 1, page_size: 1 })
          if (r.data.items.length) bgArticleID.value = r.data.items[0].id
        } catch {
          // 忽略:用户仍可去文章列表查看
        }
        if (data.status === 'done' && data.succeeded > 0) {
          notification.success({
            message: '后台生成完成',
            description: '文章已生成,可在文章列表查看。',
            placement: 'topRight',
            duration: 4.5,
          })
        } else if (data.status === 'failed' || (data.status === 'done' && data.failed > 0)) {
          notification.warning({
            message: '后台生成未成功',
            description: bgArticleID.value
              ? '模型已返回非空结果，但未通过完整性或计费检查；文章已保留为草稿。'
              : '模型接口失败或未返回内容，本次没有产生文章。',
            placement: 'topRight',
            duration: 6,
          })
        }
      }
    } catch {
      // 轮询失败不致命:停轮询,用户可去文章列表查看。
      stopBgPoll()
    }
    // 兜底:最多轮询 ~10 分钟(单篇上限 5min + 配图余量),避免无限轮询。
    if (ticks > 200) stopBgPoll()
  }
  void poll()
  bgPollTimer = setInterval(poll, 3000)
}

function onEvent(ev: SseEvent) {
  switch (ev.type) {
    case 'start':
      meta.value = { rag_used: ev.rag_used }
      break
    case 'stage':
      currentStage.value = ev.stage
      finishReason.value = ''
      finalTitleMarkerSeen.value = false
      if (ev.reset) {
        output.value = ''
        tokens.value = []
      }
      break
    case 'delta':
      {
        if (finalTitleMarkerSeen.value) break
        const next = output.value + ev.text
        const markerAt = next.indexOf('<!--FINAL_TITLE:')
        if (markerAt >= 0) {
          // 最终标题标记是同一次正文调用的内部元数据，不在实时正文区展示。
          finalTitleMarkerSeen.value = true
          output.value = next.slice(0, markerAt).trimEnd()
          tokens.value = [output.value]
        } else {
          output.value = next
          tokens.value.push(ev.text)
        }
      }
      break
    case 'finish':
      finishReason.value = ev.reason
      break
    case 'done':
      savedID.value = ev.article_id
      generationResult.value = ev
      if (ev.title) form.title = ev.title
      if (ev.content) {
        output.value = ev.content
        tokens.value = [ev.content]
      }
      if (ev.article_id) {
        const hasQualityWarnings = !!ev.quality_warnings?.length
        const notify = !ev.complete || ev.status === 'draft'
          ? notification.warning
          : (ev.within_range ? notification.success : notification.warning)
        const resultMessage = ev.rewrite_status === 'failed'
          ? '二次优化失败，已保留初稿'
          : hasQualityWarnings
            ? '文章已生成（存在非阻断提示）'
            : (!ev.complete ? '文章疑似未完整，已保留草稿' : (ev.within_range ? '文章已生成' : '文章已生成，字数有偏差'))
        notify({
          message: resultMessage,
          description: ev.warning || ev.quality_warnings?.join('；') || `保存为文章 #${ev.article_id}，正文 ${ev.visible_word_count} 字`,
          placement: 'topRight',
          duration: 4.5,
        })
      }
      break
    case 'error':
      errorMsg.value = ev.message
      notification.error({
        message: '生成失败',
        description: ev.message,
        placement: 'topRight',
        duration: 6,
      })
      break
  }
}

// 自动滚到底
watch(() => tokens.value.length, async () => {
  await nextTick()
  if (outputEl.value) outputEl.value.scrollTop = outputEl.value.scrollHeight
})

// 用户离开页面 / 路由切换:取消正在跑的 SSE(避免 server 端空转 + token 浪费),并停掉后台轮询。
// 注意:仅停【前端轮询】,后台生成任务仍在服务端继续,客户回到文章列表即可看到结果。
onBeforeUnmount(() => {
  aborter?.abort()
  stopBgPoll()
})
</script>

<style scoped>
/* 文章规则模板选择条:下拉占满剩余宽度 + 存为模板按钮 */
.rule-bar {
  display: flex;
  gap: 8px;
  align-items: center;
}
/* 生成参数明细折叠区:去掉 ghost collapse 的默认内边距,视觉上与普通表单项对齐 */
.params-collapse {
  margin-bottom: 8px;
}
.params-collapse :deep(.ant-collapse-header) {
  padding: 6px 0 !important;
  align-items: center;
}
.params-collapse :deep(.ant-collapse-content-box) {
  padding: 8px 0 0 !important;
}
.params-collapse__title {
  font-weight: 600;
  color: var(--g-text-1);
}
.params-collapse__hint {
  margin-left: 8px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.label-help {
  margin-left: 4px;
  color: var(--g-text-3, #94a3b8);
  font-size: 13px;
}
.output-head {
  display: flex;
  align-items: center;
  gap: 12px;
  justify-content: space-between;
}
.output-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--g-fs-xs);
  color: var(--g-primary-active);
  font-weight: var(--g-fw-medium);
  padding: 2px 10px;
  border-radius: var(--g-radius-pill);
  background: var(--g-primary-bg-2);
}
.output-status__sub {
  color: var(--g-text-3);
  font-weight: var(--g-fw-normal);
}
.output-status--done {
  background: #d1fae5;
  color: #047857;
}

.output-pane {
  /* 高度由父 splitter-pane / pane-card 共同 flex 决定;这里给 min/max 兜底 */
  flex: 1 1 auto;
  min-height: 480px;
  overflow-y: auto;
  background: #fafbff;
  padding: 20px 24px;
}
.thinking-row {
  padding: 8px 0;
}
.stream-text {
  white-space: pre-wrap;
  word-break: break-word;
  font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Microsoft YaHei', sans-serif;
  line-height: 1.75;
  font-size: var(--g-fs-md);
  color: var(--g-text-1);
}

.title-opt-row {
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.title-opt-row__label {
  font-size: 13px;
  color: var(--g-text-1);
  font-weight: 500;
}
.title-opt-row__hint {
  font-size: 12px;
  color: var(--g-text-4);
  flex: 1;
  min-width: 200px;
}

.title-candidates {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.title-candidates__hint {
  width: 100%;
  font-size: 12px;
  color: var(--g-text-3);
  margin-bottom: 4px;
}
.title-candidate-tag {
  cursor: pointer;
  user-select: none;
  white-space: normal;
  line-height: 1.6;
  padding: 4px 10px;
  font-size: 13px;
  max-width: 100%;
}
.title-candidate-tag:hover {
  border-color: var(--g-primary);
  color: var(--g-primary);
}

.prompt-opt__title {
  font-size: 14px;
  color: var(--g-text-1);
}
.prompt-opt__desc {
  font-size: 12px;
  color: var(--g-text-4);
  margin-top: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 360px;
}
.link-blue {
  color: var(--g-primary);
  cursor: pointer;
}
.link-blue:hover { color: var(--g-primary-hover); }

/* ─── 两栏 splitter ─── */
.splitter-wrap {
  /* 左右等高:固定高度由视口决定,内部 pane 通过 flex 填充 */
  display: flex;
  align-items: stretch;
  height: calc(100vh - 200px);
  min-height: 520px;
}
@media (max-width: 900px) {
  .splitter-wrap { flex-direction: column; gap: 16px; height: auto; }
}
.splitter-pane {
  min-width: 0;            /* 让内部 Card 不撑破栅格 */
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.splitter-pane--left {
  /* 左侧表单可滚 — 内容太长(开了 RAG / 自动配图说明)不会撑出页面 */
  overflow: hidden;
}
.splitter-pane--right {
  overflow: hidden;
}
/* 两侧 a-card 都占满 pane 高度,内部再用 flex 让 body 滚动 */
.pane-card {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
}
.pane-card :deep(.ant-card-body) {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.pane-card--scroll :deep(.ant-card-body) {
  overflow-y: auto;
}
.splitter-bar {
  flex: 0 0 12px;
  cursor: col-resize;
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  user-select: none;
  outline: none;
}
.splitter-bar::before {
  content: '';
  position: absolute;
  top: 8px;
  bottom: 8px;
  left: 50%;
  transform: translateX(-50%);
  width: 1px;
  background: var(--g-border);
  transition: background var(--g-trans-fast);
}
.splitter-bar:hover::before,
.splitter-bar.active::before,
.splitter-bar:focus-visible::before {
  background: var(--g-primary);
  width: 2px;
}
.splitter-grip {
  position: relative;
  z-index: 1;
  width: 4px;
  height: 36px;
  border-radius: 999px;
  background: var(--g-border-strong);
  transition: background var(--g-trans-fast);
}
.splitter-bar:hover .splitter-grip,
.splitter-bar.active .splitter-grip,
.splitter-bar:focus-visible .splitter-grip {
  background: var(--g-primary);
}
@media (max-width: 480px) {
  .splitter-wrap { min-height: 0; }
  .splitter-bar { display: none; }
  .pane-card :deep(.ant-card-body) { padding: 14px !important; }
  .title-opt-row { align-items: flex-start; flex-direction: column; }
  .title-opt-row__hint { min-width: 0; }
}
</style>
