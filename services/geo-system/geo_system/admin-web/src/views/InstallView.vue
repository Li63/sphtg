<template>
  <main class="install-page">
    <div class="install-shell">
      <a-card class="install-card" :bordered="false">
        <div class="install-heading mb-6 text-center">
          <div class="install-eyebrow">DEPLOYMENT WORKSPACE</div>
          <h1 class="text-2xl font-bold text-gray-800">安装向导</h1>
          <p class="text-sm text-gray-500 mt-2">
            首次部署:连接 MySQL/Redis → 创建超管账号 → 自动重启加载完整服务
          </p>
        </div>

        <a-alert
          v-if="alreadyInstalled"
          type="warning"
          show-icon
          message="检测到已安装"
          description="install.lock 已存在。若想重新安装,需先停止服务并删除 configs/install.lock 与 configs/config.yaml。"
          class="mb-4"
        />

        <a-steps :current="step" class="mb-6">
          <a-step v-for="(t, i) in stepTitles" :key="i" :title="t" />
        </a-steps>

        <!-- Step 0: DB -->
        <div v-show="step === 0">
          <a-form layout="vertical" :model="form.database">
            <a-row :gutter="16">
                <a-col :xs="24" :md="16">
                <a-form-item label="MySQL 主机" required>
                  <a-input v-model:value="form.database.host" placeholder="127.0.0.1" />
                </a-form-item>
              </a-col>
                <a-col :xs="24" :md="8">
                <a-form-item label="端口" required>
                  <a-input-number v-model:value="form.database.port" :min="1" :max="65535" style="width: 100%" />
                </a-form-item>
              </a-col>
            </a-row>
            <a-row :gutter="16">
                <a-col :xs="24" :md="8">
                <a-form-item label="用户" required>
                  <a-input v-model:value="form.database.user" placeholder="geo_app" />
                </a-form-item>
              </a-col>
                <a-col :xs="24" :md="8">
                <a-form-item label="密码">
                  <a-input-password v-model:value="form.database.password" />
                </a-form-item>
              </a-col>
                <a-col :xs="24" :md="8">
                <a-form-item label="数据库名" required>
                  <a-input v-model:value="form.database.database" placeholder="geo" />
                </a-form-item>
              </a-col>
            </a-row>
          </a-form>
          <a-alert
            v-if="dbResult"
            :type="dbResultType"
            show-icon
            class="mb-3"
            :message="dbResult.ok ? `MySQL 连通: ${dbResult.version}` : '连接失败'"
            :description="dbResult.note || dbResult.error"
          />

          <!-- 检测到既有节点库:提供「全新安装 / 升级为独立中心」选择 -->
          <a-card v-if="convertAvailable" size="small" class="convert-card mb-3">
            <div class="font-medium mb-1">检测到既有系统数据库</div>
            <div class="text-xs text-gray-500 mb-2">
              该库已安装(企业 {{ convertProbe?.enterprise_count ?? 0 }} 家,迁移版本 v{{ convertProbe?.migration_version ?? 0 }})。
              可将这个独立节点升级为完整独立中心并保留全部企业/客户数据。
            </div>
            <a-radio-group v-model:value="mode">
              <a-radio value="install">全新安装(要求空库)</a-radio>
              <a-radio value="convert">升级为独立中心(保留数据)</a-radio>
            </a-radio-group>
            <a-alert
              v-if="mode === 'convert' && convertProbe?.migration_dirty"
              type="error"
              show-icon
              class="mt-2"
              message="迁移处于 dirty 状态,无法升级"
              description="请先修复数据库迁移(schema_migrations.dirty=1)后再来。"
            />
          </a-card>

          <a-alert
            v-else-if="dbResult?.ok && convertProbe && !convertProbe.existing_install"
            type="info"
            show-icon
            class="mb-3"
            message="空库,将执行全新安装"
          />

          <a-space wrap class="wizard-actions">
            <a-button :loading="testingDB" @click="testDB">测试连接</a-button>
            <a-button
              type="primary"
              :disabled="!dbResult?.ok || (mode === 'convert' && convertProbe?.migration_dirty)"
              @click="step++"
            >
              下一步
            </a-button>
          </a-space>
        </div>

        <!-- Step 1: Redis -->
        <div v-show="step === 1">
          <a-form layout="vertical" :model="form.redis">
            <a-form-item label="Redis 地址" required tooltip="格式: host:port">
              <a-input v-model:value="form.redis.addr" placeholder="127.0.0.1:6379" />
            </a-form-item>
            <a-form-item label="密码">
              <a-input-password v-model:value="form.redis.password" />
            </a-form-item>
            <a-form-item label="DB 索引">
              <a-input-number v-model:value="form.redis.db" :min="0" :max="15" />
            </a-form-item>
          </a-form>
          <a-alert
            v-if="redisResult"
            :type="redisResultType"
            show-icon
            class="mb-3"
            :message="redisResult.ok ? `Redis 连通: ${redisResult.version}` : '连接失败'"
            :description="redisResult.error"
          />
          <a-space wrap class="wizard-actions">
            <a-button @click="step--">上一步</a-button>
            <a-button :loading="testingRedis" @click="testRedis">测试连接</a-button>
            <a-button type="primary" :disabled="!redisResult?.ok" @click="step++">下一步</a-button>
          </a-space>
        </div>

        <!-- Step 2: Site -->
        <div v-show="step === 2">
          <a-form layout="vertical" :model="form.site">
            <a-form-item label="站点名称" required tooltip="对外展示的品牌名,安装后写入站点配置。请主动填写,避免沿用示例。">
              <a-input v-model:value="form.site.name" placeholder="请输入站点名称" />
            </a-form-item>
            <a-form-item
              label="站点对外 URL"
              tooltip="走 HTTPS 时务必填 https://...,Cookie 会带 Secure 标志更安全"
            >
              <a-input v-model:value="form.site.url" placeholder="https://geo.example.com" />
            </a-form-item>
            <a-form-item
              v-if="isNode && mode === 'install'"
              label="节点授权密钥(License)"
              tooltip="中心平台签发给你的授权密钥,用于本节点向中心鉴权与计量"
            >
              <a-input v-model:value="form.license_key" placeholder="粘贴中心签发的 license_key" />
              <div class="text-xs text-gray-400 mt-1">独立节点构建:中心对接地址已内置,只需填授权密钥。</div>
            </a-form-item>
          </a-form>
          <a-space wrap class="wizard-actions">
            <a-button @click="step--">上一步</a-button>
            <a-button type="primary" :disabled="!form.site.name.trim()" @click="step++">下一步</a-button>
          </a-space>
        </div>

        <!-- Step 3a (install): Admin -->
        <div v-show="step === 3 && mode === 'install'">
          <a-form layout="vertical" :model="form.admin">
            <a-form-item label="超管账号" required>
              <a-input v-model:value="form.admin.username" placeholder="admin" />
            </a-form-item>
            <a-form-item label="邮箱" required>
              <a-input v-model:value="form.admin.email" placeholder="admin@example.com" />
            </a-form-item>
            <a-form-item label="密码" required tooltip="至少 8 位">
              <a-input-password v-model:value="form.admin.password" />
            </a-form-item>
            <a-form-item label="显示名">
              <a-input v-model:value="form.admin.display_name" placeholder="超级管理员" />
            </a-form-item>
          </a-form>
          <a-space wrap class="wizard-actions">
            <a-button @click="step--">上一步</a-button>
            <a-button type="primary" :disabled="!adminFormValid" @click="step++">下一步</a-button>
          </a-space>
        </div>

        <!-- Step 3b (convert): 原节点 master_key -->
        <div v-show="step === 3 && mode === 'convert'">
          <a-alert
            type="warning"
            show-icon
            class="mb-3"
            message="原节点主密钥(master_key)"
            description="必须填入原节点 configs/config.yaml 里 crypto.master_key 的值(逐字节一致)。它是解开既有加密数据(API 密钥/平台 Cookie)的唯一钥匙;填错将导致这些数据永久不可解,系统会先试解密校验后再继续。"
          />
          <a-form layout="vertical">
            <a-form-item label="master_key(64 位 hex)" required>
              <a-input v-model:value="convert.masterKey" placeholder="原节点 config.yaml 的 crypto.master_key" />
              <div v-if="convert.masterKey && !masterKeyFormatOk" class="text-xs text-red-500 mt-1">
                格式应为 64 个十六进制字符。
              </div>
            </a-form-item>
            <a-form-item v-if="convertProbe && !convertProbe.has_cipher_sample">
              <a-checkbox v-model:checked="convert.forceMasterKey">
                库内无可校验的本地密文样本,无法自动校验。我已确认该 master_key 与原节点完全一致,强制继续。
              </a-checkbox>
            </a-form-item>
          </a-form>
          <a-space wrap class="wizard-actions">
            <a-button @click="step--">上一步</a-button>
            <a-button type="primary" :disabled="!convertKeyStepValid" @click="step++">下一步</a-button>
          </a-space>
        </div>

        <!-- Step 4a (install): Confirm -->
        <div v-show="step === 4 && mode === 'install'">
          <a-descriptions title="即将执行的安装" :column="1" bordered size="small" class="mb-4">
            <a-descriptions-item label="数据库">
              {{ form.database.user }}@{{ form.database.host }}:{{ form.database.port }}/{{ form.database.database }}
            </a-descriptions-item>
            <a-descriptions-item label="Redis">{{ form.redis.addr }} db={{ form.redis.db }}</a-descriptions-item>
            <a-descriptions-item label="站点">
              {{ form.site.name }} <span v-if="form.site.url" class="text-gray-500">({{ form.site.url }})</span>
            </a-descriptions-item>
            <a-descriptions-item label="超管">
              {{ form.admin.username }} / {{ form.admin.email }}
            </a-descriptions-item>
          </a-descriptions>

          <a-alert
            type="info"
            show-icon
            class="mb-4"
            message="安装将执行"
            description="1) 跑数据库迁移  2) 创建超管账号  3) 生成 JWT secret 与 master_key  4) 写 configs/config.yaml 与 configs/install.lock  5) 进程自动重启加载完整服务。"
          />

          <a-alert v-if="runError" type="error" show-icon class="mb-3" message="安装失败" :description="runError" />

          <a-card v-if="runSteps.length" size="small" title="安装进度" class="mb-3">
            <a-timeline>
              <a-timeline-item v-for="(s, i) in runSteps" :key="i" color="green">{{ s }}</a-timeline-item>
            </a-timeline>
          </a-card>

          <a-alert
            v-if="runDone"
            type="success"
            show-icon
            class="mb-3"
            message="安装完成"
            description="服务即将在数秒内自动重启,新配置生效。完成后页面会自动跳到登录页。"
          />

          <a-space wrap class="wizard-actions">
            <a-button @click="step--" :disabled="running || runDone">上一步</a-button>
            <a-button type="primary" :loading="running" :disabled="runDone" @click="runInstall">
              确认并安装
            </a-button>
          </a-space>
        </div>

        <!-- Step 4b (convert): Confirm 升级 -->
        <div v-show="step === 4 && mode === 'convert'">
          <a-descriptions title="即将执行的升级:节点 → 独立中心" :column="1" bordered size="small" class="mb-4">
            <a-descriptions-item label="数据库">
              {{ form.database.user }}@{{ form.database.host }}:{{ form.database.port }}/{{ form.database.database }}
            </a-descriptions-item>
            <a-descriptions-item label="Redis">{{ form.redis.addr }} db={{ form.redis.db }}</a-descriptions-item>
            <a-descriptions-item label="站点">
              {{ form.site.name }} <span v-if="form.site.url" class="text-gray-500">({{ form.site.url }})</span>
            </a-descriptions-item>
            <a-descriptions-item label="企业">
              {{ convertProbe?.enterprise_count ?? 0 }} 家 → 全部转为超管直属
              <span v-if="convertProbe?.agent_ids?.length" class="text-gray-500">
                (原归属代理 id: {{ convertProbe?.agent_ids?.join(', ') }})
              </span>
            </a-descriptions-item>
            <a-descriptions-item label="系统模板">
              清理 {{ convertProbe?.encrypted_templates ?? 0 }} 条本机解不开的加密模板
            </a-descriptions-item>
            <a-descriptions-item label="超管账号">复用既有库的超管账号(不新建)</a-descriptions-item>
          </a-descriptions>

          <a-alert
            type="warning"
            show-icon
            class="mb-4"
            message="升级将执行(请确认已备份数据库)"
            description="1) 跑前向迁移  2) 企业归属归零、清迁出标记、删加密系统模板  3) 写中心形态 config.yaml(node.mode=central)与 install.lock  4) 进程自动以中心形态重启。客户余额/算力/业务数据原样保留;LLM/媒体凭证需升级后自行配置。"
          />

          <a-alert v-if="runError" type="error" show-icon class="mb-3" message="升级失败" :description="runError" />

          <a-card v-if="runSteps.length" size="small" title="升级进度" class="mb-3">
            <a-timeline>
              <a-timeline-item v-for="(s, i) in runSteps" :key="i" color="green">{{ s }}</a-timeline-item>
            </a-timeline>
          </a-card>

          <a-alert
            v-if="runDone"
            type="success"
            show-icon
            class="mb-3"
            message="升级完成"
            description="服务即将自动以中心形态重启。登录后请配置你自己的 LLM Provider 密钥与媒体供应商凭证。"
          />

          <a-space>
            <a-button @click="step--" :disabled="running || runDone">上一步</a-button>
            <a-button type="primary" danger :loading="running" :disabled="runDone" @click="runConvert">
              确认并升级
            </a-button>
          </a-space>
        </div>
      </a-card>

      <div class="text-center text-xs text-gray-400 mt-4">
        部署位置: {{ status?.config_path }}<br />
        版本: {{ status?.version }} ({{ status?.build_tag }})  ·  Go {{ status?.go_version }}
      </div>
    </div>
  </main>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import {
  installApi,
  type ConvertProbe,
  type DBTestResp,
  type RedisTestResp,
  type StatusResp,
} from '@/api/install'

const step = ref(0)
const status = ref<StatusResp | null>(null)
const alreadyInstalled = computed(() => status.value?.installed === true)
const isNode = computed(() => status.value?.is_node === true)

// 安装模式:全新安装 vs 节点→独立中心 升级
const mode = ref<'install' | 'convert'>('install')

const form = reactive({
  database: { host: '127.0.0.1', port: 3306, user: 'geo_app', password: '', database: 'geo' },
  redis: { addr: '127.0.0.1:6379', password: '', db: 0 },
  site: { url: '', name: '' },
  admin: { username: 'admin', email: '', password: '', display_name: '' },
  license_key: '',
})

// 升级专用输入
const convert = reactive({ masterKey: '', forceMasterKey: false })

const testingDB = ref(false)
const dbResult = ref<DBTestResp | null>(null)
const convertProbe = ref<ConvertProbe | null>(null)
const dbResultType = computed<'success' | 'warning' | 'error'>(() => {
  if (!dbResult.value) return 'error'
  if (!dbResult.value.ok) return 'error'
  return dbResult.value.compatibility === 'warning' ? 'warning' : 'success'
})

// 仅当:DB 连通 + 探测到既有安装 + 当前是中心版二进制(节点版二进制无法升级为中心)时,才提供升级选项。
const convertAvailable = computed(
  () => dbResult.value?.ok === true && convertProbe.value?.existing_install === true && !isNode.value,
)

const stepTitles = computed(() =>
  mode.value === 'convert'
    ? ['数据库', 'Redis', '站点信息', '原节点密钥', '确认升级']
    : ['数据库', 'Redis', '站点信息', '超管账号', '确认安装'],
)

const testingRedis = ref(false)
const redisResult = ref<RedisTestResp | null>(null)
const redisResultType = computed<'success' | 'error'>(() => (redisResult.value?.ok ? 'success' : 'error'))

const adminFormValid = computed(
  () =>
    form.admin.username.trim().length >= 3 &&
    /\S+@\S+\.\S+/.test(form.admin.email) &&
    form.admin.password.length >= 8,
)

const masterKeyFormatOk = computed(() => /^[0-9a-fA-F]{64}$/.test(convert.masterKey.trim()))
const convertKeyStepValid = computed(
  () => masterKeyFormatOk.value && (convertProbe.value?.has_cipher_sample === true || convert.forceMasterKey),
)

const running = ref(false)
const runError = ref('')
const runSteps = ref<string[]>([])
const runDone = ref(false)

async function loadStatus() {
  try {
    const { data } = await installApi.status()
    status.value = data
  } catch (e) {
    message.error('无法读取安装状态: ' + (e as Error).message)
  }
}

async function testDB() {
  testingDB.value = true
  dbResult.value = null
  convertProbe.value = null
  mode.value = 'install'
  try {
    const { data } = await installApi.testDB(form.database)
    dbResult.value = data
    // 连通后探测是否是可升级的既有节点库(失败不阻断,仅退化为全新安装)。
    if (data.ok) {
      try {
        const { data: probeResp } = await installApi.convertProbe(form.database)
        if (probeResp.ok) convertProbe.value = probeResp.probe
      } catch {
        /* 探测失败:静默退化为全新安装 */
      }
    }
  } catch (e) {
    dbResult.value = { ok: false, error: (e as Error).message }
  } finally {
    testingDB.value = false
  }
}

async function testRedis() {
  testingRedis.value = true
  redisResult.value = null
  try {
    const { data } = await installApi.testRedis(form.redis)
    redisResult.value = data
  } catch (e) {
    redisResult.value = { ok: false, error: (e as Error).message }
  } finally {
    testingRedis.value = false
  }
}

function handleRunResult(data: { ok: boolean; steps?: string[]; next_step_message?: string }, okMsg: string) {
  runSteps.value = data.steps || []
  if (data.ok) {
    runDone.value = true
    message.success(okMsg)
    setTimeout(() => window.location.assign('/admin/login'), 8000)
  } else {
    runError.value = data.next_step_message || '操作未完成'
  }
}

function handleRunError(e: unknown) {
  const anyErr = e as { response?: { data?: { error?: string; steps?: string[] } }; message: string }
  runError.value = anyErr.response?.data?.error || anyErr.message
  if (anyErr.response?.data?.steps) runSteps.value = anyErr.response.data.steps
}

async function runInstall() {
  if (alreadyInstalled.value) {
    message.error('已安装,无法重复执行')
    return
  }
  running.value = true
  runError.value = ''
  runSteps.value = []
  try {
    const display = form.admin.display_name || form.admin.username
    const { data } = await installApi.run({
      database: { ...form.database },
      redis: { ...form.redis },
      admin: { ...form.admin, display_name: display },
      site: { ...form.site },
      license_key: form.license_key.trim(),
    })
    handleRunResult(data, '安装成功')
  } catch (e) {
    handleRunError(e)
  } finally {
    running.value = false
  }
}

async function runConvert() {
  if (alreadyInstalled.value) {
    message.error('本机已安装,无法在此升级;同机原地升级请用 geoctl convert-from-node')
    return
  }
  running.value = true
  runError.value = ''
  runSteps.value = []
  try {
    const { data } = await installApi.convertRun({
      database: { ...form.database },
      redis: { ...form.redis },
      site: { ...form.site },
      master_key: convert.masterKey.trim(),
      agent_ids: convertProbe.value?.agent_ids ?? undefined,
      force_master_key: convert.forceMasterKey,
    })
    handleRunResult(data, '升级成功')
  } catch (e) {
    handleRunError(e)
  } finally {
    running.value = false
  }
}

onMounted(loadStatus)
</script>

<style scoped>
.install-page {
  min-height: 100vh;
  padding: 40px 24px;
  background: var(--g-tone-page);
  background:
    radial-gradient(circle at 8% 4%, color-mix(in srgb, var(--g-primary) 7%, transparent), transparent 28%),
    var(--g-tone-page);
}
.install-shell {
  width: min(100%, 920px);
  margin: 0 auto;
}
.install-card {
  border: 1px solid var(--g-tone-border) !important;
  border-radius: var(--g-radius-2xl) !important;
  box-shadow: var(--g-shadow-lg) !important;
}
.install-card :deep(.ant-card-body) { padding: 40px !important; }
.install-heading h1 {
  margin: 0;
  color: var(--g-tone-heading);
  font-family: Georgia, 'Songti SC', 'STSong', serif;
  font-size: 30px;
}
.install-eyebrow {
  margin-bottom: 8px;
  color: var(--g-primary);
  font: 700 10px/1 var(--g-font-mono);
  letter-spacing: .14em;
}
.install-card :deep(.ant-steps) {
  padding: 18px 20px;
  background: var(--g-tone-surface);
  border: 1px solid var(--g-tone-border);
  border-radius: var(--g-radius-lg);
}
.install-card :deep(.ant-form) {
  max-width: 760px;
  margin-inline: auto;
}
.install-card :deep(.ant-input),
.install-card :deep(.ant-input-affix-wrapper),
.install-card :deep(.ant-input-number) { min-height: 42px; }
.convert-card {
  background: var(--g-success-bg) !important;
  border-color: color-mix(in srgb, var(--g-success) 24%, transparent) !important;
}
.wizard-actions {
  width: 100%;
  justify-content: flex-end;
  margin-top: var(--g-space-4);
  padding-top: var(--g-space-4);
  border-top: 1px solid var(--g-tone-border);
}
@media (max-width: 700px) {
  .install-page { padding: 12px; }
  .install-card :deep(.ant-card-body) { padding: 24px 16px !important; }
  .install-heading h1 { font-size: 26px; }
  .install-card :deep(.ant-steps) { padding: 14px; }
  .wizard-actions { justify-content: stretch; }
  .wizard-actions :deep(.ant-space-item) { flex: 1; }
  .wizard-actions :deep(.ant-btn) { width: 100%; }
}
</style>
