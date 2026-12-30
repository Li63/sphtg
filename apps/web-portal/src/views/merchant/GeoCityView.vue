<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>GEO 城市分站（站群铺稿与跨城 AI 收录对比）</h2>
        <div class="page-subtitle">复用 <code>services/geo-system</code> 原生站群引擎（StationGroupPublish），在线时直嵌城市站群控制台，离线可完整演示跨城铺稿与留资回流</div>
      </div>
      <div class="row">
        <span class="badge" :class="bridge.online ? 'badge-green' : 'badge-amber'">
          {{ bridge.online ? '站群引擎在线' : '离线演示模式' }}
        </span>
        <button class="btn btn-sm" :class="{ 'btn-soft': viewMode === 'embed' }" @click="viewMode = 'embed'">无缝内嵌站群页</button>
        <button class="btn btn-sm" :class="{ 'btn-soft': viewMode === 'workbench' }" @click="viewMode = 'workbench'">城市分站控制台</button>
        <button class="btn btn-sm" @click="loadAll">刷新数据</button>
      </div>
    </div>

    <div v-if="viewMode === 'embed'" class="card stack">
      <div class="row" style="justify-content: space-between">
        <div class="field-hint">站群直达路径：<code class="mono">{{ bridge.embed_station_group_url || '/geo-embed/portal/#/station-group-publish' }}</code></div>
        <a :href="bridge.embed_station_group_url || '/geo-embed/portal/#/station-group-publish'" target="_blank" class="btn btn-sm">新窗口打开</a>
      </div>
      <div v-if="!bridge.online" class="alert alert-info">
        未检测到本地 <code>geo-server (:8200)</code>。请运行根目录 <code>start-geo-docker.bat</code> 启动容器，或切换到「城市分站控制台」直接操作演示数据。
      </div>
      <iframe
        v-else
        :src="bridge.embed_station_group_url || '/geo-embed/portal/#/station-group-publish'"
        style="width: 100%; height: 760px; border: 1px solid var(--border-color); border-radius: 10px; background: #fff"
      />
    </div>

    <template v-else>
      <div class="grid-4">
        <div class="stat-card">
          <div class="stat-label">已开通城市分站</div>
          <div class="stat-value mono">{{ sites.length }}</div>
          <div class="stat-sub">均已生成独立 Sitemap</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">累计分城铺稿数</div>
          <div class="stat-value mono">{{ totalArticles }}</div>
          <div class="stat-sub">含本地地标与商圈长尾词</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">平均 AI 收录率</div>
          <div class="stat-value mono" style="color: var(--brand-red)">{{ avgHitRate }}%</div>
          <div class="stat-sub">8 平台抽检加权均值</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">分站有效留资</div>
          <div class="stat-value mono">{{ totalLeads }}</div>
          <div class="stat-sub">支持一键派入属地 CRM</div>
        </div>
      </div>

      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">开通新城市分站</div>
          <div class="form-grid">
            <div class="form-field"><label>目标城市</label><input v-model="siteForm.city" class="input" placeholder="如：杭州 / 成都 / 苏州" /></div>
            <div class="form-field"><label>分站域名或目录</label><input v-model="siteForm.domain" class="input mono" placeholder="hz.demo-geo.local" /></div>
            <div class="form-field full"><label>主攻区域词（逗号分隔）</label><input v-model="siteForm.region_keywords" class="input" placeholder="西湖区, 滨江区, 钱江新城" /></div>
          </div>
          <button class="btn btn-primary" @click="createSite">开通城市分站</button>
        </div>

        <div class="card stack">
          <div class="card-title">跨城批量铺稿任务</div>
          <div class="form-field"><label>母稿主题</label><input v-model="batchForm.topic" class="input" placeholder="如：{城市}临街隔音系统门窗工厂直供评测" /></div>
          <div class="form-field">
            <label>选择目标城市分站</label>
            <div class="row">
              <label v-for="s in sites" :key="s.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
                <input type="checkbox" :value="s.id" v-model="batchForm.site_ids" /> {{ s.city }}
              </label>
            </div>
          </div>
          <button class="btn btn-primary" @click="batchPublish">一键跨城差异化铺稿</button>
        </div>
      </div>

      <div class="card">
        <div class="card-title">城市分站与跨城 AI 收录对比报表</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr><th>城市</th><th>分站地址</th><th>区域词</th><th>已铺稿数</th><th>豆包收录</th><th>DeepSeek收录</th><th>综合命中率</th><th>分站留资</th><th>状态</th></tr>
            </thead>
            <tbody>
              <tr v-for="s in sites" :key="s.id">
                <td><strong>{{ s.city }}</strong></td>
                <td class="mono">{{ s.domain }}</td>
                <td class="field-hint">{{ s.region_keywords }}</td>
                <td class="mono">{{ s.article_count }}</td>
                <td class="mono">{{ s.doubao_rate }}%</td>
                <td class="mono">{{ s.deepseek_rate }}%</td>
                <td class="mono"><strong>{{ s.ai_hit_rate }}%</strong></td>
                <td class="mono">{{ s.lead_count }}</td>
                <td><span class="badge badge-green">{{ s.status }}</span></td>
              </tr>
              <tr v-if="!sites.length"><td colspan="9" class="empty-state">暂无城市分站</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const bridge = reactive<any>({ online: false, mode: 'builtin_demo', embed_station_group_url: '/geo-embed/portal/#/station-group-publish' })
const viewMode = ref<'embed' | 'workbench'>('workbench')
const sites = ref<any[]>([])
const siteForm = reactive({ city: '', domain: '', region_keywords: '' })
const batchForm = reactive<{ topic: string; site_ids: number[] }>({ topic: '', site_ids: [] })

const totalArticles = computed(() => sites.value.reduce((a, b) => a + Number(b.article_count || 0), 0))
const totalLeads = computed(() => sites.value.reduce((a, b) => a + Number(b.lead_count || 0), 0))
const avgHitRate = computed(() => {
  if (!sites.value.length) return '0.0'
  const sum = sites.value.reduce((a, b) => a + Number(b.ai_hit_rate || 0), 0)
  return (sum / sites.value.length).toFixed(1)
})

async function loadAll() {
  try {
    const [bRes, sRes] = await Promise.all([
      api.get('/api/v1/merchant/geo-city/bridge-status'),
      api.get('/api/v1/merchant/geo-city/sites'),
    ])
    Object.assign(bridge, bRes || {})
    if (bridge.online && bridge.mode === 'embedded_live') {
      viewMode.value = 'embed'
    }
    sites.value = Array.isArray(sRes) ? sRes : sRes?.items || []
    if (!batchForm.site_ids.length && sites.value.length) {
      batchForm.site_ids = sites.value.map((s) => s.id)
    }
  } catch (e: any) {
    pushToast(e.message || '加载城市分站失败', 'error')
  }
}

async function createSite() {
  if (!siteForm.city.trim() || !siteForm.domain.trim()) return pushToast('请填写城市与分站地址', 'warn')
  try {
    await api.post('/api/v1/merchant/geo-city/sites', { ...siteForm })
    siteForm.city = ''
    siteForm.domain = ''
    siteForm.region_keywords = ''
    pushToast('城市分站已开通并初始化 Sitemap', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '开通失败', 'error') }
}

async function batchPublish() {
  if (!batchForm.topic.trim() || !batchForm.site_ids.length) return pushToast('请填写主题并勾选目标城市', 'warn')
  try {
    const res = await api.post('/api/v1/merchant/geo-city/batch-publish', { ...batchForm })
    batchForm.topic = ''
    pushToast(`已向 ${res.published_count || batchForm.site_ids.length} 个城市分站派发差异化文章`, 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '跨城铺稿失败', 'error') }
}

onMounted(loadAll)
</script>
