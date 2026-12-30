<template>
  <div class="page-wrap">
    <PageHeader eyebrow="PLATFORM CONFIG" title="系统设置" subtitle="所有参数即时生效(5s 内业务感知);改完点保存" />

    <a-alert type="info" show-icon class="mb-3"
      message="即时生效"
      description="点击保存后,所有 server 进程 5s 内拉到新值。密码长度、自注册开关、发布参数等无需重启。" />

    <SectionCard v-if="loading" compact>
      <a-spin tip="加载中" />
    </SectionCard>

    <template v-else>
      <!-- 按分类分标签页:标签标题用 category_label,顺序按 category_order 升序;默认激活第一个 -->
      <SectionCard class="mb-3" featured>
        <a-tabs v-model:active-key="activeTab">
          <a-tab-pane v-for="g in groups" :key="g.category" :tab="g.label">
            <a-form layout="vertical">
              <a-row :gutter="24">
                <a-col v-for="it in g.items" :key="`${it.category}.${it.key}`" :xs="24" :md="12" :lg="8">
                  <a-form-item :label="it.label || it.key" :extra="it.description">
                    <template v-if="it.key === 'site_logo_url'">
                      <div class="logo-field">
                        <a-upload :show-upload-list="false" accept="image/png,image/jpeg" :before-upload="(f: File) => beforeLogoUpload(f, it)">
                          <a-button :loading="logoUploading"><UploadOutlined /> 上传 Logo</a-button>
                        </a-upload>
                        <img v-if="model[k(it)]" :src="model[k(it)]" class="logo-preview" alt="logo" />
                      </div>
                      <a-input :value="model[k(it)]" placeholder="或手动填写图片链接(留空用内置图标)" class="mt-2" @change="(e: any) => setVal(it, e.target.value)" />
                      <div class="text-xs text-gray-400 mt-1">仅支持 PNG / JPEG,≤2MB</div>
                    </template>
                    <a-switch v-else-if="it.type === 'bool'" :checked="parseBool(model[k(it)])" @change="(v: boolean) => setVal(it, v ? 'true' : 'false')" />
                    <a-input-number v-else-if="it.type === 'int'" :value="parseInt(model[k(it)]) || 0"
                      :min="isVideoRate(it) ? 0 : undefined" :precision="isVideoRate(it) ? 0 : undefined"
                      style="width: 100%" @change="(v: number | string | null) => setVal(it, String(v ?? 0))" />
                    <a-input-password v-else-if="it.secret" :value="model[k(it)]" autocomplete="new-password" :placeholder="it.has_value ? '已配置(留空则保持不变,填新值覆盖)' : '未配置'" @change="(e: any) => setVal(it, e.target.value)" />
                    <a-input v-else :value="model[k(it)]" :maxlength="maxLength(it)" :show-count="portalNavItem(it)" @change="(e: any) => setVal(it, e.target.value)" />
                    <div v-if="it.key !== 'site_logo_url'" class="text-xs text-gray-400 mt-1">默认: <code>{{ it.default || '(空)' }}</code></div>
                  </a-form-item>
                </a-col>
              </a-row>
            </a-form>
          </a-tab-pane>
        </a-tabs>
      </SectionCard>

      <a-affix :offset-bottom="0">
        <div class="bg-white border-t shadow-lg p-3 flex-between">
          <span class="text-gray-500 text-sm">{{ dirtyCount }} 项变更</span>
          <a-space>
            <a-button @click="reload">重新加载</a-button>
            <a-button type="primary" :disabled="dirtyCount === 0" :loading="saving" @click="save">
              保存
            </a-button>
          </a-space>
        </div>
      </a-affix>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { UploadOutlined } from '@ant-design/icons-vue'
import { settingsApi, type SettingItem } from '@/api/settings'
import PageHeader from '@/components/PageHeader.vue'
import SectionCard from '@/components/SectionCard.vue'

const loading = ref(true)
const saving = ref(false)
const items = ref<SettingItem[]>([])
const model = reactive<Record<string, string>>({}) // 当前编辑值
const original = reactive<Record<string, string>>({}) // 原始值,用来算 dirty
const activeTab = ref('') // 当前激活的分类标签页(默认 reload 后取 order 最小的分类)

function k(it: SettingItem): string {
  return `${it.category}.${it.key}`
}

function isVideoRate(it: SettingItem): boolean {
  return it.category === 'billing' && it.key === 'video_credits_per_second'
}

// 分组:每个分类一个标签页;标题用后端下发的 category_label(中文),
// 排序按 category_order 升序,同序再按首次出现顺序稳定排列。
interface SettingGroup {
  category: string
  label: string
  order: number
  items: SettingItem[]
}

const groups = computed<SettingGroup[]>(() => {
  const m: Record<string, SettingGroup> = {}
  const order: string[] = [] // 记录分类首次出现顺序,作为同 order 的次级稳定键
  for (const it of items.value) {
    if (!m[it.category]) {
      m[it.category] = {
        category: it.category,
        label: it.category_label || it.category, // category_label 缺失时回退用 category
        order: it.category_order,
        items: [],
      }
      order.push(it.category)
    }
    m[it.category].items.push(it)
  }
  return order
    .map((c) => m[c])
    .sort((a, b) => a.order - b.order || order.indexOf(a.category) - order.indexOf(b.category))
})

const dirtyCount = computed(() => {
  let n = 0
  for (const it of items.value) {
    const key = k(it)
    if (model[key] !== original[key]) n++
  }
  return n
})

function parseBool(v: string): boolean {
  const s = (v || '').toLowerCase().trim()
  return s === 'true' || s === '1' || s === 'yes' || s === 'on'
}

function setVal(it: SettingItem, v: string) {
  model[k(it)] = v
}

function portalNavItem(it: SettingItem): boolean {
  return it.category === 'portal_nav'
}

function maxLength(it: SettingItem): number | undefined {
  if (!portalNavItem(it)) return undefined
  return it.key.endsWith('_desc') ? 120 : 40
}

// 平台 Logo 安全上传:仅 PNG/JPEG、≤2MB;成功把返回 URL 写回 site_logo_url(待点保存生效)。
const logoUploading = ref(false)
async function beforeLogoUpload(file: File, it: SettingItem) {
  if (file.type !== 'image/png' && file.type !== 'image/jpeg') {
    message.error('仅支持 PNG / JPEG 图片')
    return false
  }
  if (file.size > 2 * 1024 * 1024) {
    message.error('Logo 不能超过 2MB')
    return false
  }
  logoUploading.value = true
  try {
    const form = new FormData()
    form.append('file', file)
    const { data } = await settingsApi.uploadLogo(form)
    setVal(it, data.url)
    message.success('Logo 已上传,点「保存」后生效')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } })?.response?.data?.error || '上传失败')
  } finally {
    logoUploading.value = false
  }
  return false // 阻止 antd 默认上传行为,全程手动
}

async function reload() {
  loading.value = true
  try {
    const { data } = await settingsApi.list()
    items.value = data.items
    for (const it of data.items) {
      const key = k(it)
      model[key] = it.value
      original[key] = it.value
    }
    // 默认激活第一个分类(order 最小);若当前激活的分类已不存在则回退到第一个
    const first = groups.value[0]?.category || ''
    if (!groups.value.some((g) => g.category === activeTab.value)) {
      activeTab.value = first
    }
  } finally {
    loading.value = false
  }
}

async function save() {
  const diff: { category: string; key: string; value: string }[] = []
  for (const it of items.value) {
    const key = k(it)
    if (model[key] !== original[key]) {
      diff.push({ category: it.category, key: it.key, value: model[key] })
    }
  }
  if (diff.length === 0) return
  saving.value = true
  try {
    await settingsApi.save(diff)
    message.success(`已保存 ${diff.length} 项`)
    for (const d of diff) {
      original[`${d.category}.${d.key}`] = d.value
    }
  } finally {
    saving.value = false
  }
}

onMounted(reload)
</script>

<style scoped>
.logo-field {
  display: flex;
  align-items: center;
  gap: 12px;
}
.logo-preview {
  height: 36px;
  max-width: 160px;
  object-fit: contain;
  border: 1px solid #eee;
  border-radius: 6px;
  background: var(--g-surface-card);
  padding: 2px;
}
</style>
