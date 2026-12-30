<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>应用中心与平台底价管理</h2>
        <div class="page-subtitle">严格遵守“授权与收费分开”：15 项应用中爆店码与 CRM 仅展示说明，其余按模型与规格核定底价，未定价规格拦截放行</div>
      </div>
      <div class="row">
        <button class="btn" :class="{ 'btn-soft': tab === 'apps' }" @click="tab = 'apps'">15 项应用配置</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'specs' }" @click="tab = 'specs'">计费规格与底价</button>
        <button class="btn" :class="{ 'btn-soft': tab === 'logs' }" @click="tab = 'logs'">定价变更记录</button>
      </div>
    </div>

    <div v-if="tab === 'apps'" class="grid-3">
      <div v-for="app in apps" :key="app.app_code" class="card">
        <div class="card-title">
          <span>{{ app.display_name }}</span>
          <span class="badge" :class="app.billable ? 'badge-red' : 'badge-gray'">
            {{ app.billable ? '可定价' : '仅说明 · 仍需授权' }}
          </span>
        </div>
        <div class="field-hint mono" style="margin-bottom: 8px">code: {{ app.app_code }}</div>
        <p style="margin: 0 0 10px; font-size: 13px; color: var(--text-secondary)">{{ app.description }}</p>
        <div class="row">
          <span class="badge badge-blue">{{ app.phase || '一期/规划' }}</span>
          <span v-if="app.service_note" class="field-hint">{{ app.service_note }}</span>
        </div>
      </div>
    </div>

    <div v-if="tab === 'specs'" class="card">
      <div class="toolbar">
        <select v-model="filterApp" class="select" style="width: 200px">
          <option value="">全部应用</option>
          <option value="matrix">短视频矩阵</option>
          <option value="live">实景无人直播</option>
        </select>
        <div class="spacer"></div>
        <button class="btn btn-primary" @click="saveSpecs">保存算力底价</button>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>应用</th>
              <th>服务类型</th>
              <th>模型 / 规格</th>
              <th>计费单位</th>
              <th>参考图上限</th>
              <th>状态</th>
              <th>平台底价（算力）</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="s in filteredSpecs" :key="s.id">
              <td>{{ s.app_code }}</td>
              <td>{{ s.service_type }}</td>
              <td>
                <strong>{{ s.spec_label }}</strong>
                <div class="field-hint mono">{{ s.model_code }} · {{ s.spec_key }}</div>
              </td>
              <td><span class="badge badge-blue">{{ unitLabel(s.billing_unit) }}</span></td>
              <td class="mono">{{ s.max_ref_images ?? 0 }}</td>
              <td>
                <span class="badge" :class="s.base_price_points ? 'badge-green' : 'badge-amber'">
                  {{ s.base_price_points ? '已定价' : '未定价（拦截）' }}
                </span>
              </td>
              <td style="width: 160px">
                <input v-model="s.base_price_points" class="input mono" placeholder="留空表示未定价" />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="tab === 'logs'" class="card">
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>时间</th>
              <th>操作人</th>
              <th>项目 / 规格</th>
              <th>变更前</th>
              <th>变更后</th>
              <th>备注</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="l in logs" :key="l.id">
              <td class="mono">{{ String(l.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td>{{ l.operator_name || l.operator_username || '-' }}</td>
              <td>{{ l.app_code }} · {{ l.spec_key || l.target_key }}</td>
              <td class="mono">{{ l.old_value ?? '-' }}</td>
              <td class="mono">{{ l.new_value ?? '-' }}</td>
              <td>{{ l.remark || '-' }}</td>
            </tr>
            <tr v-if="!logs.length">
              <td colspan="6" class="empty-state">暂无变更记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/store/session'

const tab = ref<'apps' | 'specs' | 'logs'>('specs')
const apps = ref<any[]>([])
const specs = ref<any[]>([])
const logs = ref<any[]>([])
const filterApp = ref('')

const filteredSpecs = computed(() =>
  filterApp.value ? specs.value.filter((s) => s.app_code === filterApp.value) : specs.value,
)

function unitLabel(u: string) {
  const m: Record<string, string> = { call: '按次', second: '按秒', image: '按张', item: '按条' }
  return m[u] || u
}

async function loadAll() {
  const [aRes, sRes, lRes] = await Promise.all([
    api.get('/api/v1/admin/apps'),
    api.get('/api/v1/admin/pricing/specs'),
    api.get('/api/v1/admin/pricing/logs'),
  ])
  apps.value = Array.isArray(aRes) ? aRes : aRes?.items || []
  specs.value = (Array.isArray(sRes) ? sRes : sRes?.items || []).map((x: any) => ({ ...x }))
  logs.value = Array.isArray(lRes) ? lRes : lRes?.items || []
}

async function saveSpecs() {
  try {
    await api.put('/api/v1/admin/pricing/specs/batch', {
      items: specs.value.map((s) => ({
        id: s.id,
        base_price_points: s.base_price_points === '' ? null : s.base_price_points,
      })),
    })
    pushToast('平台算力底价已保存并记入变更记录', 'success')
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存底价失败', 'error')
  }
}

onMounted(loadAll)
</script>
