<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>代理管理（普通代理 / 贴牌代理）</h2>
        <div class="page-subtitle">配置代理客户数量上限、总空间、单客存储上限、可售项目授权及算力余额</div>
      </div>
      <button class="btn btn-primary" @click="openCreate">新增代理</button>
    </div>

    <div class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>账号 / 名称</th>
              <th>代理类型</th>
              <th>独立品牌 / 域名</th>
              <th>客户名额</th>
              <th>存储配额（总 / 单客）</th>
              <th>可分配算力</th>
              <th>已授应用数</th>
              <th>状态</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in agents" :key="a.id">
              <td>
                <strong>{{ a.name }}</strong>
                <div class="field-hint mono">{{ a.username }} · {{ a.phone || '-' }}</div>
              </td>
              <td>
                <span class="badge" :class="a.agent_type === 'oem' ? 'badge-red' : 'badge-blue'">
                  {{ a.agent_type === 'oem' ? '贴牌代理' : '普通代理' }}
                </span>
              </td>
              <td>
                <div v-if="a.agent_type === 'oem'">
                  {{ a.brand_name || '-' }}
                  <div class="field-hint mono">{{ a.brand_domain || '-' }}</div>
                </div>
                <span v-else class="field-hint">标准平台入口</span>
              </td>
              <td class="mono">{{ a.used_merchants ?? 0 }} / {{ a.max_merchants }}</td>
              <td class="mono">{{ a.total_storage_mb }} MB / 单客 {{ a.max_single_merchant_storage_mb }} MB</td>
              <td class="mono"><strong>{{ a.credit_balance }}</strong></td>
              <td>{{ (a.allowed_app_codes || []).length }} 项</td>
              <td>
                <span class="badge" :class="a.status === 'active' ? 'badge-green' : 'badge-gray'">
                  {{ a.status === 'active' ? '启用' : '停用' }}
                </span>
              </td>
              <td>
                <div class="row">
                  <button class="btn btn-sm" @click="openAdjust(a)">调算力</button>
                  <button class="btn btn-sm" @click="openEdit(a)">编辑配额</button>
                  <button class="btn btn-sm btn-soft" @click="impersonate(a)">一键登录</button>
                </div>
              </td>
            </tr>
            <tr v-if="!agents.length">
              <td colspan="9" class="empty-state">暂无代理记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showForm" class="modal-mask" @click.self="showForm = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3>{{ editingId ? '编辑代理配额与授权' : '新增代理' }}</h3>
          <button class="btn btn-sm" @click="showForm = false">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>代理类型</label>
            <select v-model="form.agent_type" class="select" :disabled="!!editingId">
              <option value="normal">普通代理</option>
              <option value="oem">贴牌代理</option>
            </select>
          </div>
          <div class="form-field">
            <label>代理名称</label>
            <input v-model="form.name" class="input" placeholder="如：晋中增长服务商" />
          </div>
          <div class="form-field" v-if="!editingId">
            <label>登录账号</label>
            <input v-model="form.username" class="input" placeholder="唯一登录账号" />
          </div>
          <div class="form-field" v-if="!editingId">
            <label>初始密码</label>
            <input v-model="form.password" type="password" class="input" placeholder="至少 6 位" />
          </div>
          <div class="form-field">
            <label>联系电话</label>
            <input v-model="form.phone" class="input" />
          </div>
          <div class="form-field">
            <label>账号状态</label>
            <select v-model="form.status" class="select">
              <option value="active">启用</option>
              <option value="disabled">停用</option>
            </select>
          </div>
          <div class="form-field">
            <label>客户数量上限</label>
            <input v-model.number="form.max_merchants" type="number" class="input" min="1" />
          </div>
          <div class="form-field">
            <label>代理总空间（MB）</label>
            <input v-model.number="form.total_storage_mb" type="number" class="input" min="100" />
          </div>
          <div class="form-field">
            <label>单客户存储上限（MB）</label>
            <input v-model.number="form.max_single_merchant_storage_mb" type="number" class="input" min="50" />
          </div>
          <div class="form-field" v-if="form.agent_type === 'oem'">
            <label>贴牌独立域名</label>
            <input v-model="form.brand_domain" class="input" placeholder="如：partner.demo.local" />
          </div>
          <div class="form-field" v-if="form.agent_type === 'oem'">
            <label>对外品牌名称</label>
            <input v-model="form.brand_name" class="input" placeholder="面向客户的展示名称" />
          </div>
          <div class="form-field full">
            <label>可售项目授权（代理仅能转授自己获批的应用）</label>
            <div class="row">
              <label v-for="app in allApps" :key="app.app_code" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="app.app_code" v-model="form.allowed_app_codes" />
                {{ app.display_name }}
              </label>
            </div>
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="showForm = false">取消</button>
          <button class="btn btn-primary" @click="saveAgent">保存</button>
        </div>
      </div>
    </div>

    <div v-if="adjustTarget" class="modal-mask" @click.self="adjustTarget = null">
      <div class="modal-box" style="max-width: 460px">
        <div class="modal-header">
          <h3>调整代理余额 · {{ adjustTarget.name }}</h3>
          <button class="btn btn-sm" @click="adjustTarget = null">关闭</button>
        </div>
        <div class="stack">
          <div class="alert alert-info">当前可分配余额：<strong class="mono">{{ adjustTarget.credit_balance }}</strong> 点</div>
          <div class="form-field">
            <label>变动点数（正数加点，负数扣减，至多两位小数）</label>
            <input v-model="adjustDelta" class="input mono" placeholder="如 5000.00 或 -200.00" />
          </div>
          <div class="form-field">
            <label>调整原因</label>
            <input v-model="adjustReason" class="input" placeholder="填写结算依据或纠错原因" />
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="adjustTarget = null">取消</button>
          <button class="btn btn-primary" :disabled="adjustSubmitting" @click="submitAdjust">
            {{ adjustSubmitting ? '提交中...' : '确认入账' }}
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
const agents = ref<any[]>([])
const allApps = ref<any[]>([])
const showForm = ref(false)
const editingId = ref<number | null>(null)
const form = reactive<any>({
  agent_type: 'normal',
  name: '',
  username: '',
  password: '',
  phone: '',
  status: 'active',
  max_merchants: 50,
  total_storage_mb: 51200,
  max_single_merchant_storage_mb: 10240,
  brand_domain: '',
  brand_name: '',
  allowed_app_codes: ['matrix', 'live'],
})

const adjustTarget = ref<any>(null)
const adjustDelta = ref('1000.00')
const adjustReason = ref('代理采购算力入账')
const adjustSubmitting = ref(false)
const adjustIdemKey = ref('')

async function loadData() {
  const [aRes, appRes] = await Promise.all([api.get('/api/v1/admin/agents'), api.get('/api/v1/admin/apps')])
  agents.value = Array.isArray(aRes) ? aRes : aRes?.items || []
  allApps.value = Array.isArray(appRes) ? appRes : appRes?.items || []
}

function openCreate() {
  editingId.value = null
  Object.assign(form, {
    agent_type: 'normal',
    name: '',
    username: '',
    password: '',
    phone: '',
    status: 'active',
    max_merchants: 50,
    total_storage_mb: 51200,
    max_single_merchant_storage_mb: 10240,
    brand_domain: '',
    brand_name: '',
    allowed_app_codes: ['matrix', 'live'],
  })
  showForm.value = true
}

function openEdit(a: any) {
  editingId.value = a.id
  Object.assign(form, {
    agent_type: a.agent_type,
    name: a.name,
    username: '',
    password: '',
    phone: a.phone || '',
    status: a.status,
    max_merchants: a.max_merchants,
    total_storage_mb: a.total_storage_mb,
    max_single_merchant_storage_mb: a.max_single_merchant_storage_mb,
    brand_domain: a.brand_domain || '',
    brand_name: a.brand_name || '',
    allowed_app_codes: [...(a.allowed_app_codes || [])],
  })
  showForm.value = true
}

async function saveAgent() {
  try {
    if (editingId.value) {
      const patchPayload: any = {
        name: form.name,
        phone: form.phone,
        status: form.status,
        max_merchants: form.max_merchants,
        total_storage_mb: form.total_storage_mb,
        max_single_merchant_storage_mb: form.max_single_merchant_storage_mb,
        allowed_app_codes: form.allowed_app_codes,
      }
      if (form.agent_type === 'oem') {
        patchPayload.brand_domain = form.brand_domain
        patchPayload.brand_name = form.brand_name
      }
      await api.patch(`/api/v1/admin/agents/${editingId.value}`, patchPayload)
      pushToast('代理配置已更新', 'success')
    } else {
      await api.post('/api/v1/admin/agents', form)
      pushToast('代理创建成功', 'success')
    }
    showForm.value = false
    await loadData()
  } catch (e: any) {
    pushToast(e.message || '保存代理失败', 'error')
  }
}

function openAdjust(a: any) {
  adjustTarget.value = a
  adjustDelta.value = '1000.00'
  adjustReason.value = '代理采购算力入账'
  adjustIdemKey.value = makeIdempotencyKey('admin_agent_adj')
}

async function submitAdjust() {
  if (!adjustTarget.value || adjustSubmitting.value) return
  adjustSubmitting.value = true
  try {
    await api.post(
      `/api/v1/admin/agents/${adjustTarget.value.id}/credits/adjust`,
      { delta_points: adjustDelta.value, reason: adjustReason.value },
      { idempotencyKey: adjustIdemKey.value },
    )
    pushToast('代理余额已调整', 'success')
    adjustTarget.value = null
    await loadData()
  } catch (e: any) {
    pushToast(e.message || '调整余额失败', 'error')
  } finally {
    adjustSubmitting.value = false
  }
}

async function impersonate(a: any) {
  try {
    await startImpersonate('agent', a.id, '平台管理员授权代查代理配置')
    router.push('/agent/overview')
  } catch (e: any) {
    pushToast(e.message || '一键代查失败', 'error')
  }
}

onMounted(loadData)
</script>
