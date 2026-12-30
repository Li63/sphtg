<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>CRM 线索与客户管理</h2>
        <div class="page-subtitle">手动登记与批量导入、跨渠道同号查重合并、派单与公海回收、成交归因及营销撤权保护（仅授权使用，无算力计价行）</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="loadAll">刷新数据</button>
      </div>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card"><div class="stat-label">有效线索总数</div><div class="stat-value mono">{{ overview.lead_count ?? leads.length }}</div></div>
      <div class="stat-card"><div class="stat-label">跟进中客户</div><div class="stat-value mono">{{ overview.customer_count ?? 0 }}</div></div>
      <div class="stat-card"><div class="stat-label">已成交客户</div><div class="stat-value mono" style="color: var(--success)">{{ overview.won_count ?? 0 }}</div></div>
      <div class="stat-card"><div class="stat-label">已撤回营销许可</div><div class="stat-value mono" style="color: var(--warning)">{{ overview.opt_out_count ?? 0 }}</div></div>
    </div>

    <div class="grid-2">
      <div class="card stack">
        <div class="card-title">单条手动登记 / 跨渠道线索导入</div>
        <div class="form-grid">
          <div class="form-field"><label>客户姓名</label><input v-model="leadForm.name" class="input" placeholder="如：赵业主" /></div>
          <div class="form-field"><label>联系手机（查重依据）</label><input v-model="leadForm.phone" class="input mono" placeholder="138xxxx0001" /></div>
          <div class="form-field">
            <label>获客来源</label>
            <select v-model="leadForm.source" class="select">
              <option value="moments_ad">朋友圈广告</option>
              <option value="map_leads">地图获客小程序</option>
              <option value="geo">GEO 留资</option>
              <option value="live">实景无人直播</option>
              <option value="offline">门店/展会手动登记</option>
            </select>
          </div>
          <div class="form-field"><label>指派销售 / 门店</label><input v-model="leadForm.owner_name" class="input" placeholder="如：城东店小李" /></div>
          <div class="form-field full"><label>具体需求与跟进计划</label><input v-model="leadForm.demand" class="input" placeholder="三室两厅隔音窗量尺，周六下午回访" /></div>
        </div>
        <div class="row">
          <button class="btn btn-primary btn-sm" @click="createLead">登记线索（自动查重）</button>
          <button class="btn btn-sm" @click="batchImportDemo">示例批量导入 2 条</button>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">渠道成交归因分析（按同商机去重统计）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>来源渠道</th><th>去重线索</th><th>已成交</th></tr></thead>
            <tbody>
              <tr v-for="ch in overview?.channel_stats || []" :key="ch.source">
                <td><span class="badge badge-blue">{{ ch.source }}</span></td>
                <td class="mono">{{ ch.lead_count }}</td>
                <td class="mono" style="color: var(--success)">{{ ch.won_count }}</td>
              </tr>
              <tr v-if="!(overview?.channel_stats || []).length"><td colspan="3" class="empty-state">暂无渠道统计</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div class="card">
      <div class="card-title">
        <span>线索与客户列表（支持跟进、转成交、回收公海、撤回营销许可）</span>
        <div class="row">
          <input v-model="keyword" class="input" style="width: 220px" placeholder="按姓名/手机/需求查询" @keyup.enter="loadAll" />
          <select v-model="stageFilter" class="select" style="width: 150px" @change="loadAll">
            <option value="">全部阶段</option>
            <option value="lead">线索</option>
            <option value="customer">跟进中客户</option>
            <option value="won">已成交</option>
            <option value="pool">公海待认领</option>
          </select>
        </div>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>客户 / 手机</th><th>阶段</th><th>来源（含合并来源）</th><th>负责人</th><th>需求</th><th>营销许可</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="l in leads" :key="l.id">
              <td><strong>{{ l.name }}</strong><div class="field-hint mono">{{ l.phone }}</div></td>
              <td><span class="badge" :class="l.stage === 'won' ? 'badge-green' : l.stage === 'pool' ? 'badge-amber' : 'badge-blue'">{{ l.stage }}</span></td>
              <td>{{ (l.sources || [l.source]).join(' + ') }}</td>
              <td>{{ l.owner_name || '公海' }}</td>
              <td class="field-hint">{{ l.demand }}</td>
              <td><span class="badge" :class="l.marketing_opt_out ? 'badge-red' : 'badge-green'">{{ l.marketing_opt_out ? '已撤权（排除营销）' : '允许回访' }}</span></td>
              <td>
                <div class="row">
                  <button v-if="l.stage !== 'won'" class="btn btn-sm btn-primary" @click="convertStage(l.id, l.stage === 'lead' ? 'customer' : 'won')">
                    {{ l.stage === 'lead' ? '转客户' : '确认成交' }}
                  </button>
                  <button v-if="l.stage !== 'pool' && l.stage !== 'won'" class="btn btn-sm" @click="reclaimLead(l.id)">回公海</button>
                  <button v-if="!l.marketing_opt_out" class="btn btn-sm btn-soft" @click="optOut(l.id)">撤回许可</button>
                </div>
              </td>
            </tr>
            <tr v-if="!leads.length"><td colspan="7" class="empty-state">暂无线索记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const overview = ref<any>(null)
const leads = ref<any[]>([])
const keyword = ref('')
const stageFilter = ref('')

const leadForm = reactive({ name: '', phone: '', source: 'offline', owner_name: '门店销售A', demand: '' })

async function createLead() {
  if (!leadForm.name.trim() || !leadForm.phone.trim()) return pushToast('请填写客户姓名与手机号', 'warn')
  try {
    const res = await api.post('/api/v1/merchant/crm/leads', leadForm)
    if (res.duplicate_hint) pushToast(`已登记（提示：检测到同手机号历史记录 #${res.duplicate_lead_id}，可人工核对合并）`, 'warn')
    else pushToast('线索登记成功', 'success')
    leadForm.name = ''
    leadForm.phone = ''
    leadForm.demand = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '登记失败', 'error') }
}

async function batchImportDemo() {
  await api.post('/api/v1/merchant/crm/leads/import', {
    items: [
      { name: '周先生（展会）', phone: '13911112222', source: 'offline', demand: '全屋断桥窗换新' },
      { name: '吴女士（广告）', phone: '13911113333', source: 'moments_ad', demand: '阳台封窗免费量尺' },
    ],
  })
  pushToast('已批量导入 2 条授权咨询名单', 'success')
  await loadAll()
}

async function convertStage(id: number, targetStage: string) {
  await api.post(`/api/v1/merchant/crm/leads/${id}/convert`, { stage: targetStage })
  pushToast(targetStage === 'won' ? '已转为成交客户' : '已转为跟进中客户', 'success')
  await loadAll()
}

async function reclaimLead(id: number) {
  await api.post(`/api/v1/merchant/crm/leads/${id}/reclaim`, { reason: '超期未跟进回收公海' })
  pushToast('已回收至公海待认领', 'info')
  await loadAll()
}

async function optOut(id: number) {
  await api.post(`/api/v1/merchant/crm/leads/${id}/opt-out`, { reason: '顾客撤回营销许可' })
  pushToast('已记录营销撤权，后续促销与广告人群将自动排除该顾客', 'warn')
  await loadAll()
}

async function loadAll() {
  try {
    const [ov, ld] = await Promise.all([
      api.get('/api/v1/merchant/crm/overview'),
      api.get('/api/v1/merchant/crm/leads', { keyword: keyword.value.trim(), stage: stageFilter.value }),
    ])
    overview.value = ov
    leads.value = Array.isArray(ld) ? ld : ld?.items || []
  } catch (e: any) { pushToast(e.message || '加载 CRM 失败', 'error') }
}

onMounted(loadAll)
</script>
