<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>贴牌代理专属 · 品牌定制与接口来源</h2>
        <div class="page-subtitle">配置独立域名与登录页外观，按项目切换“平台接口”或“自有百炼接口”（自有百炼成功任务单独返还，公共 ICE 剪辑另算）</div>
      </div>
    </div>

    <div class="card">
      <div class="card-title">
        <span>站点身份与登录页品牌设置</span>
        <button class="btn btn-primary btn-sm" @click="saveBrand">保存品牌设置</button>
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>独立域名（专属入口）</label>
          <input v-model="brand.domain" class="input mono" placeholder="如：brand.demo.local" />
        </div>
        <div class="form-field">
          <label>对外品牌名称</label>
          <input v-model="brand.brand_name" class="input" />
        </div>
        <div class="form-field">
          <label>登录页标题</label>
          <input v-model="brand.login_title" class="input" />
        </div>
        <div class="form-field">
          <label>ICP 备案信息</label>
          <input v-model="brand.icp_no" class="input" />
        </div>
        <div class="form-field">
          <label>品牌 Logo URL</label>
          <input v-model="brand.brand_logo_url" class="input" />
        </div>
        <div class="form-field">
          <label>背景透明度（0 ~ 1）</label>
          <input v-model.number="brand.bg_opacity" type="number" step="0.05" min="0" max="1" class="input mono" />
        </div>
      </div>
    </div>

    <div class="card">
      <div class="card-title">按项目选择接口来源（总后台接口 vs 贴牌自有百炼）</div>
      <div class="alert alert-info">
        所有服务密钥在保存后将脱敏显示（留空保存不覆盖已存凭据）。公共 ICE 剪辑与北京私有 OSS 依赖状态分开核查，自有百炼返还规则不套用于平台公共剪辑服务。
      </div>
      <div class="stack">
        <div v-for="cfg in projectConfigs" :key="cfg.app_code" class="card" style="background: var(--bg-subtle)">
          <div class="card-title">
            <span>{{ cfg.app_name || cfg.app_code }}</span>
            <span class="badge" :class="cfg.service_source === 'oem_own' ? 'badge-red' : 'badge-blue'">
              {{ cfg.service_source === 'oem_own' ? '自有百炼接口' : '总后台平台接口' }}
            </span>
          </div>
          <div class="form-grid">
            <div class="form-field">
              <label>接口来源</label>
              <select v-model="cfg.service_source" class="select">
                <option value="platform">总后台平台接口</option>
                <option value="oem_own">贴牌自有百炼接口</option>
              </select>
            </div>
            <div class="form-field">
              <label>百炼地域</label>
              <input v-model="cfg.bailian_region" class="input mono" placeholder="cn-beijing" />
            </div>
            <div class="form-field">
              <label>业务空间 ID（X-DashScope-WorkSpace）</label>
              <input v-model="cfg.bailian_workspace_id" class="input mono" placeholder="可选" />
            </div>
            <div class="form-field">
              <label>自有百炼 API Key（留空保持不变，当前：{{ cfg.bailian_api_key_masked || '未配置' }}）</label>
              <input v-model="cfg.bailian_api_key" type="password" class="input mono" placeholder="sk-xxxx" />
            </div>
          </div>
          <div class="row" style="margin-top: 10px">
            <span class="field-hint">公共剪辑服务：{{ cfg.ice_status || '已就绪（本地 FFmpeg / ICE 适配）' }} · 北京私有 OSS：{{ cfg.oss_status || '独立核算' }}</span>
            <div class="spacer"></div>
            <button class="btn btn-primary btn-sm" @click="saveProjectConfig(cfg)">保存该项目配置</button>
          </div>
        </div>
      </div>
    </div>

    <div class="card">
      <div class="card-title">
        <span>贴牌 GEO 优化系统桥接配置（独立服务或共用平台引擎）</span>
        <button class="btn btn-primary btn-sm" @click="saveGeoBridge">保存 GEO 桥接</button>
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>GEO 服务地址</label>
          <input v-model="geoBridge.server_url" class="input mono" placeholder="http://127.0.0.1:8200" />
        </div>
        <div class="form-field">
          <label>运行模式</label>
          <select v-model="geoBridge.mode" class="select">
            <option value="embedded_live">在线无缝内嵌</option>
            <option value="builtin_demo">离线聚合演示</option>
          </select>
        </div>
        <div class="form-field">
          <label>桥接密钥（留空不变，当前：{{ geoBridge.bridge_secret_masked || '继承平台' }}）</label>
          <input v-model="geoBridge.bridge_secret" type="password" class="input mono" placeholder="选填" />
        </div>
        <div class="form-field">
          <label>租户前缀</label>
          <input v-model="geoBridge.tenant_prefix" class="input mono" placeholder="oem_geo_" />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const brand = reactive<any>({
  domain: '',
  brand_name: '',
  login_title: '',
  icp_no: '',
  brand_logo_url: '',
  login_logo_url: '',
  favicon_url: '',
  login_banner_url: '',
  login_bg_url: '',
  bg_opacity: 0.15,
})

const projectConfigs = ref<any[]>([])
const geoBridge = reactive<any>({
  server_url: 'http://127.0.0.1:8200',
  mode: 'embedded_live',
  bridge_secret: '',
  bridge_secret_masked: '',
  tenant_prefix: 'oem_geo_',
})

async function loadAll() {
  try {
    const [b, cfgs] = await Promise.all([
      api.get('/api/v1/agent/oem/brand'),
      api.get('/api/v1/agent/oem/project-configs'),
    ])
    Object.assign(brand, b || {})
    projectConfigs.value = (Array.isArray(cfgs) ? cfgs : cfgs?.items || []).map((c: any) => ({
      ...c,
      bailian_api_key: '',
    }))
    try {
      const g = await api.get('/api/v1/agent/oem/geo-bridge/config')
      Object.assign(geoBridge, g || {}, { bridge_secret: '' })
    } catch {
      // ignore before pkg4 backend
    }
  } catch (e: any) {
    pushToast(e.message || '加载贴牌设置失败', 'error')
  }
}

async function saveGeoBridge() {
  try {
    await api.put('/api/v1/agent/oem/geo-bridge/config', {
      server_url: geoBridge.server_url,
      mode: geoBridge.mode,
      tenant_prefix: geoBridge.tenant_prefix,
      bridge_secret: geoBridge.bridge_secret || undefined,
    })
    pushToast('贴牌 GEO 桥接配置已保存', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存 GEO 桥接失败', 'error')
  }
}

async function saveBrand() {
  try {
    await api.put('/api/v1/agent/oem/brand', brand)
    pushToast('品牌与专属域名设置已保存', 'success')
  } catch (e: any) {
    pushToast(e.message || '保存品牌设置失败', 'error')
  }
}

async function saveProjectConfig(cfg: any) {
  try {
    await api.put(`/api/v1/agent/oem/project-configs/${cfg.app_code}`, {
      service_source: cfg.service_source,
      bailian_region: cfg.bailian_region,
      bailian_workspace_id: cfg.bailian_workspace_id,
      bailian_api_key: cfg.bailian_api_key || undefined,
    })
    pushToast(`${cfg.app_code} 接口配置已保存并记入变更记录`, 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存项目配置失败', 'error')
  }
}

onMounted(loadAll)
</script>
