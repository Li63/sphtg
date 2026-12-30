<template>
  <div class="branding-view">
    <PageHeader title="品牌与域名" description="配置白标品牌与访问域名；门户、浏览器标题和导出的 AI 报告会统一使用这里的品牌信息。" eyebrow="BRAND SYSTEM" />

    <a-spin :spinning="loading">
      <!-- 品牌信息 -->
      <SectionCard class="sec" title="品牌信息" description="用于门户、报告与控制台的品牌识别">
        <a-form layout="vertical">
          <a-form-item label="品牌名称">
            <a-input v-model:value="form.brand_name" placeholder="如:某某营销云" :maxlength="60" show-count />
          </a-form-item>
          <a-form-item label="品牌 Logo">
            <a-upload
              :show-upload-list="false"
              accept="image/png,image/jpeg"
              :before-upload="beforeUploadLogo"
            >
              <a-button :loading="uploadingLogo">
                <upload-outlined v-if="!uploadingLogo" />
                {{ form.logo_url ? '更换 Logo' : '上传 Logo' }}
              </a-button>
            </a-upload>
            <div class="upload-tip">仅支持 PNG/JPEG,≤2MB</div>
            <div v-if="form.logo_url" class="logo-preview">
              <img :src="form.logo_url" alt="logo 预览" @error="logoBroken = true" @load="logoBroken = false" />
              <span v-if="logoBroken" class="warn">图片无法加载,请检查地址</span>
            </div>
            <a-collapse ghost class="adv-collapse">
              <a-collapse-panel key="manual" header="或手动填写图片链接(高级)">
                <a-input v-model:value="form.logo_url" placeholder="https://你的域名/logo.png" />
              </a-collapse-panel>
            </a-collapse>
          </a-form-item>
          <a-button type="primary" :loading="savingBrand" @click="saveBrand">保存品牌</a-button>
        </a-form>
      </SectionCard>

      <!-- 二级域名 -->
      <SectionCard class="sec" title="二级域名" description="平台分配的免费访问地址">
        <p class="sec-sub">平台分配的免费二级域名,保存后即时生效(需平台主域已配置泛解析)。</p>
        <a-form layout="vertical">
          <a-form-item label="二级域名前缀">
            <a-input-group compact>
              <a-input v-model:value="form.subdomain" placeholder="如 acme" style="width: 220px" />
              <span class="suffix">.{{ baseDomain || '平台主域' }}</span>
            </a-input-group>
            <div v-if="form.subdomain && baseDomain" class="hint">
              完整访问地址:<code>https://{{ form.subdomain }}.{{ baseDomain }}/portal/</code>
            </div>
          </a-form-item>
          <a-button type="primary" :loading="savingSub" @click="saveSubdomain">保存二级域名</a-button>
        </a-form>
      </SectionCard>

      <!-- 自有域名 -->
      <SectionCard class="sec" title="自有域名" description="连接 DNS，并由平台自动签发或手动上传 HTTPS 证书">
        <p class="sec-sub">
          使用你自己的域名。请先在 DNS 服务商添加一条 <b>CNAME</b> 记录指向
          <code>{{ cnameTarget || baseDomain || '平台域名' }}</code>,保存后点「校验」。校验通过后,HTTPS 证书将由平台
          <b>自动签发</b>(后台每 10 分钟签一次,通常 10 分钟内完成);也可在下方<b>手动上传</b>你自己的证书。
        </p>
        <a-form layout="vertical">
          <a-form-item label="自有域名">
            <a-input v-model:value="form.custom_domain" placeholder="如 crm.yourcompany.com" style="width: 320px" />
            <a-tag v-if="form.domain_verified_at" color="green" class="ml">已校验</a-tag>
            <a-tag v-else-if="form.custom_domain" color="orange" class="ml">待校验</a-tag>
          </a-form-item>
          <a-space>
            <a-button type="primary" :loading="savingDomain" @click="saveCustomDomain">保存域名</a-button>
            <a-button :loading="verifying" :disabled="!form.custom_domain" @click="verifyDomain">校验 DNS</a-button>
          </a-space>
          <div v-if="verifyMsg" class="hint" :class="{ ok: verifyOk, bad: !verifyOk }">{{ verifyMsg }}</div>

          <!-- 证书签发状态 + 预计签发时间(后端据「DNS 校验资格 + 证书落盘」推导) -->
          <div v-if="form.custom_domain && tls" class="tls-panel" :class="`tls-panel--${tlsTone}`">
            <div class="tls-panel__head">
              <a-tag :color="tlsTagColor">{{ tls.label }}</a-tag>
              <span v-if="tls.state === 'issuing'" class="tls-panel__meta">
                <template v-if="etaMins !== null">预计还需 ≤{{ etaMins }} 分钟</template>
                <template v-else>预计 10 分钟内完成</template>
                <template v-if="waitedMins !== null">(已等待 {{ waitedMins }} 分钟)</template>
              </span>
              <span v-else-if="(tls.state === 'issued' || tls.state === 'manual') && tls.not_after" class="tls-panel__meta">
                有效期至 {{ formatDate(tls.not_after) }}<template v-if="tls.days_remaining != null">(剩 {{ tls.days_remaining }} 天)</template>
              </span>
              <a-button type="link" size="small" :loading="tlsLoading" @click="loadTls">刷新</a-button>
            </div>
            <div class="tls-panel__hint">{{ tls.hint }}</div>
          </div>
        </a-form>

        <!-- HTTPS 证书:手动上传(可选;默认平台自动签) -->
        <a-divider style="margin: 16px 0" />
        <div class="cert-head">
          <span class="cert-title">HTTPS 证书 · 手动上传(可选)</span>
        </div>
        <p class="sec-sub">
          默认由平台<b>自动签发并续期</b>(免维护),无需操作。
          如你已有自己的证书(如 EV/通配证书),可在此手动上传——上传后即以你的证书为准,平台不再自动签发。
        </p>
        <a-form layout="vertical">
          <a-form-item label="证书链(PEM,含完整证书链 fullchain)">
            <a-textarea
              v-model:value="certForm.fullchain"
              :rows="4"
              placeholder="-----BEGIN CERTIFICATE-----&#10;...&#10;-----END CERTIFICATE-----"
              :disabled="!form.custom_domain"
            />
          </a-form-item>
          <a-form-item label="私钥(PEM)">
            <a-textarea
              v-model:value="certForm.key"
              :rows="4"
              placeholder="-----BEGIN PRIVATE KEY-----&#10;...&#10;-----END PRIVATE KEY-----"
              :disabled="!form.custom_domain"
            />
          </a-form-item>
          <a-space>
            <a-button
              type="primary"
              :loading="uploadingCert"
              :disabled="!form.custom_domain || !certForm.fullchain || !certForm.key"
              @click="uploadCert"
            >
              上传证书
            </a-button>
            <a-popconfirm
              v-if="certUploaded"
              title="移除手动证书后将改回平台自动签发,确认?"
              ok-text="移除" cancel-text="取消" @confirm="removeCert"
            >
              <a-button :loading="removingCert" danger>移除手动证书(改回自动签)</a-button>
            </a-popconfirm>
          </a-space>
          <span v-if="!form.custom_domain" class="hint">请先保存自有域名后再上传证书。</span>
        </a-form>
      </SectionCard>

      <!-- 备案信息 -->
      <SectionCard class="sec" title="备案信息" description="仅在使用自有域名时展示给客户">
        <p class="sec-sub">
          填写你自己的备案号。当你的企业客户通过你的<b>自有域名</b>访问门户/官网时,页脚展示这里的备案号;
          仅用平台二级域名或未绑定自有域名时,页脚自动显示平台备案号(无需你填写)。
        </p>
        <a-form layout="vertical">
          <a-form-item label="ICP 备案号">
            <a-input v-model:value="form.icp_number" placeholder="如 京ICP备12345678号-1" :maxlength="64" />
            <div class="upload-tip">点击后跳转工信部备案系统 beian.miit.gov.cn</div>
          </a-form-item>
          <a-form-item label="公安网备号">
            <a-input v-model:value="form.gongan_beian" placeholder="如 京公网安备 11010802012345号" :maxlength="64" />
            <div class="upload-tip">系统自动提取其中数字生成公安备案查询链接,并展示警徽图标</div>
          </a-form-item>
          <a-button type="primary" :loading="savingBrand" @click="saveBrand">保存备案号</a-button>
        </a-form>
      </SectionCard>
    </a-spin>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { UploadOutlined } from '@ant-design/icons-vue'
import { brandingApi, type DomainTLSStatus } from '@/api/branding'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { formatDate } from '@/utils/dateTime'

const loading = ref(false)
const savingBrand = ref(false)
const savingSub = ref(false)
const savingDomain = ref(false)
const verifying = ref(false)
const uploadingCert = ref(false)
const removingCert = ref(false)
const certUploaded = ref(false)
const uploadingLogo = ref(false)
const logoBroken = ref(false)
const verifyMsg = ref('')
const verifyOk = ref(false)
const baseDomain = ref('')
const cnameTarget = ref('')

// 证书签发状态(签发中时轮询,直到出证/过期)。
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
const form = reactive({
  brand_name: '',
  logo_url: '',
  primary_color: '#1e40af',
  subdomain: '',
  custom_domain: '',
  domain_verified_at: null as string | null,
  icp_number: '',
  gongan_beian: '',
})

const certForm = reactive({ fullchain: '', key: '' })

function pickError(e: unknown, fallback: string): string {
  const err = e as { response?: { data?: { error?: string } } }
  return err.response?.data?.error || fallback
}

// loadTls 拉取证书签发状态;据状态安排下一次轮询(见 scheduleTlsPoll),直到出证/过期/转其它态。
async function loadTls() {
  if (!form.custom_domain) {
    tls.value = null
    stopTlsPoll()
    return
  }
  tlsLoading.value = true
  try {
    const { data } = await brandingApi.tlsStatus()
    tls.value = data
  } catch {
    /* 静默:状态查询失败不打断页面 */
  } finally {
    tlsLoading.value = false
  }
  scheduleTlsPoll()
}
function stopTlsPoll() {
  if (tlsTimer) {
    clearTimeout(tlsTimer)
    tlsTimer = null
  }
}
function scheduleTlsPoll() {
  stopTlsPoll()
  // 签发中 10s 轮询;偏慢(已超阈值仍后台重试中)放慢到 30s,使最终出证也能自动刷新;其它态不轮询。
  const s = tls.value?.state
  const interval = s === 'issuing' ? 10000 : s === 'delayed' ? 30000 : 0
  if (interval > 0) {
    tlsTimer = setTimeout(loadTls, interval)
  }
}

async function load() {
  loading.value = true
  try {
    const { data } = await brandingApi.get()
    form.brand_name = data.branding.brand_name
    form.logo_url = data.branding.logo_url
    form.primary_color = data.branding.primary_color || '#1e40af'
    form.subdomain = data.branding.subdomain
    form.custom_domain = data.branding.custom_domain
    form.domain_verified_at = data.branding.domain_verified_at
    form.icp_number = data.branding.icp_number || ''
    form.gongan_beian = data.branding.gongan_beian || ''
    certUploaded.value = data.custom_cert_uploaded
    baseDomain.value = data.base_domain
    cnameTarget.value = data.cname_target
  } finally {
    loading.value = false
  }
  void loadTls()
}

// beforeUploadLogo 手动处理 Logo 上传:校验类型/大小 → 上传 → 写回 logo_url 并即时预览。
// 全程返回 false,阻止 a-upload 的默认上传行为。
function beforeUploadLogo(file: File): boolean {
  const okType = file.type === 'image/png' || file.type === 'image/jpeg'
  if (!okType) {
    message.error('仅支持 PNG/JPEG 格式的图片')
    return false
  }
  const okSize = file.size <= 2 * 1024 * 1024
  if (!okSize) {
    message.error('图片大小不能超过 2MB')
    return false
  }
  void doUploadLogo(file)
  return false
}

async function doUploadLogo(file: File) {
  uploadingLogo.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const { data } = await brandingApi.uploadLogo(fd)
    form.logo_url = data.url
    logoBroken.value = false
    await brandingApi.save({
      brand_name: form.brand_name.trim(),
      logo_url: form.logo_url.trim(),
      primary_color: form.primary_color.trim(),
      icp_number: form.icp_number.trim(),
      gongan_beian: form.gongan_beian.trim(),
    })
    message.success('Logo 已更新')
  } catch (e) {
    message.error(pickError(e, 'Logo 上传失败'))
  } finally {
    uploadingLogo.value = false
  }
}

async function saveBrand() {
  savingBrand.value = true
  try {
    await brandingApi.save({
      brand_name: form.brand_name.trim(),
      logo_url: form.logo_url.trim(),
      primary_color: form.primary_color.trim(),
      icp_number: form.icp_number.trim(),
      gongan_beian: form.gongan_beian.trim(),
    })
    message.success('品牌已保存')
  } catch (e) {
    message.error(pickError(e, '保存失败'))
  } finally {
    savingBrand.value = false
  }
}

async function saveSubdomain() {
  savingSub.value = true
  try {
    await brandingApi.setSubdomain(form.subdomain.trim())
    message.success('二级域名已保存')
    await load()
  } catch (e) {
    message.error(pickError(e, '保存失败'))
  } finally {
    savingSub.value = false
  }
}

async function saveCustomDomain() {
  savingDomain.value = true
  try {
    await brandingApi.setCustomDomain(form.custom_domain.trim())
    message.success('域名已保存,请完成 DNS 校验')
    verifyMsg.value = ''
    await load()
  } catch (e) {
    message.error(pickError(e, '保存失败'))
  } finally {
    savingDomain.value = false
  }
}

async function verifyDomain() {
  verifying.value = true
  verifyMsg.value = ''
  try {
    const { data } = await brandingApi.verifyCustomDomain()
    verifyOk.value = data.ok
    if (data.ok) {
      verifyMsg.value = '校验通过!HTTPS 证书将自动签发(后台每 10 分钟签一次,通常 10 分钟内完成),下方可查看签发状态;也可手动上传你自己的证书。'
      message.success('域名校验通过')
      await load()
    } else {
      verifyMsg.value = data.error || '校验未通过,请确认 CNAME 已生效(DNS 可能有几分钟延迟)。'
    }
  } catch (e) {
    verifyOk.value = false
    verifyMsg.value = pickError(e, '校验失败')
  } finally {
    verifying.value = false
  }
}

async function uploadCert() {
  if (!certForm.fullchain.trim() || !certForm.key.trim()) return
  uploadingCert.value = true
  try {
    await brandingApi.uploadCustomCert({
      fullchain: certForm.fullchain.trim(),
      key: certForm.key.trim(),
    })
    message.success('证书已上传,稍后即以你的证书提供 HTTPS')
    certForm.fullchain = ''
    certForm.key = ''
    await load()
  } catch (e) {
    message.error(pickError(e, '上传失败'))
  } finally {
    uploadingCert.value = false
  }
}

async function removeCert() {
  removingCert.value = true
  try {
    await brandingApi.deleteCustomCert()
    message.success('已移除手动证书,将改回平台自动签发')
    await load()
  } catch (e) {
    message.error(pickError(e, '移除失败'))
  } finally {
    removingCert.value = false
  }
}

onMounted(load)
onBeforeUnmount(() => {
  if (tlsTimer) clearTimeout(tlsTimer)
})
</script>

<style scoped>
.branding-view { min-width: 0; }
.page-title {
  font-size: 20px;
  font-weight: 600;
  margin: 0;
}
.page-sub {
  color: var(--g-tone-muted);
  font-size: 13px;
  margin: 4px 0 16px;
  max-width: 760px;
}
.sec {
  margin-bottom: 16px;
  width: min(100%, 920px);
}
.sec-sub {
  color: var(--g-tone-muted);
  font-size: 13px;
  margin: 0 0 12px;
}
.upload-tip {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-tone-muted);
}
.adv-collapse {
  margin-top: 8px;
}
.adv-collapse :deep(.ant-collapse-header) {
  padding-left: 0 !important;
  font-size: 13px;
  color: var(--g-tone-muted);
}
.adv-collapse :deep(.ant-collapse-content-box) {
  padding-left: 0;
  padding-right: 0;
}
.logo-preview {
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 10px;
}
.logo-preview img {
  height: 40px;
  border: 1px solid var(--g-tone-border);
  border-radius: 6px;
  background: var(--g-tone-surface);
  padding: 4px;
}
.suffix {
  display: inline-flex;
  align-items: center;
  padding: 0 12px;
  height: 32px;
  background: var(--g-tone-surface);
  border: 1px solid var(--g-tone-border);
  border-left: 0;
  border-radius: 0 6px 6px 0;
  color: var(--g-tone-text);
}
.hint {
  margin-top: 8px;
  font-size: 13px;
  color: var(--g-tone-muted);
}
.hint code {
  background: var(--g-tone-surface);
  padding: 2px 6px;
  border-radius: 4px;
}
.hint.ok {
  color: #16a34a;
}
.hint.bad {
  color: #d97706;
}
.warn {
  color: #d97706;
  font-size: 12px;
}
.ml {
  margin-left: 8px;
}

/* 证书签发状态面板 */
.tls-panel {
  margin-top: 12px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--g-tone-border);
  background: var(--g-tone-surface);
  border-left: 3px solid #d1d5db;
}
.tls-panel--ok { border-left-color: #16a34a; background: #f0fdf4; }
.tls-panel--progress { border-left-color: #2563eb; background: #eff6ff; }
.tls-panel--warn { border-left-color: #d97706; background: #fffbeb; }
.tls-panel--wait { border-left-color: #94a3b8; background: #f8fafc; }
.tls-panel__head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.tls-panel__meta {
  font-size: 12px;
  color: var(--g-tone-text);
  font-variant-numeric: tabular-nums;
}
.tls-panel__hint {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-tone-muted);
  line-height: 1.6;
}
.cert-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.cert-title {
  font-weight: 600;
  font-size: 14px;
}
@media (max-width: 520px) {
  .suffix { max-width: 42%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .branding-view :deep(.ant-input-group) { display: flex; }
  .branding-view :deep(.ant-input-group > .ant-input) { min-width: 0; width: auto !important; flex: 1; }
}
</style>
