<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="04 内容发布"
      title="自媒体账号"
      :subtitle="authStore.readOnly ? '查看企业全部自媒体账号和发布记录；只能登录并维护自己创建的账号' : '登录你的自媒体账号(百家号 / 今日头条 / 知乎等),把已审批的文章一键发布到各平台'"
    />

    <!-- 未开通防御:直达 URL 进来也给空态 -->
    <a-result
      v-if="!enabled"
      status="info"
      title="功能未开通"
      sub-title="「自媒体发文」尚未为贵企业开通,如需使用请联系平台运营方"
    />

    <template v-else>
      <a-alert
        v-if="!onlinePublishEnabled"
        type="warning"
        show-icon
        class="mb-3"
        message="当前仅支持线下桌面客户端发布与登录，不支持线上发布"
        :description="onlinePublishDisabledReason"
      />

      <a-card>
      <a-tabs v-model:active-key="activeTab" @change="onTabChange">
        <!-- ── 账号 ── -->
        <a-tab-pane key="accounts" tab="账号">
          <div class="flex-between mb-3">
            <span class="text-gray-400 text-xs">
              登录后系统会加密保存登录态,后续发文复用;同一平台可登录多个账号;成员可查看企业全部账号,但只能重新登录自己创建的账号
            </span>
            <a-space>
              <a-button :loading="accountsLoading" @click="loadAccounts">刷新</a-button>
              <a-button v-if="authStore.canBindSelfMedia" type="primary" @click="onAddAccount">
                <template #icon><i class="i-mdi-plus" /></template>
                登录添加账号
              </a-button>
            </a-space>
          </div>

          <a-table
            :columns="accountColumns"
            :data-source="accounts"
            :loading="accountsLoading"
            row-key="id"
            :pagination="false"
            :scroll="accountTableScroll"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'platform'">
                <div class="sm-platform-cell">
                  <span>{{ platformName(record.platform_code) }}</span>
                  <span v-if="platformPublishHint(record.platform_code)" class="sm-platform-hint">
                    {{ platformPublishHint(record.platform_code) }}
                  </span>
                </div>
              </template>
              <template v-else-if="column.key === 'aiSource'">
                <span class="sm-ai-source">{{ formatAISourceLabels(record.platform_code) }}</span>
              </template>
              <template v-else-if="column.key === 'name'">
                <a-typography-text
                  class="sm-acc-name"
                  :content="record.account_name || record.login_name || ('账号 #' + record.id)"
                  :editable="authStore.canManage ? {
                    tooltip: '点击改备注名',
                    maxlength: 120,
                    onChange: (val: string) => onRenameAccount(record, val),
                  } : false"
                />
              </template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="statusColor(record.status)" :bordered="false">
                  {{ statusLabel(record.status) }}
                </a-tag>
                <a-tooltip v-if="record.last_check_note" :title="record.last_check_note">
                  <i class="i-mdi-information-outline ml-1 text-gray-400" />
                </a-tooltip>
              </template>
              <template v-else-if="column.key === 'proxy'">
                <!-- 该账号发文时的出口代理 IP(脱敏只读):让企业知道自己账号从哪个 IP 出去,
                     与 AI 测评页「出口 IP」同语义。未分配=首次发文时系统自动分配,不预占共享池。 -->
                <template v-if="record.proxy">
                  <span class="sm-proxy-ip">{{ record.proxy.ip }}</span>
                  <span v-if="record.proxy.location" class="sm-proxy-loc">· {{ record.proxy.location }}</span>
                  <a-tooltip v-if="record.proxy.status !== 'healthy'" title="该代理当前不可用,下次发文将自动更换出口">
                    <i class="i-mdi-alert-circle-outline ml-1" style="color: #faad14" />
                  </a-tooltip>
                </template>
                <span v-else class="sm-proxy-none">发文时自动分配</span>
              </template>
              <template v-else-if="column.key === 'dailyLimit'">
                <a-input-number
                  v-if="authStore.canManage"
                  v-model:value="record.daily_publish_limit"
                  :min="0"
                  :max="1000"
                  :precision="0"
                  size="small"
                  style="width: 84px"
                  :disabled="savingLimitIds.includes(record.id)"
                  @blur="() => onSaveDailyLimit(record)"
                  @press-enter="() => onSaveDailyLimit(record)"
                />
                <span v-else>{{ record.daily_publish_limit ?? 0 }}</span>
                <span class="sm-limit-hint">{{ (record.daily_publish_limit ?? 0) > 0 ? '篇/天' : '不限' }}</span>
              </template>
              <template v-else-if="column.key === 'lastCheck'">
                {{ fmtShort(record.last_check_at) }}
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space :size="4" wrap>
                  <a-tooltip v-if="authStore.canManage" :title="!onlinePublishEnabled ? ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP : undefined">
                    <a-button type="link" size="small" :disabled="!onlinePublishEnabled" @click="onOpenPlatform(record)">打开平台</a-button>
                  </a-tooltip>
                  <a-button
                    v-if="authStore.canManage && platformOf(record.platform_code)?.account_config_fields?.length"
                    type="link"
                    size="small"
                    @click="onConfigureAccount(record)"
                  >发布参数</a-button>
                  <a-tooltip v-if="authStore.canManage && canDryRun(record)" :title="!onlinePublishEnabled ? ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP : undefined">
                    <a-button
                      type="link"
                      size="small"
                      :disabled="!onlinePublishEnabled"
                      @click="onOpenDryRun(record)"
                    >测试填表</a-button>
                  </a-tooltip>
                  <a-tooltip v-if="canRelogin(record)" :title="!onlinePublishEnabled ? ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP : undefined">
                    <a-button type="link" size="small" :disabled="!onlinePublishEnabled" @click="onRelogin(record)">重新登录</a-button>
                  </a-tooltip>
                  <a-tooltip v-if="authStore.canManage" :title="!onlinePublishEnabled ? ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP : undefined">
                    <a-button
                      type="link"
                      size="small"
                      :disabled="!onlinePublishEnabled"
                      :loading="checkingIds.includes(record.id)"
                      @click="onCheck(record)"
                    >活性检测</a-button>
                  </a-tooltip>
                  <a-popconfirm v-if="authStore.canManage" title="删除后该账号将不再可用于发文,确认删除?" @confirm="onDeleteAccount(record)">
                    <a-button type="link" size="small" danger>删除</a-button>
                  </a-popconfirm>
                </a-space>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- ── 发布记录 ── -->
        <a-tab-pane key="records" tab="发布记录">
          <div class="flex-between mb-3">
            <a-space wrap>
              <a-select v-model:value="recordFilter.platform_code" allow-clear placeholder="平台" style="width: 150px" @change="onRecordFilterChange">
                <a-select-option v-for="p in platforms" :key="p.code" :value="p.code">{{ p.name }}</a-select-option>
              </a-select>
              <a-select v-if="authStore.canManage" v-model:value="recordFilter.status" allow-clear placeholder="状态" style="width: 130px" @change="onRecordFilterChange">
                <a-select-option value="pending">排队中</a-select-option>
                <a-select-option value="running">发布中</a-select-option>
                <a-select-option value="success">已发布</a-select-option>
                <a-select-option value="failed">失败</a-select-option>
                <a-select-option value="unknown">结果待核验</a-select-option>
              </a-select>
              <a-range-picker
                v-model:value="recordFilter.date_range"
                value-format="YYYY-MM-DD"
                :placeholder="['开始日期', '结束日期']"
                :presets="recordDatePresets"
                allow-clear
                style="width: 240px"
                @change="onRecordFilterChange"
              />
              <a-button :loading="recordsLoading" @click="reloadRecords">刷新</a-button>
              <a-divider v-if="authStore.canManage" type="vertical" style="height: 22px" />
              <a-popconfirm
                v-if="authStore.canManage"
                title="停止全部「排队中」的发布任务?(不受当前状态筛选影响;已开始发布 / 已完成的不受影响;若已选平台则只停该平台)"
                ok-text="全部停止"
                cancel-text="取消"
                @confirm="onCancelAllPending"
              >
                <a-button danger :loading="cancelAllLoading">停止全部排队中</a-button>
              </a-popconfirm>
              <a-popconfirm
                v-if="authStore.canManage"
                title="删除全部可安全删除的失败记录?(不受当前状态筛选影响;存在最终提交/平台回执、一次性验收及其它状态的记录会保留;若已选平台则只删该平台)此操作不可恢复"
                ok-text="全部删除"
                cancel-text="取消"
                @confirm="onDeleteAllFailed"
              >
                <a-button danger :loading="deleteFailedLoading">删除全部失败</a-button>
              </a-popconfirm>
            </a-space>
            <a-button v-if="authStore.canManage" type="primary" :disabled="!accounts.length" @click="publishOpen = true">
              <template #icon><i class="i-mdi-send" /></template>
              选文发布
            </a-button>
          </div>

          <!-- 多选批量操作条:勾选后出现 -->
          <div v-if="authStore.canManage && selectedRowKeys.length" class="sm-batch-bar mb-3">
            <span class="sm-batch-bar__count">已选 {{ selectedRowKeys.length }} 项</span>
            <a-space :size="8">
              <a-popconfirm
                title="批量删除所选任务?发布中的将被中断并删除；存在最终提交/平台回执、已发布等受保护记录会自动跳过。此操作不可恢复"
                ok-text="删除"
                cancel-text="取消"
                @confirm="onBatchDelete"
              >
                <a-button danger size="small" :loading="batchDeleting">批量删除 / 中断</a-button>
              </a-popconfirm>
              <a-button size="small" @click="clearSelection">取消选择</a-button>
            </a-space>
          </div>

          <a-table
            :columns="recordColumns"
            :data-source="records"
            :loading="recordsLoading"
            row-key="id"
            :row-selection="authStore.canManage ? rowSelection : undefined"
            :pagination="{
              current: recordPage,
              pageSize: recordPageSize,
              total: recordTotal,
              showSizeChanger: true,
              showTotal: (n: number) => `共 ${n} 条`,
              onChange: (p: number, ps: number) => { recordPage = p; recordPageSize = ps; reloadRecords() },
            }"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'article'">
                <a class="sm-link" :title="record.article_title || ('文章 #' + record.article_id)" @click="goArticle(record)">
                  {{ record.article_title || ('文章 #' + record.article_id) }}
                </a>
              </template>
              <template v-else-if="column.key === 'platform'">
                {{ record.extra?.platform_name || platformName(record.platform_code) }}
              </template>
              <template v-else-if="column.key === 'account'">
                {{ record.extra?.account_name || '—' }}
              </template>
              <template v-else-if="column.key === 'channel'">
                <a-tag :color="record.execution_channel === 'desktop' ? 'blue' : 'default'" :bordered="false">
                  {{ record.execution_channel === 'desktop' ? '桌面版' : '线上' }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="recordStatusColor(record.status)" :bordered="false">
                  {{ recordDisplayStatus(record) }}
                </a-tag>
                <a-tooltip v-if="displayErrorMessage(record)" :title="displayErrorMessage(record)">
                  <i class="i-mdi-alert-circle-outline ml-1 text-red-400" />
                </a-tooltip>
                <a-tag v-if="record.control_mode === 'manual'" color="gold" :bordered="false">人工介入中</a-tag>
                <a-tag v-else-if="record.control_mode === 'human_active'" color="gold" :bordered="false">人工操作中</a-tag>
                <a-tag v-else-if="record.control_mode === 'resume_validating'" color="cyan" :bordered="false">恢复校验</a-tag>
                <a-tag v-else-if="record.control_mode === 'final_submitting'" color="purple" :bordered="false">最终提交</a-tag>
              </template>
              <template v-else-if="column.key === 'step'">
                <a-tooltip v-if="record.status === 'failed' && displayErrorMessage(record)" :title="displayErrorMessage(record)">
                  <span class="sm-step sm-step--error">{{ errorLabel(record) }}</span>
                </a-tooltip>
                <span v-else class="sm-step">
                  {{ record.current_step || record.extra?.current_step || '—' }}
                  <small v-if="record.current_agent" class="sm-step-agent">
                    {{ record.current_agent }}
                    <template v-if="record.execution_channel === 'desktop' && record.status === 'running'">
                      · {{ record.progress_percent || 0 }}%
                    </template>
                  </small>
                </span>
              </template>
              <template v-else-if="column.key === 'time'">
                <div class="sm-time">
                  <span class="sm-time__main" :title="'创建时间 ' + fmtTime(record.created_at)">{{ fmtTime(record.created_at) }}</span>
                  <span
                    v-if="record.scheduled_at && (record.status === 'pending' || record.status === 'running')"
                    class="sm-time__sub"
                    :title="'计划开始时间 ' + fmtTime(record.scheduled_at)"
                  >计划 {{ fmtTime(record.scheduled_at) }}</span>
                  <span
                    v-if="record.status === 'success' && record.published_at"
                    class="sm-time__sub"
                    :title="'发布时间 ' + fmtTime(record.published_at)"
                  >发布 {{ fmtTime(record.published_at) }}</span>
                </div>
              </template>
              <template v-else-if="column.key === 'url'">
                <a-space :size="6">
                  <a v-if="record.status === 'success' && safeUrl(record.published_url)" :href="safeUrl(record.published_url)" target="_blank" rel="noopener">打开</a>
                  <a-tooltip v-if="record.status === 'success' && safeUrl(record.extra?.preview_url)" title="审核中预览:需在已登录该自媒体账号的浏览器里打开;公开链接审核通过后生效">
                    <a :href="safeUrl(record.extra?.preview_url)" target="_blank" rel="noopener">审核中预览</a>
                  </a-tooltip>
                  <span v-if="record.status !== 'success' || (!safeUrl(record.published_url) && !safeUrl(record.extra?.preview_url))" class="text-gray-400">—</span>
                </a-space>
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space :size="4">
                  <a-button type="link" size="small" @click="openLive(record)">
                    {{ authStore.canManage && record.status === 'running' && record.execution_channel !== 'desktop' ? '查看实时' : '详情' }}
                  </a-button>
                  <a-button v-if="authStore.canManage && canRetry(record)" type="link" size="small" :loading="retryingIds.includes(record.id)" @click="onRetry(record)">重试</a-button>
                  <a-button v-if="authStore.canManage && canManualReview(record)" type="link" size="small" @click="openManualReview(record)">{{ manualReviewButtonLabel(record) }}</a-button>
                  <a-button v-if="authStore.canManage && canManualRetry(record)" type="link" size="small" :loading="retryingIds.includes(record.id)" @click="openManualRetry(record)">手动重发</a-button>
                  <a-button v-if="authStore.canManage && canPreSubmitReview(record)" type="link" size="small" @click="openPreSubmitReview(record)">核对草稿后申请新 dry-run</a-button>
                  <a-button
                    v-if="authStore.canManage && canSwitchChannel(record)"
                    type="link"
                    size="small"
                    :loading="channelSwitchingIds.includes(record.id)"
                    @click="onSwitchChannel(record)"
                  >切到{{ record.execution_channel === 'desktop' ? '线上' : '桌面' }}</a-button>
                  <!-- 失败现场调试包:仅超管代入(debug_bundle_available)显示 -->
                  <a-button v-if="authStore.canManage && record.status === 'failed' && record.debug_bundle_available" type="link" size="small" :loading="downloadingDebugIds.includes(record.id)" @click="onDownloadDebug(record)">调试包</a-button>
                  <!-- 排队中:取消(从队列移除,不再发布) -->
                  <a-popconfirm
                    v-if="authStore.canManage && record.status === 'pending'"
                    title="取消这条排队中的任务?取消后不会再发布"
                    ok-text="取消任务"
                    cancel-text="返回"
                    @confirm="onDeleteRecord(record)"
                  >
                    <a-button type="link" size="small" danger :loading="deletingIds.includes(record.id)">取消</a-button>
                  </a-popconfirm>
                  <!-- 发布中:中断并删除 -->
                  <a-popconfirm
                    v-else-if="authStore.canManage && record.status === 'running' && !isAcceptanceRecord(record)"
                    :title="record.execution_channel === 'desktop'
                      ? '请求桌面客户端安全停止？检查点前停止会取消任务；检查点后将保留为结果待核验，防止重复发布。'
                      : '中断并删除？仅最终提交检查点前允许中断；检查点已经写入时服务端会保留记录并要求人工核验。后台资源最长需数分钟才完全释放。'"
                    :ok-text="record.execution_channel === 'desktop' ? '请求安全停止' : '中断并删除'"
                    cancel-text="返回"
                    @confirm="onDeleteRecord(record)"
                  >
                    <a-button type="link" size="small" danger :loading="deletingIds.includes(record.id)">
                      {{ record.execution_channel === 'desktop' ? '安全停止' : '中断并删除' }}
                    </a-button>
                  </a-popconfirm>
                  <!-- 失败:删除 -->
                  <a-popconfirm
                    v-else-if="authStore.canManage && record.status === 'failed' && !isAcceptanceRecord(record) && !finalSubmitProtected(record) && !isDesktopPreSubmitFailure(record)"
                    title="确认删除这条失败记录?删除后不可恢复"
                    ok-text="删除"
                    cancel-text="取消"
                    @confirm="onDeleteRecord(record)"
                  >
                    <a-button type="link" size="small" danger :loading="deletingIds.includes(record.id)">删除</a-button>
                  </a-popconfirm>
                  <a-tooltip
                    v-else-if="record.status === 'failed' && finalSubmitProtected(record)"
                    :title="manualActionHint(record)"
                  >
                    <span class="sm-success-note">{{ record.manual_review_actions?.review_kind === 'pre_submit_after_manual_retry' ? '待再次核验' : record.extra?.manual_review?.outcome === 'failed' ? '未确认收稿' : '需人工处理' }}</span>
                  </a-tooltip>
                  <!-- 已发布:发布凭证不可删,给出说明消除「为什么删不掉」的困惑 -->
                  <a-tooltip v-else-if="record.status === 'success'" title="已发布记录是发布凭证,不可删除">
                    <span class="sm-success-note">已发布</span>
                  </a-tooltip>
                  <a-tooltip v-else-if="record.status === 'unknown'" :title="verificationDescription(record)">
                    <span class="sm-success-note">{{ recordDisplayStatus(record) }}</span>
                  </a-tooltip>
                </a-space>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- ── 发布设置 ── -->
        <a-tab-pane v-if="authStore.canManage" key="settings" tab="发布设置">
          <a-spin :spinning="settingsLoading">
            <div class="sm-settings">
              <a-form :label-col="{ style: { width: '96px' } }" :wrapper-col="{ flex: 'auto' }">
                <a-form-item label="文章去重">
                  <a-radio-group
                    v-model:value="dedupMode"
                    button-style="solid"
                    :disabled="settingsSaving"
                    @change="onDedupChange"
                  >
                    <a-radio-button value="all">全部去重</a-radio-button>
                    <a-radio-button value="per_platform">单平台去重</a-radio-button>
                    <a-radio-button value="none">不去重</a-radio-button>
                  </a-radio-group>
                  <div class="sm-set-hint">{{ dedupHint }}</div>
                </a-form-item>

                <a-form-item label="账号失败转投">
                  <a-switch
                    v-model:checked="accountFailover"
                    :disabled="settingsSaving"
                    checked-children="开"
                    un-checked-children="关"
                    @change="onFailoverChange"
                  />
                  <span class="sm-switch-label">{{ accountFailover ? '已开启:失败自动换同平台其它账号重试' : '已关闭:发文失败即止' }}</span>
                  <div class="sm-set-hint">{{ FAILOVER_HINT }}</div>
                </a-form-item>

                <a-form-item label="配图未就绪仍发">
                  <a-switch
                    v-model:checked="autoPublishWhenUnready"
                    :disabled="settingsSaving"
                    checked-children="开"
                    un-checked-children="关"
                    @change="onAutoPublishWhenUnreadyChange"
                  />
                  <span class="sm-switch-label">{{ autoPublishWhenUnready ? '已开启:配图未就绪也强行发出(可能少图)' : '已关闭:配图未就绪则跳过不发(默认)' }}</span>
                  <div class="sm-set-hint">{{ AUTO_PUBLISH_UNREADY_HINT }}</div>
                </a-form-item>
              </a-form>
              <a-alert
                type="info"
                show-icon
                class="sm-set-tip"
                message="为什么要去重?"
                description="同一篇商业软文被一键发到多个平台时,大模型和平台风控很容易把这种『全网重复内容』判成垃圾推广 / 商业软文,反而拉低 GEO 效果。开启去重可以避免重复内容反噬;想覆盖多个平台时,建议为每个平台分别生成不同的文章。"
              />
            </div>
          </a-spin>
        </a-tab-pane>
      </a-tabs>
    </a-card>
    </template>

    <!-- 登录 modal:reloginAccount 为空=新增账号;非空=重新登录刷新该账号 -->
    <SelfMediaLoginModal
      v-if="authStore.canBindSelfMedia"
      v-model:open="loginOpen"
      :platforms="platforms"
      :relogin-account="reloginAccount"
      :online-publish-enabled="onlinePublishEnabled"
      :online-publish-disabled-reason="onlinePublishDisabledReason"
      @logged-in="loadAccounts"
    />

    <!-- 使用账号已保存登录态打开平台,用户自行操作；关闭方式决定是否回写本次登录态。 -->
    <SelfMediaPlatformModal
      v-if="authStore.canManage"
      v-model:open="platformOpen"
      :account="platformAccount"
      :platform-name="platformAccount ? platformName(platformAccount.platform_code) : ''"
      @saved="loadAccounts"
    />

    <SelfMediaConfigModal
      v-if="authStore.canManage"
      v-model:open="configOpen"
      :account="configAccount"
      :platform="configAccount ? platformOf(configAccount.platform_code) : null"
      @saved="onConfigSaved"
    />

    <a-modal
      v-if="authStore.canManage"
      v-model:open="dryRunOpen"
      title="测试平台填表"
      ok-text="开始测试"
      cancel-text="取消"
      :confirm-loading="dryRunLoading"
      :cancel-button-props="{ disabled: dryRunLoading }"
      :mask-closable="!dryRunLoading"
      :closable="!dryRunLoading"
      @ok="onSubmitDryRun"
    >
      <a-alert
        type="info"
        show-icon
        message="仅填写真站表单并检查最终发布按钮，不会点击提交，也不会创建发布记录。"
        class="mb-3"
      />
      <a-form layout="vertical">
        <a-form-item label="已审核文章 ID" required>
          <a-input-number
            v-model:value="dryRunArticleID"
            :min="1"
            :precision="0"
            style="width: 100%"
            placeholder="请输入用于验收的文章 ID"
          />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal
      v-if="authStore.canManage && localDouyinInspectEnabled"
      :open="!!dryRunInspectionID"
      title="抖音发布前页面检查"
      :width="1100"
      :mask-closable="false"
      :closable="false"
      :keyboard="false"
      :footer="null"
    >
      <a-alert
        type="warning"
        show-icon
        class="mb-3"
        message="已停在最终发布按钮前；画面只读，请勿在抖音站点点击发布。"
        description="检查完成后点击“结束查看”以关闭浏览器页面并释放账号。页面最多保留 15 分钟。"
      />
      <SelfMediaBrowserViewer
        v-if="dryRunInspectionID"
        :ws-url="buildDryRunInspectionViewerWsUrl(dryRunInspectionID)"
        :readonly="true"
      />
      <div class="sm-inspection-actions">
        <a-button type="primary" :loading="dryRunInspectionClosing" @click="onCloseDryRunInspection">结束查看</a-button>
      </div>
    </a-modal>

    <!-- 选文发布 modal -->
    <SelfMediaPublishModal
      v-if="authStore.canManage"
      v-model:open="publishOpen"
      :platforms="platforms"
      :accounts="accounts"
      :online-publish-enabled="onlinePublishEnabled"
      :online-publish-disabled-reason="onlinePublishDisabledReason"
      @submitted="onPublished"
    />

    <!-- 发布详情 drawer:排队等待 / 实时画面(只读或手动重试人工介入) / 成功结果 / 失败原因 -->
    <a-drawer
      :open="liveOpen"
      title="发布详情"
      placement="right"
      :width="980"
      @close="onLiveCloseRequest"
    >
      <template v-if="liveRecord">
        <div class="sm-live-head">
          <div>
            <div class="sm-live-title">{{ liveRecord.article_title || ('文章 #' + liveRecord.article_id) }}</div>
            <div class="sm-live-sub">
              {{ liveRecord.extra?.platform_name || platformName(liveRecord.platform_code) }}
              · {{ liveRecord.extra?.account_name || '—' }}
            </div>
          </div>
          <a-tag :color="recordStatusColor(liveStatus)" :bordered="false">{{ recordDisplayStatus(liveRecord) }}</a-tag>
        </div>

        <!-- 排队中:还没轮到发布通道,开始后自动接入实时画面(列表 3s 轮询会把状态推进来) -->
        <div v-if="liveStatus === 'pending'" class="sm-live-step">
          <a-spin size="small" />
          <span v-if="liveRecord.scheduled_at">
            {{ liveRecord.extra?.current_step || `定时等待中，计划 ${fmtTime(liveRecord.scheduled_at)} 开始` }}；开始后这里会自动{{ authStore.canManage ? '接入实时画面' : '更新状态和进度' }}。
          </span>
          <span v-else-if="liveRecord.execution_channel === 'desktop'">等待企业媒体矩阵客户端领取；客户端离线时会持续等待，不会切换到线上发布。</span>
          <span v-else-if="authStore.readOnly">排队中…系统按发布通道空闲情况依次开始；开始后这里会自动更新状态和进度。</span>
          <span v-else>排队中…系统按发布通道空闲情况依次开始(同企业同一时刻只发一篇);开始后这里会自动接入实时画面,可保持本窗口打开等待。</span>
        </div>

        <!-- 发布中:实时画面 -->
        <div v-else-if="liveStatus === 'running'">
          <div class="sm-live-step">
            <a-spin size="small" />
            <span>{{ liveCurrentStep || '正在发布…' }}</span>
          </div>
          <a-alert
            v-if="authStore.readOnly"
            type="info"
            show-icon
            class="sm-live-readonly-tip"
            message="任务正在发布"
            description="可在此查看当前步骤和进度；实时发布画面仅企业管理员可查看。"
          />
          <template v-else>
            <a-alert
              v-if="liveRecord.execution_channel === 'desktop'"
              type="info"
              show-icon
              class="sm-live-readonly-tip"
              message="任务正在企业桌面版的可见 Chrome 中执行"
              :description="`${liveRecord.current_agent || 'PublishCoordinator'} · ${controlModeText(liveRecord.control_mode)}。人工请直接在执行任务的桌面浏览器中介入。`"
            />
            <a-alert
              v-else-if="!canOnlineIntervention"
              type="info"
              show-icon
              class="sm-live-readonly-tip"
              message="这是发布过程的实时画面（只读）"
              description="标题、正文、封面、插图都由系统自动填写并发布,无需在此画面手动点击或上传。画面中若短暂出现红色提示(如封面未设置)属于自动流程的中间状态,系统会自动补全后继续。"
            />
            <a-alert
              v-else-if="!isManualIntervening"
              type="info"
              show-icon
              class="sm-live-readonly-tip sm-live-intervention-bar"
              message="当前自动发布中（只读）；如遇弹窗、验证码或表单卡住，可点击人工介入暂停自动流程并直接操作画面"
            >
              <template #action>
                <a-tooltip
                  v-if="isFinalSubmitLocked"
                  title="已进入最终提交阶段，为防重复发文已锁定只读"
                >
                  <a-button size="small" disabled>人工介入</a-button>
                </a-tooltip>
                <a-button
                  v-else
                  size="small"
                  type="primary"
                  ghost
                  :loading="interventionLoading"
                  @click="onPauseIntervention"
                >人工介入</a-button>
              </template>
            </a-alert>
            <a-alert
              v-else
              type="warning"
              show-icon
              class="sm-live-readonly-tip sm-live-intervention-bar"
              message="自动执行已暂停，请直接在下方画面操作（勿点击最终发布按钮或关闭编辑页）；处理完成后点击右侧按钮继续自动发布"
              :description="interventionCountdownText"
            >
              <template #action>
                <a-button
                  size="small"
                  type="primary"
                  :loading="interventionLoading"
                  @click="onResumeIntervention"
                >结束介入，继续发布</a-button>
              </template>
            </a-alert>
            <SelfMediaBrowserViewer
              v-if="liveRecord.execution_channel !== 'desktop'"
              :ws-url="liveWsUrl"
              :readonly="liveViewerReadonly"
              @mode-change="onViewerModeChange"
            />
          </template>
          <div v-if="liveRecord.execution_channel === 'desktop'" class="sm-desktop-progress">
            <a-progress
              :percent="liveRecord.progress_percent || 0"
              :status="liveRecord.control_mode === 'paused' ? 'exception' : 'active'"
              size="small"
            />
            <div class="sm-desktop-progress__meta">
              <span>当前 Agent：{{ liveRecord.current_agent || 'PublishCoordinator' }}</span>
              <span v-if="liveRecord.last_heartbeat_at">最近心跳：{{ fmtTime(liveRecord.last_heartbeat_at) }}</span>
              <span v-if="liveRecord.manual_intervention_at">最近人工介入：{{ fmtTime(liveRecord.manual_intervention_at) }}</span>
            </div>
          </div>
        </div>

        <!-- 已发布:链接 -->
        <a-result
          v-else-if="liveStatus === 'success'"
          status="success"
          title="发布成功"
          :sub-title="successSubTitle"
        >
          <template #extra>
            <a-space>
              <a-button
                v-if="safeUrl(liveRecord.published_url)"
                type="primary"
                :href="safeUrl(liveRecord.published_url)"
                target="_blank"
              >打开文章链接</a-button>
              <a-tooltip v-if="safeUrl(liveRecord.extra?.preview_url)" title="审核中预览:需在已登录该自媒体账号的浏览器里打开;公开链接审核通过后生效">
                <a-button :href="safeUrl(liveRecord.extra?.preview_url)" target="_blank">审核中预览</a-button>
              </a-tooltip>
            </a-space>
          </template>
        </a-result>

        <!-- 失败:醒目展示错误信息 + 支持就地重试 -->
        <div v-else-if="liveStatus === 'failed'">
          <a-alert
            type="error"
            show-icon
            class="mb-3"
            :message="errorLabel(liveRecord)"
            :description="errorDetail(liveRecord)"
          />
          <a-space v-if="authStore.canManage" class="mb-3">
            <a-button v-if="canRetry(liveRecord)" type="primary" :loading="retryingIds.includes(liveRecord.id)" @click="onRetry(liveRecord)">重试发布</a-button>
            <a-button v-if="canManualRetry(liveRecord)" type="primary" :loading="retryingIds.includes(liveRecord.id)" @click="openManualRetry(liveRecord)">手动重发</a-button>
            <a-button v-if="canPreSubmitReview(liveRecord)" type="primary" @click="openPreSubmitReview(liveRecord)">核对草稿后申请新 dry-run</a-button>
            <a-tooltip v-if="liveRecord.debug_bundle_available" title="打包本次失败的现场数据(cookie/页面/网络/控制台/截图)供排障,仅运营可见">
              <a-button :loading="downloadingDebugIds.includes(liveRecord.id)" @click="onDownloadDebug(liveRecord)">下载调试包</a-button>
            </a-tooltip>
          </a-space>
        </div>

        <a-alert
          v-else-if="liveStatus === 'unknown'"
          type="warning"
          show-icon
          :message="recordDisplayStatus(liveRecord)"
          :description="verificationDescription(liveRecord)"
        />
        <a-button v-if="authStore.canManage && canManualReview(liveRecord)" class="mb-3" type="primary" @click="openManualReview(liveRecord)">{{ manualReviewButtonLabel(liveRecord) }}</a-button>

        <!-- 步骤流水:终态也能回看进行到哪一步 -->
        <template v-if="liveSteps.length && liveStatus !== 'running'">
          <a-divider orientation="left" class="sm-live-divider">执行步骤</a-divider>
          <a-timeline class="sm-live-steps">
            <a-timeline-item
              v-for="(s, i) in liveSteps"
              :key="i"
              :color="i === liveSteps.length - 1 ? (liveStatus === 'failed' ? 'red' : 'green') : 'gray'"
            >{{ s }}</a-timeline-item>
          </a-timeline>
        </template>
      </template>
    </a-drawer>
    <a-modal v-model:open="manualReviewOpen" :title="manualReviewIsPreSubmitRetry ? '人工重发后再次核验' : '人工核对发文结果'" :confirm-loading="manualReviewSaving" :ok-button-props="{ disabled: !manualReviewCanSubmit }" ok-text="确认结果" @ok="submitManualReview">
      <template v-if="manualReviewTarget">
        <p>记录 #{{ manualReviewTarget.id }} · 文章 #{{ manualReviewTarget.article_id }}：{{ manualReviewTarget.article_title || '未命名文章' }}</p>
        <p>平台及账号：{{ manualReviewTarget.extra?.platform_name || platformName(manualReviewTarget.platform_code) }} · #{{ manualReviewTarget.account_id }} {{ manualReviewTarget.extra?.account_name || '' }}</p>
        <a-alert v-if="manualReviewIsPreSubmitRetry" class="mb-3" type="info" show-icon message="本轮明确在最终提交前失败；历史轮次仍可能已收稿。请重新核对同账号同文的已发布与审核列表。" />
        <a-radio-group v-model:value="manualReviewOutcome">
          <a-radio v-if="!manualReviewIsPreSubmitRetry" value="success">平台已收稿，记为成功</a-radio>
          <a-radio value="failed">{{ manualReviewIsPreSubmitRetry ? '未确认历史轮次收稿，登记本轮核验' : '未确认平台收稿，标记核对失败' }}</a-radio>
        </a-radio-group>
        <div v-if="manualReviewNeedsReceipt && manualReviewOutcome === 'success'" class="mt-3">
          <a-radio-group v-model:value="manualReviewReceiptKind">
            <a-radio value="pending_review">内容管理显示审核中</a-radio>
            <a-radio value="published">内容管理显示已发布</a-radio>
            <a-radio value="review_rejected">平台已收稿、审核未通过</a-radio>
          </a-radio-group>
          <a-alert class="mt-3" type="info" show-icon message="平台已收稿即可记为成功；公开链接、文章 ID 和发布时间无需填写，未知信息保持为空。" />
          <a-checkbox v-model:checked="manualReviewExactVerified" class="mt-3">我已核对平台账号、文章标题及收稿状态</a-checkbox>
        </div>
        <template v-if="manualReviewOutcome === 'failed'">
          <a-alert class="mt-3" type="warning" show-icon :message="manualReviewIsPreSubmitRetry ? '本轮提交前失败不排除历史轮次已收稿。登记失败仅表示人工未确认收稿，历史提交证据保留，且不会自动重发。' : '核对失败只表示人工未确认平台收稿，不证明平台未收到最终提交。原提交证据会保留，本次操作不会自动重发。'" />
          <div class="mt-3"><a-checkbox v-model:checked="manualReviewRiskConfirmed">我已核对这条记录，并确认历史轮次可能已收稿、后续重发可能造成重复发文</a-checkbox></div>
        </template>
      </template>
    </a-modal>
    <a-modal v-model:open="manualRetryOpen" title="单条记录手动重发" :confirm-loading="manualRetrySaving" :ok-button-props="{ disabled: !manualRetryCanSubmit }" ok-text="确认手动重发" ok-type="danger" @ok="submitManualRetry">
      <template v-if="manualRetryTarget">
        <p>记录 #{{ manualRetryTarget.id }} · 文章 #{{ manualRetryTarget.article_id }}：{{ manualRetryTarget.article_title || '未命名文章' }}</p>
        <p>平台及账号：{{ manualRetryTarget.extra?.platform_name || platformName(manualRetryTarget.platform_code) }} · #{{ manualRetryTarget.account_id }} {{ manualRetryTarget.extra?.account_name || '' }}</p>
        <p>本轮人工核验编号：{{ manualRetryTarget.extra?.manual_review?.id }}</p>
        <a-alert type="warning" show-icon message="平台可能已收稿，手动重发有重复发文风险。每轮人工核验只能重发一次；下一轮须重新核验。" />
        <div class="mt-3"><a-checkbox v-model:checked="manualRetryRiskConfirmed">我已再次核对这条记录，并明确承担重复发文风险</a-checkbox></div>
        <div class="mt-3"><label>输入记录 ID 以确认<a-input v-model:value="manualRetryTypedID" :placeholder="String(manualRetryTarget.id)" /></label></div>
      </template>
    </a-modal>
    <a-modal
      v-model:open="preSubmitReviewOpen"
      title="CSDN 同记录恢复"
      :confirm-loading="preSubmitReviewSaving"
      :ok-button-props="{ disabled: !preSubmitReviewCanSubmit || !!preSubmitReviewID }"
      :ok-text="preSubmitReviewID ? '已登记核查' : '登记核查并申请新 dry-run'"
      @ok="submitPreSubmitReview"
    >
      <template v-if="preSubmitReviewTarget">
        <p>记录 #{{ preSubmitReviewTarget.id }} · 账号 #{{ preSubmitReviewTarget.account_id }} {{ preSubmitReviewTarget.extra?.account_name || '' }} · 文章 #{{ preSubmitReviewTarget.article_id }}《{{ preSubmitReviewTarget.article_title }}》</p>
        <a-alert type="warning" show-icon message="仅登记平台只读核查" description="本操作不会重新排队或点击发布。请核对草稿箱、已发布及审核中列表；任何已收稿或结果不明都应停止。" class="mb-3" />
        <a-alert v-if="preSubmitReviewID" type="success" show-icon :message="`第一步核查已登记，review_id：${preSubmitReviewID}`" description="请使用桌面模拟包为同一账号和文章重新完成 dry-run。随后刷新服务端恢复状态，再次核查平台并取得针对本记录的新单次发布授权。" class="mb-3" />
        <template v-else>
          <label>平台核查证据 SHA-256<a-input v-model:value="preSubmitEvidenceSHA" :maxlength="64" placeholder="64 位十六进制摘要；不要上传截图、Cookie 或密码" /></label>
          <label>平台观察时间（本地时间）<a-input v-model:value="preSubmitObservedAt" type="datetime-local" /></label>
          <div class="mt-3"><a-checkbox v-model:checked="preSubmitExactVerified">已核对当前 CSDN 作者与这篇文章的确切标题</a-checkbox></div>
          <div class="mt-2"><a-checkbox v-model:checked="preSubmitDraftOnlyVerified">该文章仅在草稿箱，尚无平台收稿证据</a-checkbox></div>
          <div class="mt-2"><a-checkbox v-model:checked="preSubmitListsChecked">已检查已发布和审核中列表，没有同账号同文稿件</a-checkbox></div>
        </template>
        <template v-if="preSubmitReviewID">
          <div class="mt-3"><a-button :loading="preSubmitRecoveryLoading" @click="refreshPreSubmitRecovery">刷新服务端恢复状态</a-button></div>
          <a-alert v-if="!preSubmitRecovery" class="mt-3" type="warning" show-icon message="恢复状态未能确认；重领入口关闭" />
          <a-alert v-else class="mt-3" :type="preSubmitRecovery.retry_ready && preSubmitRecovery.dry_run_passed ? 'success' : 'info'" show-icon
            :message="preSubmitRecovery.retry_ready && preSubmitRecovery.dry_run_passed ? '新 dry-run 已通过，可进行第二步核查' : '等待同记录新 dry-run 通过'"
            :description="`服务端 review_id：${preSubmitRecovery.review_id || '—'}；首审时间：${preSubmitRecovery.reviewed_at ? fmtTime(preSubmitRecovery.reviewed_at) : '—'}；dry-run：${preSubmitRecovery.dry_run_passed ? '通过' : '未通过'}；重领资格：${preSubmitRecovery.retry_ready ? '就绪' : '未就绪'}`" />
          <template v-if="preSubmitRecovery?.retry_ready && preSubmitRecovery.dry_run_passed">
            <a-divider orientation="left">第二步：新授权后同记录重领</a-divider>
            <a-alert type="warning" show-icon class="mb-3"
              :message="`须先取得针对记录 #${preSubmitReviewTarget.id} 的新单次发布授权`"
              description="首次发布授权和第一步草稿核查均不能沿用。再次只读核对同账号同文仅有草稿、已发布及审核中均未收稿；重领后仍由客户端人工最终提交。" />
            <label>本次平台核查证据 SHA-256<a-input v-model:value="preSubmitRetryEvidenceSHA" :maxlength="64" placeholder="新的 64 位十六进制摘要" /></label>
            <label>本次平台观察时间（本地时间）<a-input v-model:value="preSubmitRetryObservedAt" type="datetime-local" /></label>
            <div class="mt-3"><a-checkbox v-model:checked="preSubmitRetryExactVerified">再次核对当前 CSDN 作者与文章标题</a-checkbox></div>
            <div class="mt-2"><a-checkbox v-model:checked="preSubmitRetryDraftOnlyVerified">再次确认仅有草稿，平台尚未收稿</a-checkbox></div>
            <div class="mt-2"><a-checkbox v-model:checked="preSubmitRetryListsChecked">再次检查已发布与审核中列表，均无同账号同文稿件</a-checkbox></div>
            <div class="mt-2"><a-checkbox v-model:checked="preSubmitRetryAuthorized">已取得针对记录 #{{ preSubmitReviewTarget.id }} 的新单次发布授权</a-checkbox></div>
            <label class="mt-2">输入确切记录 ID 以确认<a-input v-model:value="preSubmitRetryTypedID" :placeholder="String(preSubmitReviewTarget.id)" /></label>
            <a-alert v-if="preSubmitRetryOutcomeUnknown" class="mt-3" type="warning" show-icon message="重领请求结果不明，请核对服务端状态；本会话禁止再次提交" />
            <div class="mt-3"><a-button type="primary" danger :disabled="!preSubmitRetryCanSubmit || preSubmitRetryOutcomeUnknown" :loading="preSubmitRetrySaving" @click="submitPreSubmitRetry">按新授权恢复记录 #{{ preSubmitReviewTarget.id }} 待领取</a-button></div>
          </template>
        </template>
      </template>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import dayjs, { type Dayjs } from 'dayjs'
import utc from 'dayjs/plugin/utc.js'
import timezone from 'dayjs/plugin/timezone.js'
import PageHeader from '@/components/PageHeader.vue'
import { manualActionBlockMessage, manualRetryRequest, manualReviewRequest, requiresDesktopReceipt } from './manualReviewReceipt'
import { useAuthStore } from '@/stores/auth'
import { safeUrl } from '@/api/mediaSquare'
import {
  selfMediaApi,
  buildRecordViewerWsUrl,
  buildDryRunInspectionViewerWsUrl,
  ACCOUNT_STATUS_LABELS,
  ACCOUNT_STATUS_COLORS,
  RECORD_STATUS_LABELS,
  RECORD_STATUS_COLORS,
  recordErrorLabel,
  DEDUP_MODE_HINTS,
  type Account,
  type AccountStatus,
  type DedupMode,
  type ListRecordsParams,
  type Platform,
  type PreSubmitRecoveryStatus,
  type RecordDTO,
  type RecordStatus,
} from '@/api/selfMedia'
import SelfMediaLoginModal from './SelfMediaLoginModal.vue'
import SelfMediaPlatformModal from './SelfMediaPlatformModal.vue'
import SelfMediaConfigModal from './SelfMediaConfigModal.vue'
import SelfMediaPublishModal from './SelfMediaPublishModal.vue'
import SelfMediaBrowserViewer from './SelfMediaBrowserViewer.vue'
import { platformPublishHint } from './platformPublishHints'
import { formatDateTime } from '@/utils/dateTime'
import { formatAISourceLabels } from './aiSources'
import { finalSubmitProtected, isPreSubmitContentRejection } from './recordFailure'
import { canPreSubmitReview, isDesktopPreSubmitFailure, localObservedAtInput, preSubmitRetryRequest, preSubmitReviewRequest } from './preSubmitRecovery'
import { ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP, resolveOnlinePublishPolicy } from './onlinePublishPolicy'

dayjs.extend(utc)
dayjs.extend(timezone)

const BEIJING_TIME_ZONE = 'Asia/Shanghai'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const enabled = computed(() => authStore.tenant?.selfmedia_enabled === 1)

const activeTab = ref<'accounts' | 'records' | 'settings'>('accounts')

// ── 平台 ──────────────────────────────────────────────────────
const platforms = ref<Platform[]>([])
const onlinePublishEnabled = ref(true)
const onlinePublishDisabledReason = ref('')
function applyOnlinePublishPolicy(input?: { online_publish_enabled?: boolean; online_publish_disabled_reason?: string }) {
  const policy = resolveOnlinePublishPolicy(input)
  onlinePublishEnabled.value = policy.onlinePublishEnabled
  onlinePublishDisabledReason.value = policy.onlinePublishDisabledReason
}
function platformName(code: string): string {
  return platforms.value.find((p) => p.code === code)?.name || code
}
function platformOf(code: string): Platform | null {
  return platforms.value.find((p) => p.code === code) || null
}
async function loadPlatforms() {
  try {
    const { data } = await selfMediaApi.listPlatforms()
    platforms.value = data.items || []
    applyOnlinePublishPolicy(data)
  } catch (e) {
    console.error('[selfmedia] load platforms failed', e)
  }
}

// ── 账号 ──────────────────────────────────────────────────────
const accounts = ref<Account[]>([])
const accountsLoading = ref(false)
const checkingIds = ref<number[]>([])
const loginOpen = ref(false)
const platformOpen = ref(false)
const platformAccount = ref<Account | null>(null)
const configOpen = ref(false)
const configAccount = ref<Account | null>(null)
const dryRunOpen = ref(false)
const dryRunLoading = ref(false)
const dryRunArticleID = ref<number | null>(null)
const dryRunAccount = ref<Account | null>(null)
const localDouyinInspectEnabled = import.meta.env.DEV && import.meta.env.VITE_DOUYIN_INSPECT === '1'
const dryRunInspectionID = ref('')
const dryRunInspectionClosing = ref(false)
// 重新登录目标账号:为空=「登录添加账号」新增;非空=某账号「重新登录」刷新登录态。
const reloginAccount = ref<{ id: number; platform_code: string; account_name: string } | null>(null)

// 「登录添加账号」:清空重登目标,弹窗走「选平台新增」流程。
function onAddAccount() {
  reloginAccount.value = null
  loginOpen.value = true
}

// 某账号「重新登录」:带上该账号(平台+id),弹窗跳过选平台；抖音配对入口同步刷新。
function onRelogin(record: Account) {
  if (!onlinePublishEnabled.value) {
    message.warning(ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP)
    return
  }
  reloginAccount.value = {
    id: record.id,
    platform_code: record.platform_code,
    account_name: record.account_name || record.login_name || `账号 #${record.id}`,
  }
  loginOpen.value = true
}

function canRelogin(record: Account): boolean {
  // 所有者可操作企业内全部账号；成员只能刷新自己创建的账号登录态。
  return authStore.canBindSelfMedia && (authStore.canManage || record.created_by === authStore.user?.id)
}

function onOpenPlatform(record: Account) {
  if (!onlinePublishEnabled.value) {
    message.warning(ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP)
    return
  }
  platformAccount.value = record
  platformOpen.value = true
}

function onConfigureAccount(record: Account) {
  configAccount.value = record
  configOpen.value = true
}

function onConfigSaved(config: Record<string, string>) {
  if (configAccount.value) configAccount.value.extra_config = config
  loadAccounts()
}

function canDryRun(record: Account): boolean {
  const platform = platformOf(record.platform_code)
  // 以下平台保留安全真站填表入口，便于校准 DOM；后端强制 dry_run，
  // 只校验到最终发布按钮，不创建发布记录、不点击提交。
  return !!platform
    && platform.login_enabled
    && [
      'baijiahao',
      'toutiao',
      'csdn',
      'jianshu',
      'sohu',
      'bilibili',
      'yidian',
      'tonghuashun',
      'douyin',
      'douyin_article',
    ].includes(record.platform_code)
}

function onOpenDryRun(record: Account) {
  if (!onlinePublishEnabled.value) {
    message.warning(ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP)
    return
  }
  dryRunAccount.value = record
  dryRunArticleID.value = null
  dryRunOpen.value = true
}

async function onSubmitDryRun() {
  const account = dryRunAccount.value
  const articleID = Number(dryRunArticleID.value || 0)
  if (!account || !Number.isInteger(articleID) || articleID <= 0) {
    message.warning('请输入有效的已审核文章 ID')
    return
  }
  dryRunLoading.value = true
  try {
    const inspect = localDouyinInspectEnabled && ['douyin', 'douyin_article'].includes(account.platform_code)
    const { data } = await selfMediaApi.dryRunAccount(
      account.id,
      articleID,
      account.platform_code === 'yidian',
      inspect,
    )
    dryRunOpen.value = false
    if (inspect && data.inspection_id) dryRunInspectionID.value = data.inspection_id
    message.success(`${data.platform_name} 测试填表通过：已停在最终发布按钮前，未提交`)
  } catch (e) {
    console.error('[selfmedia] dry-run failed', e)
  } finally {
    dryRunLoading.value = false
  }
}

async function onCloseDryRunInspection() {
  const id = dryRunInspectionID.value
  if (!id || dryRunInspectionClosing.value) return
  dryRunInspectionClosing.value = true
  try {
    await selfMediaApi.closeDryRunInspection(id)
    dryRunInspectionID.value = ''
    message.success('查看页面已关闭，账号已释放')
  } catch (e) {
    console.error('[selfmedia] close dry-run inspection failed', e)
  } finally {
    dryRunInspectionClosing.value = false
  }
}

// 弹窗关闭后清空重登目标,避免下次「登录添加账号」误带上一次的重登态。
watch(loginOpen, (v) => {
  if (!v) reloginAccount.value = null
})

watch(platformOpen, (v) => {
  if (!v) platformAccount.value = null
})

watch(configOpen, (v) => {
  if (!v) configAccount.value = null
})

watch(dryRunOpen, (v) => {
  if (!v && !dryRunLoading.value) {
    dryRunAccount.value = null
    dryRunArticleID.value = null
  }
})

// 每日上限内联编辑:snapshot 记已保存值(失焦没改就不重复 PUT),savingLimitIds 行 loading。
const dailyLimitSnapshot = ref<Record<number, number>>({})
const savingLimitIds = ref<number[]>([])

async function onSaveDailyLimit(record: Account) {
  if (savingLimitIds.value.includes(record.id)) return // 保存中(Enter 触发的 blur 重入)不重复 PUT
  const raw = record.daily_publish_limit as number | null
  // 清空/非法输入:不静默落 0(=不限,属放开限流方向),回滚到已保存值,要"不限"须显式输入 0
  if (raw === null || raw === undefined || !Number.isFinite(Number(raw))) {
    record.daily_publish_limit = dailyLimitSnapshot.value[record.id] ?? 0
    return
  }
  const v = Math.min(1000, Math.max(0, Math.floor(Number(raw))))
  record.daily_publish_limit = v
  if (dailyLimitSnapshot.value[record.id] === v) return // 没改,不重复保存
  savingLimitIds.value = [...savingLimitIds.value, record.id]
  try {
    await selfMediaApi.setAccountDailyLimit(record.id, v)
    dailyLimitSnapshot.value[record.id] = v
    message.success(v > 0 ? `已设为每天最多 ${v} 篇` : '已设为不限制')
  } catch (e) {
    console.error('[selfmedia] set daily limit failed', e)
    record.daily_publish_limit = dailyLimitSnapshot.value[record.id] ?? 0 // 回滚显示
  } finally {
    savingLimitIds.value = savingLimitIds.value.filter((id) => id !== record.id)
  }
}

function statusLabel(s: AccountStatus): string {
  return ACCOUNT_STATUS_LABELS[s] || s
}
function statusColor(s: AccountStatus): string {
  return ACCOUNT_STATUS_COLORS[s] || 'default'
}

const accountColumns = computed(() => [
  { title: '平台', key: 'platform', width: 220 },
  { title: 'AI 信源', key: 'aiSource', width: 200 },
  { title: '账号名', key: 'name' },
  { title: '状态', key: 'status', width: 140 },
  { title: '出口 IP', key: 'proxy', width: 170 },
  { title: '每日上限', key: 'dailyLimit', width: 160 },
  { title: '最后检测', key: 'lastCheck', width: 180 },
  { title: '操作', key: 'actions', width: authStore.canManage ? 440 : 100 },
])
const accountTableScroll = computed(() => ({ x: authStore.canManage ? 1680 : 1340 }))

async function loadAccounts() {
  if (!enabled.value) return
  accountsLoading.value = true
  try {
    const { data } = await selfMediaApi.listAccounts()
    accounts.value = data.items || []
    // 记录每日上限初值快照,供失焦时判断是否真的改了
    const snap: Record<number, number> = {}
    for (const a of accounts.value) snap[a.id] = a.daily_publish_limit ?? 0
    dailyLimitSnapshot.value = snap
  } catch (e) {
    console.error('[selfmedia] load accounts failed', e)
  } finally {
    accountsLoading.value = false
  }
}

async function onCheck(record: Account) {
  if (!onlinePublishEnabled.value) {
    message.warning(ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP)
    return
  }
  checkingIds.value = [...checkingIds.value, record.id]
  try {
    const { data } = await selfMediaApi.checkAccount(record.id)
    // 检测无法确认时服务端保留原状态，必须重新读取实际持久化结果。
    await loadAccounts()
    if (data.status === 'healthy') message.success('账号状态正常')
    else if (data.status === 'unknown') message.warning(data.note || '本次校验未能确认账号状态')
    else message.warning(data.note || '账号状态异常,建议重新登录')
  } catch (e) {
    console.error('[selfmedia] check account failed', e)
    await loadAccounts()
    message.warning('本次校验未能确认账号状态')
  } finally {
    checkingIds.value = checkingIds.value.filter((id) => id !== record.id)
  }
}

// 内联改账号备注名:点账号名旁铅笔编辑→回车/失焦保存。空或未改则不提交。
async function onRenameAccount(record: Account, raw: string) {
  const name = (raw || '').trim()
  if (!name || name === record.account_name) return
  try {
    const { data } = await selfMediaApi.renameAccount(record.id, name)
    record.account_name = data.account_name // 就地回填,免整表重拉
    message.success('已更新账号名')
  } catch (e) {
    console.error('[selfmedia] rename account failed', e)
  }
}

async function onDeleteAccount(record: Account) {
  try {
    await selfMediaApi.deleteAccount(record.id)
    message.success('已删除')
    loadAccounts()
  } catch (e) {
    console.error('[selfmedia] delete account failed', e)
  }
}

// ── 发布记录 ──────────────────────────────────────────────────
const records = ref<RecordDTO[]>([])
const recordsLoading = ref(false)
const recordTotal = ref(0)
const recordPage = ref(1)
const recordPageSize = ref(20)
const retryingIds = ref<number[]>([])
const manualReviewOpen = ref(false)
const manualReviewSaving = ref(false)
const manualReviewTarget = ref<RecordDTO | null>(null)
const manualReviewOutcome = ref<'' | 'success' | 'failed'>('')
const manualReviewRiskConfirmed = ref(false)
const manualReviewExactVerified = ref(false)
const manualReviewReceiptKind = ref<'' | 'pending_review' | 'published' | 'review_rejected'>('')
const manualReviewObservedAt = ref('')
const manualReviewIsPreSubmitRetry = computed(() => manualReviewTarget.value?.manual_review_actions?.review_kind === 'pre_submit_after_manual_retry')
const manualReviewNeedsReceipt = computed(() => !!manualReviewTarget.value && requiresDesktopReceipt(manualReviewTarget.value))
const manualReviewCanSubmit = computed(() => !!manualReviewTarget.value && !!manualReviewRequest(
  manualReviewTarget.value, manualReviewOutcome.value, manualReviewExactVerified.value,
  manualReviewReceiptKind.value, manualReviewObservedAt.value, manualReviewRiskConfirmed.value,
))
const manualRetryOpen = ref(false)
const manualRetrySaving = ref(false)
const manualRetryTarget = ref<RecordDTO | null>(null)
const manualRetryRiskConfirmed = ref(false)
const manualRetryTypedID = ref('')
const manualRetryCanSubmit = computed(() => !!manualRetryTarget.value &&
  manualRetryTypedID.value === String(manualRetryTarget.value.id) &&
  !!manualRetryRequest(manualRetryTarget.value, manualRetryTarget.value.extra?.manual_review?.id, manualRetryRiskConfirmed.value))
const preSubmitReviewOpen = ref(false)
const preSubmitReviewSaving = ref(false)
const preSubmitReviewTarget = ref<RecordDTO | null>(null)
const preSubmitEvidenceSHA = ref('')
const preSubmitObservedAt = ref('')
const preSubmitExactVerified = ref(false)
const preSubmitDraftOnlyVerified = ref(false)
const preSubmitListsChecked = ref(false)
const preSubmitReviewID = ref<number | null>(null)
const preSubmitRecovery = ref<PreSubmitRecoveryStatus | null>(null)
const preSubmitRecoveryLoading = ref(false)
const preSubmitRetrySaving = ref(false)
const preSubmitRetryOutcomeUnknown = ref(false)
const preSubmitRetryUncertainIDs = ref<number[]>([])
const preSubmitRetryEvidenceSHA = ref('')
const preSubmitRetryObservedAt = ref('')
const preSubmitRetryExactVerified = ref(false)
const preSubmitRetryDraftOnlyVerified = ref(false)
const preSubmitRetryListsChecked = ref(false)
const preSubmitRetryAuthorized = ref(false)
const preSubmitRetryTypedID = ref('')
const preSubmitReviewCanSubmit = computed(() => !!preSubmitReviewRequest(
  preSubmitReviewTarget.value, preSubmitEvidenceSHA.value, preSubmitObservedAt.value,
  preSubmitExactVerified.value, preSubmitDraftOnlyVerified.value, preSubmitListsChecked.value,
))
const preSubmitRetryCanSubmit = computed(() => !!preSubmitRetryRequest(
  preSubmitReviewTarget.value, preSubmitRecovery.value,
  preSubmitRetryEvidenceSHA.value, preSubmitRetryObservedAt.value,
  preSubmitRetryExactVerified.value, preSubmitRetryDraftOnlyVerified.value,
  preSubmitRetryListsChecked.value, preSubmitRetryAuthorized.value, preSubmitRetryTypedID.value,
))
const channelSwitchingIds = ref<number[]>([])
const publishOpen = ref(false)
const recordFilter = ref<{
  platform_code?: string
  status?: RecordStatus
  date_range?: [string, string] | null
}>({})

const recordDatePresets: Array<{ label: string; value: [Dayjs, Dayjs] }> = [
  {
    label: '今天',
    value: [dayjs().tz(BEIJING_TIME_ZONE).startOf('day'), dayjs().tz(BEIJING_TIME_ZONE).endOf('day')],
  },
  {
    label: '近 7 天',
    value: [dayjs().tz(BEIJING_TIME_ZONE).subtract(6, 'day').startOf('day'), dayjs().tz(BEIJING_TIME_ZONE).endOf('day')],
  },
  {
    label: '近 30 天',
    value: [dayjs().tz(BEIJING_TIME_ZONE).subtract(29, 'day').startOf('day'), dayjs().tz(BEIJING_TIME_ZONE).endOf('day')],
  },
]

function recordQueryParams(): ListRecordsParams {
  const [startDate, endDate] = recordFilter.value.date_range || []
  return {
    platform_code: recordFilter.value.platform_code,
    status: recordFilter.value.status,
    start_date: startDate || undefined,
    end_date: endDate || undefined,
    page: recordPage.value,
    page_size: recordPageSize.value,
  }
}

function onRecordFilterChange() {
  recordPage.value = 1
  reloadRecords()
}

// ── 多选批量操作 ──────────────────────────────────────────────
const selectedRowKeys = ref<number[]>([])
const batchDeleting = ref(false)
const cancelAllLoading = ref(false)
const deleteFailedLoading = ref(false)

// 已发布、结果未知、已有最终提交证据和一次性验收记录禁止批量选择删除。
const rowSelection = computed(() => ({
  selectedRowKeys: selectedRowKeys.value,
  onChange: (keys: (string | number)[]) => {
    selectedRowKeys.value = keys.map((k) => Number(k))
  },
  getCheckboxProps: (record: RecordDTO) => ({
    disabled: record.status === 'success' || record.status === 'unknown' || finalSubmitProtected(record) || isAcceptanceRecord(record) || isDesktopPreSubmitFailure(record),
  }),
}))

function clearSelection() {
  selectedRowKeys.value = []
}

// pruneSelection 把勾选收敛到「当前列表里仍存在且可安全删除」的交集。
// 轮询把选中行刷成 success(复选框变选中+禁用拔不掉)、或新记录把选中行挤出当前页(脏 key 仍计入批量删除)
// 时调用,避免误删看不见的记录、避免无法取消勾选。
function pruneSelection() {
  if (!selectedRowKeys.value.length) return
  const selectable = new Set(records.value
    .filter((r) => r.status !== 'success' && r.status !== 'unknown' && !finalSubmitProtected(r) && !isAcceptanceRecord(r) && !isDesktopPreSubmitFailure(r))
    .map((r) => r.id))
  const next = selectedRowKeys.value.filter((k) => selectable.has(k))
  if (next.length !== selectedRowKeys.value.length) selectedRowKeys.value = next
}

function recordStatusLabel(s: RecordStatus): string {
  return RECORD_STATUS_LABELS[s] || s
}
function recordDisplayStatus(record: RecordDTO): string {
  if (record.extra?.manual_review?.outcome === 'success' && record.extra.manual_review.platform_review_status === 'pending_review') return '成功 · 平台审核中'
  if (record.extra?.manual_review?.outcome === 'success' && record.extra.manual_review.platform_review_status === 'review_rejected') return '成功 · 平台审核未通过'
  if (record.extra?.manual_review?.outcome === 'success') return '成功 · 人工核对'
  if (record.error_code === 'manual_review_failed' && record.extra?.manual_review?.outcome === 'failed') return '未确认收稿 · 人工核对'
  if (record.status === 'success' && record.extra?.verification_method === 'legacy_inferred') return '成功 · 自动推断确认'
  if (record.status === 'success' && record.extra?.verification_method) return '成功 · 自动核验确认'
  if (record.status === 'success' && record.extra?.submission_receipt === 'post_submit_navigation') return '成功 · 页面跳转确认'
  if (record.status === 'success' && record.extra?.submission_receipt === 'final_click_submitted') return '成功 · 已点击发布'
  if (record.status === 'unknown') {
    return record.extra?.verification?.stage === 'auto_checking' ? '自动核验中' : '需人工处理'
  }
  return recordStatusLabel(record.status)
}
function verificationDescription(record: RecordDTO): string {
  const progress = record.extra?.verification
  const base = '已记录最终提交检查点，禁止自动重发、转投或删除。'
  if (!progress) return `${base} 当前没有可用的只读核验结果，请到对应平台的已投稿或审核列表核对。`
  const reasons: Record<string, string> = {
    no_match: '本次只读检查未找到唯一同标题条目',
    ambiguous: '列表不完整或存在多个可能匹配条目',
    account_busy: '账号正在执行其他任务',
    verification_error: '平台列表读取失败或登录态失效',
    unsupported: '该平台尚无可靠的只读核验适配器',
    awaiting_read_only_verification: '已进入只读核验队列',
    worker_hard_timeout: '发布进程硬超时，账号仍受保护',
    transport_uncertain: '远端响应中断，账号仍受保护',
    verification_revoked: '管理员已撤销自动核验结果',
  }
  const reason = reasons[progress.reason] || '尚未取得可靠证据'
  const next = progress.next_check_at ? `；下次检查：${fmtTime(progress.next_check_at)}` : ''
  return `${base} ${reason}${next}。${progress.stage === 'auto_checking' ? '系统会继续只读检查。' : '请人工核对。'}`
}
function recordStatusColor(s: RecordStatus): string {
  return RECORD_STATUS_COLORS[s] || 'default'
}

function isAcceptanceRecord(record: RecordDTO): boolean {
  return record.extra?.acceptance === true
}

function canRetry(record: RecordDTO): boolean {
  if (!onlinePublishEnabled.value && record.execution_channel !== 'desktop') return false
  return record.status === 'failed' &&
    !record.manual_attempt_no &&
    (record.error_code === 'platform_down' ||
      (record.error_code === 'task_prepare_failed' && record.execution_channel === 'online') ||
      record.error_code === 'format_repair_exhausted') &&
    record.extra?.retry_safety === 'safe_before_submit' &&
    !finalSubmitProtected(record) &&
    !isAcceptanceRecord(record)
}

function canManualReview(record: RecordDTO): boolean {
  return record.manual_review_actions?.can_review === true
}

function manualReviewButtonLabel(record: RecordDTO): string {
  return record.manual_review_actions?.review_kind === 'pre_submit_after_manual_retry' ? '再次人工核验' : '人工核对'
}

function canManualRetry(record: RecordDTO): boolean {
  if (!onlinePublishEnabled.value && record.execution_channel !== 'desktop') return false
  return record.manual_review_actions?.can_retry === true
}

function manualActionHint(record: RecordDTO): string {
  if (canManualRetry(record)) return '已标记未确认收稿；如确认要承担重复发文风险，可单独手动重发。原提交证据保留。'
  if (canManualReview(record) && record.manual_review_actions?.review_kind === 'pre_submit_after_manual_retry') {
    return '本轮提交前失败，历史轮次仍可能已收稿。请再次人工核验；普通重试和删除仍受保护。'
  }
  const reason = record.manual_review_actions?.retry_block_reason || record.manual_review_actions?.review_block_reason
  return `${manualActionBlockMessage(reason)} 普通重试和删除仍受保护。`
}

async function openPreSubmitReview(record: RecordDTO) {
  try {
    const [{ data }, { data: recovery }] = await Promise.all([
      selfMediaApi.getRecord(record.id), selfMediaApi.preSubmitRecoveryStatus(record.id),
    ])
    if (!canPreSubmitReview(data)) {
      message.warning('记录状态或核对令牌已变化，请刷新后重新核对；本次没有申请恢复')
      await reloadRecords()
      return
    }
    preSubmitReviewTarget.value = data
    preSubmitRecovery.value = recovery
    preSubmitEvidenceSHA.value = ''
    preSubmitObservedAt.value = localObservedAtInput(new Date())
    preSubmitExactVerified.value = false
    preSubmitDraftOnlyVerified.value = false
    preSubmitListsChecked.value = false
    preSubmitReviewID.value = recovery.review_id > 0 ? recovery.review_id : null
    resetPreSubmitRetryChecks()
    preSubmitRetryOutcomeUnknown.value = preSubmitRetryUncertainIDs.value.includes(record.id)
    preSubmitReviewOpen.value = true
  } catch {
    message.error('未能获取最新记录及恢复状态，核查入口未打开')
  }
}

function resetPreSubmitRetryChecks() {
  preSubmitRetryEvidenceSHA.value = ''
  preSubmitRetryObservedAt.value = localObservedAtInput(new Date())
  preSubmitRetryExactVerified.value = false
  preSubmitRetryDraftOnlyVerified.value = false
  preSubmitRetryListsChecked.value = false
  preSubmitRetryAuthorized.value = false
  preSubmitRetryTypedID.value = ''
}

async function refreshPreSubmitRecovery() {
  const target = preSubmitReviewTarget.value
  if (!target || preSubmitRecoveryLoading.value) return
  preSubmitRecoveryLoading.value = true
  try {
    const [{ data: current }, { data: recovery }] = await Promise.all([
      selfMediaApi.getRecord(target.id), selfMediaApi.preSubmitRecoveryStatus(target.id),
    ])
    if (!canPreSubmitReview(current)) {
      preSubmitReviewOpen.value = false
      message.warning('记录状态已变化，请在发布记录列表核对；没有重领任务')
      await reloadRecords()
      return
    }
    preSubmitReviewTarget.value = current
    preSubmitRecovery.value = recovery
    preSubmitReviewID.value = recovery.review_id > 0 ? recovery.review_id : null
    resetPreSubmitRetryChecks()
  } catch {
    preSubmitRecovery.value = null
    message.error('无法确认服务端恢复状态，重领入口保持关闭')
  } finally {
    preSubmitRecoveryLoading.value = false
  }
}

async function submitPreSubmitReview() {
  const target = preSubmitReviewTarget.value
  const request = preSubmitReviewRequest(target, preSubmitEvidenceSHA.value, preSubmitObservedAt.value,
    preSubmitExactVerified.value, preSubmitDraftOnlyVerified.value, preSubmitListsChecked.value)
  if (!target || !request || preSubmitReviewSaving.value || preSubmitReviewID.value) return
  preSubmitReviewSaving.value = true
  try {
    const { data: current } = await selfMediaApi.getRecord(target.id)
    if (!canPreSubmitReview(current) || current.manual_review_token !== request.expected_token) {
      message.warning('记录或核对令牌已变化，请重新打开并核查；没有登记恢复')
      preSubmitReviewOpen.value = false
      await reloadRecords()
      return
    }
    const { data } = await selfMediaApi.preSubmitReviewRecord(target.id, request)
    if (!Number.isSafeInteger(data.review_id) || data.review_id <= 0) {
      message.error('服务端未返回核查编号，请刷新记录确认登记结果；不要重复提交')
      return
    }
    preSubmitReviewID.value = data.review_id
    preSubmitRecovery.value = null
    message.success('已登记只读核查；尚未重领或发布')
    await reloadRecords()
    await refreshPreSubmitRecovery()
  } catch {
    message.error('核查申请未获确认，请刷新记录和审计状态；不要重复提交')
  } finally {
    preSubmitReviewSaving.value = false
  }
}

async function submitPreSubmitRetry() {
  const target = preSubmitReviewTarget.value
  const request = preSubmitRetryRequest(target, preSubmitRecovery.value,
    preSubmitRetryEvidenceSHA.value, preSubmitRetryObservedAt.value,
    preSubmitRetryExactVerified.value, preSubmitRetryDraftOnlyVerified.value,
    preSubmitRetryListsChecked.value, preSubmitRetryAuthorized.value, preSubmitRetryTypedID.value)
  if (!target || !request || preSubmitRetrySaving.value || preSubmitRetryOutcomeUnknown.value) return
  preSubmitRetrySaving.value = true
  try {
    const [{ data: current }, { data: recovery }] = await Promise.all([
      selfMediaApi.getRecord(target.id), selfMediaApi.preSubmitRecoveryStatus(target.id),
    ])
    if (!canPreSubmitReview(current) || !recovery.retry_ready || !recovery.dry_run_passed ||
        recovery.review_id !== request.review_id || recovery.record_token !== request.expected_token) {
      message.warning('记录或 dry-run 状态已变化，没有重领；请重新核对')
      preSubmitRecovery.value = recovery
      resetPreSubmitRetryChecks()
      return
    }
    await selfMediaApi.preSubmitRetryRecord(target.id, request)
    preSubmitReviewOpen.value = false
    message.success(`记录 #${target.id} 已按新授权恢复为待领取；请在客户端手动开始发布`)
    await reloadRecords()
  } catch {
    preSubmitRetryOutcomeUnknown.value = true
    if (!preSubmitRetryUncertainIDs.value.includes(target.id)) {
      preSubmitRetryUncertainIDs.value = [...preSubmitRetryUncertainIDs.value, target.id]
    }
    message.error('重领请求结果未确认，请刷新记录与审计状态；不要再次提交')
  } finally {
    preSubmitRetrySaving.value = false
  }
}

function canSwitchToDesktop(record: RecordDTO): boolean {
  return platforms.value.some((platform) => (
    platform.code === record.platform_code && platform.desktop_publish_enabled === true
  ))
}

function canSwitchChannel(record: RecordDTO): boolean {
  if (record.status !== 'pending' || finalSubmitProtected(record)) return false
  if (record.execution_channel === 'desktop') return onlinePublishEnabled.value
  return canSwitchToDesktop(record)
}

const recordColumns = computed(() => [
  { title: '文章标题', key: 'article', ellipsis: true },
  { title: '平台', key: 'platform', width: 120 },
  { title: '账号', key: 'account', width: 140 },
  { title: '渠道', key: 'channel', width: 88 },
  ...(authStore.canManage ? [{ title: '状态', key: 'status', width: 160 }] : []),
  { title: '当前步骤', key: 'step', width: 200 },
  { title: '时间', key: 'time', width: 170 },
  { title: '链接', key: 'url', width: 110 },
  { title: '操作', key: 'actions', width: authStore.canManage ? 230 : 80 },
])

async function reloadRecords() {
  if (!enabled.value) return
  clearSelection() // 切筛选/翻页/手动刷新都重置勾选,避免跨页残留脏 key
  recordsLoading.value = true
  try {
    const { data } = await selfMediaApi.listRecords(recordQueryParams())
    records.value = data.items || []
    recordTotal.value = data.total || 0
    if (activeTab.value === 'records' && hasActivePublishActivity()) {
      startRecordPolling()
    }
  } catch (e) {
    console.debug('[selfmedia] load records failed', e)
  } finally {
    recordsLoading.value = false
  }
}

// 轮询:发布中/即将到期任务每 3s，远期定时任务每 30s 静默重拉；
// 无活动任务时自动停止，避免长时间排期造成无意义高频请求。
let recordTimer: ReturnType<typeof setInterval> | null = null
let recordTimerDelay = 0
function hasActivePublishActivity(): boolean {
  if (records.value.some((r) => r.status === 'pending' || r.status === 'running')) return true
  if (!liveOpen.value) return false
  return liveRecord.value?.status === 'pending' || liveRecord.value?.status === 'running'
}

function startRecordPolling() {
  if (activeTab.value !== 'records' || !hasActivePublishActivity()) return
  const delay = recordPollingDelay()
  if (recordTimer && recordTimerDelay === delay) return
  stopRecordPolling()
  recordTimerDelay = delay
  recordTimer = setInterval(() => {
    if (activeTab.value === 'records' && enabled.value) {
      // 静默重拉(不显示 loading,避免表格闪烁)
      selfMediaApi
        .listRecords(recordQueryParams())
        .then(async ({ data }) => {
          records.value = data.items || []
          recordTotal.value = data.total || 0
          pruneSelection() // 选中行变 success / 被挤出当前页时收敛勾选
          await refreshLiveIfDetached() // 抽屉记录被过滤掉时单独刷新,避免卡在过期快照
          // 列表和当前实时记录均已终态时立即停止。抽屉保持挂载，但不再触发列表/WS 重建。
          if (!hasActivePublishActivity()) stopRecordPolling()
          else if (recordPollingDelay() !== recordTimerDelay) startRecordPolling()
        })
        .catch(() => {})
    }
  }, delay)
}
function recordPollingDelay(): number {
  const now = Date.now()
  const rows = liveRecord.value ? [...records.value, liveRecord.value] : records.value
  const fast = rows.some((r) => {
    if (r.status === 'running') return true
    if (r.status !== 'pending') return false
    if (!r.scheduled_at) return true
    const at = Date.parse(r.scheduled_at)
    return !Number.isFinite(at) || at <= now + 60_000
  })
  return fast ? 3000 : 30_000
}
function stopRecordPolling() {
  if (recordTimer) {
    clearInterval(recordTimer)
    recordTimer = null
  }
  recordTimerDelay = 0
}

async function onRetry(record: RecordDTO) {
  retryingIds.value = [...retryingIds.value, record.id]
  try {
    await selfMediaApi.retryRecord(record.id)
    message.success('已重新提交发布')
    reloadRecords()
    startRecordPolling()
  } catch (e) {
    console.error('[selfmedia] retry record failed', e)
  } finally {
    retryingIds.value = retryingIds.value.filter((id) => id !== record.id)
  }
}

async function openManualReview(record: RecordDTO) {
  try {
    const { data } = await selfMediaApi.getRecord(record.id)
    if (!canManualReview(data)) {
      message.warning(manualActionBlockMessage(data.manual_review_actions?.review_block_reason))
      await reloadRecords()
      return
    }
    manualReviewTarget.value = data
    manualReviewOutcome.value = ''
    manualReviewRiskConfirmed.value = false
    manualReviewExactVerified.value = false
    manualReviewReceiptKind.value = ''
    manualReviewObservedAt.value = new Date().toISOString()
    manualReviewOpen.value = true
  } catch (e) {
    console.error('[selfmedia] load manual review target failed', e)
  }
}

async function submitManualReview() {
  const record = manualReviewTarget.value
  const outcome = manualReviewOutcome.value
  if (!record || !outcome || manualReviewSaving.value) return
  manualReviewObservedAt.value = new Date().toISOString()
  const request = manualReviewRequest(record, outcome, manualReviewExactVerified.value,
    manualReviewReceiptKind.value, manualReviewObservedAt.value, manualReviewRiskConfirmed.value)
  if (!request) return
  manualReviewSaving.value = true
  try {
    await selfMediaApi.manualReviewRecord(record.id, request)
    message.success(outcome === 'success' ? '已确认平台收稿' : '已登记未确认收稿；未自动重发')
    manualReviewOpen.value = false
    manualReviewTarget.value = null
    await reloadRecords()
    if (liveRecordId.value === record.id) await refreshLiveIfDetached()
  } catch (e) {
    console.error('[selfmedia] manual review failed', e)
    await reloadRecords()
  } finally {
    manualReviewSaving.value = false
  }
}

async function openManualRetry(record: RecordDTO) {
  try {
    const { data } = await selfMediaApi.getRecord(record.id)
    if (!canManualRetry(data)) {
      message.warning(manualActionBlockMessage(data.manual_review_actions?.retry_block_reason))
      await reloadRecords()
      return
    }
    manualRetryTarget.value = data
    manualRetryRiskConfirmed.value = false
    manualRetryTypedID.value = ''
    manualRetryOpen.value = true
  } catch (e) {
    console.error('[selfmedia] load manual retry target failed', e)
  }
}

async function submitManualRetry() {
  const record = manualRetryTarget.value
  const request = record && manualRetryRequest(record, record.extra?.manual_review?.id, manualRetryRiskConfirmed.value)
  if (!record || !request || !manualRetryCanSubmit.value || manualRetrySaving.value) return
  manualRetrySaving.value = true
  try {
    await selfMediaApi.manualRetryRecord(record.id, request)
    message.success('已将这条记录重新排队；本轮重发资格已使用')
    manualRetryOpen.value = false
    manualRetryTarget.value = null
    await reloadRecords()
    if (liveRecordId.value === record.id) await refreshLiveIfDetached()
    startRecordPolling()
  } catch (e) {
    console.error('[selfmedia] manual retry failed', e)
    await reloadRecords()
  } finally {
    manualRetrySaving.value = false
  }
}

async function onSwitchChannel(record: RecordDTO) {
  const target = record.execution_channel === 'desktop' ? 'online' : 'desktop'
  if (target === 'online' && !onlinePublishEnabled.value) {
    message.warning(onlinePublishDisabledReason.value || ONLINE_BROWSER_ACTION_DISABLED_TOOLTIP)
    return
  }
  channelSwitchingIds.value = [...channelSwitchingIds.value, record.id]
  try {
    await selfMediaApi.changeExecutionChannel(record.id, target)
    message.success(target === 'desktop' ? '任务将等待桌面客户端领取' : '任务已切换到线上发布')
    await reloadRecords()
  } catch (e) {
    console.error('[selfmedia] change execution channel failed', e)
  } finally {
    channelSwitchingIds.value = channelSwitchingIds.value.filter((id) => id !== record.id)
  }
}

// 下载失败现场调试包(zip)。仅 debug_bundle_available=true(超管代入)的失败记录才显示入口。
const downloadingDebugIds = ref<number[]>([])
async function onDownloadDebug(record: RecordDTO) {
  if (downloadingDebugIds.value.includes(record.id)) return
  downloadingDebugIds.value = [...downloadingDebugIds.value, record.id]
  try {
    const resp = await selfMediaApi.downloadDebugBundle(record.id)
    const blob = new Blob([resp.data as unknown as ArrayBuffer], { type: 'application/zip' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `selfmedia-debug-${record.id}.zip`
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(url)
    message.success('调试包已开始下载')
  } catch (e) {
    message.error('下载调试包失败(包可能已被清理或无权限)')
    console.error('[selfmedia] download debug bundle failed', e)
  } finally {
    downloadingDebugIds.value = downloadingDebugIds.value.filter((id) => id !== record.id)
  }
}

const deletingIds = ref<number[]>([])
async function onDeleteRecord(record: RecordDTO) {
  deletingIds.value = [...deletingIds.value, record.id]
  try {
    await selfMediaApi.deleteRecord(record.id)
    const desktopStopRequested = record.status === 'running' && record.execution_channel === 'desktop'
    const tip = desktopStopRequested
      ? '已请求桌面客户端安全停止'
      : record.status === 'pending' ? '已取消该排队任务' : record.status === 'running' ? '已中断并删除' : '已删除'
    message.success(tip)
    // 详情抽屉正看着这条就顺手关掉,避免快照残留
    if (!desktopStopRequested && liveRecordId.value === record.id) {
      closeLiveDrawer()
    }
    reloadRecords()
  } catch (e) {
    console.error('[selfmedia] delete record failed', e)
  } finally {
    deletingIds.value = deletingIds.value.filter((id) => id !== record.id)
  }
}

// 多选批量删除/中断:发布中→中断并删,排队中→移除队列,失败→删,已发布→后端跳过。
async function onBatchDelete() {
  const ids = [...selectedRowKeys.value]
  if (!ids.length) return
  batchDeleting.value = true
  try {
    const { data } = await selfMediaApi.batchDeleteRecords(ids)
    const skipped = ids.length - (data.deleted || 0)
    message.success(`已处理 ${data.deleted || 0} 项${skipped > 0 ? `,${skipped} 项已跳过(受保护、一次性验收或记录不存在)` : ''}`)
    // 抽屉正看着被删的某条就关掉
    if (liveRecordId.value != null && ids.includes(liveRecordId.value)) {
      closeLiveDrawer()
    }
    clearSelection()
    reloadRecords()
  } catch (e) {
    console.error('[selfmedia] batch delete failed', e)
  } finally {
    batchDeleting.value = false
  }
}

// 一键停止全部「排队中」(按当前平台筛选;不影响发布中/已发布/失败)。
async function onCancelAllPending() {
  cancelAllLoading.value = true
  try {
    const { data } = await selfMediaApi.cancelPending(recordFilter.value.platform_code)
    if (data.deleted > 0) message.success(`已停止 ${data.deleted} 条排队中的任务`)
    else message.info('当前没有排队中的任务')
    reloadRecords()
  } catch (e) {
    console.error('[selfmedia] cancel pending failed', e)
  } finally {
    cancelAllLoading.value = false
  }
}

// 一键删除全部可安全删除的普通失败记录；最终提交证据和一次性真站验收记录仍保留。
async function onDeleteAllFailed() {
  deleteFailedLoading.value = true
  try {
    const { data } = await selfMediaApi.deleteAllFailed(recordFilter.value.platform_code)
    if (data.deleted > 0) message.success(`已删除 ${data.deleted} 条失败记录`)
    else message.info('当前没有失败记录')
    clearSelection() // 失败记录可能在勾选里,删后收敛
    reloadRecords()
  } catch (e) {
    console.error('[selfmedia] delete failed records failed', e)
  } finally {
    deleteFailedLoading.value = false
  }
}

// 失败错误码 → 可读标签;unknown / 无码时直接给 error_message(原始信息比笼统标签更有用)。
function errorLabel(record: RecordDTO): string {
  if (record.error_code === 'manual_review_failed') return '人工核对未确认收稿'
  if (isPreSubmitContentRejection(record)) return '发布前校验未通过'
  if (!record.error_code || record.error_code === 'unknown') {
    return record.error_message || '发布失败'
  }
  return (
    recordErrorLabel(record.error_code, record.platform_code) ||
    record.error_message ||
    '发布失败'
  )
}

function displayErrorMessage(record: RecordDTO): string | undefined {
  if (isPreSubmitContentRejection(record)) {
    return '本条记录未取得最终提交证据，不能据此判断平台拒稿。请核对平台草稿及既有发布结果。'
  }
  const msg = record.error_message
  if (record.error_code === 'format_repair_exhausted' && !finalSubmitProtected(record) &&
    msg?.includes('正文格式自动修复未通过')) {
    return `旧版错误文案：${msg}。当前线上发文流程已取消格式自动修复；本条记录在发布前停止。`
  }
  return msg
}

// 抽屉里的失败详情:标签已含同样内容时不再重复一遍。
function errorDetail(record: RecordDTO): string | undefined {
  const msg = displayErrorMessage(record)
  if (!msg || msg === errorLabel(record)) return undefined
  return msg
}

function goArticle(record: RecordDTO) {
  if (!record.article_id) return
  router.push({ name: 'article-detail', params: { id: record.article_id } })
}

function onPublished() {
  // 提交后切到记录 tab 看进度
  activeTab.value = 'records'
  recordPage.value = 1
  reloadRecords()
  startRecordPolling()
}

// ── 发布设置(文章去重 + 账号失败转投) ────────────────────────
const dedupMode = ref<DedupMode>('all')
const savedDedupMode = ref<DedupMode>('all') // 上次服务端确认的去重模式;onDedupChange 失败时回滚锚点
const accountFailover = ref(false)
const autoPublishWhenUnready = ref(false)
const settingsLoading = ref(false)
const settingsSaving = ref(false)
const dedupHint = computed(() => DEDUP_MODE_HINTS[dedupMode.value])

// 账号失败转投开关说明(小白向):解释行为 + 与去重的协同,避免误以为会重复多发。
const FAILOVER_HINT =
  '开启后,某个账号发文失败(如登录失效、被风控、超时)时,系统会自动挑选「同平台下还没发过这篇的其它账号」重试发文,直到某个账号成功或同平台账号都试过为止。配合「去重」一起用很安全:若文章已在别处成功发布,转投会被去重拦下,不会重复多发。适合同平台备了多个账号、希望提高发文成功率的场景。'

// 配图未就绪仍发开关说明:仅作用于自动 / 批量发布;手动单篇发布在弹窗里另有「生成中拦截 + 失败确认」。
const AUTO_PUBLISH_UNREADY_HINT =
  '关闭(默认):自动 / 批量发布时,若文章配图生成失败或超时未完成,则跳过该文章不发,绝不发出缺图的文章。开启:即使配图未就绪也仍强行发出(可能少图 / 含坏图),避免任务长期卡在队列里。注意:正在生成中的配图始终会等待完成,本开关只决定「失败 / 超时」后是发还是跳过。'

async function loadSettings() {
  if (!enabled.value) return
  settingsLoading.value = true
  try {
    const { data } = await selfMediaApi.getSettings()
    dedupMode.value = data.dedup_mode || 'all'
    savedDedupMode.value = dedupMode.value
    accountFailover.value = !!data.account_failover
    autoPublishWhenUnready.value = !!data.auto_publish_when_unready
    if (data.online_publish_enabled !== undefined) {
      applyOnlinePublishPolicy(data)
    }
  } catch (e) {
    console.error('[selfmedia] load settings failed', e)
  } finally {
    settingsLoading.value = false
  }
}

// 选中即存。a-radio-group @change 只给 DOM 事件、不提供旧值,故用 savedDedupMode 记录上次服务端
// 确认值作回滚锚点;change 触发时 dedupMode 已是新值,失败时本地直接回滚(不依赖二次 GET 成功)。
async function onDedupChange() {
  const next = dedupMode.value
  settingsSaving.value = true
  try {
    await selfMediaApi.updateSettings({ dedup_mode: next })
    savedDedupMode.value = next
    message.success('已保存去重设置')
  } catch (e) {
    console.error('[selfmedia] save dedup mode failed', e)
    dedupMode.value = savedDedupMode.value // 回滚到上次服务端确认值,保证 UI 与服务端一致
    message.error('保存失败,已恢复原设置')
  } finally {
    settingsSaving.value = false
  }
}

// 切换即存。v-model 已把 accountFailover 更新为新值;先快照旧值,失败时直接回滚。
async function onFailoverChange() {
  const next = accountFailover.value
  const prev = !next
  settingsSaving.value = true
  try {
    await selfMediaApi.updateSettings({ account_failover: next })
    message.success(next ? '已开启账号失败转投' : '已关闭账号失败转投')
  } catch (e) {
    console.error('[selfmedia] save account_failover failed', e)
    accountFailover.value = prev // 本地直接回滚,保证 UI 与服务端一致
    message.error('保存失败,已恢复原设置')
  } finally {
    settingsSaving.value = false
  }
}

// 切换即存。同 onFailoverChange:v-model 已更新为新值,失败时回滚到旧值。
async function onAutoPublishWhenUnreadyChange() {
  const next = autoPublishWhenUnready.value
  const prev = !next
  settingsSaving.value = true
  try {
    await selfMediaApi.updateSettings({ auto_publish_when_unready: next })
    message.success(next ? '已开启:配图未就绪仍强发' : '已关闭:配图未就绪则跳过不发')
  } catch (e) {
    console.error('[selfmedia] save auto_publish_when_unready failed', e)
    autoPublishWhenUnready.value = prev // 本地直接回滚,保证 UI 与服务端一致
    message.error('保存失败,已恢复原设置')
  } finally {
    settingsSaving.value = false
  }
}

// ── 实时发布画面 ──────────────────────────────────────────────
const liveOpen = ref(false)
const liveRecordId = ref<number | null>(null)
const liveRecordSnapshot = ref<RecordDTO | null>(null)

// 优先取列表里最新的同 id 记录(轮询会刷新),取不到回落打开时的快照。
const liveRecord = computed<RecordDTO | null>(() => {
  if (liveRecordId.value == null) return null
  return records.value.find((r) => r.id === liveRecordId.value) || liveRecordSnapshot.value
})
const liveStatus = computed<RecordStatus>(() => liveRecord.value?.status || 'pending')
const successSubTitle = computed(() => {
  const r = liveRecord.value
  if (!r) return ''
  if (r.extra?.manual_review?.outcome === 'success') {
    if (r.extra.manual_review.platform_review_status === 'pending_review') return `企业管理员于 ${fmtTime(r.extra.manual_review.reviewed_at)} 核对内容管理显示审核中，平台已收稿。`
    if (r.extra.manual_review.platform_review_status === 'review_rejected') return `企业管理员于 ${fmtTime(r.extra.manual_review.reviewed_at)} 核对平台已收稿，审核未通过。`
    return `企业管理员于 ${fmtTime(r.extra.manual_review.reviewed_at)} 人工核对确认平台收稿。`
  }
  if (r.extra?.verification_method === 'legacy_inferred') return '自动推断确认：当前登录账号的完整已投稿或审核列表中，仅找到一条同标题内容。缺少旧账号绑定或平台时间，请管理员复核。'
  if (r.extra?.verification_method) return '只读核验确认：已找到与账号、标题及投稿时间匹配的唯一条目。'
  if (r.extra?.submission_receipt === 'post_submit_navigation') {
    const target = ({ article: '文章页', submitted_list: '已投稿或审核列表', success_page: '平台成功页' } as const)[r.extra.navigation_target_kind || 'article']
    return `最终点击后已进入加载完成的${target}，据页面跳转确认发布成功。`
  }
  if (r.extra?.submission_receipt === 'final_click_submitted') {
    return '已完成最终发布按钮点击且未检测到平台拒稿，已判定发布成功（平台审核通过后可到对应后台查看链接）。'
  }
  if (r.published_url) return ''
  // 有审核中预览链(目前仅网易号):公开链审核通过前打不开,引导用预览链
  if (r.extra?.preview_url) return '文章审核中:公开链接审核通过后才生效;现在可点「审核中预览」查看(需在已登录该账号的浏览器打开)'
  return '平台审核通过后才会有公开链接,可稍后在列表刷新查看'
})
const liveCurrentStep = computed(() => liveRecord.value?.current_step || liveRecord.value?.extra?.current_step || '')
const liveSteps = computed<string[]>(() => liveRecord.value?.extra?.step_history || [])
const liveWsUrl = computed(() => (liveRecordId.value != null ? buildRecordViewerWsUrl(liveRecordId.value) : ''))

// 线上手动重试/手动重发实时画面人工介入状态
const canOnlineIntervention = computed(() => liveRecord.value?.extra?.allow_manual_intervention === true)
const isFinalSubmitLocked = computed(() => Boolean(liveRecord.value?.final_submit_started_at || liveRecord.value?.extra?.submit_state))
const isManualIntervening = computed(() => liveRecord.value?.control_mode === 'manual')
const liveViewerReadonly = computed(() => !isManualIntervening.value)

const interventionLoading = ref(false)
const remainingInterventionSeconds = ref<number | null>(null)
let interventionTimer: ReturnType<typeof setInterval> | null = null

const interventionCountdownText = computed(() => {
  const sec = remainingInterventionSeconds.value
  if (sec == null) return undefined
  if (sec <= 0) return '人工介入剩余时间已到，系统将自动同步状态'
  const mins = Math.floor(sec / 60)
  const rem = sec % 60
  return mins > 0
    ? `本次人工介入剩余约 ${mins} 分 ${String(rem).padStart(2, '0')} 秒`
    : `本次人工介入剩余约 ${rem} 秒`
})

function startInterventionCountdown(seconds?: number) {
  stopInterventionCountdown()
  if (typeof seconds !== 'number' || !Number.isFinite(seconds)) return
  remainingInterventionSeconds.value = Math.max(0, Math.floor(seconds))
  interventionTimer = setInterval(() => {
    if (remainingInterventionSeconds.value == null || remainingInterventionSeconds.value <= 0) {
      stopInterventionCountdown()
      return
    }
    remainingInterventionSeconds.value -= 1
  }, 1000)
}

function stopInterventionCountdown() {
  if (interventionTimer) {
    clearInterval(interventionTimer)
    interventionTimer = null
  }
}

function patchLiveRecordLocal(id: number, patch: Partial<RecordDTO>) {
  const idx = records.value.findIndex((r) => r.id === id)
  if (idx >= 0) {
    records.value[idx] = { ...records.value[idx], ...patch }
  }
  if (liveRecordSnapshot.value?.id === id) {
    liveRecordSnapshot.value = { ...liveRecordSnapshot.value, ...patch }
  }
}

async function refreshLiveRecord() {
  const id = liveRecordId.value
  if (!liveOpen.value || id == null) return
  try {
    const { data } = await selfMediaApi.getRecord(id)
    liveRecordSnapshot.value = data
    const idx = records.value.findIndex((r) => r.id === id)
    if (idx >= 0) {
      records.value[idx] = data
    }
  } catch {
    /* 记录可能已被删除或暂时不可达,静默 */
  }
}

async function onPauseIntervention() {
  const record = liveRecord.value
  if (!record || interventionLoading.value || isFinalSubmitLocked.value) return
  interventionLoading.value = true
  try {
    const { data } = await selfMediaApi.pauseRecordIntervention(record.id)
    const nextMode = (data.control_mode as RecordDTO['control_mode']) || 'manual'
    patchLiveRecordLocal(record.id, {
      control_mode: nextMode,
      ...(data.manual_intervention_at ? { manual_intervention_at: data.manual_intervention_at } : {}),
    })
    startInterventionCountdown(data.remaining_intervention_seconds)
    message.success('已暂停自动发布，请直接在画面中操作')
    await refreshLiveRecord()
  } catch (e) {
    console.error('[selfmedia] pause intervention failed', e)
    await refreshLiveRecord()
  } finally {
    interventionLoading.value = false
  }
}

async function onResumeIntervention() {
  const record = liveRecord.value
  if (!record || interventionLoading.value) return
  interventionLoading.value = true
  try {
    const { data } = await selfMediaApi.resumeRecordIntervention(record.id)
    const nextMode = (data.control_mode as RecordDTO['control_mode']) || 'agent'
    patchLiveRecordLocal(record.id, { control_mode: nextMode })
    stopInterventionCountdown()
    remainingInterventionSeconds.value = null
    message.success('已恢复自动发布')
    await refreshLiveRecord()
  } catch (e) {
    console.error('[selfmedia] resume intervention failed', e)
    await refreshLiveRecord()
  } finally {
    interventionLoading.value = false
  }
}

function onViewerModeChange(readonly: boolean) {
  if (readonly) {
    stopInterventionCountdown()
    remainingInterventionSeconds.value = null
  }
  void refreshLiveRecord()
}

watch([isManualIntervening, liveStatus], ([manual, status]) => {
  if (!manual || status !== 'running') {
    stopInterventionCountdown()
    remainingInterventionSeconds.value = null
  }
})

function controlModeText(value?: RecordDTO['control_mode']): string {
  return ({
    agent: 'Agent 控制',
    manual: '人工介入中，自动发布已暂停',
    human_active: '人工操作中，Agent 已暂停',
    resume_validating: '等待恢复校验',
    paused: '已暂停',
    final_submitting: '最终提交中',
  } as Record<string, string>)[value || ''] || '状态同步中'
}

function openLive(record: RecordDTO) {
  liveRecordId.value = record.id
  liveRecordSnapshot.value = record
  remainingInterventionSeconds.value = null
  stopInterventionCountdown()
  liveOpen.value = true
  startRecordPolling()
}

function closeLiveDrawer() {
  liveOpen.value = false
  onLiveClose()
}

function onLiveCloseRequest() {
  if (liveStatus.value === 'running' && isManualIntervening.value) {
    Modal.confirm({
      title: '确认关闭发布详情窗口？',
      content: '当前正处于人工介入暂停状态，关闭窗口不会自动恢复发布；请先点击「结束介入，继续发布」或确认稍后回来继续',
      okText: '仍然关闭',
      cancelText: '继续介入',
      onOk: () => {
        closeLiveDrawer()
      },
    })
    return
  }
  closeLiveDrawer()
}

function onLiveClose() {
  stopInterventionCountdown()
  remainingInterventionSeconds.value = null
  liveRecordId.value = null
  liveRecordSnapshot.value = null
  if (!records.value.some((r) => r.status === 'pending' || r.status === 'running')) stopRecordPolling()
}

// refreshLiveIfDetached 抽屉打开、但其记录已不在当前(过滤后的)列表里时,单独拉一次刷新快照。
// 修「状态筛选=发布中时,任务发完变 success 从列表消失 → 抽屉回落到过期快照,永远卡在『发布中』+
// 死掉的实时画面」:命中不到列表就 getRecord 一次,让终态(成功链接/失败原因)能进入抽屉。
async function refreshLiveIfDetached() {
  const id = liveRecordId.value
  if (!liveOpen.value || id == null) return
  if (records.value.some((r) => r.id === id)) return // 还在列表里,computed 用最新行即可
  try {
    const { data } = await selfMediaApi.getRecord(id)
    liveRecordSnapshot.value = data
  } catch {
    /* 记录可能已被删除,静默 */
  }
}

// ── 生命周期 ──────────────────────────────────────────────────
function onTabChange() {
  if (activeTab.value === 'records') {
    reloadRecords()
    startRecordPolling()
  }
  else if (activeTab.value === 'settings') loadSettings()
}

// 支持 ?tab=records 直达发布记录(文章页发布弹窗的「查看发布记录」会带这个参数跳过来)。
// 放在 reloadRecords 等声明之后,immediate 触发时依赖均已就绪。
watch(
  () => route.query.tab,
  (t) => {
    if (t === 'records') {
      activeTab.value = 'records'
      reloadRecords()
      startRecordPolling()
    }
  },
  { immediate: true },
)

const fmtShort = (value?: string) => formatDateTime(value)
const fmtTime = (value?: string) => formatDateTime(value)

onMounted(async () => {
  if (!enabled.value) return
  await loadPlatforms()
  await loadAccounts()
  if (authStore.canManage) {
    loadSettings() // 不阻塞首帧;切到「发布设置」tab 时也会再拉
  }
})

onBeforeUnmount(() => {
  stopRecordPolling()
  stopInterventionCountdown()
  if (dryRunInspectionID.value) void selfMediaApi.closeDryRunInspection(dryRunInspectionID.value)
})
</script>

<style scoped>
.flex-between {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.mb-3 {
  margin-bottom: 12px;
}
.sm-inspection-actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
}
.sm-acc-name {
  font-weight: var(--g-fw-medium, 500);
  color: var(--g-text-1, #1f1f1f);
}
.sm-platform-cell {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  line-height: 1.4;
}
.sm-platform-hint {
  margin-top: 3px;
  color: var(--g-error, #cf1322);
  font-size: 11px;
  line-height: 1.45;
}
.sm-ai-source {
  color: var(--g-text-2, #595959);
  font-size: var(--g-fs-sm, 12px);
  line-height: 1.55;
  overflow-wrap: anywhere;
}
.sm-link {
  color: var(--g-primary, #535bf2);
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  display: inline-block;
  max-width: 100%;
}
.sm-step {
  color: var(--g-text-2, #595959);
  font-size: var(--g-fs-sm, 12px);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  display: inline-block;
  max-width: 100%;
}
.sm-step--error {
  color: var(--g-error, #cf1322);
  cursor: help;
}
.sm-step-agent {
  display: block;
  color: var(--g-text-3, #8c8c8c);
  font-size: 10px;
}
.sm-time {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
}
.sm-time__main {
  color: var(--g-text-2, #595959);
  font-size: var(--g-fs-sm, 12px);
  white-space: nowrap;
}
.sm-time__sub {
  color: var(--g-success, #389e0d);
  font-size: 11px;
  white-space: nowrap;
}
.sm-live-readonly-tip {
  margin-bottom: 10px;
}
.sm-live-intervention-bar :deep(.ant-alert-action) {
  margin-inline-start: 12px;
  align-self: center;
}
.sm-desktop-progress {
  margin: 0 2px 14px;
  padding: 10px 12px;
  border: 1px solid var(--g-border, #f0f0f0);
  border-radius: var(--g-radius-md, 8px);
  background: var(--g-fill-quaternary, #fafafa);
}
.sm-desktop-progress__meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 18px;
  color: var(--g-text-3, #8c8c8c);
  font-size: var(--g-fs-sm, 12px);
}
.sm-live-divider {
  font-size: var(--g-fs-sm, 13px);
}
.sm-live-steps {
  padding: 4px 2px 0;
}
.sm-live-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.sm-live-title {
  font-weight: var(--g-fw-bold, 700);
  color: var(--g-text-1, #1f1f1f);
}
.sm-live-sub {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  margin-top: 2px;
}
.sm-live-step {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  margin-bottom: 12px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border-radius: var(--g-radius-md, 8px);
  font-size: var(--g-fs-sm, 13px);
  color: var(--g-text-2, #595959);
}
.sm-batch-bar {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 8px 14px;
  background: var(--g-primary-bg-2, #f5f6ff);
  border: 1px solid var(--g-primary, #535bf2);
  border-radius: var(--g-radius-md, 8px);
}
.sm-batch-bar__count {
  font-weight: var(--g-fw-medium, 500);
  color: var(--g-text-1, #1f1f1f);
}
.sm-settings {
  max-width: 720px;
  padding: 8px 4px;
}
.sm-set-hint {
  margin-top: 8px;
  font-size: var(--g-fs-sm, 13px);
  line-height: 1.7;
  color: var(--g-text-2, #595959);
}
.sm-switch-label {
  margin-left: 10px;
  font-size: var(--g-fs-sm, 13px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-set-tip {
  margin-top: 16px;
}
.sm-limit-hint {
  margin-left: 6px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-proxy-ip {
  font-family: var(--g-font-mono, ui-monospace, monospace);
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-2, #595959);
}
.sm-proxy-loc {
  margin-left: 4px;
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-proxy-none {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
}
.sm-success-note {
  font-size: var(--g-fs-sm, 12px);
  color: var(--g-text-3, #8c8c8c);
  cursor: help;
}
@media (max-width: 768px) {
  .flex-between { align-items: flex-start; flex-wrap: wrap; }
  .sm-settings { max-width: none; }
  .sm-live-head { flex-wrap: wrap; }
}
@media (max-width: 480px) {
  .flex-between { align-items: stretch; flex-direction: column; }
  .flex-between > :deep(.ant-space) { width: 100%; flex-wrap: wrap; }
  .sm-batch-bar { align-items: stretch; flex-direction: column; }
  .sm-switch-label,
  .sm-limit-hint,
  .sm-proxy-loc { display: block; margin: 6px 0 0; }
}
</style>
