<template>
  <div class="page-wrap">
    <PageHeader eyebrow="TENANT OPERATIONS" title="企业管理" subtitle="organizations 表 · 跨租户操作" />
    <SectionCard flush>
      <template #actions>
        <a-input v-model:value="keyword" placeholder="搜索名称" allow-clear style="width: 240px" @press-enter="reload" />
        <a-select v-model:value="statusFilter" allow-clear placeholder="状态" style="width: 140px">
          <a-select-option :value="1">启用</a-select-option>
          <a-select-option :value="0">停用</a-select-option>
        </a-select>
        <a-button type="primary" @click="reload">查询</a-button>
        <a-button type="primary" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建企业
        </a-button>
      </template>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
        row-key="id"
        :scroll="{ x: scrollX }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'status'">
            <a-tag :color="record.status === 1 ? 'green' : 'default'">
              {{ record.status === 1 ? '启用' : '停用' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'plan'">
            <a-tag color="blue">{{ record.service_plan }}</a-tag>
          </template>
          <template v-else-if="column.key === 'balance'">
            <span class="balance-amt">{{ ((record.balance_cents || 0) / 100).toFixed(2) }} 元</span>
          </template>
          <template v-else-if="column.key === 'last_recharge'">
            <template v-if="record.last_recharge_cents">
              <span>¥{{ (record.last_recharge_cents / 100).toFixed(2) }}</span>
              <span v-if="record.last_recharge_at" class="text-xs text-gray-400">
                · {{ formatDateTime(record.last_recharge_at) }}
              </span>
            </template>
            <span v-else class="text-gray-400">—</span>
          </template>
          <template v-else-if="column.key === 'expires'">
            <template v-if="record.service_expires_at">
              <a-tag :color="dayColor(record.service_expires_at)">
                {{ daysLeftText(record.service_expires_at) }}
              </a-tag>
              <div class="text-xs text-gray-400">{{ formatDateTime(record.service_expires_at) }}</div>
            </template>
            <a-tag v-else color="blue">永久</a-tag>
          </template>
          <template v-else-if="column.key === 'cert'">
            <a-tag :color="certColor(record.cert_status)">{{ certLabel(record.cert_status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'agent' && !srv.isNode">
            <a-tag v-if="record.parent_agent_id && record.parent_agent_id > 0" color="purple">
              {{ record.agent_name || ('#' + record.parent_agent_id) }}
            </a-tag>
            <span v-else class="text-xs text-gray-400">直属</span>
          </template>
          <template v-else-if="column.key === 'features'">
            <!-- 单行紧凑色码芯片:官网/测评=开(蓝)/关(灰);文章/任务审核=审(琥珀)/免(青)。
                 颜色编码状态 + tooltip 给完整释义,既消除原来的 2 排换行拥挤,又不丢信息。 -->
            <div class="feat-cell">
              <a-tooltip :title="`AI 官网:${record.storefront_enabled === 1 ? '已开通' : '未开通'}`">
                <span class="feat-chip" :class="record.storefront_enabled === 1 ? 'is-on' : 'is-off'">官网</span>
              </a-tooltip>
              <a-tooltip :title="`AI 测评:${record.metric_enabled === 1 ? '已开通' : '未开通'}`">
                <span class="feat-chip" :class="record.metric_enabled === 1 ? 'is-on' : 'is-off'">测评</span>
              </a-tooltip>
              <a-tooltip :title="`文章发布:${record.article_review_required === 1 ? '需平台审核' : '免审直发'}`">
                <span class="feat-chip" :class="record.article_review_required === 1 ? 'is-gate' : 'is-free'">文章</span>
              </a-tooltip>
              <a-tooltip :title="`自动任务:${record.automation_review_required === 1 ? '需平台审核' : '免审直用'}`">
                <span class="feat-chip" :class="record.automation_review_required === 1 ? 'is-gate' : 'is-free'">任务</span>
              </a-tooltip>
            </div>
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space :size="4">
              <a-button type="link" size="small" @click="openExtend(record)">续期</a-button>
              <a-button type="link" size="small" @click="openAdjust(record)">{{ srv.isNode ? '充值' : '调账' }}</a-button>
              <a-button type="link" size="small" @click="openSettings(record)">设置</a-button>
              <a-dropdown>
                <a-button type="link" size="small">更多 <DownOutlined /></a-button>
                <template #overlay>
                  <a-menu @click="(info: MenuClickInfo) => onMoreAction(info, record)">
                    <a-menu-item key="edit">编辑</a-menu-item>
                    <a-menu-item key="impersonate">代入企业</a-menu-item>
                    <a-menu-item key="cert">认证审核</a-menu-item>
                    <a-menu-item key="rebuild" :disabled="rebuildingId === record.id">
                      {{ rebuildingId === record.id ? '向量库重建中…' : '重建向量库' }}
                    </a-menu-item>
                    <a-menu-item key="toggle">{{ record.status === 1 ? '停用' : '启用' }}</a-menu-item>
                    <a-menu-divider />
                    <a-menu-item key="delete" danger>删除</a-menu-item>
                  </a-menu>
                </template>
              </a-dropdown>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="extendOpen" title="服务期调整" @ok="onExtend" :confirm-loading="extending">
      <a-form layout="vertical">
        <a-form-item label="目标企业">
          <a-input :value="extendTarget?.name + ' (' + extendTarget?.service_plan + ')'" disabled />
        </a-form-item>
        <a-form-item label="当前到期">
          <a-input :value="extendTarget?.service_expires_at ? formatDateTime(extendTarget.service_expires_at) : '永久'" disabled />
        </a-form-item>
        <a-form-item label="调整方式">
          <a-radio-group v-model:value="extendMode" button-style="solid">
            <a-radio-button value="adjust">按时长增减</a-radio-button>
            <a-radio-button value="absolute">指定到期日</a-radio-button>
            <a-radio-button value="permanent">设为永久</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="extendMode === 'adjust'" label="调整时长" required>
          <a-input-group compact>
            <a-input-number v-model:value="extendAmount" :step="1" style="width: 60%" placeholder="正=延长 / 负=缩短" />
            <a-select v-model:value="extendUnit" style="width: 40%">
              <a-select-option value="day">天</a-select-option>
              <a-select-option value="month">月</a-select-option>
              <a-select-option value="quarter">季</a-select-option>
              <a-select-option value="year">年</a-select-option>
            </a-select>
          </a-input-group>
          <div class="text-xs text-gray-400 mt-1">正数=延长(已过期则从今天起算);负数=缩短(不早于创建日)</div>
        </a-form-item>
        <a-form-item v-else-if="extendMode === 'absolute'" label="指定到期日" required>
          <a-date-picker
            v-model:value="extendDate"
            value-format="YYYY-MM-DD"
            style="width: 100%"
            placeholder="选择到期日期"
          />
          <div class="text-xs text-gray-400 mt-1">服务期到该日 23:59 结束;可早于当前到期日=缩短。</div>
        </a-form-item>
        <a-alert
          v-else-if="extendMode === 'permanent'"
          type="warning"
          show-icon
          message="设为永久后该企业服务不会到期,将绕过到期门禁,请谨慎使用(仅适合内部/演示/战略客户)。"
          class="mb-3"
        />
        <a-form-item label="切换套餐">
          <a-select v-model:value="extendPlan" allow-clear placeholder="不切换则留空">
            <a-select-option value="trial">trial(试用)</a-select-option>
            <a-select-option value="basic">basic</a-select-option>
            <a-select-option value="pro">pro</a-select-option>
            <a-select-option value="enterprise">enterprise</a-select-option>
          </a-select>
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal
      v-model:open="adjustOpen"
      :title="`${srv.isNode ? '给客户充值' : '手工调账'} — ${adjustTarget?.display_name || adjustTarget?.name || ''}`"
      :confirm-loading="adjusting"
      :ok-text="srv.isNode ? '确认充值' : '确认调账'"
      @ok="onAdjust"
    >
      <p class="text-xs text-gray-500">
        当前:余额 {{ (adjustWallet.balance_cents / 100).toFixed(2) }} 元 · 算力值 {{ adjustWallet.credits }}
      </p>
      <a-form layout="vertical">
        <a-form-item :label="srv.isNode ? '余额充值(元,只能充值)' : '余额增减(元,正=增 / 负=减)'">
          <a-input-number v-model:value="adjustYuan" :min="srv.isNode ? 0 : undefined" :step="100" style="width: 100%" />
        </a-form-item>
        <a-form-item :label="srv.isNode ? '算力值充值(只能充值)' : '算力值增减(正=增 / 负=减)'">
          <a-input-number v-model:value="adjustCredits" :min="srv.isNode ? 0 : undefined" :step="100" style="width: 100%" />
        </a-form-item>
        <a-form-item v-if="!srv.isNode" label="备注(记入流水)">
          <a-input v-model:value="adjustMemo" placeholder="如:活动赠送 / 退款补偿 / 对账修正" />
        </a-form-item>
        <div v-if="srv.isNode" class="text-xs text-gray-400">
          给客户充值将从你的「代理钱包」中心额度按等额扣除(余额/算力各自扣);代理中心额度不足会被拒绝,请先到「代理钱包」充值。客户只能充值、不能扣减。
        </div>
        <div v-else class="text-xs text-gray-400">减账时余额/算力值不足将失败。每笔调账都会写入对应流水可追溯。</div>
      </a-form>
    </a-modal>

    <a-modal v-model:open="certReviewOpen" title="企业认证审核" width="640px" :footer="null">
      <template v-if="certTarget">
        <a-descriptions :column="2" size="small" bordered class="mb-3">
          <a-descriptions-item label="企业">{{ certTarget.name }}</a-descriptions-item>
          <a-descriptions-item label="当前状态">
            <a-tag :color="certColor(certTarget.cert_status)">{{ certLabel(certTarget.cert_status) }}</a-tag>
          </a-descriptions-item>
          <a-descriptions-item label="提交时间">{{ formatDateTime(certTarget.cert_submitted_at, '-') }}</a-descriptions-item>
          <a-descriptions-item label="最近审核">{{ formatDateTime(certTarget.cert_reviewed_at, '-') }}</a-descriptions-item>
        </a-descriptions>
        <a-card title="提交材料" size="small" class="mb-3">
          <pre class="cert-payload">{{ formatPayload(certTarget.cert_payload) }}</pre>
        </a-card>
        <a-form layout="vertical">
          <a-form-item label="审核备注(驳回时务必填)">
            <a-textarea v-model:value="certNote" :rows="3" placeholder="说明通过/驳回的原因,会同步给企业" />
          </a-form-item>
        </a-form>
        <div class="text-right">
          <a-space>
            <a-button danger :loading="reviewing" @click="onCertReview('rejected')">驳回</a-button>
            <a-button type="primary" :loading="reviewing" @click="onCertReview('approved')">通过</a-button>
          </a-space>
        </div>
      </template>
    </a-modal>

    <a-modal v-model:open="editorOpen" :title="editing.id ? '编辑企业' : '新建企业'" width="560px" @ok="onSave" :confirm-loading="saving">
      <a-form layout="vertical">
        <a-form-item label="名称（唯一）" required>
          <a-input v-model:value="editing.name" :disabled="!!editing.id" placeholder="如：演示企业" />
        </a-form-item>
        <a-form-item label="显示名">
          <a-input v-model:value="editing.display_name" />
        </a-form-item>
        <a-form-item label="行业">
          <a-input v-model:value="editing.industry" placeholder="如：智能制造 / 教育 / 医疗" />
        </a-form-item>
        <a-form-item label="描述">
          <a-textarea v-model:value="editing.description" :rows="3" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 企业设置抽屉:把原表格里 4 个内联开关收纳到这里,按「功能开关 / 审核门禁」分组 -->
    <a-drawer
      v-model:open="settingsOpen"
      :title="`企业设置 — ${settingsOrg?.display_name || settingsOrg?.name || ''}`"
      width="440"
    >
      <template v-if="settingsOrg">
        <div class="drawer-group-title">功能开关</div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 官网 / 立门面</div>
            <div class="d">建站、AI 客服、留资、自定义域名。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.storefront_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleStorefront(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 测评</div>
            <div class="d">开通后企业可发起测评任务。默认开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.metric_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleMetric(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div v-if="!srv.isNode" class="drawer-row drawer-row--stacked">
          <div class="drawer-row__label">
            <div class="t">AI 测评账号来源</div>
            <div class="d">
              切换只影响之后启动的任务；平台托管使用「测效果 → AI 账号管理」里正常的运营账号，不会回退到企业自有账号。
            </div>
          </div>
          <a-radio-group
            :value="metricAccountSource(settingsOrg)"
            :disabled="!!busyOrg[settingsOrg.id]"
            button-style="solid"
            @change="onMetricAccountSourceChange"
          >
            <a-radio-button value="tenant">企业自有账号</a-radio-button>
            <a-radio-button value="platform">平台托管账号</a-radio-button>
          </a-radio-group>
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 生图</div>
            <div class="d">开通后企业可用 AI 生成图库图片、文章封面与正文插图(消耗生图额度)。关闭时门户完全隐藏生图入口,配图只走图库选图。默认关闭。</div>
          </div>
          <a-switch
            :checked="settingsOrg.image_gen_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleImageGen(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 模型</div>
            <div class="d">该企业内容生成(文章 / 标题 / AI 客服)使用的 LLM 模型;默认平台自动选优,所选模型下线时自动回落默认。</div>
          </div>
          <a-select
            :value="settingsOrg.llm_provider_id ?? 0"
            :loading="!!busyModel[settingsOrg.id]"
            style="min-width: 200px"
            @change="(v: number) => setModel(settingsOrg!, Number(v))"
          >
            <a-select-option :value="0">平台默认(自动)</a-select-option>
            <a-select-option v-for="m in llmModels" :key="m.id" :value="m.id">{{ m.name }}</a-select-option>
          </a-select>
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 数据看板</div>
            <div class="d">开通后生成一份可公开分享的 AI 数据看板。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.dashboard_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleDashboard(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <!-- 自媒体发文:仅当前管理端被授权时整行才存在(中心恒有;节点须中心授权能力位);
             未授权代理对此功能完全无感知——v-if 整行省略,绝不用 :disabled 露出灰开关。 -->
        <div v-if="selfmediaAllowed" class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">自媒体发文</div>
            <div class="d">开启后企业可在「铺矩阵·自媒体账号管理」登录自媒体平台并发文。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.selfmedia_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleSelfmedia(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <!-- 自定义站点(迁移0169):授权口径同自媒体,未授权整行省略。 -->
        <div v-if="customSiteAllowed" class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">自定义站点</div>
            <div class="d">开启后企业可在「铺矩阵·自定义站点」接入自己的网站(WordPress/Webhook)并发文,免审核不扣费。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.custom_site_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleCustomSite(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div v-if="customSiteAllowed && settingsOrg.custom_site_enabled === 1" class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">站点数上限</div>
            <div class="d">该企业最多可配的自定义站点数;0=不限,默认 10。</div>
          </div>
          <a-input-number
            :value="settingsOrg.custom_site_limit ?? 10"
            :min="0"
            :precision="0"
            style="width: 100px"
            @change="(v: number | string | null) => setCustomSiteLimit(settingsOrg!, Number(v ?? 0))"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">固定出口 IP</div>
            <div class="d">
              作用于该企业的 <b>AI 测评 + 自媒体发文</b>。开启后企业长期使用同一个出口 IP；
              同一代理可由多家企业共享，不代表独占。代理在「代理 IP 池」管理。
            </div>
          </div>
          <a-switch
            :checked="settingsOrg.proxy_dedicated === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleFixedProxyRoute(settingsOrg!, v)"
          />
        </div>
        <a-alert
          v-if="proxyRouteErrMsg"
          type="error"
          show-icon
          closable
          :message="proxyRouteErrMsg"
          class="fixed-route-err"
          @close="proxyRouteErrMsg = ''"
        />
        <div v-if="settingsOrg.proxy_dedicated === 1" class="fixed-route-extra">
          <a-spin :spinning="proxyRouteLoading">
            <a-alert
              v-if="proxyRoute?.state === 'unassigned'"
              type="warning"
              show-icon
              message="待分配"
              description="当前没有健康且流量可用的代理，固定出口保持开启并禁止服务器直连。"
            />
            <a-alert
              v-else-if="proxyRoute?.state === 'unavailable'"
              type="error"
              show-icon
              message="当前固定 IP 不可用"
              description="活动会话不会切换 IP；下一次新会话将自动换绑健康代理。"
            />
            <div v-if="proxyRoute?.proxy" class="fixed-route-card">
              <div class="fixed-route-card__ip">{{ proxyRoute.proxy.ip }}</div>
              <div class="fixed-route-card__meta">
                <span>{{ proxyRoute.proxy.location || '地区未知' }}</span>
                <a-tag :color="proxyRoute.proxy.status === 'healthy' ? 'green' : 'red'">
                  {{ proxyRoute.proxy.status === 'healthy' ? '健康' : proxyRoute.proxy.status }}
                </a-tag>
                <span>{{ proxyRoute.proxy.binding_tenant_count }} 家企业固定使用</span>
              </div>
            </div>
            <a-space class="fixed-route-actions">
              <a-button size="small" :loading="!!busyOrg[settingsOrg.id]" @click="autoAssignFixedRoute">
                {{ proxyRoute?.state === 'assigned' ? '重新分配' : '自动分配' }}
              </a-button>
              <a-button size="small" :disabled="!proxyRoute?.candidates.length" @click="openProxyPicker">
                选择指定 IP
              </a-button>
            </a-space>
          </a-spin>
        </div>
        <div v-if="settingsOrg.dashboard_enabled === 1" class="dashboard-extra">
          <div v-if="dashboardFabAllowed" class="dashboard-extra__field">
            <div class="dashboard-extra__caption">
              真假数据百分比:0 = 全真实,100 = 全亮眼虚构。
            </div>
            <a-slider
              v-model:value="dashboardRatio"
              :min="0"
              :max="100"
              :step="5"
              :tip-formatter="(v: number) => v + '%'"
              @afterChange="onDashboardRatio"
            />
          </div>
          <div class="dashboard-extra__field">
            <div class="dashboard-extra__caption">
              该企业 AI 数据看板的公开分享链接,发给客户即可查看(无需登录)。
            </div>
            <a-input-group compact>
              <a-input :value="dashboardShareUrl" readonly style="width: calc(100% - 88px)" />
              <a-button @click="copyShareUrl">复制链接</a-button>
            </a-input-group>
            <div v-if="dashboardShareUrl" class="dashboard-extra__open">
              <a :href="dashboardShareUrl" target="_blank" rel="noopener">在新标签打开</a>
            </div>
          </div>
          <div v-if="dashboardFabAllowed" class="dashboard-extra__field">
            <DashboardTransparencyPanel
              :key="settingsOrg.id"
              :loader="() => orgsApi.getDashboardTransparency(settingsOrg!.id).then((r) => r.data)"
            />
          </div>
        </div>

        <!-- 节点形态:充值入口由「系统设置→关闭名下客户自助充值入口」节点级总闸统一管控,不在此逐客户设置 -->
        <div v-if="!srv.isNode" class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">充值下单</div>
            <div class="d">关闭后该企业无法自助扫码充值;不影响已有余额消费与代理代充。</div>
          </div>
          <a-switch
            :checked="settingsOrg.recharge_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleRecharge(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">余额兑换算力</div>
            <div class="d">关闭后该企业无法把钱包余额兑换成算力;不影响已有算力消费。</div>
          </div>
          <a-switch
            :checked="settingsOrg.credit_exchange_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleCreditExchange(settingsOrg!, v ? 1 : 0)"
          />
        </div>

        <div class="drawer-group-title">审核门禁</div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">文章发布审核</div>
            <div class="d">开启=媒体广场投放需平台审核后才对外发布;关闭=投放即自动放行。默认开启。</div>
          </div>
          <a-switch
            :checked="settingsOrg.article_review_required === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleArticleReview(settingsOrg!, v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">自动任务审核</div>
            <div class="d">开启=自动任务模板需平台审核通过才能启用;关闭=保存即自动通过。默认开启。</div>
          </div>
          <a-switch
            :checked="settingsOrg.automation_review_required === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleAutomationReview(settingsOrg!, v ? 1 : 0)"
          />
        </div>
      </template>
    </a-drawer>

    <a-modal
      v-model:open="proxyPickerOpen"
      title="选择企业固定出口 IP"
      :confirm-loading="proxyPickerSaving"
      ok-text="确认换绑"
      @ok="saveProxySelection"
    >
      <a-alert
        type="info"
        show-icon
        message="换绑只影响后续任务和新会话，正在运行的会话继续使用原 IP。"
        class="mb-3"
      />
      <a-alert
        v-if="proxyPickerErrMsg"
        type="error"
        show-icon
        closable
        :message="proxyPickerErrMsg"
        class="mb-3"
        @close="proxyPickerErrMsg = ''"
      />
      <a-select v-model:value="selectedProxyID" style="width: 100%" placeholder="选择健康代理 IP">
        <a-select-option v-for="item in proxyRoute?.candidates || []" :key="item.id" :value="item.id">
          {{ item.ip }} · {{ item.location || '地区未知' }} · {{ item.binding_tenant_count }} 家企业固定使用
        </a-select-option>
      </a-select>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { DownOutlined } from '@ant-design/icons-vue'
import {
  daysLeft,
  orgsApi,
  type FixedProxyRoute,
  type Organization,
  type LLMModelOption,
} from '@/api/orgs'
import { nodeApi } from '@/api/node'
import { knowledgeApi } from '@/api/knowledge'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import DashboardTransparencyPanel from '@/components/DashboardTransparencyPanel.vue'
import { useServerStore } from '@/stores/server'
import { formatDateTime } from '@/utils/dateTime'

const srv = useServerStore()
const route = useRoute()
const router = useRouter()

// a-menu @click 回调入参(只用到 key)
type MenuClickInfo = { key: string | number }

// node(独立节点)上企业都直属,无代理体系,故隐藏「所属代理」列。
// 重叠根因修复:每列都给定宽度,且 scroll.x 取「可见列宽之和」(scrollX 计算属性)。
// scroll.x 必须 ≥ 实际列宽合计——否则 fixed:right 的「操作」列按偏小的 scroll.x 定位会左移,盖住「功能」列。
// 旧代码「名称」列无宽度,长企业名把真实总宽撑过固定的 scroll.x=1630,固定列随之重叠。
// 名称/行业加 ellipsis:超长内容截断省略(原生 title 提示),不再撑宽列、不再溢出。
const baseColumns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: '名称', dataIndex: 'name', key: 'name', width: 200, ellipsis: true },
  { title: '行业', dataIndex: 'industry', key: 'industry', width: 120, ellipsis: true },
  { title: '套餐', key: 'plan', width: 96 },
  { title: '服务期', key: 'expires', width: 160 },
  { title: '状态', key: 'status', width: 88 },
  { title: '余额', key: 'balance', width: 110 },
  { title: '最近自助充值', key: 'last_recharge', width: 176 },
  { title: '认证', key: 'cert', width: 96 },
  { title: '所属代理', key: 'agent', width: 128 },
  // 4 个功能/门禁开关合并为一列「单行紧凑色码芯片」;具体开关在「设置」抽屉里调。
  { title: '功能与门禁', key: 'features', width: 176 },
  { title: '操作', key: 'actions', width: 230, fixed: 'right' as const },
]
const columns = computed(() => baseColumns.filter((c) => !(srv.isNode && c.key === 'agent')))
// scroll.x = 当前可见列宽之和,保证固定列定位精确、永不重叠(节点模式少一列会自动减小)。
const scrollX = computed(() => columns.value.reduce((sum, c) => sum + (c.width || 0), 0))

function certColor(s: string): string {
  switch (s) {
    case 'verified': return 'green'
    case 'pending': return 'blue'
    case 'rejected': return 'red'
    default: return 'default'
  }
}
function certLabel(s: string): string {
  switch (s) {
    case 'verified': return '已认证'
    case 'pending': return '待审核'
    case 'rejected': return '已驳回'
    default: return '未认证'
  }
}

function dayColor(expiresAt: string): string {
  const n = daysLeft(expiresAt)
  if (n === null) return 'purple'
  if (n === 0) return 'red'
  if (n < 7) return 'red'
  if (n < 30) return 'orange'
  return 'green'
}

function daysLeftText(expiresAt: string): string {
  const n = daysLeft(expiresAt)
  if (n === null) return '永久'
  if (n === 0) return '已过期'
  return `剩 ${n} 天`
}

const extendOpen = ref(false)
const extending = ref(false)
const extendMode = ref<'adjust' | 'permanent' | 'absolute'>('adjust')
const extendAmount = ref<number>(30)
const extendUnit = ref<'day' | 'month' | 'quarter' | 'year'>('day')
// 绝对到期日(value-format=YYYY-MM-DD,故 v-model 值为字符串)
const extendDate = ref<string | undefined>()
const extendPlan = ref<string | undefined>()
const extendTarget = ref<Organization | null>(null)

function openExtend(o: Organization) {
  extendTarget.value = o
  extendMode.value = 'adjust'
  extendAmount.value = 30
  extendUnit.value = 'day'
  // 默认取该企业当前到期日的日期部分(永久则留空,待用户选)
  extendDate.value = o.service_expires_at ? o.service_expires_at.slice(0, 10) : undefined
  extendPlan.value = undefined
  extendOpen.value = true
}

// 手工调账
const adjustOpen = ref(false)
const adjusting = ref(false)
const adjustTarget = ref<Organization | null>(null)
const adjustWallet = reactive({ balance_cents: 0, credits: 0 })
const adjustYuan = ref<number>(0)
const adjustCredits = ref<number>(0)
const adjustMemo = ref('')
// 节点给客户充值的幂等键:每次打开弹窗生成一次,该次弹窗内多次提交(含失败重试)复用同一键,
// 使「丢响应后重试」不会把代理重复扣费。成功/关闭后重开弹窗会生成新键(=新的充值意图)。
const adjustIdemKey = ref('')

function newIdemKey(): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c?.randomUUID) return c.randomUUID()
  return `grant-${Date.now()}-${Math.random().toString(36).slice(2)}`
}

async function openAdjust(o: Organization) {
  adjustTarget.value = o
  adjustYuan.value = 0
  adjustCredits.value = 0
  adjustMemo.value = ''
  adjustIdemKey.value = newIdemKey()
  adjustWallet.balance_cents = 0
  adjustWallet.credits = 0
  adjustOpen.value = true
  try {
    const { data } = await orgsApi.wallet(o.id)
    adjustWallet.balance_cents = data.balance_cents
    adjustWallet.credits = data.credits
  } catch {
    // 忽略,弹窗仍可调账
  }
}

async function onAdjust() {
  if (!adjustTarget.value) return
  const cents = Math.round((adjustYuan.value || 0) * 100)
  const credits = Math.round(adjustCredits.value || 0)
  if (cents === 0 && credits === 0) {
    message.warning(srv.isNode ? '请输入要充值的余额或算力值' : '请输入要增减的余额或算力值')
    return
  }
  // 节点模式:给客户充值走预付费 saga(扣代理中心额度);只能充值,负数拦掉。
  if (srv.isNode) {
    if (cents < 0 || credits < 0) {
      message.warning('节点模式只能给客户充值,不能扣减')
      return
    }
    adjusting.value = true
    try {
      const { data } = await nodeApi.grantCustomer({
        customer_id: adjustTarget.value.id,
        balance_cents: cents,
        credits,
        idem_key: adjustIdemKey.value,
      })
      adjustWallet.balance_cents = data.balance_cents
      adjustWallet.credits = data.credits
      message.success('充值成功')
      adjustOpen.value = false
    } catch (e) {
      const err = e as { response?: { data?: { error?: string } } }
      message.error(err.response?.data?.error || '充值失败(代理中心额度不足?请先到「代理钱包」充值)')
    } finally {
      adjusting.value = false
    }
    return
  }
  adjusting.value = true
  try {
    const { data } = await orgsApi.adjustWallet(adjustTarget.value.id, {
      balance_cents: cents,
      credits,
      memo: adjustMemo.value.trim(),
    })
    adjustWallet.balance_cents = data.balance_cents
    adjustWallet.credits = data.credits
    message.success('调账成功')
    adjustOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '调账失败(减账时检查余额/算力是否充足)')
  } finally {
    adjusting.value = false
  }
}

async function onExtend() {
  if (!extendTarget.value) return
  if (extendMode.value === 'adjust' && (!extendAmount.value || extendAmount.value === 0)) {
    message.warning('请填写调整时长(可为负数表示缩短)')
    return
  }
  if (extendMode.value === 'absolute' && !extendDate.value) {
    message.warning('请选择到期日')
    return
  }
  extending.value = true
  try {
    if (extendMode.value === 'permanent') {
      await orgsApi.extend(extendTarget.value.id, { permanent: true, plan: extendPlan.value })
    } else if (extendMode.value === 'absolute') {
      // 后端 extend 优先级:expires_at > permanent > amount;到期日直接覆盖
      await orgsApi.extend(extendTarget.value.id, { expires_at: extendDate.value, plan: extendPlan.value })
    } else {
      await orgsApi.extend(extendTarget.value.id, {
        amount: extendAmount.value,
        unit: extendUnit.value,
        plan: extendPlan.value,
      })
    }
    extendOpen.value = false
    message.success('已更新服务期')
    reload()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    extending.value = false
  }
}

const rows = ref<Organization[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const keyword = ref('')
const statusFilter = ref<number | undefined>()
const loading = ref(false)

const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<Organization>>({})

async function reload() {
  loading.value = true
  try {
    const { data } = await orgsApi.list({
      keyword: keyword.value || undefined,
      status: statusFilter.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
    // 后端按部署形态下发:中心恒 true;节点=中心是否授权本代理对应能力位。
    // 未下发/拉取失败保持 false(fail-closed),与看板真假参半授权位同策略。
    selfmediaAllowed.value = data.selfmedia_allowed === true
    customSiteAllowed.value = data.custom_site_allowed === true
  } finally {
    loading.value = false
  }
}

function resetEditing() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
}

function onCreate() {
  resetEditing()
  editing.status = 1
  // 新建企业默认「未认证」,需走认证审核(此前默认 verified=建即通过,已废弃)。
  editing.cert_status = 'unverified'
  editorOpen.value = true
}

function onEdit(r: Organization) {
  Object.assign(editing, r)
  editorOpen.value = true
}

async function onSave() {
  if (!editing.name) {
    message.warning('企业名称必填')
    return
  }
  saving.value = true
  try {
    if (editing.id) {
      await orgsApi.update(editing.id, editing)
      message.success('已保存')
    } else {
      const { data: created } = await orgsApi.create(editing)
      message.success('企业已创建')
      promptCreateAdmin(created)
    }
    editorOpen.value = false
    reload()
  } finally {
    saving.value = false
  }
}

// 建企业后引导:直接带 tenant_id 跳「用户管理」并打开建管理员弹窗,
// 打通"新建企业 → 建管理员"高频链路,免去再切页重选企业。
function promptCreateAdmin(created: Organization) {
  if (!created?.id) return
  Modal.confirm({
    title: '下一步:为该企业创建管理员?',
    content: `企业「${created.display_name || created.name}」已创建。现在给它建一个 org_admin 账号,即可把登录方式交付企业方。`,
    okText: '去创建管理员',
    cancelText: '稍后',
    onOk: () => {
      router.push({ name: 'users', query: { tenant_id: String(created.id), new: '1' } }).catch(() => undefined)
    },
  })
}

// 企业设置抽屉:承载原表格里的 4 个功能/门禁开关
const settingsOpen = ref(false)
const settingsOrg = ref<Organization | null>(null)
// AI 数据看板:真假数据百分比与公开分享链接只能从 getDashboard/setDashboard 接口取(Organization JSON 不含 share_url),
// 故用本地 ref 暂存当前抽屉企业的看板状态;切换企业时随 openSettings 重新拉取。
const dashboardRatio = ref(0)
const dashboardShareUrl = ref('')
// 是否获「真假参半」授权:false 时隐藏百分比滑块,只保留纯真看板与分享链接。
// 中心超管直客恒 true;node 节点按中心下发授权位;未授权代理客户为 false。
// 默认 false 并 fail-closed:拉取失败/未返回前一律隐藏滑块,避免对未授权客户误露入口(与 agent 端一致)。
const dashboardFabAllowed = ref(false)
// 是否可操作「自媒体发文」开关:中心超管恒 true;节点(代理本人)须中心授权能力位。
// false 时整行 v-if 省略(未授权代理对此功能完全无感知,绝不露灰开关),与 agent 端 CustomerDetailView 同策略。
const selfmediaAllowed = ref(false)
// 「自定义站点」操作授权(迁移0169,口径同上)。
const customSiteAllowed = ref(false)
const proxyRoute = ref<FixedProxyRoute | null>(null)
const proxyRouteLoading = ref(false)
const proxyRouteErrMsg = ref('')
const proxyPickerOpen = ref(false)
const proxyPickerSaving = ref(false)
const proxyPickerErrMsg = ref('')
const selectedProxyID = ref<number>()
let proxyRouteLoadSeq = 0

function openSettings(o: Organization) {
  settingsOrg.value = o
  settingsOpen.value = true
  // 重置后按需拉取看板初始值(滑块百分比 + 分享链接 + 授权位)
  dashboardRatio.value = o.dashboard_fake_ratio ?? 0
  dashboardShareUrl.value = ''
  dashboardFabAllowed.value = false
  proxyRoute.value = null
  proxyRouteErrMsg.value = ''
  if (o.dashboard_enabled === 1) loadDashboard(o)
  loadProxyRoute(o)
}

async function loadProxyRoute(o: Organization) {
  const seq = ++proxyRouteLoadSeq
  proxyRouteLoading.value = true
  proxyRouteErrMsg.value = ''
  try {
    const { data } = await orgsApi.getProxyRoute(o.id)
    if (settingsOrg.value?.id !== o.id || seq !== proxyRouteLoadSeq) return
    proxyRoute.value = data
    o.proxy_dedicated = data.enabled ? 1 : 0
  } catch (e) {
    if (settingsOrg.value?.id === o.id && seq === proxyRouteLoadSeq) {
      const msg = proxyRouteError(e, '固定出口信息加载失败')
      proxyRouteErrMsg.value = msg
      message.error(msg)
    }
  } finally {
    if (settingsOrg.value?.id === o.id && seq === proxyRouteLoadSeq) proxyRouteLoading.value = false
  }
}

async function loadDashboard(o: Organization) {
  try {
    const { data } = await orgsApi.getDashboard(o.id)
    // 仅当抽屉仍停留在同一企业时回填,避免快速切换造成串台
    if (settingsOrg.value?.id !== o.id) return
    dashboardRatio.value = data.fake_ratio
    dashboardShareUrl.value = data.share_url || ''
    dashboardFabAllowed.value = data.fabrication_allowed
  } catch {
    // 忽略:抽屉仍可用,链接区域留空
  }
}

async function toggleDashboard(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    const { data } = await orgsApi.setDashboard(r.id, enabled)
    r.dashboard_enabled = enabled
    if (enabled === 1) {
      dashboardShareUrl.value = data.share_url || ''
      // 开启后同步当前百分比(以企业对象上的值为准,getDashboard 已在打开时拉取过)
      dashboardRatio.value = r.dashboard_fake_ratio ?? 0
    } else {
      dashboardShareUrl.value = ''
    }
    message.success(enabled === 1 ? '已开通「AI 数据看板」功能' : '已关闭「AI 数据看板」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function onDashboardRatio(v: number) {
  const target = settingsOrg.value
  if (!target) return
  // 锁定本次企业引用,防 await 期间切换抽屉串台(与 agent-web CustomersView 一致)。
  const oid = target.id
  const prev = target.dashboard_fake_ratio ?? 0
  try {
    await orgsApi.setDashboardRatio(oid, v)
    target.dashboard_fake_ratio = v // 写回锁定引用,安全
    if (settingsOrg.value?.id === oid) message.success(`已设为 ${v}% 虚构数据`)
  } catch (e) {
    if (settingsOrg.value?.id === oid) dashboardRatio.value = prev // 仅当仍是同一企业才回退共享 ref
    message.error((e as Error).message || '操作失败')
  }
}

async function copyShareUrl() {
  if (!dashboardShareUrl.value) return
  try {
    await navigator.clipboard.writeText(dashboardShareUrl.value)
    message.success('已复制')
  } catch {
    message.error('复制失败,请手动选中链接复制')
  }
}

// 操作列「更多」下拉:低频/高危动作收纳于此,危险项走 Modal.confirm 保留二次确认
function onMoreAction(info: { key: string | number }, record: Organization) {
  switch (String(info.key)) {
    case 'edit':
      onEdit(record)
      break
    case 'cert':
      openCertReview(record)
      break
    case 'toggle':
      onToggle(record, record.status === 1 ? 0 : 1)
      break
    case 'impersonate':
      Modal.confirm({
        title: '代入企业',
        content: `以「${record.display_name || record.name}」身份进入 portal?该操作会被审计记录,2 小时后自动失效。`,
        okText: '进入',
        cancelText: '取消',
        onOk: () => onImpersonate(record),
      })
      break
    case 'rebuild':
      if (rebuildingId.value === record.id) return
      Modal.confirm({
        title: '重建知识库向量',
        content: `重建「${record.display_name || record.name}」的知识库向量?会清空 chromem 旧向量并对全部 item 重新 embed。期间检索不可用。后端异步执行,会持续轮询进度直到完成。`,
        okText: '确认重建',
        cancelText: '取消',
        onOk: () => onRebuildKnowledge(record),
      })
      break
    case 'delete':
      Modal.confirm({
        title: '删除企业',
        content: `确认删除「${record.display_name || record.name}」?其名下用户将失去归属,请谨慎。`,
        okText: '删除',
        okType: 'danger',
        cancelText: '取消',
        onOk: () => onDelete(record),
      })
      break
  }
}

async function onToggle(r: Organization, status: 0 | 1) {
  await orgsApi.setStatus(r.id, status)
  message.success(status === 1 ? '已启用' : '已停用')
  reload()
}

// 一键重建该租户的知识库向量。后端异步,前端每 2s 轮询进度直到 done。
// 同一行点击期间按钮禁用,以租户 id 为粒度,允许并行处理多个企业。
const rebuildingId = ref<number | null>(null)
const rebuildPollTimers = new Map<number, number>()

function stopRebuildPolling(tenantId: number) {
  const t = rebuildPollTimers.get(tenantId)
  if (t !== undefined) {
    clearTimeout(t)
    rebuildPollTimers.delete(tenantId)
  }
}

async function pollRebuildOnce(r: Organization) {
  try {
    const { data } = await knowledgeApi.rebuildStatus(r.id)
    if ('tenant_id' in data) {
      if (data.status === 'running') {
        const t = window.setTimeout(() => pollRebuildOnce(r), 2000)
        rebuildPollTimers.set(r.id, t)
        return
      }
      stopRebuildPolling(r.id)
      if (rebuildingId.value === r.id) rebuildingId.value = null
      if (data.status === 'failed') {
        message.error(`企业「${r.name}」重建失败:${data.error || '未知错误'}`)
        return
      }
      const failedCount = data.failed?.length || 0
      if (failedCount > 0) {
        message.warning(
          `企业「${r.name}」已重建 ${data.rebuilt} 条,${failedCount} 条失败。请在 portal 查 embedding_status=failed。`,
        )
      } else if (data.total === 0) {
        message.success(`企业「${r.name}」暂无知识条目`)
      } else {
        message.success(`企业「${r.name}」已重建 ${data.rebuilt} 条,跳过 ${data.skipped} 条空内容`)
      }
    } else {
      stopRebuildPolling(r.id)
      if (rebuildingId.value === r.id) rebuildingId.value = null
    }
  } catch {
    const t = window.setTimeout(() => pollRebuildOnce(r), 2000)
    rebuildPollTimers.set(r.id, t)
  }
}

async function onRebuildKnowledge(r: Organization) {
  if (rebuildingId.value === r.id) return
  rebuildingId.value = r.id
  try {
    await knowledgeApi.rebuild(r.id)
    pollRebuildOnce(r)
  } catch (e) {
    rebuildingId.value = null
    message.error((e as Error).message || '启动重建失败')
  }
}

// busyOrg 行级 loading:一行的四个开关共用,切换期间禁用避免并发/连点。
// 开关用受控 :checked(绑定 record.xxx),仅在请求成功后更新本地值,失败则自动回弹。
const busyOrg = reactive<Record<number, boolean>>({})

// ── 企业选用 LLM 模型(超管代设)──────────────
const llmModels = ref<LLMModelOption[]>([])
const busyModel = reactive<Record<number, boolean>>({})
async function loadLLMModels() {
  try {
    const { data } = await orgsApi.llmModels()
    llmModels.value = data.items || []
  } catch {
    // 静默:取不到模型列表时下拉只剩「平台默认」
  }
}
async function setModel(r: Organization, providerId: number) {
  if (busyModel[r.id]) return
  busyModel[r.id] = true
  try {
    await orgsApi.setLLMModel(r.id, providerId)
    r.llm_provider_id = providerId
    message.success('已更新 AI 模型')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyModel[r.id] = false
  }
}

async function toggleStorefront(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setStorefront(r.id, enabled)
    r.storefront_enabled = enabled
    message.success(enabled === 1 ? '已开通「AI 官网」功能' : '已关闭「AI 官网」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleMetric(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setMetric(r.id, enabled)
    r.metric_enabled = enabled
    message.success(enabled === 1 ? '已开通「AI 测评」功能' : '已关闭「AI 测评」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

function metricAccountSource(r: Organization): 'tenant' | 'platform' {
  return r.metric_account_source === 'platform' ? 'platform' : 'tenant'
}

async function onMetricAccountSourceChange(event: { target: { value: 'tenant' | 'platform' } }) {
  const r = settingsOrg.value
  if (!r || srv.isNode || busyOrg[r.id]) return
  const source = event.target.value
  if (source === metricAccountSource(r)) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setMetricAccountSource(r.id, source)
    r.metric_account_source = source
    message.success(source === 'platform' ? '后续任务将使用平台托管账号' : '后续任务将使用企业自有账号')
  } catch (e) {
    message.error((e as Error).message || '账号来源更新失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleImageGen(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setImageGen(r.id, enabled)
    r.image_gen_enabled = enabled
    message.success(enabled === 1 ? '已开通「AI 生图」功能' : '已关闭「AI 生图」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleSelfmedia(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setSelfmedia(r.id, enabled)
    r.selfmedia_enabled = enabled
    message.success(enabled === 1 ? '已开通「自媒体发文」功能' : '已关闭「自媒体发文」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleCustomSite(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setCustomSite(r.id, enabled)
    r.custom_site_enabled = enabled
    message.success(enabled === 1 ? '已开通「自定义站点」功能' : '已关闭「自定义站点」功能')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

// setCustomSiteLimit 调站点数上限(0=不限):复用同一 PATCH 端点(enabled 传当前值不变)。
async function setCustomSiteLimit(r: Organization, limit: number) {
  if (busyOrg[r.id] || limit < 0) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setCustomSite(r.id, r.custom_site_enabled === 1 ? 1 : 0, limit)
    r.custom_site_limit = limit
    message.success(limit === 0 ? '站点数已设为不限' : `站点数上限已设为 ${limit} 个`)
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

function proxyRouteError(e: unknown, fallback: string): string {
  const err = e as { response?: { data?: { error?: string; message?: string } }; message?: string }
  return err.response?.data?.error || err.response?.data?.message || err.message || fallback
}

async function toggleFixedProxyRoute(r: Organization, enabled: boolean) {
  if (busyOrg[r.id]) return
  proxyRouteLoadSeq++
  proxyRouteLoading.value = false
  proxyRouteErrMsg.value = ''
  busyOrg[r.id] = true
  try {
    const { data } = await orgsApi.setProxyRoute(r.id, { enabled })
    proxyRoute.value = data
    r.proxy_dedicated = data.enabled ? 1 : 0
    message.success(enabled ? `已启用固定出口 IP：${data.proxy?.ip || '待分配'}` : '已关闭固定出口 IP')
  } catch (e) {
    const msg = proxyRouteError(e, '操作失败')
    proxyRouteErrMsg.value = msg
    message.error(msg)
  } finally {
    busyOrg[r.id] = false
  }
}

function autoAssignFixedRoute() {
  const target = settingsOrg.value
  if (!target || busyOrg[target.id]) return
  const reassign = proxyRoute.value?.state === 'assigned'
  const run = async () => {
    proxyRouteLoadSeq++
    proxyRouteLoading.value = false
    proxyRouteErrMsg.value = ''
    busyOrg[target.id] = true
    try {
      const { data } = await orgsApi.setProxyRoute(target.id, { enabled: true, reassign })
      proxyRoute.value = data
      target.proxy_dedicated = 1
      message.success(`固定出口 IP 已分配为 ${data.proxy?.ip || '待分配'}`)
    } catch (e) {
      const msg = proxyRouteError(e, '分配失败')
      proxyRouteErrMsg.value = msg
      message.error(msg)
    } finally {
      busyOrg[target.id] = false
    }
  }
  if (!reassign) {
    void run()
    return
  }
  Modal.confirm({
    title: '重新分配固定出口 IP？',
    content: '新 IP 只用于后续任务和新会话，正在运行的会话不会切换。',
    okText: '重新分配',
    onOk: run,
  })
}

function openProxyPicker() {
  const candidates = proxyRoute.value?.candidates || []
  selectedProxyID.value = proxyRoute.value?.proxy?.id || candidates[0]?.id
  proxyPickerErrMsg.value = ''
  proxyPickerOpen.value = true
}

async function saveProxySelection() {
  const target = settingsOrg.value
  if (!target || !selectedProxyID.value) {
    message.warning('请选择代理 IP')
    return
  }
  proxyRouteLoadSeq++
  proxyRouteLoading.value = false
  proxyRouteErrMsg.value = ''
  proxyPickerErrMsg.value = ''
  proxyPickerSaving.value = true
  try {
    const { data } = await orgsApi.setProxyRoute(target.id, {
      enabled: true,
      proxy_id: selectedProxyID.value,
    })
    proxyRoute.value = data
    target.proxy_dedicated = 1
    proxyPickerOpen.value = false
    message.success(`固定出口 IP 已换绑为 ${data.proxy?.ip || ''}`)
  } catch (e) {
    const msg = proxyRouteError(e, '换绑失败')
    proxyPickerErrMsg.value = msg
    proxyRouteErrMsg.value = msg
    message.error(msg)
  } finally {
    proxyPickerSaving.value = false
  }
}

async function toggleRecharge(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setOrgRecharge(r.id, enabled)
    r.recharge_enabled = enabled
    message.success(enabled === 1 ? '已开通「充值下单」' : '已关闭「充值下单」')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleCreditExchange(r: Organization, enabled: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setOrgCreditExchange(r.id, enabled)
    r.credit_exchange_enabled = enabled
    message.success(enabled === 1 ? '已开通「余额兑换算力」' : '已关闭「余额兑换算力」')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleArticleReview(r: Organization, required: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setArticleReview(r.id, required)
    r.article_review_required = required
    message.success(required === 1 ? '文章发布已设为「需审核」' : '文章发布已设为「免审」')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function toggleAutomationReview(r: Organization, required: 0 | 1) {
  if (busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    await orgsApi.setAutomationReview(r.id, required)
    r.automation_review_required = required
    message.success(required === 1 ? '自动任务已设为「需审核」' : '自动任务已设为「免审」')
  } catch (e) {
    message.error((e as Error).message || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

async function onDelete(r: Organization) {
  await orgsApi.remove(r.id)
  message.success('已删除')
  reload()
}

// 代入企业:后端会写 portal cookie 并返回 token + redirect;前端开新 tab 跳过去
// 用 window.open 而不是 location.href,这样 admin 自己的会话保持,关 tab 即回 admin
async function onImpersonate(r: Organization) {
  try {
    const { data } = await orgsApi.impersonate(r.id)
    if (!data?.redirect) {
      message.error('代入失败,后端未返回跳转路径')
      return
    }
    message.success(`已以「${r.display_name || r.name}」身份签发 portal 会话`)
    window.open(data.redirect, '_blank')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '代入失败')
  }
}

// ── 企业认证审核 ──
const certReviewOpen = ref(false)
const certTarget = ref<Organization | null>(null)
const certNote = ref('')
const reviewing = ref(false)

function openCertReview(o: Organization) {
  certTarget.value = o
  certNote.value = o.cert_review_note || ''
  certReviewOpen.value = true
}

function formatPayload(p: unknown): string {
  if (!p) return '(企业尚未提交资料)'
  try {
    return JSON.stringify(p, null, 2)
  } catch {
    return String(p)
  }
}

async function onCertReview(decision: 'approved' | 'rejected') {
  if (!certTarget.value) return
  if (decision === 'rejected' && !certNote.value.trim()) {
    message.warning('驳回时请填写备注,方便企业了解原因')
    return
  }
  reviewing.value = true
  try {
    const updated = await orgsApi.reviewCert(certTarget.value.id, decision, certNote.value)
    certReviewOpen.value = false
    message.success(decision === 'approved' ? '已通过' : '已驳回')
    if (updated) certTarget.value = updated.data
    reload()
  } finally {
    reviewing.value = false
  }
}

onMounted(() => {
  // 从 ⌘K 全局搜索带 keyword 跳转来时,预填筛选词再加载
  const q = route.query.keyword
  if (typeof q === 'string' && q) keyword.value = q
  reload()
  loadLLMModels()
})
onBeforeUnmount(() => {
  rebuildPollTimers.forEach((t) => clearTimeout(t))
  rebuildPollTimers.clear()
})
</script>

<style scoped>
/* 企业列表「余额」列:醒目展示当前钱包余额 */
.balance-amt {
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
}
/* 「功能与门禁」列:单行紧凑色码芯片,不换行(列宽 176 内放得下 4 枚),消除原 2 排换行的拥挤。 */
.feat-cell {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 4px;
}
.feat-chip {
  display: inline-flex;
  align-items: center;
  padding: 0 6px;
  font-size: var(--g-fs-xs);
  line-height: 18px;
  border-radius: var(--g-radius-sm);
  border: 1px solid transparent;
  white-space: nowrap;
  cursor: default;
}
/* 官网 / 测评:开=蓝(已开通),关=灰描边(未开通) */
.feat-chip.is-on { background: var(--g-primary-bg); color: var(--g-primary); }
.feat-chip.is-off { background: transparent; color: var(--g-text-4); border-color: var(--g-border); }
/* 文章 / 任务审核:审=琥珀(需审核门禁),免=青(免审直放) */
.feat-chip.is-gate { background: var(--g-warning-bg); color: var(--g-warning); }
.feat-chip.is-free { background: var(--g-success-bg); color: var(--g-success); }
/* 企业设置抽屉 */
.drawer-group-title {
  font-size: var(--g-fs-sm);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-3);
  letter-spacing: 0.02em;
  margin: var(--g-space-5) 0 var(--g-space-2);
}
.drawer-group-title:first-child {
  margin-top: 0;
}
.drawer-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--g-space-4);
  padding: var(--g-space-3) 0;
  border-bottom: 1px solid var(--g-border-light);
}
.drawer-row--stacked {
  align-items: flex-start;
  flex-direction: column;
}
.drawer-row__label .t {
  font-size: var(--g-fs-base);
  color: var(--g-text-1);
  font-weight: var(--g-fw-medium);
}
.drawer-row__label .d {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 2px;
  max-width: 300px;
  line-height: 1.5;
}
.fixed-route-err {
  margin: var(--g-space-2) 0;
}
.fixed-route-extra {
  padding: var(--g-space-3);
  border-bottom: 1px solid var(--g-border-light);
  background: var(--g-bg-subtle);
  border-radius: var(--g-radius-md);
}
.fixed-route-card {
  margin-top: var(--g-space-2);
}
.fixed-route-card__ip {
  font-size: var(--g-fs-lg);
  font-weight: var(--g-fw-semibold);
  color: var(--g-text-1);
  font-variant-numeric: tabular-nums;
}
.fixed-route-card__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--g-space-2);
  margin-top: 4px;
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.fixed-route-actions {
  margin-top: var(--g-space-3);
}
/* AI 数据看板:开关开启后展示的滑块 + 分享链接区域 */
.dashboard-extra {
  padding: var(--g-space-3) 0;
  border-bottom: 1px solid var(--g-border-light);
}
.dashboard-extra__field {
  margin-bottom: var(--g-space-4);
}
.dashboard-extra__field:last-child {
  margin-bottom: 0;
}
.dashboard-extra__caption {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  line-height: 1.5;
  margin-bottom: var(--g-space-2);
}
.dashboard-extra__open {
  font-size: var(--g-fs-xs);
  margin-top: var(--g-space-2);
}
</style>
