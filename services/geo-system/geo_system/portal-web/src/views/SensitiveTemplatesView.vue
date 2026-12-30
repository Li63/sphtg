<template>
  <div class="page-wrap">
    <PageHeader
      title="敏感词"
      subtitle="维护生成文章时禁止出现的词与表述;生成时可多选启用,系统双保险确保禁词不进成稿"
    >
      <template v-if="authStore.canManage" #actions>
        <a-button type="primary" @click="openCreate">
          <template #icon><PlusOutlined /></template>
          新建模板
        </a-button>
      </template>
    </PageHeader>

    <a-alert
      type="info"
      show-icon
      class="mb-3"
      message="怎么用:先在这里按主题建好禁词模板,生成文章时勾选即可"
      description="在「AI 生成文章 / 批量生成文章 / 自动任务模板」里可多选启用若干套模板。启用后双保险生效:① 写作前就明确告知 AI 全文禁用这些词;② 成稿出口再做一次机械校验,仍出现的禁词会被直接删除。适合按行业合规要求分套维护,如「医疗禁词」「广告法极限词」「竞品名称」各建一套。"
    />

    <a-card :bordered="false">
      <a-spin :spinning="loading">
        <a-empty
          v-if="!rows.length"
          description="还没有敏感话术模板"
        >
          <template #image>
            <StopOutlined class="empty-icon" />
          </template>
          <a-button v-if="authStore.canManage" type="primary" @click="openCreate">建第一套禁词模板</a-button>
        </a-empty>
        <a-table
          v-else
          :columns="columns"
          :data-source="rows"
          row-key="id"
          size="middle"
          :pagination="false"
          :scroll="{ x: 960 }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <div class="tpl-name">{{ record.name }}</div>
              <div v-if="record.description" class="tpl-desc">{{ record.description }}</div>
            </template>
            <template v-else-if="column.key === 'phrases'">
              <a-tag v-for="p in record.phrases.slice(0, 8)" :key="p" class="phrase-tag">{{ p }}</a-tag>
              <a-tooltip v-if="record.phrases.length > 8" :title="record.phrases.slice(8).join('、')">
                <a-tag class="phrase-tag phrase-tag--more">+{{ record.phrases.length - 8 }}</a-tag>
              </a-tooltip>
            </template>
            <template v-else-if="column.key === 'count'">
              {{ record.phrases.length }} 条
            </template>
            <template v-else-if="column.key === 'enabled'">
              <a-switch
                v-if="authStore.canManage"
                :checked="record.enabled === 1"
                size="small"
                :loading="busyId === record.id"
                checked-children="启用"
                un-checked-children="停用"
                @change="(v: boolean) => toggleEnabled(record, v ? 1 : 0)"
              />
              <a-tag v-else :color="record.enabled === 1 ? 'green' : 'default'">
                {{ record.enabled === 1 ? '已启用' : '已停用' }}
              </a-tag>
            </template>
            <template v-else-if="column.key === 'actions' && authStore.canManage">
              <a-space>
                <a @click="openEdit(record)">编辑</a>
                <a-popconfirm
                  title="删除后生成表单不再出现该模板(已生成的文章不受影响),确认删除?"
                  ok-text="删除"
                  cancel-text="取消"
                  @confirm="onDelete(record)"
                >
                  <a class="danger-link">删除</a>
                </a-popconfirm>
              </a-space>
            </template>
          </template>
        </a-table>
      </a-spin>
    </a-card>

    <a-modal
      v-if="authStore.canManage"
      v-model:open="editorOpen"
      :title="editing.id ? '编辑敏感话术模板' : '新建敏感话术模板'"
      :confirm-loading="saving"
      ok-text="保存"
      cancel-text="取消"
      width="640px"
      @ok="onSave"
    >
      <a-form layout="vertical">
        <a-form-item label="模板名称" required>
          <a-input v-model:value="editing.name" placeholder="如:医疗禁词 / 广告法极限词 / 竞品名称" :maxlength="60" show-count />
        </a-form-item>
        <a-form-item label="用途说明(可选)">
          <a-input v-model:value="editing.description" placeholder="给同事一句话说明这套禁词管什么" :maxlength="200" />
        </a-form-item>
        <a-form-item label="禁用词 / 话术" required>
          <a-select
            v-model:value="editing.phrases"
            mode="tags"
            :token-separators="[',', ',', '、', '\n', ';', ';']"
            placeholder="输入一个词按回车确认;可用逗号 / 顿号一次粘贴多个"
            :open="false"
            style="width: 100%"
          />
          <div class="form-hint">
            例:手术室、X光、根治、第一名。生成时这些词(含标题、小标题、图片描述)都不会出现;单套上限 500 条。
          </div>
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
// 敏感话术模板管理页(备语料):CRUD + 启停。生成侧多选入口在单篇/批量/自动任务表单。
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined, StopOutlined } from '@ant-design/icons-vue'
import PageHeader from '@/components/PageHeader.vue'
import { sensitiveTemplatesApi, type SensitiveTemplate } from '@/api/sensitiveTemplates'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const loading = ref(false)
const rows = ref<SensitiveTemplate[]>([])
const busyId = ref<number>(0)

const columns = [
  { title: '模板', key: 'name', width: 220 },
  { title: '禁用词', key: 'phrases' },
  { title: '词条数', key: 'count', width: 90 },
  { title: '状态', key: 'enabled', width: 110 },
  { title: '操作', key: 'actions', width: 130, fixed: 'right' as const },
]

async function load() {
  loading.value = true
  try {
    const { data } = await sensitiveTemplatesApi.list()
    rows.value = data.items || []
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

// ── 新建 / 编辑 ─────────────────────────────────────────────
const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<{ id: number; name: string; description: string; phrases: string[] }>({
  id: 0,
  name: '',
  description: '',
  phrases: [],
})

function openCreate() {
  editing.id = 0
  editing.name = ''
  editing.description = ''
  editing.phrases = []
  editorOpen.value = true
}

function openEdit(r: SensitiveTemplate) {
  editing.id = r.id
  editing.name = r.name
  editing.description = r.description
  editing.phrases = [...r.phrases]
  editorOpen.value = true
}

async function onSave() {
  if (!editing.name.trim()) {
    message.warning('请填写模板名称')
    return
  }
  if (!editing.phrases.length) {
    message.warning('请至少填写一条禁用词')
    return
  }
  saving.value = true
  try {
    if (editing.id) {
      await sensitiveTemplatesApi.update(editing.id, {
        name: editing.name,
        description: editing.description,
        phrases: editing.phrases,
      })
      message.success('模板已更新,后续生成即时生效')
    } else {
      await sensitiveTemplatesApi.create({
        name: editing.name,
        description: editing.description,
        phrases: editing.phrases,
      })
      message.success('模板已创建,可在生成文章时勾选启用')
    }
    editorOpen.value = false
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(r: SensitiveTemplate, v: 0 | 1) {
  busyId.value = r.id
  try {
    await sensitiveTemplatesApi.update(r.id, { enabled: v })
    r.enabled = v
    message.success(v === 1 ? '已启用' : '已停用(生成表单不再出现;历史任务里选了它的也会跳过)')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '操作失败')
  } finally {
    busyId.value = 0
  }
}

async function onDelete(r: SensitiveTemplate) {
  try {
    await sensitiveTemplatesApi.remove(r.id)
    message.success('已删除')
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '删除失败')
  }
}

onMounted(load)
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }
.tpl-name { font-weight: 600; }
.tpl-desc {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
  margin-top: 2px;
}
.phrase-tag { margin-bottom: 4px; }
.phrase-tag--more { color: var(--g-text-3, #94a3b8); }

.empty-icon {
  color: var(--g-text-4);
  font-size: 44px;
}
.form-hint {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.danger-link { color: #ef4444; }
@media (max-width: 480px) {
  .tpl-desc { max-width: 220px; white-space: normal; }
}
</style>
