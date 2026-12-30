<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>NFC 碰一碰工作台</h2>
        <div class="page-subtitle">实体桌牌绑定与失效解绑、5 大平台顾客分享文案库、访客 WiFi/团购工具、奖品库与现场抽奖核销</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新数据</button>
    </div>

    <div class="grid-4" v-if="overview">
      <div class="stat-card"><div class="stat-label">已绑定实体桌牌</div><div class="stat-value mono">{{ overview.active_tag_count ?? tags.length }}</div></div>
      <div class="stat-card"><div class="stat-label">分平台文案素材</div><div class="stat-value mono">{{ overview.copywriting_count ?? copywritings.length }}</div></div>
      <div class="stat-card"><div class="stat-label">顾客分享记录</div><div class="stat-value mono">{{ overview.share_count ?? shareRecords.length }}</div></div>
      <div class="stat-card"><div class="stat-label">抽奖领奖记录</div><div class="stat-value mono">{{ overview.claim_count ?? prizeClaims.length }}</div></div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'tags' }" @click="tab = 'tags'">1. 门店与桌牌绑定</button>
      <button class="tab-btn" :class="{ active: tab === 'copies' }" @click="tab = 'copies'">2. 五平台文案与话题库</button>
      <button class="tab-btn" :class="{ active: tab === 'prizes' }" @click="tab = 'prizes'">3. 奖品库、抽奖与领奖核销</button>
      <button class="tab-btn" :class="{ active: tab === 'tools' }" @click="tab = 'tools'">4. WiFi / 链接 / 团购工具</button>
    </div>

    <div v-if="tab === 'tags'" class="grid-2">
      <div class="card stack">
        <div class="card-title">绑定新桌牌标签</div>
        <div class="form-grid">
          <div class="form-field"><label>实体桌牌编号</label><input v-model="tagForm.tag_code" class="input mono" placeholder="如：NFC-TABLE-08" /></div>
          <div class="form-field"><label>桌牌位置备注</label><input v-model="tagForm.location_label" class="input" placeholder="如：前厅收银台 / 3号座" /></div>
          <div class="form-field full"><label>绑定门店名</label><input v-model="tagForm.store_name" class="input" placeholder="如：拾光咖啡·城东店" /></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createTag">绑定桌牌</button>
      </div>

      <div class="card stack">
        <div class="card-title">桌牌清单（撤柜解绑后旧桌牌立即失效）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>编号</th><th>门店与位置</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="t in tags" :key="t.id">
                <td class="mono"><strong>{{ t.tag_code }}</strong></td>
                <td>{{ t.store_name }} · {{ t.location_label }}</td>
                <td><span class="badge" :class="t.status === 'active' ? 'badge-green' : 'badge-gray'">{{ t.status === 'active' ? '生效中' : '已解绑' }}</span></td>
                <td>
                  <div class="row">
                    <a class="btn btn-sm btn-soft" :href="`/#/c/nfc/${t.tag_code}`" target="_blank">模拟碰一碰</a>
                    <button v-if="t.status === 'active'" class="btn btn-sm" @click="unbindTag(t.id)">解绑停用</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!tags.length"><td colspan="4" class="empty-state">暂无绑定桌牌</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'copies'" class="grid-2">
      <div class="card stack">
        <div class="card-title">新增分平台分享文案（由顾客自主编辑确认）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>适用平台</label>
            <select v-model="copyForm.platform" class="select">
              <option value="douyin_kuaishou">抖音 / 快手</option>
              <option value="xiaohongshu">小红书笔记</option>
              <option value="moments">微信朋友圈</option>
              <option value="dianping">大众点评</option>
              <option value="checkin">到店打卡</option>
            </select>
          </div>
          <div class="form-field"><label>标题</label><input v-model="copyForm.title" class="input" /></div>
          <div class="form-field full"><label>文案草稿（不代发、不强制好评）</label><textarea v-model="copyForm.content" class="textarea" rows="3"></textarea></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createCopy">保存文案</button>
      </div>
      <div class="card stack">
        <div class="card-title">文案库清单</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>平台</th><th>标题与内容</th></tr></thead>
            <tbody>
              <tr v-for="c in copywritings" :key="c.id">
                <td><span class="badge badge-blue">{{ c.platform }}</span></td>
                <td><strong>{{ c.title }}</strong><div class="field-hint">{{ c.content }}</div></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'prizes'" class="stack">
      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">奖品库与库存</div>
          <div class="row">
            <input v-model="prizeForm.name" class="input" style="flex: 1" placeholder="奖品名称，如：美式免单券" />
            <input v-model.number="prizeForm.total_stock" type="number" class="input mono" style="width: 90px" />
            <button class="btn btn-primary btn-sm" @click="createPrize">添加奖品</button>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>奖品</th><th>剩余 / 总库存</th><th>领取条件</th></tr></thead>
              <tbody>
                <tr v-for="p in prizes" :key="p.id">
                  <td><strong>{{ p.name }}</strong></td>
                  <td class="mono">{{ p.remaining_stock }} / {{ p.total_stock }}</td>
                  <td>{{ p.claim_rules || '到店出示中奖码' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>

        <div class="card stack">
          <div class="card-title">碰一碰抽奖活动配置（供新商家启用顾客端抽奖）</div>
          <div class="row">
            <input v-model="lotteryForm.title" class="input" style="flex: 1" placeholder="抽奖活动名，如：到店碰一碰赢好礼" />
            <input v-model.number="lotteryForm.win_rate_pct" type="number" min="1" max="100" class="input mono" style="width: 90px" placeholder="中奖率%" />
            <button class="btn btn-primary btn-sm" @click="createLottery">创建抽奖活动</button>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>活动名称</th><th>中奖概率</th><th>状态</th></tr></thead>
              <tbody>
                <tr v-for="lt in lotteries" :key="lt.id">
                  <td><strong>{{ lt.title }}</strong></td>
                  <td class="mono">{{ lt.win_rate_pct ?? 80 }}%</td>
                  <td><span class="badge badge-green">{{ lt.enabled === false ? '已停用' : '进行中' }}</span></td>
                </tr>
                <tr v-if="!lotteries.length"><td colspan="3" class="empty-state">暂无抽奖活动，请先添加奖品再创建活动</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">顾客领奖核销记录（防重复发放）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>中奖码</th><th>奖品</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="cl in prizeClaims" :key="cl.id">
                <td class="mono">{{ cl.claim_code }}</td>
                <td>{{ cl.prize_name }}</td>
                <td><span class="badge" :class="cl.verified ? 'badge-green' : 'badge-amber'">{{ cl.verified ? '已核销' : '待领取' }}</span></td>
                <td><button v-if="!cl.verified" class="btn btn-sm btn-primary" @click="verifyPrize(cl.id)">核销发奖</button></td>
              </tr>
              <tr v-if="!prizeClaims.length"><td colspan="4" class="empty-state">暂无中奖记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <div v-if="tab === 'tools'" class="card stack">
      <div class="card-title">
        <span>门店碰一碰营销工具配置（访客 WiFi、团购与自定义链接）</span>
        <button class="btn btn-primary btn-sm" @click="saveTools">保存工具配置</button>
      </div>
      <div class="form-grid">
        <div class="form-field"><label>访客 WiFi 名称（勿填办公网）</label><input v-model="tools.wifi_ssid" class="input" /></div>
        <div class="form-field"><label>加密方式</label><select v-model="tools.wifi_auth" class="select"><option value="WPA2">WPA/WPA2</option><option value="OPEN">开放网络</option></select></div>
        <div class="form-field"><label>推荐团购跳转地址</label><input v-model="tools.group_buy_url" class="input mono" /></div>
        <div class="form-field"><label>自定义预约/点餐链接</label><input v-model="tools.custom_url" class="input mono" /></div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'tags' | 'copies' | 'prizes' | 'tools'>('tags')
const overview = ref<any>(null)
const tags = ref<any[]>([])
const copywritings = ref<any[]>([])
const prizes = ref<any[]>([])
const lotteries = ref<any[]>([])
const shareRecords = ref<any[]>([])
const prizeClaims = ref<any[]>([])
const tools = reactive<any>({ wifi_ssid: '', wifi_auth: 'WPA2', group_buy_url: '', custom_url: '' })

const tagForm = reactive({ tag_code: '', store_name: '', location_label: '' })
const copyForm = reactive({ platform: 'xiaohongshu', title: '', content: '' })
const prizeForm = reactive({ name: '', total_stock: 50, claim_rules: '限本店当月有效' })
const lotteryForm = reactive({ title: '', win_rate_pct: 80 })

async function createTag() {
  if (!tagForm.tag_code.trim()) return
  await api.post('/api/v1/merchant/nfc/tags', tagForm)
  pushToast('桌牌绑定成功', 'success')
  tagForm.tag_code = ''
  await loadAll()
}

async function unbindTag(id: number) {
  await api.delete(`/api/v1/merchant/nfc/tags/${id}`)
  pushToast('桌牌已解除绑定，旧入口已停用', 'success')
  await loadAll()
}

async function createCopy() {
  if (!copyForm.title.trim()) return
  await api.post('/api/v1/merchant/nfc/copywritings', copyForm)
  pushToast('平台文案已保存', 'success')
  copyForm.title = ''
  copyForm.content = ''
  await loadAll()
}

async function createPrize() {
  if (!prizeForm.name.trim()) return
  await api.post('/api/v1/merchant/nfc/prizes', prizeForm)
  pushToast('奖品已入库', 'success')
  prizeForm.name = ''
  await loadAll()
}

async function createLottery() {
  if (!lotteryForm.title.trim()) return pushToast('请填写抽奖活动名称', 'warn')
  try {
    await api.post('/api/v1/merchant/nfc/lotteries', {
      title: lotteryForm.title.trim(),
      win_rate_pct: Number(lotteryForm.win_rate_pct || 80),
      prize_ids: prizes.value.map((p) => p.id),
      enabled: true,
    })
    pushToast('抽奖活动已创建并启用', 'success')
    lotteryForm.title = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '创建抽奖活动失败', 'error') }
}

async function verifyPrize(id: number) {
  await api.post(`/api/v1/merchant/nfc/prize-claims/${id}/verify`)
  pushToast('奖品核销发放成功', 'success')
  await loadAll()
}

async function saveTools() {
  await api.put('/api/v1/merchant/nfc/tools', tools)
  pushToast('门店营销工具配置已保存', 'success')
}

async function loadAll() {
  try {
    const [ov, tg, cp, pz, lt, sr, pc, tl] = await Promise.all([
      api.get('/api/v1/merchant/nfc/overview'),
      api.get('/api/v1/merchant/nfc/tags'),
      api.get('/api/v1/merchant/nfc/copywritings'),
      api.get('/api/v1/merchant/nfc/prizes'),
      api.get('/api/v1/merchant/nfc/lotteries').catch(() => []),
      api.get('/api/v1/merchant/nfc/share-records'),
      api.get('/api/v1/merchant/nfc/prize-claims'),
      api.get('/api/v1/merchant/nfc/tools'),
    ])
    overview.value = ov
    tags.value = Array.isArray(tg) ? tg : tg?.items || []
    copywritings.value = Array.isArray(cp) ? cp : cp?.items || []
    prizes.value = Array.isArray(pz) ? pz : pz?.items || []
    lotteries.value = Array.isArray(lt) ? lt : lt?.items || []
    shareRecords.value = Array.isArray(sr) ? sr : sr?.items || []
    prizeClaims.value = Array.isArray(pc) ? pc : pc?.items || []
    Object.assign(tools, tl || {})
  } catch (e: any) {
    pushToast(e.message || '加载 NFC 碰一碰失败', 'error')
  }
}

onMounted(loadAll)
</script>
