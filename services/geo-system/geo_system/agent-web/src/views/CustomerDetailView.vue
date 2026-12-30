<template>
  <div class="page">
    <PageHeader :title="cust?.display_name || cust?.name || '企业详情'" description="集中管理企业资料、功能权限、账号、用量与认证。" eyebrow="CUSTOMER PROFILE" back @back="goBack">
      <template #actions><div class="detail-actions">
        <StatusTag v-if="cust" :tone="cust.status === 1 ? 'success' : 'danger'" :label="cust.status === 1 ? '正常' : '停用'" />
        <a-tag v-if="cust" :color="certColor(cust.cert_status)">{{ certLabel(cust.cert_status) }}</a-tag>
        <a-button type="primary" ghost @click="doImpersonate">代入企业</a-button>
        <a-button :loading="rebuilding" @click="onRebuild">{{ rebuilding ? '向量库重建中…' : '重建向量库' }}</a-button>
        <a-button danger @click="adminPwdOpen = true">重置企业管理员密码</a-button>
        <a-button v-if="cust" @click="toggleStatus">{{ cust.status === 1 ? '停用企业' : '启用企业' }}</a-button>
      </div></template>
    </PageHeader>

    <a-spin :spinning="loading">
      <SectionCard flush><a-tabs v-model:activeKey="activeTab" class="detail-tabs">
        <!-- 资料 -->
        <a-tab-pane key="profile" tab="资料">
          <a-card :bordered="false">
            <a-form layout="vertical" style="max-width: 640px">
              <a-form-item label="显示名称">
                <a-input v-model:value="profile.display_name" placeholder="企业对外显示名称" />
              </a-form-item>
              <a-form-item label="所属行业">
                <a-input v-model:value="profile.industry" placeholder="如:教育、电商、制造" />
              </a-form-item>
              <a-form-item label="企业简介">
                <a-textarea v-model:value="profile.description" :rows="3" placeholder="企业简介" />
              </a-form-item>
              <a-form-item label="联系邮箱">
                <a-input v-model:value="profile.contact_email" placeholder="联系邮箱" />
              </a-form-item>
              <a-form-item label="联系电话">
                <a-input v-model:value="profile.contact_phone" placeholder="联系电话" />
              </a-form-item>
              <a-button type="primary" :loading="savingProfile" @click="saveProfile">保存资料</a-button>
            </a-form>

            <a-divider />

            <a-descriptions title="只读信息" :column="2" size="small" bordered>
              <a-descriptions-item label="标识">{{ cust?.name || '-' }}</a-descriptions-item>
              <a-descriptions-item label="状态">
                <a-tag :color="cust?.status === 1 ? 'green' : 'red'">{{ cust?.status === 1 ? '正常' : '停用' }}</a-tag>
              </a-descriptions-item>
              <a-descriptions-item label="认证状态">
                <a-tag :color="certColor(cust?.cert_status || '')">{{ certLabel(cust?.cert_status || '') }}</a-tag>
              </a-descriptions-item>
              <a-descriptions-item label="服务期">
                <a-space :size="8">
                  <span>{{ formatDateTime(cust?.service_expires_at, '永久') }}</span>
                  <a-button type="link" size="small" style="padding: 0" @click="openExtend">调整</a-button>
                </a-space>
              </a-descriptions-item>
              <a-descriptions-item label="创建时间">{{ formatDateTime(cust?.created_at) }}</a-descriptions-item>
            </a-descriptions>
          </a-card>
        </a-tab-pane>

        <!-- 功能开关 -->
        <a-tab-pane key="features" tab="功能开关">
          <a-card :bordered="false">
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">AI 官网</div>
                <div class="hint">企业 AI 官网/立门面:建站、AI 客服、留资、自定义域名。默认不开通。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.storefront_enabled === 1" :loading="busy.storefront"
                  @change="(v: boolean) => toggle('storefront', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.storefront_enabled === 1 ? 'sw-on' : 'sw-off'">
                  {{ cust?.storefront_enabled === 1 ? '已开通' : '未开通' }}
                </span>
              </a-space>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">AI 测评</div>
                <div class="hint">开通后企业可发起测评任务。默认开通。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.metric_enabled === 1" :loading="busy.metric"
                  @change="(v: boolean) => toggle('metric', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.metric_enabled === 1 ? 'sw-on' : 'sw-off'">
                  {{ cust?.metric_enabled === 1 ? '已开通' : '已关闭' }}
                </span>
              </a-space>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">AI 生图</div>
                <div class="hint">开通后客户可用 AI 生成图库图片、文章封面与正文插图(消耗生图额度);关闭时门户完全隐藏生图入口,配图只走图库选图。默认关闭。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.image_gen_enabled === 1" :loading="busy.image_gen"
                  @change="(v: boolean) => toggle('image_gen', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.image_gen_enabled === 1 ? 'sw-on' : 'sw-off'">
                  {{ cust?.image_gen_enabled === 1 ? '已开通' : '已关闭' }}
                </span>
              </a-space>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">AI 模型</div>
                <div class="hint">该客户内容生成(文章 / 标题 / AI 客服)使用的 LLM 模型;默认平台自动选优,所选模型被平台下线时自动回落默认。</div>
              </div>
              <a-select :value="cust?.llm_provider_id ?? 0" :loading="busyModel" style="min-width: 200px"
                @change="(v: number) => setModel(Number(v))">
                <a-select-option :value="0">平台默认(自动)</a-select-option>
                <a-select-option v-for="m in llmModels" :key="m.id" :value="m.id">{{ m.name }}</a-select-option>
              </a-select>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">AI 数据看板</div>
                <div class="hint">开通后生成公开分享链接,客户无需登录即可查看其 AI 数据看板。默认不开通。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.dashboard_enabled === 1" :loading="busy.dashboard"
                  @change="(v: boolean) => toggle('dashboard', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.dashboard_enabled === 1 ? 'sw-on' : 'sw-off'">
                  {{ cust?.dashboard_enabled === 1 ? '已开通' : '未开通' }}
                </span>
              </a-space>
            </div>
            <div v-if="cust?.dashboard_enabled === 1" class="dashboard-panel">
              <div v-if="dashboardFabAllowed" class="dashboard-field">
                <div class="dashboard-field__label">真假数据百分比</div>
                <a-slider v-model:value="dashboardRatio" :min="0" :max="100" :step="5"
                  :tip-formatter="(v: number) => v + '%'" @afterChange="onDashboardRatio" />
                <div class="hint">0=全真实,100=全亮眼虚构。</div>
              </div>
              <div class="dashboard-field">
                <div class="dashboard-field__label">分享链接</div>
                <a-input-group compact style="display: flex">
                  <a-input readonly :value="dashboardShareUrl" style="flex: 1" />
                  <a-button @click="copyDashboardShareUrl">复制链接</a-button>
                  <a-button v-if="dashboardShareUrl" :href="dashboardShareUrl" target="_blank">新标签打开</a-button>
                </a-input-group>
                <div class="hint">该企业 AI 数据看板公开分享链接,发给客户即可查看(无需登录)。</div>
              </div>
              <div v-if="cust && dashboardFabAllowed" class="dashboard-field">
                <DashboardTransparencyPanel
                  :key="cust.id"
                  :loader="() => agentApi.getCustomerDashboardTransparency(cust!.id).then((r) => r.data)"
                />
              </div>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">文章发布需审核</div>
                <div class="hint">开启=该企业媒体广场投放需平台审核后才对外发布;关闭=投放即放行。默认开启。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.article_review_required === 1" :loading="busy.article_review"
                  @change="(v: boolean) => toggle('article_review', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.article_review_required === 1 ? 'sw-warn' : 'sw-off'">
                  {{ cust?.article_review_required === 1 ? '需审核' : '免审' }}
                </span>
              </a-space>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">自动任务需审核</div>
                <div class="hint">开启=该企业自动任务模板需平台审核通过才能启用;关闭=保存即可直接启用。默认开启。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.automation_review_required === 1" :loading="busy.automation_review"
                  @change="(v: boolean) => toggle('automation_review', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.automation_review_required === 1 ? 'sw-warn' : 'sw-off'">
                  {{ cust?.automation_review_required === 1 ? '需审核' : '免审' }}
                </span>
              </a-space>
            </div>
            <!-- 自媒体发文:仅当本代理获中心授权(selfmedia_agent_enabled=1)时整行才存在;
                 未授权代理对此功能"完全无感知"——用 v-if 整行省略,绝不用 :disabled 露出灰开关。 -->
            <template v-if="auth.me?.tenant?.selfmedia_agent_enabled === 1">
              <a-divider style="margin: 12px 0" />
              <div class="switch-row">
                <div class="switch-info">
                  <div class="switch-title">自媒体发文</div>
                  <div class="hint">开通后企业可将文章一键发布到自媒体平台(百家号/今日头条/知乎等)。默认不开通。</div>
                  <div
                    class="proxy-pool-tip"
                    :class="hasAvailableProxyPool ? 'proxy-pool-tip--ok' : 'proxy-pool-tip--warn'"
                  >
                    <template v-if="hasAvailableProxyPool">
                      已开通平台代理IP池（已分配 {{ assignedProxyCount }} 个可用 IP），名下企业支持线上发布与桌面客户端发布
                    </template>
                    <template v-else>
                      未分配可用平台代理IP，名下企业仅支持线下桌面客户端发布（不支持线上发布）
                    </template>
                  </div>
                </div>
                <a-space>
                  <a-switch :checked="cust?.selfmedia_enabled === 1" :loading="busy.selfmedia"
                    @change="(v: boolean) => toggle('selfmedia', v ? 1 : 0)" />
                  <span class="sw-label" :class="cust?.selfmedia_enabled === 1 ? 'sw-on' : 'sw-off'">
                    {{ cust?.selfmedia_enabled === 1 ? '已开通' : '未开通' }}
                  </span>
                </a-space>
              </div>
            </template>
            <!-- 自定义站点(迁移0169):授权口径同自媒体,未授权代理整行省略。 -->
            <template v-if="auth.me?.tenant?.custom_site_agent_enabled === 1">
              <a-divider style="margin: 12px 0" />
              <div class="switch-row">
                <div class="switch-info">
                  <div class="switch-title">自定义站点</div>
                  <div class="hint">开通后企业可把文章发布到自己的网站(WordPress/Webhook 接入),免审核不扣费。默认不开通。</div>
                </div>
                <a-space>
                  <a-switch :checked="cust?.custom_site_enabled === 1" :loading="busy.custom_site"
                    @change="(v: boolean) => toggleCustomSite(v ? 1 : 0)" />
                  <span class="sw-label" :class="cust?.custom_site_enabled === 1 ? 'sw-on' : 'sw-off'">
                    {{ cust?.custom_site_enabled === 1 ? '已开通' : '未开通' }}
                  </span>
                </a-space>
              </div>
            </template>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">充值下单</div>
                <div class="hint">
                  「客户自助充值入口」由你在「企业管理」页顶部<b>统一总闸</b>管控名下全部客户(非逐客户)。
                  关闭后客户门户不显示「充值」入口,只能由你手动充值。
                </div>
              </div>
            </div>
            <a-divider style="margin: 12px 0" />
            <div class="switch-row">
              <div class="switch-info">
                <div class="switch-title">余额兑换算力</div>
                <div class="hint">开启后该企业可用账户余额兑换算力值。默认不开通。</div>
              </div>
              <a-space>
                <a-switch :checked="cust?.credit_exchange_enabled === 1" :loading="busy.credit_exchange"
                  @change="(v: boolean) => toggle('credit_exchange', v ? 1 : 0)" />
                <span class="sw-label" :class="cust?.credit_exchange_enabled === 1 ? 'sw-on' : 'sw-off'">
                  {{ cust?.credit_exchange_enabled === 1 ? '已开通' : '未开通' }}
                </span>
              </a-space>
            </div>
          </a-card>
        </a-tab-pane>

        <!-- 钱包 -->
        <a-tab-pane key="wallet" tab="钱包">
          <a-card :bordered="false">
            <a-row :gutter="16">
              <a-col :span="8">
                <a-statistic title="余额(元)" :value="(wallet.balance_cents / 100).toFixed(2)" />
              </a-col>
              <a-col :span="8">
                <a-statistic title="算力值" :value="wallet.credits" />
              </a-col>
            </a-row>
            <a-divider />
            <a-button type="primary" @click="openTopup">充值</a-button>
            <div class="hint" style="margin-top: 8px">从你的账户余额/算力值划转给企业(扣你、加企业);你的额度不足将失败。</div>
          </a-card>
        </a-tab-pane>

        <!-- 认证 -->
        <a-tab-pane key="cert" tab="认证">
          <a-card :bordered="false">
            <a-descriptions :column="2" size="small" bordered>
              <a-descriptions-item label="认证状态">
                <a-tag :color="certColor(cust?.cert_status || '')">{{ certLabel(cust?.cert_status || '') }}</a-tag>
              </a-descriptions-item>
              <a-descriptions-item label="提交时间">{{ formatDateTime(cust?.cert_submitted_at, '-') }}</a-descriptions-item>
              <a-descriptions-item label="审核时间">{{ formatDateTime(cust?.cert_reviewed_at, '-') }}</a-descriptions-item>
              <a-descriptions-item label="审核备注">{{ cust?.cert_review_note || '-' }}</a-descriptions-item>
            </a-descriptions>

            <a-divider />

            <div class="sub-title">认证资料</div>
            <a-descriptions v-if="certEntries.length" :column="1" size="small" bordered>
              <a-descriptions-item v-for="item in certEntries" :key="item.label" :label="item.label">
                {{ item.value }}
              </a-descriptions-item>
            </a-descriptions>
            <a-empty v-else description="暂无认证资料" />

            <div v-if="cust?.cert_status === 'pending'" style="margin-top: 16px">
              <a-space>
                <a-button type="primary" :loading="certBusy" @click="reviewCert('approved')">通过认证</a-button>
                <a-button danger :loading="certBusy" @click="rejectOpen = true">驳回</a-button>
              </a-space>
            </div>
          </a-card>
        </a-tab-pane>

        <!-- 登录账号 -->
        <a-tab-pane key="users" tab="登录账号">
          <a-card :bordered="false">
            <div class="head" style="margin-bottom: 12px">
              <a-input-search v-model:value="userKeyword" placeholder="搜索账号" style="width: 220px" @search="loadUsers" />
              <a-button type="primary" @click="userCreateOpen = true">新增账号</a-button>
            </div>
            <a-table
              :columns="userCols"
              :data-source="users"
              :loading="usersLoading"
              row-key="id"
              size="middle"
              :pagination="{ current: userPage, pageSize: userPageSize, total: userTotal, showSizeChanger: false }"
              @change="onUserTableChange"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'role'">
                  <a-tag :color="record.role === 'org_admin' ? 'blue' : 'default'">
                    {{ record.role === 'org_admin' ? '管理员' : '成员' }}
                  </a-tag>
                </template>
                <template v-else-if="column.key === 'status'">
                  <a-tag :color="record.status === 1 ? 'green' : 'red'">{{ record.status === 1 ? '正常' : '停用' }}</a-tag>
                </template>
                <template v-else-if="column.key === 'last_login_at'">{{ formatDateTime(record.last_login_at, '从未登录') }}</template>
                <template v-else-if="column.key === 'actions'">
                  <a-button type="link" size="small" @click="openResetUserPwd(record)">重置密码</a-button>
                  <a-button type="link" size="small" @click="openRole(record)">改角色</a-button>
                  <a-button type="link" size="small" :danger="record.status === 1"
                    @click="toggleUserStatus(record)">{{ record.status === 1 ? '停用' : '启用' }}</a-button>
                </template>
              </template>
            </a-table>
          </a-card>
        </a-tab-pane>
      </a-tabs></SectionCard>
    </a-spin>

    <!-- 充值弹窗 -->
    <a-modal v-model:open="topupOpen" title="充值" :confirm-loading="topupLoading" ok-text="确认充值" @ok="doTopup">
      <p class="hint">企业当前:余额 {{ (wallet.balance_cents / 100).toFixed(2) }} 元 · 算力值 {{ wallet.credits }}</p>
      <a-form layout="vertical">
        <a-form-item label="充值余额(元)">
          <a-input-number v-model:value="topupForm.balanceYuan" :min="0" :step="100" style="width: 100%" />
        </a-form-item>
        <a-form-item label="充值算力值">
          <a-input-number v-model:value="topupForm.credits" :min="0" :step="100" style="width: 100%" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 驳回认证弹窗 -->
    <a-modal v-model:open="rejectOpen" title="驳回认证" :confirm-loading="certBusy" ok-text="确认驳回" @ok="doReject">
      <a-form layout="vertical">
        <a-form-item label="驳回原因(必填)">
          <a-textarea v-model:value="rejectNote" :rows="3" placeholder="请填写驳回原因,反馈给企业" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 新增子账号 -->
    <a-modal v-model:open="userCreateOpen" title="新增登录账号" :confirm-loading="userCreating" @ok="doCreateUser">
      <a-form layout="vertical">
        <a-form-item label="邮箱" required><a-input v-model:value="userForm.email" /></a-form-item>
        <a-form-item label="初始密码(≥6位)" required><a-input-password v-model:value="userForm.password" /></a-form-item>
        <a-form-item label="角色">
          <a-select v-model:value="userForm.role">
            <a-select-option value="org_admin">管理员</a-select-option>
            <a-select-option value="org_user">成员</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item label="显示名称"><a-input v-model:value="userForm.display_name" /></a-form-item>
      </a-form>
    </a-modal>

    <!-- 重置子账号密码 -->
    <a-modal v-model:open="resetUserOpen" :title="`重置「${resetUserTarget?.email || ''}」的密码`"
      :confirm-loading="resetUserLoading" ok-text="确认重置" @ok="doResetUserPwd">
      <a-form layout="vertical">
        <a-form-item label="新密码(≥6位)" required><a-input-password v-model:value="resetUserPwd" /></a-form-item>
      </a-form>
    </a-modal>

    <!-- 改子账号角色 -->
    <a-modal v-model:open="roleOpen" :title="`修改「${roleTarget?.email || ''}」的角色`"
      :confirm-loading="roleLoading" ok-text="确认" @ok="doSetRole">
      <a-form layout="vertical">
        <a-form-item label="角色">
          <a-radio-group v-model:value="roleValue">
            <a-radio value="org_admin">企业管理员</a-radio>
            <a-radio value="org_user">企业成员</a-radio>
          </a-radio-group>
        </a-form-item>
        <div class="hint">管理员可管理本企业资料、知识库、子账号;成员仅有日常使用权限。仅在这两种角色间切换。</div>
      </a-form>
    </a-modal>

    <!-- 重置企业管理员密码 -->
    <a-modal v-model:open="adminPwdOpen" title="重置企业管理员密码" :confirm-loading="adminPwdLoading"
      ok-text="确认重置" @ok="doResetAdminPwd">
      <a-form layout="vertical">
        <a-form-item label="新密码(≥6位)" required><a-input-password v-model:value="adminPwd" /></a-form-item>
        <div class="hint">将重置该企业管理员账号的登录密码。</div>
      </a-form>
    </a-modal>

    <!-- 调整服务期 -->
    <a-modal v-model:open="extendOpen" title="调整服务期" :confirm-loading="extending" ok-text="确认" @ok="doExtend">
      <a-form layout="vertical">
        <a-form-item label="当前到期">
          <a-input :value="formatDateTime(cust?.service_expires_at, '永久')" disabled />
        </a-form-item>
        <a-form-item label="调整方式">
          <a-radio-group v-model:value="extendMode" button-style="solid">
            <a-radio-button value="relative">相对增减</a-radio-button>
            <a-radio-button value="absolute">指定到期日</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="extendMode === 'relative'" label="调整时长" required>
          <a-input-group compact>
            <a-input-number v-model:value="extendAmount" :step="1" style="width: 60%" placeholder="正=延长 / 负=缩短" />
            <a-select v-model:value="extendUnit" style="width: 40%">
              <a-select-option value="day">天</a-select-option>
              <a-select-option value="month">月</a-select-option>
              <a-select-option value="quarter">季</a-select-option>
              <a-select-option value="year">年</a-select-option>
            </a-select>
          </a-input-group>
          <div class="hint" style="margin-top: 4px">正数=延长(已过期则从今天起算);负数=缩短(不早于创建日)。</div>
        </a-form-item>
        <a-form-item v-else label="指定到期日" required>
          <a-date-picker v-model:value="extendExpiresAt" value-format="YYYY-MM-DD" style="width: 100%" placeholder="选择服务期到期日" />
          <div class="hint" style="margin-top: 4px">服务期到该日 23:59 结束。</div>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { agentApi, type Customer, type CustomerUser, type LLMModelOption } from '@/api/agent'
import DashboardTransparencyPanel from '@/components/DashboardTransparencyPanel.vue'
import { useAuthStore } from '@/stores/auth'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusTag from '@/components/ui/StatusTag.vue'
import { formatDateTime } from '@/utils/dateTime'

const route = useRoute()
const router = useRouter()
const id = Number(route.params.id)

// 读本代理自身能力(me.tenant.selfmedia_agent_enabled)以决定「自媒体发文」开关是否存在。
const auth = useAuthStore()
const assignedProxyCount = computed(() => auth.me?.tenant?.assigned_proxy_count ?? 0)
const hasAvailableProxyPool = computed(
  () => auth.me?.tenant?.proxy_pool_enabled === 1 && assignedProxyCount.value > 0,
)

const loading = ref(false)
const activeTab = ref('profile')
const cust = ref<Customer | null>(null)

const profile = reactive({ display_name: '', industry: '', description: '', contact_email: '', contact_phone: '' })
const savingProfile = ref(false)

const CERT_COLOR: Record<string, string> = { verified: 'green', pending: 'orange', rejected: 'red', unverified: 'default' }
const CERT_LABEL: Record<string, string> = { verified: '已认证', pending: '待审', rejected: '已驳回', unverified: '未认证' }
function certColor(s: string): string {
  return CERT_COLOR[s] || 'default'
}
function certLabel(s: string): string {
  return CERT_LABEL[s] || s
}
function goBack() {
  router.push({ name: 'customers' })
}

async function loadCustomer() {
  loading.value = true
  try {
    const { data } = await agentApi.getCustomer(id)
    cust.value = data
    profile.display_name = data.display_name || ''
    profile.industry = data.industry || ''
    profile.description = data.description || ''
    profile.contact_email = data.contact_email || ''
    profile.contact_phone = data.contact_phone || ''
  } finally {
    loading.value = false
  }
}

async function saveProfile() {
  savingProfile.value = true
  try {
    await agentApi.updateCustomer(id, { ...profile })
    message.success('已保存')
    await loadCustomer()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    savingProfile.value = false
  }
}

async function toggleStatus() {
  if (!cust.value) return
  const next: 0 | 1 = cust.value.status === 1 ? 0 : 1
  try {
    await agentApi.setCustomerStatus(id, next)
    cust.value.status = next
    message.success('已更新')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  }
}

// ── 功能开关 ──────────────────────────────────────────────
type SwitchKind =
  | 'storefront'
  | 'metric'
  | 'image_gen'
  | 'dashboard'
  | 'article_review'
  | 'automation_review'
  | 'selfmedia'
  | 'credit_exchange'
// busy 键比 SwitchKind 多一个 custom_site(该开关走独立 toggleCustomSite,不进 toggle 的类型分支)。
const busy = reactive<Record<SwitchKind | 'custom_site', boolean>>({
  storefront: false,
  metric: false,
  image_gen: false,
  dashboard: false,
  article_review: false,
  automation_review: false,
  selfmedia: false,
  custom_site: false,
  credit_exchange: false,
})

// 「自定义站点」独立 toggle(迁移0169;不并入 SwitchKind 联合,避免波及既有类型分支)。
async function toggleCustomSite(val: 0 | 1) {
  if (!cust.value) return
  busy.custom_site = true
  try {
    await agentApi.setCustomerCustomSite(id, val)
    cust.value.custom_site_enabled = val
    message.success('已更新')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  } finally {
    busy.custom_site = false
  }
}

async function toggle(kind: SwitchKind, val: 0 | 1) {
  if (!cust.value) return
  busy[kind] = true
  try {
    if (kind === 'storefront') {
      await agentApi.setCustomerStorefront(id, val)
      cust.value.storefront_enabled = val
    } else if (kind === 'metric') {
      await agentApi.setCustomerMetric(id, val)
      cust.value.metric_enabled = val
    } else if (kind === 'image_gen') {
      await agentApi.setCustomerImageGen(id, val)
      cust.value.image_gen_enabled = val
    } else if (kind === 'dashboard') {
      const { data } = await agentApi.setCustomerDashboard(id, val)
      cust.value.dashboard_enabled = val
      dashboardShareUrl.value = data.share_url || ''
    } else if (kind === 'article_review') {
      await agentApi.setCustomerArticleReview(id, val)
      cust.value.article_review_required = val
    } else if (kind === 'selfmedia') {
      await agentApi.setCustomerSelfmedia(id, val)
      cust.value.selfmedia_enabled = val
    } else if (kind === 'credit_exchange') {
      await agentApi.setCustomerCreditExchange(id, val)
      cust.value.credit_exchange_enabled = val
    } else {
      await agentApi.setCustomerAutomationReview(id, val)
      cust.value.automation_review_required = val
    }
    message.success('已更新')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  } finally {
    busy[kind] = false
  }
}

// ── AI 模型(代理为客户代设;内容生成类用)──────────────
const llmModels = ref<LLMModelOption[]>([])
const busyModel = ref(false)
async function loadLLMModels() {
  try {
    const { data } = await agentApi.llmModels()
    llmModels.value = data.items || []
  } catch {
    // 静默:取不到模型列表时下拉只剩「平台默认」
  }
}
async function setModel(providerId: number) {
  if (!cust.value) return
  busyModel.value = true
  try {
    await agentApi.setCustomerLLMModel(id, providerId)
    cust.value.llm_provider_id = providerId
    message.success('已更新 AI 模型')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  } finally {
    busyModel.value = false
  }
}

// ── AI 数据看板:真假数据百分比 + 公开分享链接 ──────────────────────────
// share_url 不在 Customer 上,需从 dashboard 接口拿;进详情时初始化一次。
const dashboardRatio = ref(0)
const dashboardShareUrl = ref('')
// 本代理是否获中心授权「真假参半」:false 时隐藏百分比滑块,仅展示纯真看板与分享链接。默认 false,拉取后回填。
const dashboardFabAllowed = ref(false)

async function loadDashboard() {
  try {
    const { data } = await agentApi.getCustomerDashboard(id)
    dashboardRatio.value = data.fake_ratio
    dashboardShareUrl.value = data.share_url || ''
    dashboardFabAllowed.value = data.fabrication_allowed
  } catch {
    // 忽略:开关行仍可用
  }
}

// v-model 已在拖动时实时更新 dashboardRatio(手柄跟手);松手后(afterChange)才提交,避免频繁请求。
async function onDashboardRatio(v: number) {
  const prev = cust.value?.dashboard_fake_ratio ?? 0
  try {
    await agentApi.setCustomerDashboardRatio(id, v)
    if (cust.value) cust.value.dashboard_fake_ratio = v
    message.success('已更新数据百分比')
  } catch (e) {
    dashboardRatio.value = prev // 持久化失败:回退滑块到上次已保存值
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  }
}

async function copyDashboardShareUrl() {
  if (!dashboardShareUrl.value) return
  try {
    await navigator.clipboard.writeText(dashboardShareUrl.value)
    message.success('已复制分享链接')
  } catch {
    message.error('复制失败,请手动选择链接复制')
  }
}

// ── 钱包 ──────────────────────────────────────────────
const wallet = reactive({ balance_cents: 0, credits: 0 })
const topupOpen = ref(false)
const topupLoading = ref(false)
const topupForm = reactive({ balanceYuan: 0, credits: 0 })

async function loadWallet() {
  try {
    const { data } = await agentApi.customerWallet(id)
    wallet.balance_cents = data.balance_cents
    wallet.credits = data.credits
  } catch {
    // 忽略
  }
}

function openTopup() {
  topupForm.balanceYuan = 0
  topupForm.credits = 0
  topupOpen.value = true
}

async function doTopup() {
  const cents = Math.round((topupForm.balanceYuan || 0) * 100)
  const credits = Math.round(topupForm.credits || 0)
  if (cents <= 0 && credits <= 0) {
    message.warning('请输入要充值的余额或算力值')
    return
  }
  topupLoading.value = true
  try {
    const { data } = await agentApi.topupCustomer(id, { balance_cents: cents, credits })
    wallet.balance_cents = data.balance_cents
    wallet.credits = data.credits
    message.success('充值成功')
    topupOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '充值失败(可能你的额度不足)')
  } finally {
    topupLoading.value = false
  }
}

// ── 认证 ──────────────────────────────────────────────
const certBusy = ref(false)
const rejectOpen = ref(false)
const rejectNote = ref('')

// 动态遍历 cert_payload,不假设具体字段。
const certEntries = computed<{ label: string; value: string }[]>(() => {
  const payload = cust.value?.cert_payload
  if (!payload || typeof payload !== 'object') return []
  return Object.entries(payload).map(([k, v]) => ({
    label: k,
    value: v === null || v === undefined ? '-' : typeof v === 'object' ? JSON.stringify(v) : String(v),
  }))
})

async function reviewCert(decision: 'approved' | 'rejected', note = '') {
  certBusy.value = true
  try {
    await agentApi.reviewCustomerCert(id, decision, note)
    message.success('已处理')
    await loadCustomer()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    certBusy.value = false
  }
}

async function doReject() {
  if (!rejectNote.value.trim()) {
    message.warning('驳回时请填写原因,反馈给企业')
    return
  }
  await reviewCert('rejected', rejectNote.value)
  rejectOpen.value = false
  rejectNote.value = ''
}

// ── 登录账号 ──────────────────────────────────────────────
const users = ref<CustomerUser[]>([])
const usersLoading = ref(false)
const userKeyword = ref('')
const userPage = ref(1)
const userPageSize = ref(20)
const userTotal = ref(0)

const userCols = [
  { title: '邮箱', dataIndex: 'email', key: 'email' },
  { title: '显示名', dataIndex: 'display_name', key: 'display_name' },
  { title: '角色', key: 'role', width: 100 },
  { title: '状态', key: 'status', width: 90 },
  { title: '最后登录', key: 'last_login_at', width: 170 },
  { title: '操作', key: 'actions', width: 230 },
]

async function loadUsers() {
  usersLoading.value = true
  try {
    const { data } = await agentApi.listCustomerUsers(id, {
      keyword: userKeyword.value,
      page: userPage.value,
      page_size: userPageSize.value,
    })
    users.value = data.items
    userTotal.value = data.total
  } finally {
    usersLoading.value = false
  }
}

function onUserTableChange(pagination: { current?: number; pageSize?: number }) {
  userPage.value = pagination.current || 1
  userPageSize.value = pagination.pageSize || 20
  loadUsers()
}

const userCreateOpen = ref(false)
const userCreating = ref(false)
const userForm = reactive<{ email: string; password: string; role: 'org_admin' | 'org_user'; display_name: string }>({
  email: '',
  password: '',
  role: 'org_user',
  display_name: '',
})

async function doCreateUser() {
  if (!userForm.email || userForm.password.length < 6) {
    message.warning('请填写邮箱,密码至少 6 位')
    return
  }
  userCreating.value = true
  try {
    await agentApi.createCustomerUser(id, {
      email: userForm.email,
      password: userForm.password,
      role: userForm.role,
      display_name: userForm.display_name,
    })
    message.success('已创建')
    userCreateOpen.value = false
    userForm.email = ''
    userForm.password = ''
    userForm.role = 'org_user'
    userForm.display_name = ''
    userPage.value = 1
    await loadUsers()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '创建失败')
  } finally {
    userCreating.value = false
  }
}

const resetUserOpen = ref(false)
const resetUserLoading = ref(false)
const resetUserTarget = ref<CustomerUser | null>(null)
const resetUserPwd = ref('')

function openResetUserPwd(r: CustomerUser) {
  resetUserTarget.value = r
  resetUserPwd.value = ''
  resetUserOpen.value = true
}

async function doResetUserPwd() {
  if (!resetUserTarget.value) return
  if (resetUserPwd.value.length < 6) {
    message.warning('密码至少 6 位')
    return
  }
  resetUserLoading.value = true
  try {
    await agentApi.resetCustomerUserPassword(id, resetUserTarget.value.id, resetUserPwd.value)
    message.success('密码已重置')
    resetUserOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '重置失败')
  } finally {
    resetUserLoading.value = false
  }
}

async function toggleUserStatus(r: CustomerUser) {
  const next: 0 | 1 = r.status === 1 ? 0 : 1
  try {
    await agentApi.setCustomerUserStatus(id, r.id, next)
    r.status = next
    message.success('已更新')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  }
}

// ── 重置企业管理员密码 ──────────────────────────────────────
const adminPwdOpen = ref(false)
const adminPwdLoading = ref(false)
const adminPwd = ref('')

async function doResetAdminPwd() {
  if (adminPwd.value.length < 6) {
    message.warning('密码至少 6 位')
    return
  }
  adminPwdLoading.value = true
  try {
    const { data } = await agentApi.resetCustomerAdminPassword(id, adminPwd.value)
    message.success(`已重置管理员(${data.email})密码`)
    adminPwdOpen.value = false
    adminPwd.value = ''
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '重置失败')
  } finally {
    adminPwdLoading.value = false
  }
}

// ── 代入企业 ──────────────────────────────────────────────
// 后端写 portal cookie + 返回 redirect;新标签页打开,代理自己的 agent 会话不受影响(关标签即退出)。
async function doImpersonate() {
  if (!cust.value) return
  try {
    const { data } = await agentApi.impersonateCustomer(id)
    if (!data?.redirect) {
      message.error('代入失败,后端未返回跳转路径')
      return
    }
    message.success(`已以「${cust.value.display_name || cust.value.name}」身份签发 portal 会话`)
    window.open(data.redirect, '_blank')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '代入失败')
  }
}

// ── 重建知识库向量(异步 + 轮询) ──────────────────────────────
const rebuilding = ref(false)
let rebuildTimer: number | undefined

function stopRebuildPolling() {
  if (rebuildTimer !== undefined) {
    clearTimeout(rebuildTimer)
    rebuildTimer = undefined
  }
}

async function pollRebuild() {
  try {
    const { data } = await agentApi.customerKnowledgeRebuildStatus(id)
    if ('tenant_id' in data) {
      if (data.status === 'running') {
        rebuildTimer = window.setTimeout(pollRebuild, 2000)
        return
      }
      stopRebuildPolling()
      rebuilding.value = false
      if (data.status === 'failed') {
        message.error(`重建失败:${data.error || '未知错误'}`)
        return
      }
      const failedCount = data.failed?.length || 0
      if (failedCount > 0) {
        message.warning(`已重建 ${data.rebuilt} 条,${failedCount} 条失败`)
      } else if (data.total === 0) {
        message.success('该企业暂无知识条目')
      } else {
        message.success(`已重建 ${data.rebuilt} 条,跳过 ${data.skipped} 条空内容`)
      }
    } else {
      stopRebuildPolling()
      rebuilding.value = false
    }
  } catch {
    rebuildTimer = window.setTimeout(pollRebuild, 2000)
  }
}

function onRebuild() {
  if (rebuilding.value || !cust.value) return
  Modal.confirm({
    title: '重建知识库向量',
    content: '会清空旧向量并对全部条目重新 embed,期间检索不可用。后端异步执行,会持续轮询进度直到完成。',
    okText: '确认重建',
    cancelText: '取消',
    onOk: async () => {
      rebuilding.value = true
      try {
        await agentApi.rebuildCustomerKnowledge(id)
        pollRebuild()
      } catch (e) {
        rebuilding.value = false
        const err = e as { response?: { data?: { error?: string } } }
        message.error(err.response?.data?.error || '启动重建失败')
      }
    },
  })
}

// ── 改子账号角色 ──────────────────────────────────────────
const roleOpen = ref(false)
const roleLoading = ref(false)
const roleTarget = ref<CustomerUser | null>(null)
const roleValue = ref<'org_admin' | 'org_user'>('org_user')

function openRole(r: CustomerUser) {
  roleTarget.value = r
  roleValue.value = r.role === 'org_admin' ? 'org_admin' : 'org_user'
  roleOpen.value = true
}
async function doSetRole() {
  if (!roleTarget.value) return
  roleLoading.value = true
  try {
    await agentApi.setCustomerUserRole(id, roleTarget.value.id, roleValue.value)
    roleTarget.value.role = roleValue.value
    message.success('角色已更新')
    roleOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '更新失败')
  } finally {
    roleLoading.value = false
  }
}

// ── 调整服务期 ──────────────────────────────────────────────
const extendOpen = ref(false)
const extending = ref(false)
// 续期两种模式:relative=相对增减(amount+unit);absolute=指定到期日(expires_at)。代理无「永久」权限。
const extendMode = ref<'relative' | 'absolute'>('relative')
const extendAmount = ref<number>(30)
const extendUnit = ref<'day' | 'month' | 'quarter' | 'year'>('day')
const extendExpiresAt = ref<string | undefined>()

function openExtend() {
  extendMode.value = 'relative'
  extendAmount.value = 30
  extendUnit.value = 'day'
  extendExpiresAt.value = undefined
  extendOpen.value = true
}

async function doExtend() {
  // 按模式组装请求体:指定到期日 → {expires_at};相对增减 → {amount, unit}。
  let payload: { amount?: number; unit?: string; expires_at?: string }
  if (extendMode.value === 'absolute') {
    if (!extendExpiresAt.value) {
      message.warning('请选择服务期到期日')
      return
    }
    payload = { expires_at: extendExpiresAt.value }
  } else {
    if (!extendAmount.value || extendAmount.value === 0) {
      message.warning('请填写调整时长(可为负数表示缩短)')
      return
    }
    payload = { amount: extendAmount.value, unit: extendUnit.value }
  }
  extending.value = true
  try {
    const { data } = await agentApi.extendCustomer(id, payload)
    cust.value = data
    message.success('已更新服务期')
    extendOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '调整失败')
  } finally {
    extending.value = false
  }
}

onMounted(() => {
  loadCustomer()
  loadWallet()
  loadUsers()
  loadDashboard()
  loadLLMModels()
})
onBeforeUnmount(stopRebuildPolling)
</script>

<style scoped>
.detail-actions { display: flex; align-items: center; justify-content: flex-end; gap: 8px; flex-wrap: wrap; }
.detail-tabs { padding: 0 var(--g-space-5) var(--g-space-5); }
.hint {
  color: var(--g-tone-muted);
  font-size: 12px;
}
.proxy-pool-tip {
  margin-top: 6px;
  font-size: 12px;
  line-height: 1.5;
}
.proxy-pool-tip--ok {
  color: #16a34a;
}
.proxy-pool-tip--warn {
  color: #d97706;
}
.sub-title {
  font-weight: 600;
  margin-bottom: 8px;
}
.switch-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
}
.switch-info {
  flex: 1;
}
.switch-title {
  font-weight: 600;
  margin-bottom: 2px;
}
.sw-label {
  margin-left: 6px;
  font-size: 12px;
}
.sw-on {
  color: #16a34a;
}
.sw-warn {
  color: #ea580c;
}
.sw-off {
  color: #9ca3af;
}
/* AI 数据看板:开启后展开的滑块 + 分享链接面板 */
.dashboard-panel {
  margin-top: 12px;
  padding: 12px;
  background: var(--g-tone-surface);
  border-radius: 6px;
  max-width: 560px;
}
.dashboard-field {
  margin-bottom: 12px;
}
.dashboard-field:last-child {
  margin-bottom: 0;
}
.dashboard-field__label {
  font-size: 13px;
  font-weight: 500;
  color: var(--g-tone-heading);
  margin-bottom: 4px;
}
@media (max-width: 768px) {
  .detail-actions { justify-content: flex-start; }
  .switch-row { align-items: flex-start; flex-direction: column; }
  .detail-tabs { padding: 0 var(--g-space-3) var(--g-space-3); }
  .dashboard-panel { max-width: 100%; }
}
</style>
