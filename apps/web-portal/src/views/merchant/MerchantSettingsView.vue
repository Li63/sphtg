<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>商家配置（高德地图自助密钥、共享门店资料与员工分权）</h2>
        <div class="page-subtitle">每个商家独立申请并填写自己的高德地图双端 Key（安全存储脱敏展示）、配置共享门店卖点与岗位分权</div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card stack">
        <div class="card-title">
          <span>高德 / 腾讯地图服务配置（供「地图获客」与团购 POI 使用）</span>
          <button class="btn btn-primary btn-sm" @click="saveMaps">保存地图配置</button>
        </div>
        <div class="alert alert-info">
          前往高德开放平台（lbs.amap.com）创建应用并添加两个 Key：<strong>① Web端（JS API）</strong>填入下方浏览器端 Key 与安全密钥；<strong>② Web服务</strong>填入服务端查询 Key（用于提取周边商家真实电话）。
        </div>
        <div class="form-grid">
          <div class="form-field full">
            <label>当前启用地图服务商</label>
            <select v-model="maps.provider" class="select">
              <option value="amap">高德地图（推荐，支持真地图圈选与电话提取）</option>
              <option value="tencent">腾讯位置服务</option>
            </select>
          </div>
          <div class="form-field">
            <label>Web端（JS API）Key（当前：{{ maps.browser_key_masked || '未配置' }}）</label>
            <input v-model="maps.browser_key" type="password" class="input mono" placeholder="留空不覆盖已存 Key" />
          </div>
          <div class="form-field">
            <label>Web端安全密钥 securityJsCode（当前：{{ maps.browser_security_code_masked || '未配置' }}）</label>
            <input v-model="maps.browser_security_code" type="password" class="input mono" placeholder="留空不覆盖已存安全密钥" />
          </div>
          <div class="form-field full">
            <label>Web服务（REST API）查询 Key（当前：{{ maps.server_key_masked || '未配置' }}）</label>
            <input v-model="maps.server_key" type="password" class="input mono" placeholder="留空不覆盖已存 Web服务 Key（仅后端调用，绝不下发浏览器）" />
          </div>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">
          <span>共享门店资料（多应用统一引用）</span>
          <button class="btn btn-primary btn-sm" @click="saveProfile">保存门店资料</button>
        </div>
        <div class="form-grid">
          <div class="form-field"><label>门店对外名称</label><input v-model="profile.store_name" class="input" /></div>
          <div class="form-field"><label>统一地址</label><input v-model="profile.address" class="input" /></div>
          <div class="form-field full"><label>已审核核心卖点</label><textarea v-model="profile.selling_points" class="textarea" rows="3"></textarea></div>
        </div>
      </div>
    </div>

    <div class="card stack">
      <div class="card-title">员工岗位与门店范围授权（外包剪辑不可看客户名单，离职一键撤权立即失效）</div>
      <div class="row">
        <input v-model="staffForm.name" class="input" style="width: 150px" placeholder="员工姓名" />
        <input v-model="staffForm.store_scope" class="input" style="width: 160px" placeholder="所属门店范围" />
        <input v-model="staffForm.role_title" class="input" style="width: 150px" placeholder="岗位如：剪辑师/核销员" />
        <button class="btn btn-primary btn-sm" @click="addStaff">添加授权员工</button>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>员工</th><th>门店范围</th><th>岗位</th><th>权限项</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="st in staffList" :key="st.id">
              <td><strong>{{ st.name }}</strong></td>
              <td>{{ st.store_scope }}</td>
              <td><span class="badge badge-blue">{{ st.role_title }}</span></td>
              <td class="field-hint">{{ (st.permissions || []).join('、') }}</td>
              <td><button class="btn btn-sm btn-soft" @click="revokeStaff(st.id)">撤销授权</button></td>
            </tr>
            <tr v-if="!staffList.length"><td colspan="5" class="empty-state">暂无分权员工记录</td></tr>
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

const maps = reactive<any>({
  provider: 'amap',
  browser_key: '',
  browser_security_code: '',
  server_key: '',
  browser_key_masked: '',
  browser_security_code_masked: '',
  server_key_masked: '',
})
const profile = reactive<any>({ store_name: '', address: '', selling_points: '', allowed_apps: ['matrix', 'live', 'group_buy'] })
const staffList = ref<any[]>([])
const staffForm = reactive({ name: '', store_scope: '全部门店', role_title: '外包剪辑', permissions: ['view', 'create'] })

async function saveMaps() {
  try {
    await api.put('/api/v1/merchant/settings/maps', {
      provider: maps.provider,
      browser_key: maps.browser_key || undefined,
      browser_security_code: maps.browser_security_code || undefined,
      server_key: maps.server_key || undefined,
    })
    maps.browser_key = ''
    maps.browser_security_code = ''
    maps.server_key = ''
    pushToast('高德地图双端 Key 与安全密钥已保存（脱敏存储），前往「地图获客」即可使用真地图！', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存地图配置失败', 'error')
  }
}

async function saveProfile() {
  await api.put('/api/v1/merchant/settings/store-profile', profile)
  pushToast('共享门店资料已更新（历史已发布作品不变）', 'success')
}

async function addStaff() {
  if (!staffForm.name.trim()) return
  await api.post('/api/v1/merchant/settings/staff', staffForm)
  pushToast('员工授权已生效', 'success')
  staffForm.name = ''
  await loadAll()
}

async function revokeStaff(id: number) {
  await api.delete(`/api/v1/merchant/settings/staff/${id}`)
  pushToast('已撤销该员工访问权限', 'warn')
  await loadAll()
}

async function loadAll() {
  try {
    const [m, p, s] = await Promise.all([
      api.get('/api/v1/merchant/settings/maps'),
      api.get('/api/v1/merchant/settings/store-profile'),
      api.get('/api/v1/merchant/settings/staff'),
    ])
    Object.assign(maps, m || {}, { browser_key: '', browser_security_code: '', server_key: '' })
    Object.assign(profile, p || {})
    staffList.value = Array.isArray(s) ? s : s?.items || []
  } catch (e: any) { pushToast(e.message || '加载商家配置失败', 'error') }
}

onMounted(loadAll)
</script>
