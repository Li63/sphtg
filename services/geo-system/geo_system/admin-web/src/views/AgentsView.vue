<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="CHANNEL OPERATIONS"
      title="代理管理"
      subtitle="创建并管理代理(经销商)。可手动为代理充值进货余额/算力值、单独配置进货加价、重置登录密码。代理在代理端管理自己名下的企业客户,其消费的差价计入代理收益(P4)。"
    >
      <template #actions>
        <a-input-search v-model:value="keyword" placeholder="搜索代理名称 / 标识" style="width: 240px" @search="load" />
        <a-button type="primary" @click="openCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新建代理
        </a-button>
      </template>
    </PageHeader>

    <!-- 资产概览 -->
    <div class="stats">
      <StatCard tone="sky" label="代理总数" :value="rows.length" caption="当前列表" />
      <StatCard tone="mint" label="启用中" :value="activeCount" :caption="`停用 ${rows.length - activeCount}`" />
      <StatCard tone="sky" label="代理余额合计" :value="yuan(sumBalance)" suffix="元" caption="进货可用余额" />
      <StatCard tone="amber" label="累计分账收益" :value="yuan(sumEarning)" suffix="元" caption="代理已赚差价" />
    </div>

    <SectionCard flush>
      <a-table
        :columns="cols"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :pagination="agPagination"
        size="middle"
        :scroll="{ x: 2060 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <div class="cell-name">
              <span class="cell-name__title">{{ record.display_name || record.name }}</span>
              <span class="cell-name__id">#{{ record.id }} · {{ record.name }}</span>
            </div>
          </template>
          <template v-else-if="column.key === 'balance'">
            <span class="num">¥{{ yuan(record.balance_cents) }}</span>
          </template>
          <template v-else-if="column.key === 'credits'">
            <span class="num">{{ record.credits }}</span>
          </template>
          <template v-else-if="column.key === 'customer_count'">
            <a-tag :color="record.customer_count > 0 ? 'blue' : 'default'">{{ record.customer_count }} 家</a-tag>
          </template>
          <template v-else-if="column.key === 'earning'">
            <span class="num earning">¥{{ yuan(record.total_earning_cents) }}</span>
          </template>
          <template v-else-if="column.key === 'node_deploy'">
            <a-tooltip title="开启后该代理端才显示「独立部署」入口并可下载发布包;签发授权会自动开启">
              <a-switch
                :checked="record.node_deploy_enabled === 1"
                :loading="deployBusy === record.id"
                size="small"
                @change="(v: any) => toggleNodeDeploy(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'dashboard_fab'">
            <a-tooltip title="关闭(默认):该代理只能出纯真实 AI 数据看板;开启后才能调「真假数据百分比」美化数据。对其 node 独立部署同样生效。">
              <a-switch
                :checked="record.dashboard_fabrication_allowed === 1"
                :loading="fabBusy === record.id"
                size="small"
                @change="(v: any) => toggleDashboardFab(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'selfmedia'">
            <a-tooltip title="授权后该代理可为旗下客户开启自媒体发文">
              <a-switch
                :checked="record.selfmedia_agent_enabled === 1"
                :loading="selfmediaBusy === record.id"
                size="small"
                @change="(v: any) => toggleSelfmediaAgent(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'proxy_pool'">
            <div class="proxy-pool-cell">
              <a-tooltip title="开启并分配代理 IP 后，该代理商名下企业可使用自媒体线上发布；未开启或未分配有效 IP 时仅支持线下桌面客户端发布">
                <a-switch
                  :checked="record.proxy_pool_enabled === 1"
                  :loading="proxyPoolBusy === record.id"
                  size="small"
                  @change="(v: any) => toggleProxyPool(record, !!v)"
                />
              </a-tooltip>
              <a-tag
                :color="(record.assigned_proxy_count || 0) > 0 ? 'blue' : 'default'"
                class="proxy-count-tag"
                @click="openProxyAssign(record)"
              >
                {{ (record.assigned_proxy_count || 0) > 0 ? `已分 ${record.assigned_proxy_count} 个IP` : '未分配IP' }}
              </a-tag>
            </div>
          </template>
          <template v-else-if="column.key === 'custom_site'">
            <a-tooltip title="授权后该代理可为旗下客户开启「自定义站点」(发客户自有网站,免审免费)。默认不开放。">
              <a-switch
                :checked="record.custom_site_agent_enabled === 1"
                :loading="customSiteBusy === record.id"
                size="small"
                @change="(v: any) => toggleCustomSiteAgent(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'geo_checkup'">
            <a-tooltip title="授权后该代理端才显示「GEO体检报告」:售前给还不是客户的公司做严格版口碑体检(公司手填+代理自有AI账号执行,不消耗企业算力;负面探针→三期定级+打法)。默认不开放。">
              <a-switch
                :checked="record.geo_checkup_enabled === 1"
                :loading="geoCheckupBusy === record.id"
                size="small"
                @change="(v: any) => toggleGeoCheckup(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'wechat_mp'">
            <a-tooltip title="授权后该代理端商学院才显示「推送渠道(微信公众号)」配置,名下客户可见运营学堂并接收微信推送;关闭表现同未配置公众号(客户学堂/绑定/推送即时全停)。新代理默认关闭;升级时已配置公众号的存量代理自动开启。">
              <a-switch
                :checked="record.wechat_mp_agent_enabled === 1"
                :loading="wechatMpBusy === record.id"
                size="small"
                @change="(v: any) => toggleWechatMpAgent(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'station_group'">
            <a-tooltip title="授权后该代理端才显示「站群账号」:代理可配置自建 web_group 站群实例(url+key,受中心 license 治理)并给名下企业分配子站配额。默认不开放。">
              <a-switch
                :checked="record.station_group_agent_enabled === 1"
                :loading="stationGroupBusy === record.id"
                size="small"
                @change="(v: any) => toggleStationGroup(record, !!v)"
              />
            </a-tooltip>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.status === 1 ? 'green' : 'red'">{{ record.status === 1 ? '正常' : '停用' }}</a-tag>
          </template>
          <template v-else-if="column.key === 'created_at'">
            <span class="text-muted">{{ formatDateTime(record.created_at) }}</span>
          </template>
          <template v-else-if="column.key === 'op'">
            <a-space :size="2" wrap>
              <a-button type="link" size="small" @click="impersonate(record)">代入代理端</a-button>
              <a-button type="link" size="small" @click="openProxyAssign(record)">分配代理IP</a-button>
              <a-button type="link" size="small" @click="openTopup(record)">充值/调账</a-button>
              <a-button type="link" size="small" @click="openMarkup(record)">单独加价</a-button>
              <a-button type="link" size="small" @click="openReset(record)">重置密码</a-button>
              <a-button type="link" size="small" @click="openEdit(record)">编辑</a-button>
              <a-button v-if="record.status === 1" type="link" size="small" @click="toggle(record, 0)">停用</a-button>
              <a-button v-else type="link" size="small" @click="toggle(record, 1)">启用</a-button>
              <a-popconfirm
                :title="`确认删除代理「${record.display_name || record.name}」?其名下客户将失去归属,请谨慎。`"
                ok-text="删除" cancel-text="取消" @confirm="remove(record)"
              >
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <!-- 新建代理 -->
    <a-modal v-model:open="createOpen" title="新建代理" :confirm-loading="creating" ok-text="创建" @ok="doCreate">
      <a-form layout="vertical">
        <a-form-item label="代理名称(唯一标识)" required>
          <a-input v-model:value="form.name" placeholder="如:hangzhou-001" />
        </a-form-item>
        <a-form-item label="显示名称">
          <a-input v-model:value="form.display_name" placeholder="如:杭州星辰传媒" />
        </a-form-item>
        <a-form-item label="代理管理员邮箱" required>
          <a-input v-model:value="form.admin_email" placeholder="用于登录代理端 /agent/" />
        </a-form-item>
        <a-form-item label="管理员初始密码(留空自动生成)">
          <a-input-password v-model:value="form.admin_password" placeholder="留空则系统自动生成强随机密码,创建后展示一次" />
        </a-form-item>
        <div class="hint">创建后会自动预置一套默认「代理对其客户」差价,代理开箱即有合理利润,可在代理端自行调整。代理无法配置支付通道。</div>
      </a-form>
    </a-modal>

    <!-- 充值 / 调账 -->
    <a-modal
      v-model:open="topupOpen"
      :title="`充值 / 调账 — ${current?.display_name || current?.name || ''}`"
      :confirm-loading="topuping"
      ok-text="确认提交"
      @ok="doTopup"
    >
      <div class="wallet-now">
        <div><span class="lbl">当前余额</span><span class="val">¥{{ yuan(walletNow.balance_cents) }}</span></div>
        <div><span class="lbl">当前算力值</span><span class="val">{{ walletNow.credits }}</span></div>
      </div>
      <a-form layout="vertical">
        <a-form-item label="余额增减(元,正=充值 / 负=扣减)">
          <a-input-number v-model:value="topupYuan" :step="100" style="width: 100%" />
          <a-space class="quick" :size="6">
            <a-button size="small" @click="topupYuan = (topupYuan || 0) + 100">+100</a-button>
            <a-button size="small" @click="topupYuan = (topupYuan || 0) + 500">+500</a-button>
            <a-button size="small" @click="topupYuan = (topupYuan || 0) + 1000">+1000</a-button>
            <a-button size="small" @click="topupYuan = (topupYuan || 0) + 5000">+5000</a-button>
            <a-button size="small" @click="topupYuan = 0">清零</a-button>
          </a-space>
        </a-form-item>
        <a-form-item label="算力值增减(正=增 / 负=减,整数)">
          <a-input-number v-model:value="topupCredits" :step="100" :precision="0" style="width: 100%" />
        </a-form-item>
        <a-form-item label="备注(记入流水)">
          <a-input v-model:value="topupMemo" placeholder="如:线下打款充值 / 对账修正" />
        </a-form-item>
        <div class="hint">扣减时余额/算力值不足将失败。每笔变动写入对应流水,可追溯。</div>
      </a-form>
    </a-modal>

    <!-- 单独加价配置 -->
    <a-modal
      v-model:open="markupOpen"
      :title="`单独加价配置 — ${current?.display_name || current?.name || ''}`"
      :confirm-loading="savingMarkup"
      width="720px"
      ok-text="保存配置"
      @ok="saveMarkup"
    >
      <a-alert
        class="mb-3"
        type="info"
        show-icon
        message="仅对该代理生效,覆盖全局默认。算力档留空(0)或媒体清空则继承全局。"
      />

      <div class="mk-section-title">算力进货档(每次生成消耗的算力值)</div>
      <a-table :columns="mkCreditCols" :data-source="markup.credit" :pagination="false" row-key="action" size="small">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'action'">{{ actionLabel(record.action) }}</template>
          <template v-else-if="column.key === 'cost'">{{ record.cost }}</template>
          <template v-else-if="column.key === 'global'">{{ record.agent_global }}</template>
          <template v-else-if="column.key === 'override'">
            <a-input-number
              v-model:value="creditOverride[record.action]"
              :min="0"
              :placeholder="`继承 ${record.agent_global}`"
              style="width: 140px"
            />
          </template>
        </template>
      </a-table>

      <div class="mk-section-title mt-4">
        媒体差价(超管→该代理 进货加价)
        <a-space class="mk-actions">
          <a-button size="small" @click="loadGlobalTiers">载入全局值</a-button>
          <a-button size="small" @click="mkTiers = []">清空(继承全局)</a-button>
        </a-space>
      </div>
      <a-empty v-if="!mkTiers.length" description="未单独配置,继承全局媒体差价" :image="false" class="mk-empty" />
      <a-table v-else :columns="mkTierCols" :data-source="mkTiers" :pagination="false" row-key="_k" size="small">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'min'"><a-input-number v-model:value="record.minYuan" :min="0" /></template>
          <template v-else-if="column.key === 'max'"><a-input-number v-model:value="record.maxYuan" :min="0" /></template>
          <template v-else-if="column.key === 'type'">
            <a-select v-model:value="record.type" style="width: 110px" :options="typeOpts" />
          </template>
          <template v-else-if="column.key === 'val'">
            <a-input-number v-model:value="record.val" :min="0" :addon-after="record.type === 'percent' ? '%' : '元'" />
          </template>
          <template v-else-if="column.key === 'op'">
            <a-button type="link" danger size="small" @click="removeTier(record._k)">删除</a-button>
          </template>
        </template>
      </a-table>
      <a-button class="mt-2" size="small" @click="addTier">+ 加一档</a-button>
    </a-modal>

    <!-- 重置密码 -->
    <a-modal
      v-model:open="resetOpen"
      :title="`重置代理管理员密码 — ${current?.display_name || current?.name || ''}`"
      :confirm-loading="resetting"
      ok-text="重置"
      @ok="doReset"
    >
      <a-form layout="vertical">
        <a-form-item label="新密码(≥6 位)" required>
          <a-input-password v-model:value="resetPwd" placeholder="重置后请通知代理" />
        </a-form-item>
        <div class="hint">重置该代理租户下的管理员账号登录密码。</div>
      </a-form>
    </a-modal>

    <!-- 编辑 -->
    <a-modal
      v-model:open="editOpen"
      :title="`编辑代理 — ${current?.name || ''}`"
      :confirm-loading="saving"
      ok-text="保存"
      @ok="doEdit"
    >
      <a-form layout="vertical">
        <a-form-item label="显示名称">
          <a-input v-model:value="editForm.display_name" />
        </a-form-item>
        <a-form-item label="联系邮箱">
          <a-input v-model:value="editForm.contact_email" />
        </a-form-item>
        <a-form-item label="联系电话">
          <a-input v-model:value="editForm.contact_phone" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 分配代理 IP -->
    <a-modal
      v-model:open="proxyAssignOpen"
      :title="`分配代理IP — ${proxyAssignAgent?.display_name || proxyAssignAgent?.name || ''}`"
      :confirm-loading="proxyAssignSaving"
      width="860px"
      ok-text="保存分配"
      @ok="saveProxyAssign"
    >
      <a-alert
        v-if="proxyPoolEnabledInModal === 1"
        type="success"
        show-icon
        class="mb-3"
        message="该代理商已开启「平台代理IP池」，保存分配后其名下企业即可使用自媒体线上发布。"
      />
      <a-alert
        v-else
        type="warning"
        show-icon
        class="mb-3"
        message="该代理商尚未开启「平台代理IP池」开关，您仍可先预分配代理 IP；如需名下企业使用线上发布，请开启开关。"
      >
        <template #action>
          <a-button
            size="small"
            type="primary"
            :loading="proxyPoolBusy === proxyAssignAgent?.id"
            @click="enableProxyPoolFromModal"
          >
            立即开启
          </a-button>
        </template>
      </a-alert>

      <div class="proxy-assign-toolbar mb-3">
        <a-input
          v-model:value="proxySearch"
          allow-clear
          placeholder="搜索 IP / 地区"
          style="width: 240px"
        />
        <a-space>
          <span class="text-muted">已选 {{ selectedProxyIds.length }} / 共 {{ allProxyItems.length }} 个</span>
          <a-button size="small" :disabled="!filteredProxyItems.length" @click="selectAllFilteredProxies">全选</a-button>
          <a-button size="small" :disabled="!selectedProxyIds.length" @click="clearSelectedProxies">清空</a-button>
        </a-space>
      </div>

      <a-table
        :columns="proxyAssignCols"
        :data-source="filteredProxyItems"
        :loading="proxyAssignLoading"
        row-key="id"
        size="small"
        :pagination="{
          pageSize: 10,
          showSizeChanger: false,
          hideOnSinglePage: true,
          showTotal: (t: number) => `共 ${t} 个 IP`,
        }"
        :row-selection="{
          selectedRowKeys: selectedProxyIds,
          onChange: onProxySelectionChange,
          preserveSelectedRowKeys: true,
        }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'addr'">
            <code>{{ record.ip }}:{{ record.port }}</code>
          </template>
          <template v-else-if="column.key === 'location'">
            <span>{{ record.location || '-' }}</span>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="proxyStatusColor(record.status)">{{ proxyStatusLabel(record.status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-tag :color="record.enabled === 1 ? 'green' : 'default'">
              {{ record.enabled === 1 ? '启用' : '停用' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'expires_at'">
            <span v-if="record.expires_at" class="text-muted">{{ formatDateTime(record.expires_at) }}</span>
            <a-tag v-else>永久</a-tag>
          </template>
          <template v-else-if="column.key === 'binding_count'">
            <span class="num">{{ record.binding_count || 0 }}</span>
          </template>
        </template>
      </a-table>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import StatCard from '@/components/StatCard.vue'
import SectionCard from '@/components/SectionCard.vue'
import {
  agentsApi,
  type Agent,
  type AgentDetail,
  type AgentProxyItem,
  type MediaTier,
  type AgentCreditMarkup,
} from '@/api/agents'
import { formatDateTime } from '@/utils/dateTime'

const rows = ref<Agent[]>([])
const loading = ref(false)
const keyword = ref('')
// 代理列表分页:此前 :pagination="false" 全量渲染,代理多时页面被撑长。上方资产概览卡(代理总数/余额合计/
// 分账收益)依赖 rows 全量聚合,故用【客户端分页】(a-table 内部对 rows 切页)而非服务端分页 —— 既保汇总正确、
// 又把单页控制在 20 行。fetch 上限同步调大到 300(原 100),避免代理数超过上限时被截断;超 300 才需后端聚合接口。
const agPagination = {
  pageSize: 20,
  showSizeChanger: false,
  hideOnSinglePage: true,
  showTotal: (t: number) => `共 ${t} 个代理`,
}
const current = ref<Agent | null>(null)

const cols = [
  { title: '代理', key: 'name', width: 220 },
  { title: '余额', key: 'balance', width: 110, align: 'right' as const },
  { title: '算力值', key: 'credits', width: 100, align: 'right' as const },
  { title: '名下客户', key: 'customer_count', width: 100, align: 'center' as const },
  { title: '累计收益', key: 'earning', width: 110, align: 'right' as const },
  { title: '独立部署', key: 'node_deploy', width: 96, align: 'center' as const },
  { title: '真假参半', key: 'dashboard_fab', width: 96, align: 'center' as const },
  { title: '自媒体发文', key: 'selfmedia', width: 110, align: 'center' as const },
  { title: '平台代理IP池', key: 'proxy_pool', width: 150, align: 'center' as const },
  { title: '自定义站点', key: 'custom_site', width: 100, align: 'center' as const },
  { title: 'GEO体检', key: 'geo_checkup', width: 96, align: 'center' as const },
  { title: '公众号推送', key: 'wechat_mp', width: 100, align: 'center' as const },
  { title: '站群', key: 'station_group', width: 90, align: 'center' as const },
  { title: '状态', key: 'status', width: 80, align: 'center' as const },
  { title: '创建时间', key: 'created_at', width: 160 },
  { title: '操作', key: 'op', width: 340, fixed: 'right' as const },
]

const activeCount = computed(() => rows.value.filter((r) => r.status === 1).length)
const sumBalance = computed(() => rows.value.reduce((s, r) => s + (r.balance_cents || 0), 0))
const sumEarning = computed(() => rows.value.reduce((s, r) => s + (r.total_earning_cents || 0), 0))

function yuan(c: number): string {
  return ((c || 0) / 100).toFixed(2)
}
function errMsg(e: unknown, def: string): string {
  return (e as { response?: { data?: { error?: string } } })?.response?.data?.error || def
}

async function load() {
  loading.value = true
  try {
    const { data } = await agentsApi.list({ keyword: keyword.value, page: 1, page_size: 300 })
    rows.value = data.items
    // 客户端分页拉取上限 300:超出则列表与资产概览卡都只统计前 300 家,显式告警避免"数字对不上"被静默吞掉。
    if (data.total > data.items.length) {
      message.warning(`代理数 ${data.total} 超过单页上限 300,列表与概览仅展示前 300 家`)
    }
  } finally {
    loading.value = false
  }
}

// ── 新建 ──
const createOpen = ref(false)
const creating = ref(false)
const form = reactive({ name: '', display_name: '', admin_email: '', admin_password: '' })
function openCreate() {
  form.name = ''
  form.display_name = ''
  form.admin_email = ''
  form.admin_password = ''
  createOpen.value = true
}
async function doCreate() {
  // 密码可留空(后端自动生成);若填写则至少 6 位。
  if (!form.name || !form.admin_email) {
    message.warning('请填写代理名称与管理员邮箱')
    return
  }
  if (form.admin_password && form.admin_password.length < 6) {
    message.warning('密码至少 6 位,或留空自动生成')
    return
  }
  creating.value = true
  try {
    const { data } = await agentsApi.create({ ...form })
    createOpen.value = false
    await load()
    if (data?.generated_password) {
      showInitialPassword(form.admin_email, data.generated_password)
    } else {
      message.success('已创建代理')
    }
  } catch (e) {
    message.error(errMsg(e, '创建失败'))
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
      h('div', null, [h('span', { style: 'color:var(--g-text-3)' }, '登录邮箱:'), email]),
      h('div', null, [
        h('span', { style: 'color:var(--g-text-3)' }, '初始密码:'),
        h('code', { style: 'font-size:15px;font-weight:600;user-select:all' }, pw),
      ]),
      h('div', { style: 'margin-top:8px;color:#cf1322' }, '请立即复制并安全交付,关闭后将无法再次查看。'),
    ]),
  })
}

// ── 充值 / 调账 ──
const topupOpen = ref(false)
const topuping = ref(false)
const walletNow = reactive({ balance_cents: 0, credits: 0 })
const topupYuan = ref<number>(0)
const topupCredits = ref<number>(0)
const topupMemo = ref('')
async function openTopup(a: Agent) {
  current.value = a
  topupYuan.value = 0
  topupCredits.value = 0
  topupMemo.value = ''
  walletNow.balance_cents = a.balance_cents
  walletNow.credits = a.credits
  topupOpen.value = true
  try {
    const { data } = await agentsApi.wallet(a.id)
    walletNow.balance_cents = data.balance_cents
    walletNow.credits = data.credits
  } catch {
    // 忽略,用列表值兜底
  }
}
async function doTopup() {
  if (!current.value) return
  const cents = Math.round((topupYuan.value || 0) * 100)
  const credits = Math.round(topupCredits.value || 0)
  if (cents === 0 && credits === 0) {
    message.warning('请输入要增减的余额或算力值')
    return
  }
  topuping.value = true
  try {
    await agentsApi.adjustWallet(current.value.id, { balance_cents: cents, credits, memo: topupMemo.value.trim() })
    message.success('已提交')
    topupOpen.value = false
    await load()
  } catch (e) {
    message.error(errMsg(e, '提交失败(扣减时检查余额/算力是否充足)'))
  } finally {
    topuping.value = false
  }
}

// ── 单独加价配置 ──
interface TierRow { _k: number; minYuan: number; maxYuan: number; type: 'fixed' | 'percent'; val: number }
const markupOpen = ref(false)
const savingMarkup = ref(false)
const markup = reactive<{ credit: AgentCreditMarkup[]; globalTiers: MediaTier[] }>({ credit: [], globalTiers: [] })
const creditOverride = reactive<Record<string, number>>({})
const mkTiers = ref<TierRow[]>([])
let tierSeq = 1
const typeOpts = [
  { value: 'fixed', label: '固定(元)' },
  { value: 'percent', label: '百分比(%)' },
]
const ACTION_LABEL: Record<string, string> = { article: '文章生成', image: '图片生成', image_annotate: '图片标注', metric: 'AI 测评' }
function actionLabel(a: string): string {
  return ACTION_LABEL[a] || a
}
const mkCreditCols = [
  { title: '动作', key: 'action', width: 120 },
  { title: '平台成本', key: 'cost', width: 100 },
  { title: '全局代理档', key: 'global', width: 110 },
  { title: '该代理单独档(0=继承)', key: 'override' },
]
const mkTierCols = [
  { title: '区间下限(元)', key: 'min', width: 140 },
  { title: '区间上限(元,0=不限)', key: 'max', width: 170 },
  { title: '加价方式', key: 'type', width: 130 },
  { title: '加价值', key: 'val', width: 160 },
  { title: '', key: 'op', width: 60 },
]

function tierToRow(t: MediaTier): TierRow {
  return {
    _k: tierSeq++,
    minYuan: t.min_cents / 100,
    maxYuan: t.max_cents / 100,
    type: t.type,
    val: t.type === 'percent' ? t.value : t.value / 100,
  }
}
function rowToTier(r: TierRow): MediaTier {
  return {
    min_cents: Math.round((r.minYuan || 0) * 100),
    max_cents: Math.round((r.maxYuan || 0) * 100),
    type: r.type,
    value: r.type === 'percent' ? Math.round(r.val || 0) : Math.round((r.val || 0) * 100),
  }
}
function addTier() {
  mkTiers.value.push({ _k: tierSeq++, minYuan: 0, maxYuan: 0, type: 'fixed', val: 0 })
}
function removeTier(k: number) {
  mkTiers.value = mkTiers.value.filter((r) => r._k !== k)
}
function loadGlobalTiers() {
  mkTiers.value = markup.globalTiers.map(tierToRow)
}
async function openMarkup(a: Agent) {
  current.value = a
  markup.credit = []
  markup.globalTiers = []
  mkTiers.value = []
  Object.keys(creditOverride).forEach((k) => delete creditOverride[k])
  markupOpen.value = true
  try {
    const { data } = await agentsApi.getMarkup(a.id)
    markup.credit = data.credit
    markup.globalTiers = data.media_global_tiers || []
    data.credit.forEach((c) => (creditOverride[c.action] = c.agent_override || 0))
    mkTiers.value = (data.media_tiers || []).map(tierToRow)
  } catch (e) {
    message.error(errMsg(e, '加载配置失败'))
  }
}
async function saveMarkup() {
  if (!current.value) return
  savingMarkup.value = true
  try {
    await agentsApi.saveMarkup(current.value.id, {
      credit: markup.credit.map((c) => ({ action: c.action, amount: Math.round(creditOverride[c.action] || 0) })),
      media_tiers: mkTiers.value.map(rowToTier),
    })
    message.success('已保存该代理的单独加价')
    markupOpen.value = false
  } catch (e) {
    message.error(errMsg(e, '保存失败'))
  } finally {
    savingMarkup.value = false
  }
}

// ── 重置密码 ──
const resetOpen = ref(false)
const resetting = ref(false)
const resetPwd = ref('')
function openReset(a: Agent) {
  current.value = a
  resetPwd.value = ''
  resetOpen.value = true
}
async function doReset() {
  if (!current.value) return
  if (resetPwd.value.length < 6) {
    message.warning('密码至少 6 位')
    return
  }
  resetting.value = true
  try {
    const { data } = await agentsApi.resetPassword(current.value.id, resetPwd.value)
    message.success(`已重置(账号 ${data.email})`)
    resetOpen.value = false
  } catch (e) {
    message.error(errMsg(e, '重置失败'))
  } finally {
    resetting.value = false
  }
}

// ── 代入代理端 ──
// 后端自动区分:中心托管代理→已写 agent cookie,redirect=/agent/(同源,新标签即登入);
// node 独立部署代理→external=true,redirect 为节点入口外链,整页跳转由节点本地签会话。
// 同源用 window.open 新标签(保留 admin 会话);外链节点用 window.open 跳转。
async function impersonate(a: Agent) {
  try {
    const { data } = await agentsApi.impersonate(a.id)
    if (!data?.redirect) {
      message.error('代入失败,后端未返回跳转地址')
      return
    }
    if (data.external) {
      // node 独立部署:一次性 ticket 整页跳转到节点入口(新标签经 await 后易被弹窗拦截器拦截,
      // 且节点会话写在节点自己的域上,无需保留本标签的中心会话)。
      message.success('正在跳转到该代理的独立部署节点…')
      window.location.href = data.redirect
      return
    }
    // 中心托管:同源 /agent/ 新标签打开,保留当前 admin 会话(关标签即回超管台)。
    window.open(data.redirect, '_blank')
  } catch (e) {
    message.error(errMsg(e, '代入失败'))
  }
}

// ── 编辑 ──
const editOpen = ref(false)
const saving = ref(false)
const editDetail = ref<AgentDetail | null>(null)
const editForm = reactive({ display_name: '', contact_email: '', contact_phone: '' })
async function openEdit(a: Agent) {
  current.value = a
  editDetail.value = null
  editForm.display_name = a.display_name || ''
  editForm.contact_email = ''
  editForm.contact_phone = ''
  editOpen.value = true
  try {
    const { data } = await agentsApi.get(a.id)
    editDetail.value = data
    editForm.display_name = data.display_name || ''
    editForm.contact_email = data.contact_email || ''
    editForm.contact_phone = data.contact_phone || ''
  } catch {
    // 取不到完整资料时仍可改显示名(下方保存会带上已知字段)
  }
}
async function doEdit() {
  if (!current.value) return
  // 资料未完整加载(openEdit 的 get 失败)时禁止保存,否则会把未展示字段误清空。
  if (!editDetail.value) {
    message.warning('代理资料未完整加载,请关闭后重试')
    return
  }
  saving.value = true
  try {
    const d = editDetail.value
    // 后端整列覆盖:把未在表单里的字段用原值一并回传,避免被清空。
    await agentsApi.update(current.value.id, {
      display_name: editForm.display_name,
      contact_email: editForm.contact_email,
      contact_phone: editForm.contact_phone,
      logo_url: d?.logo_url ?? '',
      industry: d?.industry ?? '',
      description: d?.description ?? '',
      cert_status: d?.cert_status ?? 'unverified',
    })
    message.success('已保存')
    editOpen.value = false
    await load()
  } catch (e) {
    message.error(errMsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

// ── 启停 / 删除 ──
async function toggle(a: Agent, status: 0 | 1) {
  try {
    await agentsApi.setStatus(a.id, status)
    message.success(status === 1 ? '已启用' : '已停用')
    await load()
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  }
}
async function remove(a: Agent) {
  try {
    await agentsApi.remove(a.id)
    message.success('已删除')
    await load()
  } catch (e) {
    message.error(errMsg(e, '删除失败'))
  }
}

// ── 独立部署开关 ──
const deployBusy = ref<number | null>(null)
async function toggleNodeDeploy(a: Agent, on: boolean) {
  deployBusy.value = a.id
  try {
    await agentsApi.setNodeDeploy(a.id, on ? 1 : 0)
    a.node_deploy_enabled = on ? 1 : 0
    message.success(on ? '已开放独立部署入口' : '已关闭独立部署入口')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    deployBusy.value = null
  }
}

// ── 「看板真假参半」授权开关 ──
const fabBusy = ref<number | null>(null)
async function toggleDashboardFab(a: Agent, on: boolean) {
  fabBusy.value = a.id
  try {
    await agentsApi.setDashboardFabrication(a.id, on ? 1 : 0)
    a.dashboard_fabrication_allowed = on ? 1 : 0
    message.success(on ? '已授权该代理「真假参半」' : '已关闭授权,该代理仅可纯真实面板')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    fabBusy.value = null
  }
}

// ── 「自媒体发文」授权开关 ──
const selfmediaBusy = ref<number | null>(null)
async function toggleSelfmediaAgent(a: Agent, on: boolean) {
  selfmediaBusy.value = a.id
  try {
    await agentsApi.setAgentSelfmedia(a.id, on ? 1 : 0)
    a.selfmedia_agent_enabled = on ? 1 : 0
    message.success(on ? '已授权该代理「自媒体发文」' : '已关闭授权,该代理无法为客户开启自媒体发文')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    selfmediaBusy.value = null
  }
}

// ── 「自定义站点」授权开关(默认不开放,迁移0169) ──
const customSiteBusy = ref<number | null>(null)
async function toggleCustomSiteAgent(a: Agent, on: boolean) {
  customSiteBusy.value = a.id
  try {
    await agentsApi.setAgentCustomSite(a.id, on ? 1 : 0)
    a.custom_site_agent_enabled = on ? 1 : 0
    message.success(on ? '已授权该代理「自定义站点」' : '已关闭授权,该代理无法为客户开启自定义站点')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    customSiteBusy.value = null
  }
}

// ── 「GEO体检报告」授权开关(默认不开放,迁移0158) ──
const geoCheckupBusy = ref<number | null>(null)
async function toggleGeoCheckup(a: Agent, on: boolean) {
  geoCheckupBusy.value = a.id
  try {
    await agentsApi.setGeoCheckup(a.id, on ? 1 : 0)
    a.geo_checkup_enabled = on ? 1 : 0
    message.success(on ? '已授权该代理「GEO体检报告」' : '已关闭授权,该代理端不再显示 GEO 体检入口')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    geoCheckupBusy.value = null
  }
}

// ── 「站群」授权开关(默认不开放,迁移0166) ──
const stationGroupBusy = ref<number | null>(null)
async function toggleStationGroup(a: Agent, on: boolean) {
  stationGroupBusy.value = a.id
  try {
    await agentsApi.setStationGroup(a.id, on ? 1 : 0)
    a.station_group_agent_enabled = on ? 1 : 0
    message.success(on ? '已授权该代理「站群」' : '已关闭授权,该代理端不再显示站群入口')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    stationGroupBusy.value = null
  }
}

// ── 「商学院·公众号推送渠道」授权开关(默认不开放,存量已配置者升级回填开,迁移0161) ──
const wechatMpBusy = ref<number | null>(null)
async function toggleWechatMpAgent(a: Agent, on: boolean) {
  wechatMpBusy.value = a.id
  try {
    await agentsApi.setWechatMpAgent(a.id, on ? 1 : 0)
    a.wechat_mp_agent_enabled = on ? 1 : 0
    message.success(
      on
        ? '已授权该代理「商学院·公众号推送渠道」'
        : '已关闭授权:该代理端隐藏推送渠道配置,其名下客户的运营学堂与微信推送即时停用',
    )
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    wechatMpBusy.value = null
  }
}

// ── 「平台代理IP池」开关与代理 IP 分配 ──
const proxyPoolBusy = ref<number | null>(null)
const proxyAssignOpen = ref(false)
const proxyAssignLoading = ref(false)
const proxyAssignSaving = ref(false)
const proxyAssignAgent = ref<Agent | null>(null)
const proxyPoolEnabledInModal = ref(0)
const allProxyItems = ref<AgentProxyItem[]>([])
const selectedProxyIds = ref<number[]>([])
const proxySearch = ref('')

const proxyAssignCols = [
  { title: 'IP:端口', key: 'addr', width: 185 },
  { title: '地区', key: 'location', width: 140 },
  { title: '健康状态', key: 'status', width: 95 },
  { title: '启用态', key: 'enabled', width: 80 },
  { title: '到期时间', key: 'expires_at', width: 155 },
  { title: '当前绑定数', key: 'binding_count', width: 95, align: 'right' as const },
]

function proxyStatusColor(status: string): string {
  switch (status) {
    case 'healthy': return 'green'
    case 'failed': return 'red'
    case 'expired': return 'orange'
    default: return 'default'
  }
}

function proxyStatusLabel(status: string): string {
  return ({ healthy: '健康', failed: '失败', expired: '已过期', unknown: '未检测' } as Record<string, string>)[status] || status
}

const filteredProxyItems = computed(() => {
  const q = proxySearch.value.trim().toLowerCase()
  if (!q) return allProxyItems.value
  return allProxyItems.value.filter(
    (item) =>
      `${item.ip}:${item.port}`.toLowerCase().includes(q) ||
      (item.location || '').toLowerCase().includes(q),
  )
})

async function toggleProxyPool(a: Agent, on: boolean) {
  proxyPoolBusy.value = a.id
  try {
    await agentsApi.setProxyPoolEnabled(a.id, on ? 1 : 0)
    a.proxy_pool_enabled = on ? 1 : 0
    if (proxyAssignAgent.value?.id === a.id) {
      proxyPoolEnabledInModal.value = on ? 1 : 0
    }
    message.success(on ? '已开启该代理的「平台代理IP池」' : '已关闭该代理的「平台代理IP池」')
  } catch (e) {
    message.error(errMsg(e, '操作失败'))
  } finally {
    proxyPoolBusy.value = null
  }
}

async function openProxyAssign(a: Agent) {
  proxyAssignAgent.value = a
  proxyPoolEnabledInModal.value = a.proxy_pool_enabled === 1 ? 1 : 0
  proxySearch.value = ''
  allProxyItems.value = []
  selectedProxyIds.value = []
  proxyAssignOpen.value = true
  proxyAssignLoading.value = true
  try {
    const { data } = await agentsApi.listAgentProxies(a.id)
    proxyPoolEnabledInModal.value = data.proxy_pool_enabled === 1 ? 1 : 0
    const merged = new Map<number, AgentProxyItem>()
    for (const item of data.assigned_proxies || []) {
      merged.set(item.id, item)
    }
    for (const item of data.available_proxies || []) {
      if (!merged.has(item.id)) merged.set(item.id, item)
    }
    allProxyItems.value = Array.from(merged.values())
    selectedProxyIds.value = [...(data.assigned_proxy_ids || [])]
  } catch (e) {
    message.error(errMsg(e, '加载代理 IP 列表失败'))
  } finally {
    proxyAssignLoading.value = false
  }
}

async function enableProxyPoolFromModal() {
  if (!proxyAssignAgent.value) return
  await toggleProxyPool(proxyAssignAgent.value, true)
}

function onProxySelectionChange(keys: (string | number)[]) {
  selectedProxyIds.value = keys.map((k) => Number(k))
}

function selectAllFilteredProxies() {
  const next = new Set(selectedProxyIds.value)
  for (const item of filteredProxyItems.value) {
    next.add(item.id)
  }
  selectedProxyIds.value = Array.from(next)
}

function clearSelectedProxies() {
  selectedProxyIds.value = []
}

async function saveProxyAssign() {
  if (!proxyAssignAgent.value) return
  proxyAssignSaving.value = true
  try {
    const { data } = await agentsApi.setAgentProxies(proxyAssignAgent.value.id, selectedProxyIds.value)
    proxyAssignAgent.value.assigned_proxy_count = data.assigned_proxy_count
    message.success(`已保存代理 IP 分配（共 ${data.assigned_proxy_count} 个）`)
    proxyAssignOpen.value = false
    await load()
  } catch (e) {
    message.error(errMsg(e, '保存代理 IP 分配失败'))
  } finally {
    proxyAssignSaving.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.stats {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 12px;
  margin-bottom: 16px;
}
@media (max-width: 900px) {
  .stats {
    grid-template-columns: repeat(2, 1fr);
  }
}
.cell-name {
  display: flex;
  flex-direction: column;
  line-height: 1.3;
}
.cell-name__title {
  font-weight: 600;
}
.cell-name__id {
  font-size: 12px;
  color: var(--g-text-4);
}
.num {
  font-variant-numeric: tabular-nums;
  font-weight: 600;
}
.earning {
  color: #16a34a;
}
.text-muted {
  color: var(--g-text-4);
  font-size: 12px;
}
.hint {
  color: var(--g-text-3);
  font-size: 12px;
  line-height: 1.6;
}
.wallet-now {
  display: flex;
  gap: 24px;
  padding: 12px 16px;
  background: var(--g-surface-inset);
  border-radius: 10px;
  margin-bottom: 16px;
}
.wallet-now .lbl {
  color: var(--g-text-3);
  font-size: 12px;
  margin-right: 8px;
}
.wallet-now .val {
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.quick {
  margin-top: 8px;
  flex-wrap: wrap;
}
.mb-3 {
  margin-bottom: 12px;
}
.mt-2 {
  margin-top: 8px;
}
.mt-4 {
  margin-top: 18px;
}
.mk-section-title {
  font-weight: 600;
  margin-bottom: 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.mk-actions {
  font-weight: 400;
}
.mk-empty {
  padding: 16px;
  background: var(--g-surface-inset);
  border-radius: 10px;
  color: var(--g-text-4);
  text-align: center;
  font-size: 13px;
}
.proxy-pool-cell {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex-wrap: nowrap;
}
.proxy-count-tag {
  margin-inline-end: 0;
  cursor: pointer;
}
.proxy-assign-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
</style>
