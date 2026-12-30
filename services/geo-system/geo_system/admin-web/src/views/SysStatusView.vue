<!--
  SysStatusView 系统状态(超管端)。

  布局原则:
    - 顶部一条 hero bar:核心健康指示灯(DB / Redis / Chromium / Worker)
    - 主体网格 3 列,等高卡;按"基础设施 / 运行时 / 测效果"三组
    - 状态色统一走 ant tag 内置色(green ok / orange warn / red error)
    - 自动 3s 轮询 chromium 状态(downloading 时只刷它,避免整页 spinner 抖动)
-->
<template>
  <div class="sys-status page-wrap">
    <PageHeader
      eyebrow="SYSTEM OPERATIONS"
      title="系统状态"
      subtitle="二进制版本 / 迁移 / DB / Redis / Worker / 平台 / Chromium"
    >
      <template #actions>
        <a-button @click="reload" :loading="loading">
          <template #icon><ReloadOutlined /></template>
          刷新
        </a-button>
      </template>
    </PageHeader>

    <!-- ── 顶部健康指示灯(可点:点灯跳到对应 tab) ──────────────────────────────── -->
    <div class="hero-row">
      <!-- MySQL / Redis 灯 → 基础设施 tab -->
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${pillTone(dbOk)}`" @click="activeTab = 'infra'">
        <DatabaseOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">MySQL</div>
          <div class="hero-value">{{ dbOk ? '正常' : '异常' }}</div>
        </div>
      </button>
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${pillTone(redisOk)}`" @click="activeTab = 'infra'">
        <CloudServerOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">Redis</div>
          <div class="hero-value">{{ redisOk ? '正常' : '异常' }}</div>
        </div>
      </button>
      <!-- Chromium / Embedding 灯 → 测效果/浏览器 tab -->
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${chromiumTone}`" @click="activeTab = 'browser'">
        <ChromeOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">Chromium</div>
          <div class="hero-value">{{ chromiumStateLabel }}</div>
        </div>
      </button>
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${embedderTone}`" @click="activeTab = 'browser'">
        <ApiOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">Embedding</div>
          <div class="hero-value">{{ embedderStateLabel }}</div>
        </div>
      </button>
      <!-- geo-pybrowser 独立浏览器服务灯 → 测效果/浏览器 tab -->
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${pyTone}`" @click="activeTab = 'browser'">
        <RobotOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">浏览器服务</div>
          <div class="hero-value">{{ pyStateLabel }}</div>
        </div>
      </button>
      <!-- 生成 Worker 灯 → 运行时 tab -->
      <button type="button" class="hero-cell hero-cell--link" :class="`hero--${pillTone(true)}`" @click="activeTab = 'runtime'">
        <ThunderboltOutlined class="hero-icon" />
        <div class="hero-text">
          <div class="hero-label">生成 Worker</div>
          <div class="hero-value">{{ data?.worker?.current_concurrency ?? 0 }} 线程</div>
        </div>
      </button>
    </div>

    <a-spin :spinning="loading && !data">
      <!-- ── 分区 tab:把原来一长卷的卡片按业务切成三组,默认停在「基础设施」 ── -->
      <a-tabs v-model:activeKey="activeTab" class="status-tabs">
        <!-- ── 基础设施:Binary 版本 / 数据库迁移 / MySQL 连接池 / Redis ── -->
        <a-tab-pane key="infra" tab="基础设施">
          <div class="grid-3">
            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <CodeOutlined /> Binary 版本
                </span>
              </template>
              <ul class="kv-list">
                <li><span>版本</span><code>{{ data?.version?.version || '—' }}</code></li>
                <li><span>Tag</span><code>{{ data?.version?.build_tag || '—' }}</code></li>
                <li><span>Commit</span><code class="commit">{{ data?.version?.commit || '—' }}</code></li>
                <li><span>编译时间</span><span class="time">{{ formatDateTime(data?.version?.build_time) }}</span></li>
                <li><span>当前时间</span><span class="time">{{ formatDateTime(data?.time) }}</span></li>
              </ul>
            </a-card>

            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <DatabaseOutlined /> 数据库迁移
                </span>
              </template>
              <div class="schema-block">
                <div class="schema-row">
                  <span class="lbl">schema 版本</span>
                  <a-tag color="blue">{{ data?.schema?.version ?? '—' }}</a-tag>
                </div>
                <div class="schema-row">
                  <span class="lbl">dirty</span>
                  <a-tag :color="data?.schema?.dirty ? 'red' : 'green'">
                    {{ data?.schema?.dirty ? 'dirty(需运维介入)' : 'clean' }}
                  </a-tag>
                </div>
                <div v-if="data?.schema?.error" class="schema-row">
                  <span class="lbl">错误</span>
                  <span class="err">{{ data?.schema?.error }}</span>
                </div>
              </div>
              <div class="card-foot">每次启动自动跑 pending migration</div>
            </a-card>

            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <DatabaseOutlined /> MySQL 连接池
                </span>
              </template>
              <div v-if="data?.db?.ok" class="pool-grid">
                <div class="pool-cell">
                  <div class="pool-num">{{ data.db.open ?? 0 }}</div>
                  <div class="pool-lbl">open</div>
                </div>
                <div class="pool-cell">
                  <div class="pool-num pool-active">{{ data.db.in_use ?? 0 }}</div>
                  <div class="pool-lbl">in_use</div>
                </div>
                <div class="pool-cell">
                  <div class="pool-num pool-idle">{{ data.db.idle ?? 0 }}</div>
                  <div class="pool-lbl">idle</div>
                </div>
                <div class="pool-cell">
                  <div class="pool-num">{{ data.db.wait_dur ?? '0s' }}</div>
                  <div class="pool-lbl">wait_dur</div>
                </div>
              </div>
              <a-alert v-else type="error" show-icon :message="data?.db?.error || '失败'" />
            </a-card>

            <!-- Redis 卡:从原「运行时」组移到「基础设施」组(内部内容不变) -->
            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <CloudServerOutlined /> Redis
                </span>
              </template>
              <a-tag :color="data?.redis?.ok ? 'green' : 'red'">
                {{ data?.redis?.ok ? '连接正常' : '连接失败' }}
              </a-tag>
              <div v-if="data?.redis?.error" class="err mt-2">{{ data.redis.error }}</div>
            </a-card>
          </div>
        </a-tab-pane>

        <!-- ── 运行时:生成 Worker / 已注册发布平台 ── -->
        <a-tab-pane key="runtime" tab="运行时">
          <div class="grid-3">
            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <ThunderboltOutlined /> 生成 Worker
                </span>
              </template>
              <div class="worker-row">
                <div class="worker-big">{{ data?.worker?.current_concurrency ?? 0 }}</div>
                <div class="worker-cap">活动线程</div>
              </div>
              <div class="card-foot">内部固定 16 并发,supervisor 每 5s 巡检维持</div>
            </a-card>

            <a-card class="status-card" size="small">
              <template #title>
                <span class="card-title">
                  <AppstoreOutlined /> 已注册发布平台
                </span>
              </template>
              <a-space wrap>
                <a-tag v-for="p in data?.platforms || []" :key="p" color="blue">{{ p }}</a-tag>
                <span v-if="!data?.platforms?.length" class="muted">无</span>
              </a-space>
            </a-card>
          </div>
        </a-tab-pane>

        <!-- ── 测效果 / 浏览器:geo-pybrowser 服务 / Chromium 浏览器 / 内置 Embedding 模型 ── -->
        <a-tab-pane key="browser" tab="测效果/浏览器">
          <!-- ── geo-pybrowser 独立浏览器服务卡 ───────────────── -->
          <a-card class="status-card mb-3" size="small">
            <template #title>
              <span class="card-title"><RobotOutlined /> geo-pybrowser 浏览器服务</span>
            </template>
            <template #extra>
              <a-space>
                <a-tag :color="pyTagColor">{{ pyStateLabel }}</a-tag>
                <router-link :to="{ name: 'browser-engine' }">
                  <a-button size="small">引擎切换配置</a-button>
                </router-link>
              </a-space>
            </template>
            <!-- ── 浏览器引擎分发(运行期从中心拉取 Python 二进制)状态机 ── -->
            <div v-if="pyStats?.enabled" class="dist-section">
              <div class="deps-header">
                <div>
                  <div class="deps-title">
                    <CloudDownloadOutlined /> 浏览器引擎分发
                    <a-tag :color="pyDistTagColor">{{ pyDistLabel }}</a-tag>
                    <a-tag v-if="pyDist?.update_available && pyDist?.state === 'ready'" color="gold">有新版可更新</a-tag>
                  </div>
                  <div class="deps-sub">
                    二进制不随发布包,运行期按 license 从中心拉取(sha256 校验);中心更新后自动换新,也可手动重拉。
                  </div>
                </div>
                <a-button
                  type="primary"
                  :loading="pyRefreshing || pyDistBusy"
                  @click="onPyRefresh"
                >
                  <template #icon><CloudDownloadOutlined /></template>
                  {{ pyDist?.state === 'ready' ? '检查更新 / 重拉' : '立即拉取' }}
                </a-button>
              </div>

              <div class="chromium-info mt-2">
                <div class="kv-grid">
                  <div><span class="lbl">来源</span><span class="val">{{ pyDistSourceLabel }}</span></div>
                  <div v-if="pyDist?.sha256">
                    <span class="lbl">版本</span><code class="path">{{ pyDist.sha256.slice(0, 12) }}</code>
                  </div>
                  <div v-if="pyDist?.bin_path">
                    <span class="lbl">二进制</span><code class="path">{{ pyDist.bin_path }}</code>
                  </div>
                </div>
                <a-progress
                  v-if="pyDistBusy"
                  :percent="pyDistHasProgress ? (pyDist?.percent ?? 0) : 100"
                  :show-info="pyDistHasProgress"
                  status="active"
                  stroke-color="#1e40af"
                  class="mt-2"
                />
                <div v-if="pyDistHasProgress" class="chromium-msg">
                  下载中 · {{ humanBytes(pyDist?.received ?? 0) }} / {{ humanBytes(pyDist?.total ?? 0) }}
                </div>
                <div v-if="pyDist?.message" class="chromium-msg" :class="{ err: pyDist.state === 'failed' }">
                  {{ pyDist.message }}
                </div>
              </div>
              <a-divider style="margin: 14px 0" />
            </div>

            <a-alert
              v-if="pyStats && !pyStats.enabled"
              type="info"
              show-icon
              message="未启用 geo-pybrowser"
              description="所有浏览器操作走内置 Go 引擎。启用后(config pybrowser.enabled=true)子进程拉起,这里实时显示常驻池状态。"
            />
            <a-alert
              v-else-if="pyStats && pyStats.enabled && !pyStats.healthy && !pyDistBusy"
              type="warning"
              show-icon
              message="子进程不健康,引擎已自动回落 Go"
              :description="pyStats.pool_error || '子进程 /healthz 探测失败;supervisor 退避重启中。期间 browser_engine=python 的任务一律回落 go,不会失败。'"
            />
            <div v-else-if="pyPool" class="chromium-body">
              <div class="chromium-info">
                <div class="kv-grid">
                  <div><span class="lbl">池状态</span><span class="val">{{ pyPool.available ? '就绪' : '不可用' }}</span></div>
                  <div><span class="lbl">常驻浏览器</span><span class="val">{{ pyPool.slot_count }} / {{ pyPool.max_slots }}</span></div>
                  <div><span class="lbl">活跃上下文</span><span class="val">{{ pyPool.context_count }} / {{ pyPool.max_total_contexts }}</span></div>
                  <div><span class="lbl">驱动</span><span class="val">{{ pyPool.driver || '—' }}</span></div>
                  <div>
                    <span class="lbl">Chromium 路径</span>
                    <code class="path">{{ pyStats?.chromium?.chromium_path || '(playwright 默认)' }}</code>
                  </div>
                </div>
              </div>
              <div class="chromium-help">
                <p>测效果 + 自媒体的浏览器操作已迁到独立 Python 服务(Playwright/Patchright 常驻池);Go 经子进程管理 + 本地端口调用控制它。</p>
                <p>子进程不健康时自动回落内置 Go,不影响任务执行;常驻池状态见上方。</p>
              </div>
            </div>
            <a-alert
              v-else-if="pyDistBusy"
              type="info"
              show-icon
              message="浏览器引擎拉取中,就绪后显示常驻池状态"
            />
            <a-skeleton v-else active :paragraph="{ rows: 2 }" />
          </a-card>

          <!-- ── Chromium 卡 ───────────────────── -->
          <a-card class="status-card" size="small">
        <template #title>
          <span class="card-title">
            <ChromeOutlined /> Chromium 浏览器
          </span>
        </template>
        <template #extra>
          <a-space>
            <a-tag :color="chromiumTagColor">{{ chromiumStateLabel }}</a-tag>
            <a-button
              type="primary"
              size="small"
              :loading="reinstalling || isInProgress"
              @click="onReinstall"
            >
              <template #icon><DownloadOutlined /></template>
              {{ data?.chromium?.state === 'ready' ? '重新安装' : '立即安装' }}
            </a-button>
          </a-space>
        </template>
        <div class="chromium-body">
          <div class="chromium-info">
            <div class="kv-grid">
              <div>
                <span class="lbl">来源</span>
                <span class="val">{{ sourceLabel(data?.chromium?.source) }}</span>
              </div>
              <div>
                <span class="lbl">路径</span>
                <code class="path">{{ data?.chromium?.bin_path || '—' }}</code>
              </div>
              <div v-if="data?.chromium?.started_at">
                <span class="lbl">开始时间</span>
                <span class="val">{{ formatDateTime(data.chromium.started_at) }}</span>
              </div>
            </div>
            <a-progress
              v-if="isInProgress"
              :percent="100"
              :show-info="false"
              status="active"
              stroke-color="#1e40af"
              class="mt-2"
            />
            <div v-if="data?.chromium?.message" class="chromium-msg" :class="{ err: data.chromium.state === 'failed' }">
              {{ data.chromium.message }}
            </div>
          </div>
          <div class="chromium-help">
            <p>系统首次启动会自动探测环境 chrome / 失败则按"国内 npmmirror / 国外 google"智能镜像下载到 <code>storage/chromium</code>。</p>
            <p>无网络或下载失败也不影响 server 启动;首个测效果任务触发时会再尝试。手动"立即安装"按钮可强制重试。</p>
          </div>
        </div>

        <!-- 系统依赖检测 -->
        <a-divider style="margin: 16px 0" />
        <div class="deps-section">
          <div class="deps-header">
            <div>
              <div class="deps-title">
                <ToolOutlined /> 系统依赖检测
                <a-tag v-if="preflightOk === true" color="green">全部满足</a-tag>
                <a-tag v-else-if="preflightOk === false" color="red">缺 {{ preflight?.missing?.length || 0 }} 个</a-tag>
              </div>
              <div class="deps-sub">
                <span v-if="preflight?.distro?.pretty_name">{{ preflight.distro.pretty_name }}</span>
                <span v-if="preflight?.distro?.package_manager"> · 包管理器:<code>{{ preflight.distro.package_manager }}</code></span>
                <span v-if="preflight?.distro?.needs_sudo" class="warn-text"> · server 非 root,需 sudo</span>
              </div>
            </div>
            <a-space>
              <a-button :loading="checking" @click="onPreflight">
                <template #icon><ReloadOutlined /></template>
                重新检测
              </a-button>
              <a-button
                v-if="preflightOk === false"
                type="primary"
                danger
                :disabled="!preflight?.can_auto_fix || installProgress?.running"
                :loading="installProgress?.running"
                @click="onInstallDeps"
              >
                <template #icon><DownloadOutlined /></template>
                一键自动安装
              </a-button>
            </a-space>
          </div>

          <!-- 缺失库列表 -->
          <a-alert
            v-if="preflightOk === false"
            type="warning"
            show-icon
            class="mt-2"
            :message="`Chromium 运行时缺以下 ${preflight?.missing?.length || 0} 个系统库,启动会失败`"
          >
            <template #description>
              <div class="missing-list">
                <a-tag v-for="m in preflight?.missing || []" :key="m.so_name" color="orange" class="missing-tag">
                  {{ m.so_name }}
                </a-tag>
              </div>
              <div v-if="preflight?.install_cmd" class="install-cmd-wrap">
                <div class="install-cmd-label">
                  <span>需在服务器执行的命令</span>
                  <a-button size="small" type="link" @click="copyInstallCmd">
                    <template #icon><CopyOutlined /></template>
                    复制
                  </a-button>
                </div>
                <pre class="install-cmd">{{ preflight.install_cmd }}</pre>
              </div>
              <div v-if="!preflight?.can_auto_fix" class="muted mt-1">
                ⚠️ 当前系统暂不支持一键自动安装,请把上面命令复制到服务器手动执行
              </div>
            </template>
          </a-alert>

          <a-alert
            v-else-if="preflightOk === true"
            type="success"
            show-icon
            class="mt-2"
            :message="`运行时依赖全部就绪,可正常启动 Chromium`"
          />

          <!-- 安装进度 -->
          <div v-if="installProgress?.running || installProgress?.ended_at" class="install-progress mt-3">
            <div class="install-progress-head">
              <span v-if="installProgress.running"><a-spin size="small" /> 安装中...</span>
              <span v-else-if="installProgress.success" class="ok">✅ 安装成功</span>
              <span v-else class="err">❌ 安装失败</span>
              <span v-if="installProgress.started_at" class="muted ml-2">{{ formatDateTime(installProgress.started_at) }}</span>
            </div>
            <pre v-if="installProgress.output" class="install-output">{{ installProgress.output }}</pre>
            <div v-if="installProgress.error" class="install-err">{{ installProgress.error }}</div>
            <div v-if="installProgress.success" class="muted mt-1">
              👉 现在可以回到"Chromium 浏览器"卡点"重新安装"或者直接发起一个测效果任务测试。
            </div>
          </div>
        </div>
      </a-card>

      <!-- ── 内置 Embedding 模型 ────────────────────── -->
      <a-card class="status-card mt-3" size="small">
        <template #title>
          <span class="card-title">
            <ApiOutlined /> 内置 Embedding 模型
          </span>
        </template>
        <template #extra>
          <a-space>
            <a-tag :color="embedderTagColor">{{ embedderStateLabel }}</a-tag>
            <a-button
              type="primary"
              size="small"
              :loading="embReinstalling || embInProgress"
              @click="onEmbReinstall"
            >
              <template #icon><DownloadOutlined /></template>
              {{ data?.embedder?.state === 'ready' ? '重新安装' : '立即安装' }}
            </a-button>
          </a-space>
        </template>
        <div class="chromium-body">
          <div class="chromium-info">
            <div class="kv-grid">
              <div>
                <span class="lbl">模型</span>
                <span class="val">{{ data?.embedder?.model_id || '—' }}<span v-if="data?.embedder?.model_dim" class="muted">  · {{ data.embedder.model_dim }} 维</span></span>
              </div>
              <div>
                <span class="lbl">来源</span>
                <span class="val">{{ data?.embedder?.source || '—' }}</span>
              </div>
              <div>
                <span class="lbl">平台</span>
                <span class="val">{{ data?.embedder?.platform || '—' }}<a-tag v-if="data?.embedder && !data.embedder.supported_platform" color="red" class="ml-2">不支持自动下载</a-tag></span>
              </div>
              <div>
                <span class="lbl">模型目录</span>
                <code class="path">{{ data?.embedder?.model_dir || '—' }}</code>
              </div>
              <div>
                <span class="lbl">运行库</span>
                <code class="path">{{ data?.embedder?.runtime_path || '—' }}</code>
              </div>
              <div class="gh-proxy-row" v-for="field in embedderSettingFields" :key="field.key">
                <span class="lbl">{{ field.label }}</span>
                <div class="gh-proxy-cell">
                  <div class="gh-proxy-input">
                    <div class="gh-proxy-input-field">
                      <a-input
                        v-model:value="embedderSettingInputs[field.key]"
                        :placeholder="field.placeholder"
                        size="small"
                        @press-enter="onSaveEmbedderSetting(field.key)"
                      />
                    </div>
                    <a-button
                      size="small"
                      type="primary"
                      :loading="savingEmbedderKey === field.key"
                      :disabled="embedderSettingInputs[field.key] === (data?.embedder?.[field.key] || '')"
                      @click="onSaveEmbedderSetting(field.key)"
                    >保存</a-button>
                    <a-button
                      size="small"
                      :disabled="!embedderSettingInputs[field.key]"
                      @click="onResetEmbedderSetting(field.key)"
                    >重置</a-button>
                  </div>
                  <div class="gh-proxy-hint" v-html="field.hint"></div>
                </div>
              </div>
              <div v-if="data?.embedder?.started_at">
                <span class="lbl">开始时间</span>
                <span class="val">{{ formatDateTime(data.embedder.started_at) }}</span>
              </div>
            </div>
            <a-progress
              v-if="embInProgress"
              :percent="data?.embedder?.progress?.percent ?? 0"
              :status="data?.embedder?.state === 'failed' ? 'exception' : 'active'"
              stroke-color="#1e40af"
              class="mt-2"
            />
            <div v-if="data?.embedder?.progress" class="chromium-msg">
              {{ data.embedder.progress.asset_name }} · {{ data.embedder.progress.source }} · {{ humanBytes(data.embedder.progress.received) }}<span v-if="data.embedder.progress.total > 0"> / {{ humanBytes(data.embedder.progress.total) }}</span>
            </div>
            <div v-if="data?.embedder?.message" class="chromium-msg" :class="{ err: data.embedder.state === 'failed' }">
              {{ data.embedder.message }}
            </div>
          </div>
          <div class="chromium-help">
            <p>用于知识库 / AI 客服 / 文章生成的语义检索 (RAG)。租户没配 Embedding API 时自动用内置模型,质量比纯关键词召回好得多。</p>
            <p>首次启动会探测网络,下载 <code>bge-small-zh</code> 模型 (~100MB) 与 <code>onnxruntime</code> (~6MB) 到 <code>storage/embed</code>。</p>
            <p v-if="!srv.isNode">下载失败不阻塞 server;首个 RAG 请求触发时会再尝试。国内服务器请在下方"模型 URL"填自家镜像;onnxruntime 走"GitHub 加速器"即可。</p>
            <p v-if="srv.isNode" class="node-embed-tip">
              本节点<b>直接从中心拉取模型</b>:无需任何配置,点上方「立即安装」即会从中心下载(来源显示「中心源」),onnxruntime 自动走内置加速器。前提是中心已安装好该模型。
            </p>
          </div>
        </div>

        <!-- 系统依赖检测 -->
        <a-divider style="margin: 16px 0" />
        <div class="deps-section">
          <div class="deps-header">
            <div>
              <div class="deps-title">
                <ToolOutlined /> 系统依赖检测
                <a-tag v-if="embPreflightOk === true" color="green">全部满足</a-tag>
                <a-tag v-else-if="embPreflightOk === false" color="red">缺 {{ embPreflight?.missing?.length || 0 }} 个</a-tag>
              </div>
              <div class="deps-sub">
                <span v-if="embPreflight?.distro?.pretty_name">{{ embPreflight.distro.pretty_name }}</span>
                <span v-if="embPreflight?.distro?.package_manager"> · 包管理器:<code>{{ embPreflight.distro.package_manager }}</code></span>
                <span v-if="embPreflight?.distro?.needs_sudo" class="warn-text"> · server 非 root,需 sudo</span>
              </div>
            </div>
            <a-space>
              <a-button :loading="embChecking" @click="onEmbPreflight">
                <template #icon><ReloadOutlined /></template>
                重新检测
              </a-button>
              <a-button
                v-if="embPreflightOk === false"
                type="primary"
                danger
                :disabled="!embPreflight?.can_auto_fix || embInstallProgress?.running"
                :loading="embInstallProgress?.running"
                @click="onEmbInstallDeps"
              >
                <template #icon><DownloadOutlined /></template>
                一键自动安装
              </a-button>
            </a-space>
          </div>

          <a-alert
            v-if="embPreflightOk === false"
            type="warning"
            show-icon
            class="mt-2"
            :message="`onnxruntime 运行时缺以下 ${embPreflight?.missing?.length || 0} 个依赖,启动会失败`"
          >
            <template #description>
              <div class="missing-list">
                <a-tag v-for="m in embPreflight?.missing || []" :key="m.so_name" color="orange" class="missing-tag">
                  {{ m.so_name }}
                </a-tag>
              </div>
              <div v-for="m in (embPreflight?.missing || []).filter(x => x.note)" :key="`note-${m.so_name}`" class="muted mt-1">
                💡 {{ m.note }}
              </div>
              <div v-if="embPreflight?.install_cmd" class="install-cmd-wrap">
                <div class="install-cmd-label">
                  <span>需在服务器执行的命令</span>
                  <a-button size="small" type="link" @click="copyEmbInstallCmd">
                    <template #icon><CopyOutlined /></template>
                    复制
                  </a-button>
                </div>
                <pre class="install-cmd">{{ embPreflight.install_cmd }}</pre>
              </div>
              <div v-if="!embPreflight?.can_auto_fix" class="muted mt-1">
                ⚠️ 当前系统暂不支持一键自动安装,请按上方备注 / 命令手动处理
              </div>
            </template>
          </a-alert>

          <a-alert
            v-else-if="embPreflightOk === true"
            type="success"
            show-icon
            class="mt-2"
            :message="`运行时依赖全部就绪,可正常启动 onnxruntime`"
          />

          <div v-if="embInstallProgress?.running || embInstallProgress?.ended_at" class="install-progress mt-3">
            <div class="install-progress-head">
              <span v-if="embInstallProgress.running"><a-spin size="small" /> 安装中...</span>
              <span v-else-if="embInstallProgress.success" class="ok">✅ 安装成功</span>
              <span v-else class="err">❌ 安装失败</span>
              <span v-if="embInstallProgress.started_at" class="muted ml-2">{{ formatDateTime(embInstallProgress.started_at) }}</span>
            </div>
            <pre v-if="embInstallProgress.output" class="install-output">{{ embInstallProgress.output }}</pre>
            <div v-if="embInstallProgress.error" class="install-err">{{ embInstallProgress.error }}</div>
            <div v-if="embInstallProgress.success" class="muted mt-1">
              👉 现在可以回到"内置 Embedding 模型"卡点"重新安装"再尝试加载模型。
            </div>
          </div>
        </div>
          </a-card>
        </a-tab-pane>

        <!-- ── 自有域名 HTTPS:一键全自动装置(stock nginx 变量证书 + acme 自动签 + 对账) ── -->
        <a-tab-pane key="domain" tab="自有域名 HTTPS">
          <a-card class="status-card" size="small">
            <template #title>
              <span class="card-title"><SafetyCertificateOutlined /> 自有域名 HTTPS 一键装置</span>
            </template>
            <template #extra>
              <a-space>
                <a-tag :color="cdReady ? 'green' : 'orange'">{{ cdReady ? '已就绪' : '待配置' }}</a-tag>
                <a-button size="small" :loading="cdChecking" @click="onCdPreflight">
                  <template #icon><ReloadOutlined /></template>
                  重新检测
                </a-button>
                <a-button type="primary" size="small" :loading="cdProvisioning" :disabled="!cdCanProvision" @click="onCdProvision">
                  <template #icon><ThunderboltOutlined /></template>
                  一键配置
                </a-button>
              </a-space>
            </template>

            <div class="chromium-body">
              <div class="chromium-info">
                <div class="kv-grid">
                  <div>
                    <span class="lbl">ACME 邮箱</span>
                    <div class="gh-proxy-cell">
                      <div class="gh-proxy-input">
                        <div class="gh-proxy-input-field">
                          <a-input v-model:value="cdEmail" size="small" placeholder="Let's Encrypt 注册邮箱,如 ops@yourdomain.com" />
                        </div>
                      </div>
                      <div class="gh-proxy-hint">证书过期提醒发到这里;Let's Encrypt 注册必填。</div>
                    </div>
                  </div>
                  <div>
                    <span class="lbl">CNAME 靶点</span>
                    <div class="gh-proxy-cell">
                      <div class="gh-proxy-input">
                        <div class="gh-proxy-input-field">
                          <a-input v-model:value="cdTarget" size="small" placeholder="如 cname.你的主域;客户把自有域名 CNAME 指向它" />
                        </div>
                      </div>
                      <div class="gh-proxy-hint">在 DNS 商把该域名的 A 记录指向本机公网 IP(唯一需手动的一步)。</div>
                    </div>
                  </div>
                </div>

                <div v-if="cdPre" class="chromium-msg">
                  {{ cdPre.os }} · {{ cdPre.baota ? '宝塔' : '非宝塔' }} · {{ cdPre.root ? 'root' : '非 root' }}
                  · nginx <code>{{ cdPre.nginx_bin || '未找到' }}</code>
                  · 包含目录 <code>{{ cdPre.include_dir || '未找到' }}</code>
                </div>

                <ul v-if="cdPre" class="cd-checks">
                  <li v-for="ck in cdPre.checks" :key="ck.key">
                    <component
                      :is="ck.ok ? CheckCircleFilled : (ck.fixable ? ExclamationCircleFilled : CloseCircleFilled)"
                      class="cd-ic"
                      :class="ck.ok ? 'g' : (ck.fixable ? 'o' : 'r')"
                    />
                    <span class="cd-label">{{ ck.label }}</span>
                    <span class="cd-detail">{{ ck.detail }}</span>
                  </li>
                </ul>
              </div>

              <div class="chromium-help">
                <p><b>它做什么</b>:把客户自有域名的 nginx 站点(变量证书)写进 Web 服务器、建好证书/验证目录与权限、装 acme.sh 自动签发/续期、并即时启用域名对账。<b>零重启生效</b>。</p>
                <p><b>你要做的</b>:① 填上面两项 → 点「一键配置」;② 在 DNS 商把 <b>CNAME 靶点</b> 的 A 记录指向本机公网 IP;③ 告诉客户把自有域名 <b>CNAME</b> 到该靶点(勿用根域)。</p>
                <p>之后客户域名一经验证/发布,后端自动接管 nginx 并签发证书,全程无需人工。</p>
              </div>
            </div>

            <a-alert v-if="cdNotes.length" type="info" show-icon class="mt-3" message="本次配置结果">
              <template #description>
                <ul class="cd-notes">
                  <li v-for="(n, i) in cdNotes" :key="i">{{ n }}</li>
                </ul>
              </template>
            </a-alert>

            <div v-if="cdProg && (cdProg.running || cdProg.ended_at)" class="install-progress mt-3">
              <div class="install-progress-head">
                <span v-if="cdProg.running"><a-spin size="small" /> 安装 acme 中...</span>
                <span v-else-if="cdProg.success" class="ok">✅ acme 安装成功(自动签发/续期已就绪)</span>
                <span v-else class="err">❌ acme 安装失败</span>
                <span v-if="cdProg.started_at" class="muted ml-2">{{ formatDateTime(cdProg.started_at) }}</span>
              </div>
              <pre v-if="cdProg.output" class="install-output">{{ cdProg.output }}</pre>
              <div v-if="cdProg.error" class="install-err">{{ cdProg.error }}</div>
            </div>
          </a-card>
        </a-tab-pane>
      </a-tabs>

    </a-spin>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import {
  ReloadOutlined,
  DatabaseOutlined,
  CloudServerOutlined,
  ChromeOutlined,
  ThunderboltOutlined,
  CodeOutlined,
  AppstoreOutlined,
  DownloadOutlined,
  ToolOutlined,
  CopyOutlined,
  ApiOutlined,
  RobotOutlined,
  CloudDownloadOutlined,
  SafetyCertificateOutlined,
  CheckCircleFilled,
  CloseCircleFilled,
  ExclamationCircleFilled,
} from '@ant-design/icons-vue'
import {
  sysStatusApi,
  type SysStatusResp,
  type ChromiumPreflight,
  type EmbedderPreflight,
  type InstallProgress,
  type CustomDomainPreflight,
} from '@/api/sysstatus'
import { browserApi, type PyBrowserStats, type PyDistStatus } from '@/api/browser'
import { useServerStore } from '@/stores/server'
import { formatDateTime } from '@/utils/dateTime'

// node 形态:embedder 卡片提示「可从中心拉取模型」。
const srv = useServerStore()

const loading = ref(false)
const reinstalling = ref(false)
const data = ref<SysStatusResp | null>(null)

// ── geo-pybrowser 独立浏览器服务状态(复用「浏览器引擎」页同一运维端点;5s 轮询)──────────
// 端点设计为「未启用/不健康只回 {enabled,healthy} 绝不 500」,故此处稳定渲染三态。
const pyStats = ref<PyBrowserStats | null>(null)
let pyTimer: ReturnType<typeof setInterval> | null = null
const pyPool = computed(() => pyStats.value?.pool ?? null)
async function loadPyStats() {
  try {
    const { data: d } = await browserApi.stats()
    pyStats.value = d
  } catch {
    // 探针失败保留旧值,避免闪烁(client 拦截器已统一提示)
  }
}
const pyTone = computed<'ok' | 'warn' | 'neutral'>(() => {
  const s = pyStats.value
  if (!s || !s.enabled) return 'neutral'
  return s.healthy ? 'ok' : 'warn'
})
const pyStateLabel = computed(() => {
  const s = pyStats.value
  if (!s) return '加载中…'
  if (!s.enabled) return '未启用'
  return s.healthy ? '健康' : '不健康·回落'
})
const pyTagColor = computed(() => {
  const s = pyStats.value
  if (!s || !s.enabled) return 'default'
  return s.healthy ? 'green' : 'orange'
})

// ── geo-pybrowser 二进制「运行期获取/更新」状态机(节点从中心拉取 Python 引擎)──────────
// 平时随 pyTimer(5s)刷;进行中(检查/下载/校验/解压)切到 1.5s 快轮询,结束即停。
const pyDist = ref<PyDistStatus | null>(null)
const pyRefreshing = ref(false)
let pyDistTimer: ReturnType<typeof setInterval> | null = null

async function loadPyDist() {
  try {
    const { data } = await browserApi.distStatus()
    pyDist.value = data.dist
  } catch {
    // 探针失败保留旧值(client 拦截器已统一提示)
  }
}

// 进行中(非终态):需快轮询并展示进度条/阶段文案。
const pyDistBusy = computed(() => {
  const st = pyDist.value?.state
  return st === 'checking' || st === 'downloading' || st === 'verifying' || st === 'extracting'
})
const pyDistDownloading = computed(() => pyDist.value?.state === 'downloading')
// 下载中且总大小已知 → 显示真实百分比/字节;total 未知(分块编码等)则降级为不确定态(满幅流动条,
// 不显示恒定 0%),避免观感像卡死。
const pyDistHasProgress = computed(() => pyDistDownloading.value && (pyDist.value?.total ?? 0) > 0)

const pyDistLabel = computed(() => {
  const st = pyDist.value?.state
  return ({
    idle: '未获取',
    checking: '检查中…',
    downloading: '下载中…',
    verifying: '校验中…',
    extracting: '解压中…',
    ready: '就绪',
    failed: '失败',
  } as Record<string, string>)[st || 'idle'] || '未知'
})
const pyDistTagColor = computed(() => {
  const st = pyDist.value?.state
  return ({
    idle: 'default',
    checking: 'processing',
    downloading: 'processing',
    verifying: 'processing',
    extracting: 'processing',
    ready: 'green',
    failed: 'red',
  } as Record<string, string>)[st || 'idle']
})
const pyDistSourceLabel = computed(() => {
  const src = pyDist.value?.source
  return ({
    explicit: '显式指定路径',
    cache: '本地缓存',
    local_archive: '随包本地 archive',
    central: '中心(license 拉取)',
    dist_url: '中心(URL)',
    external: '外部模式',
  } as Record<string, string>)[src || ''] || src || '—'
})

async function onPyRefresh() {
  pyRefreshing.value = true
  try {
    await browserApi.refreshDist()
    message.success('已触发检查/重拉,进度会在卡片中实时更新')
    await loadPyDist()
    ensurePyDistPolling()
  } catch (e) {
    console.error(e)
  } finally {
    pyRefreshing.value = false
  }
}

// 进行中时 1.5s 快轮询 dist-status;结束(就绪/失败)即停。子进程刚就绪顺带刷一次池统计。
function ensurePyDistPolling() {
  if (pyDistTimer) return
  pyDistTimer = setInterval(async () => {
    await loadPyDist()
    if (!pyDistBusy.value) {
      if (pyDistTimer) {
        clearInterval(pyDistTimer)
        pyDistTimer = null
      }
      loadPyStats() // 拉取收尾后刷新池/健康
    }
  }, 1500)
}

// 信息分区 tab:infra=基础设施 / runtime=运行时 / browser=测效果·浏览器。默认停在「基础设施」。
// hero 健康灯点击会改写这个值,从而切到对应 tab。
const activeTab = ref<'infra' | 'runtime' | 'browser'>('infra')

const preflight = ref<ChromiumPreflight | null>(null)
const checking = ref(false)
const installProgress = ref<InstallProgress | null>(null)
let depsPollTimer: ReturnType<typeof setInterval> | null = null

const preflightOk = computed<boolean | null>(() => {
  if (!preflight.value) return null
  return preflight.value.ok
})

let pollTimer: ReturnType<typeof setInterval> | null = null

const dbOk = computed(() => !!data.value?.db?.ok)
const redisOk = computed(() => !!data.value?.redis?.ok)
const chromiumStateLabel = computed(() => {
  const s = data.value?.chromium?.state
  return ({
    idle: '未检测',
    probing: '探测中…',
    downloading: '下载中…',
    ready: '就绪',
    failed: '失败',
  } as Record<string, string>)[s || 'idle'] || '未知'
})
const chromiumTagColor = computed(() => {
  const s = data.value?.chromium?.state
  return ({
    idle: 'default',
    probing: 'processing',
    downloading: 'processing',
    ready: 'green',
    failed: 'red',
  } as Record<string, string>)[s || 'idle']
})
const chromiumTone = computed<'ok' | 'warn' | 'err' | 'neutral'>(() => {
  const s = data.value?.chromium?.state
  if (s === 'ready') return 'ok'
  if (s === 'failed') return 'err'
  if (s === 'probing' || s === 'downloading') return 'warn'
  return 'neutral'
})
const isInProgress = computed(() => {
  const s = data.value?.chromium?.state
  return s === 'probing' || s === 'downloading'
})

function pillTone(ok: boolean): 'ok' | 'err' {
  return ok ? 'ok' : 'err'
}

function sourceLabel(s?: string): string {
  return ({
    explicit: '环境变量 / 配置指定',
    system: '系统已装 Chrome',
    npm: '国内 npmmirror 镜像',
    google: '官方 google 镜像',
    downloaded: '已自动下载',
  } as Record<string, string>)[s || ''] || s || '尚未检测'
}

async function reload() {
  loading.value = true
  try {
    const [{ data: d }] = await Promise.all([sysStatusApi.get(), loadPyStats(), loadPyDist()])
    data.value = d
  } finally {
    loading.value = false
  }
}

async function onPreflight() {
  checking.value = true
  try {
    const { data: pre } = await sysStatusApi.preflightChromium()
    preflight.value = pre
  } catch (e) {
    console.error(e)
  } finally {
    checking.value = false
  }
}

async function onInstallDeps() {
  if (!preflight.value || preflight.value.ok) return
  try {
    await sysStatusApi.installChromiumDeps()
    message.info('已触发后台安装,进度会在下方显示')
    installProgress.value = { running: true, success: false }
    startDepsPolling()
  } catch (e) {
    console.error(e)
  }
}

function startDepsPolling() {
  if (depsPollTimer) return
  depsPollTimer = setInterval(async () => {
    try {
      const { data: p } = await sysStatusApi.installDepsProgress()
      installProgress.value = p
      if (!p.running) {
        if (depsPollTimer) {
          clearInterval(depsPollTimer)
          depsPollTimer = null
        }
        // 安装结束后自动重新做一次依赖检测
        if (p.success) {
          await onPreflight()
        }
      }
    } catch (e) {
      console.error(e)
    }
  }, 2000)
}

function copyInstallCmd() {
  if (!preflight.value?.install_cmd) return
  navigator.clipboard.writeText(preflight.value.install_cmd).then(
    () => message.success('已复制,粘贴到服务器 shell 执行'),
    () => message.error('复制失败,请手动选择文本'),
  )
}

async function onReinstall() {
  reinstalling.value = true
  try {
    await sysStatusApi.reinstallChromium()
    message.success('已触发后台重装,进度会在卡片中实时更新')
  } catch (e) {
    console.error(e)
  } finally {
    reinstalling.value = false
    // 立即开始 3s 轮询
    startPolling()
  }
}

function startPolling() {
  if (pollTimer) return
  pollTimer = setInterval(() => {
    if (isInProgress.value || embInProgress.value) {
      reload()
    } else if (pollTimer) {
      clearInterval(pollTimer)
      pollTimer = null
    }
  }, 3000)
}

// ── 内置 Embedding 模型(完全平行 Chromium 那套) ───────────────────────────────
const embPreflight = ref<EmbedderPreflight | null>(null)
const embChecking = ref(false)
const embReinstalling = ref(false)
const embInstallProgress = ref<InstallProgress | null>(null)
let embDepsPollTimer: ReturnType<typeof setInterval> | null = null

// embedder 三个可配 URL/host(GH 加速器 + 模型 URL + onnxruntime URL)
// 共用一套输入 + 保存 + 重置 UI,通过 field.key 路由到对应 settings。
type EmbedderSettingKey = 'gh_proxy_host' | 'model_url' | 'onnxruntime_url'
interface EmbedderSettingField {
  key: EmbedderSettingKey
  label: string
  placeholder: string
  hint: string
}

const embedderSettingFields = computed<EmbedderSettingField[]>(() => {
  // 节点不暴露下载源配置:模型直接从中心拉取(后端 EmbedderSetSetting 亦对节点 403 兜底)。
  if (srv.isNode) return []
  return [
    {
      key: 'gh_proxy_host',
      label: 'GitHub 加速器',
      placeholder: data.value?.embedder?.gh_proxy_host_default || 'https://cdn.gh-proxy.org',
      hint: '下载 onnxruntime 时拼成 <code>&lt;host&gt;/&lt;github url&gt;</code>。' +
        '常用:<code>https://cdn.gh-proxy.org</code>、<code>https://mirror.ghproxy.com</code>。',
    },
    {
      key: 'model_url',
      label: '模型 URL',
      placeholder: '留空 = 用 Qdrant 官方 GCS(国内通常超时)',
      hint: '国内服务器请把 <code>fast-bge-small-zh-v1.5.tar.gz</code> 上传到自家 OSS,填完整 URL。' +
        '必须是 fastembed .tar.gz 打包格式,解压后顶层目录 <code>fast-bge-small-zh-v1.5/</code>。',
    },
    {
      key: 'onnxruntime_url',
      label: 'onnxruntime URL',
      placeholder: '留空 = 走 GitHub release + 上方加速器(推荐)',
      hint: '只在 GitHub 完全不通 / 走内网镜像时填。值是完整 .tgz(linux/mac) 或 .zip(windows) 直链。',
    },
  ]
})

// 输入框 v-model 反向同步:用户改完点保存才落库。空字符串 = "用默认值"。
const embedderSettingInputs = ref<Record<EmbedderSettingKey, string>>({
  gh_proxy_host: '',
  model_url: '',
  onnxruntime_url: '',
})
const savingEmbedderKey = ref<EmbedderSettingKey | ''>('')

// 监听后端 status 把当前持久化值灌进输入框,但只在用户未编辑时(避免覆盖输入到一半的内容)
function syncEmbedderInput(key: EmbedderSettingKey, backendVal: string | undefined, oldVal: string | undefined) {
  if (srv.isNode) return // 节点不展示这些输入框,不必维护其同步状态
  if (backendVal === undefined) return
  const cur = embedderSettingInputs.value[key]
  if (cur === '' || cur === (oldVal || '')) {
    embedderSettingInputs.value[key] = backendVal || ''
  }
}
watch(() => data.value?.embedder?.gh_proxy_host,    (v, old) => syncEmbedderInput('gh_proxy_host', v, old),    { immediate: true })
watch(() => data.value?.embedder?.model_url,        (v, old) => syncEmbedderInput('model_url', v, old),        { immediate: true })
watch(() => data.value?.embedder?.onnxruntime_url,  (v, old) => syncEmbedderInput('onnxruntime_url', v, old),  { immediate: true })

async function onSaveEmbedderSetting(key: EmbedderSettingKey) {
  const value = embedderSettingInputs.value[key].trim()
  if (value && !/^https?:\/\//.test(value)) {
    message.error('必须以 https:// 或 http:// 开头')
    return
  }
  savingEmbedderKey.value = key
  try {
    const { data: res } = await sysStatusApi.setEmbedderSetting(key, value)
    if (res.auto_triggered) {
      message.success('已保存并自动开始安装,进度会在卡片中实时更新')
      startPolling()
    } else {
      message.success(value ? `已保存,生效值:${res.effective}` : '已重置为默认')
    }
    await reload()
  } catch (e) {
    console.error(e)
  } finally {
    savingEmbedderKey.value = ''
  }
}

async function onResetEmbedderSetting(key: EmbedderSettingKey) {
  embedderSettingInputs.value[key] = ''
  await onSaveEmbedderSetting(key)
}

const embPreflightOk = computed<boolean | null>(() => {
  if (!embPreflight.value) return null
  return embPreflight.value.ok
})
const embedderStateLabel = computed(() => {
  const s = data.value?.embedder?.state
  return ({
    idle: '未检测',
    probing: '探测中…',
    downloading: '下载中…',
    ready: '就绪',
    failed: '失败',
    needs_config: '待配置',
  } as Record<string, string>)[s || 'idle'] || '未知'
})
const embedderTagColor = computed(() => {
  const s = data.value?.embedder?.state
  return ({
    idle: 'default',
    probing: 'processing',
    downloading: 'processing',
    ready: 'green',
    failed: 'red',
    needs_config: 'orange',
  } as Record<string, string>)[s || 'idle']
})
const embInProgress = computed(() => {
  const s = data.value?.embedder?.state
  return s === 'probing' || s === 'downloading'
})
const embedderTone = computed<'ok' | 'warn' | 'err' | 'neutral'>(() => {
  const s = data.value?.embedder?.state
  if (s === 'ready') return 'ok'
  if (s === 'failed') return 'err'
  if (s === 'needs_config') return 'warn'
  if (s === 'probing' || s === 'downloading') return 'warn'
  return 'neutral'
})

function humanBytes(n: number): string {
  if (!n || n < 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

async function onEmbReinstall() {
  embReinstalling.value = true
  try {
    await sysStatusApi.reinstallEmbedder()
    message.success('已触发后台重装,进度会在卡片中实时更新')
  } catch (e) {
    console.error(e)
  } finally {
    embReinstalling.value = false
    startPolling()
  }
}

async function onEmbPreflight() {
  embChecking.value = true
  try {
    const { data: pre } = await sysStatusApi.preflightEmbedder()
    embPreflight.value = pre
  } catch (e) {
    console.error(e)
  } finally {
    embChecking.value = false
  }
}

async function onEmbInstallDeps() {
  if (!embPreflight.value || embPreflight.value.ok) return
  try {
    await sysStatusApi.installEmbedderDeps()
    message.info('已触发后台安装,进度会在下方显示')
    embInstallProgress.value = { running: true, success: false }
    startEmbDepsPolling()
  } catch (e) {
    console.error(e)
  }
}

function startEmbDepsPolling() {
  if (embDepsPollTimer) return
  embDepsPollTimer = setInterval(async () => {
    try {
      const { data: p } = await sysStatusApi.embedderInstallDepsProgress()
      embInstallProgress.value = p
      if (!p.running) {
        if (embDepsPollTimer) {
          clearInterval(embDepsPollTimer)
          embDepsPollTimer = null
        }
        if (p.success) {
          await onEmbPreflight()
        }
      }
    } catch (e) {
      console.error(e)
    }
  }, 2000)
}

function copyEmbInstallCmd() {
  if (!embPreflight.value?.install_cmd) return
  navigator.clipboard.writeText(embPreflight.value.install_cmd).then(
    () => message.success('已复制,粘贴到服务器 shell 执行'),
    () => message.error('复制失败,请手动选择文本'),
  )
}

// ── 自有域名 HTTPS 一键装置 ────────────────────────────────────────────────────
const cdPre = ref<CustomDomainPreflight | null>(null)
const cdChecking = ref(false)
const cdProvisioning = ref(false)
const cdEmail = ref('')
const cdTarget = ref('')
const cdNotes = ref<string[]>([])
const cdProg = ref<InstallProgress | null>(null)
let cdProgTimer: ReturnType<typeof setInterval> | null = null

const cdReady = computed(() => !!cdPre.value?.all_ready)
// 只要本机有 nginx + 自动包含目录(即 Linux 宝塔/标准 nginx)就能一键;Windows 下二者为空 → 禁用。
const cdCanProvision = computed(() => !!cdPre.value?.nginx_bin && !!cdPre.value?.include_dir)

async function onCdPreflight() {
  cdChecking.value = true
  try {
    const { data } = await sysStatusApi.preflightCustomDomain()
    cdPre.value = data
    // 回填输入框(仅当用户未编辑时,避免覆盖输入到一半的内容)
    if (!cdEmail.value) cdEmail.value = data.acme_email || ''
    if (!cdTarget.value) cdTarget.value = data.cname_target || ''
  } catch (e) {
    console.error(e)
  } finally {
    cdChecking.value = false
  }
}

async function onCdProvision() {
  cdProvisioning.value = true
  try {
    const { data } = await sysStatusApi.provisionCustomDomain({
      acme_email: cdEmail.value.trim(),
      cname_target: cdTarget.value.trim(),
    })
    cdNotes.value = data.notes || []
    message.success('已配置:nginx / 证书目录 / 对账已就绪')
    if (data.acme_setup_started) startCdProgPolling()
    await onCdPreflight()
  } catch (e: any) {
    const msg = e?.response?.data?.error || 'provision 失败'
    message.error(msg)
    if (e?.response?.data?.notes) cdNotes.value = e.response.data.notes
    console.error(e)
  } finally {
    cdProvisioning.value = false
  }
}

function startCdProgPolling() {
  if (cdProgTimer) return
  cdProg.value = { running: true, success: false }
  cdProgTimer = setInterval(async () => {
    try {
      const { data: p } = await sysStatusApi.customDomainProvisionProgress()
      cdProg.value = p
      if (!p.running) {
        if (cdProgTimer) {
          clearInterval(cdProgTimer)
          cdProgTimer = null
        }
      }
    } catch (e) {
      console.error(e)
    }
  }, 2000)
}

onMounted(async () => {
  await reload()
  if (isInProgress.value || embInProgress.value) startPolling()
  // geo-pybrowser 池状态 + 分发状态 5s 轮询(独立于 chromium/embedder 的下载进度轮询)。
  // 进行中(busy)时把 dist 刷新交给 1.5s 快轮询独占——本 5s 轮询不再并发拉 dist,避免两路乱序回写致进度条
  // 短暂回退;非 busy 时本轮负责刷 dist,并在发现转入 busy(如后台自动更新)时升级为 1.5s 快轮询。
  pyTimer = setInterval(() => {
    loadPyStats()
    if (!pyDistBusy.value) {
      loadPyDist().then(() => { if (pyDistBusy.value) ensurePyDistPolling() })
    }
  }, 5000)
  // 若打开页面时分发正进行中(节点首次拉取/换新),立即切到 1.5s 快轮询看进度
  if (pyDistBusy.value) ensurePyDistPolling()
  // 首次自动跑 preflight,让 Chromium / Embedder / 自有域名 各卡都能立刻给出状态
  onPreflight()
  onEmbPreflight()
  onCdPreflight()
})
onBeforeUnmount(() => {
  if (pollTimer) clearInterval(pollTimer)
  if (depsPollTimer) clearInterval(depsPollTimer)
  if (embDepsPollTimer) clearInterval(embDepsPollTimer)
  if (cdProgTimer) clearInterval(cdProgTimer)
  if (pyTimer) clearInterval(pyTimer)
  if (pyDistTimer) clearInterval(pyDistTimer)
})
</script>

<style scoped>
.sys-status {
  padding-bottom: var(--g-space-6);
}

/* hero indicators */
.hero-row {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: var(--g-space-3);
  margin-bottom: var(--g-space-4);
}
.hero-cell {
  display: flex;
  align-items: center;
  gap: var(--g-space-3);
  padding: var(--g-space-4) var(--g-space-5);
  border-radius: var(--g-radius-lg);
  background: var(--g-surface-card);
  border: 1px solid var(--g-border-light);
  border-left: 4px solid var(--g-border-strong);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.04);
  color: inherit;
  font: inherit;
  text-align: left;
}
/* 健康灯可点:加手型光标 + 轻微 hover 反馈,提示用户能点击跳 tab */
.hero-cell--link {
  cursor: pointer;
  transition: box-shadow 0.15s ease, transform 0.15s ease;
}
.hero-cell--link:hover {
  box-shadow: 0 2px 8px rgba(15, 23, 42, 0.1);
  transform: translateY(-1px);
}
.hero--ok { border-left-color: #10b981; }
.hero--warn { border-left-color: #f59e0b; }
.hero--err { border-left-color: #ef4444; }
.hero--neutral { border-left-color: var(--g-text-4); }
.hero-icon {
  font-size: 28px;
  color: var(--g-text-3);
}
.hero--ok .hero-icon { color: #10b981; }
.hero--warn .hero-icon { color: #f59e0b; }
.hero--err .hero-icon { color: #ef4444; }
.hero-label {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  letter-spacing: 0.02em;
}
.hero-value {
  font-size: var(--g-fs-md);
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  font-variant-numeric: tabular-nums;
}

/* grid */
.grid-3 {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: var(--g-space-3);
}
@media (max-width: 1400px) {
  .hero-row { grid-template-columns: repeat(3, 1fr); }
}
@media (max-width: 1100px) {
  .grid-3 { grid-template-columns: repeat(2, 1fr); }
  .hero-row { grid-template-columns: repeat(2, 1fr); }
}

/* cards */
.status-card {
  border-radius: var(--g-radius-lg);
}
.status-card :deep(.ant-card-head) {
  min-height: 44px;
  padding: 0 16px;
}
.status-card :deep(.ant-card-body) {
  padding: 16px;
}
.card-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: var(--g-fw-semibold);
}

/* kv list */
.kv-list {
  list-style: none;
  padding: 0;
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.kv-list li {
  display: flex;
  justify-content: space-between;
  font-size: var(--g-fs-sm);
  align-items: baseline;
}
.kv-list li > span:first-child {
  color: var(--g-text-3);
}
.kv-list code,
.commit,
.time {
  font-family: var(--g-font-mono);
  font-size: var(--g-fs-xs);
  background: var(--g-surface-inset);
  padding: 2px 8px;
  border-radius: 4px;
  color: var(--g-text-1);
}
.commit {
  letter-spacing: 0.04em;
}
.time { color: var(--g-text-2); background: transparent; padding: 0; }

/* schema */
.schema-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.schema-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: var(--g-fs-sm);
}
.lbl { color: var(--g-text-3); }
.err { color: #b91c1c; }

/* pool */
.pool-grid {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: var(--g-space-2);
}
.pool-cell {
  text-align: center;
  background: var(--g-surface-inset);
  border-radius: var(--g-radius-md);
  padding: 10px 6px;
}
.pool-num {
  font-size: 22px;
  font-weight: var(--g-fw-bold);
  color: var(--g-text-1);
  font-variant-numeric: tabular-nums;
  line-height: 1;
}
.pool-active { color: var(--g-primary); }
.pool-idle { color: var(--g-success); }
.pool-lbl {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 4px;
}

/* worker */
.worker-row {
  display: flex;
  align-items: baseline;
  gap: var(--g-space-2);
}
.worker-big {
  font-size: 36px;
  font-weight: var(--g-fw-bold);
  color: var(--g-primary);
  font-variant-numeric: tabular-nums;
  line-height: 1;
}
.worker-cap {
  color: var(--g-text-3);
  font-size: var(--g-fs-sm);
}

/* chromium */
.chromium-body {
  display: grid;
  grid-template-columns: 1.5fr 1fr;
  gap: var(--g-space-4);
}
@media (max-width: 800px) {
  .chromium-body { grid-template-columns: 1fr; }
}
.chromium-info {
  min-width: 0;
}
.kv-grid {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.kv-grid > div {
  display: grid;
  /* label 列加宽到 120px,容纳 "GitHub 加速器" / "onnxruntime URL" 这种长 label 不换行 */
  grid-template-columns: 120px 1fr;
  gap: var(--g-space-2);
  font-size: var(--g-fs-sm);
  align-items: start;
}
.kv-grid > div > .lbl {
  /* 输入框是 small size,label 跟它顶部对齐而不是 baseline,看着更整齐 */
  padding-top: 4px;
}

/* GitHub 加速器行:label(80px) + 右侧 cell(撑满 1fr) */
.gh-proxy-row > .gh-proxy-cell {
  min-width: 0;
}
/* input + 按钮一行;input 在 .gh-proxy-input-field 里宽 100%,按钮自然撑开 */
.gh-proxy-input {
  display: flex;
  gap: 8px;
  align-items: center;
}
.gh-proxy-input-field {
  flex: 1;
  min-width: 0;
}
.gh-proxy-input-field :deep(.ant-input),
.gh-proxy-input-field :deep(.ant-input-affix-wrapper) {
  width: 100%;
}
.gh-proxy-input :deep(.ant-btn) {
  flex-shrink: 0;
}
.gh-proxy-hint {
  margin-top: 6px;
  font-size: 11px;
  color: var(--g-text-3);
  line-height: 1.6;
}
.gh-proxy-hint code {
  font-family: var(--g-font-mono);
  background: var(--g-surface-inset);
  padding: 1px 6px;
  border-radius: 3px;
  font-size: 10px;
}
.path {
  font-family: var(--g-font-mono);
  font-size: var(--g-fs-xs);
  background: var(--g-surface-inset);
  padding: 2px 8px;
  border-radius: 4px;
  word-break: break-all;
  color: var(--g-text-1);
}
.val { color: var(--g-text-1); }
.chromium-msg {
  margin-top: var(--g-space-2);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  padding: 6px 10px;
  background: var(--g-surface-inset);
  border-radius: var(--g-radius-md);
}
.chromium-msg.err { background: #fef2f2; color: #b91c1c; }
.chromium-help {
  padding: var(--g-space-3);
  background: var(--g-surface-inset);
  border-radius: var(--g-radius-md);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.chromium-help p { margin: 0 0 6px; line-height: 1.6; }
.chromium-help p:last-child { margin-bottom: 0; }

/* misc */
.card-foot {
  margin-top: var(--g-space-2);
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
}
.muted { color: var(--g-text-3); font-size: var(--g-fs-sm); }
.mt-2 { margin-top: 8px; }
.mt-3 { margin-top: 12px; }
.mb-3 { margin-bottom: 12px; }
.ml-2 { margin-left: 8px; }

/* 依赖检测区块 */
.deps-section {
  margin-top: var(--g-space-2);
}
.deps-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: var(--g-space-3);
  flex-wrap: wrap;
}
.deps-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: var(--g-fw-semibold);
  font-size: var(--g-fs-md);
}
.deps-sub {
  font-size: var(--g-fs-xs);
  color: var(--g-text-3);
  margin-top: 4px;
}
.warn-text { color: #f59e0b; font-weight: 500; }
.missing-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
  margin-bottom: 10px;
}
.missing-tag {
  font-family: var(--g-font-mono);
  font-size: 11px !important;
}
.install-cmd-wrap {
  margin-top: 10px;
  border-radius: var(--g-radius-md);
  background: var(--g-terminal-bg);
  padding: 12px;
}
.install-cmd-label {
  display: flex;
  justify-content: space-between;
  align-items: center;
  color: var(--g-terminal-muted);
  font-size: var(--g-fs-xs);
  margin-bottom: 6px;
}
.install-cmd-label :deep(.ant-btn) {
  color: var(--g-terminal-muted) !important;
}
.install-cmd-label :deep(.ant-btn:hover) {
  color: #fff !important;
}
.install-cmd {
  font-family: var(--g-font-mono);
  font-size: 12px;
  color: var(--g-terminal-text);
  margin: 0;
  white-space: pre-wrap;
  word-break: break-all;
  line-height: 1.6;
}
.install-progress {
  background: var(--g-surface-inset);
  border-radius: var(--g-radius-md);
  padding: 12px;
}
.install-progress-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: var(--g-fw-medium);
  margin-bottom: 8px;
}
.install-progress-head .ok { color: #10b981; }
.install-progress-head .err { color: #ef4444; }
.install-output {
  font-family: var(--g-font-mono);
  font-size: 11px;
  background: var(--g-terminal-bg);
  color: var(--g-terminal-text);
  padding: 10px;
  border-radius: var(--g-radius-md);
  max-height: 280px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-all;
  margin: 0;
}
.install-err {
  color: #b91c1c;
  background: #fef2f2;
  padding: 8px 12px;
  border-radius: var(--g-radius-md);
  font-size: var(--g-fs-sm);
  margin-top: 8px;
  white-space: pre-wrap;
}
.mt-1 { margin-top: 4px; }

/* 自有域名 HTTPS 检测清单 */
.cd-checks {
  list-style: none;
  padding: 0;
  margin: 12px 0 0;
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.cd-checks li {
  display: grid;
  grid-template-columns: 18px 130px 1fr;
  align-items: start;
  gap: 8px;
  font-size: var(--g-fs-sm);
}
.cd-ic { font-size: 15px; margin-top: 2px; }
.cd-ic.g { color: #10b981; }
.cd-ic.o { color: #f59e0b; }
.cd-ic.r { color: #ef4444; }
.cd-label { color: var(--g-text-1); font-weight: var(--g-fw-medium); }
.cd-detail { color: var(--g-text-3); word-break: break-all; }
.cd-detail code,
.chromium-msg code {
  font-family: var(--g-font-mono);
  font-size: 11px;
  background: var(--g-surface-inset);
  padding: 1px 5px;
  border-radius: 3px;
}
.cd-notes {
  margin: 0;
  padding-left: 18px;
  font-size: var(--g-fs-sm);
  line-height: 1.7;
}
</style>
