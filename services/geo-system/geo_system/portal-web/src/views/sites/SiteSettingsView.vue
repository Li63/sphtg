<template>
  <div class="page-wrap">
    <PageHeader eyebrow="05 官网与获客" :title="site?.name || '站点设置'" subtitle="域名 / 主题 / SEO 全局" />

    <!-- 未开通「立门面」:展示友好空态,不去拉受 StorefrontGate 保护的 /sites/:id(否则 403) -->
    <a-result v-if="storefrontDisabled" status="info" title="「官网与获客」功能未开通"
      sub-title="请联系平台运营开通后再使用企业 AI 官网、文章集合、AI 客服与留资功能。">
      <template #icon>
        <i class="i-mdi-storefront-outline text-5xl text-gray-400"></i>
      </template>
    </a-result>

    <a-spin v-else :spinning="loading">
      <a-row :gutter="16">
        <a-col :xs="24" :lg="16">
          <a-card title="基础信息" class="mb-3">
            <a-form layout="vertical" :model="form">
              <a-form-item label="站点名称" required>
                <a-input v-model:value="form.name" />
              </a-form-item>
              <a-row :gutter="16">
                <a-col :span="12">
                  <a-form-item label="访问地址">
                    <a-input-group compact>
                      <a-input :value="publicURL" readonly style="width: calc(100% - 132px)" />
                      <a-tooltip title="复制网址">
                        <a-button @click="copyPublicURL">
                          <template #icon><i class="i-mdi-content-copy" /></template>
                        </a-button>
                      </a-tooltip>
                      <a-button @click="onPreview">
                        <template #icon><i class="i-mdi-open-in-new" /></template>
                        打开
                      </a-button>
                    </a-input-group>
                    <div class="text-xs text-gray-400 mt-1">系统自动分配,无需配置。想用自己的域名见下方「自定义域名」。</div>
                  </a-form-item>
                </a-col>
                <a-col :span="12">
                  <a-form-item label="官网状态">
                    <a-switch
                      :checked="form.status === 'published'"
                      @change="(v: boolean) => form.status = v ? 'published' : 'draft'"
                    />
                    <span class="ml-2 text-sm">{{ form.status === 'published' ? '已上线' : '已关闭' }}</span>
                    <div class="text-xs text-gray-400 mt-1">关闭后访客访问会 404,数据保留</div>
                  </a-form-item>
                </a-col>
              </a-row>
            </a-form>
          </a-card>

          <a-card title="域名 · 自定义域名" class="mb-3">
            <a-form layout="vertical">
              <a-form-item label="自定义域名">
                <a-input-group compact>
                  <a-input v-model:value="form.custom_domain" placeholder="如 www.your-company.com" style="width: calc(100% - 96px)" />
                  <a-button :loading="verifying" :disabled="!form.custom_domain" @click="onVerifyDomain">校验</a-button>
                </a-input-group>

                <!-- 关键提示:告诉企业 CNAME 指向哪 -->
                <div v-if="cnameTarget" class="cname-hint">
                  <div class="cname-hint__head">📌 DNS 配置说明</div>
                  <div class="cname-hint__row">
                    请在域名服务商(阿里云/腾讯云/Cloudflare/...)给您的域名添加一条
                    <strong>CNAME 记录</strong>:
                  </div>
                  <div class="cname-hint__row code-row">
                    <div class="code-row__col">
                      <div class="code-row__label">记录值(主机)</div>
                      <code>{{ form.custom_domain || 'www' }}</code>
                    </div>
                    <span class="code-row__arrow">→</span>
                    <div class="code-row__col">
                      <div class="code-row__label">CNAME 指向</div>
                      <code>{{ cnameTarget }}</code>
                      <a-button size="small" type="link" @click="copyCname">复制</a-button>
                    </div>
                  </div>
                  <div class="cname-hint__row text-xs text-gray-400 mt-1">
                    DNS 生效一般需要 1-30 分钟。生效后点上方「校验」按钮,平台会自动签发 HTTPS 证书。
                  </div>
                </div>
                <a-alert v-else type="warning" show-icon class="mt-2"
                  message="平台尚未配置 CNAME 目标域名,请联系运维补 system_settings.storefront_cname_target" />

                <a-alert v-if="verifyResult" :type="verifyResult.ok ? 'success' : 'warning'" class="mt-2" show-icon
                  :message="verifyResult.ok ? `校验通过 · CNAME=${verifyResult.cname || '直 A 记录'}` : verifyResult.error" />

                <!-- 证书签发状态 + 预计签发时间(后端据「已发布 + ICP + DNS 校验资格 + 证书落盘」推导) -->
                <div v-if="form.custom_domain && tls" class="tls-panel" :class="`tls-panel--${tlsTone}`">
                  <div class="tls-panel__head">
                    <a-tag :color="tlsTagColor">{{ tls.label }}</a-tag>
                    <span v-if="tls.state === 'issuing'" class="tls-panel__meta">
                      <template v-if="etaMins !== null">预计还需 ≤{{ etaMins }} 分钟</template>
                      <template v-else>预计 10 分钟内完成</template>
                      <template v-if="waitedMins !== null">(已等待 {{ waitedMins }} 分钟)</template>
                    </span>
                    <span v-else-if="(tls.state === 'issued' || tls.state === 'manual') && tls.not_after" class="tls-panel__meta">
                      有效期至 {{ fmtDate(tls.not_after) }}<template v-if="tls.days_remaining != null">(剩 {{ tls.days_remaining }} 天)</template>
                    </span>
                    <a-button type="link" size="small" :loading="tlsLoading" @click="loadTls">刷新</a-button>
                  </div>
                  <div class="tls-panel__hint">{{ tls.hint }}</div>
                </div>
              </a-form-item>
              <a-form-item label="ICP 备案号">
                <a-input v-model:value="form.icp_number" placeholder="国内合规要求,自定义域名上线前必填" />
                <div class="text-xs text-gray-400 mt-1">访客通过自定义域名访问官网时,页脚展示此备案号(点击跳工信部备案系统)</div>
              </a-form-item>
              <a-form-item label="公安网备号">
                <a-input v-model:value="form.gongan_beian" placeholder="如 京公网安备 11010802012345号(选填)" />
                <div class="text-xs text-gray-400 mt-1">填写后官网页脚展示警徽图标,并自动生成公安备案查询链接</div>
              </a-form-item>
            </a-form>
          </a-card>

          <a-card title="主题 · 颜色基调">
            <div class="card-help">
              主题决定整站的"颜色基调"。下方「风格」决定字体粗细 / 圆角 / 阴影 / 分隔的"质感",
              两者正交,可任意组合。
            </div>
            <div class="theme-grid">
              <label v-for="t in themes" :key="t.id" class="theme-card2"
                :class="{ active: form.theme_id === t.id }">
                <input type="radio" :value="t.id" v-model="form.theme_id" class="theme-card2__radio" />
                <div class="theme-card2__preview" :style="cardStyle(t)">
                  <div class="theme-card2__bar" :style="{ background: t.tokens?.primary || '#3b82f6' }"></div>
                  <div class="theme-card2__sample">
                    <div class="theme-card2__title-text" :style="{ color: t.tokens?.text || '#0f172a' }">Aa 标题</div>
                    <div class="theme-card2__body-text" :style="{ color: t.tokens?.text_muted || '#64748b' }">正文样例</div>
                    <div class="theme-card2__btn" :style="{ background: t.tokens?.primary || '#3b82f6', color: t.tokens?.primary_text || '#fff' }">按钮</div>
                  </div>
                </div>
                <div class="theme-card2__meta">
                  <div class="theme-card2__name">{{ t.name }}</div>
                  <div class="theme-card2__industry">{{ t.industry }}</div>
                </div>
              </label>
            </div>
          </a-card>

          <a-card title="文章页布局" class="mt-3">
            <div class="card-help">
              站点上发布的文章详情页(/articles/xxx)用哪种排版。封面、目录、相关文章、
              图片占位治理都由这里决定。
            </div>
            <div class="article-grid">
              <label v-for="a in articleLayoutOptions" :key="a.code" class="article-card"
                :class="{ active: form.article_layout === a.code }">
                <input type="radio" :value="a.code" v-model="form.article_layout" class="article-card__radio" />
                <div class="article-card__preview" v-html="a.mockup"></div>
                <div class="article-card__meta">
                  <div class="article-card__name">{{ a.label }}</div>
                  <div class="article-card__desc">{{ a.desc }}</div>
                </div>
              </label>
            </div>
          </a-card>

          <a-card title="风格 · 字体 / 圆角 / 阴影质感" class="mt-3">
            <div class="card-help">
              叠加在主题之上,不影响颜色。例如"医美主题(粉色)+ 极简风格"会变成细字重无阴影的粉色极简风。
            </div>
            <div class="style-grid">
              <label v-for="s in styleOptions" :key="s.code" class="style-card"
                :class="{ active: form.style_preset === s.code }">
                <input type="radio" :value="s.code" v-model="form.style_preset" class="style-card__radio" />
                <div class="style-card__preview" :style="s.preview">
                  <div class="style-card__title-text">Aa 标题</div>
                  <div class="style-card__body-text">正文文字样例</div>
                  <div class="style-card__btn" :style="s.btnPreview">按钮</div>
                </div>
                <div class="style-card__meta">
                  <div class="style-card__name">{{ s.label }}</div>
                  <div class="style-card__desc">{{ s.desc }}</div>
                </div>
              </label>
            </div>
          </a-card>
        </a-col>

        <a-col :xs="24" :lg="8">
          <a-card title="预览 + 操作" size="small">
            <a-statistic title="当前状态" :value="statusLabel" class="mb-3" />
            <a-space direction="vertical" style="width: 100%">
              <a-button type="primary" block @click="onSave" :loading="saving">保存</a-button>
              <a-button block @click="onPreview">访问站点</a-button>
              <a-button block @click="$router.push(`/sites/${siteId}/edit`)">进入编辑器</a-button>
              <a-button block @click="$router.push('/sites')">返回列表</a-button>
            </a-space>
          </a-card>
        </a-col>
      </a-row>
    </a-spin>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { handleCertGate } from '@/utils/certGate'
import { formatDate } from '@/utils/dateTime'
import PageHeader from '@/components/PageHeader.vue'
import { sitesApi, type Site, type Theme, type SiteStylePreset, type SiteArticleLayout, type DomainTLSStatus } from '@/api/sites'

// 文章页 5 个 layout 卡片。mockup 用纯 HTML+CSS 绘制,
// 每种布局都有明显的视觉特征(标题字号 / 内容栏宽 / 是否有封面 / 是否有侧栏 / 卡片化),
// 让运营一眼能看出区别,不依赖任何图片资源。
const articleLayoutOptions: Array<{ code: SiteArticleLayout; label: string; desc: string; mockup: string }> = [
  {
    code: 'narrow', label: '窄栏',
    desc: '760px 单栏居中,中小企业资讯通用',
    mockup: `
      <div class="al-mock al-mock--narrow">
        <div class="al-page">
          <div class="al-title al-title--md"></div>
          <div class="al-meta"></div>
          <div class="al-line"></div>
          <div class="al-line"></div>
          <div class="al-line al-line--short"></div>
          <div class="al-line"></div>
          <div class="al-line al-line--short"></div>
        </div>
      </div>`,
  },
  {
    code: 'wide', label: '宽栏',
    desc: '1080px + 大字号,适合长文 / 视觉案例',
    mockup: `
      <div class="al-mock al-mock--wide">
        <div class="al-page">
          <div class="al-title al-title--lg"></div>
          <div class="al-meta"></div>
          <div class="al-line al-line--thick"></div>
          <div class="al-line al-line--thick"></div>
          <div class="al-line al-line--thick al-line--short"></div>
        </div>
      </div>`,
  },
  {
    code: 'sidebar_right', label: '正文 + 侧栏',
    desc: '右侧自动目录 / 相关文章,知识库 / 深度文',
    mockup: `
      <div class="al-mock al-mock--sidebar">
        <div class="al-page al-page--main">
          <div class="al-title al-title--md"></div>
          <div class="al-line"></div>
          <div class="al-line"></div>
          <div class="al-line al-line--short"></div>
          <div class="al-line"></div>
        </div>
        <div class="al-page al-page--aside">
          <div class="al-aside-title"></div>
          <div class="al-aside-item"></div>
          <div class="al-aside-item"></div>
          <div class="al-aside-item"></div>
        </div>
      </div>`,
  },
  {
    code: 'magazine', label: '杂志型',
    desc: '大封面铺顶 + 标题盖图 + drop-cap,媒体型',
    mockup: `
      <div class="al-mock al-mock--magazine">
        <div class="al-page">
          <div class="al-cover">
            <div class="al-cover-title"></div>
          </div>
          <div class="al-mag-body">
            <div class="al-drop"></div>
            <div class="al-mag-lines">
              <div class="al-line"></div>
              <div class="al-line"></div>
              <div class="al-line al-line--short"></div>
            </div>
          </div>
        </div>
      </div>`,
  },
  {
    code: 'card_stack', label: '卡片堆叠',
    desc: '分块卡片(摘要 / 正文 / CTA),移动优先',
    mockup: `
      <div class="al-mock al-mock--stack">
        <div class="al-stack-card al-stack-card--sm">
          <div class="al-line al-line--short"></div>
          <div class="al-line al-line--short"></div>
        </div>
        <div class="al-stack-card al-stack-card--lg">
          <div class="al-title al-title--sm"></div>
          <div class="al-line"></div>
          <div class="al-line"></div>
          <div class="al-line al-line--short"></div>
        </div>
        <div class="al-stack-card al-stack-card--cta">
          <div class="al-cta-btn"></div>
        </div>
      </div>`,
  },
]

// 5 套风格预设的预览样式(只覆盖质感字段,颜色用站点 theme 主色由 CSS variable 接管,
// 此处预览用占位深蓝)。preview / btnPreview 是给卡片预览用,不影响真站点。
const styleOptions: Array<{
  code: SiteStylePreset
  label: string
  desc: string
  preview: Record<string, string>
  btnPreview: Record<string, string>
}> = [
  {
    code: 'business_gray', label: '商务沉稳',
    desc: '默认风格,实色字 + 中等圆角 + 软阴影。B2B / 金融 / 法律首选',
    preview: { fontWeight: '700', borderRadius: '8px', boxShadow: '0 4px 12px rgba(15,23,42,.06)' },
    btnPreview: { borderRadius: '8px' },
  },
  {
    code: 'tech_blue', label: '科技专业',
    desc: '更重字重 + 强阴影 + 大圆角。SaaS / 科技 / 数据产品',
    preview: { fontWeight: '800', borderRadius: '12px', boxShadow: '0 8px 24px rgba(15,23,42,.10)' },
    btnPreview: { borderRadius: '12px' },
  },
  {
    code: 'minimal', label: '极简白',
    desc: '细字重 + 直角 + 无阴影。设计 / 摄影 / 高端品牌',
    preview: { fontWeight: '500', borderRadius: '0px', boxShadow: 'none', border: '1px solid #e2e8f0' },
    btnPreview: { borderRadius: '0', fontWeight: '500' },
  },
  {
    code: 'warm', label: '温暖暖色',
    desc: '中等字重 + 超大圆角 + 暖阴影。餐饮 / 母婴 / 教育',
    preview: { fontWeight: '600', borderRadius: '16px', boxShadow: '0 6px 20px rgba(180,83,9,.10)' },
    btnPreview: { borderRadius: '16px' },
  },
  {
    code: 'illustration', label: '插画活力',
    desc: '重圆角 + 强阴影 + 虚线分隔。少儿 / 文创 / 营销活动',
    preview: { fontWeight: '800', borderRadius: '22px', boxShadow: '0 10px 28px rgba(67,56,202,.14)' },
    btnPreview: { borderRadius: '22px' },
  },
]

const route = useRoute()
const router = useRouter()
const siteId = Number(route.params.id)

const loading = ref(false)
const storefrontDisabled = ref(false)
const saving = ref(false)
const site = ref<Site | null>(null)
const themes = ref<Theme[]>([])

// 平台默认访问地址(系统自动分配的完整网址,只读展示给企业一键复制/打开)。
const publicURL = computed(() => site.value ? `${location.origin}/s/${site.value.slug}/` : '')
function copyPublicURL() {
  if (!publicURL.value) return
  navigator.clipboard?.writeText(publicURL.value).then(() => message.success('网址已复制'))
}

const form = reactive({
  name: '',
  status: 'draft' as Site['status'],
  custom_domain: '',
  icp_number: '',
  gongan_beian: '',
  theme_id: 0,
  // 站点级风格(质感叠加层)。空字符串保留兼容老站点(后端按 business_gray 兜底)
  style_preset: 'business_gray' as SiteStylePreset,
  // 文章页布局 — 不影响其他 block,只影响 /articles/:slug 详情页
  article_layout: 'narrow' as SiteArticleLayout,
})

const verifying = ref(false)
const verifyResult = ref<{ ok: boolean; cname?: string; error?: string } | null>(null)
const cnameTarget = ref('')

// 证书签发状态(签发中时轮询,直到出证/过期/转其它态)。
const tls = ref<DomainTLSStatus | null>(null)
const tlsLoading = ref(false)
let tlsTimer: ReturnType<typeof setTimeout> | null = null

const tlsTone = computed(() => {
  const s = tls.value?.state
  if (s === 'issued' || s === 'manual') return 'ok'
  if (s === 'issuing') return 'progress'
  if (s === 'delayed') return 'warn'
  return 'wait' // awaiting / unbound
})
const tlsTagColor = computed(
  () => ({ ok: 'green', progress: 'processing', warn: 'orange', wait: 'default' } as Record<string, string>)[tlsTone.value] || 'default',
)
const waitedMins = computed(() => {
  const w = tls.value?.waited_secs
  return w == null ? null : Math.floor(w / 60)
})
// 预计还需(分钟,上界):后端 eta_secs = cron 周期 + 余量 - 已等待,随等待递减。
const etaMins = computed(() => {
  const e = tls.value?.eta_secs
  return e == null ? null : Math.max(1, Math.ceil(e / 60))
})
const fmtDate = (value?: string) => formatDate(value, '')

// loadTls 拉取证书签发状态;据状态安排下一次轮询(签发中 10s / 偏慢 30s),直到出证/过期/转其它态。
async function loadTls() {
  if (!form.custom_domain) {
    tls.value = null
    if (tlsTimer) { clearTimeout(tlsTimer); tlsTimer = null }
    return
  }
  tlsLoading.value = true
  try {
    const { data } = await sitesApi.tlsStatus(siteId)
    tls.value = data
  } catch {
    /* 静默:状态查询失败不打断页面 */
  } finally {
    tlsLoading.value = false
  }
  if (tlsTimer) {
    clearTimeout(tlsTimer)
    tlsTimer = null
  }
  // 签发中 10s 轮询;偏慢(后台仍每 10 分钟重试)放慢到 30s,使最终出证也能自动刷新;其它态不轮询。
  const s = tls.value?.state
  const interval = s === 'issuing' ? 10000 : s === 'delayed' ? 30000 : 0
  if (interval > 0) tlsTimer = setTimeout(loadTls, interval)
}

async function loadCnameTarget() {
  try {
    const { data } = await sitesApi.storefrontStatus()
    cnameTarget.value = data.cname_target || ''
  } catch { cnameTarget.value = '' }
}
function copyCname() {
  if (!cnameTarget.value) return
  navigator.clipboard?.writeText(cnameTarget.value).then(() => message.success('已复制'))
}

async function onVerifyDomain() {
  if (!form.custom_domain) return
  // 先保证 custom_domain + icp_number 已落库,否则后端校验会拒
  if (!form.icp_number) {
    message.warning('请先填写 ICP 备案号再校验')
    return
  }
  await sitesApi.update(siteId, {
    custom_domain: form.custom_domain,
    icp_number: form.icp_number,
  })
  verifying.value = true
  verifyResult.value = null
  try {
    const { data } = await sitesApi.verifyDomain(siteId)
    verifyResult.value = data
    if (data.ok) message.success('DNS 已正确指向平台')
    void loadTls()
  } finally {
    verifying.value = false
  }
}

const statusLabel = computed(() => {
  return form.status === 'published' ? '已上线' : '已关闭'
})

async function reload() {
  loading.value = true
  try {
    const [siteResp, themesResp] = await Promise.all([
      sitesApi.get(siteId),
      sitesApi.listThemes(),
    ])
    site.value = siteResp.data
    themes.value = themesResp.data.items
    const settings = (siteResp.data.settings || {}) as Record<string, unknown>
    const stylePreset = (settings.style_preset as SiteStylePreset) || 'business_gray'
    const articleLayout = (settings.article_layout as SiteArticleLayout) || 'narrow'
    Object.assign(form, {
      name: siteResp.data.name,
      status: siteResp.data.status,
      custom_domain: siteResp.data.custom_domain || '',
      icp_number: siteResp.data.icp_number || '',
      gongan_beian: siteResp.data.gongan_beian || '',
      theme_id: siteResp.data.theme_id || themesResp.data.items[0]?.id || 0,
      style_preset: stylePreset,
      article_layout: articleLayout,
    })
  } finally {
    loading.value = false
  }
  void loadTls()
}

async function onSave() {
  if (!form.name.trim()) { message.warning('请填写站点名称'); return }
  if (form.custom_domain && !form.icp_number) {
    message.warning('自定义域名需要先填写 ICP 备案号')
    return
  }
  saving.value = true
  try {
    // 1. 基础字段保存(白名单字段,后端不接受时间戳类字段)
    await sitesApi.update(siteId, {
      name: form.name,
      custom_domain: form.custom_domain,
      icp_number: form.icp_number,
      gongan_beian: form.gongan_beian,
      theme_id: form.theme_id,
    })
    // 1.5 风格质感 + 文章布局走 PATCH /settings(避免覆盖 settings 里其他字段)
    await sitesApi.patchSettings(siteId, {
      style_preset: form.style_preset,
      article_layout: form.article_layout,
    })
    // 2. status 流转走专用 publish/unpublish 接口,保证 published_at 由后端写
    if (form.status === 'published' && site.value?.status !== 'published') {
      // 上线走认证门禁:未通过时弹"去认证"对话框(X-Silent 让全局拦截器不抢先弹)。
      try {
        await sitesApi.publish(siteId, undefined, { headers: { 'X-Silent': '1' } })
      } catch (e) {
        if (handleCertGate(e, router)) {
          saving.value = false
          return
        }
        throw e
      }
    } else if (form.status !== 'published' && site.value?.status === 'published') {
      await sitesApi.unpublish(siteId, form.status as 'draft' | 'suspended')
    } else if (form.status === 'suspended' && site.value?.status === 'draft') {
      // draft → suspended 也走 unpublish(它处理 draft / suspended 两个状态)
      await sitesApi.unpublish(siteId, 'suspended')
    } else if (form.status === 'draft' && site.value?.status === 'suspended') {
      await sitesApi.unpublish(siteId, 'draft')
    }
    message.success('已保存')
    reload()
  } finally {
    saving.value = false
  }
}

function onPreview() {
  // 草稿站点对外渲染必然 404(自定义域名同样只解析 published),未上线先给场景化引导。
  if (site.value?.status !== 'published') {
    message.info('官网尚未上线:打开上线开关(未认证企业需先完成企业认证)后才能对外访问')
    return
  }
  if (site.value?.custom_domain) {
    window.open(`https://${site.value.custom_domain}/`, '_blank')
    return
  }
  window.open(`/s/${site.value?.slug}/`, '_blank')
}

function cardStyle(t: Theme) {
  const tokens = t.tokens || {}
  return {
    background: tokens.bg || '#fff',
    fontFamily: tokens.font_family || 'system-ui, -apple-system, sans-serif',
    borderRadius: tokens.radius || '10px',
  }
}

onMounted(async () => {
  // 先探测「立门面」是否开通(接口挂在 StorefrontGate 之外):未开通则展示空态,
  // 不去拉受保护的 /sites/:id(否则 403)。直达 URL 也能被友好兜住,与其它 storefront 页一致。
  try {
    const { data } = await sitesApi.storefrontStatus()
    storefrontDisabled.value = !data.enabled
  } catch {
    storefrontDisabled.value = false
  }
  if (storefrontDisabled.value) return
  reload()
  loadCnameTarget()
})
onBeforeUnmount(() => {
  if (tlsTimer) clearTimeout(tlsTimer)
})
</script>

<style scoped>
.theme-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 12px;
}
.theme-card2 {
  display: block;
  position: relative;
  border: 2px solid var(--g-border-light);
  border-radius: 12px;
  overflow: hidden;
  cursor: pointer;
  transition: all .15s;
  background: var(--g-bg-card);
}
.theme-card2:hover { transform: translateY(-2px); box-shadow: var(--g-shadow-md); }
.theme-card2.active { border-color: var(--g-primary); }
.theme-card2.active::after {
  content: '✓';
  position: absolute; top: 8px; right: 8px;
  width: 22px; height: 22px;
  background: var(--g-primary); color: #fff;
  border-radius: 50%; display: flex; align-items: center; justify-content: center;
  font-size: 13px;
  z-index: 2;
}
.theme-card2__radio { position: absolute; opacity: 0; pointer-events: none; }
.theme-card2__preview { padding: 14px; height: 110px; overflow: hidden; }
.theme-card2__bar { width: 36px; height: 4px; border-radius: 2px; margin-bottom: 10px; }
.theme-card2__title-text { font-size: 15px; font-weight: 700; line-height: 1.2; margin-bottom: 4px; }
.theme-card2__body-text { font-size: 11px; line-height: 1.4; margin-bottom: 8px; }
.theme-card2__btn { display: inline-block; padding: 3px 10px; font-size: 11px; border-radius: 6px; font-weight: 500; }
.theme-card2__meta { padding: 10px 14px; border-top: 1px solid var(--g-border-light); background: var(--g-bg-subtle); }
.theme-card2__name { font-weight: 600; font-size: 13px; }
.theme-card2__industry { font-size: 11px; color: var(--g-text-4); margin-top: 2px; }

.card-help {
  font-size: 12px;
  color: var(--g-text-3);
  line-height: 1.55;
  margin-bottom: 14px;
  padding: 8px 12px;
  background: var(--g-bg-subtle, #f8fafc);
  border-left: 3px solid var(--g-primary, #2563eb);
  border-radius: 0 6px 6px 0;
}
.mt-3 { margin-top: 16px; }

.style-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 12px;
}
.style-card {
  display: block;
  position: relative;
  border: 2px solid var(--g-border-light);
  border-radius: 12px;
  overflow: hidden;
  cursor: pointer;
  transition: all .15s;
  background: var(--g-bg-card);
}
.style-card:hover { transform: translateY(-2px); box-shadow: var(--g-shadow-md); }
.style-card.active { border-color: var(--g-primary); }
.style-card.active::after {
  content: '✓';
  position: absolute; top: 8px; right: 8px;
  width: 22px; height: 22px;
  background: var(--g-primary); color: #fff;
  border-radius: 50%; display: flex; align-items: center; justify-content: center;
  font-size: 13px;
  z-index: 2;
}
.style-card__radio { position: absolute; opacity: 0; pointer-events: none; }
.style-card__preview {
  background: #fff; padding: 14px; height: 120px; overflow: hidden;
  display: flex; flex-direction: column; gap: 6px;
  /* preview / btnPreview 通过 inline style 注入,定义 font-weight / radius / shadow */
}
.style-card__title-text { font-size: 16px; line-height: 1.3; color: #0f172a; }
.style-card__body-text { font-size: 12px; line-height: 1.5; color: #64748b; }
.style-card__btn {
  display: inline-block; align-self: flex-start;
  padding: 5px 14px; font-size: 11.5px;
  background: #2563eb; color: #fff;
  margin-top: 4px;
}
.style-card__meta { padding: 10px 14px; border-top: 1px solid var(--g-border-light); background: var(--g-bg-subtle); }
.style-card__name { font-weight: 600; font-size: 13px; }
.style-card__desc { font-size: 11px; color: var(--g-text-4); margin-top: 2px; line-height: 1.5; }

/* 文章布局卡片(与 style-card 类似但卡内是 mock 占位图) */
.article-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(180px, 1fr)); gap: 12px; }
.article-card {
  display: block; position: relative;
  border: 2px solid var(--g-border-light); border-radius: 12px;
  overflow: hidden; cursor: pointer; transition: all .15s;
  background: var(--g-bg-card);
}
.article-card:hover { transform: translateY(-2px); box-shadow: var(--g-shadow-md); }
.article-card.active { border-color: var(--g-primary); }
.article-card.active::after {
  content: '✓'; position: absolute; top: 8px; right: 8px;
  width: 22px; height: 22px; background: var(--g-primary); color: #fff;
  border-radius: 50%; display: flex; align-items: center; justify-content: center;
  font-size: 13px; z-index: 2;
}
.article-card__radio { position: absolute; opacity: 0; pointer-events: none; }
.article-card__preview {
  height: 150px; padding: 12px;
  background: linear-gradient(180deg, #f1f5f9 0%, #e2e8f0 100%);
  display: flex; align-items: center; justify-content: center;
}
.article-card__meta { padding: 10px 14px; border-top: 1px solid var(--g-border-light); background: var(--g-bg-subtle); }
.article-card__name { font-weight: 600; font-size: 13px; }
.article-card__desc { font-size: 11px; color: var(--g-text-4); margin-top: 2px; line-height: 1.5; }

/* 文章布局 mockup 的样式不能放在 scoped 段:v-html 注入的 DOM 不带 [data-v-xxx],
 * scoped 编译后的属性选择器会失配。统一放到文件底部独立的 <style> 段(全局),
 * 用 .al- 前缀 + 全文件唯一确保不污染其他组件。 */

/* 证书签发状态面板 */
.tls-panel {
  margin-top: 10px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--g-border-light, #e5e7eb);
  background: #fafafa;
  border-left: 3px solid #d1d5db;
}
.tls-panel--ok { border-left-color: #16a34a; background: #f0fdf4; }
.tls-panel--progress { border-left-color: #2563eb; background: #eff6ff; }
.tls-panel--warn { border-left-color: #d97706; background: #fffbeb; }
.tls-panel--wait { border-left-color: var(--g-text-4); background: var(--g-bg-subtle); }
.tls-panel__head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.tls-panel__meta {
  font-size: 12px;
  color: #475569;
  font-variant-numeric: tabular-nums;
}
.tls-panel__hint {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-3);
  line-height: 1.6;
}

.cname-hint {
  margin-top: 10px;
  background: linear-gradient(135deg, #eff6ff 0%, #f0fdfa 100%);
  border: 1px solid #bfdbfe;
  border-radius: 10px;
  padding: 14px 16px;
}
.cname-hint__head { font-weight: 600; color: #1e40af; margin-bottom: 8px; font-size: 13px; }
.cname-hint__row { font-size: 13px; color: var(--g-text-2); line-height: 1.6; }
.code-row { display: flex; align-items: center; gap: 16px; margin-top: 10px; flex-wrap: wrap; }
.code-row__col { background: var(--g-bg-control); padding: 6px 12px; border: 1px solid var(--g-border-strong); border-radius: 6px; min-width: 0; flex: 1; }
.code-row__label { font-size: 11px; color: var(--g-text-4); margin-bottom: 2px; }
.code-row__col code { font-size: 13px; color: var(--g-text-1); word-break: break-all; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
.code-row__arrow { color: var(--g-primary); font-size: 18px; }
@media (max-width: 768px) {
  .theme-grid,
  .style-grid,
  .article-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 390px) {
  .theme-grid,
  .style-grid,
  .article-grid { grid-template-columns: 1fr; }
  .code-row { align-items: stretch; flex-direction: column; gap: 8px; }
  .code-row__arrow { transform: rotate(90deg); align-self: center; }
}
</style>

<!-- 文章布局 mockup 专用样式(非 scoped):因为通过 v-html 注入 DOM,
     scoped 编译会给 .al-* 类加 [data-v-xxx] 属性,而注入的 DOM 没有该属性导致样式失配。
     这些类名全文件唯一,放全局不会污染其他组件。 -->
<style>
.al-mock { width: 100%; height: 100%; display: flex; gap: 6px; align-items: stretch; justify-content: center; }
.al-page {
  background: #fff; border-radius: 3px; padding: 6px 7px;
  display: flex; flex-direction: column; gap: 3px;
  box-shadow: 0 1px 2px rgba(15,23,42,.06);
}
.al-title { background: #1e293b; border-radius: 2px; margin-bottom: 2px; }
.al-title--sm { height: 5px; width: 60%; }
.al-title--md { height: 7px; width: 70%; }
.al-title--lg { height: 10px; width: 80%; }
.al-meta { height: 3px; width: 35%; background: #cbd5e1; border-radius: 1px; margin-bottom: 3px; }
.al-line { height: 3px; width: 100%; background: #e2e8f0; border-radius: 1px; }
.al-line--thick { height: 5px; }
.al-line--short { width: 65%; }

/* 窄栏:760px 单栏居中 — 页面窄,字号普通 */
.al-mock--narrow .al-page { width: 65%; max-width: 80px; }

/* 宽栏:1080px + 大字号 — 页面宽,标题字号大,段落条更粗 */
.al-mock--wide .al-page { width: 90%; max-width: 110px; }

/* 正文+侧栏:左主区 + 右侧栏(目录) */
.al-mock--sidebar { gap: 4px; }
.al-mock--sidebar .al-page--main { flex: 1; max-width: 75px; }
.al-mock--sidebar .al-page--aside {
  width: 30px; gap: 4px; padding: 6px 5px;
  background: #f8fafc; border: 1px solid #e2e8f0; box-shadow: none;
}
.al-aside-title { height: 3px; width: 70%; background: #64748b; border-radius: 1px; margin-bottom: 2px; }
.al-aside-item { height: 6px; width: 100%; background: #e2e8f0; border-radius: 1px; }

/* 杂志型:大封面铺顶 + 标题盖图 + drop-cap */
.al-mock--magazine .al-page { width: 95%; max-width: 110px; padding: 0; overflow: hidden; }
.al-cover {
  height: 38px; width: 100%;
  background: linear-gradient(135deg, var(--g-primary, #3b82f6) 0%, #1e3a8a 100%);
  position: relative;
  display: flex; align-items: flex-end; padding: 5px 6px;
}
.al-cover-title { height: 5px; width: 60%; background: rgba(255,255,255,.92); border-radius: 1px; }
.al-mag-body { display: flex; gap: 5px; padding: 5px 6px; align-items: flex-start; }
.al-drop {
  width: 10px; height: 12px; flex: none;
  background: var(--g-primary, #3b82f6); border-radius: 1px;
}
.al-mag-lines { flex: 1; display: flex; flex-direction: column; gap: 2px; }

/* 卡片堆叠:分块卡片(摘要/正文/CTA),移动优先 */
.al-mock--stack {
  flex-direction: column; gap: 4px; max-width: 75px;
  align-items: stretch; justify-content: flex-start;
}
.al-stack-card {
  background: #fff; border-radius: 4px;
  padding: 4px 5px;
  display: flex; flex-direction: column; gap: 2px;
  box-shadow: 0 1px 3px rgba(15,23,42,.1);
}
.al-stack-card--sm { padding: 4px 5px; }
.al-stack-card--lg { padding: 6px 5px; gap: 3px; }
.al-stack-card--cta {
  align-items: center; justify-content: center;
  background: linear-gradient(90deg, var(--g-primary, #3b82f6), #2563eb);
}
.al-cta-btn { height: 5px; width: 50%; background: rgba(255,255,255,.85); border-radius: 2px; }
</style>
