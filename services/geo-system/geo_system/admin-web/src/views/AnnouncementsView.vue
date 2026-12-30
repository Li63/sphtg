<template>
  <div class="page-wrap">
    <PageHeader v-if="!embedded" eyebrow="CONTENT OPERATIONS" :title="pageTitle" :subtitle="pageSubtitle" />

    <!-- 节点侧:来自中心超管的公告(node_agents 受众,经联邦只读拉取);仅普通通知场景展示 -->
    <SectionCard v-if="category === 'notice' && srv.isNode && centralRows.length" class="central-card">
      <template #title>来自中心的公告</template>
      <a-list :data-source="centralRows" size="small" item-layout="vertical">
        <template #renderItem="{ item }">
          <a-list-item>
            <a-list-item-meta>
              <template #title>
                <a-tag :color="levelColor(item.level)">{{ levelLabel(item.level) }}</a-tag>
                <strong class="ml">{{ item.title }}</strong>
              </template>
              <template #description>
                <div class="central-body">{{ item.content }}</div>
              </template>
            </a-list-item-meta>
          </a-list-item>
        </template>
      </a-list>
    </SectionCard>

    <SectionCard>
      <FilterToolbar>
        <a-space wrap>
          <template v-if="!srv.isNode">
            <span class="text-xs">受众</span>
            <a-select v-model:value="filterAudience" style="width: 200px" allow-clear placeholder="全部受众" @change="reload">
              <a-select-option v-for="o in audienceOptions" :key="o.value" :value="o.value">{{ o.label }}</a-select-option>
            </a-select>
          </template>
          <a-button type="primary" @click="openCreate">{{ isBiz ? '新建内容' : '新建公告' }}</a-button>
        </a-space>
      </FilterToolbar>

      <!-- 批量操作条:有勾选时显示 -->
      <div v-if="selectedRowKeys.length > 0" class="batch-bar">
        <span class="mr">已选 <strong>{{ selectedRowKeys.length }}</strong> 项</span>
        <a-space wrap>
          <a-button size="small" :loading="batching" @click="batchStatus(1)">批量上架</a-button>
          <a-button size="small" :loading="batching" @click="batchStatus(0)">批量下架</a-button>
          <a-button size="small" :loading="batching" @click="batchPinned(1)">批量置顶</a-button>
          <a-button size="small" :loading="batching" @click="batchPinned(0)">取消置顶</a-button>
          <a-popconfirm title="确认批量删除已选公告?删除后客户端不再可见" @confirm="batchDelete">
            <a-button size="small" danger :loading="batching">批量删除</a-button>
          </a-popconfirm>
          <a-button type="text" size="small" :disabled="batching" @click="clearSelection">清空选择</a-button>
        </a-space>
      </div>

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        size="small"
        :row-selection="rowSelection"
        :scroll="{ x: 980 }"
        :pagination="{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t: number) => `共 ${t} 条`,
          onChange: (p: number, ps: number) => { page = p; pageSize = ps; reload() },
        }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'title'">
            <strong>{{ record.title }}</strong>
            <a-tag v-if="record.pinned" color="gold" class="ml">置顶</a-tag>
          </template>
          <template v-else-if="column.key === 'audience'">
            {{ audienceLabel(record.audience) }}
          </template>
          <template v-else-if="column.key === 'page_key'">
            {{ pageLabel(record.audience, record.page_key) }}
          </template>
          <template v-else-if="column.key === 'level'">
            <a-tag :color="levelColor(record.level)">{{ levelLabel(record.level) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'popup_frequency'">
            {{ freqLabel(record.popup_frequency) }}
          </template>
          <template v-else-if="column.key === 'status'">
            <a-switch
              :checked="record.status === 1"
              size="small"
              checked-children="发布"
              un-checked-children="下线"
              @change="(v: boolean) => toggleStatus(record, v)"
            />
          </template>
          <template v-else-if="column.key === 'action'">
            <a-button type="link" size="small" @click="openEdit(record)">编辑</a-button>
            <a-popconfirm title="删除后客户端将不再看到此公告,确定?" @confirm="remove(record.id)">
              <a-button type="link" size="small" danger>删除</a-button>
            </a-popconfirm>
          </template>
        </template>
      </a-table>
    </SectionCard>

    <a-modal
      v-model:open="modalOpen"
      :title="editing ? (isBiz ? '编辑内容' : '编辑公告') : (isBiz ? '新建内容' : '新建公告')"
      :confirm-loading="saving"
      width="640px"
      @ok="save"
    >
      <a-form layout="vertical">
        <a-form-item v-if="!srv.isNode" label="受众" required>
          <a-select v-model:value="form.audience" :disabled="editing" @change="onAudienceChange">
            <a-select-option v-for="o in audienceOptions" :key="o.value" :value="o.value">{{ o.label }}</a-select-option>
          </a-select>
          <div class="text-xs text-gray-400 mt-1">受众创建后不可更改;如需更换受众请新建公告。</div>
        </a-form-item>

        <a-form-item v-if="!isBiz" label="目标页面">
          <a-select v-model:value="form.page_key" show-search option-filter-prop="label">
            <a-select-option v-for="o in pageOptions" :key="o.value" :value="o.value" :label="o.label">{{ o.label }}</a-select-option>
          </a-select>
          <div class="text-xs text-gray-400 mt-1">「全部页面」=在所有页面展示;选具体页面=仅该页面展示与弹窗。</div>
        </a-form-item>

        <a-form-item label="标题" required>
          <a-input v-model:value="form.title" :maxlength="200" :placeholder="isBiz ? '内容标题' : '公告标题'" />
        </a-form-item>

        <a-form-item label="内容" required>
          <a-textarea v-model:value="form.content" :rows="5" placeholder="公告正文(纯文本,支持换行)" />
        </a-form-item>

        <a-row :gutter="16">
          <a-col v-if="!isBiz" :span="8">
            <a-form-item label="级别">
              <a-select v-model:value="form.level">
                <a-select-option value="info">普通</a-select-option>
                <a-select-option value="warning">提醒</a-select-option>
                <a-select-option value="critical">重要</a-select-option>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col v-if="!isBiz" :span="8">
            <a-form-item label="弹窗频率">
              <a-select v-model:value="form.popup_frequency">
                <a-select-option value="once">仅弹一次</a-select-option>
                <a-select-option value="daily">每天一次</a-select-option>
                <a-select-option value="every">每次打开都提醒(每会话一次)</a-select-option>
              </a-select>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="置顶">
              <a-switch v-model:checked="form.pinnedBool" />
            </a-form-item>
          </a-col>
        </a-row>

        <a-form-item label="立即发布">
          <a-switch v-model:checked="form.publishBool" checked-children="发布" un-checked-children="草稿" />
          <span class="text-xs text-gray-400 ml-2">关闭=存为草稿(客户端不可见),可稍后在列表切换发布。</span>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'
import FilterToolbar from '@/components/FilterToolbar.vue'
import { useServerStore } from '@/stores/server'
import { announcementApi, type Announcement, type AnnouncementAudience } from '@/api/announcements'
import { PORTAL_PAGES, AGENT_PAGES } from '@/config/announcementPages'

const srv = useServerStore()

// category: notice=公告管理(纯通知) / biz_school=商学院内容(被「商学院」聚合页以 embedded 复用)。
// 分类由页面/prop 决定:列表按此过滤、创建/编辑固定写入此分类,不再让用户在表单里选(消歧义 + 分流)。
const props = withDefaults(defineProps<{ category?: 'notice' | 'biz_school'; embedded?: boolean }>(), {
  category: 'notice',
  embedded: false,
})

const isBiz = computed(() => props.category === 'biz_school')
const pageTitle = computed(() => (props.category === 'biz_school' ? '商学院内容' : '公告管理'))
const pageSubtitle = computed(() =>
  props.category === 'biz_school'
    ? '面向客户下发的更新信息与运营技巧:进入企业门户「商学院」栏目(不进顶部通知铃铛)'
    : srv.isNode
      ? '面向本节点客户按页面发布公告(弹窗 + 公告中心)'
      : '面向 直属客户 / 代理 / 非直属客户 按页面发布公告;代理可在其控制台对自己客户覆盖发布',
)

const audienceOptions = [
  { value: 'direct_customers', label: '直属客户' },
  { value: 'agents', label: '中心代理(依赖中心)' },
  { value: 'agent_customers', label: '非直属客户(代理的客户)' },
  { value: 'node_agents', label: '独立部署节点代理' },
]
function audienceLabel(a: string): string {
  switch (a) {
    case 'direct_customers': return '直属客户'
    case 'agents': return '中心代理'
    case 'agent_customers': return srv.isNode ? '本节点客户' : '非直属客户'
    case 'own_customers': return '代理客户'
    case 'node_agents': return '独立部署节点代理'
  }
  return a
}

// node_agents 在节点 admin 用专门的「来自中心的公告」区块展示(非页面级弹窗),页面集仅「全部页面」。
const NODE_AGENT_PAGES = [{ value: '', label: '全部页面' }]
function pagesFor(audience: string) {
  if (audience === 'agents') return AGENT_PAGES
  if (audience === 'node_agents') return NODE_AGENT_PAGES
  return PORTAL_PAGES
}
function pageLabel(audience: string, key: string): string {
  if (!key) return '全部页面'
  return pagesFor(audience).find((p) => p.value === key)?.label || key
}
function levelLabel(l: string) {
  return l === 'critical' ? '重要' : l === 'warning' ? '提醒' : '普通'
}
function levelColor(l: string) {
  return l === 'critical' ? 'red' : l === 'warning' ? 'orange' : 'blue'
}
function freqLabel(f: string) {
  return f === 'every' ? '每次进入' : f === 'daily' ? '每天一次' : '仅一次'
}
// biz_school 不消费 页面/级别/弹窗(门户商学院只按置顶+时间展示),列按 category 收敛。
const columns = computed(() =>
  isBiz.value
    ? [
        { title: '标题', key: 'title', ellipsis: true },
        { title: '受众', key: 'audience', width: 130 },
        { title: '状态', key: 'status', width: 90 },
        { title: '操作', key: 'action', width: 130 },
      ]
    : [
        { title: '标题', key: 'title', ellipsis: true },
        { title: '受众', key: 'audience', width: 130 },
        { title: '页面', key: 'page_key', width: 130 },
        { title: '级别', key: 'level', width: 80 },
        { title: '弹窗', key: 'popup_frequency', width: 100 },
        { title: '状态', key: 'status', width: 90 },
        { title: '操作', key: 'action', width: 130 },
      ],
)

const rows = ref<Announcement[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const filterAudience = ref<string | undefined>(undefined)

async function reload() {
  loading.value = true
  try {
    const { data } = await announcementApi.list({
      audience: filterAudience.value || undefined,
      category: props.category,
      page: page.value,
      page_size: pageSize.value,
    })
    rows.value = data.items || []
    total.value = data.total
    // 重载后清空跨页勾选,避免对已不在当前列表的 id 误操作。
    selectedRowKeys.value = []
  } finally {
    loading.value = false
  }
}

// ===== 批量操作 =====
const selectedRowKeys = ref<number[]>([])
const batching = ref(false)
const rowSelection = computed(() => ({
  selectedRowKeys: selectedRowKeys.value,
  onChange: (keys: (string | number)[]) => {
    selectedRowKeys.value = keys.map(Number)
  },
}))
function clearSelection() {
  selectedRowKeys.value = []
}
async function runBatch(fn: () => Promise<{ data: { affected: number } }>, label: string) {
  batching.value = true
  try {
    const { data } = await fn()
    message.success(`已${label} ${data.affected} 项`)
    await reload()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    batching.value = false
  }
}
function batchDelete() {
  runBatch(() => announcementApi.batchDelete([...selectedRowKeys.value]), '删除')
}
function batchStatus(status: number) {
  runBatch(() => announcementApi.batchStatus([...selectedRowKeys.value], status), status ? '上架' : '下架')
}
function batchPinned(pinned: number) {
  runBatch(() => announcementApi.batchPinned([...selectedRowKeys.value], pinned), pinned ? '置顶' : '取消置顶')
}

// ===== 节点侧:来自中心的公告(只读)=====
const centralRows = ref<Announcement[]>([])
async function loadCentralInbox() {
  // 仅「公告管理(notice)+ 节点」才拉中心公告;商学院 embedded 实例不发这次无用的联邦请求。
  if (props.category !== 'notice' || !srv.isNode) return
  try {
    const { data } = await announcementApi.centralInbox()
    centralRows.value = data.items || []
  } catch {
    /* 拉取失败不阻断本页主流程 */
  }
}

// 创建/编辑
const modalOpen = ref(false)
const editing = ref<Announcement | null>(null)
const saving = ref(false)
const form = reactive({
  audience: 'agent_customers' as AnnouncementAudience,
  category: props.category as string,
  page_key: '',
  title: '',
  content: '',
  level: 'info',
  popup_frequency: 'once',
  pinnedBool: false,
  publishBool: true,
})

const pageOptions = computed(() => pagesFor(form.audience))

function onAudienceChange() {
  // 切换受众(portal↔agent 页面集不同)时,若当前 page_key 不在新页面集里则回落「全部页面」。
  if (form.page_key && !pageOptions.value.some((p) => p.value === form.page_key)) {
    form.page_key = ''
  }
}

function resetForm() {
  // 节点:固定面向本地客户(agent_customers);中心:默认非直属客户。
  form.audience = 'agent_customers'
  form.category = props.category
  form.page_key = ''
  form.title = ''
  form.content = ''
  form.level = 'info'
  form.popup_frequency = 'once'
  form.pinnedBool = false
  form.publishBool = true
}

function openCreate() {
  editing.value = null
  resetForm()
  modalOpen.value = true
}

function openEdit(r: Announcement) {
  editing.value = r
  form.audience = r.audience
  form.category = r.category || props.category
  form.page_key = r.page_key
  form.title = r.title
  form.content = r.content
  form.level = r.level
  form.popup_frequency = r.popup_frequency
  form.pinnedBool = r.pinned === 1
  form.publishBool = r.status === 1
  modalOpen.value = true
}

async function save() {
  if (!form.title.trim()) {
    message.error('请填写标题')
    return
  }
  if (!form.content.trim()) {
    message.error('请填写内容')
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      await announcementApi.update(editing.value.id, {
        category: form.category,
        page_key: form.page_key,
        title: form.title,
        content: form.content,
        level: form.level,
        popup_frequency: form.popup_frequency,
        pinned: form.pinnedBool ? 1 : 0,
        status: form.publishBool ? 1 : 0,
      })
      message.success('已保存')
    } else {
      await announcementApi.create({
        audience: srv.isNode ? 'agent_customers' : form.audience,
        category: form.category,
        page_key: form.page_key,
        title: form.title,
        content: form.content,
        level: form.level,
        popup_frequency: form.popup_frequency,
        pinned: form.pinnedBool ? 1 : 0,
        status: form.publishBool ? 1 : 0,
      })
      message.success('已发布')
    }
    modalOpen.value = false
    reload()
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

async function toggleStatus(r: Announcement, next: boolean) {
  try {
    await announcementApi.update(r.id, { status: next ? 1 : 0 })
    r.status = next ? 1 : 0
    message.success(next ? '已发布' : '已下线')
  } catch {
    message.error('操作失败')
  }
}

async function remove(id: number) {
  try {
    await announcementApi.remove(id)
    message.success('已删除')
    reload()
  } catch {
    message.error('删除失败')
  }
}

onMounted(() => {
  reload()
  loadCentralInbox()
})
</script>

<style scoped>
.toolbar {
  margin-bottom: 16px;
}
.text-xs {
  font-size: 12px;
  color: var(--g-text-3);
}
.ml {
  margin-left: 6px;
}
.mr {
  margin-right: 12px;
}
.mt-1 {
  margin-top: 4px;
}
.ml-2 {
  margin-left: 8px;
}
.batch-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 12px;
  margin-bottom: 12px;
  border-radius: 8px;
  background: var(--g-bg-subtle, #f5f5f5);
}
.central-card {
  margin-bottom: 16px;
}
.central-body {
  white-space: pre-wrap;
  color: var(--g-text-2, #555);
}
</style>
