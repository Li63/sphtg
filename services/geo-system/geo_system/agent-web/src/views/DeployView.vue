<template>
  <div class="page">
    <PageHeader title="独立部署" description="部署到自有服务器与域名，白标和内容数据留在本地；算力与资金仍由平台中心统一计量结算。" eyebrow="PRIVATE DEPLOYMENT" />

    <SectionCard title="最新发布包" description="下载平台签发并校验过的最新节点版本">
      <a-spin :spinning="loading">
      <template v-if="rel.available">
        <a-descriptions :column="1" size="small" bordered class="mb">
          <a-descriptions-item label="版本">{{ rel.version }}</a-descriptions-item>
          <a-descriptions-item label="目标平台">{{ rel.target }}</a-descriptions-item>
          <a-descriptions-item label="大小">{{ fmtSize(rel.size_bytes) }}</a-descriptions-item>
          <a-descriptions-item label="SHA256">
            <span class="mono">{{ rel.sha256 }}</span>
          </a-descriptions-item>
          <a-descriptions-item v-if="rel.changelog" label="更新内容">
            <div class="changelog">{{ rel.changelog }}</div>
          </a-descriptions-item>
        </a-descriptions>
        <a-button type="primary" :href="downloadHref" target="_blank">下载发布包</a-button>
      </template>
      <a-empty v-else description="平台尚未发布可用版本,请联系平台" />
      </a-spin>
    </SectionCard>

    <SectionCard title="部署步骤" description="依次完成环境、站点和节点授权配置">
      <ol class="steps">
        <li>解压发布包到你的服务器目录。</li>
        <li>复制 <code>config.example.yaml</code> 为 <code>config.yaml</code>,填写数据库 / Redis。</li>
        <li>启动后浏览器访问节点地址,按<b>安装向导</b>填写:数据库 → Redis → 站点 → 管理员 →
          <b>节点授权密钥(平台单独发给你的 license)</b>。</li>
        <li>节点内置代理 IP 池管理、系统状态与 AI 测评,均在本地运行;内容数据存于本地。</li>
        <li>在节点后台「中心额度」给你的中心账户充值,节点消费按量从中心额度扣除。</li>
      </ol>
      <a-alert
        type="info"
        show-icon
        message="授权密钥(license)由平台单独签发并转交给你,请在安装向导中填写;中心对接地址已内置,无需配置。"
      />
    </SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { nodeApi, type LatestRelease } from '@/api/node'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'

const loading = ref(false)
const rel = reactive<LatestRelease>({ available: false })

const downloadHref = computed(() => (rel.version ? nodeApi.downloadUrl(rel.version) : '#'))

function fmtSize(n?: number): string {
  if (!n) return '—'
  if (n >= 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' MB'
  if (n >= 1024) return (n / 1024).toFixed(0) + ' KB'
  return n + ' B'
}

async function load() {
  loading.value = true
  try {
    const { data } = await nodeApi.latestRelease()
    Object.assign(rel, data)
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.page { display: flex; flex-direction: column; gap: var(--g-space-5); }
.sub {
  color: var(--g-tone-muted);
  font-size: 13px;
  margin: 0 0 16px;
  max-width: 760px;
}
.mb {
  margin-bottom: 16px;
}
.mono {
  font-family: monospace;
  font-size: 12px;
  word-break: break-all;
}
.changelog {
  white-space: pre-wrap;
  line-height: 1.7;
}
.steps {
  margin: 0 0 12px;
  padding-left: 20px;
  line-height: 1.9;
  color: var(--g-tone-text);
}
.steps code {
  background: var(--g-tone-surface);
  padding: 1px 5px;
  border-radius: 4px;
}
</style>
