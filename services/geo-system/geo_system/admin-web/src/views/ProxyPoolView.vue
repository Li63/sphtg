<template>
  <div class="page-wrap">
    <PageHeader eyebrow="NETWORK OPERATIONS" title="代理池" subtitle="出站 IP 池 · 自动可用性检测 · 同平台不同账号不复用" />

    <SectionCard flush>
      <template #actions>
        <div class="flex-between" style="width: 100%">
          <a-space wrap>
            <a-input v-model:value="keyword" placeholder="IP / 地区" allow-clear style="width: 200px" @press-enter="reload" />
            <a-select v-model:value="statusFilter" allow-clear placeholder="状态" style="width: 140px">
              <a-select-option value="healthy">健康</a-select-option>
              <a-select-option value="failed">失败</a-select-option>
              <a-select-option value="expired">已过期</a-select-option>
              <a-select-option value="unknown">未检测</a-select-option>
            </a-select>
            <a-button type="primary" @click="reload">查询</a-button>
          </a-space>
          <a-space>
            <a-button :loading="checkingAll" @click="onCheckAll">批量测可用</a-button>
            <a-button type="primary" @click="importOpen = true">
              <template #icon><i class="i-mdi-plus" /></template>
              批量导入
            </a-button>
          </a-space>
        </div>
      </template>

      <div v-if="summary" class="quota-summary">
        <div class="quota-summary__item">
          <span>本周期总用量</span>
          <strong>{{ formatGb(summary.total_used_gb) }} / {{ formatGb(summary.total_quota_gb) }} GB</strong>
        </div>
        <div class="quota-summary__item">
          <span>最高使用率</span>
          <strong>{{ summary.highest_proxy_ip ? `${formatPercent(summary.highest_usage_ratio)} · ${summary.highest_proxy_ip}` : '暂无快照' }}</strong>
        </div>
        <div class="quota-summary__item">
          <span>已达保护阈值</span>
          <strong>{{ summary.blocked_count }} 个 IP</strong>
        </div>
        <div class="quota-summary__item">
          <span>未录入/过期</span>
          <strong>{{ summary.unknown_count }} 个 IP</strong>
        </div>
      </div>

      <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="id"
        :pagination="{ current: page, pageSize, total, onChange: (p: number) => { page = p; reload() } }">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'addr'">
            <code>{{ record.ip }}:{{ record.port }}</code>
            <div v-if="record.username" class="text-xs text-gray-400">{{ record.username }}</div>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
            <div v-if="record.last_check_latency_ms" class="text-xs text-gray-400">
              {{ record.last_check_latency_ms }}ms
            </div>
          </template>
          <template v-else-if="column.key === 'expires'">
            <div>
              <span v-if="record.expires_at" :class="isExpired(record.expires_at) ? 'text-danger' : ''">
                {{ formatDateTime(record.expires_at) }}
              </span>
              <a-tag v-else>永久</a-tag>
            </div>
            <a-button type="link" size="small" style="padding: 0; height: auto" @click="openExpiry(record)">
              改有效期
            </a-button>
          </template>
          <template v-else-if="column.key === 'quota'">
            <template v-if="record.quota && record.quota.state !== 'unknown'">
              <a-progress :percent="usagePercent(record)" :status="progressStatus(record)" size="small" :show-info="false" />
              <div class="text-xs">{{ formatGb(record.quota.used_gb) }} / {{ formatGb(record.quota.quota_gb) }} GB</div>
              <div v-if="record.quota.period_start" class="text-xs text-gray-400">
                {{ record.quota.period_start }}<span v-if="record.quota.period_end"> ~ {{ record.quota.period_end }}</span>
              </div>
              <a-tag :color="quotaStateColor(record.quota.state)"
                     :title="record.quota.state === 'stale' ? '快照超过 24 小时或不在当前计费周期，请重新录入' : undefined">
                {{ quotaStateLabel(record.quota.state) }}
              </a-tag>
            </template>
            <a-tag v-else color="default">未录入</a-tag>
          </template>
          <template v-else-if="column.key === 'assigned_agents'">
            <a-tag v-if="(record.assigned_agent_count || 0) > 0" color="blue">
              {{ record.assigned_agent_count }} 个代理
            </a-tag>
            <span v-else class="text-gray-400">未分配</span>
          </template>
          <template v-else-if="column.key === 'bindings'">
            <div>
              <a-button v-if="(record.binding_count || 0) > 0" type="link" size="small" style="padding: 0; height: auto"
                        @click="openBindings(record)">
                {{ record.binding_count }} 条（查看）
              </a-button>
              <span v-else>0</span>
            </div>
            <div v-if="record.last_assigned_at" class="text-xs text-gray-400">{{ formatDateTime(record.last_assigned_at) }}</div>
          </template>
          <template v-else-if="column.key === 'enabled'">
            <a-switch :checked="record.enabled === 1" @change="(c: boolean) => onToggle(record, c)" />
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space :size="4" wrap>
              <a-button type="link" size="small" @click="openBindings(record)">查看绑定</a-button>
              <a-button type="link" size="small" :disabled="(record.binding_count || 0) === 0" @click="openMigrate(record)">迁移绑定</a-button>
              <a-button type="link" size="small" @click="openUsage(record)">录入用量</a-button>
              <a-button type="link" size="small" :loading="record.__checking" @click="onCheck(record)">测可用</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal v-model:open="usageOpen" title="录入供应商本周期用量"
             :confirm-loading="usageSaving" @ok="saveUsage">
      <a-alert type="info" show-icon class="mb-3"
               message="请输入供应商后台显示的十进制 GB 数值"
               description="系统只用它做新绑定的流量均衡和阈值保护，不会迁移已有账号绑定。" />
      <a-form layout="vertical">
        <a-form-item label="代理 IP">
          <span>{{ usageProxy?.ip || '-' }}</span>
        </a-form-item>
        <a-form-item label="计费周期开始" required>
          <a-input v-model:value="usageForm.period_start" placeholder="YYYY-MM-DD" />
        </a-form-item>
        <a-form-item label="计费周期结束">
          <a-input v-model:value="usageForm.period_end" placeholder="YYYY-MM-DD（可选）" />
        </a-form-item>
        <a-form-item label="套餐总量（GB）" required>
          <a-input-number v-model:value="usageForm.quota_gb" :min="0.0001" :precision="4" style="width: 100%" />
        </a-form-item>
        <a-form-item label="已用（GB）" required>
          <a-input-number v-model:value="usageForm.used_gb" :min="0" :precision="4" style="width: 100%" />
        </a-form-item>
        <a-form-item label="备注">
          <a-textarea v-model:value="usageForm.note" :rows="2" :maxlength="500" />
        </a-form-item>
      </a-form>
    </a-modal>

    <a-modal v-model:open="expiryOpen" title="修改代理有效期"
             :confirm-loading="expirySaving" @ok="saveExpiry">
      <a-alert type="info" show-icon class="mb-3"
               message="修改有效期不会影响现有企业和账号绑定"
               description="若原状态为已过期，延期后状态会重置为未检测，点击“测可用”或等待自动巡检即可恢复健康。" />
      <a-form layout="vertical">
        <a-form-item label="代理 IP">
          <code>{{ expiryProxy?.ip || '-' }}</code>
          <span v-if="expiryProxy?.location" class="text-gray-400"> · {{ expiryProxy.location }}</span>
        </a-form-item>
        <a-form-item label="有效期类型">
          <a-radio-group v-model:value="expiryForm.permanent">
            <a-radio :value="false">指定到期时间</a-radio>
            <a-radio :value="true">永久有效</a-radio>
          </a-radio-group>
        </a-form-item>
        <template v-if="!expiryForm.permanent">
          <a-form-item label="到期日期（YYYY-MM-DD 或 YYYY-MM-DD HH:MM:SS）" required>
            <a-input v-model:value="expiryForm.expires_at" placeholder="例如：2027-01-31" />
          </a-form-item>
          <a-form-item label="快捷续期（基于当前到期日或今天顺延）">
            <a-space wrap>
              <a-button size="small" @click="extendExpiryDays(30)">+30 天</a-button>
              <a-button size="small" @click="extendExpiryDays(90)">+90 天</a-button>
              <a-button size="small" @click="extendExpiryDays(180)">+180 天</a-button>
              <a-button size="small" @click="extendExpiryDays(365)">+1 年</a-button>
            </a-space>
          </a-form-item>
        </template>
      </a-form>
    </a-modal>

    <a-modal v-model:open="importOpen" title="批量导入代理"
             :confirm-loading="importing" @ok="doImport" width="640px">
      <a-alert
        type="info"
        show-icon
        message="格式:每行一条 ip|port|user|password|expire,后跟可选的地区行"
        :description="`示例:\n150.223.195.216|31000|p4926|88845|2026-05-08\n内蒙古呼和浩特`"
        class="mb-3"
      />
      <a-textarea v-model:value="importText" :rows="14" placeholder="粘贴代理列表,一行一条" />
      <div v-if="importResult" class="mt-2 text-sm">
        新增 <b>{{ importResult.created }}</b> 条 · 跳过 <b>{{ importResult.skipped }}</b> 条
        <span v-if="importResult.errors?.length" class="text-danger">
          · {{ importResult.errors.length }} 行解析失败
        </span>
      </div>
    </a-modal>

    <a-drawer
      v-model:open="bindingsOpen"
      :title="`IP 绑定明细 · ${bindingsProxy?.ip || ''}`"
      width="880px"
      destroy-on-close
    >
      <template #extra>
        <a-space>
          <a-button size="small" :loading="bindingsLoading" @click="loadBindings">刷新</a-button>
          <a-button
            v-if="bindingsProxy"
            type="primary"
            size="small"
            :disabled="(bindingsData?.total || 0) === 0"
            @click="openMigrateFromBindings"
          >
            迁移绑定
          </a-button>
        </a-space>
      </template>

      <div v-if="bindingsData" class="binding-summary mb-3">
        <div class="binding-summary__item">
          <span>总绑定数</span>
          <strong>{{ bindingsData.total }}</strong>
        </div>
        <div class="binding-summary__item">
          <span>企业固定出口</span>
          <strong>{{ bindingsData.tenant_fixed_count }}</strong>
        </div>
        <div class="binding-summary__item">
          <span>企业共享出口</span>
          <strong>{{ bindingsData.tenant_shared_count }}</strong>
        </div>
        <div class="binding-summary__item">
          <span>平台账号</span>
          <strong>{{ bindingsData.account_count }}</strong>
        </div>
        <div class="binding-summary__item">
          <span>发布运行中</span>
          <strong :class="runningBindingsCount > 0 ? 'text-warning' : ''">{{ runningBindingsCount }}</strong>
        </div>
      </div>

      <div class="mb-3">
        <a-space wrap>
          <a-select v-model:value="bindingTypeFilter" style="width: 160px">
            <a-select-option value="all">全部类型</a-select-option>
            <a-select-option value="tenant_fixed">企业固定出口</a-select-option>
            <a-select-option value="tenant_shared">企业共享出口</a-select-option>
            <a-select-option value="account">平台账号</a-select-option>
          </a-select>
          <a-input
            v-model:value="bindingKeyword"
            placeholder="搜索企业名 / 账号名 / 平台"
            allow-clear
            style="width: 240px"
          />
        </a-space>
      </div>

      <a-table
        :columns="bindingColumns"
        :data-source="filteredBindings"
        :loading="bindingsLoading"
        row-key="assignment_id"
        size="small"
        :pagination="{ pageSize: 20, showTotal: (t: number) => `共 ${t} 条` }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'binding_type'">
            <a-tag :color="bindingTypeColor(record.binding_type)">{{ bindingTypeLabel(record.binding_type) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'tenant'">
            <a-tag v-if="record.is_public_pool" color="purple">公共池</a-tag>
            <template v-else>
              <div>{{ record.tenant_name || '-' }}</div>
              <div v-if="record.tenant_id" class="text-xs text-gray-400">企业 #{{ record.tenant_id }}</div>
            </template>
          </template>
          <template v-else-if="column.key === 'platform'">
            <span>{{ platformLabel(record.platform_code) }}</span>
            <div v-if="record.platform_code && record.platform_code !== '*tenant*' && record.platform_code !== '*tenant-shared*'" class="text-xs text-gray-400">
              {{ record.platform_code }}
            </div>
          </template>
          <template v-else-if="column.key === 'account'">
            <template v-if="record.binding_type === 'account'">
              <div>{{ record.account_name || `账号 #${record.account_id}` }}</div>
              <div class="text-xs text-gray-400">ID: {{ record.account_id }}</div>
            </template>
            <span v-else class="text-gray-400">-</span>
          </template>
          <template v-else-if="column.key === 'runtime'">
            <a-tag v-if="record.publish_running" color="orange">发布中（迁移将跳过）</a-tag>
            <a-tag v-else color="green">空闲</a-tag>
          </template>
          <template v-else-if="column.key === 'assigned_at'">
            {{ record.assigned_at ? formatDateTime(record.assigned_at) : '-' }}
          </template>
        </template>
      </a-table>
    </a-drawer>

    <a-modal
      v-model:open="migrateOpen"
      :title="`迁移代理绑定 · ${migrateProxy?.ip || ''}`"
      width="820px"
      :footer="null"
      destroy-on-close
    >
      <a-alert
        type="info"
        show-icon
        class="mb-3"
        message="同一企业的绑定会整体迁往同一个目标 IP，不会拆散；正在执行发布的任务会自动跳过。"
        description="均衡迁移默认按全池平均水位拉平每个 IP 的绑定数，并优先拆散源 IP 同平台重复账号、避开目标 IP 同平台冲突。"
      />

      <a-form layout="vertical" class="mb-3">
        <a-row :gutter="16">
          <a-col :span="12">
            <a-form-item label="源代理">
              <div>
                <code>{{ migrateProxy?.ip }}</code>
                <span v-if="migrateProxy?.location" class="text-gray-400"> · {{ migrateProxy.location }}</span>
                <span class="text-gray-400"> · 当前绑定 {{ migrateProxy?.binding_count || 0 }} 条</span>
              </div>
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="迁移模式">
              <a-radio-group v-model:value="migrateForm.mode" @change="resetMigratePreview">
                <a-radio-button value="drain">腾空全部</a-radio-button>
                <a-radio-button value="rebalance">均衡迁移</a-radio-button>
              </a-radio-group>
            </a-form-item>
          </a-col>
        </a-row>

        <a-row :gutter="16">
          <a-col v-if="migrateForm.mode === 'rebalance'" :span="10">
            <a-form-item label="迁移条数上限（留空按平均水位自动计算）">
              <a-input-number
                v-model:value="migrateForm.limit"
                :min="1"
                :max="migrateProxy?.binding_count || 9999"
                :precision="0"
                placeholder="自动均衡"
                style="width: 100%"
                @change="resetMigratePreview"
              />
            </a-form-item>
          </a-col>
          <a-col :span="migrateForm.mode === 'rebalance' ? 14 : 24">
            <a-form-item label="指定目标 IP（可选，留空自动选无同平台冲突且最空闲的健康 IP）">
              <a-select
                v-model:value="migrateForm.target_proxy_ids"
                mode="multiple"
                allow-clear
                show-search
                :filter-option="filterTargetOption"
                :loading="targetOptionsLoading"
                placeholder="默认自动分配给全部健康可用 IP"
                style="width: 100%"
                @change="resetMigratePreview"
              >
                <a-select-option
                  v-for="p in targetProxyOptions"
                  :key="p.id"
                  :value="p.id"
                  :label="`${p.ip} ${p.location || ''}`"
                >
                  {{ p.ip }} <span v-if="p.location">({{ p.location }})</span> · 当前 {{ p.binding_count || 0 }} 条
                </a-select-option>
              </a-select>
            </a-form-item>
          </a-col>
        </a-row>

        <a-form-item style="margin-bottom: 8px">
          <a-checkbox v-model:checked="migrateForm.disable_source" @change="resetMigratePreview">
            全部清空后自动停用源 IP（仅在执行后剩余绑定数为 0 时生效）
          </a-checkbox>
        </a-form-item>
      </a-form>

      <div class="flex-between mb-3">
        <a-space>
          <a-button type="primary" :loading="migratePreviewLoading" @click="doPreviewMigrate">
            生成预览
          </a-button>
          <a-button
            type="primary"
            danger
            :disabled="!migratePreview || migratePreview.planned_count === 0"
            :loading="migrateExecuting"
            @click="doExecuteMigrate"
          >
            确认执行迁移
          </a-button>
        </a-space>
        <span v-if="!migratePreview" class="text-xs text-gray-400">请先点击「生成预览」确认迁移方案</span>
      </div>

      <template v-if="migratePreview">
        <div class="binding-summary mb-3">
          <div class="binding-summary__item">
            <span>源 IP 当前</span>
            <strong>{{ migratePreview.total_bindings }}</strong>
          </div>
          <div class="binding-summary__item">
            <span>计划迁移</span>
            <strong class="text-primary">{{ migratePreview.planned_count }}</strong>
          </div>
          <div class="binding-summary__item">
            <span>安全跳过</span>
            <strong :class="migratePreview.skipped_count > 0 ? 'text-warning' : ''">{{ migratePreview.skipped_count }}</strong>
          </div>
          <div class="binding-summary__item">
            <span>预计剩余</span>
            <strong>{{ migratePreview.remaining_count }}</strong>
          </div>
        </div>

        <a-alert
          v-if="migrateConflictCount > 0"
          type="warning"
          show-icon
          class="mb-3"
          :message="`有 ${migrateConflictCount} 条迁移因可用 IP 数量有限存在同平台冲突，已在明细中标黄提示。`"
        />

        <a-alert
          v-if="migrateForm.disable_source && migratePreview.remaining_count > 0"
          type="warning"
          show-icon
          class="mb-3"
          :message="`源 IP 迁移后仍将剩余 ${migratePreview.remaining_count} 条绑定，执行时不会自动停用源 IP。`"
        />

        <a-tabs v-model:activeKey="migrateTab" size="small">
          <a-tab-pane key="targets" :tab="`目标 IP 负载对比 (${migratePreview.targets.length})`">
            <a-table
              :columns="migrateTargetColumns"
              :data-source="migratePreview.targets"
              row-key="id"
              size="small"
              :pagination="false"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'ip'">
                  <code>{{ record.ip }}</code>
                  <span v-if="record.location" class="text-xs text-gray-400"> · {{ record.location }}</span>
                </template>
                <template v-else-if="column.key === 'added'">
                  <a-tag v-if="record.added_count > 0" color="blue">+{{ record.added_count }}</a-tag>
                  <span v-else class="text-gray-400">0</span>
                </template>
              </template>
            </a-table>
          </a-tab-pane>

          <a-tab-pane key="items" :tab="`计划迁移明细 (${migratePreview.items.length})`">
            <a-table
              :columns="migrateItemColumns"
              :data-source="migratePreview.items"
              row-key="assignment_id"
              size="small"
              :pagination="{ pageSize: 10 }"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'group_kind'">
                  <a-tag :color="record.group_kind === 'tenant' ? 'blue' : 'default'">
                    {{ record.group_kind === 'tenant' ? '整企业' : '单账号' }}
                  </a-tag>
                </template>
                <template v-else-if="column.key === 'platform'">
                  {{ platformLabel(record.platform_code) }}
                </template>
                <template v-else-if="column.key === 'account'">
                  {{ record.account_name || `#${record.account_id}` }}
                </template>
                <template v-else-if="column.key === 'target'">
                  <code>{{ record.target_proxy_ip }}</code>
                </template>
                <template v-else-if="column.key === 'conflict'">
                  <a-tag v-if="record.same_platform_conflict" color="gold">同平台冲突</a-tag>
                  <a-tag v-else color="green">无冲突</a-tag>
                </template>
              </template>
            </a-table>
          </a-tab-pane>

          <a-tab-pane key="skipped" :tab="`跳过明细 (${migratePreview.skipped.length})`">
            <a-table
              :columns="migrateSkippedColumns"
              :data-source="migratePreview.skipped"
              row-key="assignment_id"
              size="small"
              :pagination="{ pageSize: 10 }"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'group_kind'">
                  <a-tag :color="record.group_kind === 'tenant' ? 'blue' : 'default'">
                    {{ record.group_kind === 'tenant' ? '整企业' : '单账号' }}
                  </a-tag>
                </template>
                <template v-else-if="column.key === 'platform'">
                  {{ platformLabel(record.platform_code) }}
                </template>
                <template v-else-if="column.key === 'account'">
                  {{ record.account_name || `#${record.account_id}` }}
                </template>
                <template v-else-if="column.key === 'reason'">
                  <a-tag color="orange">{{ skipReasonLabel(record.reason) }}</a-tag>
                </template>
              </template>
            </a-table>
          </a-tab-pane>
        </a-tabs>
      </template>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import {
  proxiesApi,
  type Proxy,
  type ProxyBindingType,
  type ProxyBindingsResult,
  type ProxyMigrateMode,
  type ProxyMigrateResult,
  type ProxyQuota,
  type ProxySummary,
} from '@/api/proxies'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import { formatDateTime } from '@/utils/dateTime'

type Row = Proxy & { __checking?: boolean }
const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 70 },
  { title: '地址', key: 'addr', width: 230 },
  { title: '协议', dataIndex: 'protocol', key: 'protocol', width: 75 },
  { title: '地区', dataIndex: 'location', key: 'location' },
  { title: '状态', key: 'status', width: 120 },
  { title: '到期', key: 'expires', width: 170 },
  {
    title: '本周期用量',
    key: 'quota',
    width: 175,
    sorter: (a: Row, b: Row) => usageSortValue(a) - usageSortValue(b),
    sortDirections: ['ascend', 'descend'],
  },
  { title: '分配代理商', key: 'assigned_agents', width: 110 },
  { title: '绑定数/最近分配', key: 'bindings', width: 155 },
  { title: '启用', key: 'enabled', width: 75 },
  { title: '操作', key: 'actions', width: 320 },
]

const bindingColumns = [
  { title: '绑定类型', key: 'binding_type', width: 125 },
  { title: '所属企业', key: 'tenant', width: 170 },
  { title: '平台', key: 'platform', width: 130 },
  { title: '账号', key: 'account', width: 165 },
  { title: '运行状态', key: 'runtime', width: 145 },
  { title: '绑定时间', key: 'assigned_at', width: 155 },
  { title: '备注', dataIndex: 'note', key: 'note', ellipsis: true },
]

const migrateTargetColumns = [
  { title: '目标 IP', key: 'ip' },
  { title: '迁移前', dataIndex: 'before_count', key: 'before_count', width: 90 },
  { title: '本次迁入', key: 'added', width: 100 },
  { title: '迁移后', dataIndex: 'after_count', key: 'after_count', width: 90 },
]

const migrateItemColumns = [
  { title: '分组', key: 'group_kind', width: 85 },
  { title: '平台', key: 'platform', width: 130 },
  { title: '企业 / 账号', key: 'account' },
  { title: '目标 IP', key: 'target', width: 160 },
  { title: '同平台冲突', key: 'conflict', width: 110 },
]

const migrateSkippedColumns = [
  { title: '分组', key: 'group_kind', width: 85 },
  { title: '平台', key: 'platform', width: 130 },
  { title: '企业 / 账号', key: 'account' },
  { title: '跳过原因', key: 'reason', width: 150 },
]

function statusColor(s: string) {
  switch (s) {
    case 'healthy': return 'green'
    case 'failed': return 'red'
    case 'expired': return 'orange'
    default: return 'default'
  }
}
function statusLabel(s: string) {
  return ({ healthy: '健康', failed: '失败', expired: '已过期', unknown: '未检测' } as Record<string, string>)[s] || s
}
function isExpired(s: string) {
  return new Date(s).getTime() < Date.now()
}
function formatGb(v?: number) {
  return Number(v || 0).toFixed(2)
}
function formatPercent(v?: number) {
  return `${(Number(v || 0) * 100).toFixed(1)}%`
}
function usagePercent(r: Row) {
  return Math.min(100, Math.max(0, Number(r.quota?.usage_ratio || 0) * 100))
}
function usageSortValue(r: Row) {
  const state = r.quota?.state
  return !r.quota || state === 'unknown' || state === 'stale'
    ? Number.POSITIVE_INFINITY
    : Number(r.quota.usage_ratio || 0)
}
function progressStatus(r: Row) {
  const state = r.quota?.state
  return state === 'blocked' ? 'exception' : state === 'warning' || state === 'deprioritized' ? 'active' : 'normal'
}
function quotaStateColor(state?: ProxyQuota['state']) {
  return ({ normal: 'green', warning: 'gold', deprioritized: 'orange', blocked: 'red', stale: 'blue', unknown: 'default' } as Record<string, string>)[state || 'unknown']
}
function quotaStateLabel(state?: ProxyQuota['state']) {
  return ({ normal: '正常', warning: '预警', deprioritized: '降权', blocked: '不接新绑定', stale: '数据过期', unknown: '未录入' } as Record<string, string>)[state || 'unknown']
}

const rows = ref<Row[]>([])
const summary = ref<ProxySummary | null>(null)
const total = ref(0)
const page = ref(1)
const pageSize = ref(30)
const keyword = ref('')
const statusFilter = ref<string | undefined>()
const loading = ref(false)

async function reload() {
  loading.value = true
  try {
    const { data } = await proxiesApi.list({
      keyword: keyword.value || undefined,
      status: statusFilter.value,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = (data.items || []).map((r) => ({ ...r, __checking: false }))
    total.value = data.total
    summary.value = data.summary || null
  } finally {
    loading.value = false
  }
}

async function onCheck(r: Row) {
  r.__checking = true
  try {
    const { data } = await proxiesApi.check(r.id)
    Object.assign(r, data, { __checking: false })
    message.success(`${data.status === 'healthy' ? '健康' : '不可用'} (${data.last_check_latency_ms}ms)`)
  } finally {
    r.__checking = false
  }
}

const checkingAll = ref(false)
async function onCheckAll() {
  checkingAll.value = true
  try {
    for (const r of rows.value) {
      try { await onCheck(r) } catch { /* 单个失败不影响其他 */ }
    }
    message.success('批量检测完成')
  } finally {
    checkingAll.value = false
  }
}

async function onToggle(r: Row, checked: boolean) {
  await proxiesApi.setEnabled(r.id, checked ? 1 : 0)
  r.enabled = checked ? 1 : 0
}
async function onDelete(r: Row) {
  await proxiesApi.remove(r.id)
  message.success('已删除')
  reload()
}

const usageOpen = ref(false)
const usageSaving = ref(false)
const usageProxy = ref<Row | null>(null)
const usageForm = reactive({
  period_start: '',
  period_end: '',
  quota_gb: 10,
  used_gb: 0,
  note: '',
})

function dateOnly(d: Date) {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}
function monthEnd(d: Date) {
  return dateOnly(new Date(d.getFullYear(), d.getMonth() + 1, 0))
}
function openUsage(r: Row) {
  const now = new Date()
  usageProxy.value = r
  usageForm.period_start = r.quota?.period_start || dateOnly(new Date(now.getFullYear(), now.getMonth(), 1))
  usageForm.period_end = r.quota?.period_end || monthEnd(now)
  usageForm.quota_gb = r.quota?.quota_gb || 10
  usageForm.used_gb = r.quota?.used_gb || 0
  usageForm.note = ''
  usageOpen.value = true
}
async function saveUsage() {
  if (!usageProxy.value || !usageForm.period_start.trim()) {
    message.warning('请填写计费周期开始日期')
    return
  }
  if (usageForm.quota_gb <= 0 || usageForm.used_gb < 0) {
    message.warning('套餐总量必须大于 0，已用量不能为负数')
    return
  }
  usageSaving.value = true
  try {
    await proxiesApi.setUsage(usageProxy.value.id, {
      period_start: usageForm.period_start.trim(),
      period_end: usageForm.period_end.trim() || undefined,
      quota_gb: Number(usageForm.quota_gb),
      used_gb: Number(usageForm.used_gb),
      note: usageForm.note.trim() || undefined,
    })
    usageOpen.value = false
    message.success('代理用量已保存')
    await reload()
  } finally {
    usageSaving.value = false
  }
}

const expiryOpen = ref(false)
const expirySaving = ref(false)
const expiryProxy = ref<Row | null>(null)
const expiryForm = reactive({
  permanent: false,
  expires_at: '',
})

function openExpiry(r: Row) {
  expiryProxy.value = r
  if (!r.expires_at) {
    expiryForm.permanent = true
    expiryForm.expires_at = ''
  } else {
    expiryForm.permanent = false
    const d = new Date(r.expires_at)
    expiryForm.expires_at = Number.isNaN(d.getTime()) ? r.expires_at.slice(0, 10) : dateOnly(d)
  }
  expiryOpen.value = true
}

function extendExpiryDays(days: number) {
  let base = new Date()
  if (expiryForm.expires_at.trim()) {
    const parsed = new Date(expiryForm.expires_at.trim().replace(' ', 'T'))
    if (!Number.isNaN(parsed.getTime()) && parsed.getTime() > base.getTime()) {
      base = parsed
    }
  }
  const next = new Date(base.getTime() + days * 24 * 60 * 60 * 1000)
  expiryForm.permanent = false
  expiryForm.expires_at = dateOnly(next)
}

async function saveExpiry() {
  if (!expiryProxy.value) return
  const payload = expiryForm.permanent ? null : expiryForm.expires_at.trim()
  if (!expiryForm.permanent && !payload) {
    message.warning('请填写到期日期，或选择永久有效')
    return
  }
  expirySaving.value = true
  try {
    await proxiesApi.updateExpiry(expiryProxy.value.id, payload)
    expiryOpen.value = false
    message.success(expiryForm.permanent ? '已设为永久有效' : '代理有效期已更新')
    await reload()
  } finally {
    expirySaving.value = false
  }
}

const importOpen = ref(false)
const importing = ref(false)
const importText = ref('')
const importResult = ref<{ created: number; skipped: number; errors: string[] } | null>(null)
async function doImport() {
  if (!importText.value.trim()) {
    message.warning('请粘贴代理内容')
    return
  }
  importing.value = true
  try {
    const { data } = await proxiesApi.importLines(importText.value)
    importResult.value = data
    if (data.errors?.length) {
      message.warning(`${data.errors.length} 条解析失败,详见控制台`)
      console.warn('proxy import errors', data.errors)
    } else {
      message.success(`已导入 ${data.created} 条,跳过 ${data.skipped} 条`)
    }
    reload()
  } finally {
    importing.value = false
  }
}

function bindingTypeColor(t: ProxyBindingType) {
  return ({ tenant_fixed: 'blue', tenant_shared: 'cyan', account: 'default' } as Record<string, string>)[t] || 'default'
}
function bindingTypeLabel(t: ProxyBindingType) {
  return ({ tenant_fixed: '企业固定出口', tenant_shared: '企业共享出口', account: '平台账号' } as Record<string, string>)[t] || t
}
function platformLabel(code: string) {
  const map: Record<string, string> = {
    '*tenant*': '企业固定出口',
    '*tenant-shared*': '企业共享出口',
    baijiahao: '百家号',
    toutiao: '头条号',
    sohu: '搜狐号',
    zhihu: '知乎',
    netease: '网易号',
    qq: '企鹅号',
    weibo: '微博',
    xiaohongshu: '小红书',
    douyin: '抖音',
    douyin_article: '抖音图文/文章',
    wechat_mp: '微信公众号',
    taojianghu: '淘江湖',
    tonghuashun: '同花顺',
    doubao: '豆包',
    deepseek: 'DeepSeek',
    kimi: 'Kimi',
    yuanbao: '腾讯元宝',
    qianwen: '通义千问',
    wenxin: '文心一言',
  }
  return map[code] || code
}
function skipReasonLabel(reason: string) {
  const map: Record<string, string> = {
    publish_running: '正在发布任务',
    no_eligible_target: '无可用目标 IP',
  }
  return map[reason] || reason
}

const bindingsOpen = ref(false)
const bindingsLoading = ref(false)
const bindingsProxy = ref<Row | null>(null)
const bindingsData = ref<ProxyBindingsResult | null>(null)
const bindingTypeFilter = ref<'all' | ProxyBindingType>('all')
const bindingKeyword = ref('')

const runningBindingsCount = computed(() =>
  (bindingsData.value?.items || []).filter((item) => item.publish_running).length,
)

const filteredBindings = computed(() => {
  const items = bindingsData.value?.items || []
  const kw = bindingKeyword.value.trim().toLowerCase()
  return items.filter((item) => {
    if (bindingTypeFilter.value !== 'all' && item.binding_type !== bindingTypeFilter.value) {
      return false
    }
    if (!kw) return true
    return [
      item.tenant_name,
      item.account_name,
      item.platform_code,
      platformLabel(item.platform_code),
      item.note,
      String(item.tenant_id || ''),
      String(item.account_id || ''),
    ].some((v) => (v || '').toLowerCase().includes(kw))
  })
})

async function loadBindings() {
  if (!bindingsProxy.value) return
  bindingsLoading.value = true
  try {
    const { data } = await proxiesApi.listBindings(bindingsProxy.value.id)
    bindingsData.value = data
  } finally {
    bindingsLoading.value = false
  }
}

async function openBindings(r: Row) {
  bindingsProxy.value = r
  bindingsData.value = null
  bindingTypeFilter.value = 'all'
  bindingKeyword.value = ''
  bindingsOpen.value = true
  await loadBindings()
}

function openMigrateFromBindings() {
  if (!bindingsProxy.value) return
  const target = rows.value.find((item) => item.id === bindingsProxy.value?.id) || bindingsProxy.value
  openMigrate(target)
}

const migrateOpen = ref(false)
const migrateProxy = ref<Row | null>(null)
const migrateForm = reactive<{
  mode: ProxyMigrateMode
  limit: number | null
  target_proxy_ids: number[]
  disable_source: boolean
}>({
  mode: 'drain',
  limit: null,
  target_proxy_ids: [],
  disable_source: false,
})
const targetProxyOptions = ref<Proxy[]>([])
const targetOptionsLoading = ref(false)
const migratePreview = ref<ProxyMigrateResult | null>(null)
const migratePreviewLoading = ref(false)
const migrateExecuting = ref(false)
const migrateTab = ref<'targets' | 'items' | 'skipped'>('targets')

const migrateConflictCount = computed(() =>
  (migratePreview.value?.items || []).filter((item) => item.same_platform_conflict).length,
)

function resetMigratePreview() {
  migratePreview.value = null
}

function filterTargetOption(input: string, option: { label?: string }) {
  return (option.label || '').toLowerCase().includes(input.trim().toLowerCase())
}

async function loadTargetOptions(sourceId: number) {
  targetOptionsLoading.value = true
  try {
    const { data } = await proxiesApi.list({ status: 'healthy', page: 1, page_size: 200 })
    targetProxyOptions.value = (data.items || []).filter((p) => p.id !== sourceId && p.enabled === 1)
  } finally {
    targetOptionsLoading.value = false
  }
}

function openMigrate(r: Row) {
  migrateProxy.value = r
  migrateForm.mode = 'drain'
  migrateForm.limit = null
  migrateForm.target_proxy_ids = []
  migrateForm.disable_source = false
  migratePreview.value = null
  migrateTab.value = 'targets'
  migrateOpen.value = true
  loadTargetOptions(r.id)
}

function buildMigratePayload() {
  return {
    mode: migrateForm.mode,
    limit: migrateForm.mode === 'rebalance' && migrateForm.limit && migrateForm.limit > 0
      ? Number(migrateForm.limit)
      : undefined,
    target_proxy_ids: migrateForm.target_proxy_ids.length > 0 ? migrateForm.target_proxy_ids : undefined,
    disable_source: migrateForm.disable_source,
  }
}

async function doPreviewMigrate() {
  if (!migrateProxy.value) return
  migratePreviewLoading.value = true
  try {
    const { data } = await proxiesApi.previewMigrate(migrateProxy.value.id, buildMigratePayload())
    migratePreview.value = data
    if (data.planned_count === 0 && data.skipped_count > 0) {
      migrateTab.value = 'skipped'
    } else {
      migrateTab.value = 'targets'
    }
  } finally {
    migratePreviewLoading.value = false
  }
}

async function doExecuteMigrate() {
  if (!migrateProxy.value || !migratePreview.value || migratePreview.value.planned_count === 0) return
  migrateExecuting.value = true
  try {
    const { data } = await proxiesApi.migrate(migrateProxy.value.id, buildMigratePayload())
    const disabledTip = data.source_disabled ? '，源 IP 已自动停用' : ''
    message.success(`迁移完成：已迁移 ${data.migrated_count} 条，跳过 ${data.skipped_count} 条，剩余 ${data.remaining_count} 条${disabledTip}`)
    migrateOpen.value = false
    await reload()
    if (bindingsOpen.value && bindingsProxy.value?.id === migrateProxy.value.id) {
      await loadBindings()
    }
  } finally {
    migrateExecuting.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.text-danger { color: var(--g-danger); }
.text-warning { color: #d97706; }
.text-primary { color: #1677ff; }
.binding-summary {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 10px;
  padding: 12px 14px;
  border: 1px solid var(--g-border, #e5e7eb);
  border-radius: 8px;
  background: var(--g-surface-soft, #fafafa);
}
.binding-summary__item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  color: var(--g-text-secondary, #6b7280);
  font-size: 12px;
}
.binding-summary__item strong {
  color: var(--g-text, #111827);
  font-size: 16px;
}
.quota-summary {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
  padding: 14px 16px;
  margin-bottom: 14px;
  border: 1px solid var(--g-border, #e5e7eb);
  border-radius: 10px;
  background: var(--g-surface-soft, #fafafa);
}
.quota-summary__item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  color: var(--g-text-secondary, #6b7280);
  font-size: 12px;
}
.quota-summary__item strong {
  color: var(--g-text, #111827);
  font-size: 15px;
}
@media (max-width: 960px) {
  .quota-summary { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
