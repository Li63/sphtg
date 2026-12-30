<template>
  <div class="editor-wrap g-page-stack">
    <header class="editor-bar">
      <div class="editor-bar__left">
        <a-button @click="$router.push('/sites')">
          <template #icon><ArrowLeftOutlined /></template>
        </a-button>
        <span class="editor-bar__title">{{ site?.name }}</span>
        <a-tag :color="site?.status === 'published' ? 'green' : 'default'">
          {{ site?.status === 'published' ? '线上' : '关闭' }}
        </a-tag>
      </div>
      <div class="editor-bar__pages">
        <div v-for="p in pages" :key="p.id" class="page-tab"
          :class="{ active: activePageId === p.id }"
          @click="switchPage(p.id)">
          <HomeOutlined v-if="p.is_home === 1" />
          <span>{{ p.name }}</span>
          <span class="page-tab__path">{{ p.path }}</span>
          <a v-if="p.is_home !== 1" class="page-tab__del" @click.stop="onDeletePage(p)" title="删除页面">×</a>
        </div>
        <a-button size="small" type="dashed" @click="newPageOpen = true">
          <PlusOutlined /> 新建页面
        </a-button>
      </div>
      <div class="editor-bar__right">
        <a-space>
          <a-button @click="openPageSettings">
            <SettingOutlined /> 页面设置
          </a-button>
          <a-button @click="openPreview">访问</a-button>
          <a-button @click="onSave" :loading="saving">
            <SaveOutlined /> 保存{{ dirty ? ' *' : '' }}
          </a-button>
          <a-button type="primary" @click="onPublish">发布</a-button>
        </a-space>
      </div>
    </header>

    <div class="editor-body">
      <!-- 左:预览 -->
      <main class="editor-preview">
        <div class="preview-toolbar">
          <a-radio-group :value="previewDevice" size="small" @update:value="(v: string) => setDevice(v)">
            <a-radio-button value="desktop">
              <DesktopOutlined /> 桌面
            </a-radio-button>
            <a-radio-button value="tablet">
              <TabletOutlined /> 平板
            </a-radio-button>
            <a-radio-button value="mobile">
              <MobileOutlined /> 手机
            </a-radio-button>
          </a-radio-group>
          <span class="preview-toolbar__size">{{ previewSizeLabel }}</span>
          <span v-if="livePreviewing" class="preview-toolbar__live">
            <LoadingOutlined /> 实时预览中
          </span>
          <span v-else-if="dirty" class="preview-toolbar__dirty">改动未保存</span>
          <a-button size="small" @click="refreshPreview" :loading="refreshing">
            <ReloadOutlined /> 刷新
          </a-button>
        </div>
        <div ref="previewWrapEl" class="preview-frame" :class="`preview-frame--${previewDevice}`">
          <!-- 缩放策略:iframe 始终按设备"设计宽度"(桌面1440 / 平板820 / 手机390)渲染,
               外层 stage 用 transform: scale 等比缩到容器可用宽度。
               这样桌面页面不会因为预览区窄就被压缩成手机一样大。 -->
          <div class="preview-stage-spacer" :style="{
            width: stageDisplayWidth + 'px',
            height: stageDisplayHeight + 'px',
          }">
            <div class="preview-stage" :style="{
              width: designWidth + 'px',
              height: designHeight + 'px',
              transform: `scale(${previewScale})`,
            }">
              <iframe
                ref="previewEl"
                class="preview-iframe"
                :srcdoc="previewSrcDoc"
                :src="previewSrcDoc ? undefined : previewURL"
                sandbox="allow-same-origin allow-forms allow-scripts allow-popups"
              ></iframe>
            </div>
          </div>
        </div>
      </main>

      <!-- 中:页面区块列表 -->
      <aside class="editor-blocks">
        <div class="editor-blocks__head">
          <span class="editor-blocks__title">页面区块</span>
          <span class="editor-blocks__count">共 {{ blocks.length }}</span>
          <a-tooltip title="基于企业资料/知识库,AI 生成整页区块布局">
            <a-button type="link" size="small" class="editor-blocks__ai" @click="openAILayout">
              <ThunderboltOutlined /> AI 布局
            </a-button>
          </a-tooltip>
        </div>
        <div ref="blockListEl" class="block-list">
          <div v-for="(b, i) in blocks" :key="`b-${activePageId}-${i}`"
            class="block-list__item"
            :data-idx="i"
            @click="openEditBlock(i)">
            <span class="block-list__handle" title="按住拖排">⋮⋮</span>
            <span class="block-list__icon" v-html="iconForBlock(b.type)"></span>
            <div class="block-list__main">
              <div class="block-list__name">{{ blockLabel(b.type) }}</div>
              <div v-if="b.variant" class="block-list__variant">{{ b.variant }}</div>
            </div>
            <div class="block-list__ops">
              <a-button type="text" size="small" title="复制" @click.stop="duplicateBlock(i)">
                <CopyOutlined />
              </a-button>
              <a-popconfirm title="删除该区块?" @confirm="removeBlock(i)">
                <a-button type="text" size="small" danger title="删除" @click.stop>
                  <DeleteOutlined />
                </a-button>
              </a-popconfirm>
            </div>
          </div>
          <div v-if="!blocks.length" class="block-list__empty">
            从右侧「区块库」拖到这里
          </div>
        </div>
      </aside>

      <!-- 右:区块库 -->
      <aside class="editor-library">
        <div class="editor-library__head">
          <span class="editor-library__title">区块库</span>
          <span class="editor-library__hint">拖到中间</span>
        </div>
        <div ref="blockLibEl" class="block-lib">
          <div v-for="b in blockLibrary" :key="b.type" class="block-lib__item"
            :data-type="b.type">
            <span class="block-lib__icon" v-html="b.svg"></span>
            <span class="block-lib__label">{{ b.label }}</span>
          </div>
        </div>
      </aside>
    </div>

    <!-- 区块编辑弹窗 -->
    <BlockEditModal
      v-model:open="editOpen"
      :block="selectedBlock"
      :schema="currentSchema"
      :link-options="linkOptions"
      :ai-busy="aiRewriteBusy"
      :ai-busy-key="aiBusyKey"
      :list-ai-busy-key="aiFillListKey"
      @ai-rewrite="aiRewriteBlock"
      @ai-write="aiWrite"
      @ai-fill-list="aiFillList"
      @pick-image="onPickImage"
      @pick-image-list="onPickImageList"
    />

    <!-- 新建页面对话框 -->
    <a-modal v-model:open="newPageOpen" title="新建页面" @ok="onCreatePage" :confirm-loading="creatingPage">
      <a-form layout="vertical">
        <a-form-item label="页面名称" required>
          <a-input v-model:value="newPage.name" placeholder="如:常见问题" />
        </a-form-item>
        <a-form-item label="访问路径" required>
          <a-input v-model:value="newPage.path" placeholder="如 /faq,以 / 开头" />
          <div class="text-xs text-gray-400 mt-1">路径必须是英文 + 数字 + 连字符</div>
        </a-form-item>
        <a-form-item label="SEO 标题(可空)">
          <a-input v-model:value="newPage.seo_title" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 图库选择器:支持从已有图片选,也支持上传新图(上传成功后立即选中并同步到媒体库) -->
    <a-modal v-model:open="imagePickerOpen" title="选择图片" width="760px" :footer="null"
      :body-style="{ padding: '12px 20px 20px' }">
      <div class="img-picker__toolbar">
        <a-input-search v-model:value="imageSearchKw" placeholder="搜索图片名称"
          allow-clear style="max-width: 260px" @search="onSearchGallery" />
        <span class="img-picker__hint" v-if="gallery.length">{{ gallery.length }} 张</span>
        <span style="flex: 1" />
        <a-upload
          :show-upload-list="false"
          :before-upload="onBeforeUploadImage"
          accept="image/*"
        >
          <a-button type="primary" :loading="uploadingImage">
            <UploadOutlined /> 上传新图片
          </a-button>
        </a-upload>
      </div>
      <div class="img-grid">
        <div v-for="g in gallery" :key="g.id" class="img-grid__item" @click="pickImage(g.url)">
          <img :src="g.thumb_url || g.url" :alt="g.name" loading="lazy" />
          <div class="img-grid__name" :title="g.name">{{ g.name }}</div>
          <span class="img-grid__src" v-if="g.source === 'ai_generated'">AI</span>
        </div>
        <a-empty v-if="!gallery.length" description="图库还没图片,点右上「上传新图片」可立即添加">
          <template #image>
            <PictureOutlined style="font-size: 48px; color: var(--g-text-4)" />
          </template>
        </a-empty>
      </div>
    </a-modal>

    <!-- 页面设置:SEO + 结构化数据(schema.org JSON-LD) -->
    <a-drawer
      v-model:open="pageSettingsOpen"
      title="页面设置"
      width="560"
      :body-style="{ paddingBottom: '64px' }"
    >
      <a-form layout="vertical">
        <a-form-item label="SEO 标题">
          <div class="schema-toolbar">
            <a-button size="small" :loading="seoTitleAILoading" @click="aiGenSeo('title')">
              <ThunderboltOutlined /> AI 生成
            </a-button>
          </div>
          <a-input v-model:value="pageSettings.seo_title" placeholder="留空自动用页面/企业名" />
        </a-form-item>
        <a-form-item label="SEO 描述">
          <div class="schema-toolbar">
            <a-button size="small" :loading="seoDescAILoading" @click="aiGenSeo('description')">
              <ThunderboltOutlined /> AI 生成
            </a-button>
          </div>
          <a-textarea v-model:value="pageSettings.seo_description" :rows="2" placeholder="50-120 字,概括本页内容" />
        </a-form-item>
        <a-divider style="margin: 8px 0 16px" />
        <a-form-item>
          <template #label>
            <span>结构化数据(schema.org JSON-LD)</span>
            <a-tooltip title="写进页面 <head> 的 schema.org 结构化数据,帮助搜索 / AI 引擎理解并推荐你的站点(GEO)。可手写,或点「AI 生成」基于企业资料一键生成。">
              <QuestionCircleOutlined style="margin-left: 6px; color: var(--g-text-4)" />
            </a-tooltip>
          </template>
          <div class="schema-toolbar">
            <a-button size="small" :loading="schemaAILoading" @click="aiGenSchema">
              <ThunderboltOutlined /> AI 生成
            </a-button>
            <a-button size="small" @click="formatSchema" :disabled="!pageSettings.schema_jsonld.trim()">格式化</a-button>
            <span v-if="schemaError" class="schema-err">{{ schemaError }}</span>
            <span v-else-if="pageSettings.schema_jsonld.trim()" class="schema-ok">JSON 合法</span>
          </div>
          <a-textarea
            v-model:value="pageSettings.schema_jsonld"
            :rows="10"
            class="schema-textarea"
            placeholder='留空 = 本页无结构化数据。示例:{"@context":"https://schema.org","@type":"Organization","name":"..."}'
            @blur="validateSchema"
          />
          <div class="schema-hint">留空即清除。支持单个对象或对象数组;需带 @context: "https://schema.org"。</div>
        </a-form-item>
      </a-form>
      <div class="drawer-footer">
        <a-button @click="confirmClose(() => (pageSettingsOpen = false))">取消</a-button>
        <a-button type="primary" :loading="savingPageSettings" @click="savePageSettings">保存</a-button>
      </div>
    </a-drawer>

    <!-- AI 生成整页布局 -->
    <a-modal
      v-model:open="aiLayoutOpen"
      title="AI 生成整页布局"
      :confirm-loading="aiLayoutLoading"
      :ok-text="aiLayoutBlocks.length ? '应用到当前页' : '生成'"
      :ok-button-props="{ disabled: aiLayoutLoading }"
      @ok="onAILayoutOk"
      width="560px"
    >
      <a-alert
        type="info"
        show-icon
        banner
        style="margin-bottom: 14px; border-radius: 8px"
        message="基于企业资料 / 知识库 + 你的描述生成整页区块。生成后可预览,确认再覆盖当前页(原内容会被替换,可不保存退出以放弃)。"
      />
      <a-form layout="vertical">
        <a-form-item>
          <template #label>
            <span style="margin-right: 8px">这个页面要表达什么?(可留空,AI 会基于企业资料生成)</span>
            <a-button type="link" size="small" style="padding: 0" :loading="aiLayoutHintLoading"
              @click="draftAILayoutHint">
              <template #icon><ThunderboltOutlined /></template>
              AI 起草
            </a-button>
          </template>
          <a-textarea v-model:value="aiLayoutDesc" :rows="3"
            placeholder="如:介绍企业的主营产品与服务优势、行业资质与典型客户案例,引导访客留资咨询(也可点上方「AI 起草」按当前页名自动生成)" />
        </a-form-item>
        <a-form-item label="页面类型">
          <a-select v-model:value="aiLayoutKind" :options="aiLayoutKindOptions" style="width: 200px" />
        </a-form-item>
      </a-form>
      <div v-if="aiLayoutBlocks.length" class="ai-layout-preview">
        <div class="ai-layout-preview__title">已生成 {{ aiLayoutBlocks.length }} 个区块,预览如下:</div>
        <ol class="ai-layout-preview__list">
          <li v-for="(b, i) in aiLayoutBlocks" :key="i">
            {{ blockLabel(b.type) }}<span v-if="b.variant" class="ai-layout-preview__variant">· {{ b.variant }}</span>
          </li>
        </ol>
        <div class="ai-layout-preview__note">
          点下方「应用到当前页」会<b>替换当前页全部区块</b>;应用后未点「保存」前可切换页面放弃。
        </div>
        <a-button type="link" size="small" :loading="aiLayoutLoading" @click="genAILayout">重新生成</a-button>
      </div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { confirmClose } from '@/plugins/guardClose'
import { message } from 'ant-design-vue'
import { handleCertGate } from '@/utils/certGate'
import Sortable from 'sortablejs'
import {
  ArrowLeftOutlined, HomeOutlined, PlusOutlined,
  CopyOutlined, DeleteOutlined, SaveOutlined, ReloadOutlined,
  DesktopOutlined, TabletOutlined, MobileOutlined, LoadingOutlined,
  UploadOutlined, PictureOutlined,
  SettingOutlined, QuestionCircleOutlined, ThunderboltOutlined,
} from '@ant-design/icons-vue'
import { sitesApi, type Site, type Page, type BlockSchema } from '@/api/sites'
import { aiHelpersApi } from '@/api/aiHelpers'
import { galleryApi, type GalleryItem } from '@/api/gallery'
import BlockPropEditor from './BlockPropEditor.vue'   // 间接依赖,modal 内用
import BlockEditModal from './BlockEditModal.vue'

void BlockPropEditor  // 防止 TS 误判未用

const route = useRoute()
const router = useRouter()
const siteId = Number(route.params.id)

interface BlockNode {
  type: string
  props?: Record<string, unknown>
  variant?: string
  binding?: Record<string, string>
}

const site = ref<Site | null>(null)
const pages = ref<Page[]>([])
const activePageId = ref<number>(0)
const blocks = ref<BlockNode[]>([])
const selectedIndex = ref<number>(-1)
const editOpen = ref(false)
const saving = ref(false)
const refreshing = ref(false)
const previewURL = ref('')         // 首次回退用的 /s/{slug} 真实路由(没有 srcdoc 时使用)
const previewSrcDoc = ref('')      // 实时预览的 HTML(来自后端 preview-page),有值则覆盖 src
const previewEl = ref<HTMLIFrameElement | null>(null)
const previewWrapEl = ref<HTMLElement | null>(null)
const dirty = ref(false)
const livePreviewing = ref(false)
type DeviceKey = 'desktop' | 'tablet' | 'mobile'
const previewDevice = ref<DeviceKey>('desktop')

// 各设备的"设计像素"。桌面用 1440(主流设计稿宽度);平板 820/1180;手机 390/844(iPhone 14)
const DEVICE_DIMS: Record<DeviceKey, { w: number; h: number }> = {
  desktop: { w: 1440, h: 900 },
  tablet: { w: 820, h: 1180 },
  mobile: { w: 390, h: 844 },
}
const designWidth = computed(() => DEVICE_DIMS[previewDevice.value].w)
const designHeight = computed(() => DEVICE_DIMS[previewDevice.value].h)
// 容器可用宽度 / 高度(由 ResizeObserver 更新)
const containerW = ref(0)
const containerH = ref(0)
// 等比缩放因子:取宽高两侧的较小值,确保整张"设备虚拟视口"完整可见
const previewScale = computed(() => {
  if (containerW.value <= 0 || containerH.value <= 0) return 1
  const sx = containerW.value / designWidth.value
  const sy = containerH.value / designHeight.value
  // 桌面允许略放大到 1.0,但平板/手机不放大(viewport 本来就小)
  const max = previewDevice.value === 'desktop' ? 1 : 1
  return Math.min(max, sx, sy)
})
// 占位器尺寸(用于撑出滚动区域,使 stage 在 frame 内居中)
const stageDisplayWidth = computed(() => Math.round(designWidth.value * previewScale.value))
const stageDisplayHeight = computed(() => Math.round(designHeight.value * previewScale.value))

const previewSizeLabel = computed(() => {
  const dw = designWidth.value
  const dh = designHeight.value
  const pct = Math.round(previewScale.value * 100)
  return `${dw} × ${dh} · ${pct}%`
})
function setDevice(v: string) {
  if (v === 'desktop' || v === 'tablet' || v === 'mobile') {
    previewDevice.value = v
  }
}

// 容器尺寸变更(窗口拉宽、device 切换、列宽改) → 重新计算 scale。
// 用 ResizeObserver 比 window.resize 监听更精确(三栏 grid 的中间列变化也能捕获)。
let resizeObs: ResizeObserver | null = null
function setupPreviewResizeObs() {
  if (!previewWrapEl.value) return
  resizeObs?.disconnect()
  resizeObs = new ResizeObserver((entries) => {
    for (const e of entries) {
      const cr = e.contentRect
      // 留 24px 内边距给阴影,免得边缘被裁
      containerW.value = Math.max(0, cr.width - 24)
      containerH.value = Math.max(0, cr.height - 24)
    }
  })
  resizeObs.observe(previewWrapEl.value)
}
const aiBusyKey = ref<string>('')
const aiRewriteBusy = ref(false)
// aiFillListKey:当前正在 AI 填充的 list 字段 key,空表示空闲
const aiFillListKey = ref<string>('')
const blockSchemas = ref<Record<string, BlockSchema>>({})

// 区块名称统一从后端 BlockSchemas() 拿(/api/v1/portal/block-schemas),
// 避免前端硬编码漏掉新加的 block — 后端是 schema 唯一来源。
function blockLabel(t: string) {
  return blockSchemas.value[t]?.label || t
}

// 已配置精细 svg 的区块类型 → svg 工厂。后端新增 schema 时,
// 未列入 ICON_MAP 的类型自动回退到 iconGeneric(),不阻塞新增上线。
const ICON_MAP: Record<string, () => string> = {
  header_nav: iconNav,
  hero: iconHero,
  feature_grid: iconGrid,
  feature_split: iconSplit,
  team_grid: iconTeam,
  process_steps: iconSteps,
  case_gallery: iconGallery,
  menu_showcase: iconMenu,
  product_grid: iconBag,
  logo_cloud: iconCloud,
  testimonial_list: iconQuote,
  stats_counter: iconChart,
  article_list: iconArticle,
  faq: iconFAQ,
  cta: iconTarget,
  contact_form: iconForm,
  footer: iconFooter,
}

// 区块库:基于已加载的后端 schemas 派生 — schemas 拿到前为空数组,
// loadBlockSchemas 完成后自动重算,新增区块零硬编码即可上线。
const blockLibrary = computed(() => {
  return Object.values(blockSchemas.value).map((s) => ({
    type: s.type,
    label: s.label || s.type,
    svg: (ICON_MAP[s.type] || iconGeneric)(),
  }))
})

function iconForBlock(type: string): string {
  return (ICON_MAP[type] || iconGeneric)()
}
function iconNav() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="3" y1="6" x2="21" y2="6"/><line x1="3" y1="12" x2="21" y2="12"/><line x1="3" y1="18" x2="21" y2="18"/></svg>' }
function iconHero() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18"/><circle cx="8" cy="14" r="1.5" fill="currentColor"/></svg>' }
function iconGrid() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></svg>' }
function iconSplit() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="5" width="8" height="14" rx="1"/><line x1="14" y1="7" x2="21" y2="7"/><line x1="14" y1="12" x2="21" y2="12"/><line x1="14" y1="17" x2="19" y2="17"/></svg>' }
function iconCloud() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="8" width="5" height="3" rx="0.5"/><rect x="10" y="8" width="5" height="3" rx="0.5"/><rect x="17" y="8" width="4" height="3" rx="0.5"/><rect x="6" y="14" width="5" height="3" rx="0.5"/><rect x="13" y="14" width="5" height="3" rx="0.5"/></svg>' }
function iconQuote() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M7 8c-2 0-3 2-3 4s2 4 3 4l-1 3 4-3c2 0 3-2 3-4s-1-4-3-4z"/><path d="M17 4c-2 0-3 2-3 4s2 4 3 4l-1 3 4-3c2 0 3-2 3-4s-1-4-3-4z"/></svg>' }
function iconChart() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="4" y1="20" x2="4" y2="10"/><line x1="10" y1="20" x2="10" y2="4"/><line x1="16" y1="20" x2="16" y2="14"/><line x1="22" y1="20" x2="22" y2="8"/></svg>' }
function iconArticle() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="4" width="18" height="16" rx="2"/><line x1="7" y1="9" x2="17" y2="9"/><line x1="7" y1="13" x2="17" y2="13"/><line x1="7" y1="17" x2="13" y2="17"/></svg>' }
function iconFAQ() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="9"/><path d="M9 9a3 3 0 0 1 6 0c0 2-3 2-3 4"/><circle cx="12" cy="17" r="0.5" fill="currentColor"/></svg>' }
function iconTarget() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="5"/><circle cx="12" cy="12" r="1.5" fill="currentColor"/></svg>' }
function iconForm() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="4" width="18" height="16" rx="2"/><line x1="7" y1="9" x2="17" y2="9"/><line x1="7" y1="13" x2="13" y2="13"/><rect x="15" y="15" width="4" height="3" rx="0.5" fill="currentColor"/></svg>' }
function iconFooter() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="15" width="18" height="5" rx="1" fill="currentColor" stroke="none"/><line x1="3" y1="6" x2="21" y2="6" opacity="0.4"/><line x1="3" y1="10" x2="14" y2="10" opacity="0.4"/></svg>' }
function iconTeam() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="9" cy="8" r="3"/><circle cx="17" cy="9" r="2.5"/><path d="M3 19c0-2.5 2.5-5 6-5s6 2.5 6 5"/><path d="M14 19c0-1.5 1.5-3 3.5-3s3.5 1.5 3.5 3"/></svg>' }
function iconSteps() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="5" cy="12" r="2"/><circle cx="12" cy="12" r="2"/><circle cx="19" cy="12" r="2"/><line x1="7" y1="12" x2="10" y2="12"/><line x1="14" y1="12" x2="17" y2="12"/></svg>' }
function iconGallery() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="3" width="8" height="8" rx="1"/><rect x="13" y="3" width="8" height="8" rx="1"/><rect x="3" y="13" width="8" height="8" rx="1"/><rect x="13" y="13" width="8" height="8" rx="1"/><circle cx="7" cy="7" r="1" fill="currentColor"/></svg>' }
function iconMenu() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="4" width="18" height="16" rx="2"/><line x1="7" y1="9" x2="13" y2="9"/><line x1="7" y1="13" x2="13" y2="13"/><line x1="7" y1="17" x2="11" y2="17"/><line x1="16" y1="9" x2="18" y2="9"/><line x1="16" y1="13" x2="18" y2="13"/></svg>' }
function iconBag() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 8h14l-1 12H6L5 8z"/><path d="M9 8V6a3 3 0 0 1 6 0v2"/></svg>' }
// iconGeneric 占位:后端新增 schema 但前端还没配专属 icon 时的兜底。
// 不阻塞产品上线新组件,后续再按需补 ICON_MAP。
function iconGeneric() { return '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="4" y="4" width="16" height="16" rx="3"/><line x1="4" y1="10" x2="20" y2="10"/><line x1="10" y1="10" x2="10" y2="20"/></svg>' }

const selectedBlock = computed(() =>
  selectedIndex.value >= 0 && selectedIndex.value < blocks.value.length
    ? blocks.value[selectedIndex.value]
    : null
)
const currentSchema = computed(() => {
  if (!selectedBlock.value) return null
  return blockSchemas.value[selectedBlock.value.type] || null
})

// 链接自动完成:站内页面 + 常用锚点
const linkOptions = computed(() => {
  const opts: { value: string; label: string }[] = []
  for (const p of pages.value) {
    opts.push({ value: p.path, label: `${p.name} (${p.path})` })
  }
  opts.push({ value: '#contact', label: '#contact (联系区块锚点)' })
  return opts
})

// 切换页面
async function switchPage(id: number) {
  if (id === activePageId.value) return
  if (dirty.value && !confirm('当前页面有未保存改动,切换会丢弃。继续?')) return
  activePageId.value = id
  loadActivePageBlocks()
  refreshPreview()
  dirty.value = false
}

// 加载
async function load() {
  const [s, p] = await Promise.all([
    sitesApi.get(siteId),
    sitesApi.listPages(siteId),
  ])
  site.value = s.data
  pages.value = (p.data.items || []).sort((a, b) => a.sort_order - b.sort_order)
  if (pages.value.length && !activePageId.value) {
    activePageId.value = pages.value.find((x) => x.is_home === 1)?.id || pages.value[0].id
    loadActivePageBlocks()
  }
  refreshPreview()
}

function loadActivePageBlocks() {
  const p = pages.value.find((x) => x.id === activePageId.value)
  if (!p) { blocks.value = []; return }
  try {
    blocks.value = Array.isArray(p.layout)
      ? (p.layout as unknown as BlockNode[])
      : JSON.parse((p.layout as unknown as string) || '[]')
  } catch {
    blocks.value = []
  }
  selectedIndex.value = -1
}

// refreshPreview: 用户点"刷新"按钮 / 切页面 / 保存完成时调用。
// 同时更新 src 兜底(供首次没有 srcdoc 时使用),并立刻拉一次最新 HTML 到 srcdoc。
async function refreshPreview() {
  refreshing.value = true
  if (!site.value) { refreshing.value = false; return }
  const page = pages.value.find((x) => x.id === activePageId.value)
  const path = page?.path === '/' ? '' : page?.path || ''
  previewURL.value = `/s/${site.value.slug}${path}?_ts=${Date.now()}`
  try {
    await runLivePreview()
  } finally {
    refreshing.value = false
  }
}

// 实时预览:把当前未保存的 blocks 提交给后端 preview-page,后端用同一管线渲染回 HTML
// 取消上一次 in-flight 调用,避免快速拖动期间多次结果错序
let liveAbort: AbortController | null = null
let liveTimer: ReturnType<typeof setTimeout> | null = null
async function runLivePreview() {
  if (!site.value || !activePageId.value) return
  const page = pages.value.find((x) => x.id === activePageId.value)
  if (!page) return
  if (liveAbort) liveAbort.abort()
  liveAbort = new AbortController()
  livePreviewing.value = true
  try {
    const { data } = await sitesApi.previewPage(siteId, {
      path: page.path,
      layout: blocks.value as unknown[],
      seo_title: page.seo_title || '',
      seo_description: page.seo_description || '',
    })
    if (typeof data === 'string' && data.length > 0) {
      previewSrcDoc.value = data
    }
  } catch (err) {
    const e = err as { name?: string; code?: string }
    if (e && (e.name === 'CanceledError' || e.code === 'ERR_CANCELED')) return
    // 实时预览失败不打扰用户,落回 src 模式(保留旧 srcdoc 也行,但 src 更新鲜)
    console.warn('preview-page failed', err)
  } finally {
    livePreviewing.value = false
  }
}

// 防抖 debounce:dirty 触发实时刷新
function scheduleLivePreview() {
  if (liveTimer) clearTimeout(liveTimer)
  liveTimer = setTimeout(() => { void runLivePreview() }, 500)
}

async function loadBlockSchemas() {
  try {
    const { data } = await sitesApi.listBlockSchemas()
    const map: Record<string, BlockSchema> = {}
    for (const s of data.items) map[s.type] = s
    blockSchemas.value = map
  } catch { /* ignore */ }
}

// ── Sortable 拖拽 ──
const blockListEl = ref<HTMLElement | null>(null)
const blockLibEl = ref<HTMLElement | null>(null)
let listSortable: Sortable | null = null
let libSortable: Sortable | null = null

function initSortable() {
  if (blockLibEl.value && !libSortable) {
    libSortable = Sortable.create(blockLibEl.value, {
      group: { name: 'site-blocks', pull: 'clone', put: false },
      sort: false,
      animation: 150,
      ghostClass: 'sortable-ghost',
    })
  }
  if (blockListEl.value && !listSortable) {
    listSortable = Sortable.create(blockListEl.value, {
      group: 'site-blocks',
      animation: 150,
      handle: '.block-list__handle',
      ghostClass: 'sortable-ghost',
      onAdd: (evt) => {
        // 从区块库拖入
        const type = evt.item.getAttribute('data-type')
        const idx = evt.newIndex ?? blocks.value.length
        evt.item.remove() // 清掉 sortable 添加的克隆 DOM,由 Vue 重新渲染
        if (type) {
          const next = blocks.value.slice()
          next.splice(idx, 0, { type, props: {} })
          blocks.value = next
          dirty.value = true
        }
      },
      onUpdate: (evt) => {
        // 列表内拖排
        const from = evt.oldIndex
        const to = evt.newIndex
        if (from == null || to == null || from === to) return
        const arr = blocks.value.slice()
        const [item] = arr.splice(from, 1)
        arr.splice(to, 0, item)
        blocks.value = arr
        dirty.value = true
        // 重新渲染会让 sortable DOM 也对齐,无需手动修复
      },
    })
  }
}
function destroySortable() {
  listSortable?.destroy(); listSortable = null
  libSortable?.destroy(); libSortable = null
}

// 复制 / 删除
function duplicateBlock(i: number) {
  const src = blocks.value[i]
  if (!src) return
  const clone = JSON.parse(JSON.stringify(src))
  const next = blocks.value.slice()
  next.splice(i + 1, 0, clone)
  blocks.value = next
  selectedIndex.value = i + 1
  dirty.value = true
  message.success('已复制,可在弹窗里改属性区分')
}
function removeBlock(i: number) {
  const next = blocks.value.slice()
  next.splice(i, 1)
  blocks.value = next
  if (selectedIndex.value === i) selectedIndex.value = -1
  else if (selectedIndex.value > i) selectedIndex.value--
  dirty.value = true
}

// 点击区块 → 打开弹窗编辑
function openEditBlock(i: number) {
  selectedIndex.value = i
  editOpen.value = true
}
watch(editOpen, (v) => {
  // 关闭弹窗时刷新预览(深度变更已被 watch(blocks) 捕获,这里只兜底无关闭情况)
  if (!v) scheduleLivePreview()
})

// 任何对 blocks 的深层修改都触发实时预览(拖入 / 拖排 / 字段值变更)
// deep:true 因为 props 是嵌套对象;immediate:false 避免初次加载就调用
watch(blocks, () => {
  scheduleLivePreview()
}, { deep: true })

// 图库选择器
const imagePickerOpen = ref(false)
const pickingKey = ref('')
const pendingListImageTarget = ref<{ fieldKey: string; idx: number; subKey: string } | null>(null)
const gallery = ref<GalleryItem[]>([])
const imageSearchKw = ref('')
const uploadingImage = ref(false)

// reload=true 时强制重新拉(用于上传完毕后看到最新)
async function ensureGallery(reload = false) {
  if (!reload && gallery.value.length) return
  try {
    const { data } = await galleryApi.list({
      page_size: 80,
      keyword: imageSearchKw.value.trim() || undefined,
    })
    gallery.value = data.items
  } catch { gallery.value = [] }
}
function onSearchGallery() {
  void ensureGallery(true)
}
async function onPickImage(key: string) {
  pickingKey.value = key
  pendingListImageTarget.value = null
  imageSearchKw.value = ''
  imagePickerOpen.value = true
  await ensureGallery(true)
}
async function onPickImageList(payload: { fieldKey: string; idx: number; subKey: string }) {
  pendingListImageTarget.value = payload
  pickingKey.value = ''
  imageSearchKw.value = ''
  imagePickerOpen.value = true
  await ensureGallery(true)
}

// before-upload 钩子:走自定义上传,上传完同步进图库 + 自动选中
// 返回 false 阻止 antd 默认行为(默认会走 action URL,我们要走 galleryApi.upload)
function onBeforeUploadImage(file: File): boolean {
  if (!file.type.startsWith('image/')) {
    message.error('只能上传图片文件')
    return false
  }
  // 8MB 上限,与后端默认限制接近
  if (file.size > 8 * 1024 * 1024) {
    message.error('图片大小不能超过 8MB')
    return false
  }
  void doUploadImage(file)
  return false
}
async function doUploadImage(file: File) {
  uploadingImage.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const { data } = await galleryApi.upload(fd)
    // prepend 到图库,这样用户立刻能看到
    gallery.value = [data, ...gallery.value]
    message.success('已上传并入库,可继续选用')
    // 同时也直接 pick 为目标字段:这是"上传即用"的常见体验
    pickImage(data.url)
  } catch (err) {
    const e = err as { response?: { data?: { message?: string } } }
    message.error(e?.response?.data?.message || '上传失败,请稍后再试')
  } finally {
    uploadingImage.value = false
  }
}
function pickImage(url: string) {
  if (pendingListImageTarget.value && selectedBlock.value) {
    const { fieldKey, idx, subKey } = pendingListImageTarget.value
    const props = selectedBlock.value.props || {}
    const arr = Array.isArray(props[fieldKey]) ? [...(props[fieldKey] as Record<string, unknown>[])] : []
    if (arr[idx]) {
      arr[idx] = { ...arr[idx], [subKey]: url }
      ;(selectedBlock.value.props as Record<string, unknown>)[fieldKey] = arr
    }
    pendingListImageTarget.value = null
  } else if (pickingKey.value && selectedBlock.value) {
    if (!selectedBlock.value.props) selectedBlock.value.props = {}
    ;(selectedBlock.value.props as Record<string, unknown>)[pickingKey.value] = url
    if (!selectedBlock.value.binding) selectedBlock.value.binding = {}
    selectedBlock.value.binding[pickingKey.value] = 'manual'
  }
  imagePickerOpen.value = false
  dirty.value = true
}

// AI 帮我写单字段
async function aiWrite(key: string) {
  if (!selectedBlock.value) return
  aiBusyKey.value = key
  try {
    const { data } = await aiHelpersApi.siteCopy({
      block_type: selectedBlock.value.type,
      prop_key: key,
      current: String((selectedBlock.value.props || {})[key] || ''),
      block_props: selectedBlock.value.props || {},
      site_name: site.value?.name || '',
    })
    if (data.text) {
      if (!selectedBlock.value.props) selectedBlock.value.props = {}
      ;(selectedBlock.value.props as Record<string, unknown>)[key] = data.text
      if (!selectedBlock.value.binding) selectedBlock.value.binding = {}
      selectedBlock.value.binding[key] = 'manual'
      dirty.value = true
      message.success('已填入,如不合适可继续编辑')
    }
  } finally {
    aiBusyKey.value = ''
  }
}

// AI 重写整个区块
//
// 调用 /ai-helpers/site-fill-block 一次性拿到整 block 的 props(含 features /
// items / members 等 list)。比之前的"对每个 text 字段并发调 site-copy"快很多,
// 也避免多个字段之间文案不连贯;list 字段在旧实现里完全无法填,现在补齐。
//
// 图片字段后端会强制返回空字符串 — 用户后续在图库选或 AI 生图。
async function aiRewriteBlock() {
  if (!selectedBlock.value || !currentSchema.value) return
  aiRewriteBusy.value = true
  try {
    const block = selectedBlock.value
    const { data } = await aiHelpersApi.siteFillBlock({
      block_type: block.type,
      current_props: block.props || {},
      site_name: site.value?.name || '',
    })
    const props = data.props || {}
    if (!block.props) block.props = {}
    if (!block.binding) block.binding = {}
    let updated = 0
    for (const [key, val] of Object.entries(props)) {
      // 空字符串说明 LLM 主动跳过(image / color 类),保留用户原值
      if (val === '' || val === null || val === undefined) continue
      (block.props as Record<string, unknown>)[key] = val
      block.binding[key] = 'manual'
      updated++
    }
    dirty.value = true
    if (updated > 0) message.success(`已重写 ${updated} 个字段`)
    else message.warning('AI 没生成有效内容,请稍后重试')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || 'AI 填充失败,请稍后重试')
  } finally {
    aiRewriteBusy.value = false
  }
}

// AI 仅填某个 list 字段 — 不动 block 其他 props,不动用户已填的列表项之外的字段。
//
// 行为与 aiRewriteBlock 互补:
//   - 整 block 重写 → 全字段都换(慎用)
//   - 单 list 填充 → 用户已经写了 hero / title,但 features 还空,只填 features
async function aiFillList(key: string) {
  if (!selectedBlock.value || !currentSchema.value) return
  if (aiFillListKey.value) return // 已有 list 在跑,避免并发同列表多次发请求
  aiFillListKey.value = key
  try {
    const block = selectedBlock.value
    const { data } = await aiHelpersApi.siteFillList({
      block_type: block.type,
      list_key: key,
      sibling_props: block.props || {},
    })
    if (!data.items || data.items.length === 0) {
      message.warning('AI 没生成有效条目,请稍后重试')
      return
    }
    if (!block.props) block.props = {}
    ;(block.props as Record<string, unknown>)[key] = data.items
    if (!block.binding) block.binding = {}
    block.binding[key] = 'manual'
    dirty.value = true
    message.success(`已填充 ${data.items.length} 条`)
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || 'AI 填充失败,请稍后重试')
  } finally {
    aiFillListKey.value = ''
  }
}

// 保存 / 发布
async function onSave() {
  if (!activePageId.value) return
  saving.value = true
  try {
    await sitesApi.updatePage(siteId, activePageId.value, {
      layout: blocks.value as unknown as Page['layout'],
    })
    message.success('已保存')
    dirty.value = false
    await nextTick()
    refreshPreview()
  } finally {
    saving.value = false
  }
}
async function onPublish() {
  await onSave()
  try {
    // X-Silent:认证未通过(cert_unverified)时由 handleCertGate 弹"去认证"对话框,不走全局 toast。
    await sitesApi.publish(siteId, undefined, { headers: { 'X-Silent': '1' } })
    message.success('已发布,访客可访问')
  } catch (e) {
    if (!handleCertGate(e, router)) {
      const data = (e as { response?: { data?: { error?: string } } })?.response?.data
      message.error(data?.error || '发布失败')
    }
  }
}
function openPreview() {
  // 草稿站点对外渲染必然 404(GetSiteForPublic 只返回 published)。未上线时给场景化引导,
  // 不把企业甩到无差别的对外 404。编辑器内的实时预览(iframe)仍可看草稿全貌。
  if (site.value?.status !== 'published') {
    message.info('官网尚未上线:在「我的官网」打开上线开关(未认证企业需先完成企业认证)后才能对外访问')
    return
  }
  const page = pages.value.find((x) => x.id === activePageId.value)
  const path = page?.path === '/' ? '' : page?.path || ''
  window.open(`/s/${site.value?.slug}${path}`, '_blank')
}

// ── 页面设置:SEO + 结构化数据(schema.org JSON-LD) ──────────────────────
const pageSettingsOpen = ref(false)
const savingPageSettings = ref(false)
const schemaAILoading = ref(false)
const seoTitleAILoading = ref(false)
const seoDescAILoading = ref(false)
const schemaError = ref('')
const pageSettings = reactive({ seo_title: '', seo_description: '', schema_jsonld: '' })

// schemaToText:后端返回的 schema_jsonld 是原始 JSON(对象/数组)或字符串;统一转成可编辑文本。
function schemaToText(v: unknown): string {
  if (v == null || v === '') return ''
  if (typeof v === 'string') return v
  try { return JSON.stringify(v, null, 2) } catch { return '' }
}

function openPageSettings() {
  const p = pages.value.find((x) => x.id === activePageId.value)
  if (!p) { message.warning('请先选择页面'); return }
  pageSettings.seo_title = p.seo_title || ''
  pageSettings.seo_description = p.seo_description || ''
  pageSettings.schema_jsonld = schemaToText(p.schema_jsonld)
  schemaError.value = ''
  pageSettingsOpen.value = true
}

// validateSchema:轻量前端校验(合法 JSON + 带 @context),仅给即时反馈;权威校验在后端。
function validateSchema(): boolean {
  const raw = pageSettings.schema_jsonld.trim()
  if (raw === '') { schemaError.value = ''; return true }
  let parsed: unknown
  try { parsed = JSON.parse(raw) } catch { schemaError.value = '不是合法 JSON'; return false }
  const hasCtx = (o: unknown) => !!o && typeof o === 'object' && '@context' in (o as Record<string, unknown>)
  if (Array.isArray(parsed)) {
    if (!parsed.length || !parsed.every(hasCtx)) { schemaError.value = '数组每项都应是带 @context 的对象'; return false }
  } else if (!hasCtx(parsed)) {
    schemaError.value = '缺少 @context(应为 "https://schema.org")'; return false
  }
  schemaError.value = ''
  return true
}

function formatSchema() {
  const raw = pageSettings.schema_jsonld.trim()
  if (!raw) return
  try { pageSettings.schema_jsonld = JSON.stringify(JSON.parse(raw), null, 2); schemaError.value = '' }
  catch { schemaError.value = '不是合法 JSON,无法格式化' }
}

// pageVisibleText:抽取当前页可见文案(标题/副标等),作为 AI 生成 schema 的 grounding 补充。
function pageVisibleText(): string {
  const parts: string[] = []
  for (const b of blocks.value) {
    const props = b.props || {}
    for (const k of ['title', 'subtitle', 'desc', 'description']) {
      const v = (props as Record<string, unknown>)[k]
      if (typeof v === 'string' && v.trim()) parts.push(v.trim())
    }
  }
  return parts.join(' / ').slice(0, 800)
}

// aiGenSeo:为 SEO 标题 / 描述一键 AI 生成。与 aiGenSchema 同源 grounding(企业资料/知识库/本页可见文案),
// 按 field 分别调用,只填对应字段;已填内容作为底稿润色。
async function aiGenSeo(field: 'title' | 'description') {
  if (!site.value) return
  const p = pages.value.find((x) => x.id === activePageId.value)
  const loadingRef = field === 'title' ? seoTitleAILoading : seoDescAILoading
  if (loadingRef.value) return
  loadingRef.value = true
  try {
    const current = (field === 'title' ? pageSettings.seo_title : pageSettings.seo_description).trim()
    const { data } = await aiHelpersApi.siteSeo({
      field,
      site_name: site.value.name,
      page_name: p?.name || '',
      page_summary: pageVisibleText(),
      current: current || undefined,
    })
    if (data.warn === 'context-empty') {
      message.warning('请先在「企业资料 / 知识库」补充信息,或先为本页添加一些内容,AI 才能生成')
      return
    }
    if (!data.text) { message.warning('AI 未生成有效内容,请重试'); return }
    if (field === 'title') pageSettings.seo_title = data.text
    else pageSettings.seo_description = data.text
    message.success('已生成,可继续编辑后保存')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || 'AI 生成失败,请稍后重试')
  } finally {
    loadingRef.value = false
  }
}

async function aiGenSchema() {
  if (!site.value) return
  const p = pages.value.find((x) => x.id === activePageId.value)
  schemaAILoading.value = true
  try {
    const path = p?.path === '/' ? '' : p?.path || ''
    const base = site.value.custom_domain
      ? `https://${site.value.custom_domain}`
      : `${location.origin}/s/${site.value.slug}`
    const { data } = await aiHelpersApi.siteSchema({
      site_name: site.value.name,
      site_url: base + path,
      page_title: pageSettings.seo_title || p?.name || '',
      page_summary: pageVisibleText(),
      current: pageSettings.schema_jsonld.trim() || undefined,
    })
    if (data.warn === 'context-empty') {
      message.warning('请先在「企业资料 / 知识库」补充信息,AI 才能生成结构化数据')
      return
    }
    if (!data.schema) { message.warning('AI 未生成有效结构化数据,请重试'); return }
    try { pageSettings.schema_jsonld = JSON.stringify(JSON.parse(data.schema), null, 2) }
    catch { pageSettings.schema_jsonld = data.schema }
    validateSchema()
    message.success('已生成,可继续编辑后保存')
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || 'AI 生成失败,请稍后重试')
  } finally {
    schemaAILoading.value = false
  }
}

async function savePageSettings() {
  if (!activePageId.value) return
  if (!validateSchema()) { message.error('结构化数据格式有误:' + schemaError.value); return }
  savingPageSettings.value = true
  try {
    await sitesApi.updatePage(siteId, activePageId.value, {
      seo_title: pageSettings.seo_title,
      seo_description: pageSettings.seo_description,
      // 传字符串;空串后端归一为 NULL(清除)。
      schema_jsonld: pageSettings.schema_jsonld.trim(),
    })
    // 同步本地 page 记录,避免重开抽屉看到旧值
    const p = pages.value.find((x) => x.id === activePageId.value)
    if (p) {
      p.seo_title = pageSettings.seo_title
      p.seo_description = pageSettings.seo_description
      p.schema_jsonld = pageSettings.schema_jsonld.trim()
    }
    message.success('已保存')
    pageSettingsOpen.value = false
    await nextTick()
    refreshPreview()
  } catch (err) {
    const e = err as { response?: { data?: { error?: string } } }
    message.error(e?.response?.data?.error || '保存失败')
  } finally {
    savingPageSettings.value = false
  }
}

// ── AI 生成整页布局(#3b) ────────────────────────────────────────────────
const aiLayoutOpen = ref(false)
const aiLayoutLoading = ref(false)
const aiLayoutDesc = ref('')
const aiLayoutKind = ref('home')
const aiLayoutBlocks = ref<BlockNode[]>([])
const aiLayoutKindOptions = [
  { value: 'home', label: '首页' },
  { value: 'about', label: '关于我们' },
  { value: 'service', label: '服务 / 产品' },
  { value: 'contact', label: '联系我们' },
]

const aiLayoutHintLoading = ref(false)

// 取当前正在编辑页面的名称(作为整页布局/起草的 grounding)。
function currentPageName(): string {
  return pages.value.find((x) => x.id === activePageId.value)?.name || ''
}

function openAILayout() {
  aiLayoutBlocks.value = []
  aiLayoutOpen.value = true
}

// AI 起草:不必自己想"页面要表达什么",后端按当前页名 + 企业资料 + 知识库生成一句描述草稿。
async function draftAILayoutHint() {
  aiLayoutHintLoading.value = true
  try {
    const { data } = await aiHelpersApi.siteLayoutHint({
      page_name: currentPageName(),
      page_kind: aiLayoutKind.value,
    })
    const text = (data.text || '').trim()
    if (!text) { message.warning('AI 未能起草,请补充企业资料/知识库后重试'); return }
    aiLayoutDesc.value = text
    if (data.warn === 'context-empty') {
      message.info('企业资料/知识库较空,建议先补全资料再起草')
    } else {
      message.success('已起草页面目标,可微调后点「生成」')
    }
  } catch (err) {
    message.error(aiErrorText(err, 'AI 起草失败,请稍后重试'))
  } finally {
    aiLayoutHintLoading.value = false
  }
}

async function genAILayout() {
  aiLayoutLoading.value = true
  try {
    const { data } = await aiHelpersApi.siteLayout({
      description: aiLayoutDesc.value.trim(),
      page_kind: aiLayoutKind.value,
      page_name: currentPageName(),
      site_name: site.value?.name || '',
    })
    const list = (data.blocks || []).filter((b) => b && b.type)
    if (!list.length) { message.warning('AI 未生成有效布局,请补充描述后重试'); return }
    aiLayoutBlocks.value = list as BlockNode[]
    if (data.warn === 'context-empty') {
      message.info('企业资料/知识库较空,已生成通用骨架,建议补全资料后重生成')
    }
  } catch (err) {
    message.error(aiErrorText(err, 'AI 生成失败,请稍后重试'))
  } finally {
    aiLayoutLoading.value = false
  }
}

// aiErrorText 区分"请求超时"与"后端业务错误":整页布局是最重的单次生成,
// 即便已把超时抬到 120s,极端情况仍可能超时,给出比"网络不畅"更准确的提示。
function aiErrorText(err: unknown, fallback: string): string {
  const e = err as { code?: string; response?: { data?: { error?: string } } }
  if (e?.response?.data?.error) return e.response.data.error
  if (e?.code === 'ECONNABORTED') return 'AI 生成耗时较长已超时,请稍后重试(可先补全企业资料以加快生成)'
  return fallback
}

// 点 OK:未生成则先生成;已生成则应用覆盖当前页区块(不直接落库,用户可保存或放弃)。
async function onAILayoutOk() {
  if (!aiLayoutBlocks.value.length) {
    await genAILayout()
    return
  }
  blocks.value = aiLayoutBlocks.value.map((b) => ({
    type: b.type,
    variant: b.variant,
    props: b.props || {},
  }))
  selectedIndex.value = -1
  dirty.value = true
  aiLayoutOpen.value = false
  message.success(`已应用 ${blocks.value.length} 个区块,记得点「保存」`)
  await nextTick()
  runLivePreview()
}

// 新建 / 删除页面
const newPageOpen = ref(false)
const creatingPage = ref(false)
const newPage = reactive({ name: '', path: '', seo_title: '' })
async function onCreatePage() {
  const name = newPage.name.trim()
  let path = newPage.path.trim()
  if (!name || !path) { message.warning('名称和路径必填'); return }
  if (!path.startsWith('/')) path = '/' + path
  // 去末尾斜杠,与后端 site.CanonicalPagePath / 渲染侧 normalizeSubPath 同口径:
  // 否则「/about/ 存、/about 查」永远匹配不到 → 新建页面打开 404(本次修复的根因)。
  if (path.length > 1) path = path.replace(/\/+$/, '')
  if (!/^\/[a-z0-9-/]*$/.test(path)) { message.error('路径只能用英文字母/数字/连字符'); return }
  if (pages.value.some((p) => p.path === path)) { message.error('路径已存在'); return }
  creatingPage.value = true
  try {
    const { data } = await sitesApi.createPage(siteId, {
      name, path, seo_title: newPage.seo_title || '',
      layout: [] as unknown as Page['layout'],
      sort_order: pages.value.length,
    })
    pages.value.push(data)
    activePageId.value = data.id
    loadActivePageBlocks()
    refreshPreview()
    newPageOpen.value = false
    newPage.name = ''; newPage.path = ''; newPage.seo_title = ''
    message.success('页面已创建,可从右侧拖区块开始搭建')
  } finally {
    creatingPage.value = false
  }
}
async function onDeletePage(p: Page) {
  if (p.is_home === 1) { message.warning('首页不可删除'); return }
  if (!confirm(`删除页面「${p.name}」?该页所有内容会一并删除`)) return
  await sitesApi.removePage(siteId, p.id)
  pages.value = pages.value.filter((x) => x.id !== p.id)
  if (activePageId.value === p.id) {
    const home = pages.value.find((x) => x.is_home === 1) || pages.value[0]
    if (home) {
      activePageId.value = home.id
      loadActivePageBlocks()
      refreshPreview()
    }
  }
  message.success('已删除')
}

onMounted(async () => {
  // 未开通「立门面」:编辑器对该企业无意义,且 /sites/:id 受 StorefrontGate 保护会 403。
  // 探测后直接退回「我的官网」(那里有统一的"未开通"空态),不渲染破碎的空编辑器。
  try {
    const { data } = await sitesApi.storefrontStatus()
    if (!data.enabled) {
      message.info('「官网与获客」功能未开通,请联系平台运营开通')
      router.replace('/sites')
      return
    }
  } catch {
    /* 探测失败按已开通继续,load 自身再兜底 */
  }
  await load()
  loadBlockSchemas()
  await nextTick()
  initSortable()
  setupPreviewResizeObs()
})
onBeforeUnmount(() => {
  destroySortable()
  resizeObs?.disconnect()
})
</script>

<style scoped>
.editor-wrap { display: flex; flex-direction: column; height: calc(100dvh - 72px - 64px); margin: calc(-1 * var(--g-space-4)); }
.editor-bar {
  display: flex; align-items: center; gap: 12px;
  padding: 8px 16px; background: var(--g-bg-card); border-bottom: 1px solid var(--g-border-light);
  flex-wrap: nowrap;
}
.editor-bar__left { display: flex; align-items: center; gap: 12px; flex: 0 0 auto; }
.editor-bar__title { font-weight: 600; }
.editor-bar__pages { display: flex; gap: 6px; align-items: center; overflow-x: auto; flex: 1; padding: 0 16px; min-width: 0; }
.editor-bar__right { flex: 0 0 auto; }

.page-tab {
  display: flex; align-items: center; gap: 6px;
  padding: 6px 10px; border-radius: 6px; cursor: pointer;
  font-size: 13px; color: var(--g-text-2); border: 1px solid transparent;
  white-space: nowrap; transition: all .15s;
}
.page-tab:hover { background: var(--g-bg-subtle); }
.page-tab.active { background: var(--g-primary-bg-2); color: var(--g-primary-active); border-color: var(--g-primary-border); }
.page-tab__path { color: var(--g-text-4); font-size: 11px; font-family: ui-monospace, monospace; }
.page-tab__del { color: var(--g-text-4); padding: 0 4px; font-size: 16px; line-height: 1; }
.page-tab__del:hover { color: var(--g-danger); }

/* 主体三栏:左大预览 / 中间区块列表 / 右区块库 */
.editor-body {
  display: grid;
  grid-template-columns: 1fr 320px 230px;
  flex: 1; min-height: 0;
  gap: 0;
}
.editor-preview {
  background: var(--g-bg-page-gradient); padding: 12px 16px 16px;
  min-width: 0; display: flex; flex-direction: column;
}
.editor-blocks { background: var(--g-bg-subtle); border-left: 1px solid var(--g-border-light); padding: 12px; overflow-y: auto; }
.editor-library { background: var(--g-bg-subtle); border-left: 1px solid var(--g-border-light); padding: 12px; overflow-y: auto; }

/* 预览顶部工具栏:设备切换 + 状态 */
.preview-toolbar {
  display: flex; align-items: center; gap: 10px;
  padding: 6px 10px; margin-bottom: 10px;
  background: var(--g-bg-card); border-radius: 8px; border: 1px solid var(--g-border-light);
  flex: 0 0 auto;
}
.preview-toolbar__size { font-size: 11.5px; color: var(--g-text-4); font-family: ui-monospace, monospace; }
.preview-toolbar__live { font-size: 12px; color: var(--g-primary); display: inline-flex; align-items: center; gap: 4px; }
.preview-toolbar__dirty { font-size: 12px; color: var(--g-warning, #d97706); }
.preview-toolbar :deep(.ant-radio-group) { display: inline-flex; }

/* 预览容器:灰色衬底,内部以"设计宽度"渲染再 scale 等比缩到容器可见区域 */
.preview-frame {
  background: #f1f5f9; flex: 1; border-radius: 12px; overflow: auto;
  box-shadow: inset 0 0 0 1px var(--g-border-light); position: relative;
  display: flex; align-items: flex-start; justify-content: center;
  padding: 12px;
}
/* spacer 占缩放"后"的尺寸,让 frame 知道实际滚动范围 */
.preview-stage-spacer {
  position: relative;
  flex: 0 0 auto;
  display: block;
  margin: auto;  /* 在 frame 里水平居中 */
}
/* stage 用设计像素 + transform: scale 缩放;transform-origin 左上角对齐 spacer */
.preview-stage {
  position: absolute; top: 0; left: 0;
  background: #fff;
  transform-origin: top left;
  box-shadow: 0 6px 24px rgba(15, 23, 42, .10);
  border-radius: 6px;
  overflow: hidden;
  transition: width .2s ease, height .2s ease;
}
.preview-frame--tablet .preview-stage { border-radius: 18px; box-shadow: 0 8px 28px rgba(0, 0, 0, .14); }
.preview-frame--mobile .preview-stage { border-radius: 24px; box-shadow: 0 10px 30px rgba(0, 0, 0, .18); }

.preview-iframe { width: 100%; height: 100%; border: 0; display: block; background: #fff; }
.preview-empty { display: flex; align-items: center; justify-content: center; height: 100%; color: var(--g-text-4); }

/* 中间区块列表 */
.editor-blocks__head { display: flex; justify-content: space-between; align-items: center; gap: 6px; margin-bottom: 10px; padding: 0 4px; }
.editor-blocks__title { font-weight: 600; font-size: 14px; }
.editor-blocks__count { font-size: 12px; color: var(--g-text-4); margin-right: auto; }
.editor-blocks__ai { padding: 0 4px; }

/* 页面设置抽屉:结构化数据 */
.schema-toolbar { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.schema-err { font-size: 12px; color: #ef4444; }
.schema-ok { font-size: 12px; color: #16a34a; }
.schema-textarea :deep(textarea) { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12.5px; }
.schema-hint { font-size: 11px; color: var(--g-text-4); margin-top: 4px; line-height: 1.5; }
.drawer-footer {
  position: absolute; left: 0; right: 0; bottom: 0;
  padding: 10px 16px; border-top: 1px solid var(--g-border-light);
  background: var(--g-bg-overlay); display: flex; justify-content: flex-end; gap: 8px;
}

/* AI 布局预览 */
.ai-layout-preview { background: var(--g-bg-subtle, #f8fafc); border-radius: 8px; padding: 10px 14px; }
.ai-layout-preview__title { font-size: 12.5px; color: var(--g-text-3); margin-bottom: 6px; }
.ai-layout-preview__list { margin: 0; padding-left: 20px; font-size: 13px; line-height: 1.9; }
.ai-layout-preview__variant { color: var(--g-text-4); font-size: 12px; margin-left: 6px; }
.ai-layout-preview__note { margin-top: 8px; font-size: 12px; color: var(--g-text-3); line-height: 1.6; }

.block-list { display: flex; flex-direction: column; gap: 6px; min-height: 200px; }
.block-list__item {
  display: flex; align-items: center; gap: 8px;
  padding: 8px 10px; background: var(--g-bg-card); border: 1px solid var(--g-border-light); border-radius: 8px;
  cursor: pointer; transition: all .15s;
}
.block-list__item:hover { border-color: var(--g-primary); box-shadow: 0 2px 8px rgba(15, 23, 42, .04); }
.block-list__handle {
  color: var(--g-text-4); cursor: grab; user-select: none;
  font-size: 14px; line-height: 1;
  flex: 0 0 auto;
}
.block-list__handle:active { cursor: grabbing; }
.block-list__icon {
  flex: 0 0 24px; width: 24px; height: 24px;
  display: flex; align-items: center; justify-content: center;
  color: var(--g-primary); background: var(--g-primary-bg-2);
  border-radius: 6px;
}
.block-list__main { flex: 1; min-width: 0; }
.block-list__name { font-size: 13px; font-weight: 500; }
.block-list__variant {
  font-size: 11px; color: var(--g-text-4); margin-top: 1px;
  font-family: ui-monospace, monospace;
}
.block-list__ops { display: flex; gap: 2px; flex: 0 0 auto; }
.block-list__empty {
  padding: 32px 12px; text-align: center;
  color: var(--g-text-4); font-size: 12px;
  background: var(--g-bg-card); border: 1.5px dashed var(--g-border-light); border-radius: 8px;
}

/* 右侧区块库 */
.editor-library__head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 10px; padding: 0 4px; }
.editor-library__title { font-weight: 600; font-size: 14px; }
.editor-library__hint { font-size: 11px; color: var(--g-text-4); }

.block-lib {
  display: grid; grid-template-columns: 1fr 1fr; gap: 6px;
}
.block-lib__item {
  background: var(--g-bg-card); border: 1px solid var(--g-border-light); border-radius: 8px;
  padding: 10px 6px; cursor: grab; font-size: 12px;
  display: flex; flex-direction: column; gap: 4px; align-items: center;
  transition: all .15s; color: var(--g-text-2); user-select: none;
}
.block-lib__item:hover { border-color: var(--g-primary); color: var(--g-primary); background: var(--g-primary-bg-2); }
.block-lib__item:active { cursor: grabbing; transform: scale(.96); }
.block-lib__icon { width: 24px; height: 24px; display: flex; align-items: center; justify-content: center; color: var(--g-primary); }
.block-lib__label { font-weight: 500; text-align: center; }

/* Sortable 拖拽中样式 */
.sortable-ghost { opacity: .35; }

/* 图库 */
.img-picker__toolbar { display: flex; align-items: center; gap: 10px; margin-bottom: 12px; }
.img-picker__hint { font-size: 12px; color: var(--g-text-4); }
.img-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(140px, 1fr)); gap: 10px; max-height: 60vh; overflow-y: auto; padding: 2px; }
.img-grid__item { position: relative; border: 1px solid var(--g-border-light); border-radius: 8px; overflow: hidden; cursor: pointer; transition: all .15s; background: var(--g-bg-card); }
.img-grid__item:hover { border-color: var(--g-primary); transform: translateY(-1px); box-shadow: 0 4px 12px rgba(15, 23, 42, .08); }
.img-grid__item img { width: 100%; aspect-ratio: 1; object-fit: cover; display: block; background: var(--g-bg-subtle); }
.img-grid__name { padding: 4px 8px; font-size: 11px; color: var(--g-text-3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.img-grid__src {
  position: absolute; top: 6px; right: 6px;
  background: linear-gradient(135deg, #818cf8, #6366f1); color: #fff;
  font-size: 10px; line-height: 1; padding: 3px 6px; border-radius: 4px; font-weight: 600;
}

@media (max-width: 1100px) {
  .editor-body { grid-template-columns: 1fr 280px 200px; }
}
@media (max-width: 900px) {
  .editor-wrap { height: auto; min-height: calc(100dvh - 88px); }
  .editor-bar { align-items: flex-start; flex-wrap: wrap; }
  .editor-bar__pages { order: 3; width: 100%; flex-basis: 100%; padding: 6px 0 0; }
  .editor-bar__right { margin-left: auto; }
  .editor-body { grid-template-columns: 1fr; grid-auto-rows: minmax(260px, auto); }
  .editor-blocks, .editor-library { border-left: 0; border-top: 1px solid var(--g-border-light); }
}
@media (max-width: 480px) {
  .editor-wrap { margin: -12px; }
  .editor-bar { padding: 10px 12px; }
  .editor-bar__left { min-width: 0; flex: 1; flex-wrap: wrap; }
  .editor-bar__title { max-width: 160px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .editor-bar__right { width: 100%; display: flex; flex-wrap: wrap; gap: 6px; }
  .editor-preview { padding: 10px; }
  .preview-toolbar { flex-wrap: wrap; }
  .img-picker__toolbar { align-items: stretch; flex-direction: column; }
  .img-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
