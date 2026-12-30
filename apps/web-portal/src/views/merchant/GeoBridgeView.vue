<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>GEO 优化系统（已有系统复用入口）</h2>
        <div class="page-subtitle">按立项决策：一期保留原 GEO 系统独立运行与账单，此处预留企业身份映射与单点跳转位，三期做深度数据同步</div>
      </div>
    </div>
    <div class="card">
      <div class="alert alert-info">
        当前商户已获授 <strong>GEO 优化系统（app_code: geo）</strong> 菜单入口。接入原系统前需核对：企业 ID 隔离、套餐到期策略、单边扣费防重以及城市分站覆盖度。
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>原 GEO 系统访问地址（预留配置）</label>
          <input v-model="geoUrl" class="input mono" placeholder="https://geo.your-domain.com" />
        </div>
        <div class="form-field">
          <label>绑定企业标识</label>
          <input v-model="corpId" class="input mono" placeholder="待对接原系统企业 ID" />
        </div>
      </div>
      <div class="row" style="margin-top: 14px">
        <button class="btn btn-primary" @click="openGeo">前往原 GEO 系统</button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { pushToast } from '@/store/session'

const geoUrl = ref('https://geo.example.local')
const corpId = ref('CORP_DEMO_001')

function openGeo() {
  pushToast(`已核对企业标识 ${corpId.value}，待三期配置正式原 GEO 地址与 SSO 后即可单点直达`, 'info')
}
</script>
