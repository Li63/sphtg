<template>
  <div class="page-wrap">
    <PageHeader
      title="文章规则"
      subtitle="把一次生成要挨个选的全部参数存成模板;之后单篇 / 批量 / 自动任务只选一个模板就能按配置生成"
    >
      <template v-if="authStore.canManage" #actions>
        <a-button @click="openCategoryCreate">
          <template #icon><i class="i-mdi-shape-plus-outline" /></template>
          新增分类
        </a-button>
        <a-button type="primary" @click="openCreate()">
          <template #icon><i class="i-mdi-plus" /></template>
          新建模板
        </a-button>
      </template>
    </PageHeader>

    <!-- 给企业的使用提示:怎么创建、怎么用、五类怎么配比 -->
    <a-alert type="info" show-icon class="mb-3" message="怎么用(3 步)">
      <template #description>
        <ol class="howto">
          <li>点右上「新建模板」直接配置参数;也可到「生成文章 / 批量生成」页把参数调到满意后「存为规则模板」;</li>
          <li>按文章所处阶段归入内置五类之一;五类不够用时可点右上「新增分类」自建分类(可改名/删除);</li>
          <li>之后每次生成(含自动任务)只需在表单顶部选中模板,全部参数一键回填,可再微调。</li>
        </ol>
        <div class="ratio-hint">
          铺产建议:上游(认知种草 + 竞品对标)多铺量做覆盖,中段(信任背书 + 临门转化)精准促转化,口碑护城长期守;配比可参考 3 : 3 : 2 : 1 : 1,按行业自行调整。
        </div>
      </template>
    </a-alert>

    <a-spin :spinning="loading">
      <!-- 分组:内置五阶段固定序在前(每类恒显示,让"五类各备至少一套"的目标一眼可见),
           企业自定义分类排其后(可改名/删除;删除须先清空其下模板,后端拦截) -->
      <a-card
        v-for="cat in categories"
        :key="cat.key"
        :bordered="false"
        class="stage-card"
      >
        <div class="stage-head">
          <div class="stage-title">
            <a-tag :color="dispOf(cat).color" class="stage-tag">{{ dispOf(cat).label }}</a-tag>
            <span class="stage-layer">{{ dispOf(cat).layer }}</span>
            <span class="stage-count" :class="{ 'stage-count--empty': countOf(cat.key) === 0 }">
              {{ countOf(cat.key) === 0 ? '暂无模板' : `${countOf(cat.key)} 套模板` }}
            </span>
            <template v-if="authStore.canManage && !cat.builtin">
              <a class="cat-op" @click="openCategoryRename(cat)">重命名</a>
              <a-popconfirm
                title="确认删除该分类?分类下还有模板时会被拦截,请先移走或删除模板。"
                ok-text="删除"
                cancel-text="取消"
                @confirm="onDeleteCategory(cat)"
              >
                <a class="cat-op danger-link">删除</a>
              </a-popconfirm>
            </template>
          </div>
          <div class="stage-meta">
            <span class="stage-meta__item"><b>用户这时在搜:</b>{{ dispOf(cat).search }}</span>
            <span class="stage-meta__item"><b>这类怎么写:</b>{{ dispOf(cat).howto }}</span>
          </div>
        </div>

        <div v-if="countOf(cat.key) === 0" class="stage-empty">
          这一分类还没有模板<span v-if="authStore.canManage"> ——
            <a @click="openCreate(cat.key)">直接新建一套</a>
            ;或到
            <router-link to="/articles/generate">生成文章</router-link>
            /
            <router-link to="/articles/batch">批量生成</router-link>
            配置好参数后「存为规则模板」,归入「{{ dispOf(cat).label }}」。
          </span>
        </div>
        <div v-else class="tpl-grid">
          <div v-for="t in byCategory(cat.key)" :key="t.id" class="tpl-card" :class="{ 'tpl-card--off': t.enabled !== 1 }">
            <div class="tpl-card__head">
              <span class="tpl-card__name" :title="t.name">{{ t.name }}</span>
              <a-switch
                v-if="authStore.canManage"
                :checked="t.enabled === 1"
                size="small"
                :loading="busyId === t.id"
                @change="(v: boolean) => toggleEnabled(t, v ? 1 : 0)"
              />
              <a-tag v-else :color="t.enabled === 1 ? 'green' : 'default'">
                {{ t.enabled === 1 ? '已启用' : '已停用' }}
              </a-tag>
            </div>
            <div class="tpl-card__desc">{{ t.description || '未填写说明' }}</div>
            <div class="tpl-card__meta">含 {{ paramCount(t) }} 项参数 · 更新于 {{ shortDate(t.updated_at) }}</div>
            <div class="tpl-card__actions">
              <a v-if="authStore.canManage" @click="openEdit(t)">编辑</a>
              <a @click="openParams(t)">查看参数</a>
              <a-popconfirm
                v-if="authStore.canManage"
                title="删除后生成表单不再出现该模板,确认删除?"
                ok-text="删除"
                cancel-text="取消"
                @confirm="onDelete(t)"
              >
                <a class="danger-link">删除</a>
              </a-popconfirm>
            </div>
          </div>
        </div>
      </a-card>
    </a-spin>

    <!-- 新建 / 编辑:名称/分类/说明 + 完整生成参数(与生成页同一套键名,选用时一键回填) -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="editorOpen"
      :title="editing.id ? '编辑规则模板' : '新建规则模板'"
      :confirm-loading="saving"
      ok-text="保存"
      cancel-text="取消"
      width="680px"
      :body-style="{ maxHeight: '65vh', overflowY: 'auto' }"
      @ok="onSave"
    >
      <a-spin :spinning="optionsLoading">
        <a-form layout="vertical">
          <a-form-item label="模板名称" required>
            <a-input v-model:value="editing.name" placeholder="如:近视科普·种草模板" :maxlength="60" show-count />
          </a-form-item>
          <a-form-item label="所属分类" required>
            <a-radio-group v-model:value="editing.category">
              <a-radio-button v-for="c in categories" :key="c.key" :value="c.key">{{ c.label }}</a-radio-button>
            </a-radio-group>
            <div class="text-hint mt-1">{{ categoryHint }}</div>
          </a-form-item>
          <a-form-item label="说明(可选)">
            <a-input v-model:value="editing.description" placeholder="这套参数适合写什么" :maxlength="200" />
          </a-form-item>

          <a-divider class="param-divider">生成参数(选用模板时一键回填,可留空后续微调)</a-divider>

          <a-form-item label="关键词矩阵(多选)">
            <MultiSelectWithAll
              v-model:value="draft.keyword_group_ids"
              placeholder="选择 1 个或多个关键词矩阵"
              allow-clear
              :options="groupOptions"
              style="width: 100%"
            />
            <div class="text-hint mt-1">批量生产或自动任务每次按下方策略选择一组;单篇生成固定使用第一组。</div>
          </a-form-item>
          <a-form-item label="关键词矩阵分发策略">
            <a-radio-group v-model:value="draft.keyword_group_strategy">
              <a-radio-button value="random">随机</a-radio-button>
              <a-radio-button value="round_robin">轮流</a-radio-button>
              <a-radio-button value="first">总是第一个</a-radio-button>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="拓词选取方式" tooltip="单篇只围绕矩阵里的一个长尾词;按此方式从展开词里自动挑一个">
            <a-radio-group v-model:value="draft.keyword_pick" button-style="solid">
              <a-radio-button value="random">随机</a-radio-button>
              <a-radio-button value="rotate">轮询</a-radio-button>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="提示词模板(多选)">
            <MultiSelectWithAll
              v-model:value="draft.prompt_template_ids"
              placeholder="选择 1 个或多个提示词模板"
              allow-clear
              :options="promptOptions"
              style="width: 100%"
            />
            <a-alert v-if="draft.prompt_template_ids.some((id: number) => !promptOptions.some((opt) => opt.value === id))" type="warning" show-icon message="部分旧提示词已删除或不可用，请重新选择。" class="mt-1" />
            <div class="text-hint mt-1">批量生产或自动任务每次按下方策略选择一个;单篇生成固定使用第一个。</div>
          </a-form-item>
          <a-form-item label="提示词分发策略">
            <a-radio-group v-model:value="draft.prompt_strategy">
              <a-radio-button value="random">随机</a-radio-button>
              <a-radio-button value="round_robin">轮流</a-radio-button>
              <a-radio-button value="first">总是第一个</a-radio-button>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="转化目标(可选)">
            <a-select
              v-model:value="draft.conversion_goal_id"
              placeholder="选择转化目标(可不选)"
              allow-clear
              :options="goalOptions"
              style="width: 100%"
            />
          </a-form-item>
          <a-form-item label="文章分类(可空)">
            <a-select
              v-model:value="draft.category_id"
              placeholder="选择分类(可不选)"
              allow-clear
              :options="categoryOptions"
              style="width: 100%"
            />
          </a-form-item>

          <a-form-item>
            <a-checkbox v-model:checked="draft.use_rag">使用 RAG 检索企业知识库</a-checkbox>
          </a-form-item>
          <a-form-item v-if="draft.use_rag" label="RAG topK">
            <a-input-number v-model:value="draft.top_k" :min="1" :max="20" />
          </a-form-item>
          <a-form-item v-if="draft.use_rag" label="知识库范围">
            <a-radio-group v-model:value="draft.kb_mode">
              <a-radio value="auto">自动(检索全部知识库)</a-radio>
              <a-radio value="manual">手动选择</a-radio>
            </a-radio-group>
            <a-select
              v-if="draft.kb_mode === 'manual'"
              v-model:value="draft.knowledge_item_ids"
              mode="multiple"
              allow-clear
              placeholder="选择要引用的知识库(留空等同自动)"
              :options="knowledgeOptions"
              style="width: 100%; margin-top: 8px"
            />
          </a-form-item>

          <a-form-item label="文章带联系方式">
            <a-switch v-model:checked="draft.include_contact_info" />
            <span class="text-hint ml-2">关闭后文章不出现任何联系方式(电话/微信/邮箱/网址自动去除)</span>
          </a-form-item>
          <a-form-item label="AI 生成摘要">
            <a-switch v-model:checked="draft.generate_summary" />
            <span class="text-hint ml-2">开启后正文完成时自动概括一段摘要;关闭则摘要留空</span>
          </a-form-item>
          <a-form-item label="敏感话术模板(可多选)">
            <a-select
              v-model:value="draft.sensitive_template_ids"
              mode="multiple"
              allow-clear
              placeholder="选择要启用的禁词模板(可不选)"
              :options="sensitiveOptions"
              style="width: 100%"
            />
          </a-form-item>
          <a-form-item label="生成字数">
            <a-input-number
              v-model:value="draft.word_count"
              :min="MIN_WORD_COUNT"
              :max="MAX_WORD_COUNT"
              :step="100"
              :precision="0"
              style="width: 100%"
              placeholder="目标字数,如 1800"
            />
          </a-form-item>

          <a-form-item>
            <a-checkbox v-model:checked="draft.auto_cover">生成完成后自动配封面图</a-checkbox>
            <ImageSourcePicker
              v-if="draft.auto_cover"
              v-model:source="draft.cover_image_source"
              v-model:categoryId="draft.cover_gallery_category_id"
              :categories="imageCategories"
            />
          </a-form-item>
          <a-form-item>
            <a-checkbox v-model:checked="draft.auto_inline">让 AI 在正文里自动插入 2-4 张配图</a-checkbox>
            <ImageSourcePicker
              v-if="draft.auto_inline"
              v-model:source="draft.inline_image_source"
              v-model:categoryId="draft.inline_gallery_category_id"
              :categories="imageCategories"
            />
          </a-form-item>

          <a-form-item label="标题与视角选项">
            <div class="opt-row">
              <a-switch v-model:checked="draft.add_time_label" size="small" />
              <span class="opt-row__label">时间标签</span>
              <span class="text-hint">标题候选加入「YYYY年M月」年月标签</span>
            </div>
            <div class="opt-row">
              <a-switch v-model:checked="draft.optimize_title" size="small" />
              <span class="opt-row__label">标题二次优化</span>
              <span class="text-hint">对候选再润色一次,更具传播力</span>
            </div>
            <div class="opt-row">
              <a-switch v-model:checked="draft.include_brand_in_title" size="small" />
              <span class="opt-row__label">标题带品牌词</span>
              <span class="text-hint">开启则主动嵌入品牌名;关闭不新增,但词条自带的品牌会保留</span>
            </div>
            <div class="opt-row">
              <a-switch v-model:checked="draft.analyze_target_customer" size="small" />
              <span class="opt-row__label">面向客户二次分析</span>
              <span class="text-hint">先分析矩阵的面向客户,再站在该细分行业客户视角写(多一次 AI 调用)</span>
            </div>
          </a-form-item>

          <div class="form-hint">标题不属于规则:每篇文章的标题在生成时单独填写或 AI 生成。</div>
        </a-form>
      </a-spin>
    </a-modal>

    <!-- 查看参数(只读) -->
    <a-modal v-model:open="paramsOpen" title="模板参数" :footer="null" width="560px">
      <a-descriptions v-if="paramsView.length" :column="1" size="small" bordered>
        <a-descriptions-item v-for="p in paramsView" :key="p.label" :label="p.label">{{ p.value }}</a-descriptions-item>
      </a-descriptions>
      <a-empty v-else description="该模板没有可展示的参数" />
    </a-modal>

    <!-- 新增 / 重命名自定义分类(内置五类不可改;模板按分类 id 引用,改名不影响归属) -->
    <a-modal
      v-if="authStore.canManage"
      v-model:open="categoryModalOpen"
      :title="categoryEditing.id ? '重命名分类' : '新增分类'"
      :confirm-loading="categorySaving"
      ok-text="保存"
      cancel-text="取消"
      @ok="onSaveCategory"
    >
      <a-form layout="vertical">
        <a-form-item label="分类名称" required>
          <a-input
            v-model:value="categoryEditing.name"
            :maxlength="20"
            show-count
            placeholder="如:活动专题 / 节日营销(不可与内置五类重名)"
            @press-enter="onSaveCategory"
          />
        </a-form-item>
      </a-form>
      <div class="text-hint">内置五类(认知种草/竞品对标/信任背书/临门转化/口碑护城)为产品默认,不可改名或删除;自定义分类改名后,其下模板自动跟随。</div>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
// 文章规则模板管理页(备语料·内容五阶体系):按五阶段分组展示 + 直接新建/编辑(含完整生成参数)。
// 参数键名与生成页 collectRuleParams 完全一致 —— 单篇按键回填,批量/自动任务对单选键有兼容折算。
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import ImageSourcePicker from '@/components/ImageSourcePicker.vue'
import MultiSelectWithAll from '@/components/MultiSelectWithAll.vue'
import http from '@/api/client'
import { galleryApi, type ImageCategory } from '@/api/gallery'
import { promptsApi, promptOriginLabel } from '@/api/prompts'
import { conversionGoalsApi, type ConversionGoal } from '@/api/conversionGoals'
import { articleCategoriesApi } from '@/api/articleCategories'
import { knowledgeApi } from '@/api/knowledge'
import { sensitiveTemplatesApi } from '@/api/sensitiveTemplates'
import {
  articleRuleTemplatesApi,
  ruleCategoryDisplay,
  type ArticleRuleTemplate,
  type RuleCategory,
  type RuleCategoryKey,
  type RuleParams,
} from '@/api/articleRuleTemplates'
import { pickBool, pickEnum, pickIdArray, pickInt, summarizeRuleParams } from '@/utils/ruleParams'
import { DEFAULT_WORD_COUNT, MAX_WORD_COUNT, MIN_WORD_COUNT } from '@/utils/wordCount'
import { formatDate } from '@/utils/dateTime'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()
const loading = ref(false)
const rows = ref<ArticleRuleTemplate[]>([])
// 分类字典(内置五类固定序在前 + 本企业自定义其后),随 list() 一并下发。
const categories = ref<RuleCategory[]>([])
const busyId = ref(0)

const dispOf = ruleCategoryDisplay

function byCategory(key: RuleCategoryKey) {
  return rows.value.filter((r) => r.category === key)
}
function countOf(key: RuleCategoryKey) {
  return byCategory(key).length
}
function paramCount(t: ArticleRuleTemplate) {
  return Object.keys(t.params || {}).length
}
const shortDate = (value: string) => formatDate(value, '')

async function load() {
  loading.value = true
  try {
    const { data } = await articleRuleTemplatesApi.list()
    rows.value = data.items || []
    categories.value = data.categories || []
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '加载失败')
  } finally {
    loading.value = false
  }
}

// ── 自定义分类 CRUD(内置五类不可改;删除时后端拦截"分类下还有模板") ──
const categoryModalOpen = ref(false)
const categorySaving = ref(false)
const categoryEditing = reactive<{ id: number; name: string }>({ id: 0, name: '' })

function openCategoryCreate() {
  categoryEditing.id = 0
  categoryEditing.name = ''
  categoryModalOpen.value = true
}
function openCategoryRename(cat: RuleCategory) {
  categoryEditing.id = cat.id || 0
  categoryEditing.name = cat.label
  categoryModalOpen.value = true
}
async function onSaveCategory() {
  const name = categoryEditing.name.trim()
  if (!name) {
    message.warning('请填写分类名称')
    return
  }
  categorySaving.value = true
  try {
    if (categoryEditing.id) {
      await articleRuleTemplatesApi.renameCategory(categoryEditing.id, name)
      message.success('已重命名,该分类下的模板自动跟随')
    } else {
      await articleRuleTemplatesApi.createCategory(name)
      message.success('已新增分类,可把模板归入或直接在该分类下新建')
    }
    categoryModalOpen.value = false
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    categorySaving.value = false
  }
}
async function onDeleteCategory(cat: RuleCategory) {
  if (!cat.id) return
  try {
    await articleRuleTemplatesApi.removeCategory(cat.id)
    message.success('已删除分类')
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '删除失败')
  }
}

// ── 表单选项(矩阵/提示词/目标/分类/知识库/敏感话术/图库):首次打开弹窗时一次性懒加载 ──
const optionsLoading = ref(false)
let optionsLoaded = false
const groupOptions = ref<{ value: number; label: string }[]>([])
const promptOptions = ref<{ value: number; label: string }[]>([])
const goalOptions = ref<{ value: number; label: string }[]>([])
const categoryOptions = ref<{ value: number; label: string }[]>([])
const knowledgeOptions = ref<{ value: number; label: string }[]>([])
const sensitiveOptions = ref<{ value: number; label: string }[]>([])
const imageCategories = ref<ImageCategory[]>([])

async function ensureOptions() {
  if (optionsLoaded) return
  optionsLoading.value = true
  try {
    // allSettled:任一项加载失败不阻塞弹窗(对应下拉为空,仍可保存其余参数)。
    const [groupsR, promptsR, goalsR, catsR, kbR, sensR, imgR] = await Promise.allSettled([
      http.get<{ items: { id: number; name: string }[] }>('/api/v1/portal/keyword-groups'),
      promptsApi.list({ page: 1, page_size: 200 }),
      conversionGoalsApi.list(),
      articleCategoriesApi.list(),
      knowledgeApi.list({ page_size: 200 }),
      sensitiveTemplatesApi.list(),
      galleryApi.listCategories(),
    ])
    if (groupsR.status === 'fulfilled') {
      groupOptions.value = (groupsR.value.data.items || []).map((g) => ({ value: g.id, label: g.name }))
    }
    if (promptsR.status === 'fulfilled') {
      promptOptions.value = (promptsR.value.data.items || [])
        .filter((p) => p.enabled)
        .map((p) => ({ value: p.id, label: `${promptOriginLabel(p)} · ${p.name}${p.article_type ? ' · ' + p.article_type : ''}` }))
    }
    if (goalsR.status === 'fulfilled') {
      // 与生成页同口径:只列已填联系结果的目标,空联系结果会让文章 CTA 瞎编联系方式。
      goalOptions.value = (goalsR.value.data.items || [])
        .filter((g: ConversionGoal) => (g.contact_result || '').trim())
        .map((g: ConversionGoal) => ({ value: g.id, label: g.name }))
    }
    if (catsR.status === 'fulfilled') {
      categoryOptions.value = (catsR.value.data.items || []).map((c) => ({ value: c.id, label: c.name }))
    }
    if (kbR.status === 'fulfilled') {
      knowledgeOptions.value = (kbR.value.data.items || []).map((k) => ({ value: k.id, label: k.title }))
    }
    if (sensR.status === 'fulfilled') {
      sensitiveOptions.value = (sensR.value.data.items || [])
        .filter((t) => t.enabled === 1)
        .map((t) => ({ value: t.id, label: `${t.name}(${t.phrases.length} 条)` }))
    }
    if (imgR.status === 'fulfilled') {
      imageCategories.value = imgR.value.data.items || []
    }
    // 只有【全部成功】才标记已加载;任一项失败保持 optionsLoaded=false,下次打开弹窗重试那些空下拉,
    // 不再"一次部分失败 = 本会话永久缺项"(旧实现无条件置 true)。
    const anyFailed = [groupsR, promptsR, goalsR, catsR, kbR, sensR, imgR].some((r) => r.status === 'rejected')
    if (!anyFailed) {
      optionsLoaded = true
    } else {
      message.warning('部分选项加载失败,已加载的可正常使用;重新打开可再次尝试拉取缺失项')
    }
  } finally {
    optionsLoading.value = false
  }
}

// ── 新建 / 编辑(基本信息 + 完整参数包) ────────────────────────
const editorOpen = ref(false)
const saving = ref(false)
const editing = reactive<{ id: number; name: string; category: RuleCategoryKey; description: string }>({
  id: 0,
  name: '',
  category: 'seed',
  description: '',
})
const categoryHint = computed(() => {
  const c = categories.value.find((x) => x.key === editing.category)
  if (!c) return ''
  const d = dispOf(c)
  return `用户这时在搜:${d.search};这类怎么写:${d.howto}`
})

// 参数草稿:多选字段与批量生成/自动任务一致;单篇生成套用时取数组第一项。
interface ParamsDraft {
  keyword_group_ids: number[]
  keyword_group_strategy: 'random' | 'round_robin' | 'first'
  keyword_pick: 'random' | 'rotate'
  prompt_template_ids: number[]
  prompt_strategy: 'random' | 'round_robin' | 'first'
  conversion_goal_id?: number
  category_id?: number
  use_rag: boolean
  top_k: number
  kb_mode: 'auto' | 'manual'
  knowledge_item_ids: number[]
  include_contact_info: boolean
  generate_summary: boolean
  sensitive_template_ids: number[]
  word_count: number
  auto_cover: boolean
  cover_image_source: 'ai' | 'gallery'
  cover_gallery_category_id: number
  auto_inline: boolean
  inline_image_source: 'ai' | 'gallery'
  inline_gallery_category_id: number
  add_time_label: boolean
  optimize_title: boolean
  include_brand_in_title: boolean
  analyze_target_customer: boolean
}

function defaultDraft(): ParamsDraft {
  return {
    keyword_group_ids: [],
    keyword_group_strategy: 'random',
    keyword_pick: 'random',
    prompt_template_ids: [],
    prompt_strategy: 'random',
    conversion_goal_id: undefined,
    category_id: undefined,
    use_rag: false,
    top_k: 5,
    kb_mode: 'auto',
    knowledge_item_ids: [],
    include_contact_info: false,
    generate_summary: false,
    sensitive_template_ids: [],
    word_count: DEFAULT_WORD_COUNT,
    auto_cover: true,
    cover_image_source: 'gallery',
    cover_gallery_category_id: 0,
    auto_inline: false,
    inline_image_source: 'gallery',
    inline_gallery_category_id: 0,
    add_time_label: true,
    optimize_title: true,
    include_brand_in_title: false,
    analyze_target_customer: true,
  }
}

const draft = reactive<ParamsDraft>(defaultDraft())

function resetDraft(p?: ParamsDraft) {
  Object.assign(draft, p || defaultDraft())
}

// applyToDraft 把已有模板的参数包回填到草稿(0/缺省 → undefined,让下拉显示占位而不是"0")。
function applyToDraft(params: RuleParams) {
  resetDraft()
  // 布尔/整数/枚举/id 数组一律走运行时归一(pickBool/pickInt/pickEnum/pickIdArray),
  // 不再用 `!!v` —— 模板里存成字符串 "false"/"0" 时旧写法会把关的开关误开。
  if ('keyword_group_ids' in params) {
    pickIdArray(params, 'keyword_group_ids', (v) => (draft.keyword_group_ids = v))
  } else {
    pickInt(params, 'keyword_group_id', (v) => (draft.keyword_group_ids = v > 0 ? [v] : []))
  }
  pickEnum(params, 'keyword_group_strategy', ['random', 'round_robin', 'first'] as const, (v) => (draft.keyword_group_strategy = v), 'random')
  pickEnum(params, 'keyword_pick', ['random', 'rotate'] as const, (v) => (draft.keyword_pick = v), 'random')
  if ('prompt_template_ids' in params) {
    pickIdArray(params, 'prompt_template_ids', (v) => (draft.prompt_template_ids = v))
  } else {
    pickInt(params, 'prompt_template_id', (v) => (draft.prompt_template_ids = v > 0 ? [v] : []))
  }
  pickEnum(params, 'prompt_strategy', ['random', 'round_robin', 'first'] as const, (v) => (draft.prompt_strategy = v), 'random')
  pickInt(params, 'conversion_goal_id', (v) => (draft.conversion_goal_id = v || undefined))
  pickInt(params, 'category_id', (v) => (draft.category_id = v || undefined))
  pickBool(params, 'use_rag', (v) => (draft.use_rag = v))
  pickInt(params, 'top_k', (v) => (draft.top_k = v || 5), 5)
  pickEnum(params, 'kb_mode', ['auto', 'manual'] as const, (v) => (draft.kb_mode = v), 'auto')
  pickIdArray(params, 'knowledge_item_ids', (v) => (draft.knowledge_item_ids = v))
  pickBool(params, 'include_contact_info', (v) => (draft.include_contact_info = v))
  pickBool(params, 'generate_summary', (v) => (draft.generate_summary = v))
  pickIdArray(params, 'sensitive_template_ids', (v) => (draft.sensitive_template_ids = v))
  pickInt(params, 'word_count', (v) => (draft.word_count = v || DEFAULT_WORD_COUNT), DEFAULT_WORD_COUNT)
  pickBool(params, 'auto_cover', (v) => (draft.auto_cover = v))
  pickEnum(params, 'cover_image_source', ['ai', 'gallery'] as const, (v) => (draft.cover_image_source = v), 'gallery')
  pickInt(params, 'cover_gallery_category_id', (v) => (draft.cover_gallery_category_id = v || 0))
  pickBool(params, 'auto_inline', (v) => (draft.auto_inline = v))
  pickEnum(params, 'inline_image_source', ['ai', 'gallery'] as const, (v) => (draft.inline_image_source = v), 'gallery')
  pickInt(params, 'inline_gallery_category_id', (v) => (draft.inline_gallery_category_id = v || 0))
  pickBool(params, 'add_time_label', (v) => (draft.add_time_label = v))
  pickBool(params, 'optimize_title', (v) => (draft.optimize_title = v))
  pickBool(params, 'include_brand_in_title', (v) => (draft.include_brand_in_title = v))
  pickBool(params, 'analyze_target_customer', (v) => (draft.analyze_target_customer = v))
}

// collectParams 草稿 → 参数包:多选字段与批量生成/自动任务保持一致。
function collectParams(): RuleParams {
  return {
    keyword_group_ids: draft.keyword_group_ids.slice(),
    keyword_group_strategy: draft.keyword_group_strategy,
    keyword_pick: draft.keyword_pick,
    prompt_template_ids: draft.prompt_template_ids.slice(),
    prompt_strategy: draft.prompt_strategy,
    conversion_goal_id: draft.conversion_goal_id ?? 0,
    category_id: draft.category_id ?? 0,
    use_rag: !!draft.use_rag,
    top_k: draft.top_k ?? 5,
    kb_mode: draft.kb_mode,
    knowledge_item_ids: draft.knowledge_item_ids.slice(),
    include_contact_info: !!draft.include_contact_info,
    generate_summary: !!draft.generate_summary,
    sensitive_template_ids: draft.sensitive_template_ids.slice(),
    word_count: draft.word_count || DEFAULT_WORD_COUNT,
    auto_cover: !!draft.auto_cover,
    cover_image_source: draft.cover_image_source,
    cover_gallery_category_id: draft.cover_gallery_category_id ?? 0,
    auto_inline: !!draft.auto_inline,
    inline_image_source: draft.inline_image_source,
    inline_gallery_category_id: draft.inline_gallery_category_id ?? 0,
    add_time_label: draft.add_time_label,
    optimize_title: draft.optimize_title,
    include_brand_in_title: draft.include_brand_in_title,
    analyze_target_customer: !!draft.analyze_target_customer,
  }
}

function openCreate(category?: RuleCategoryKey) {
  editing.id = 0
  editing.name = ''
  editing.category = category || 'seed'
  editing.description = ''
  resetDraft()
  editorOpen.value = true
  void ensureOptions()
}

function openEdit(t: ArticleRuleTemplate) {
  editing.id = t.id
  editing.name = t.name
  editing.category = t.category
  editing.description = t.description
  applyToDraft(t.params || {})
  editorOpen.value = true
  void ensureOptions()
}

async function onSave() {
  if (!editing.name.trim()) {
    message.warning('请填写模板名称')
    return
  }
  saving.value = true
  try {
    const params = collectParams()
    if (editing.id) {
      await articleRuleTemplatesApi.update(editing.id, {
        name: editing.name,
        category: editing.category,
        description: editing.description,
        params,
      })
      message.success('已保存')
    } else {
      await articleRuleTemplatesApi.create({
        name: editing.name.trim(),
        category: editing.category,
        description: editing.description,
        params,
      })
      message.success('已创建规则模板,单篇 / 批量 / 自动任务的生成表单可直接选用')
    }
    editorOpen.value = false
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '保存失败')
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(t: ArticleRuleTemplate, v: 0 | 1) {
  busyId.value = t.id
  try {
    await articleRuleTemplatesApi.update(t.id, { enabled: v })
    t.enabled = v
    message.success(v === 1 ? '已启用' : '已停用(生成表单选择器不再出现)')
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '操作失败')
  } finally {
    busyId.value = 0
  }
}

async function onDelete(t: ArticleRuleTemplate) {
  try {
    await articleRuleTemplatesApi.remove(t.id)
    message.success('已删除')
    await load()
  } catch (e) {
    message.error((e as { response?: { data?: { error?: string } } }).response?.data?.error || '删除失败')
  }
}

// ── 查看参数(只读、翻译成人话) ─────────────────────────────
const paramsOpen = ref(false)
const paramsView = ref<{ label: string; value: string }[]>([])

function openParams(t: ArticleRuleTemplate) {
  paramsView.value = summarizeRuleParams(t.params)
  paramsOpen.value = true
}

onMounted(load)
</script>

<style scoped>
.mb-3 { margin-bottom: 12px; }
.mt-1 { margin-top: 4px; }
.ml-2 { margin-left: 8px; }
.howto {
  margin: 0;
  padding-left: 18px;
}
.howto li { margin: 2px 0; }
.ratio-hint {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px dashed var(--g-border-2, #e2e8f0);
  font-size: 12px;
  color: var(--g-text-2, #64748b);
}
.stage-card { margin-bottom: 12px; }
.stage-head { margin-bottom: 10px; }
.stage-title {
  display: flex;
  align-items: center;
  gap: 8px;
}
.stage-tag {
  font-size: 13px;
  font-weight: 600;
  padding: 1px 10px;
}
.stage-layer {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.stage-count { font-size: 12px; color: var(--g-text-2, #64748b); }
.stage-count--empty { color: #d4860b; }
.cat-op { font-size: 12px; margin-left: 6px; }
.stage-meta {
  margin-top: 4px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px 18px;
  font-size: 12px;
  color: var(--g-text-2, #64748b);
}
.stage-meta__item b { color: var(--g-text-1, #334155); font-weight: 600; }
.stage-empty {
  padding: 14px;
  border: 1px dashed var(--g-border-2, #e2e8f0);
  border-radius: 8px;
  font-size: 13px;
  color: var(--g-text-3, #94a3b8);
}
.tpl-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
  gap: 10px;
}
.tpl-card {
  border: 1px solid var(--g-border-2, #e2e8f0);
  border-radius: 10px;
  padding: 12px 14px;
  transition: box-shadow 0.2s ease;
}
.tpl-card:hover { box-shadow: 0 2px 10px rgba(15, 23, 42, 0.08); }
.tpl-card--off { opacity: 0.6; }
.tpl-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.tpl-card__name {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tpl-card__desc {
  margin-top: 4px;
  font-size: 12px;
  color: var(--g-text-2, #64748b);
  min-height: 18px;
}
.tpl-card__meta {
  margin-top: 6px;
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.tpl-card__actions {
  margin-top: 8px;
  display: flex;
  gap: 12px;
  font-size: 13px;
}
.danger-link { color: #ef4444; }
.form-hint {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.text-hint {
  font-size: 12px;
  color: var(--g-text-3, #94a3b8);
}
.param-divider {
  font-size: 13px;
  color: var(--g-text-2, #64748b);
}
.opt-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 3px 0;
}
.opt-row__label {
  font-size: 13px;
  color: var(--g-text-1, #334155);
  font-weight: 500;
}
@media (max-width: 768px) {
  .tpl-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 480px) {
  .stage-meta { flex-direction: column; gap: 4px; }
  .tpl-grid { grid-template-columns: 1fr; }
  .opt-row { align-items: flex-start; flex-direction: column; }
}
</style>
