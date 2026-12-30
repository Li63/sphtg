<template>
  <div class="page-wrap">
    <PageHeader eyebrow="05 官网与获客" title="官网管理" subtitle="选模板 · AI 一键生成 · 可视化编辑 · 自定义域名" />

    <!-- 未开通 -->
    <a-result v-if="storefrontDisabled" status="info" title="「官网与获客」功能未开通"
      sub-title="请联系平台运营开通后再使用企业 AI 官网、AI 客服与留资功能。">
      <template #icon>
        <i class="i-mdi-storefront-outline text-5xl text-gray-400"></i>
      </template>
    </a-result>

    <!-- 已开通但还没建 → 大按钮一键生成 -->
    <a-card v-else-if="!loading && !site" class="empty-card">
      <div class="empty-card__inner">
        <div class="empty-card__icon">🏠</div>
        <h2 class="empty-card__title">{{ authStore.readOnly ? '当前还没有官网' : '还没有官网,30 秒生成一个' }}</h2>
        <p class="empty-card__desc">
          选一套行业模板 · 让 AI 基于企业资料和知识库自动填充文案与配图 · 后续随时进编辑器调整。
        </p>
        <a-button v-if="authStore.canManage" type="primary" size="large" @click="openCreate">
          <template #icon><i class="i-mdi-creation" /></template>
          立即生成我的官网
        </a-button>
      </div>
    </a-card>

    <!-- 已有 → 仪表盘 -->
    <template v-else-if="site">
      <a-row :gutter="16">
        <a-col :xs="24" :lg="16">
          <a-card class="site-hero">
            <div class="site-hero__head">
              <div>
                <div class="site-hero__name">{{ site.name }}</div>
                <a-tag :color="site.status === 'published' ? 'green' : 'default'" class="mt-1">
                  {{ site.status === 'published' ? '已发布' : '草稿' }}
                </a-tag>
                <a-tag v-if="site.custom_domain && site.domain_verified_at" color="blue">域名已校验</a-tag>
              </div>
              <a-space>
                <a-button @click="openPreview">访问站点</a-button>
                <a-button v-if="authStore.canManage" type="primary" @click="goEdit">
                  <template #icon><i class="i-mdi-pencil" /></template>
                  进入编辑器
                </a-button>
              </a-space>
            </div>

            <a-divider style="margin: 16px 0" />

            <div class="site-hero__urls">
              <div class="url-row">
                <span class="url-label">平台默认地址</span>
                <a :href="defaultURL" target="_blank" @click="onUrlClick($event)">{{ defaultURL }}</a>
                <a-button size="small" type="link" @click="copy(defaultURL)">复制</a-button>
              </div>
              <div v-if="site.custom_domain" class="url-row">
                <span class="url-label">自定义域名</span>
                <a :href="customURL" target="_blank" @click="onUrlClick($event)">{{ customURL }}</a>
                <a-button size="small" type="link" @click="copy(customURL)">复制</a-button>
              </div>
              <div class="url-row">
                <span class="url-label">模板</span>
                <span>{{ site.template_code || 'general' }}</span>
              </div>
              <div class="url-row">
                <span class="url-label">最近更新</span>
                <span class="text-gray-500">{{ formatTime(site.updated_at) }}</span>
              </div>
            </div>
          </a-card>

          <!-- 快捷入口:两行三列 -->
          <a-card title="快捷操作" size="small" class="mt-3">
            <a-row :gutter="12">
              <a-col :xs="12" :sm="12" :md="8" v-for="a in actions" :key="a.key">
                <a class="quick-action" @click="a.go">
                  <div class="quick-action__icon"><component :is="a.icon" /></div>
                  <div class="quick-action__name">{{ a.name }}</div>
                  <div class="quick-action__desc">{{ a.desc }}</div>
                </a>
              </a-col>
            </a-row>
          </a-card>
        </a-col>

        <a-col :xs="24" :lg="8">
          <a-card title="数据概览" size="small" class="mb-3">
            <a-row :gutter="8">
              <a-col :span="12">
                <a-statistic title="已发布文章" :value="stats.articles" />
              </a-col>
              <a-col :span="12">
                <a-statistic title="内容专题" :value="stats.collections" />
              </a-col>
              <a-col :span="12" class="mt-3">
                <a-statistic title="累计留资" :value="stats.leads" />
              </a-col>
              <a-col :span="12" class="mt-3">
                <a-statistic title="AI 客服会话" :value="stats.chatSessions" />
              </a-col>
            </a-row>
          </a-card>

          <a-card title="官网状态" size="small">
            <!-- 简化为二态:线上(published) ↔ 关闭(draft/suspended)
                 业务上"草稿"和"暂停"对企业是一回事 = 访客看不到。
                 内部保留三态,admin/超管可以走细粒度;企业 portal 不暴露 -->
            <div class="status-switch">
              <div class="status-switch__left">
                <a-switch
                  v-if="authStore.canManage"
                  :checked="isLive"
                  :loading="publishing || unpublishing"
                  size="default"
                  @change="onToggleLive"
                />
                <div class="status-switch__label">
                  <div class="status-switch__title">{{ isLive ? '官网已上线' : '官网已关闭' }}</div>
                  <div class="status-switch__desc">
                    {{ isLive
                      ? '访客可正常访问'
                      : (certBlocked ? '需先完成企业认证才能上线官网' : '访客访问会 404,数据保留可随时恢复') }}
                  </div>
                </div>
              </div>
              <a-tag :color="isLive ? 'green' : 'default'">{{ isLive ? '线上' : '关闭' }}</a-tag>
            </div>

            <a-divider style="margin: 16px 0" />

            <div class="locked-tip">
              <LockOutlined />
              每个企业仅 1 个官网,官网作为企业门面不可删除。如需停用,直接关闭开关即可。
            </div>
          </a-card>
        </a-col>
      </a-row>
    </template>

    <a-spin v-if="loading" :spinning="true" style="display:block;text-align:center;padding:48px" />

    <!-- 新建站点对话框:三步走 1.选模板 2.填基础信息 3.AI 生成 -->
    <a-modal v-if="authStore.canManage" v-model:open="createOpen" title="新建企业 AI 官网" width="880px" :footer="null" :destroy-on-close="true">
      <a-steps :current="step" size="small" class="mb-3">
        <a-step title="选模板" />
        <a-step title="基础信息" />
        <a-step title="生成" />
      </a-steps>

      <div v-if="step === 0">
        <a-radio-group v-model:value="form.template_code" class="tpl-grid">
          <a-radio v-for="t in templates" :key="t.code" :value="t.code" class="tpl-card">
            <div class="tpl-card__title">{{ t.name }}</div>
            <div class="tpl-card__industry">{{ t.industry }}</div>
            <div class="tpl-card__desc">{{ t.description }}</div>
            <div class="tpl-card__meta">{{ t.page_count }} 个页面</div>
          </a-radio>
          <a-radio :value="''" class="tpl-card tpl-card--ai">
            <div class="tpl-card__title">🪄 让 AI 推荐</div>
            <div class="tpl-card__desc">基于企业资料和业务线索自动选最贴的模板</div>
          </a-radio>
        </a-radio-group>
        <div class="text-right mt-3">
          <a-button type="primary" @click="step = 1">下一步</a-button>
        </div>
      </div>

      <div v-if="step === 1">
        <a-form layout="vertical">
          <a-form-item label="站点名称" required>
            <a-input v-model:value="form.name" placeholder="例如:公司官网" />
          </a-form-item>
          <a-form-item>
            <div class="text-xs text-gray-400">
              <i class="i-mdi-information-outline" />
              访问网址由系统自动生成,无需填写;生成后可在「设置」里一键复制,也可随时绑定自有域名。
            </div>
          </a-form-item>
          <a-form-item label="转化目标(可空)">
            <a-select v-model:value="form.goal_id" placeholder="选择转化目标" allow-clear :options="goalOptions" />
          </a-form-item>
          <a-form-item v-if="!form.template_code" label="业务线索(给 AI 选模板用)">
            <a-textarea v-model:value="form.hint" :rows="3" placeholder="一句话告诉 AI 你的业务、目标客户、想覆盖的赛道" />
          </a-form-item>
        </a-form>
        <div class="text-right mt-3">
          <a-space>
            <a-button @click="step = 0">上一步</a-button>
            <a-button type="primary" @click="doGenerate" :loading="generating">让 AI 生成站点</a-button>
          </a-space>
        </div>
      </div>

      <div v-if="step === 2">
        <a-result v-if="result" status="success" :title="`已生成「${result.site.name}」`"
          :sub-title="`基于模板 ${result.template_code} · 即将进入编辑器`">
          <template #extra>
            <a-button type="primary" @click="goAfterCreate">进入编辑器</a-button>
            <a-button @click="openPreviewResult">访问站点</a-button>
            <a-button @click="closeCreate">先不进</a-button>
          </template>
        </a-result>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, markRaw, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import {
  EditOutlined, SettingOutlined, ProfileOutlined, MailOutlined,
  RobotOutlined, LinkOutlined, LockOutlined,
} from '@ant-design/icons-vue'

// markRaw 让 Vue 不把 component 转成 reactive proxy,避免 <component :is> 在 proxy 包裹下渲染失败
const iconEdit = markRaw(EditOutlined)
const iconSet = markRaw(SettingOutlined)
const iconCol = markRaw(ProfileOutlined)
const iconMail = markRaw(MailOutlined)
const iconBot = markRaw(RobotOutlined)
const iconLink = markRaw(LinkOutlined)
import PageHeader from '@/components/PageHeader.vue'
import { sitesApi, leadsApi, type Site, type SiteTemplate } from '@/api/sites'
import { conversionGoalsApi } from '@/api/conversionGoals'
import { chatApi } from '@/api/chat'
import { articlesApi } from '@/api/articles'
import { useAuthStore } from '@/stores/auth'
import { promptCertIfBlocked, runCertGated } from '@/utils/certGate'
import { formatDateTimeMinute } from '@/utils/dateTime'

const router = useRouter()
const authStore = useAuthStore()
// 认证未通过:上线(对外发布)受限。用于事前提示与上线开关引导。
const certBlocked = computed(() => authStore.certBlocked)

const loading = ref(true)
const site = ref<Site | null>(null)
const storefrontDisabled = ref(false)

const stats = reactive({
  articles: 0, collections: 0, leads: 0, chatSessions: 0,
})

const defaultURL = computed(() => site.value ? `${location.origin}/s/${site.value.slug}/` : '')
const customURL = computed(() => site.value?.custom_domain ? `https://${site.value.custom_domain}/` : '')

// 6 个 → 6 个(去掉「访问站点」,顶部 hero 已有同名按钮)。
// 「访问站点」复用顶部 hero 区,这里不重复;固定 6 个,排成 2 行 3 列(md=8)。
const actions = computed(() => {
  if (!site.value) return []
  const items = [
  { key: 'edit', icon: iconEdit, name: '编辑器', desc: '拖拽 / 改文案 / AI 帮我写', go: goEdit },
  { key: 'settings', icon: iconSet, name: '设置', desc: '主题 / 域名 / SEO / 备案', go: () => router.push(`/sites/${site.value!.id}/settings`) },
  { key: 'collections', icon: iconCol, name: '内容专题', desc: '配置 ArticleList 数据源', go: () => router.push('/article-collections') },
  { key: 'leads', icon: iconMail, name: '留资', desc: '客户提交的线索', go: () => router.push('/leads') },
  { key: 'chat', icon: iconBot, name: 'AI 客服', desc: '配置 / 会话回放', go: () => router.push('/chat-settings') },
  { key: 'categories', icon: iconLink, name: '文章分类', desc: '管理文章分类用于过滤', go: () => router.push('/article-categories') },
  ]
  return authStore.readOnly
    ? items.filter((item) => ['collections', 'leads', 'categories'].includes(item.key))
    : items
})

async function reload() {
  loading.value = true
  try {
    try {
      const { data } = await sitesApi.storefrontStatus()
      storefrontDisabled.value = !data.enabled
    } catch { storefrontDisabled.value = false }
    if (storefrontDisabled.value) {
      loading.value = false
      return
    }
    const { data } = await sitesApi.list({ page_size: 1 })
    site.value = data.items[0] || null
    if (site.value) loadStats()
  } finally {
    loading.value = false
  }
}

async function loadStats() {
  if (!site.value) return
  try {
    const [art, leadRes, sess] = await Promise.all([
      articlesApi.list({ status: 'published', page_size: 1 }).catch(() => ({ data: { total: 0 } })),
      leadsApi.list({ site_id: site.value.id, page_size: 1 }).catch(() => ({ data: { total: 0 } })),
      chatApi.listSessions({ site_id: site.value.id, page_size: 1 }).catch(() => ({ data: { total: 0 } })),
    ])
    stats.articles = (art.data as any).total || 0
    stats.leads = (leadRes.data as any).total || 0
    stats.chatSessions = (sess.data as any).total || 0
    const c = await sitesApi.listCollections(site.value.id).catch(() => ({ data: { items: [] } }))
    stats.collections = (c.data.items || []).length
  } catch { /* ignore */ }
}

function copy(s: string) {
  navigator.clipboard?.writeText(s).then(() => message.success('已复制'))
}
const formatTime = (value: string) => formatDateTimeMinute(value, '')
function goEdit() { if (site.value) router.push(`/sites/${site.value.id}/edit`) }
// 草稿站点对外渲染必然 404(GetSiteForPublic 只返回 published)。访问前判状态,给场景化引导,
// 不把企业自己甩到无差别的对外 404。
function openPreview() {
  if (!site.value) return
  if (site.value.status !== 'published') {
    message.info(certBlocked.value
      ? '官网尚未上线:未认证企业需先完成企业认证,再用上方开关上线后才能对外访问'
      : '官网尚未上线:打开「官网已上线」开关后才能对外访问')
    return
  }
  window.open(defaultURL.value, '_blank')
}
// 平台默认地址 / 自定义域名链接:草稿态点击会落到对外 404,拦下并给场景化引导(URL 文本仍可复制)。
function onUrlClick(e: MouseEvent) {
  if (site.value && site.value.status !== 'published') {
    e.preventDefault()
    message.info(certBlocked.value
      ? '官网尚未上线:未认证企业需先完成企业认证,再用上方开关上线后才能对外访问'
      : '官网尚未上线:打开「官网已上线」开关后才能对外访问')
  }
}

// ── 二态切换 · 线上 ↔ 关闭 ──
// 内部仍有 draft/published/suspended 三态(admin/超管侧可控),企业 portal 简化为开关。
const publishing = ref(false)
const unpublishing = ref(false)
const isLive = computed(() => site.value?.status === 'published')

async function onToggleLive(v: boolean) {
  if (!site.value) return
  if (v) {
    // 事前门控:未认证企业上线必被后端拦,这里先弹"去认证"引导,不白跑一次请求。
    // 开关是受控的(:checked=isLive),isLive 不变则视觉停在"关",无需手动回滚。
    if (promptCertIfBlocked(authStore.tenant?.cert_status, router)) return
    publishing.value = true
    try {
      // runCertGated:带 X-Silent + 命中认证门禁弹"去认证"Modal,与编辑器/设置页发布同款体验。
      const res = await runCertGated(
        (cfg) => sitesApi.publish(site.value!.id, undefined, cfg),
        router,
        '上线失败',
      )
      if (!res) return
      message.success('官网已上线,访客可访问')
      reload()
    } finally { publishing.value = false }
  } else {
    unpublishing.value = true
    try {
      // 关闭统一走 draft;suspended 留给 admin 后台对违规企业用
      await sitesApi.unpublish(site.value.id, 'draft')
      message.success('官网已关闭')
      reload()
    } finally { unpublishing.value = false }
  }
}

// ── 新建流程(空态时用) ──
const createOpen = ref(false)
const step = ref(0)
const form = reactive({
  template_code: '',
  name: '',
  hint: '',
  goal_id: undefined as number | undefined,
})
const templates = ref<SiteTemplate[]>([])
const generating = ref(false)
const result = ref<{ site: Site; template_code: string } | null>(null)
const goalOptions = ref<{ value: number; label: string }[]>([])

function openCreate() {
  step.value = 0
  form.template_code = ''
  form.name = ''
  form.hint = ''
  form.goal_id = undefined
  result.value = null
  createOpen.value = true
  loadTemplates()
  loadGoals()
}
function closeCreate() { createOpen.value = false }
async function loadTemplates() {
  if (templates.value.length) return
  const { data } = await sitesApi.listTemplates()
  templates.value = data.items
}
async function loadGoals() {
  try {
    const { data } = await conversionGoalsApi.list()
    // 立门面的 AI 生成会把转化目标拼进站点 CTA;没填 contact_result 的目标
    // 会让 LLM 编出"加微信:XXX"这种假联系方式,这里直接剔除。
    goalOptions.value = (data.items || [])
      .filter((g) => (g.contact_result || '').trim())
      .map((g) => ({ value: g.id, label: g.name }))
  } catch { goalOptions.value = [] }
}
async function doGenerate() {
  if (!form.name) { message.warning('请填站点名称'); return }
  generating.value = true
  try {
    const { data } = await sitesApi.aiGenerate({
      template_code: form.template_code || undefined,
      name: form.name,
      hint: form.hint || undefined,
      goal_id: form.goal_id,
    })
    result.value = data
    step.value = 2
    reload()
  } finally { generating.value = false }
}
function goAfterCreate() {
  if (!result.value) return
  createOpen.value = false
  router.push(`/sites/${result.value.site.id}/edit`)
}
function openPreviewResult() {
  if (!result.value) return
  // 刚 AI 生成的站点是草稿,直接对外访问会 404。引导进编辑器调整后再上线,而非甩到 404。
  message.info('官网已生成为草稿,进入编辑器调整后上线,才能对外访问')
  createOpen.value = false
  router.push(`/sites/${result.value.site.id}/edit`)
}

onMounted(reload)
</script>

<style scoped>
.empty-card { text-align: center; }
.empty-card__inner { padding: 56px 24px; max-width: 540px; margin: 0 auto; }
.empty-card__icon { font-size: 64px; margin-bottom: 16px; }
.empty-card__title { font-size: 22px; margin: 0 0 12px 0; }
.empty-card__desc { color: var(--g-text-3); margin: 0 0 28px 0; line-height: 1.7; }

.site-hero__head { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
.site-hero__name { font-size: 22px; font-weight: 600; }
.site-hero__urls { display: flex; flex-direction: column; gap: 10px; }
.url-row { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; font-size: 14px; }
.url-label { color: var(--g-text-3); width: 90px; flex-shrink: 0; }
.url-row a { color: var(--g-primary); word-break: break-all; }

.quick-action {
  display: block; padding: 14px 12px; border: 1px solid var(--g-border-light);
  border-radius: 10px; background: var(--g-bg-card); text-align: center; cursor: pointer;
  transition: all .15s; margin-bottom: 12px; color: var(--g-text-2);
}
.quick-action:hover { border-color: var(--g-primary); transform: translateY(-2px); box-shadow: var(--g-shadow-md); }
.quick-action:hover .quick-action__icon { background: var(--g-primary); color: #fff; }
.quick-action__icon {
  width: 44px; height: 44px; margin: 0 auto 10px;
  display: flex; align-items: center; justify-content: center;
  background: var(--g-primary-bg-2); color: var(--g-primary);
  border-radius: 10px; font-size: 20px;
  transition: all .15s;
}
.quick-action__name { font-weight: 600; font-size: 14px; }
.quick-action__desc { font-size: 12px; color: var(--g-text-4); margin-top: 2px; }

.status-switch { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.status-switch__left { display: flex; align-items: center; gap: 12px; }
.status-switch__title { font-weight: 600; font-size: 14px; line-height: 1.3; }
.status-switch__desc { font-size: 12px; color: var(--g-text-4); margin-top: 2px; }

.locked-tip {
  display: flex; align-items: center; gap: 6px;
  font-size: 12px; color: var(--g-text-4);
  background: var(--g-bg-subtle); padding: 8px 12px; border-radius: 6px;
}
.locked-tip :deep(.anticon) { font-size: 13px; }

.tpl-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; width: 100%; }
.tpl-grid :deep(.ant-radio-wrapper) { margin: 0; }
.tpl-card { display: block; padding: 16px; border: 2px solid var(--g-border-light); border-radius: 12px; cursor: pointer; transition: all .15s; }
.tpl-card :deep(.ant-radio) { position: absolute; right: 12px; top: 12px; }
.tpl-card:has(:checked) { border-color: var(--g-primary); background: var(--g-primary-bg-2); }
.tpl-card__title { font-weight: 600; margin-bottom: 4px; }
.tpl-card__industry { font-size: 12px; color: var(--g-text-3); margin-bottom: 8px; }
.tpl-card__desc { font-size: 13px; color: var(--g-text-3); line-height: 1.5; min-height: 36px; }
.tpl-card__meta { margin-top: 8px; font-size: 12px; color: var(--g-text-4); }
.tpl-card--ai { background: linear-gradient(135deg, #f0f9ff 0%, #fef3ec 100%); }
@media (max-width: 768px) {
  .tpl-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 480px) {
  .empty-card__inner { padding: 36px 12px; }
  .site-hero__head { align-items: stretch; flex-direction: column; }
  .url-row { align-items: flex-start; flex-direction: column; gap: 4px; }
  .url-label { width: auto; }
  .status-switch { align-items: flex-start; }
  .tpl-grid { grid-template-columns: 1fr; }
}
</style>
