<template>
  <div class="page-wrap">
    <PageHeader eyebrow="01 企业认证" title="认证资料" subtitle="完善企业信息并提交资质,通过审核后享受全部功能" />

    <a-card>
      <a-spin :spinning="loading">
        <a-form layout="vertical" :model="form" :disabled="authStore.readOnly">
          <a-row :gutter="24">
            <a-col :md="6" :xs="24">
              <a-form-item label="企业 Logo" :tooltip="'上传后会自动进入图库,可在后续 AI 生图时用作参考图'">
                <div class="logo-uploader">
                  <div class="logo-preview" v-if="form.logo_url">
                    <img :src="form.logo_url" alt="logo" @error="onLogoError" />
                  </div>
                  <div v-else class="logo-placeholder">尚未设置 Logo</div>
                  <a-space v-if="authStore.canManage">
                    <a-upload
                      :show-upload-list="false"
                      :before-upload="onLogoBeforeUpload"
                      :custom-request="onLogoUpload"
                      accept="image/*"
                    >
                      <a-button :loading="logoUploading">
                        <template #icon><i class="i-mdi-upload" /></template>
                        {{ form.logo_url ? '更换 Logo' : '上传 Logo' }}
                      </a-button>
                    </a-upload>
                    <a-button @click="openLogoPicker">从图库选</a-button>
                    <a-button v-if="form.logo_url" danger @click="form.logo_url = ''">移除</a-button>
                  </a-space>
                </div>
              </a-form-item>
            </a-col>
            <a-col :md="18" :xs="24">
              <a-row :gutter="16">
                <a-col :md="12" :xs="24">
                  <a-form-item label="企业全称(登录用名)" name="name">
                    <a-input :value="form.name" disabled />
                  </a-form-item>
                </a-col>
                <a-col :md="12" :xs="24">
                  <a-form-item label="对外显示名">
                    <a-input v-model:value="form.display_name" placeholder="可包含品牌、简称" />
                  </a-form-item>
                </a-col>
                <a-col :md="12" :xs="24">
                  <a-form-item label="所属行业">
                    <a-input v-model:value="form.industry" placeholder="如:智能制造 / 教育" />
                  </a-form-item>
                </a-col>
                <a-col :md="12" :xs="24">
                  <a-form-item label="对外联系邮箱">
                    <a-input v-model:value="form.contact_email" placeholder="contact@example.com" />
                  </a-form-item>
                </a-col>
                <a-col :md="12" :xs="24">
                  <a-form-item label="联系电话">
                    <a-input v-model:value="form.contact_phone" placeholder="区号-号码" />
                  </a-form-item>
                </a-col>
                <a-col :md="24" :xs="24">
                  <a-form-item label="企业简介">
                    <a-textarea v-model:value="form.description" :rows="3" placeholder="向 AI 介绍你的企业:做什么、服务谁、优势是什么" />
                  </a-form-item>
                </a-col>
              </a-row>
            </a-col>
          </a-row>
          <a-divider v-if="authStore.canManage" />
          <div v-if="authStore.canManage" class="text-right">
            <a-button type="primary" :loading="saving" @click="onSaveBasic">保存企业资料</a-button>
          </div>
        </a-form>
      </a-spin>
    </a-card>

    <a-card title="资质认证" class="mt-4">
      <a-alert v-if="form.cert_status === 'verified'" type="success" show-icon
        message="已认证通过"
        :description="`审核完成时间：${formatDateTime(form.cert_reviewed_at, '-')}`" />
      <a-alert v-else-if="form.cert_status === 'pending'" type="info" show-icon
        message="资质审核中"
        description="平台运营方会在 1-3 个工作日内审核,期间您仍可使用基础功能。" />
      <a-alert v-else-if="form.cert_status === 'rejected'" type="error" show-icon
        message="上次资质未通过"
        :description="form.cert_review_note || '请修改资料后重新提交'" />
      <a-alert v-else type="warning" show-icon
        message="尚未提交资质"
        description="未认证企业受功能与配额限制,建议尽快完成认证。" />

      <a-form layout="vertical" :model="cert" class="mt-4" :disabled="authStore.readOnly">
        <a-row :gutter="16">
          <a-col :md="12" :xs="24">
            <a-form-item label="营业执照上的企业全称" required>
              <a-input v-model:value="cert.legal_name" />
            </a-form-item>
          </a-col>
          <a-col :md="12" :xs="24">
            <a-form-item label="统一社会信用代码" required>
              <a-input v-model:value="cert.unified_social_code" />
            </a-form-item>
          </a-col>
          <a-col :md="12" :xs="24">
            <a-form-item label="法定代表人姓名" required>
              <a-input v-model:value="cert.representative" />
            </a-form-item>
          </a-col>
          <a-col :md="12" :xs="24">
            <a-form-item label="官网(可选)">
              <a-input v-model:value="cert.website" placeholder="https://" />
            </a-form-item>
          </a-col>
          <a-col :md="24" :xs="24">
            <a-form-item label="营业执照图片">
              <a-input-group compact class="lic-row">
                <a-input v-model:value="cert.business_license_url" class="lic-input" placeholder="粘贴图片公网 URL,或点右侧上传本地图片" />
                <a-upload
                  v-if="authStore.canManage"
                  :show-upload-list="false"
                  :before-upload="onLicenseBeforeUpload"
                  :custom-request="onLicenseUpload"
                  accept="image/png,image/jpeg"
                >
                  <a-button :loading="licenseUploading">
                    <template #icon><i class="i-mdi-upload" /></template>
                    上传图片
                  </a-button>
                </a-upload>
              </a-input-group>
              <div class="lic-hint">支持 PNG / JPEG(≤2MB);上传仅用于资质审核,<b>不进媒体图库</b>。</div>
              <div v-if="cert.business_license_url" class="lic-preview">
                <img :src="cert.business_license_url" alt="营业执照" @error="onLicenseError" />
              </div>
            </a-form-item>
          </a-col>
          <a-col :md="24" :xs="24">
            <a-form-item label="品牌介绍(给审核员看)">
              <a-textarea v-model:value="cert.brand_intro" :rows="3" placeholder="一句话介绍贵司主营业务、客户群体" />
            </a-form-item>
          </a-col>
        </a-row>
        <div v-if="authStore.canManage" class="text-right">
          <a-button
            type="primary"
            :loading="submittingCert"
            :disabled="form.cert_status === 'pending'"
            @click="onSubmitCert"
          >
            {{ form.cert_status === 'pending' ? '审核中…' : '提交审核' }}
          </a-button>
        </div>
      </a-form>
    </a-card>

    <a-modal v-if="authStore.canManage" v-model:open="logoPickerOpen" title="从图库选择 Logo" width="780px" :footer="null">
      <a-spin :spinning="logoPickerLoading">
        <a-empty v-if="!logoPickerLoading && galleryImages.length === 0" description="图库还没有图片,可先用「上传 Logo」按钮上传" />
        <div v-else class="gallery-grid">
          <div
            v-for="img in galleryImages"
            :key="img.id"
            class="gallery-card"
            :class="{ selected: form.logo_url === img.url }"
            @click="onPickLogo(img.url)"
          >
            <div class="gallery-thumb">
              <img :src="img.url" :alt="img.name" loading="lazy" />
            </div>
            <div class="gallery-name" :title="img.name">{{ img.name }}</div>
          </div>
        </div>
      </a-spin>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { orgApi, type OrgSelf, type CertPayload } from '@/api/org'
import { galleryApi, type GalleryItem } from '@/api/gallery'
import { useAIReadinessStore } from '@/stores/aiReadiness'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/dateTime'

const aiReadinessStore = useAIReadinessStore()
const authStore = useAuthStore()

const loading = ref(true)
const saving = ref(false)
const submittingCert = ref(false)

const form = reactive<OrgSelf>({
  id: 0, name: '', display_name: '', logo_url: '', industry: '',
  description: '', contact_email: '', contact_phone: '',
  status: 1, cert_status: 'unverified', service_plan: 'trial',
})

const cert = reactive<CertPayload>({
  legal_name: '', unified_social_code: '', representative: '',
  business_license_url: '', brand_intro: '', website: '',
})

async function load() {
  loading.value = true
  try {
    const { data } = await orgApi.me()
    Object.assign(form, data)
    if (data.cert_payload) {
      Object.assign(cert, data.cert_payload as unknown as CertPayload)
    }
  } finally {
    loading.value = false
  }
}

async function onSaveBasic() {
  saving.value = true
  try {
    await orgApi.update({
      display_name: form.display_name,
      logo_url: form.logo_url,
      industry: form.industry,
      description: form.description,
      contact_email: form.contact_email,
      contact_phone: form.contact_phone,
    })
    message.success('已保存')
    // 企业资料(logo / 行业 / 简介)变化会影响所有 AI 入口的"上下文徽章",
    // 显式失效一次,避免徽章在内存里继续展示旧的"未配企业 Logo"。
    aiReadinessStore.invalidate()
  } finally {
    saving.value = false
  }
}

function onLogoError() {
  message.warning('Logo 图片加载失败,请检查 URL')
}

// ── 营业执照图片上传(走 cert/ 子目录,不进媒体图库;仅资质审核用)────────────
const licenseUploading = ref(false)
function onLicenseBeforeUpload(file: File) {
  if (!file.type.startsWith('image/')) {
    message.error('请上传图片')
    return false
  }
  if (file.size > 2 * 1024 * 1024) {
    message.error('图片不能超过 2MB')
    return false
  }
  return true
}
async function onLicenseUpload(options: { file: File; onSuccess?: (r: unknown) => void; onError?: (e: Error) => void }) {
  licenseUploading.value = true
  try {
    const fd = new FormData()
    fd.append('file', options.file)
    const { data } = await orgApi.uploadCertImage(fd)
    cert.business_license_url = data.url
    message.success('已上传(未进图库)')
    options.onSuccess?.({})
  } catch (e) {
    message.error('上传失败,请重试或改用粘贴 URL')
    options.onError?.(e as Error)
  } finally {
    licenseUploading.value = false
  }
}
function onLicenseError() {
  message.warning('营业执照图片加载失败,请检查 URL')
}

// ── Logo 上传(同时进图库,后续 AI 生图可作参考图) ────────────
const logoUploading = ref(false)
function onLogoBeforeUpload(file: File) {
  if (!file.type.startsWith('image/')) {
    message.error('Logo 必须是图片')
    return false
  }
  if (file.size > 5 * 1024 * 1024) {
    message.error('Logo 不能超过 5 MB')
    return false
  }
  return true
}
async function onLogoUpload(options: { file: File; onSuccess?: (r: unknown) => void; onError?: (e: Error) => void }) {
  logoUploading.value = true
  try {
    const fd = new FormData()
    fd.append('file', options.file)
    fd.append('name', 'Logo · ' + options.file.name)
    const { data } = await galleryApi.upload(fd)
    form.logo_url = data.url
    // 同步保存到 org,避免用户忘了点"保存"
    try {
      await orgApi.update({ logo_url: data.url })
      message.success('Logo 已上传并入图库')
      aiReadinessStore.invalidate()
    } catch {
      message.warning('Logo 已上传,但同步到企业资料失败,请点"保存企业资料"')
    }
    options.onSuccess?.({})
  } catch (e) {
    options.onError?.(e as Error)
  } finally {
    logoUploading.value = false
  }
}

// ── 从图库选择 ──
const logoPickerOpen = ref(false)
const logoPickerLoading = ref(false)
const galleryImages = ref<GalleryItem[]>([])
async function openLogoPicker() {
  logoPickerOpen.value = true
  logoPickerLoading.value = true
  try {
    const { data } = await galleryApi.list({ page_size: 60 })
    galleryImages.value = data.items || []
  } finally {
    logoPickerLoading.value = false
  }
}
function onPickLogo(url: string) {
  form.logo_url = url
  logoPickerOpen.value = false
  message.success('已选用,记得点"保存企业资料"')
}

async function onSubmitCert() {
  if (!cert.legal_name || !cert.unified_social_code || !cert.representative) {
    message.warning('请补全必填项')
    return
  }
  submittingCert.value = true
  try {
    const { data } = await orgApi.submitCert(cert)
    Object.assign(form, data)
    message.success('已提交,等待平台运营方审核')
  } finally {
    submittingCert.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.logo-uploader { display: flex; flex-direction: column; gap: 12px; }
.lic-row { display: flex; }
.lic-input { flex: 1 1 auto; }
.lic-hint { font-size: 12px; color: var(--g-text-3); margin-top: 6px; line-height: 1.6; }
.lic-preview { margin-top: 10px; max-width: 320px; }
.lic-preview img { max-width: 100%; border: 1px solid var(--g-border-light, #e5e7eb); border-radius: var(--g-radius-md, 8px); }
.logo-preview {
  width: 100%;
  aspect-ratio: 1 / 1;
  background: var(--g-bg-subtle);
  border: 1px dashed var(--g-border-strong);
  border-radius: var(--g-radius-md);
  display: flex; align-items: center; justify-content: center;
  overflow: hidden;
}
.logo-preview img { max-width: 80%; max-height: 80%; object-fit: contain; }
.logo-placeholder {
  width: 100%;
  aspect-ratio: 1 / 1;
  background: var(--g-bg-subtle);
  border: 1px dashed var(--g-border);
  border-radius: var(--g-radius-md);
  display: flex; align-items: center; justify-content: center;
  color: var(--g-text-4);
  font-size: var(--g-fs-sm);
}
.gallery-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(140px, 1fr));
  gap: 12px;
  max-height: 480px;
  overflow-y: auto;
}
.gallery-card {
  border: 2px solid var(--g-border-light);
  border-radius: var(--g-radius-md);
  background: var(--g-bg-card);
  cursor: pointer;
  overflow: hidden;
  transition: all var(--g-trans-fast);
}
.gallery-card:hover { border-color: var(--g-primary-border); }
.gallery-card.selected { border-color: var(--g-primary); box-shadow: var(--g-shadow-pop); }
.gallery-thumb {
  aspect-ratio: 1 / 1;
  background: var(--g-bg-subtle);
  display: flex; align-items: center; justify-content: center;
  overflow: hidden;
}
.gallery-thumb img { width: 100%; height: 100%; object-fit: cover; }
.gallery-name {
  font-size: 12px;
  color: var(--g-text-2);
  padding: 6px 8px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
@media (max-width: 768px) {
  .logo-preview,
  .logo-placeholder { max-width: 220px; }
  .gallery-grid { grid-template-columns: repeat(auto-fill, minmax(112px, 1fr)); max-height: 62vh; }
}
@media (max-width: 390px) {
  .lic-row { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; }
  .gallery-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
