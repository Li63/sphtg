<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="02 创作准备"
      title="转化目标"
      subtitle="文章末尾 CTA 的『行为终点 + 具体联系结果』 · 每企业最多 10 条 · 必须填可联系到的真实结果,文章生成才不会瞎编联系方式"
    />
    <a-card>
      <div v-if="authStore.canManage" class="flex-between mb-3">
        <a-space>
          <a-button @click="openGenerate">
            <template #icon><i class="i-mdi-creation" /></template>
            AI 建议候选
          </a-button>
        </a-space>
        <a-button type="primary" :disabled="rows.length >= 10" @click="onCreate">
          <template #icon><i class="i-mdi-plus" /></template>
          新增转化目标
        </a-button>
      </div>

      <BatchDeleteBar
        v-if="authStore.canManage"
        v-model="selectedRowKeys"
        :loading="bulkDeleting"
        @confirm="onBulkDelete"
      />

      <a-table
        :columns="columns"
        :data-source="rows"
        :loading="loading"
        row-key="id"
        :row-selection="authStore.canManage ? {
          selectedRowKeys,
          onChange: (keys: (string | number)[]) => { selectedRowKeys = keys as number[] },
        } : undefined"
        :pagination="false"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'contact_result'">
            <span v-if="record.contact_result" class="contact-cell">{{ record.contact_result }}</span>
            <a-tag v-else color="red">未填,文章会瞎编</a-tag>
          </template>
          <template v-else-if="column.key === 'actions' && authStore.canManage">
            <a-space>
              <a-button type="link" @click="onEdit(record)">编辑</a-button>
              <a-popconfirm title="确认删除？" @confirm="onDelete(record)">
                <a-button type="link" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </a-card>

    <!-- ── 新增/编辑 ── -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="editorOpen"
      :title="editing.id ? '编辑转化目标' : '新增转化目标'"
      width="640px"
      @ok="onSave"
      :confirm-loading="saving"
    >
      <a-alert
        type="info"
        show-icon
        class="mb-3"
        message="联系结果必须填写真实可联系到的内容"
        description="此字段会被 AI 生成的文章在结尾段原样引用。空着的话,模型会编出一个不存在的微信号/电话/链接。"
      />
      <a-form layout="vertical">
        <a-form-item label="名称(用户行为终点)" required>
          <a-input v-model:value="editing.name" placeholder="如:加创始人微信 / 预约 1V1 咨询" />
          <div class="hint">动宾结构,4-12 字,例如『加微信』、『预约咨询』、『下单购买』。</div>
        </a-form-item>
        <a-form-item label="说明(对内,可选)">
          <a-textarea v-model:value="editing.description" :rows="2" placeholder="对内说明:何种场景算达成此目标" />
        </a-form-item>
        <a-form-item label="联系结果" required>
          <a-textarea
            v-model:value="editing.contact_result"
            :rows="3"
            placeholder="文章末尾会原样写进 CTA,例如:微信号 abc123 / 电话 13800001234 / 扫码关注 https://xx.com/qr.png"
          />
          <div class="contact-helpers">
            <span class="hint hint--head">快速填入:</span>
            <a-dropdown v-if="orgContactOptions.length" :trigger="['click']">
              <a-button size="small">
                <template #icon><i class="i-mdi-domain" /></template>
                从企业资料
                <i class="i-mdi-chevron-down" />
              </a-button>
              <template #overlay>
                <a-menu @click="onPickOrgContact">
                  <a-menu-item v-for="op in orgContactOptions" :key="op.value">
                    <span class="org-pick-label">{{ op.label }}</span>
                    <span class="org-pick-value">{{ op.value }}</span>
                  </a-menu-item>
                </a-menu>
              </template>
            </a-dropdown>
            <a-tooltip v-else title="先去『企业资料 / 企业认证』填写电话/微信/邮箱/地址">
              <a-button size="small" disabled>
                <template #icon><i class="i-mdi-domain" /></template>
                从企业资料(暂无)
              </a-button>
            </a-tooltip>
            <a-button size="small" @click="openGalleryPicker">
              <template #icon><i class="i-mdi-image-search" /></template>
              从图库选(如二维码)
            </a-button>
          </div>
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- ── AI 建议候选 ── -->
    <a-modal v-if="authStore.canManage" v-model:open="generateOpen" title="AI 建议候选" :footer="null" width="720px">
      <a-form layout="vertical">
        <a-form-item label="业务线索">
          <template #extra>
            <a-button size="small" type="link" :loading="hintBusy" @click="autofillHint">
              <template #icon><i class="i-mdi-creation" /></template>
              {{ generateHint ? 'AI 帮我润色' : 'AI 帮我写' }}
            </a-button>
          </template>
          <a-textarea
            v-model:value="generateHint"
            :rows="3"
            placeholder="一句话告诉 AI 你的业务,例如:我们提供企业培训服务,主要客户是 50-500 人的科技公司"
          />
        </a-form-item>
      </a-form>
      <a-alert
        v-if="!orgHasContact"
        type="warning"
        show-icon
        class="mb-3"
        message="企业资料缺少联系方式"
        description="AI 只会输出能从企业资料/知识库里找到联系结果的条目。建议先去『企业资料』补上微信/电话/地址,否则候选会非常稀少。"
      />
      <a-button type="primary" :loading="generating" @click="doGenerate">让 AI 生成</a-button>

      <div v-if="generateCandidates.length" class="mt-3 candidate-list">
        <a-alert
          type="info"
          show-icon
          class="mb-3"
          message="勾选候选,空联系结果的项不允许导入(可手动补完后勾选)"
        />
        <div v-for="(c, idx) in generateCandidates" :key="idx" class="candidate-row">
          <a-checkbox
            :checked="c.selected"
            :disabled="!c.contact_result.trim()"
            @change="(e: Event) => onCandidateToggle(c, e)"
          />
          <div class="candidate-body">
            <a-input v-model:value="c.name" placeholder="名称(必填)" class="candidate-name" />
            <a-input
              v-model:value="c.contact_result"
              placeholder="联系结果(必填,空则不可勾选导入)"
              :status="c.contact_result.trim() ? '' : 'warning'"
            />
            <div v-if="!c.contact_result.trim()" class="hint hint--warn">
              该条 AI 未在企业资料/知识库找到对应联系结果,手动补全后才能导入
            </div>
          </div>
        </div>
        <div class="text-right mt-3">
          <a-space>
            <span class="hint">已选 {{ selectedCandidateCount }} / {{ generateCandidates.length }}</span>
            <a-button type="primary" :loading="batchAdding" :disabled="!selectedCandidateCount" @click="batchAddFromResult">
              导入选中项
            </a-button>
          </a-space>
        </div>
      </div>
      <div v-else-if="generateRawText" class="mt-3">
        <pre class="generate-result">{{ generateRawText }}</pre>
        <div class="text-right mt-2 hint">AI 未输出标准 JSON,可重试或先去『企业资料』补充联系方式</div>
      </div>
    </a-modal>

    <!-- ── 图库选图 ── -->
    <a-modal
      v-model:open="galleryOpen"
      title="从图库选一张图作为联系结果"
      width="800px"
      :footer="null"
    >
      <a-spin :spinning="galleryLoading">
        <div v-if="!galleryItems.length && !galleryLoading" class="empty-gallery">
          <div>暂无图片。可去「创作准备 / 图片素材」先上传二维码或海报。</div>
        </div>
        <div class="gallery-grid">
          <div
            v-for="g in galleryItems"
            :key="g.id"
            class="gallery-card"
            @click="onPickGallery(g)"
          >
            <img :src="g.thumb_url || g.url" :alt="g.name" />
            <div class="gallery-card__name">{{ g.name || '未命名' }}</div>
          </div>
        </div>
      </a-spin>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import BatchDeleteBar from '@/components/BatchDeleteBar.vue'
import { useAuthStore } from '@/stores/auth'
import { conversionGoalsApi, type ConversionGoal } from '@/api/conversionGoals'
import { aiHelpersApi } from '@/api/aiHelpers'
import { orgApi, type OrgSelf } from '@/api/org'
import { galleryApi, type GalleryItem } from '@/api/gallery'

const authStore = useAuthStore()
const selectedRowKeys = ref<number[]>([])
const bulkDeleting = ref(false)

const columns = [
  { title: '序', dataIndex: 'sort_order', key: 'sort_order', width: 60 },
  { title: '名称', dataIndex: 'name', key: 'name', width: 180 },
  { title: '联系结果(CTA 必填)', key: 'contact_result' },
  { title: '说明', dataIndex: 'description', key: 'description', width: 200 },
  { title: '操作', key: 'actions', width: 160 },
]

const rows = ref<ConversionGoal[]>([])
const loading = ref(false)
const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<Partial<ConversionGoal>>({})

async function reload() {
  loading.value = true
  try {
    const { data } = await conversionGoalsApi.list()
    rows.value = data.items
  } finally {
    loading.value = false
  }
}

// ── 企业资料(用于"从企业资料填入") ──
const orgInfo = ref<OrgSelf | null>(null)
const orgContactOptions = computed(() => {
  const o = orgInfo.value
  if (!o) return [] as Array<{ label: string; value: string }>
  const list: Array<{ label: string; value: string }> = []
  if (o.wechat) list.push({ label: '微信号', value: `微信号 ${o.wechat}` })
  if (o.contact_phone) list.push({ label: '联系电话', value: `电话 ${o.contact_phone}` })
  if (o.contact_email) list.push({ label: '邮箱', value: `邮件 ${o.contact_email}` })
  if (o.address) list.push({ label: '地址', value: `地址 ${o.address}` })
  return list
})
const orgHasContact = computed(() => orgContactOptions.value.length > 0)

async function loadOrg() {
  try {
    const { data } = await orgApi.me()
    orgInfo.value = data
  } catch {
    orgInfo.value = null
  }
}

function appendToContact(text: string) {
  const trimmed = text.trim()
  if (!trimmed) return
  const cur = (editing.contact_result || '').trim()
  if (!cur) {
    editing.contact_result = trimmed
  } else if (cur.includes(trimmed)) {
    message.info('该内容已包含,无需重复添加')
  } else {
    editing.contact_result = `${cur}\n${trimmed}`
  }
}

function onPickOrgContact(e: { key: string }) {
  appendToContact(e.key)
}

// 候选勾选事件:antdv 在 disabled 时不触发,这里照常处理,
// 调用方仅在 contact_result 非空时才能勾上,空时复选框 disable。
function onCandidateToggle(c: Candidate, e: Event) {
  const checked = (e.target as HTMLInputElement | null)?.checked ?? false
  c.selected = checked
}

// ── 编辑/新建 ──
function emptyEditing(): Partial<ConversionGoal> {
  return { name: '', description: '', contact_result: '' }
}

function onCreate() {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  Object.assign(editing, emptyEditing())
  editorOpen.value = true
}

function onEdit(r: ConversionGoal) {
  Object.keys(editing).forEach((k) => delete (editing as Record<string, unknown>)[k])
  Object.assign(editing, r)
  editorOpen.value = true
}

async function onSave() {
  const name = (editing.name || '').trim()
  const contactResult = (editing.contact_result || '').trim()
  if (!name) { message.warning('请填写名称'); return }
  if (!contactResult) {
    message.warning('请填写联系结果,空着会让文章 CTA 编造联系方式')
    return
  }
  saving.value = true
  try {
    if (editing.id) {
      await conversionGoalsApi.update(editing.id, {
        name,
        description: editing.description || '',
        contact_result: contactResult,
      })
    } else {
      await conversionGoalsApi.create({
        name,
        description: editing.description || '',
        contact_result: contactResult,
      })
    }
    editorOpen.value = false
    message.success('已保存')
    reload()
  } catch (e: unknown) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
      || (e as Error)?.message
      || '保存失败'
    message.error(msg)
  } finally {
    saving.value = false
  }
}

async function onDelete(r: ConversionGoal) {
  await conversionGoalsApi.remove(r.id)
  message.success('已删除')
  reload()
}

async function onBulkDelete() {
  if (!selectedRowKeys.value.length) return
  bulkDeleting.value = true
  try {
    const { data } = await conversionGoalsApi.bulkRemove(selectedRowKeys.value)
    message.success(`已删除 ${data.deleted} 条`)
    selectedRowKeys.value = []
    reload()
  } finally {
    bulkDeleting.value = false
  }
}

// ── AI 候选 ──
interface Candidate {
  name: string
  contact_result: string
  selected: boolean
}

const generateOpen = ref(false)
const generating = ref(false)
const generateHint = ref('')
const generateRawText = ref('')
const generateCandidates = ref<Candidate[]>([])
const batchAdding = ref(false)
const hintBusy = ref(false)

const selectedCandidateCount = computed(
  () => generateCandidates.value.filter((c) => c.selected && c.contact_result.trim()).length,
)

function openGenerate() {
  generateOpen.value = true
  generateHint.value = ''
  generateRawText.value = ''
  generateCandidates.value = []
}

async function autofillHint() {
  hintBusy.value = true
  try {
    const { data } = await aiHelpersApi.businessHint({
      purpose: 'conversion-goal',
      extra: generateHint.value.trim() || undefined,
    })
    generateHint.value = data.text || generateHint.value
    if (data.text) message.success('已填入,如不合适可继续编辑')
  } finally {
    hintBusy.value = false
  }
}

async function doGenerate() {
  generating.value = true
  generateRawText.value = ''
  generateCandidates.value = []
  try {
    const { data } = await conversionGoalsApi.generate(generateHint.value)
    parseCandidates(data.text || '')
  } finally {
    generating.value = false
  }
}

// AI 输出形如 [{"name":"...","contact_result":"..."}, ...]
// 兜底:若 LLM 还输出老的 string 数组,把字符串当 name、contact_result 留空(用户必须手填)
function parseCandidates(raw: string) {
  generateRawText.value = raw
  let arr: unknown
  try {
    arr = JSON.parse(raw)
  } catch {
    generateCandidates.value = []
    return
  }
  if (!Array.isArray(arr)) {
    generateCandidates.value = []
    return
  }
  const seenNames = new Set(rows.value.map((r) => r.name))
  const list: Candidate[] = []
  for (const it of arr) {
    let name = ''
    let contactResult = ''
    if (typeof it === 'string') {
      name = it.trim()
    } else if (it && typeof it === 'object') {
      const rec = it as Record<string, unknown>
      if (typeof rec.name === 'string') name = rec.name.trim()
      if (typeof rec.contact_result === 'string') contactResult = rec.contact_result.trim()
    }
    if (!name) continue
    if (seenNames.has(name)) continue
    list.push({ name, contact_result: contactResult, selected: !!contactResult })
    seenNames.add(name)
  }
  generateCandidates.value = list
  if (!list.length) {
    message.warning('AI 未返回可用候选,可重试或先去『企业资料』补充联系方式')
  }
}

async function batchAddFromResult() {
  const picked = generateCandidates.value.filter((c) => c.selected && c.contact_result.trim() && c.name.trim())
  if (!picked.length) {
    message.warning('请勾选至少 1 条有联系结果的候选')
    return
  }
  if (rows.value.length + picked.length > 10) {
    message.warning(`最多 10 条,当前 ${rows.value.length} 条,只能再加 ${10 - rows.value.length} 条`)
    return
  }
  batchAdding.value = true
  let added = 0; let skipped = 0
  try {
    for (const c of picked) {
      try {
        await conversionGoalsApi.create({
          name: c.name.trim(),
          contact_result: c.contact_result.trim(),
        })
        added++
      } catch {
        skipped++
      }
    }
    message.success(`已新增 ${added} 条,跳过 ${skipped} 条`)
    generateOpen.value = false
    reload()
  } finally {
    batchAdding.value = false
  }
}

// ── 图库选图 ──
const galleryOpen = ref(false)
const galleryLoading = ref(false)
const galleryItems = ref<GalleryItem[]>([])

async function openGalleryPicker() {
  galleryOpen.value = true
  galleryLoading.value = true
  try {
    const { data } = await galleryApi.list({ page_size: 60 })
    galleryItems.value = data.items || []
  } finally {
    galleryLoading.value = false
  }
}

function onPickGallery(g: GalleryItem) {
  appendToContact(`扫码/查看图片:${g.url}`)
  galleryOpen.value = false
  message.success('已追加到联系结果')
}

onMounted(async () => {
  await Promise.all([reload(), loadOrg()])
})
</script>

<style scoped>
.contact-cell {
  white-space: pre-wrap;
  word-break: break-all;
}
.contact-helpers {
  display: flex;
  gap: 8px;
  align-items: center;
  margin-top: 6px;
  flex-wrap: wrap;
}
.hint { font-size: 12px; color: var(--g-text-4); margin-top: 4px; }
.hint--head { margin-top: 0; }
.hint--warn { color: #d97706; }

.candidate-list {
  border: 1px solid var(--g-border-light, #e5e7eb);
  border-radius: 8px;
  padding: 12px;
  background: var(--g-bg-subtle);
}
.candidate-row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 8px 0;
  border-bottom: 1px dashed var(--g-border-light);
}
.candidate-row:last-child { border-bottom: 0; }
.candidate-body { flex: 1; display: flex; flex-direction: column; gap: 6px; }
.candidate-name { max-width: 220px; }

.org-pick-label { font-weight: 600; margin-right: 8px; }
.org-pick-value { color: var(--g-text-3); font-size: 12px; }

.generate-result {
  background: var(--g-bg-subtle);
  padding: 12px;
  border-radius: 8px;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 12px;
  color: var(--g-text-2);
}

.gallery-grid {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 12px;
  max-height: 460px;
  overflow-y: auto;
}
.gallery-card {
  border: 1px solid var(--g-border-light);
  border-radius: 8px;
  overflow: hidden;
  cursor: pointer;
  transition: border-color .2s;
}
.gallery-card:hover { border-color: var(--g-primary); }
.gallery-card img { width: 100%; height: 110px; object-fit: cover; display: block; }
.gallery-card__name {
  padding: 6px 8px;
  font-size: 12px;
  color: var(--g-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.empty-gallery {
  padding: 40px;
  text-align: center;
  color: var(--g-text-4);
}
@media (max-width: 768px) {
  .gallery-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 480px) {
  .candidate-row { align-items: stretch; flex-direction: column; }
  .candidate-name { max-width: none; }
}
</style>
