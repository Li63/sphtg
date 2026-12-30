<!--
  MigrationImportView 「数据迁入」(仅独立部署节点)。

  把本代理托管在中心的企业客户数据,一键迁入本节点本地库:
    1. 列出中心侧本代理名下、尚未迁出的企业(勾选)
    2. 触发后:节点经联邦通道(X-Node-License)从中心拉取数据包 → 本地库重分配主键+重写外键
       + 重新加密密文 → 行数对账;成功后中心把这些企业标"已迁出"(中心侧禁登录、只读归档)
    3. 展示对账结果(逐表期望/实插)+ 警告(JSON 内嵌 id 待复核 / storage 缺失 等)

  注意:平台账号 cookies 与登录出口 IP 绑定,迁入后可能需在 AI 测评里重新登录。
-->
<template>
  <div class="migration-import page-wrap">
    <PageHeader
      eyebrow="NODE OPERATIONS"
      title="数据迁入"
      subtitle="将中心托管客户安全迁入本节点，并在完成后核对各表与文件数量"
    >
      <template #actions>
        <a-button :loading="loading" @click="loadTenants">刷新</a-button>
      </template>
    </PageHeader>

    <SectionCard featured>

      <a-alert
        type="info"
        show-icon
        class="mb-3"
        message="把你托管在中心的企业客户数据迁入本节点"
        description="勾选要迁入的企业并开始。迁入成功后,这些企业将只能在本节点登录使用(中心侧停用并只读归档)。AI 测评的平台账号可能因出口 IP 变化需要在本节点重新登录。"
      />

      <a-spin :spinning="importing" tip="正在从中心拉取并导入,请勿关闭页面…">
        <div v-if="!result">
          <a-table
            :columns="columns"
            :data-source="tenants"
            :row-key="(r: MigratableTenant) => r.id"
            :row-selection="{ selectedRowKeys, onChange: onSelectChange }"
            :pagination="false"
            :loading="loading"
            size="middle"
          >
            <template #emptyText>
              <span class="muted">暂无可迁移企业(名下企业均已迁出,或当前无企业客户)。</span>
            </template>
          </a-table>

          <div class="actions mt-3">
            <a-popconfirm
              :title="`确认把选中的 ${selectedRowKeys.length} 家企业数据迁入本节点?迁入后它们将无法在中心登录。`"
              ok-text="确认迁入"
              cancel-text="再想想"
              :disabled="selectedRowKeys.length === 0 || importing"
              @confirm="doImport"
            >
              <a-button type="primary" :disabled="selectedRowKeys.length === 0" :loading="importing">
                开始迁入{{ selectedRowKeys.length ? `(${selectedRowKeys.length})` : '' }}
              </a-button>
            </a-popconfirm>
          </div>
        </div>

        <!-- 迁入结果 -->
        <div v-else class="result">
          <a-result
            :status="result.warnings.length ? 'warning' : 'success'"
            :title="result.warnings.length ? '迁入完成(有需要复核的提示)' : '迁入完成'"
            :sub-title="`已迁入 ${result.tenants.length} 家企业;storage 文件 ${result.storage_written}/${result.storage_expected}`"
          >
            <template #extra>
              <a-button type="primary" @click="reset">返回继续迁入</a-button>
            </template>
          </a-result>

          <a-card size="small" title="逐表对账" class="mb-3">
            <a-table
              :columns="statColumns"
              :data-source="result.tables"
              :row-key="(r: TableImportStat) => r.name"
              :pagination="false"
              size="small"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'ok'">
                  <a-tag :color="record.expected === record.inserted ? 'green' : 'red'">
                    {{ record.expected === record.inserted ? '一致' : '不一致' }}
                  </a-tag>
                </template>
              </template>
            </a-table>
          </a-card>

          <a-card v-if="result.warnings.length" size="small" title="提示与待复核项">
            <ul class="warn-list">
              <li v-for="(w, i) in result.warnings" :key="i">{{ w }}</li>
            </ul>
          </a-card>
        </div>
      </a-spin>
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import {
  migrationApi,
  type ImportResult,
  type MigratableTenant,
  type TableImportStat,
} from '@/api/migration'

const columns = [
  { title: '企业', dataIndex: 'name', key: 'name' },
  { title: 'ID', dataIndex: 'id', key: 'id', width: 100 },
]
const statColumns = [
  { title: '数据表', dataIndex: 'name', key: 'name' },
  { title: '期望行数', dataIndex: 'expected', key: 'expected', width: 120 },
  { title: '实际导入', dataIndex: 'inserted', key: 'inserted', width: 120 },
  { title: '对账', key: 'ok', width: 100 },
]

const tenants = ref<MigratableTenant[]>([])
const selectedRowKeys = ref<number[]>([])
const loading = ref(false)
const importing = ref(false)
const result = ref<ImportResult | null>(null)

function errMsg(e: unknown, fallback: string) {
  return (e as { response?: { data?: { error?: string } } })?.response?.data?.error || fallback
}

async function loadTenants() {
  loading.value = true
  try {
    const { data } = await migrationApi.listTenants()
    tenants.value = data || []
    // 清掉已不在列表里的选择
    const ids = new Set(tenants.value.map((t) => t.id))
    selectedRowKeys.value = selectedRowKeys.value.filter((id) => ids.has(id))
  } catch (e) {
    message.error(errMsg(e, '加载可迁企业失败'))
  } finally {
    loading.value = false
  }
}

function onSelectChange(keys: (string | number)[]) {
  selectedRowKeys.value = keys.map((k) => Number(k))
}

async function doImport() {
  if (selectedRowKeys.value.length === 0) return
  importing.value = true
  try {
    const { data } = await migrationApi.importTenants(selectedRowKeys.value)
    result.value = data
    message.success('迁入完成')
  } catch (e) {
    message.error(errMsg(e, '迁入失败(已回滚,可重试)'))
  } finally {
    importing.value = false
  }
}

function reset() {
  result.value = null
  selectedRowKeys.value = []
  loadTenants()
}

onMounted(loadTenants)
</script>

<style scoped>
.migration-import { min-width: 0; }
.migration-import :deep(.ant-table-wrapper) { min-width: 680px; }
.mb-3 {
  margin-bottom: 12px;
}
.mt-3 {
  margin-top: 12px;
}
.muted {
  color: var(--g-text-3);
}
.actions {
  display: flex;
  justify-content: flex-end;
}
.warn-list {
  margin: 0;
  padding-left: 18px;
}
.warn-list li {
  margin-bottom: 4px;
  color: #d4690a;
  word-break: break-all;
}
@media (max-width: 700px) {
  .migration-import :deep(.ant-spin-container) { overflow-x: auto; }
  .actions { justify-content: stretch; }
  .actions :deep(.ant-btn) { width: 100%; }
}
</style>
