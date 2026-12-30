<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>客户经营与开户管理</h2>
        <div class="page-subtitle">开户前可按账号或手机号查重；仅可转授自身获批应用，且受客户名额、代理总空间与单客上限约束</div>
      </div>
      <button class="btn btn-primary" @click="openCreate">新增终端客户</button>
    </div>

    <div class="card">
      <div class="toolbar">
        <input v-model="keyword" class="input" style="width: 260px" placeholder="按登录账号或手机号查重检索" @keyup.enter="loadMerchants" />
        <select v-model="filterMode" class="select" style="width: 170px" @change="loadMerchants">
          <option value="all">全部客户</option>
          <option value="expiring">7 天内到期</option>
          <option value="low_credit">算力不足</option>
        </select>
        <button class="btn" @click="loadMerchants">查询</button>
        <button class="btn" @click="resetFilter">重置</button>
      </div>

      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>商家名称 / 账号</th>
              <th>联系手机</th>
              <th>算力余额</th>
              <th>素材空间</th>
              <th>服务到期日</th>
              <th>已授应用</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in merchants" :key="m.id">
              <td>
                <strong>{{ m.name }}</strong>
                <div class="field-hint mono">{{ m.username }}</div>
              </td>
              <td class="mono">{{ m.phone || '-' }}</td>
              <td class="mono"><strong>{{ m.credit_balance }}</strong></td>
              <td class="mono">{{ ((m.storage_used_bytes || 0) / 1048576).toFixed(1) }} / {{ m.storage_limit_mb }} MB</td>
              <td class="mono">{{ String(m.expires_at || '').slice(0, 10) }}</td>
              <td>
                <div class="row">
                  <span v-for="c in m.authorized_app_codes || []" :key="c" class="badge badge-gray">{{ c }}</span>
                </div>
              </td>
              <td>
                <div class="row">
                  <button class="btn btn-sm" @click="openAdjust(m)">划拨 / 收回算力</button>
                  <button class="btn btn-sm" @click="openEdit(m)">续期 / 改权</button>
                  <button class="btn btn-sm btn-soft" @click="impersonate(m)">一键登录</button>
                </div>
              </td>
            </tr>
            <tr v-if="!merchants.length">
              <td colspan="7" class="empty-state">暂无符合条件的客户</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showForm" class="modal-mask" @click.self="showForm = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3>{{ editingId ? '编辑客户与续期' : '新增终端客户' }}</h3>
          <button class="btn btn-sm" @click="showForm = false">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>商家名称</label>
            <input v-model="form.name" class="input" placeholder="如：星辰烘焙店" />
          </div>
          <div class="form-field" v-if="!editingId">
            <label>登录账号</label>
            <input v-model="form.username" class="input" />
          </div>
          <div class="form-field" v-if="!editingId">
            <label>初始密码</label>
            <input v-model="form.password" type="password" class="input" />
          </div>
          <div class="form-field">
            <label>联系手机</label>
            <input v-model="form.phone" class="input" />
          </div>
          <div class="form-field">
            <label>分配空间（MB，受单客上限约束）</label>
            <input v-model.number="form.storage_limit_mb" type="number" class="input" />
          </div>
          <div class="form-field">
            <label>服务到期日</label>
            <input v-model="form.expires_at" type="date" class="input" />
          </div>
          <div class="form-field full">
            <label>授权应用（仅可选本代理已获批应用）</label>
            <div class="row">
              <label v-for="code in allowedApps" :key="code" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="code" v-model="form.authorized_app_codes" />
                {{ code }}
              </label>
            </div>
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showForm = false">取消</button>
          <button class="btn btn-primary" @click="saveMerchant">{{ editingId ? '保存修改' : '创建客户' }}</button>
        </div>
      </div>
    </div>

    <div v-if="adjustTarget" class="modal-mask" @click.self="adjustTarget = null">
      <div class="modal-box" style="max-width: 480px">
        <div class="modal-header">
          <h3>划拨或收回算力 · {{ adjustTarget.name }}</h3>
          <button class="btn btn-sm" @click="adjustTarget = null">关闭</button>
        </div>
        <div class="stack">
          <div class="alert alert-info">
            代理可分配余额：<strong class="mono">{{ agentBalance }}</strong> 点 ｜ 客户当前余额：<strong class="mono">{{ adjustTarget.credit_balance }}</strong> 点
          </div>
          <div class="form-field">
            <label>变动量（增加填正数，收回填负数，至多保留两位小数）</label>
            <input v-model="adjustDelta" class="input mono" placeholder="如 300.00 或 -50.00" />
          </div>
          <div class="form-field">
            <label>调整原因（必填，写入双方流水）</label>
            <input v-model="adjustReason" class="input" placeholder="如：门店补购算力 / 纠正误划" />
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="adjustTarget = null">取消</button>
          <button class="btn btn-primary" :disabled="adjustSubmitting" @click="submitAdjust">
            {{ adjustSubmitting ? '提交中...' : '确认调整' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, startImpersonate } from '@/store/session'

const router = useRouter()
const merchants = ref<any[]>([])
const allowedApps = ref<string[]>([])
const agentBalance = ref('0.00')
const keyword = ref('')
const filterMode = ref('all')

const showForm = ref(false)
const editingId = ref<number | null>(null)
const form = reactive<any>({
  name: '',
  username: '',
  password: '',
  phone: '',
  storage_limit_mb: 1024,
  expires_at: '2027-06-30',
  authorized_app_codes: [],
})

const adjustTarget = ref<any>(null)
const adjustDelta = ref('300.00')
const adjustReason = ref('客户补购算力')
const adjustSubmitting = ref(false)
const adjustIdemKey = ref('')

async function loadOverview() {
  const ov = await api.get('/api/v1/agent/overview')
  allowedApps.value = ov.allowed_app_codes || []
  agentBalance.value = ov.credit_balance || '0.00'
}

async function loadMerchants() {
  try {
    const res = await api.get('/api/v1/agent/merchants', {
      keyword: keyword.value.trim(),
      filter: filterMode.value === 'all' ? '' : filterMode.value,
    })
    merchants.value = Array.isArray(res) ? res : res?.items || []
  } catch (e: any) {
    pushToast(e.message || '加载客户列表失败', 'error')
  }
}

function resetFilter() {
  keyword.value = ''
  filterMode.value = 'all'
  loadMerchants()
}

function openCreate() {
  editingId.value = null
  Object.assign(form, {
    name: '',
    username: '',
    password: '',
    phone: '',
    storage_limit_mb: 1024,
    expires_at: '2027-06-30',
    authorized_app_codes: allowedApps.value.slice(0, 2),
  })
  showForm.value = true
}

function openEdit(m: any) {
  editingId.value = m.id
  Object.assign(form, {
    name: m.name,
    username: '',
    password: '',
    phone: m.phone || '',
    storage_limit_mb: m.storage_limit_mb,
    expires_at: String(m.expires_at || '2027-06-30').slice(0, 10),
    authorized_app_codes: [...(m.authorized_app_codes || [])],
  })
  showForm.value = true
}

async function saveMerchant() {
  try {
    const expires = form.expires_at ? `${form.expires_at}T23:59:59+08:00` : null
    if (editingId.value) {
      await api.patch(`/api/v1/agent/merchants/${editingId.value}`, {
        name: form.name,
        phone: form.phone,
        storage_limit_mb: form.storage_limit_mb,
        expires_at: expires,
        authorized_app_codes: form.authorized_app_codes,
      })
      pushToast('客户资料与续期已保存', 'success')
    } else {
      await api.post('/api/v1/agent/merchants', { ...form, expires_at: expires })
      pushToast('新客户开户成功', 'success')
    }
    showForm.value = false
    await Promise.all([loadOverview(), loadMerchants()])
  } catch (e: any) {
    pushToast(e.message || '保存失败', 'error')
  }
}

function openAdjust(m: any) {
  adjustTarget.value = m
  adjustDelta.value = '300.00'
  adjustReason.value = '客户补购算力'
  adjustIdemKey.value = makeIdempotencyKey('agent_m_adj')
}

async function submitAdjust() {
  if (!adjustTarget.value || adjustSubmitting.value) return
  adjustSubmitting.value = true
  try {
    await api.post(
      `/api/v1/agent/merchants/${adjustTarget.value.id}/credits/adjust`,
      { delta_points: adjustDelta.value, reason: adjustReason.value },
      { idempotencyKey: adjustIdemKey.value },
    )
    pushToast('算力划拨/收回已原子入账双方流水', 'success')
    adjustTarget.value = null
    await Promise.all([loadOverview(), loadMerchants()])
  } catch (e: any) {
    pushToast(e.message || '调整失败', 'error')
  } finally {
    adjustSubmitting.value = false
  }
}

async function impersonate(m: any) {
  try {
    await startImpersonate('merchant', m.id, '代理经客户授权协助排查问题')
    router.push('/merchant/workspace')
  } catch (e: any) {
    pushToast(e.message || '一键代查失败', 'error')
  }
}

onMounted(async () => {
  await loadOverview()
  await loadMerchants()
})
</script>
