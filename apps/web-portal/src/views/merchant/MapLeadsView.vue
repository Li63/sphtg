<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>地图获客 · 高德真实周边找商与腾讯广告手机号包</h2>
        <div class="page-subtitle">接入商家自有高德地图双 Key，在地图上圈选周边商家并提取高德返回的公开电话，自动清洗 11 位手机号并导出腾讯广告（朋友圈投流）标准加密人群包</div>
      </div>
      <div class="row">
        <span class="badge" :class="sdkCfg.has_server_key ? 'badge-green' : 'badge-amber'">
          {{ sdkCfg.has_server_key ? '高德真实引擎已就绪' : '未填高德 Key（演示模式）' }}
        </span>
        <button class="btn btn-sm" @click="router.push('/merchant/settings')">配置我的高德 Key</button>
        <button class="btn btn-sm" @click="loadAll">刷新</button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'search' }" @click="tab = 'search'">1. 高德地图圈选找商家电话</button>
      <button class="tab-btn" :class="{ active: tab === 'packs' }" @click="tab = 'packs'">2. 腾讯广告手机号数据包（{{ packs.length }}）</button>
      <button class="tab-btn" :class="{ active: tab === 'radar' }" @click="tab = 'radar'">3. 小程序访客雷达与主动留言</button>
    </div>

    <!-- 1. 高德真实地图圈选 -->
    <div v-if="tab === 'search'" class="stack">
      <div class="map-workspace">
        <aside class="card stack map-controls">
          <div class="form-field" @keydown.esc="suggestionsOpen = false">
            <label for="map-location">定位目标位置</label>
            <div class="location-search">
              <input id="map-location" v-model="searchForm.location" class="input" placeholder="输入城市、商圈或地标" role="combobox" :aria-expanded="suggestionsOpen" aria-controls="location-suggestions" @input="invalidateLocation" @keyup.enter="searchSuggestions" />
              <button class="btn btn-primary" :disabled="suggesting" @click="searchSuggestions">{{ suggesting ? '检索中' : '检索' }}</button>
            </div>
            <div v-if="suggestionsOpen" id="location-suggestions" class="location-suggestions" role="listbox" aria-label="地点候选">
              <button v-for="(place, index) in suggestions" :key="place.id || index" class="location-option" role="option" :aria-selected="false" @click="selectSuggestion(place)">
                <strong>{{ place.name }}</strong><span>{{ place.district }} {{ place.address }}</span>
              </button>
              <p v-if="!suggestions.length" class="field-hint">未找到匹配地点，请补充城市或换一个地标。</p>
            </div>
            <span v-if="searchForm.center_lng !== null" class="field-hint">已定位：{{ searchForm.center_lng.toFixed(4) }}, {{ searchForm.center_lat.toFixed(4) }}</span>
          </div>
          <div class="form-field">
            <label>搜索范围</label>
            <div class="shape-buttons" aria-label="范围形状">
              <button v-for="shape in shapes" :key="shape.value" class="btn btn-sm" :class="searchForm.shape === shape.value ? 'btn-primary' : ''" :aria-pressed="searchForm.shape === shape.value" @click="selectShape(shape.value)">{{ shape.label }}</button>
            </div>
          </div>
          <div class="form-field">
            <label for="map-radius">半径 <strong>{{ Number(radiusKm).toFixed(1) }} km</strong></label>
            <input id="map-radius" v-model.number="radiusKm" type="range" min="0.5" max="50" step="0.5" :disabled="searchForm.shape !== 'circle'" />
            <div class="radius-labels"><span>0.5 km</span><span>50.0 km</span></div>
            <span v-if="searchForm.shape !== 'circle'" class="field-hint">{{ searchForm.shape === 'rect' ? '在地图上拖动绘制矩形' : '在地图上逐点绘制，双击结束' }}，范围以所画区域为准。</span>
            <button v-if="searchForm.shape !== 'circle'" class="btn btn-sm" :disabled="!mapReady" @click="startDrawPolygon">{{ drawnPolygon ? '重新绘制范围' : '开始绘制范围' }}</button>
            <button v-if="drawnPolygon" class="btn btn-sm" @click="clearDrawnPolygon">清除范围</button>
          </div>
          <div class="form-field">
            <label for="map-industry">行业分类</label>
            <select id="map-industry" v-model="industryCategory" class="select"><option value="">不限分类</option><option v-for="category in industryCategories" :key="category" :value="category">{{ category }}</option></select>
            <input v-model="industryDetail" class="input" aria-label="细分行业" placeholder="也可输入细分行业，如：鲜花店" />
          </div>
          <div class="form-field"><label for="map-keyword">店名关键词（可选）</label><input id="map-keyword" v-model="searchForm.keyword" class="input" placeholder="如：某品牌门店" /></div>
          <div class="form-field">
            <label for="map-count">目标手机号数量</label>
            <select id="map-count" v-model.number="searchForm.max_pages" class="select"><option v-for="page in 4" :key="page" :value="page">{{ page * 25 }} 个目标（最多检索 {{ page * 25 }} 家）</option></select>
            <span class="field-hint">实际数量取决于商家公开电话，自动去重并剔除座机。</span>
          </div>
          <button class="btn btn-primary" :disabled="searching" @click="searchPois">{{ searching ? '正在查询商家…' : '查询周边商家与电话' }}</button>
        </aside>
        <div class="map-stage">
          <div ref="mapContainer" class="amap-box"><div v-if="!mapReady" class="amap-placeholder">{{ mapError || (sdkCfg.browser_key ? '正在加载高德地图…' : '请在商家配置填写高德 Web 端 Key 以显示互动地图；当前可检索地点并体验圆形范围查询。') }}</div></div>
          <p class="field-hint">{{ mapReady ? '可检索地点定位，也可点击地图设置圆心。矩形、多边形需先绘制区域。' : '地图未就绪时不支持手绘范围。' }}</p>
        </div>
      </div>

      <!-- 采集结果统计与一键打包 -->
      <div v-if="searchSummary" class="stack">
        <div class="grid-4">
          <div class="stat-card">
            <div class="stat-label">采集模式 / 商家总数</div>
            <div class="stat-value mono">{{ searchSummary.total_pois }} 家</div>
            <div class="stat-sub">{{ searchSummary.mode === 'amap_live' ? '✅ 高德真实实时数据' : '演示模拟数据' }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">清洗后 11 位手机号</div>
            <div class="stat-value mono" style="color: var(--brand-red)">{{ collectedMobiles.length }} 个</div>
            <div class="stat-sub">去重/去 +86/剔除座机，适配腾讯投流</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">固定座机 / 400 号码</div>
            <div class="stat-value mono">{{ collectedLandlinesCount }} 个</div>
            <div class="stat-sub">已自动分列，不混入腾讯手机包</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">一键转腾讯投放包</div>
            <button class="btn btn-primary btn-sm" style="margin-top: 6px; width: 100%" :disabled="!collectedMobiles.length" @click="saveResultsAsPack">
              打包 {{ collectedMobiles.length }} 个手机号
            </button>
          </div>
        </div>

        <div class="card">
          <div class="card-title">
            <span>周围商家与电话清单（共 {{ pois.length }} 条）</span>
            <label style="font-size: 12px; font-weight: 400; display: flex; align-items: center; gap: 4px">
              <input type="checkbox" v-model="onlyWithMobile" /> 仅看有 11 位手机号的商家
            </label>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead>
                <tr><th>商家名称</th><th>行业分类</th><th>详细地址</th><th>11 位手机号（可投朋友圈）</th><th>座机 / 原电话</th><th>距离</th></tr>
              </thead>
              <tbody>
                <tr v-for="(p, idx) in displayPois" :key="p.poi_id || idx">
                  <td><strong>{{ p.name }}</strong></td>
                  <td><span class="badge badge-blue">{{ p.industry || '-' }}</span></td>
                  <td class="field-hint">{{ p.address }}</td>
                  <td class="mono" style="color: var(--brand-red); font-weight: 600">{{ (p.mobiles || []).join(', ') || '-' }}</td>
                  <td class="mono field-hint">{{ (p.landlines || []).join(', ') || p.raw_tel || '-' }}</td>
                  <td class="mono">{{ p.distance_m ? `${p.distance_m}m` : '-' }}</td>
                </tr>
                <tr v-if="!displayPois.length"><td colspan="6" class="empty-state">当前筛选条件下无商家记录</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>

    <!-- 2. 腾讯广告手机号数据包 & 四格式导出 -->
    <div v-if="tab === 'packs'" class="stack">
      <div class="alert alert-info">
        <strong>腾讯广告（微信朋友圈投流）上传说明：</strong>腾讯 DMP 自定义人群包要求每行一个经清洗的 11 位大陆手机号的 <strong>MD5（32位小写，`HASH_MOBILE_PHONE`）</strong> 或 <strong>SHA256（64位小写，`SHA256_MOBILE_PHONE`）</strong> UTF-8 无表头文本。下方可直接一键导出标准加密文件上传至腾讯广告后台（e.qq.com），也可一键推送至本系统「朋友圈广告 → 人群管理」。
      </div>

      <div class="card stack">
        <div class="card-title">手动建包 / 补充授权手机号名单</div>
        <div class="row">
          <input v-model="packForm.name" class="input" style="width: 220px" placeholder="数据包名称，如：西湖区餐饮老板包" />
          <input v-model="packForm.source_desc" class="input" style="flex: 1" placeholder="来源与授权用途说明" />
          <button class="btn btn-primary btn-sm" @click="createPack">清洗并建包</button>
        </div>
        <textarea v-model="packForm.phones_text" class="textarea mono" rows="2" placeholder="每行或逗号分隔粘贴手机号（自动去重、去 +86、剔除座机与 CRM 已撤权客户）"></textarea>
      </div>

      <div class="card">
        <div class="card-title">已清洗手机号数据包（自动剔除 CRM 撤权客户）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr><th>数据包名称</th><th>有效手机号</th><th>已剔除撤权</th><th>来源说明</th><th>导出腾讯广告标准包 / 推送投放</th></tr>
            </thead>
            <tbody>
              <tr v-for="pk in packs" :key="pk.id">
                <td><strong>{{ pk.name }}</strong><div class="field-hint mono">{{ String(pk.created_at || '').slice(0, 19).replace('T', ' ') }}</div></td>
                <td class="mono" style="color: var(--brand-red); font-weight: 700">{{ pk.count }} 个</td>
                <td class="mono">{{ pk.excluded_opt_out_count ?? 0 }}</td>
                <td class="field-hint">{{ pk.source_desc }}</td>
                <td>
                  <div class="row" style="flex-wrap: wrap; gap: 6px">
                    <button class="btn btn-sm btn-primary" @click="exportPack(pk, 'tencent_sha256')">腾讯 SHA256(.txt)</button>
                    <button class="btn btn-sm" @click="exportPack(pk, 'tencent_md5')">腾讯 MD5(.txt)</button>
                    <button class="btn btn-sm" @click="exportPack(pk, 'tencent_zip')">加密包(.zip)</button>
                    <button class="btn btn-sm" @click="exportPack(pk, 'csv')">明细(.csv)</button>
                    <button class="btn btn-sm btn-soft" @click="pushToMoments(pk)">一键推朋友圈人群</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!packs.length"><td colspan="5" class="empty-state">暂无手机号数据包，请先在「高德地图圈选」采集后一键打包</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 3. 访客雷达与主动留言 -->
    <div v-if="tab === 'radar'" class="grid-2">
      <div class="card stack">
        <div class="card-title">小程序访客雷达</div>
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
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, getStoredToken } from '@/api/client'
import { pushToast } from '@/store/session'

const router = useRouter()
const tab = ref<'search' | 'packs' | 'radar'>('search')
const sdkCfg = reactive<any>({ provider: 'amap', browser_key: '', browser_security_code: '', has_server_key: false })
const searchForm = reactive<any>({
  location: '杭州市西湖区',
  shape: 'circle',
  industry: '餐饮',
  keyword: '',

  max_pages: 1,
  center_lng: null as number | null,
  center_lat: null as number | null,
  polygon: '',
})

const radiusKm = ref(3)
const industryCategories = ['餐饮', '购物', '生活服务', '住宿酒店', '医疗保健', '教育文化', '运动休闲', '汽车服务', '美业丽人', '家居建材', '宠物服务', '母婴亲子']
const industryCategory = ref('餐饮')
const industryDetail = ref('')
const shapes = [{ value: 'circle', label: '圆形' }, { value: 'rect', label: '矩形' }, { value: 'polygon', label: '多边形' }]
const suggestions = ref<any[]>([])
const suggestionsOpen = ref(false)
const suggesting = ref(false)
let suggestionSeq = 0
let queryVersion = 0
let mapInitSeq = 0
let centerMarker: any = null
const searching = ref(false)
const searchSummary = ref<any>(null)
const pois = ref<any[]>([])
const onlyWithMobile = ref(false)
const radar = ref<any[]>([])
const inquiries = ref<any[]>([])
const packs = ref<any[]>([])
const packForm = reactive({ name: '', source_desc: '高德周边商圈商家公开电话采集（经清洗适配腾讯广告投流）', phones_text: '' })

// AMap JS API 2.0 state
const mapContainer = ref<HTMLElement | null>(null)
const mapReady = ref(false)
const mapError = ref('')
const drawnPolygon = ref('')
let amapInstance: any = null
let amapMarkers: any[] = []
let amapCircle: any = null
let amapMouseTool: any = null
let amapDrawnOverlay: any = null

const collectedMobiles = computed(() => {
  const set = new Set<string>()
  for (const p of pois.value) {
    for (const m of p.mobiles || []) set.add(m)
  }
  return Array.from(set)
})
const collectedLandlinesCount = computed(() => pois.value.reduce((s, p) => s + (p.landlines?.length || 0), 0))
const displayPois = computed(() => onlyWithMobile.value ? pois.value.filter((p) => (p.mobiles || []).length > 0) : pois.value)

function loadAmapScript(key: string, securityJsCode: string): Promise<any> {
  return new Promise((resolve, reject) => {
    const w = window as any
    if (w.AMap) return resolve(w.AMap)
    if (securityJsCode) {
      w._AMapSecurityConfig = { securityJsCode }
    }
    const existing = document.getElementById('laike-amap-sdk')
    if (existing) existing.remove()
    const script = document.createElement('script')
    script.id = 'laike-amap-sdk'
    script.src = `https://webapi.amap.com/maps?v=2.0&key=${encodeURIComponent(key)}&plugin=AMap.MouseTool,AMap.Scale`
    script.onload = () => (w.AMap ? resolve(w.AMap) : reject(new Error('AMap SDK 加载异常')))
    script.onerror = () => reject(new Error('高德地图 JS 脚本加载失败，请核对浏览器端 Key 或网络'))
    document.head.appendChild(script)
  })
}

async function initAmap() {
  if (!sdkCfg.browser_key || !mapContainer.value) return
  try {
    const seq = ++mapInitSeq
    const AMap = await loadAmapScript(sdkCfg.browser_key, sdkCfg.browser_security_code || '')
    if (seq !== mapInitSeq || tab.value !== 'search' || !mapContainer.value) return
    if (amapInstance) {
      amapInstance.destroy()
      amapInstance = null
    }
    amapInstance = new AMap.Map(mapContainer.value, {
      zoom: 13,
      center: [searchForm.center_lng || 120.1551, searchForm.center_lat || 30.2741],
    })
    amapInstance.addControl(new AMap.Scale())
    amapInstance.on('click', (e: any) => {
      if (searchForm.shape !== 'circle') return
      searchForm.center_lng = Number(e.lnglat.getLng())
      searchForm.center_lat = Number(e.lnglat.getLat())
      drawCenterCircle(searchForm.center_lng, searchForm.center_lat)
    })
    mapReady.value = true
    mapError.value = ''
    if (searchForm.center_lng !== null) drawCenterCircle(searchForm.center_lng, searchForm.center_lat)
    renderPoiMarkers(pois.value)
  } catch (e: any) {
    mapReady.value = false
    mapError.value = e.message || '地图初始化失败'
  }
}

function drawCenterCircle(lng: number, lat: number) {
  const AMap = (window as any).AMap
  if (!amapInstance || !AMap) return
  if (amapCircle) amapInstance.remove(amapCircle)
  if (centerMarker) amapInstance.remove(centerMarker)
  centerMarker = new AMap.Marker({ position: [lng, lat], title: searchForm.location })
  amapInstance.add(centerMarker)
  amapInstance.setCenter([lng, lat])
  if (searchForm.shape !== 'circle') return
  amapCircle = new AMap.Circle({
    center: [lng, lat],
    radius: Math.round(radiusKm.value * 1000),
    strokeColor: '#e11d48',
    strokeOpacity: 0.9,
    strokeWeight: 2,
    fillColor: '#e11d48',
    fillOpacity: 0.12,
  })
  amapInstance.add(amapCircle)
  amapInstance.setCenter([lng, lat])
}

function startDrawPolygon() {
  const AMap = (window as any).AMap
  if (!amapInstance || !AMap) return
  clearDrawnPolygon()
  if (amapCircle) { amapInstance.remove(amapCircle); amapCircle = null }
  amapMouseTool = new AMap.MouseTool(amapInstance)
  amapMouseTool[searchForm.shape === 'rect' ? 'rectangle' : 'polygon']({
    strokeColor: '#e11d48',
    fillColor: '#e11d48',
    fillOpacity: 0.15,
  })
  amapMouseTool.on('draw', (e: any) => {
    amapDrawnOverlay = e.obj
    let points = e.obj.getPath?.()
    if (!points) {
      const bounds = e.obj.getBounds()
      const sw = bounds.getSouthWest(), ne = bounds.getNorthEast()
      points = [sw, new AMap.LngLat(ne.getLng(), sw.getLat()), ne, new AMap.LngLat(sw.getLng(), ne.getLat())]
    }
    const path = points.map((pt: any) => `${pt.getLng().toFixed(6)},${pt.getLat().toFixed(6)}`)
    if (path.length >= 3) {
      path.push(path[0])
      drawnPolygon.value = path.join('|')
      searchForm.polygon = drawnPolygon.value
      pushToast('范围已绘制，可查询区域内商家电话', 'success')
    }
    amapMouseTool.close(false)
  })
  pushToast(searchForm.shape === 'rect' ? '请在地图上拖动绘制矩形' : '请在地图上连续点击绘制区域，双击结束', 'info')
}

function clearDrawnPolygon() {
  amapMouseTool?.close(false)
  amapMouseTool = null
  if (amapDrawnOverlay && amapInstance) {
    amapInstance.remove(amapDrawnOverlay)
    amapDrawnOverlay = null
  }
  drawnPolygon.value = ''
  searchForm.polygon = ''
}

function renderPoiMarkers(items: any[], center?: { lng: number; lat: number }) {
  const AMap = (window as any).AMap
  if (!amapInstance || !AMap) return
  if (amapMarkers.length) {
    amapInstance.remove(amapMarkers)
    amapMarkers = []
  }
  if (center?.lng && center?.lat && searchForm.shape === 'circle') {
    drawCenterCircle(center.lng, center.lat)
  }
  const infoWin = new AMap.InfoWindow({ offset: new AMap.Pixel(0, -24) })
  for (const p of items) {
    if (!p.lng || !p.lat) continue
    const hasMobile = (p.mobiles || []).length > 0
    const marker = new AMap.Marker({
      position: [Number(p.lng), Number(p.lat)],
      title: p.name,
      label: hasMobile ? { content: `<div style="background:#e11d48;color:#fff;padding:2px 6px;border-radius:4px;font-size:11px">${p.name.slice(0, 8)}</div>`, direction: 'top' } : undefined,
    })
    marker.on('click', () => {
      infoWin.setContent(
        `<div style="font-size:12px;line-height:1.6"><strong>${p.name}</strong><br/>地址：${p.address || '-'}<br/>手机：<b style="color:#e11d48">${(p.mobiles || []).join(', ') || '无'}</b><br/>座机：${(p.landlines || []).join(', ') || p.raw_tel || '无'}</div>`,
      )
      infoWin.open(amapInstance, marker.getPosition())
    })
    amapMarkers.push(marker)
  }
  if (amapMarkers.length) {
    amapInstance.add(amapMarkers)
    amapInstance.setFitView(amapMarkers)
  }
}

async function searchPois() {
  if (searching.value) return
  if (searchForm.shape !== 'circle' && !searchForm.polygon) return pushToast('请先在地图上绘制查询范围', 'warn')
  if (!Number.isFinite(radiusKm.value) || radiusKm.value < 0.5 || radiusKm.value > 50) return pushToast('半径须为 0.5 至 50 km', 'warn')
  searchForm.industry = industryDetail.value.trim() || industryCategory.value
  const version = queryVersion
  searching.value = true
  try {
    const res = await api.post('/api/v1/merchant/map-leads/search-pois', {
      location: searchForm.location,
      shape: searchForm.shape,
      industry: searchForm.industry,
      keyword: searchForm.keyword.trim(),
      radius_m: Math.round(radiusKm.value * 1000),
      max_pages: Number(searchForm.max_pages || 1),
      center_lng: searchForm.center_lng,
      center_lat: searchForm.center_lat,
      polygon: searchForm.polygon || undefined,
    })
    if (version !== queryVersion) return
    searchSummary.value = res
    pois.value = Array.isArray(res) ? res : res?.items || []
    if (res?.center?.lng && res?.center?.lat) {
      searchForm.center_lng = res.center.lng
      searchForm.center_lat = res.center.lat
    }
    renderPoiMarkers(pois.value, res?.center)
    pushToast(`采集完成（${res?.mode === 'amap_live' ? '高德实时' : '演示'}）：找到 ${pois.value.length} 家商家，清洗出 ${collectedMobiles.value.length} 个 11 位手机号`, 'success')
  } catch (e: any) {
    pushToast(e.message || '地图采集失败', 'error')
  } finally {
    searching.value = false
  }
}

async function saveResultsAsPack() {
  if (!collectedMobiles.value.length) return
  const packName = `${searchForm.location || '周边'}-${searchForm.industry || '商家'}(${collectedMobiles.value.length}号)`
  try {
    await api.post('/api/v1/merchant/map-leads/phone-packs', {
      name: packName,
      source_desc: `高德地图 ${searchForm.shape} 采集 · 自动清洗 11 位手机号用于腾讯广告人群包`,
      phones: collectedMobiles.value,
      pois: pois.value.filter((p) => (p.mobiles || []).length > 0),
    })
    pushToast(`已创建数据包「${packName}」，可在数据包页一键导出腾讯加密包或推朋友圈广告！`, 'success')
    tab.value = 'packs'
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '建包失败', 'error')
  }
}

async function createPack() {
  if (!packForm.name.trim()) return pushToast('请填写数据包名称', 'warn')
  const phones = packForm.phones_text.split(/[\n,，;\s]+/).map((s) => s.trim()).filter(Boolean)
  if (!phones.length) return pushToast('请粘贴至少一个手机号', 'warn')
  await api.post('/api/v1/merchant/map-leads/phone-packs', {
    name: packForm.name.trim(),
    source_desc: packForm.source_desc,
    phones,
  })
  packForm.name = ''
  packForm.phones_text = ''
  pushToast('手机号数据包清洗并建包成功', 'success')
  await loadAll()
}

async function exportPack(pk: any, format: 'tencent_md5' | 'tencent_sha256' | 'tencent_zip' | 'csv') {
  try {
    const res = await fetch(`/api/v1/merchant/map-leads/phone-packs/${pk.id}/export?format=${format}`, {
      headers: { Authorization: `Bearer ${getStoredToken()}` },
    })
    if (!res.ok) throw new Error(`导出失败 (${res.status})`)
    const blob = await res.blob()
    const ext = format === 'tencent_zip' ? 'zip' : format === 'csv' ? 'csv' : 'txt'
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `pack_${pk.id}_${format}.${ext}`
    a.click()
    URL.revokeObjectURL(url)
    pushToast(`已导出 ${format} 格式数据包`, 'success')
  } catch (e: any) {
    pushToast(e.message || '导出失败', 'error')
  }
}

async function pushToMoments(pk: any) {
  try {
    const res = await api.post(`/api/v1/merchant/map-leads/phone-packs/${pk.id}/push-to-moments`, {})
    pushToast(`已推送至「朋友圈广告 → 人群管理」（腾讯人群 ID：${res.tencent_audience_id}，有效号码 ${res.valid_mobile_count ?? pk.count} 个）`, 'success')
  } catch (e: any) {
    pushToast(e.message || '推送失败', 'error')
  }
}

async function syncToCrm(id: number) {
  await api.post(`/api/v1/merchant/map-leads/inquiries/${id}/to-crm`)
  pushToast('留言已同步进入 CRM 线索列表', 'success')
  await loadAll()
}

async function loadAll() {
  try {
    const [sdk, rd, iq, pk] = await Promise.all([
      api.get('/api/v1/merchant/map-leads/sdk-config').catch(() => ({})),
      api.get('/api/v1/merchant/map-leads/radar'),
      api.get('/api/v1/merchant/map-leads/inquiries'),
      api.get('/api/v1/merchant/map-leads/phone-packs'),
    ])
    Object.assign(sdkCfg, sdk || {})
    radar.value = Array.isArray(rd) ? rd : rd?.items || []
    inquiries.value = Array.isArray(iq) ? iq : iq?.items || []
    packs.value = Array.isArray(pk) ? pk : pk?.items || []
    await nextTick()
    if (tab.value === 'search' && sdkCfg.browser_key && !mapReady.value) {
      await initAmap()
    }
  } catch (e: any) {
    pushToast(e.message || '加载地图获客失败', 'error')
  }
}

function invalidateLocation() {
  suggestionSeq++
  suggesting.value = false
  suggestionsOpen.value = false
  searchForm.center_lng = null
  searchForm.center_lat = null
  clearDrawnPolygon()
  if (amapInstance) {
    if (centerMarker) amapInstance.remove(centerMarker)
    if (amapCircle) amapInstance.remove(amapCircle)
  }
  centerMarker = amapCircle = null
}

async function searchSuggestions() {
  const keyword = searchForm.location.trim()
  if (!keyword) return pushToast('请输入目标地点', 'warn')
  const seq = ++suggestionSeq
  suggesting.value = true
  suggestionsOpen.value = false
  try {
    const res = await api.get('/api/v1/merchant/map-leads/suggest', { keyword })
    if (seq !== suggestionSeq) return
    suggestions.value = Array.isArray(res) ? res : res?.items || []
    suggestionsOpen.value = true
  } catch (e: any) {
    if (seq === suggestionSeq) pushToast(e.message || '地点检索失败，请重试', 'error')
  } finally { if (seq === suggestionSeq) suggesting.value = false }
}

function selectSuggestion(place: any) {
  if (!Number.isFinite(Number(place.lng)) || !Number.isFinite(Number(place.lat))) return
  suggestionSeq++
  suggesting.value = false
  suggestionsOpen.value = false
  clearDrawnPolygon()
  searchForm.location = place.name
  searchForm.center_lng = Number(place.lng)
  searchForm.center_lat = Number(place.lat)
  drawCenterCircle(searchForm.center_lng, searchForm.center_lat)
}

function selectShape(shape: string) {
  if (searchForm.shape === shape) return
  clearDrawnPolygon()
  searchForm.shape = shape
  if (amapCircle && amapInstance) { amapInstance.remove(amapCircle); amapCircle = null }
  if (shape === 'circle' && searchForm.center_lng !== null) drawCenterCircle(searchForm.center_lng, searchForm.center_lat)
  else if (shape !== 'circle' && mapReady.value) startDrawPolygon()
}

function destroyMap() {
  queryVersion++
  mapInitSeq++
  amapMouseTool?.close(true)
  amapInstance?.destroy()
  amapInstance = amapMouseTool = amapCircle = amapDrawnOverlay = centerMarker = null
  amapMarkers = []
  mapReady.value = false
  drawnPolygon.value = ''
  searchForm.polygon = ''
}

watch(radiusKm, () => {
  if (searchForm.shape === 'circle' && searchForm.center_lng !== null) drawCenterCircle(searchForm.center_lng, searchForm.center_lat)
})
watch(() => [searchForm.location, searchForm.center_lng, searchForm.center_lat, searchForm.shape,
  searchForm.polygon, radiusKm.value, industryCategory.value, industryDetail.value, searchForm.keyword, searchForm.max_pages],
  () => { queryVersion++ }, { flush: 'sync' })
watch(tab, async (v) => {
  if (v !== 'search') destroyMap()
  if (v === 'search') {
    await nextTick()
    if (sdkCfg.browser_key && !mapReady.value) await initAmap()
  }
})

onBeforeUnmount(() => { suggestionSeq++; destroyMap() })
onMounted(loadAll)
</script>

<style scoped>
.map-workspace { display: grid; grid-template-columns: 320px minmax(0, 1fr); gap: 16px; align-items: stretch; }
.map-controls { gap: 16px; min-width: 0; }
.map-stage { min-width: 0; display: flex; flex-direction: column; }
.location-search { display: flex; gap: 8px; }
.location-search input { min-width: 0; flex: 1; }
.location-suggestions { max-height: 250px; overflow-y: auto; border: 1px solid var(--border-color); border-radius: 8px; background: var(--bg-card); }
.location-option { display: flex; flex-direction: column; text-align: left; gap: 4px; width: 100%; padding: 10px; border: 0; border-bottom: 1px solid var(--border-color); background: transparent; color: var(--text-primary); cursor: pointer; }
.location-option:hover, .location-option:focus-visible { background: var(--bg-subtle); }
.location-option span { font-size: 12px; }
.shape-buttons { display: flex; gap: 6px; }
.shape-buttons button { flex: 1; }
.radius-labels { display: flex; justify-content: space-between; font-size: 12px; }
@media (max-width: 960px) { .map-workspace { grid-template-columns: 1fr; } .map-stage { min-height: 400px; } }

.amap-box {
  width: 100%;
  min-height: 520px;
  flex: 1;
  border-radius: 10px;
  border: 1px solid var(--border-color);
  overflow: hidden;
  position: relative;
  background: var(--bg-subtle);
}
.amap-placeholder {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 20px;
  text-align: center;
  color: var(--text-muted);
  font-size: 13px;
}
</style>
