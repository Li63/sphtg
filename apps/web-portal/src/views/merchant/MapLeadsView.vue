<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>地图获客工作台</h2>
        <div class="page-subtitle">商圈圈选商业门店（仅作走访参考，不代表个人营销许可）、授权推广包、小程序门店展示、访客雷达与主动留言转 CRM</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="router.push('/merchant/settings')">去配置地图服务</button>
        <button class="btn btn-sm" @click="loadAll">刷新</button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'search' }" @click="tab = 'search'">1. 地图圈选商家</button>
      <button class="tab-btn" :class="{ active: tab === 'radar' }" @click="tab = 'radar'">2. 访客雷达与客户留言</button>
      <button class="tab-btn" :class="{ active: tab === 'packs' }" @click="tab = 'packs'">3. 授权推广包与客户包</button>
    </div>

    <div v-if="tab === 'search'" class="stack">
      <div class="card stack">
        <div class="card-title">商圈多形状圈选商业地点（高德/腾讯服务或演示商圈）</div>
        <div class="form-grid">
          <div class="form-field"><label>目标地点 / 商圈</label><input v-model="searchForm.location" class="input" placeholder="如：太原市城东建材广场" /></div>
          <div class="form-field">
            <label>圈选形状</label>
            <select v-model="searchForm.shape" class="select">
              <option value="circle">圆形商圈</option>
              <option value="rect">矩形区域</option>
              <option value="polygon">自定义多边形</option>
            </select>
          </div>
          <div class="form-field"><label>目标行业</label><input v-model="searchForm.industry" class="input" placeholder="建材 / 门窗 / 餐饮" /></div>
          <div class="form-field"><label>店名关键词（可选）</label><input v-model="searchForm.keyword" class="input" /></div>
        </div>
        <button class="btn btn-primary btn-sm" style="align-self: flex-start" @click="searchPois">开始圈选检索</button>
        <div class="table-wrap" v-if="pois.length">
          <table class="data-table">
            <thead><tr><th>商户名称</th><th>行业</th><th>地址</th><th>距离</th><th>合规提示</th></tr></thead>
            <tbody>
              <tr v-for="(p, idx) in pois" :key="idx">
                <td><strong>{{ p.name }}</strong></td>
                <td><span class="badge badge-blue">{{ p.industry }}</span></td>
                <td>{{ p.address }}</td>
                <td class="mono">{{ p.distance_m }} m</td>
                <td class="field-hint">仅商业地点走访参考</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'radar'" class="grid-2">
      <div class="card stack">
        <div class="card-title">小程序访客雷达（浏览行为与联系许可分开核算）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>日期</th><th>商品</th><th>行为</th><th>次数 / 停留</th></tr></thead>
            <tbody>
              <tr v-for="r in radar" :key="r.id">
                <td class="mono">{{ r.visit_date }}</td>
                <td>{{ r.product_name }}</td>
                <td><span class="badge badge-blue">{{ r.action_type }}</span></td>
                <td class="mono">{{ r.event_count }} 次 · {{ r.stay_sec }}s</td>
              </tr>
              <tr v-if="!radar.length"><td colspan="4" class="empty-state">暂无访客记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">主动咨询留言（可一键同步至 CRM 跟进）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>访客 / 手机</th><th>咨询内容</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="inq in inquiries" :key="inq.id">
                <td><strong>{{ inq.visitor_name }}</strong><div class="field-hint mono">{{ inq.phone }}</div></td>
                <td>{{ inq.content }}</td>
                <td>
                  <button v-if="!inq.synced_crm_lead_id" class="btn btn-sm btn-primary" @click="syncToCrm(inq.id)">转入 CRM</button>
                  <span v-else class="badge badge-green">已转线索 #{{ inq.synced_crm_lead_id }}</span>
                </td>
              </tr>
              <tr v-if="!inquiries.length"><td colspan="3" class="empty-state">暂无主动留言</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'packs'" class="card stack">
      <div class="card-title">授权手机号推广包与小程序客户包（严格校验来源、许可用途并排除拒收名单）</div>
      <div class="row">
        <input v-model="packForm.name" class="input" style="width: 200px" placeholder="推广包名称" />
        <input v-model="packForm.source_desc" class="input" style="flex: 1" placeholder="合法来源与授权用途说明" />
        <input v-model.number="packForm.count" type="number" class="input mono" style="width: 100px" />
        <button class="btn btn-primary btn-sm" @click="createPack">登记授权包</button>
      </div>
      <div class="form-field">
        <label>可选：粘贴授权手机号名单（每行或逗号分隔，提交时自动按真实号码剔除 CRM 已撤权用户）</label>
        <textarea v-model="packForm.phones_text" class="textarea mono" rows="2" placeholder="13800001111, 13800002222"></textarea>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>包名称</th><th>授权来源与用途</th><th>有效数量（已排拒收）</th><th>创建时间</th></tr></thead>
          <tbody>
            <tr v-for="pk in packs" :key="pk.id">
              <td><strong>{{ pk.name }}</strong></td>
              <td>{{ pk.source_desc }}</td>
              <td class="mono">{{ pk.count }}</td>
              <td class="mono">{{ String(pk.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
            </tr>
            <tr v-if="!packs.length"><td colspan="4" class="empty-state">暂无推广包记录</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const router = useRouter()
const tab = ref<'search' | 'radar' | 'packs'>('search')
const searchForm = reactive({ location: '城东建材商圈', shape: 'circle', industry: '门窗建材', keyword: '' })
const pois = ref<any[]>([])
const radar = ref<any[]>([])
const inquiries = ref<any[]>([])
const packs = ref<any[]>([])
const packForm = reactive({ name: '老客回访活动包', source_desc: '门店会员明确同意接收开业活动通知', count: 120, phones_text: '' })

async function searchPois() {
  try {
    const res = await api.post('/api/v1/merchant/map-leads/search-pois', searchForm)
    pois.value = Array.isArray(res) ? res : res?.items || []
    pushToast(`圈选完成，共找到 ${pois.value.length} 家待实地核实商户`, 'success')
  } catch (e: any) { pushToast(e.message || '圈选失败', 'error') }
}

async function syncToCrm(id: number) {
  await api.post(`/api/v1/merchant/map-leads/inquiries/${id}/to-crm`)
  pushToast('留言已同步进入 CRM 线索列表', 'success')
  await loadAll()
}

async function createPack() {
  if (!packForm.name.trim()) return
  const phones = packForm.phones_text.split(/[\n,，\s]+/).map((s) => s.trim()).filter(Boolean)
  await api.post('/api/v1/merchant/map-leads/phone-packs', {
    name: packForm.name,
    source_desc: packForm.source_desc,
    count: phones.length ? phones.length : packForm.count,
    phones: phones.length ? phones : undefined,
  })
  packForm.phones_text = ''
  pushToast('推广包已登记（已按真实撤权名单校验）', 'success')
  await loadAll()
}

async function loadAll() {
  try {
    const [rd, iq, pk] = await Promise.all([
      api.get('/api/v1/merchant/map-leads/radar'),
      api.get('/api/v1/merchant/map-leads/inquiries'),
      api.get('/api/v1/merchant/map-leads/phone-packs'),
    ])
    radar.value = Array.isArray(rd) ? rd : rd?.items || []
    inquiries.value = Array.isArray(iq) ? iq : iq?.items || []
    packs.value = Array.isArray(pk) ? pk : pk?.items || []
  } catch (e: any) { pushToast(e.message || '加载地图获客失败', 'error') }
}

onMounted(loadAll)
</script>
