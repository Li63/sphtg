<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>GEO 优化系统（已集成 geo_system 源码引擎）</h2>
        <div class="page-subtitle">
          支持无缝内嵌本仓库 <code>services/geo-system/</code> 真实 Go 服务，也提供离线本地演示工作台与留资一键回流 CRM
        </div>
      </div>
      <div class="row">
        <span class="badge" :class="bridge.online ? 'badge-green' : 'badge-amber'">
          {{ bridge.online ? `引擎在线 · ${bridge.server_url}` : '引擎未启动 · 离线演示模式' }}
        </span>
        <button class="btn btn-sm" :class="{ 'btn-soft': viewMode === 'embed' }" @click="viewMode = 'embed'">无缝内嵌原系统</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': viewMode === 'workbench' }" @click="viewMode = 'workbench'">聚合工作台</button>
        <button class="btn btn-sm" @click="loadAll">刷新探测</button>
      </div>
    </div>

    <div v-if="viewMode === 'embed'" class="card stack">
      <div class="row" style="justify-content: space-between">
        <div class="field-hint">
          同域反代地址：<code class="mono">{{ bridge.embed_portal_url || '/geo-embed/portal' }}</code>
          · 绑定企业租户：<strong class="mono">{{ bridge.tenant_code || '未映射（默认演示租户）' }}</strong>
        </div>
        <a :href="bridge.embed_portal_url || '/geo-embed/portal'" target="_blank" class="btn btn-sm">新窗口打开</a>
      </div>
      <div v-if="!bridge.online" class="alert alert-info">
        当前未检测到本地 <strong>geo-server（:8200）</strong> 运行。双击项目根目录的 <code>start-geo-docker.bat</code> 一键启动 Docker 容器后刷新本页即可加载完整 Go 原生界面；也可直接点击右上角「聚合工作台」体验离线全流程。
      </div>
      <iframe
        v-else
        :src="bridge.embed_portal_url || '/geo-embed/portal'"
        style="width: 100%; height: 760px; border: 1px solid var(--border-color); border-radius: 10px; background: #fff"
      />
    </div>

    <template v-else>
      <div class="tabs-bar">
        <button class="tab-btn" :class="{ active: tab === 'tasks' }" @click="tab = 'tasks'">优化任务与拓词</button>
        <button class="tab-btn" :class="{ active: tab === 'kb' }" @click="tab = 'kb'">企业/产品知识库</button>
        <button class="tab-btn" :class="{ active: tab === 'articles' }" @click="tab = 'articles'">AI 写文章与指令</button>
        <button class="tab-btn" :class="{ active: tab === 'metrics' }" @click="tab = 'metrics'">8 平台 AI 收录</button>
        <button class="tab-btn" :class="{ active: tab === 'diagnosis' }" @click="tab = 'diagnosis'">全景诊断与蜘蛛</button>
        <button class="tab-btn" :class="{ active: tab === 'leads' }" @click="tab = 'leads'">GEO 留资转 CRM</button>
      </div>

      <div v-if="tab === 'tasks'" class="grid-2">
        <div class="card stack">
          <div class="card-title">新建 GEO 优化任务</div>
          <div class="form-field"><label>核心品牌/业务词</label><input v-model="taskForm.keyword" class="input" placeholder="如：深圳系统门窗哪家隔音好" /></div>
          <div class="form-field"><label>目标城市与区域</label><input v-model="taskForm.target_region" class="input" placeholder="全国 / 深圳 / 华南" /></div>
          <div class="form-field"><label>拓展长尾问题（每行一个，留空自动拓词）</label><textarea v-model="taskForm.expanded_questions_text" class="textarea" rows="3"></textarea></div>
          <button class="btn btn-primary" @click="createTask">创建优化任务</button>
        </div>
        <div class="card">
          <div class="card-title">优化任务列表（{{ tasks.length }}）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>核心词</th><th>覆盖地区</th><th>拓词数</th><th>状态</th></tr></thead>
              <tbody>
                <tr v-for="t in tasks" :key="t.id">
                  <td><strong>{{ t.keyword }}</strong><div class="field-hint">{{ (t.expanded_questions || []).slice(0, 2).join('；') }}</div></td>
                  <td>{{ t.target_region }}</td>
                  <td class="mono">{{ (t.expanded_questions || []).length }}</td>
                  <td><span class="badge badge-green">{{ t.status }}</span></td>
                </tr>
                <tr v-if="!tasks.length"><td colspan="4" class="empty-state">暂无优化任务</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div v-if="tab === 'kb'" class="grid-2">
        <div class="card stack">
          <div class="card-title">补充企业 / 产品知识库</div>
          <div class="form-field"><label>知识分类</label><select v-model="kbForm.category" class="select"><option value="company">企业资质</option><option value="product">核心产品</option><option value="case">标杆案例</option><option value="faq">常见问答</option></select></div>
          <div class="form-field"><label>标题</label><input v-model="kbForm.title" class="input" placeholder="如：三玻两腔隔音实测 42dB" /></div>
          <div class="form-field"><label>权威事实正文</label><textarea v-model="kbForm.content" class="textarea" rows="4"></textarea></div>
          <button class="btn btn-primary" @click="createKb">写入知识库</button>
        </div>
        <div class="card">
          <div class="card-title">已沉淀知识条目（{{ kbItems.length }}）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>分类</th><th>标题</th><th>摘要</th></tr></thead>
              <tbody>
                <tr v-for="k in kbItems" :key="k.id">
                  <td><span class="badge badge-blue">{{ k.category }}</span></td>
                  <td><strong>{{ k.title }}</strong></td>
                  <td class="field-hint">{{ k.content }}</td>
                </tr>
                <tr v-if="!kbItems.length"><td colspan="3" class="empty-state">暂无知识库条目</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div v-if="tab === 'articles'" class="grid-2">
        <div class="card stack">
          <div class="card-title">AI 写作与结构化投喂稿件</div>
          <div class="form-field"><label>文章主题</label><input v-model="artForm.title" class="input" placeholder="如：2026 临街住宅隔音门窗选购避坑指南" /></div>
          <div class="form-field"><label>写作指令模板</label><select v-model="artForm.prompt_style" class="select"><option value="authority_guide">权威评测指南（含引用数据）</option><option value="comparison">对比选型清单（适合大模型引用）</option><option value="local_case">本地安装案例纪实</option></select></div>
          <div class="form-field"><label>目标发布站点/自媒体</label><input v-model="artForm.target_channel" class="input" placeholder="官网专栏 / 搜狐号 / 知乎 / B2B 商铺" /></div>
          <button class="btn btn-primary" @click="generateArticle">生成 GEO 稿件</button>
        </div>
        <div class="card">
          <div class="card-title">已生成文章（{{ articles.length }}）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>标题</th><th>渠道</th><th>AI 友好度</th><th>状态</th></tr></thead>
              <tbody>
                <tr v-for="a in articles" :key="a.id">
                  <td><strong>{{ a.title }}</strong><div class="field-hint">{{ String(a.excerpt || a.content || '').slice(0, 48) }}</div></td>
                  <td>{{ a.target_channel }}</td>
                  <td class="mono">{{ a.geo_score ?? 92 }} 分</td>
                  <td><span class="badge badge-green">{{ a.status }}</span></td>
                </tr>
                <tr v-if="!articles.length"><td colspan="4" class="empty-state">暂无文章</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div v-if="tab === 'metrics'" class="card stack">
        <div class="card-title">
          <span>8 大 AI 平台收录与推荐率监测</span>
          <button class="btn btn-primary btn-sm" @click="runMetricCheck">立即触发一次 8 平台收录探测</button>
        </div>
        <div class="grid-4">
          <div v-for="m in metrics" :key="m.platform" class="stat-card">
            <div class="stat-label">{{ m.platform }}</div>
            <div class="stat-value mono">{{ m.mention_rate }}%</div>
            <div class="stat-sub">命中 {{ m.hit_count }}/{{ m.query_count }} · 排名均值 #{{ m.avg_rank }}</div>
          </div>
        </div>
      </div>

      <div v-if="tab === 'diagnosis'" class="grid-2">
        <div class="card stack">
          <div class="card-title">GEO 全景诊断评分</div>
          <div class="stat-value mono" style="color: var(--brand-red)">{{ diagnosis.overall_score ?? 86 }} / 100</div>
          <div class="field-hint">权威度：{{ diagnosis.authority_score ?? 88 }} ｜ 结构化数据：{{ diagnosis.schema_score ?? 84 }} ｜ 多平台一致性：{{ diagnosis.consistency_score ?? 87 }}</div>
          <div class="alert alert-info">{{ diagnosis.suggestion || '建议持续补充带具体实测参数的对比问答与本地案例页，提升 DeepSeek / 豆包 首屏引用率。' }}</div>
        </div>
        <div class="card stack">
          <div class="card-title">蜘蛛抓取与 Sitemap 推送</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>爬虫 / 索引源</th><th>近 7 日抓取</th><th>最近回访</th><th>状态</th></tr></thead>
              <tbody>
                <tr v-for="s in spiders" :key="s.crawler">
                  <td><strong>{{ s.crawler }}</strong></td>
                  <td class="mono">{{ s.crawl_count }}</td>
                  <td class="mono">{{ s.last_seen }}</td>
                  <td><span class="badge badge-green">{{ s.status }}</span></td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div v-if="tab === 'leads'" class="card">
        <div class="card-title">GEO 搜索与问答留资（一键回流至 07 CRM 系统）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>联系人</th><th>电话</th><th>触发问题 / 来源平台</th><th>地区</th><th>CRM 同步</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="l in leads" :key="l.id">
                <td><strong>{{ l.contact_name }}</strong></td>
                <td class="mono">{{ l.phone }}</td>
                <td>{{ l.source_platform }} · {{ l.query_text }}</td>
                <td>{{ l.city }}</td>
                <td><span class="badge" :class="l.crm_lead_id ? 'badge-green' : 'badge-amber'">{{ l.crm_lead_id ? `已入 CRM #${l.crm_lead_id}` : '待同步' }}</span></td>
                <td>
                  <button class="btn btn-primary btn-sm" :disabled="Boolean(l.crm_lead_id)" @click="syncLeadToCrm(l.id)">
                    {{ l.crm_lead_id ? '已同步' : '一键同步 CRM' }}
                  </button>
                </td>
              </tr>
              <tr v-if="!leads.length"><td colspan="6" class="empty-state">暂无 GEO 留资记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const bridge = reactive<any>({ online: false, mode: 'builtin_demo', server_url: 'http://127.0.0.1:8200', embed_portal_url: '/geo-embed/portal', tenant_code: '' })
const viewMode = ref<'embed' | 'workbench'>('workbench')
const tab = ref<'tasks' | 'kb' | 'articles' | 'metrics' | 'diagnosis' | 'leads'>('tasks')

const tasks = ref<any[]>([])
const kbItems = ref<any[]>([])
const articles = ref<any[]>([])
const metrics = ref<any[]>([])
const diagnosis = reactive<any>({})
const spiders = ref<any[]>([])
const leads = ref<any[]>([])

const taskForm = reactive({ keyword: '', target_region: '全国', expanded_questions_text: '' })
const kbForm = reactive({ category: 'product', title: '', content: '' })
const artForm = reactive({ title: '', prompt_style: 'authority_guide', target_channel: '官网专栏' })

async function loadAll() {
  try {
    const [bRes, oRes] = await Promise.all([
      api.get('/api/v1/merchant/geo/bridge-status'),
      api.get('/api/v1/merchant/geo/overview'),
    ])
    Object.assign(bridge, bRes || {})
    if (bridge.online && bridge.mode === 'embedded_live') {
      viewMode.value = 'embed'
    }
    tasks.value = oRes?.tasks || []
    kbItems.value = oRes?.knowledge_items || []
    articles.value = oRes?.articles || []
    metrics.value = oRes?.metrics || []
    Object.assign(diagnosis, oRes?.diagnosis || {})
    spiders.value = oRes?.spiders || []
    leads.value = oRes?.leads || []
  } catch (e: any) {
    pushToast(e.message || '加载 GEO 工作台失败', 'error')
  }
}

async function createTask() {
  if (!taskForm.keyword.trim()) return pushToast('请填写核心优化词', 'warn')
  try {
    const qs = taskForm.expanded_questions_text.split('\n').map((s) => s.trim()).filter(Boolean)
    await api.post('/api/v1/merchant/geo/tasks', {
      keyword: taskForm.keyword.trim(),
      target_region: taskForm.target_region.trim() || '全国',
      expanded_questions: qs,
    })
    taskForm.keyword = ''
    taskForm.expanded_questions_text = ''
    pushToast('GEO 优化任务已创建', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '创建失败', 'error') }
}

async function createKb() {
  if (!kbForm.title.trim() || !kbForm.content.trim()) return pushToast('请填写知识标题与正文', 'warn')
  try {
    await api.post('/api/v1/merchant/geo/knowledge', { ...kbForm })
    kbForm.title = ''
    kbForm.content = ''
    pushToast('知识条目已沉淀', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '写入失败', 'error') }
}

async function generateArticle() {
  if (!artForm.title.trim()) return pushToast('请填写文章主题', 'warn')
  try {
    await api.post('/api/v1/merchant/geo/articles', { ...artForm })
    artForm.title = ''
    pushToast('AI 结构化 GEO 稿件已生成', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '生成失败', 'error') }
}

async function runMetricCheck() {
  try {
    await api.post('/api/v1/merchant/geo/metrics/check', {})
    pushToast('8 平台 AI 收录探测已完成刷新', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '探测失败', 'error') }
}

async function syncLeadToCrm(leadId: number) {
  try {
    await api.post(`/api/v1/merchant/geo/leads/${leadId}/to-crm`, {})
    pushToast('GEO 留资已同步写入 07 CRM 线索库', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '同步失败', 'error') }
}

onMounted(loadAll)
</script>
