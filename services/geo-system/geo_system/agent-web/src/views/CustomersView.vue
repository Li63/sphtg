<template>
  <div class="page">
    <PageHeader title="企业管理" description="管理客户续期、充值、功能门禁、认证审核与代入协助；进入详情可管理子账号和用量。" eyebrow="CUSTOMER OPERATIONS" />

    <FilterToolbar>
      <a-space :size="8" wrap>
        <a-input-search
          v-model:value="keyword"
          placeholder="搜索企业名称"
          allow-clear
          style="width: 240px"
          @search="onSearch"
        />
        <a-select v-model:value="statusFilter" allow-clear placeholder="状态" style="width: 120px" @change="onSearch">
          <a-select-option :value="1">启用</a-select-option>
          <a-select-option :value="0">停用</a-select-option>
        </a-select>
        <a-button type="primary" @click="onSearch">查询</a-button>
      </a-space>
      <template #actions><a-button type="primary" @click="openCreate">
        <template #icon><PlusOutlined /></template>
        新建企业
      </a-button></template>
    </FilterToolbar>

    <!-- 代理级总闸:统一管控名下【全部】客户的自助充值入口(非逐客户) -->
    <div
      class="policy-bar"
      :class="!rechargeLoaded ? 'policy-bar--unknown' : customerRechargeEnabled === 1 ? 'policy-bar--open' : 'policy-bar--closed'"
    >
      <div class="policy-bar__main">
        <span class="policy-bar__title">名下客户自助充值入口</span>
        <a-tooltip :title="canEditRecharge ? '' : '仅代理管理员可修改'">
          <a-switch
            :checked="customerRechargeEnabled === 1"
            :loading="rechargeBusy"
            :disabled="!canEditRecharge || !rechargeLoaded"
            checked-children="开放"
            un-checked-children="关闭"
            @change="(v: boolean) => toggleCustomerRecharge(v ? 1 : 0)"
          />
        </a-tooltip>
      </div>
      <div class="policy-bar__hint">
        {{
          !rechargeLoaded
            ? '充值入口状态读取失败,请刷新页面重试(当前显示可能不准)。'
            : customerRechargeEnabled === 1
              ? '已开放:名下所有客户均可在门户自助扫码充值(走平台支付接口)。'
              : '已统一关闭:名下所有客户的门户「充值」入口被隐藏,只能由你在客户详情页手动给客户充值。'
        }}
      </div>
    </div>

    <!-- 代理级总闸:统一管控名下【全部】客户的余额兑换算力入口(非逐客户;迁移0151,与充值总闸对称) -->
    <div
      class="policy-bar"
      :class="!exchangeLoaded ? 'policy-bar--unknown' : customerCreditExchangeEnabled === 1 ? 'policy-bar--open' : 'policy-bar--closed'"
    >
      <div class="policy-bar__main">
        <span class="policy-bar__title">名下客户余额兑换算力入口</span>
        <a-tooltip :title="canEditRecharge ? '' : '仅代理管理员可修改'">
          <a-switch
            :checked="customerCreditExchangeEnabled === 1"
            :loading="exchangeBusy"
            :disabled="!canEditRecharge || !exchangeLoaded"
            checked-children="开放"
            un-checked-children="关闭"
            @change="(v: boolean) => toggleCustomerCreditExchange(v ? 1 : 0)"
          />
        </a-tooltip>
      </div>
      <div class="policy-bar__hint">
        {{
          !exchangeLoaded
            ? '兑换入口状态读取失败,请刷新页面重试(当前显示可能不准)。'
            : customerCreditExchangeEnabled === 1
              ? '已开放:名下所有客户均可在门户把余额兑换成算力值。'
              : '已统一关闭:名下所有客户的门户「兑换算力值」入口被隐藏,只能由你手动为客户处理。'
        }}
      </div>
    </div>

    <SectionCard flush><a-table
      :columns="cols"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :scroll="{ x: scrollX }"
      :pagination="pagination"
      @change="onTableChange"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'display_name'">
          <a class="name-link" @click="goDetail(record as Customer)">{{ record.display_name || record.name }}</a>
          <span v-if="record.cert_status === 'pending'" class="cert-badge">待审</span>
        </template>
        <template v-else-if="column.key === 'plan'">
          <a-tag color="blue">{{ record.service_plan || 'trial' }}</a-tag>
        </template>
        <template v-else-if="column.key === 'expires'">
          <template v-if="record.service_expires_at">
            <a-tag :color="dayColor(record.service_expires_at)">{{ daysLeftText(record.service_expires_at) }}</a-tag>
            <div class="muted ml-mini">{{ formatDateTime(record.service_expires_at) }}</div>
          </template>
          <a-tag v-else color="purple">永久</a-tag>
        </template>
        <template v-else-if="column.key === 'balance'">
          <span class="balance-amt">{{ ((record.balance_cents || 0) / 100).toFixed(2) }} 元</span>
        </template>
        <template v-else-if="column.key === 'last_recharge'">
          <template v-if="record.last_recharge_cents">
            <span class="recharge-amt">¥{{ (record.last_recharge_cents / 100).toFixed(2) }}</span>
            <span class="muted ml-mini-inline">· {{ formatDate(record.last_recharge_at) }}</span>
          </template>
          <span v-else class="muted">—</span>
        </template>
        <template v-else-if="column.key === 'status'">
          <a-tag :color="record.status === 1 ? 'green' : 'red'">{{ record.status === 1 ? '启用' : '停用' }}</a-tag>
        </template>
        <template v-else-if="column.key === 'cert_status'">
          <a-tag :color="certColor(record.cert_status)">{{ certLabel(record.cert_status) }}</a-tag>
        </template>
        <template v-else-if="column.key === 'features'">
          <!-- 单行紧凑色码芯片:官网/测评=开(蓝)/关(灰);文章/任务审核=审(琥珀)/免(青)。
               颜色编码状态 + tooltip 给完整释义,消除原来 2 排换行的拥挤,又不丢信息。 -->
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
            <a-button type="link" size="small" @click="openExtend(record as Customer)">续期</a-button>
            <a-button type="link" size="small" @click="openTopup(record as Customer)">充值</a-button>
            <a-button type="link" size="small" @click="openSettings(record as Customer)">设置</a-button>
            <a-dropdown>
              <a-button type="link" size="small">更多 <DownOutlined /></a-button>
              <template #overlay>
                <a-menu @click="(info: MenuClickInfo) => onMoreAction(info, record as Customer)">
                  <a-menu-item key="detail">查看详情</a-menu-item>
                  <a-menu-item key="edit">编辑资料</a-menu-item>
                  <a-menu-item key="cert">认证审核</a-menu-item>
                  <a-menu-item key="impersonate">代入企业</a-menu-item>
                  <a-menu-item key="reset">重置管理员密码</a-menu-item>
                  <a-menu-item key="rebuild" :disabled="rebuildingId === record.id">
                    {{ rebuildingId === record.id ? '向量库重建中…' : '重建向量库' }}
                  </a-menu-item>
                  <a-menu-divider />
                  <a-menu-item key="toggle">
                    <span :class="record.status === 1 ? 'danger-text' : ''">
                      {{ record.status === 1 ? '停用企业' : '启用企业' }}
                    </span>
                  </a-menu-item>
                </a-menu>
              </template>
            </a-dropdown>
          </a-space>
        </template>
      </template>
    </a-table></SectionCard>

    <!-- 新建企业 -->
    <a-modal v-model:open="createOpen" title="新建企业客户" :confirm-loading="creating" ok-text="创建" @ok="doCreate">
      <a-form layout="vertical">
        <a-form-item label="企业名称(唯一标识)" required>
          <a-input v-model:value="createForm.name" placeholder="如 acme(系统内唯一)" />
        </a-form-item>
        <a-form-item label="显示名称">
          <a-input v-model:value="createForm.display_name" placeholder="对外展示的企业名称,可空" />
        </a-form-item>
        <a-form-item label="管理员邮箱" required>
          <a-input v-model:value="createForm.admin_email" placeholder="企业管理员登录邮箱" />
        </a-form-item>
        <a-form-item label="管理员初始密码(留空自动生成)">
          <a-input-password v-model:value="createForm.admin_password" placeholder="留空则系统自动生成强随机密码,创建后展示一次" />
        </a-form-item>
        <div class="hint">企业将归属在你名下,其管理员用此邮箱登录企业端。</div>
      </a-form>
    </a-modal>

    <!-- 编辑资料 -->
    <a-modal
      v-model:open="editOpen"
      :title="`编辑「${editTarget?.display_name || editTarget?.name || ''}」资料`"
      :confirm-loading="editing"
      ok-text="保存"
      @ok="doEdit"
    >
      <a-form layout="vertical">
        <a-form-item label="显示名称">
          <a-input v-model:value="editForm.display_name" />
        </a-form-item>
        <a-form-item label="所属行业">
          <a-input v-model:value="editForm.industry" placeholder="如 教育、电商、医疗" />
        </a-form-item>
        <a-form-item label="联系邮箱">
          <a-input v-model:value="editForm.contact_email" />
        </a-form-item>
        <a-form-item label="联系电话">
          <a-input v-model:value="editForm.contact_phone" />
        </a-form-item>
        <a-form-item label="企业简介">
          <a-textarea v-model:value="editForm.description" :rows="3" :maxlength="500" show-count />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 重置管理员密码 -->
    <a-modal
      v-model:open="resetOpen"
      :title="`重置「${resetTarget?.display_name || resetTarget?.name || ''}」管理员密码`"
      :confirm-loading="resetting"
      ok-text="重置"
      @ok="doReset"
    >
      <a-form layout="vertical">
        <a-form-item label="新密码(≥6 位)" required>
          <a-input-password v-model:value="resetForm.password" placeholder="将重置该企业管理员账号的登录密码" />
        </a-form-item>
        <div class="hint">重置后请将新密码安全地告知客户,旧密码立即失效。</div>
      </a-form>
    </a-modal>

    <!-- 续期(服务期调整;代理不可设永久) -->
    <a-modal v-model:open="extendOpen" title="调整服务期" :confirm-loading="extending" ok-text="确认" @ok="doExtend">
      <a-form layout="vertical">
        <a-form-item label="目标企业">
          <a-input :value="`${extendTarget?.display_name || extendTarget?.name || ''} (${extendTarget?.service_plan || 'trial'})`" disabled />
        </a-form-item>
        <a-form-item label="当前到期">
          <a-input :value="formatDateTime(extendTarget?.service_expires_at, '永久')" disabled />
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

    <!-- 充值 -->
    <a-modal
      v-model:open="topupOpen"
      :title="`给「${topupTarget?.display_name || topupTarget?.name || ''}」充值`"
      :confirm-loading="topupLoading"
      ok-text="确认充值"
      @ok="doTopup"
    >
      <p class="hint">
        企业当前:余额 {{ (topupWallet.balance_cents / 100).toFixed(2) }} 元 · 算力值 {{ topupWallet.credits }}
      </p>
      <a-form layout="vertical">
        <a-form-item label="充值余额(元)">
          <a-input-number v-model:value="topupForm.balanceYuan" :min="0" :step="100" style="width: 100%" />
        </a-form-item>
        <a-form-item label="充值算力值">
          <a-input-number v-model:value="topupForm.credits" :min="0" :step="100" style="width: 100%" />
        </a-form-item>
        <div class="hint">从你的账户余额 / 算力值划转给企业(扣你、加企业);你的额度不足将失败。</div>
      </a-form>
    </a-modal>

    <!-- 认证审核 -->
    <a-modal
      v-model:open="reviewOpen"
      :title="`认证审核 ·「${reviewTarget?.display_name || reviewTarget?.name || ''}」`"
      :confirm-loading="reviewing"
      ok-text="提交"
      @ok="doReview"
    >
      <a-descriptions :column="1" size="small" bordered class="mb-3" v-if="reviewTarget">
        <a-descriptions-item label="当前状态">
          <a-tag :color="certColor(reviewTarget.cert_status)">{{ certLabel(reviewTarget.cert_status) }}</a-tag>
        </a-descriptions-item>
        <a-descriptions-item label="提交材料">
          <pre class="cert-payload">{{ formatPayload(reviewTarget.cert_payload) }}</pre>
        </a-descriptions-item>
      </a-descriptions>
      <a-form layout="vertical">
        <a-form-item label="审核结论">
          <a-radio-group v-model:value="reviewForm.decision">
            <a-radio value="approved">通过</a-radio>
            <a-radio value="rejected">驳回</a-radio>
          </a-radio-group>
        </a-form-item>
        <a-form-item :label="reviewForm.decision === 'rejected' ? '驳回原因(必填)' : '备注(可选)'">
          <a-textarea
            v-model:value="reviewForm.note"
            :rows="3"
            :maxlength="300"
            show-count
            :placeholder="reviewForm.decision === 'rejected' ? '请填写驳回原因,客户将看到该说明' : '可填写审核备注'"
          />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 企业设置抽屉:功能开关 / 审核门禁(与超管同款) -->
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
            @change="(v: boolean) => toggleSwitch('storefront', v ? 1 : 0)"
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
            @change="(v: boolean) => toggleSwitch('metric', v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 生图</div>
            <div class="d">开通后企业可用 AI 生成图库图片、文章封面与正文插图(消耗生图额度);关闭时门户完全隐藏生图入口,配图只走图库选图。默认关闭。</div>
          </div>
          <a-switch
            :checked="settingsOrg.image_gen_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleSwitch('image_gen', v ? 1 : 0)"
          />
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">AI 数据看板</div>
            <div class="d">开通后生成公开分享链接,客户无需登录即可查看其 AI 数据看板。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.dashboard_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleSwitch('dashboard', v ? 1 : 0)"
          />
        </div>
        <div v-if="settingsOrg.dashboard_enabled === 1" class="dashboard-panel">
          <div v-if="dashboardFabAllowed" class="dashboard-field">
            <div class="dashboard-field__label">真假数据百分比</div>
            <a-slider
              v-model:value="dashboardRatio"
              :min="0"
              :max="100"
              :step="5"
              :tip-formatter="(v: number) => v + '%'"
              @afterChange="onDashboardRatio"
            />
            <div class="d">0=全真实,100=全亮眼虚构。</div>
          </div>
          <div v-else class="dashboard-field">
            <div class="d">「真假参半」功能未对您开放,当前为纯真实数据面板。如需开启数据美化,请联系平台。</div>
          </div>
          <div class="dashboard-field">
            <div class="dashboard-field__label">分享链接</div>
            <a-input-group compact style="display: flex">
              <a-input readonly :value="dashboardShareUrl" style="flex: 1" />
              <a-button @click="copyDashboardShareUrl">复制链接</a-button>
              <a-button v-if="dashboardShareUrl" :href="dashboardShareUrl" target="_blank">新标签打开</a-button>
            </a-input-group>
            <div class="d">该企业 AI 数据看板公开分享链接,发给客户即可查看(无需登录)。</div>
          </div>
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
            @change="(v: boolean) => toggleSwitch('article_review', v ? 1 : 0)"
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
            @change="(v: boolean) => toggleSwitch('automation_review', v ? 1 : 0)"
          />
        </div>

        <div class="drawer-group-title">充值能力</div>
        <div class="drawer-row drawer-row--note">
          <div class="drawer-row__label">
            <div class="t">充值下单</div>
            <div class="d">
              「名下客户自助充值入口」由代理在「企业管理」页顶部<b>统一总闸</b>管控全部客户,不在此逐客户设置。
            </div>
          </div>
        </div>
        <div class="drawer-row">
          <div class="drawer-row__label">
            <div class="t">余额兑换算力</div>
            <div class="d">开启后该企业可用账户余额兑换算力值。默认不开通。</div>
          </div>
          <a-switch
            :checked="settingsOrg.credit_exchange_enabled === 1"
            :loading="!!busyOrg[settingsOrg.id]"
            @change="(v: boolean) => toggleSwitch('credit_exchange', v ? 1 : 0)"
          />
        </div>
      </template>
    </a-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { DownOutlined, PlusOutlined } from '@ant-design/icons-vue'
import { agentApi, daysLeft, type Customer } from '@/api/agent'
import { useAuthStore } from '@/stores/auth'
import PageHeader from '@/components/ui/PageHeader.vue'
import FilterToolbar from '@/components/ui/FilterToolbar.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDate, formatDateTime } from '@/utils/dateTime'

const router = useRouter()
const auth = useAuthStore()

// a-menu @click 回调入参(只用到 key)
type MenuClickInfo = { key: string | number }

const rows = ref<Customer[]>([])
const loading = ref(false)
const keyword = ref('')
const statusFilter = ref<number | undefined>()
const page = ref(1)
const pageSize = ref(20)

// 代理级总闸:名下客户自助充值入口(1=开放 0=统一关闭只能代理手动充值)。默认开放,挂载后拉取真值。
// rechargeLoaded=false 表示真值未拉到(读取失败):此时禁用开关并提示,不把默认值当真值展示。
// 写仅代理管理员(agent_admin)放行(与后端 SaveCustomerRechargeSetting 403 对齐),只读角色禁用开关。
const customerRechargeEnabled = ref(1)
const rechargeBusy = ref(false)
const rechargeLoaded = ref(false)
const canEditRecharge = computed(() => auth.me?.role === 'agent_admin')
async function loadCustomerRecharge() {
  try {
    const { data } = await agentApi.getCustomerRecharge()
    customerRechargeEnabled.value = Number(data.enabled) === 0 ? 0 : 1
    rechargeLoaded.value = true
  } catch {
    rechargeLoaded.value = false
    message.warning('充值入口状态读取失败,请刷新页面重试')
  }
}
async function toggleCustomerRecharge(val: 0 | 1) {
  if (!canEditRecharge.value || !rechargeLoaded.value || rechargeBusy.value) return
  rechargeBusy.value = true
  const prev = customerRechargeEnabled.value
  customerRechargeEnabled.value = val // 乐观更新,失败回退
  try {
    await agentApi.saveCustomerRecharge(val)
    message.success(val === 1 ? '已开放名下客户自助充值入口' : '已统一关闭名下客户充值入口(仅你可手动充值)')
  } catch (e) {
    customerRechargeEnabled.value = prev
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败(仅代理管理员可修改)')
  } finally {
    rechargeBusy.value = false
  }
}

// 代理级总闸:名下客户余额兑换算力入口(1=开放 0=统一关闭隐藏门户兑换UI)。默认开放,挂载后拉取真值。迁移0151,与充值总闸对称。
// exchangeLoaded=false 表示真值未拉到(读取失败):此时禁用开关并提示,不把默认值当真值展示。写仅 agent_admin。
const customerCreditExchangeEnabled = ref(1)
const exchangeBusy = ref(false)
const exchangeLoaded = ref(false)
async function loadCustomerCreditExchange() {
  try {
    const { data } = await agentApi.getCustomerCreditExchange()
    customerCreditExchangeEnabled.value = Number(data.enabled) === 0 ? 0 : 1
    exchangeLoaded.value = true
  } catch {
    exchangeLoaded.value = false
    message.warning('兑换入口状态读取失败,请刷新页面重试')
  }
}
async function toggleCustomerCreditExchange(val: 0 | 1) {
  if (!canEditRecharge.value || !exchangeLoaded.value || exchangeBusy.value) return
  exchangeBusy.value = true
  const prev = customerCreditExchangeEnabled.value
  customerCreditExchangeEnabled.value = val // 乐观更新,失败回退
  try {
    await agentApi.saveCustomerCreditExchange(val)
    message.success(val === 1 ? '已开放名下客户余额兑换算力入口' : '已统一关闭名下客户兑换入口(仅你可手动处理)')
  } catch (e) {
    customerCreditExchangeEnabled.value = prev
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败(仅代理管理员可修改)')
  } finally {
    exchangeBusy.value = false
  }
}
const total = ref(0)

const pagination = reactive({
  current: page,
  pageSize: pageSize,
  total: total,
  showSizeChanger: true,
  showTotal: (t: number) => `共 ${t} 家企业`,
})

// 重叠根因修复(与超管「企业管理」同款):每列给定宽度,scroll.x 取列宽之和。
// 「企业名称」原先无宽度,长名把真实总宽撑过固定的 scroll.x=1610,致 fixed:right 的「操作」列左移盖住「功能」列。
const cols = [
  { title: '企业名称', dataIndex: 'display_name', key: 'display_name', width: 200 },
  { title: '行业', dataIndex: 'industry', key: 'industry', width: 110, ellipsis: true },
  { title: '套餐', key: 'plan', width: 90 },
  { title: '服务期', key: 'expires', width: 160 },
  { title: '余额', key: 'balance', width: 110 },
  { title: '最近自助充值', key: 'last_recharge', width: 176 },
  { title: '状态', key: 'status', width: 80 },
  { title: '认证', key: 'cert_status', width: 90 },
  // 功能/门禁改单行紧凑色码芯片(详见 bodyCell),列宽收窄到 176。
  { title: '功能与门禁', key: 'features', width: 176 },
  { title: '操作', key: 'actions', width: 230, fixed: 'right' as const },
]
// scroll.x = 列宽之和,保证 fixed:right「操作」列定位精确、永不重叠。
const scrollX = cols.reduce((sum, c) => sum + (c.width || 0), 0)

const CERT_COLOR: Record<string, string> = { verified: 'green', pending: 'orange', rejected: 'red', unverified: 'default' }
const CERT_LABEL: Record<string, string> = { verified: '已认证', pending: '审核中', rejected: '已驳回', unverified: '未认证' }
function certColor(s: string): string {
  return CERT_COLOR[s] || 'default'
}
function certLabel(s: string): string {
  return CERT_LABEL[s] || s
}
function dayColor(expiresAt?: string | null): string {
  const n = daysLeft(expiresAt)
  if (n === null) return 'purple'
  if (n < 7) return 'red'
  if (n < 30) return 'orange'
  return 'green'
}
function daysLeftText(expiresAt?: string | null): string {
  const n = daysLeft(expiresAt)
  if (n === null) return '永久'
  if (n === 0) return '已过期'
  return `剩 ${n} 天`
}
function formatPayload(p: unknown): string {
  if (!p) return '(企业尚未提交资料)'
  try {
    return JSON.stringify(p, null, 2)
  } catch {
    return String(p)
  }
}

function goDetail(r: Customer) {
  router.push({ name: 'customer-detail', params: { id: r.id } })
}

async function load() {
  loading.value = true
  try {
    const { data } = await agentApi.listCustomers({
      keyword: keyword.value || undefined,
      status: statusFilter.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items
    total.value = data.total
  } finally {
    loading.value = false
  }
}

function onSearch() {
  page.value = 1
  load()
}

function onTableChange(pg: { current?: number; pageSize?: number }) {
  page.value = pg.current || 1
  pageSize.value = pg.pageSize || 20
  load()
}

// 操作列「更多」下拉:低频/高危动作收纳于此,危险项走 Modal.confirm 二次确认。
function onMoreAction(info: MenuClickInfo, record: Customer) {
  switch (String(info.key)) {
    case 'detail':
      goDetail(record)
      break
    case 'edit':
      openEdit(record)
      break
    case 'cert':
      openReview(record)
      break
    case 'reset':
      openReset(record)
      break
    case 'impersonate':
      Modal.confirm({
        title: '代入企业',
        content: `以「${record.display_name || record.name}」身份进入企业端 portal?该操作会被审计记录,2 小时后自动失效。`,
        okText: '进入',
        cancelText: '取消',
        onOk: () => doImpersonate(record),
      })
      break
    case 'rebuild':
      if (rebuildingId.value === record.id) return
      Modal.confirm({
        title: '重建知识库向量',
        content: `重建「${record.display_name || record.name}」的知识库向量?会清空旧向量并对全部条目重新 embed,期间检索不可用。后端异步执行,会持续轮询进度直到完成。`,
        okText: '确认重建',
        cancelText: '取消',
        onOk: () => doRebuild(record),
      })
      break
    case 'toggle':
      Modal.confirm({
        title: record.status === 1 ? '停用企业' : '启用企业',
        content:
          record.status === 1
            ? `确认停用「${record.display_name || record.name}」?停用后其账号将无法登录。`
            : `确认启用「${record.display_name || record.name}」?`,
        okText: record.status === 1 ? '停用' : '启用',
        okType: record.status === 1 ? 'danger' : 'primary',
        cancelText: '取消',
        onOk: () => toggleStatus(record),
      })
      break
  }
}

// ── 新建企业 ──────────────────────────────────────────────
const createOpen = ref(false)
const creating = ref(false)
const createForm = reactive({ name: '', display_name: '', admin_email: '', admin_password: '' })

function openCreate() {
  createForm.name = ''
  createForm.display_name = ''
  createForm.admin_email = ''
  createForm.admin_password = ''
  createOpen.value = true
}
async function doCreate() {
  // 密码可留空(后端自动生成);若填写则至少 6 位。
  if (!createForm.name.trim() || !createForm.admin_email.trim()) {
    message.warning('请填写企业名称与管理员邮箱')
    return
  }
  if (createForm.admin_password && createForm.admin_password.length < 6) {
    message.warning('密码至少 6 位,或留空自动生成')
    return
  }
  creating.value = true
  try {
    const { data } = await agentApi.createCustomer({ ...createForm })
    createOpen.value = false
    page.value = 1
    await load()
    if (data?.generated_password) {
      showInitialPassword(createForm.admin_email, data.generated_password)
    } else {
      message.success('企业已创建')
    }
    // 迎新礼提示:代理自费赠送因算力不足等未生效时给出警告(不影响建客户)。
    if (data?.signup_gift_warning) {
      message.warning(data.signup_gift_warning)
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '创建失败')
  } finally {
    creating.value = false
  }
}

// showInitialPassword 自动生成密码时弹窗展示一次,提醒立即复制交付(关闭后不再显示)。
function showInitialPassword(email: string, pw: string) {
  Modal.success({
    title: '创建成功 · 初始密码(仅此一次)',
    width: 480,
    okText: '我已复制',
    content: h('div', { style: 'line-height:1.9' }, [
      h('div', null, [h('span', { style: 'color:var(--g-tone-muted)' }, '登录邮箱:'), email]),
      h('div', null, [
        h('span', { style: 'color:var(--g-tone-muted)' }, '初始密码:'),
        h('code', { style: 'font-size:15px;font-weight:600;user-select:all' }, pw),
      ]),
      h('div', { style: 'margin-top:8px;color:#cf1322' }, '请立即复制并安全交付,关闭后将无法再次查看。'),
    ]),
  })
}

// ── 编辑资料 ──────────────────────────────────────────────
const editOpen = ref(false)
const editing = ref(false)
const editTarget = ref<Customer | null>(null)
const editForm = reactive({ display_name: '', industry: '', description: '', contact_email: '', contact_phone: '' })

function openEdit(r: Customer) {
  editTarget.value = r
  editForm.display_name = r.display_name || ''
  editForm.industry = r.industry || ''
  editForm.description = r.description || ''
  editForm.contact_email = r.contact_email || ''
  editForm.contact_phone = r.contact_phone || ''
  editOpen.value = true
}
async function doEdit() {
  if (!editTarget.value) return
  editing.value = true
  try {
    await agentApi.updateCustomer(editTarget.value.id, { ...editForm })
    message.success('资料已保存')
    editOpen.value = false
    await load()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    editing.value = false
  }
}

// ── 续期(调整服务期) ──────────────────────────────────────
const extendOpen = ref(false)
const extending = ref(false)
const extendTarget = ref<Customer | null>(null)
// 续期两种模式:relative=相对增减(amount+unit);absolute=指定到期日(expires_at)。代理无「永久」权限。
const extendMode = ref<'relative' | 'absolute'>('relative')
const extendAmount = ref<number>(30)
const extendUnit = ref<'day' | 'month' | 'quarter' | 'year'>('day')
const extendExpiresAt = ref<string | undefined>()
const extendPlan = ref<string | undefined>()

function openExtend(r: Customer) {
  extendTarget.value = r
  extendMode.value = 'relative'
  extendAmount.value = 30
  extendUnit.value = 'day'
  extendExpiresAt.value = undefined
  extendPlan.value = undefined
  extendOpen.value = true
}
async function doExtend() {
  if (!extendTarget.value) return
  // 按模式组装请求体:指定到期日 → {expires_at, plan};相对增减 → {amount, unit, plan}。
  let payload: { amount?: number; unit?: string; plan?: string; expires_at?: string }
  if (extendMode.value === 'absolute') {
    if (!extendExpiresAt.value) {
      message.warning('请选择服务期到期日')
      return
    }
    payload = { expires_at: extendExpiresAt.value, plan: extendPlan.value }
  } else {
    if (!extendAmount.value || extendAmount.value === 0) {
      message.warning('请填写调整时长(可为负数表示缩短)')
      return
    }
    payload = { amount: extendAmount.value, unit: extendUnit.value, plan: extendPlan.value }
  }
  extending.value = true
  try {
    const { data } = await agentApi.extendCustomer(extendTarget.value.id, payload)
    // 用返回的最新企业回填该行,免整表刷新
    const idx = rows.value.findIndex((x) => x.id === data.id)
    if (idx >= 0) rows.value[idx] = { ...rows.value[idx], ...data }
    message.success('已更新服务期')
    extendOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '调整失败')
  } finally {
    extending.value = false
  }
}

// ── 启用 / 停用 ──────────────────────────────────────────
async function toggleStatus(r: Customer) {
  const next: 0 | 1 = r.status === 1 ? 0 : 1
  try {
    await agentApi.setCustomerStatus(r.id, next)
    r.status = next
    message.success(next === 1 ? '企业已启用' : '企业已停用')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  }
}

// ── 重置管理员密码 ────────────────────────────────────────
const resetOpen = ref(false)
const resetting = ref(false)
const resetTarget = ref<Customer | null>(null)
const resetForm = reactive({ password: '' })

function openReset(r: Customer) {
  resetTarget.value = r
  resetForm.password = ''
  resetOpen.value = true
}
async function doReset() {
  if (!resetTarget.value) return
  if (resetForm.password.length < 6) {
    message.warning('新密码至少 6 位')
    return
  }
  resetting.value = true
  try {
    const { data } = await agentApi.resetCustomerAdminPassword(resetTarget.value.id, resetForm.password)
    message.success(`已重置 ${data.email} 的登录密码`)
    resetOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '重置失败')
  } finally {
    resetting.value = false
  }
}

// ── 充值 ──────────────────────────────────────────────────
const topupOpen = ref(false)
const topupLoading = ref(false)
const topupTarget = ref<Customer | null>(null)
const topupWallet = reactive({ balance_cents: 0, credits: 0 })
const topupForm = reactive({ balanceYuan: 0, credits: 0 })

async function openTopup(r: Customer) {
  topupTarget.value = r
  topupForm.balanceYuan = 0
  topupForm.credits = 0
  topupWallet.balance_cents = 0
  topupWallet.credits = 0
  topupOpen.value = true
  try {
    const { data } = await agentApi.customerWallet(r.id)
    topupWallet.balance_cents = data.balance_cents
    topupWallet.credits = data.credits
  } catch {
    // 忽略:弹窗仍可充值
  }
}
async function doTopup() {
  if (!topupTarget.value) return
  const cents = Math.round((topupForm.balanceYuan || 0) * 100)
  const credits = Math.round(topupForm.credits || 0)
  if (cents <= 0 && credits <= 0) {
    message.warning('请输入要充值的余额或算力值')
    return
  }
  topupLoading.value = true
  try {
    const { data } = await agentApi.topupCustomer(topupTarget.value.id, { balance_cents: cents, credits })
    topupWallet.balance_cents = data.balance_cents
    topupWallet.credits = data.credits
    message.success('充值成功')
    topupOpen.value = false
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '充值失败(可能你的额度不足)')
  } finally {
    topupLoading.value = false
  }
}

// ── 认证审核 ──────────────────────────────────────────────
const reviewOpen = ref(false)
const reviewing = ref(false)
const reviewTarget = ref<Customer | null>(null)
const reviewForm = reactive<{ decision: 'approved' | 'rejected'; note: string }>({ decision: 'approved', note: '' })

function openReview(r: Customer) {
  reviewTarget.value = r
  reviewForm.decision = 'approved'
  reviewForm.note = ''
  reviewOpen.value = true
}
async function doReview() {
  if (!reviewTarget.value) return
  if (reviewForm.decision === 'rejected' && !reviewForm.note.trim()) {
    message.warning('驳回时必须填写原因')
    return
  }
  reviewing.value = true
  try {
    await agentApi.reviewCustomerCert(reviewTarget.value.id, reviewForm.decision, reviewForm.note.trim())
    message.success('认证已处理')
    reviewOpen.value = false
    await load()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    reviewing.value = false
  }
}

// ── 代入企业 ──────────────────────────────────────────────
// 后端写 portal cookie + 返回 redirect;新标签页打开,代理自己的 agent 会话不受影响(关标签即退出)。
async function doImpersonate(r: Customer) {
  try {
    const { data } = await agentApi.impersonateCustomer(r.id)
    if (!data?.redirect) {
      message.error('代入失败,后端未返回跳转路径')
      return
    }
    message.success(`已以「${r.display_name || r.name}」身份签发 portal 会话`)
    window.open(data.redirect, '_blank')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '代入失败')
  }
}

// ── 企业设置抽屉(功能/门禁开关 + AI 数据看板) ──────────────────────────
type SwitchKind = 'storefront' | 'metric' | 'image_gen' | 'dashboard' | 'article_review' | 'automation_review' | 'credit_exchange'
const settingsOpen = ref(false)
const settingsOrg = ref<Customer | null>(null)
// 行级 loading:同一企业的开关共用,切换期间禁用避免并发/连点。
const busyOrg = reactive<Record<number, boolean>>({})
// AI 数据看板:真假数据百分比 + 公开分享链接(share_url 不在 Customer 上,需从接口拿)。
const dashboardRatio = ref(0)
const dashboardShareUrl = ref('')
// 本代理是否获中心授权「真假参半」:false 时隐藏百分比滑块,仅展示纯真看板与分享链接。默认 false,拉取后回填。
const dashboardFabAllowed = ref(false)

function openSettings(r: Customer) {
  settingsOrg.value = r
  settingsOpen.value = true
  // 初始化看板状态:百分比与分享链接(失败不阻塞抽屉打开)。
  dashboardRatio.value = r.dashboard_fake_ratio || 0
  dashboardShareUrl.value = ''
  dashboardFabAllowed.value = false
  // 捕获本次客户 id:抽屉复用同一 settingsOrg,快速切换不同客户时,
  // 慢响应回来须确认仍是同一客户才回填,否则会把 A 的数据串到 B(防串台)。
  const oid = r.id
  agentApi
    .getCustomerDashboard(oid)
    .then(({ data }) => {
      if (settingsOrg.value?.id !== oid) return
      dashboardRatio.value = data.fake_ratio
      dashboardShareUrl.value = data.share_url || ''
      dashboardFabAllowed.value = data.fabrication_allowed
    })
    .catch(() => {
      // 忽略:抽屉仍可操作开关
    })
}

// 真假数据百分比滑块:v-model 拖动时实时更新(手柄跟手);松手后(afterChange)才提交,避免频繁请求。
async function onDashboardRatio(v: number) {
  const r = settingsOrg.value
  if (!r) return
  const oid = r.id // 锁定本次发起的客户,防 await 期间切换抽屉造成串台
  const prev = r.dashboard_fake_ratio ?? 0
  try {
    await agentApi.setCustomerDashboardRatio(oid, v)
    r.dashboard_fake_ratio = v // 对象字段写回安全(引用已锁定)
    if (settingsOrg.value?.id === oid) message.success('已更新数据百分比')
  } catch (e) {
    if (settingsOrg.value?.id === oid) dashboardRatio.value = prev // 仅当仍是同一客户才回退共享 ref
    const err = e as { response?: { data?: { error?: string } } }
    if (settingsOrg.value?.id === oid) message.error(err.response?.data?.error || '更新失败')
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

async function toggleSwitch(kind: SwitchKind, val: 0 | 1) {
  const r = settingsOrg.value
  if (!r || busyOrg[r.id]) return
  busyOrg[r.id] = true
  try {
    if (kind === 'storefront') {
      await agentApi.setCustomerStorefront(r.id, val)
      r.storefront_enabled = val
      message.success(val === 1 ? '已开通「AI 官网」' : '已关闭「AI 官网」')
    } else if (kind === 'metric') {
      await agentApi.setCustomerMetric(r.id, val)
      r.metric_enabled = val
      message.success(val === 1 ? '已开通「AI 测评」' : '已关闭「AI 测评」')
    } else if (kind === 'image_gen') {
      await agentApi.setCustomerImageGen(r.id, val)
      r.image_gen_enabled = val
      message.success(val === 1 ? '已开通「AI 生图」' : '已关闭「AI 生图」')
    } else if (kind === 'dashboard') {
      const { data } = await agentApi.setCustomerDashboard(r.id, val)
      r.dashboard_enabled = val
      dashboardShareUrl.value = data.share_url || ''
      message.success(val === 1 ? '已开通「AI 数据看板」' : '已关闭「AI 数据看板」')
    } else if (kind === 'article_review') {
      await agentApi.setCustomerArticleReview(r.id, val)
      r.article_review_required = val
      message.success(val === 1 ? '文章发布已设为「需审核」' : '文章发布已设为「免审」')
    } else if (kind === 'credit_exchange') {
      await agentApi.setCustomerCreditExchange(r.id, val)
      r.credit_exchange_enabled = val
      message.success(val === 1 ? '已开通「余额兑换算力」' : '已关闭「余额兑换算力」')
    } else if (kind === 'automation_review') {
      await agentApi.setCustomerAutomationReview(r.id, val)
      r.automation_review_required = val
      message.success(val === 1 ? '自动任务已设为「需审核」' : '自动任务已设为「免审」')
    }
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    busyOrg[r.id] = false
  }
}

// ── 重建知识库向量(异步 + 轮询;以企业 id 为粒度,允许并行多家) ────────────
const rebuildingId = ref<number | null>(null)
const rebuildPollTimers = new Map<number, number>()

function stopRebuildPolling(id: number) {
  const t = rebuildPollTimers.get(id)
  if (t !== undefined) {
    clearTimeout(t)
    rebuildPollTimers.delete(id)
  }
}

async function pollRebuildOnce(r: Customer) {
  try {
    const { data } = await agentApi.customerKnowledgeRebuildStatus(r.id)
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
        message.warning(`企业「${r.name}」已重建 ${data.rebuilt} 条,${failedCount} 条失败。`)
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

async function doRebuild(r: Customer) {
  if (rebuildingId.value === r.id) return
  rebuildingId.value = r.id
  try {
    await agentApi.rebuildCustomerKnowledge(r.id)
    pollRebuildOnce(r)
  } catch (e) {
    rebuildingId.value = null
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '启动重建失败')
  }
}

onMounted(() => {
  load()
  loadCustomerRecharge()
  loadCustomerCreditExchange()
})
onBeforeUnmount(() => {
  rebuildPollTimers.forEach((t) => clearTimeout(t))
  rebuildPollTimers.clear()
})
</script>

<style scoped>
.page {
  padding: 16px;
}
.page-head {
  margin-bottom: 16px;
}
.page-title {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
}
.page-sub {
  margin: 6px 0 0;
  color: var(--g-tone-muted);
  font-size: 13px;
  max-width: 760px;
}
.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}
.policy-bar {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 14px;
  margin-bottom: 16px;
  border: 1px solid transparent;
  border-radius: 8px;
}
/* 开放=绿、统一关闭=橙警示、未知(读取失败)=中性灰,底色随文案语义一致 */
.policy-bar--open {
  background: #f6ffed;
  border-color: #d9f7be;
}
.policy-bar--closed {
  background: #fff7e6;
  border-color: #ffd591;
}
.policy-bar--unknown {
  background: var(--g-tone-surface);
  border-color: var(--g-tone-border);
}
.policy-bar__main {
  display: flex;
  align-items: center;
  gap: 12px;
}
.policy-bar__title {
  font-weight: 600;
  color: var(--g-tone-heading);
}
.policy-bar__hint {
  font-size: 12px;
  color: var(--g-tone-muted);
}
.drawer-row--note {
  opacity: 0.85;
}
.name-link {
  font-weight: 500;
}
.cert-badge {
  margin-left: 8px;
  padding: 0 6px;
  font-size: 12px;
  color: #ea580c;
  background: #fff7ed;
  border: 1px solid #fed7aa;
  border-radius: 4px;
}
.muted {
  color: var(--g-tone-muted);
  font-size: 12px;
}
.ml-mini {
  margin-top: 2px;
}
.ml-mini-inline {
  margin-left: 4px;
}
/* 余额:主色加粗,行内醒目 */
.balance-amt {
  color: #1677ff;
  font-weight: 600;
}
.recharge-amt {
  color: #389e0d;
  font-weight: 500;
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
.danger-text {
  color: #ef4444;
}
.hint {
  color: var(--g-tone-muted);
  font-size: 12px;
}
.cert-payload {
  margin: 0;
  max-height: 200px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 12px;
}
.mb-3 {
  margin-bottom: 12px;
}
/* 企业设置抽屉 */
.drawer-group-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--g-tone-muted);
  letter-spacing: 0.02em;
  margin: 20px 0 8px;
}
.drawer-group-title:first-child {
  margin-top: 0;
}
.drawer-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 0;
  border-bottom: 1px solid var(--g-tone-border);
}
.drawer-row__label .t {
  font-size: 14px;
  color: var(--g-tone-heading);
  font-weight: 500;
}
.drawer-row__label .d {
  font-size: 12px;
  color: var(--g-tone-muted);
  margin-top: 2px;
  max-width: 300px;
  line-height: 1.5;
}
/* AI 数据看板:开启后展开的滑块 + 分享链接面板 */
.dashboard-panel {
  padding: 12px 0;
  border-bottom: 1px solid var(--g-tone-border);
}
.dashboard-field {
  margin-bottom: 12px;
}
.dashboard-field:last-child {
  margin-bottom: 0;
}
.dashboard-field__label {
  font-size: 13px;
  color: var(--g-tone-heading);
  font-weight: 500;
  margin-bottom: 4px;
}
.dashboard-field .d {
  font-size: 12px;
  color: var(--g-tone-muted);
  margin-top: 4px;
  line-height: 1.5;
}
@media (max-width: 700px) {
  .policy-bar__main { align-items: flex-start; justify-content: space-between; }
  .feat-cell { flex-wrap: wrap; }
  .drawer-row { align-items: flex-start; }
  .drawer-row__label { min-width: 0; }
}
</style>
