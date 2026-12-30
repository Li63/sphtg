<template>
  <div class="page">
    <PageHeader v-if="!embedded" :title="pageTitle" :description="pageSubtitle" eyebrow="ANNOUNCEMENTS">
      <template #actions><a-button type="primary" @click="openCreate">
        <template #icon><PlusOutlined /></template>
        {{ category === 'biz_school' ? '新建内容' : '新建公告' }}
      </a-button></template>
    </PageHeader>
    <div v-else class="embedded-actions"><a-button type="primary" @click="openCreate"><template #icon><PlusOutlined /></template>{{ category === 'biz_school' ? '新建内容' : '新建公告' }}</a-button></div>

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

    <SectionCard flush><a-table
      :columns="columns"
      :data-source="rows"
      :loading="loading"
      row-key="id"
      size="middle"
      :row-selection="rowSelection"
      :scroll="{ x: 820 }"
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
        <template v-else-if="column.key === 'page_key'">
          {{ pageLabel(record.page_key) }}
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
    </a-table></SectionCard>

    <a-modal
      v-model:open="modalOpen"
      :title="editing ? (isBiz ? '编辑内容' : '编辑公告') : (isBiz ? '新建内容' : '新建公告')"
      :confirm-loading="saving"
      width="600px"
      @ok="save"
    >
      <a-form layout="vertical">
        <a-form-item v-if="!isBiz" label="目标页面">
          <a-select v-model:value="form.page_key" show-search option-filter-prop="label">
            <a-select-option v-for="o in PORTAL_PAGES" :key="o.value" :value="o.value" :label="o.label">{{ o.label }}</a-select-option>
          </a-select>
          <div class="hint">「全部页面」=在所有页面展示;选具体页面=仅该页面展示与弹窗。</div>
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
          <span class="hint inline">关闭=存为草稿(客户端不可见)。</span>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined } from '@ant-design/icons-vue'
import { announcementApi, type Announcement } from '@/api/announcements'
import { PORTAL_PAGES } from '@/config/announcementPages'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'

// category: notice=公告管理(纯通知) / biz_school=商学院内容(被「商学院」聚合页以 embedded 复用)。
// 分类由页面/prop 决定:列表按此过滤、创建/编辑固定写入此分类,不再让用户在表单里选。
const props = withDefaults(defineProps<{ category?: 'notice' | 'biz_school'; embedded?: boolean }>(), {
  category: 'notice',
  embedded: false,
})

const isBiz = computed(() => props.category === 'biz_school')
const pageTitle = computed(() => (props.category === 'biz_school' ? '商学院内容' : '公告管理'))
const pageSubtitle = computed(() =>
  props.category === 'biz_school'
    ? '面向旗下企业客户下发运营内容,进入其门户「商学院」栏目(不进通知铃铛)'
    : '面向你旗下的企业客户按页面发布公告(弹窗 + 公告中心)。你的公告在对应页面优先于平台对客户的公告展示。',
)

function pageLabel(key: string): string {
  if (!key) return '全部页面'
  return PORTAL_PAGES.find((p) => p.value === key)?.label || key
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
        { title: '状态', key: 'status', width: 90 },
        { title: '操作', key: 'action', width: 130 },
      ]
    : [
        { title: '标题', key: 'title', ellipsis: true },
        { title: '页面', key: 'page_key', width: 140 },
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

async function reload() {
  loading.value = true
  try {
    const { data } = await announcementApi.list({ category: props.category, page: page.value, page_size: pageSize.value })
    rows.value = data.items || []
    total.value = data.total
    selectedRowKeys.value = [] // 重载清空跨页勾选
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

const modalOpen = ref(false)
const editing = ref<Announcement | null>(null)
const saving = ref(false)
const form = reactive({
  category: props.category as string,
  page_key: '',
  title: '',
  content: '',
  level: 'info',
  popup_frequency: 'once',
  pinnedBool: false,
  publishBool: true,
})

function resetForm() {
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
    const payload = {
      category: form.category,
      page_key: form.page_key,
      title: form.title,
      content: form.content,
      level: form.level,
      popup_frequency: form.popup_frequency,
      pinned: form.pinnedBool ? 1 : 0,
      status: form.publishBool ? 1 : 0,
    }
    if (editing.value) {
      await announcementApi.update(editing.value.id, payload)
      message.success('已保存')
    } else {
      await announcementApi.create(payload)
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

onMounted(reload)
</script>

<style scoped>
.embedded-actions { display: flex; justify-content: flex-end; margin-bottom: var(--g-space-3); }
.page {
  padding: 4px 2px;
}
.head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  margin-bottom: 16px;
  gap: 16px;
}
.head h2 {
  margin: 0 0 4px;
  font-size: 18px;
}
.sub {
  margin: 0;
  color: var(--g-text-3, #999);
  font-size: 13px;
}
.ml {
  margin-left: 6px;
}
.mr {
  margin-right: 12px;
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
.hint {
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-text-3, #999);
}
.hint.inline {
  display: inline;
  margin-left: 8px;
}
</style>
