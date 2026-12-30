<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>终端客户管理（直属 / 代理归属）</h2>
        <div class="page-subtitle">维护商家归属、并发登录策略、有效期、素材空间、应用授权与算力余额</div>
      </div>
      <button class="btn btn-primary" @click="openCreate">新增终端客户</button>
    </div>

    <div class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>商家名称 / 账号</th>
              <th>归属路径</th>
              <th>可用算力</th>
              <th>素材空间</th>
              <th>有效期</th>
              <th>已授权应用</th>
              <th>登录策略</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in merchants" :key="m.id">
              <td>
                <strong>{{ m.name }}</strong>
                <div class="field-hint mono">{{ m.username }} · {{ m.phone || '-' }}</div>
              </td>
              <td>
                <span class="badge" :class="m.owner_type === 'direct' ? 'badge-green' : m.owner_type === 'oem_agent' ? 'badge-red' : 'badge-blue'">
                  {{ ownerLabel(m.owner_type) }}
                </span>
              </td>
              <td class="mono"><strong>{{ m.credit_balance }}</strong></td>
              <td class="mono">{{ ((m.storage_used_bytes || 0) / 1048576).toFixed(1) }} / {{ m.storage_limit_mb }} MB</td>
              <td class="mono">{{ String(m.expires_at || '').slice(0, 10) || '长期' }}</td>
              <td>
                <div class="row">
                  <span v-for="c in m.authorized_app_codes || []" :key="c" class="badge badge-gray">{{ c }}</span>
                </div>
              </td>
              <td>
                <span class="badge" :class="m.status === 'active' ? 'badge-green' : 'badge-gray'">{{ m.status === 'active' ? '启用' : '停用' }}</span>
                <div class="field-hint">{{ m.allow_multi_login ? '允许多人并发' : '单端登录' }}</div>
              </td>
              <td>
                <div class="row">
                  <button class="btn btn-sm" @click="openAdjust(m)">调算力</button>
                  <button class="btn btn-sm" @click="openEdit(m)">授权/编辑</button>
                  <button class="btn btn-sm btn-soft" @click="impersonate(m)">一键登录</button>
                </div>
              </td>
            </tr>
            <tr v-if="!merchants.length">
              <td colspan="8" class="empty-state">暂无商家记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showForm" class="modal-mask" @click.self="showForm = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3>{{ editingId ? '编辑终端客户' : '新增终端客户' }}</h3>
          <button class="btn btn-sm" @click="showForm = false">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>商家名称</label>
            <input v-model="form.name" class="input" />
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
            <label>手机号</label>
            <input v-model="form.phone" class="input" />
          </div>
          <div class="form-field">
            <label>客户归属</label>
            <select v-model="form.owner_type" class="select">
              <option value="direct">平台直属</option>
              <option value="normal_agent">普通代理下属</option>
              <option value="oem_agent">贴牌代理下属</option>
            </select>
          </div>
          <div class="form-field" v-if="form.owner_type !== 'direct'">
            <label>所属代理</label>
            <select v-model.number="form.agent_id" class="select">
              <option v-for="a in filteredAgents" :key="a.id" :value="a.id">{{ a.name }} ({{ a.username }})</option>
            </select>
          </div>
          <div class="form-field">
            <label>素材空间上限（MB）</label>
            <input v-model.number="form.storage_limit_mb" type="number" class="input" />
          </div>
          <div class="form-field">
            <label>服务到期日</label>
            <input v-model="form.expires_at" type="date" class="input" />
          </div>
          <div class="form-field">
            <label>账号状态</label>
            <select v-model="form.status" class="select">
              <option value="active">启用</option>
              <option value="disabled">停用</option>
            </select>
          </div>
          <div class="form-field">
            <label style="display:flex;align-items:center;gap:6px;margin-top:22px">
              <input type="checkbox" v-model="form.allow_multi_login" /> 允许多人同时登录
            </label>
          </div>
          <div class="form-field full">
            <label>开通应用授权</label>
            <div class="row">
              <label v-for="app in allApps" :key="app.app_code" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="app.app_code" v-model="form.authorized_app_codes" />
                {{ app.display_name }}
              </label>
            </div>
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showForm = false">取消</button>
          <button class="btn btn-primary" @click="saveMerchant">保存</button>
        </div>
      </div>
    </div>

    <div v-if="adjustTarget" class="modal-mask" @click.self="adjustTarget = null">
      <div class="modal-box" style="max-width: 460px">
        <div class="modal-header">
          <h3>调整客户算力 · {{ adjustTarget.name }}</h3>
          <button class="btn btn-sm" @click="adjustTarget = null">关闭</button>
        </div>
        <div class="stack">
          <div class="alert alert-info">当前算力余额：<strong class="mono">{{ adjustTarget.credit_balance }}</strong> 点</div>
          <div class="form-field">
            <label>变动额（正加负减，至多两位小数）</label>
            <input v-model="adjustDelta" class="input mono" />
          </div>
          <div class="form-field">
            <label>原因</label>
            <input v-model="adjustReason" class="input" />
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
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, startImpersonate } from '@/store/session'

const router = useRouter()
const merchants = ref<any[]>([])
const agents = ref<any[]>([])
const allApps = ref<any[]>([])
const showForm = ref(false)
const editingId = ref<number | null>(null)
const form = reactive<any>({
  name: '',
  username: '',
  password: '',
  phone: '',
  owner_type: 'direct',
  agent_id: null,
  status: 'active',
  allow_multi_login: true,
  storage_limit_mb: 2048,
  expires_at: '2027-12-31',
  authorized_app_codes: ['matrix', 'live'],
})

const adjustTarget = ref<any>(null)
const adjustDelta = ref('500.00')
const adjustReason = ref('直属客户补购算力')
const adjustSubmitting = ref(false)
const adjustIdemKey = ref('')

const filteredAgents = computed(() =>
  agents.value.filter((a) => (form.owner_type === 'oem_agent' ? a.agent_type === 'oem' : a.agent_type === 'normal')),
)

function ownerLabel(t: string) {
  if (t === 'direct') return '平台直属'
  if (t === 'oem_agent') return '贴牌代理'
  return '普通代理'
}

async function loadData() {
  const [mRes, aRes, appRes] = await Promise.all([
    api.get('/api/v1/admin/merchants'),
    api.get('/api/v1/admin/agents'),
    api.get('/api/v1/admin/apps'),
  ])
  merchants.value = Array.isArray(mRes) ? mRes : mRes?.items || []
  agents.value = Array.isArray(aRes) ? aRes : aRes?.items || []
  allApps.value = Array.isArray(appRes) ? appRes : appRes?.items || []
}

function openCreate() {
  editingId.value = null
  Object.assign(form, {
    name: '',
    username: '',
    password: '',
    phone: '',
    owner_type: 'direct',
    agent_id: null,
    status: 'active',
    allow_multi_login: true,
    storage_limit_mb: 2048,
    expires_at: '2027-12-31',
    authorized_app_codes: ['matrix', 'live'],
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
    owner_type: m.owner_type,
    agent_id: m.agent_id,
    status: m.status,
    allow_multi_login: Boolean(m.allow_multi_login),
    storage_limit_mb: m.storage_limit_mb,
    expires_at: String(m.expires_at || '2027-12-31').slice(0, 10),
    authorized_app_codes: [...(m.authorized_app_codes || [])],
  })
  showForm.value = true
}

async function saveMerchant() {
  try {
    const expires = form.expires_at ? `${form.expires_at}T23:59:59+08:00` : null
    if (editingId.value) {
      await api.patch(`/api/v1/admin/merchants/${editingId.value}`, {
        name: form.name,
        phone: form.phone,
        owner_type: form.owner_type,
        agent_id: form.owner_type === 'direct' ? null : form.agent_id,
        status: form.status,
        allow_multi_login: form.allow_multi_login,
        storage_limit_mb: form.storage_limit_mb,
        expires_at: expires,
        authorized_app_codes: form.authorized_app_codes,
      })
      pushToast('客户信息与授权已保存', 'success')
    } else {
      await api.post('/api/v1/admin/merchants', { ...form, expires_at: expires })
      pushToast('客户账号创建成功', 'success')
    }
    showForm.value = false
    await loadData()
  } catch (e: any) {
    pushToast(e.message || '保存客户失败', 'error')
  }
}

function openAdjust(m: any) {
  adjustTarget.value = m
  adjustDelta.value = '500.00'
  adjustReason.value = '直属客户购买算力'
  adjustIdemKey.value = makeIdempotencyKey('admin_m_adj')
}

async function submitAdjust() {
  if (!adjustTarget.value || adjustSubmitting.value) return
  adjustSubmitting.value = true
  try {
    await api.post(
      `/api/v1/admin/merchants/${adjustTarget.value.id}/credits/adjust`,
      { delta_points: adjustDelta.value, reason: adjustReason.value },
      { idempotencyKey: adjustIdemKey.value },
    )
    pushToast('客户算力已调整', 'success')
    adjustTarget.value = null
    await loadData()
  } catch (e: any) {
    pushToast(e.message || '调整失败', 'error')
  } finally {
    adjustSubmitting.value = false
  }
}

async function impersonate(m: any) {
  try {
    await startImpersonate('merchant', m.id, '平台客服授权代查商家页面')
    router.push('/merchant/workspace')
  } catch (e: any) {
    pushToast(e.message || '一键代查失败', 'error')
  }
}

onMounted(loadData)
</script>
