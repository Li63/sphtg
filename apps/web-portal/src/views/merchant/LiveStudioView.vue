<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>实景无人直播工作台（电脑伴侣 + 安卓实景助手双模式）</h2>
        <div class="page-subtitle">复用成熟四级播控与百炼/声音克隆引擎，支持多门店场景隔离、3 种插播策略、回复演练台与 4 项分项算力明细</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="openOverlay('vertical', 'green', 'bottom', 1)">打开 9:16 绿幕字幕屏</button>
        <button class="btn btn-sm" @click="loadAll">刷新直播数据</button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'overview' }" @click="tab = 'overview'">1. 运营中心与设备配对</button>
      <button class="tab-btn" :class="{ active: tab === 'scenes' }" @click="tab = 'scenes'">2. 直播场景（6 平台）</button>
      <button class="tab-btn" :class="{ active: tab === 'config' }" @click="tab = 'config'">3. 直播配置与知识库</button>
      <button class="tab-btn" :class="{ active: tab === 'audio' }" @click="tab = 'audio'">4. 音色克隆与话术组</button>
      <button class="tab-btn" :class="{ active: tab === 'rules' }" @click="tab = 'rules'">5. 商品讲解与关键词</button>
      <button class="tab-btn" :class="{ active: tab === 'test' }" @click="tab = 'test'">6. 评论测试与回复库</button>
      <button class="tab-btn" :class="{ active: tab === 'usage' }" @click="tab = 'usage'">7. AI 用量 4 项明细</button>
    </div>

    <!-- 1. 运营中心与安卓配对 -->
    <div v-if="tab === 'overview'" class="stack">
      <div class="grid-4" v-if="overview">
        <div class="stat-card">
          <div class="stat-label">已配置直播场景</div>
          <div class="stat-value">{{ overview.scene_count ?? scenes.length }}</div>
          <div class="stat-sub">支持抖音/快手/视频号 6 种类型</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">可用音色 / 语音组</div>
          <div class="stat-value">{{ overview.voice_count ?? voices.length }} / {{ overview.audio_group_count ?? audioGroups.length }}</div>
          <div class="stat-sub">含百炼内置与 15 秒声音克隆</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">关键词组 / 直播商品</div>
          <div class="stat-value">{{ overview.keyword_group_count ?? keywordGroups.length }} / {{ overview.product_count ?? products.length }}</div>
          <div class="stat-sub">规则优先于大模型，降低算力消耗</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">近期智能调用 / 复用</div>
          <div class="stat-value mono">{{ overview.total_calls ?? 0 }} / {{ overview.reuse_hits ?? 0 }}</div>
          <div class="stat-sub">重复提问复用回复库，零重复调模型</div>
        </div>
      </div>

      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">安卓实景直播助手 · 设备配对（门店手机现场播音）</div>
          <div class="field-hint">
            电脑端用于编排话术与测试，展厅开播时在安卓手机打开「来客实景直播助手」输入下方配对信息即可拉取完整语音包并通过 WebSocket 实时答复观众提问。
          </div>
          <div class="row">
            <select v-model.number="pairSceneId" class="select" style="flex: 1">
              <option v-if="!scenes.length" :value="0" disabled>暂无直播场景，请先到「2. 直播场景」创建</option>
              <option v-for="s in scenes" :key="s.id" :value="s.id">{{ s.name }} ({{ platformLabel(s.platform_type) }})</option>
            </select>
            <button class="btn btn-primary" :disabled="!scenes.length" @click="pairDevice">生成安卓配对令牌</button>
          </div>
          <div v-if="pairInfo" class="alert alert-info mono" style="word-break: break-all">
            <div>Scene ID: {{ pairInfo.scene_id }}</div>
            <div>Device Token: {{ pairInfo.device_token }}</div>
            <div>Bundle URL: {{ pairInfo.bundle_url }}</div>
            <div>WebSocket: {{ pairInfo.ws_url }}</div>
          </div>
        </div>

        <div class="card stack">
          <div class="card-title">电脑伴侣模式（复用既有 OBS / 抖音直播伴侣套件）</div>
          <div class="field-hint">
            电脑开播可搭配内置 Chrome 弹幕扩展（位于工程目录 apps/pc-live-extension）与独立字幕屏，支持 9:16 竖屏透明与无绿边绿幕抠像，并采用只读字幕令牌保障安全。
          </div>
          <div class="row">
            <button class="btn btn-sm" @click="openOverlay('vertical', 'transparent', 'bottom', 0)">9:16 透明字幕屏</button>
            <button class="btn btn-sm" @click="openOverlay('vertical', 'green', 'bottom', 0)">9:16 绿幕抠像屏</button>
            <button class="btn btn-sm" @click="openOverlay('horizontal', 'dark', 'bottom', 1)">横屏深色调试屏</button>
          </div>
        </div>
      </div>
    </div>

    <!-- 2. 直播场景 -->
    <div v-if="tab === 'scenes'" class="stack">
      <div class="card">
        <div class="card-title">
          <span>直播场景列表（至少绑定 1 个话术语音组或商品讲解）</span>
          <button class="btn btn-primary btn-sm" @click="openCreateScene">新建场景</button>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>场景名称</th><th>平台与直播类型</th><th>话术播放 / 组间隔</th><th>插播模式</th><th>AI 自动回复</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="s in scenes" :key="s.id">
                <td><strong>{{ s.name }}</strong><div class="field-hint">{{ s.remark || '-' }}</div></td>
                <td><span class="badge badge-blue">{{ platformLabel(s.platform_type) }}</span></td>
                <td class="mono">{{ s.play_mode === 'random' ? '随机' : '顺序' }} · 间隔 {{ s.group_interval_sec }}s</td>
                <td><span class="badge badge-gray">{{ interruptLabel(s.interrupt_mode) }}</span></td>
                <td><span class="badge" :class="s.ai_reply_enabled ? 'badge-green' : 'badge-gray'">{{ s.ai_reply_enabled ? '开启 AI 问答' : '仅关键词规则' }}</span></td>
                <td><span class="badge" :class="s.enabled ? 'badge-green' : 'badge-gray'">{{ s.enabled ? '已启用' : '已停用' }}</span></td>
                <td>
                  <div class="row">
                    <button class="btn btn-sm" @click="openEditScene(s)">配置</button>
                    <button class="btn btn-sm" @click="copyScene(s.id)">复制</button>
                    <button class="btn btn-sm btn-soft" @click="deleteScene(s.id)">删除</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!scenes.length"><td colspan="7" class="empty-state">暂无直播场景</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-if="showSceneModal" class="modal-mask" @click.self="showSceneModal = false">
        <div class="modal-box">
          <div class="modal-header">
            <h3>{{ editingSceneId ? '配置直播场景' : '新建直播场景' }}</h3>
            <button class="btn btn-sm" @click="showSceneModal = false">关闭</button>
          </div>
          <div class="form-grid">
            <div class="form-field">
              <label>场景名称</label>
              <input v-model="sceneForm.name" class="input" placeholder="如：城东展厅周末样窗讲解" />
            </div>
            <div class="form-field">
              <label>平台与直播类型</label>
              <select v-model="sceneForm.platform_type" class="select">
                <option value="douyin_normal">抖音 · 普通直播</option>
                <option value="douyin_local">抖音 · 本地推</option>
                <option value="douyin_shop">抖音 · 抖店</option>
                <option value="kuaishou_normal">快手 · 普通直播</option>
                <option value="kuaishou_local">快手 · 本地生活</option>
                <option value="channels_normal">视频号 · 普通直播</option>
              </select>
            </div>
            <div class="form-field">
              <label>话术组播放方式</label>
              <select v-model="sceneForm.play_mode" class="select">
                <option value="sequential">顺序播放</option>
                <option value="random">随机播放</option>
              </select>
            </div>
            <div class="form-field">
              <label>话术组间隔（秒，0 表示连续播放）</label>
              <input v-model.number="sceneForm.group_interval_sec" type="number" min="0" class="input mono" />
            </div>
            <div class="form-field">
              <label>观众提问插播时机</label>
              <select v-model="sceneForm.interrupt_mode" class="select">
                <option value="natural_pause">自然换气停顿淡出（推荐）</option>
                <option value="after_clip">讲完当前句再播答复</option>
                <option value="immediate">立即打断插播</option>
              </select>
            </div>
            <div class="form-field">
              <label>备注</label>
              <input v-model="sceneForm.remark" class="input" />
            </div>
            <div class="form-field full">
              <label>关联循环话术语音组（多选）</label>
              <div class="row">
                <label v-for="g in loopGroups" :key="g.id" style="display:flex;align-items:center;gap:4px;font-weight:400">
                  <input type="checkbox" :value="g.id" v-model="sceneForm.script_group_ids" /> {{ g.name }}
                </label>
              </div>
            </div>
            <div class="form-field full">
              <label>关联商品讲解</label>
              <div class="row">
                <label v-for="p in products" :key="p.id" style="display:flex;align-items:center;gap:4px;font-weight:400">
                  <input type="checkbox" :value="p.id" v-model="sceneForm.product_ids" /> #{{ p.position }} {{ p.title }}
                </label>
              </div>
            </div>
            <div class="form-field full">
              <label>关联关键词回复组</label>
              <div class="row">
                <label v-for="k in keywordGroups" :key="k.id" style="display:flex;align-items:center;gap:4px;font-weight:400">
                  <input type="checkbox" :value="k.id" v-model="sceneForm.keyword_group_ids" /> {{ k.name }} (优先级 {{ k.priority }})
                </label>
              </div>
            </div>
            <div class="form-field">
              <label style="display:flex;align-items:center;gap:6px"><input type="checkbox" v-model="sceneForm.enabled" /> 启用场景</label>
            </div>
            <div class="form-field">
              <label style="display:flex;align-items:center;gap:6px"><input type="checkbox" v-model="sceneForm.ai_reply_enabled" /> 开启 AI 自动回复（未命中关键词时启用）</label>
            </div>
          </div>
          <div class="modal-footer">
            <button class="btn" @click="showSceneModal = false">取消</button>
            <button class="btn btn-primary" @click="saveScene">保存配置</button>
          </div>
        </div>
      </div>
    </div>

    <!-- 3. 直播全局配置与知识库 -->
    <div v-if="tab === 'config'" class="card stack">
      <div class="card-title">
        <span>直播全局配置与门店 7 要素知识库</span>
        <div class="row">
          <button class="btn btn-sm" @click="aiPolishKnowledge">AI 整理门店资料（按话术生成计费）</button>
          <button class="btn btn-primary btn-sm" @click="saveLiveConfig">保存直播配置</button>
        </div>
      </div>
      <div class="form-grid">
        <div class="form-field">
          <label>默认播报音色</label>
          <select v-model="liveConfig.voice_spec" class="select">
            <option v-for="v in voices" :key="v.voice_spec" :value="v.voice_spec">{{ v.display_name }} ({{ v.voice_type }})</option>
          </select>
        </div>
        <div class="form-field">
          <label>默认插播策略</label>
          <select v-model="liveConfig.reply_interrupt_mode" class="select">
            <option value="natural_pause">自然换气停顿淡出</option>
            <option value="after_clip">讲完当前句再回答</option>
            <option value="immediate">立即打断</option>
          </select>
        </div>
        <div class="form-field">
          <label>延迟回复（秒）</label>
          <input v-model.number="liveConfig.reply_delay_sec" type="number" min="0" class="input mono" />
        </div>
        <div class="form-field">
          <label>回复字数上限</label>
          <input v-model.number="liveConfig.max_reply_chars" type="number" min="15" max="200" class="input mono" />
        </div>
        <div class="form-field">
          <label>规避匹配方式</label>
          <select v-model="liveConfig.avoid_match_type" class="select">
            <option value="contains">包含匹配</option>
            <option value="exact">精准匹配</option>
          </select>
        </div>
        <div class="form-field">
          <label>规避回复词（逗号分隔）</label>
          <input v-model="avoidInput" class="input" />
        </div>
        <div class="form-field full">
          <label>商家知识资料（无具体价格或档期时严禁编造，自动走兜底回复）</label>
          <textarea v-model="liveConfig.store_knowledge" class="textarea" rows="5"></textarea>
        </div>
        <div class="form-field full">
          <label>回复风格指引</label>
          <input v-model="liveConfig.style_prompt" class="input" />
        </div>
        <div class="form-field full">
          <label>无法回答时的兜底话术</label>
          <input v-model="liveConfig.fallback_reply" class="input" />
        </div>
        <div class="form-field">
          <label style="display:flex;align-items:center;gap:6px"><input type="checkbox" v-model="liveConfig.ai_reply_enabled" /> 全局开启 AI 回复</label>
        </div>
        <div class="form-field">
          <label style="display:flex;align-items:center;gap:6px"><input type="checkbox" v-model="liveConfig.preload_next_audio" /> 提前准备下一条音频</label>
        </div>
      </div>
    </div>

    <!-- 4. 音色克隆与话术组 -->
    <div v-if="tab === 'audio'" class="grid-2">
      <div class="card stack">
        <div class="card-title">
          <span>15 秒声音克隆（正式百炼需上传 3~60s 干净人声 WAV/MP3，离线演示模式可免传）</span>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>专属音色名称</label>
            <input v-model="cloneName" class="input" placeholder="如：张店长原声" />
          </div>
          <div class="form-field">
            <label>上传授权样音（推荐 12~20s 干净人声）</label>
            <input type="file" accept="audio/*" class="input" @change="onCloneFileChange" />
          </div>
        </div>
        <div class="row">
          <span class="field-hint">{{ cloneFile ? `已选样音：${cloneFile.name}` : '未选样音文件（正式百炼模式需上传，Mock 模式可直接演示）' }}</span>
          <div class="spacer"></div>
          <button class="btn btn-primary btn-sm" :disabled="cloneSubmitting" @click="submitCloneVoice">
            {{ cloneSubmitting ? '克隆中...' : '创建克隆音色（按声音克隆计费）' }}
          </button>
        </div>
        <div class="card-title" style="margin-top: 8px">合成讲解语音（按配音计费）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>语音名称</label>
            <input v-model="clipForm.name" class="input" placeholder="如：系统隔音窗迎宾词" />
          </div>
          <div class="form-field">
            <label>语音类型（同组严禁混用）</label>
            <select v-model="clipForm.clip_type" class="select">
              <option value="loop">循环话术</option>
              <option value="product">商品讲解</option>
              <option value="reply">评论回复</option>
            </select>
          </div>
          <div class="form-field full">
            <label>讲解文本</label>
            <textarea v-model="clipForm.text" class="textarea" rows="2"></textarea>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" :disabled="clipSubmitting" @click="createAudioClip">
          {{ clipSubmitting ? '合成中...' : '生成并加入语音库' }}
        </button>

        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>语音名</th><th>类型</th><th>时长</th><th>试听</th></tr></thead>
            <tbody>
              <tr v-for="c in audioClips" :key="c.id">
                <td>{{ c.name }}</td>
                <td><span class="badge badge-blue">{{ c.clip_type }}</span></td>
                <td class="mono">{{ c.duration_ms }} ms</td>
                <td><audio v-if="c.audio_url" :src="c.audio_url" controls style="height: 26px; width: 150px"></audio></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">语音组编排（强校验同类型语音）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>组名称</label>
            <input v-model="groupForm.name" class="input" placeholder="如：样窗循环介绍组" />
          </div>
          <div class="form-field">
            <label>组类型（切换会清空已选项）</label>
            <select v-model="groupForm.clip_type" class="select" @change="groupForm.clip_ids = []">
              <option value="loop">循环话术</option>
              <option value="product">商品讲解</option>
              <option value="reply">评论回复</option>
            </select>
          </div>
          <div class="form-field">
            <label>组内播放方式</label>
            <select v-model="groupForm.play_mode" class="select">
              <option value="sequential">顺序</option>
              <option value="random">随机</option>
            </select>
          </div>
          <div class="form-field full">
            <label>勾选同类型语音</label>
            <div class="row">
              <label v-for="c in audioClips.filter((x) => x.clip_type === groupForm.clip_type)" :key="c.id" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="c.id" v-model="groupForm.clip_ids" /> {{ c.name }}
              </label>
            </div>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createAudioGroup">保存语音组</button>

        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>语音组</th><th>类型</th><th>组内播放</th><th>条数</th></tr></thead>
            <tbody>
              <tr v-for="g in audioGroups" :key="g.id">
                <td><strong>{{ g.name }}</strong></td>
                <td><span class="badge badge-blue">{{ g.clip_type }}</span></td>
                <td>{{ g.play_mode }}</td>
                <td class="mono">{{ (g.clip_ids || []).length }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 5. 商品讲解与关键词 -->
    <div v-if="tab === 'rules'" class="grid-2">
      <div class="card stack">
        <div class="card-title">直播商品序号与讲解语音组</div>
        <div class="form-grid">
          <div class="form-field">
            <label>平台商品序号</label>
            <input v-model.number="prodForm.position" type="number" min="1" class="input mono" />
          </div>
          <div class="form-field">
            <label>商品标题</label>
            <input v-model="prodForm.title" class="input" placeholder="如：三玻两腔系统隔音窗" />
          </div>
          <div class="form-field">
            <label>价格说明</label>
            <input v-model="prodForm.price_text" class="input" placeholder="如：免费上门量尺" />
          </div>
          <div class="form-field">
            <label>关联商品讲解语音组</label>
            <select v-model.number="prodForm.audio_group_id" class="select">
              <option :value="0">未关联</option>
              <option v-for="g in productGroups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </select>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createProduct">添加直播商品</button>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>号位</th><th>商品</th><th>价格文案</th><th>语音组</th></tr></thead>
            <tbody>
              <tr v-for="p in products" :key="p.id">
                <td class="mono">#{{ p.position }}</td>
                <td>{{ p.title }}</td>
                <td>{{ p.price_text }}</td>
                <td class="mono">{{ p.audio_group_id || '-' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">关键词回复组（每组 ≤ 20 词，每词 ≤ 30 字）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>回复组名称</label>
            <input v-model="kwForm.name" class="input" placeholder="如：城东展厅地址咨询" />
          </div>
          <div class="form-field">
            <label>匹配方式 / 优先级（数值越大越优先）</label>
            <div class="row">
              <select v-model="kwForm.match_type" class="select" style="flex: 1">
                <option value="contains">包含匹配</option>
                <option value="exact">精准匹配</option>
              </select>
              <input v-model.number="kwForm.priority" type="number" class="input mono" style="width: 80px" />
            </div>
          </div>
          <div class="form-field full">
            <label>触发关键词（逗号分隔）</label>
            <input v-model="kwWordsInput" class="input" placeholder="地址,在哪,怎么走,停车" />
          </div>
          <div class="form-field full">
            <label>候选回复（每行一条）</label>
            <textarea v-model="kwRepliesInput" class="textarea" rows="2" placeholder="咱们城东展厅在朝阳路88号建材广场二楼，门口免费停车哦！"></textarea>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createKeywordGroup">保存关键词组</button>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>名称</th><th>优先级</th><th>方式</th><th>关键词</th></tr></thead>
            <tbody>
              <tr v-for="k in keywordGroups" :key="k.id">
                <td><strong>{{ k.name }}</strong></td>
                <td class="mono">{{ k.priority }}</td>
                <td>{{ k.match_type }}</td>
                <td class="field-hint">{{ (k.keywords || []).join('、') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 6. 评论测试与智能回复库 -->
    <div v-if="tab === 'test'" class="grid-2">
      <div class="card stack">
        <div class="card-title">开播前评论回复演练台（覆盖 4 类现场核验用例）</div>
        <div class="form-field">
          <label>选择测试场景</label>
          <select v-model.number="testSceneId" class="select">
            <option v-for="s in scenes" :key="s.id" :value="s.id">{{ s.name }} ({{ s.ai_reply_enabled ? 'AI开启' : '仅规则' }})</option>
          </select>
        </div>
        <div class="form-field">
          <label>输入模拟观众评论</label>
          <input v-model="testComment" class="input" placeholder="输入问题测试规则命中、AI 问答或无报价兜底" @keyup.enter="runTestReply" />
        </div>
        <div class="row">
          <button class="btn btn-sm" @click="quickTest('地址在哪里')">试：地址在哪里</button>
          <button class="btn btn-sm" @click="quickTest('星期六能来量窗吗')">试：周六能量窗吗</button>
          <button class="btn btn-sm" @click="quickTest('我家三扇窗装完多少钱')">试：无报价防编造</button>
          <button class="btn btn-sm" @click="quickTest('加微信返现')">试：规避词拦截</button>
          <div class="spacer"></div>
          <button class="btn btn-primary btn-sm" @click="runTestReply">试一下匹配效果</button>
        </div>

        <div v-if="testResult" class="card" style="background: var(--bg-subtle)">
          <div class="row" style="margin-bottom: 8px">
            <span class="badge badge-red">结果状态：{{ testResult.status }}</span>
            <span class="badge badge-blue">调用大模型：{{ testResult.used_llm ? '是' : '否' }}</span>
            <span class="badge badge-green">复用缓存：{{ testResult.cache_hit ? '是' : '否' }}</span>
            <span class="badge badge-amber mono">扣点：{{ testResult.billed_points }}</span>
          </div>
          <div v-if="testResult.matched_rule" class="field-hint">命中规则：{{ testResult.matched_rule }}</div>
          <div style="margin-top: 6px; font-weight: 600">播报答复：{{ testResult.reply_text || '（不播报 / 已拦截）' }}</div>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">智能回复库（区分来源、累计调用与成功复用）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>问题</th><th>答复</th><th>来源</th><th>调用 / 复用</th></tr></thead>
            <tbody>
              <tr v-for="r in replyLib" :key="r.id">
                <td>{{ r.question }}</td>
                <td>{{ r.answer }}</td>
                <td><span class="badge badge-blue">{{ r.source }}</span></td>
                <td class="mono">{{ r.call_count }} / {{ r.reuse_count }}</td>
              </tr>
              <tr v-if="!replyLib.length"><td colspan="4" class="empty-state">暂无智能回复记录，请先在左侧发起测试</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 7. AI 用量 4 项明细 -->
    <div v-if="tab === 'usage'" class="card">
      <div class="card-title">
        <span>直播 AI 用量明细（严格区分：话术生成 / 评论问答 / 配音 / 声音克隆）</span>
        <button class="btn btn-sm" @click="loadUsage">刷新明细</button>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>调用时间</th><th>计费项类型</th><th>模型</th><th>场景 / 来源</th><th>用量</th><th>本次算力</th><th>关联任务号</th></tr></thead>
          <tbody>
            <tr v-for="u in aiUsage" :key="u.id">
              <td class="mono">{{ String(u.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td><span class="badge badge-red">{{ usageTypeLabel(u.usage_type) }}</span></td>
              <td class="mono">{{ u.model_code }}</td>
              <td>{{ u.source || '-' }}</td>
              <td class="mono">{{ u.quantity }} {{ u.billing_unit }}</td>
              <td class="mono"><strong>{{ u.charged_points }}</strong></td>
              <td class="mono">{{ u.task_id || '-' }}</td>
            </tr>
            <tr v-if="!aiUsage.length"><td colspan="7" class="empty-state">暂无直播 AI 调用明细</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'

const tab = ref<'overview' | 'scenes' | 'config' | 'audio' | 'rules' | 'test' | 'usage'>('overview')
const overview = ref<any>(null)
const scenes = ref<any[]>([])
const voices = ref<any[]>([])
const audioClips = ref<any[]>([])
const audioGroups = ref<any[]>([])
const products = ref<any[]>([])
const keywordGroups = ref<any[]>([])
const replyLib = ref<any[]>([])
const aiUsage = ref<any[]>([])

const pairSceneId = ref<number>(0)
const pairInfo = ref<any>(null)

const loopGroups = computed(() => audioGroups.value.filter((g) => g.clip_type === 'loop'))
const productGroups = computed(() => audioGroups.value.filter((g) => g.clip_type === 'product'))

// Scene modal
const showSceneModal = ref(false)
const editingSceneId = ref<number | null>(null)
const sceneForm = reactive<any>({
  name: '',
  platform_type: 'douyin_local',
  enabled: true,
  remark: '',
  play_mode: 'sequential',
  group_interval_sec: 0,
  script_group_ids: [] as number[],
  product_ids: [] as number[],
  keyword_group_ids: [] as number[],
  ai_reply_enabled: true,
  interrupt_mode: 'natural_pause',
})

// Global config
const liveConfig = reactive<any>({
  ai_reply_enabled: true,
  voice_spec: 'builtin:Cherry',
  store_knowledge: '',
  style_prompt: '',
  fallback_reply: '',
  avoid_keywords: [],
  avoid_match_type: 'contains',
  reply_delay_sec: 0,
  max_reply_chars: 100,
  preload_next_audio: true,
  reply_interrupt_mode: 'natural_pause',
})
const avoidInput = ref('')

// Audio / Clone
const cloneName = ref('展厅店长原声')
const cloneFile = ref<File | null>(null)
const cloneSubmitting = ref(false)
const polishSubmitting = ref(false)
const clipSubmitting = ref(false)
const clipForm = reactive({ name: '', clip_type: 'loop', text: '欢迎来到静界门窗展厅，现场实景展示三玻两腔隔音窗，周六可预约免费上门量尺哦！' })
const groupForm = reactive({ name: '', clip_type: 'loop', play_mode: 'sequential', clip_ids: [] as number[] })

// Products & Keywords
const prodForm = reactive({ position: 1, title: '', price_text: '', audio_group_id: 0 })
const kwForm = reactive({ name: '', match_type: 'contains', priority: 10 })
const kwWordsInput = ref('')
const kwRepliesInput = ref('')

// Test reply
const testSceneId = ref<number>(0)
const testComment = ref('星期六能来量窗吗')
const testResult = ref<any>(null)

function platformLabel(p: string) {
  const m: Record<string, string> = {
    douyin_normal: '抖音普通直播',
    douyin_local: '抖音本地推',
    douyin_shop: '抖店直播',
    kuaishou_normal: '快手普通直播',
    kuaishou_local: '快手本地生活',
    channels_normal: '视频号普通直播',
  }
  return m[p] || p
}

function interruptLabel(m: string) {
  return m === 'immediate' ? '立即打断' : m === 'after_clip' ? '句末插播' : '自然换气淡出'
}

function usageTypeLabel(t: string) {
  const m: Record<string, string> = {
    script_gen: '话术生成',
    comment_qa: '评论问答',
    tts: '配音合成',
    voice_clone: '声音克隆',
  }
  return m[t] || t
}

async function pairDevice() {
  if (!pairSceneId.value) return pushToast('请先选择直播场景', 'warn')
  try {
    pairInfo.value = await api.post('/api/v1/device/live/pair', { scene_id: pairSceneId.value, device_name: '展厅安卓播音机' })
    pushToast('安卓助手与字幕屏配对令牌已生成', 'success')
  } catch (e: any) {
    pushToast(e.message || '配对失败', 'error')
  }
}

async function openOverlay(layout: string, bg: string, pos: string, controls: number) {
  if (!pairSceneId.value && scenes.value[0]) pairSceneId.value = scenes.value[0].id
  if (!pairSceneId.value) return pushToast('请先创建至少一个直播场景', 'warn')
  try {
    if (!pairInfo.value || pairInfo.value.scene_id !== pairSceneId.value) {
      pairInfo.value = await api.post('/api/v1/device/live/pair', { scene_id: pairSceneId.value })
    }
    const overlayTok = encodeURIComponent(pairInfo.value.overlay_token || pairInfo.value.device_token)
    const url = `/overlay?scene_id=${pairInfo.value.scene_id}&token=${overlayTok}&layout=${layout}&bg=${bg}&pos=${pos}&controls=${controls}`
    window.open(url, '_blank')
  } catch (e: any) {
    pushToast(e.message || '打开字幕屏失败', 'error')
  }
}

function onCloneFileChange(ev: Event) {
  const input = ev.target as HTMLInputElement
  cloneFile.value = input.files?.[0] || null
}

function openCreateScene() {
  editingSceneId.value = null
  Object.assign(sceneForm, {
    name: '',
    platform_type: 'douyin_local',
    enabled: true,
    remark: '',
    play_mode: 'sequential',
    group_interval_sec: 0,
    script_group_ids: loopGroups.value[0] ? [loopGroups.value[0].id] : [],
    product_ids: [],
    keyword_group_ids: keywordGroups.value.map((k) => k.id),
    ai_reply_enabled: true,
    interrupt_mode: 'natural_pause',
  })
  showSceneModal.value = true
}

function openEditScene(s: any) {
  editingSceneId.value = s.id
  Object.assign(sceneForm, {
    ...s,
    script_group_ids: [...(s.script_group_ids || [])],
    product_ids: [...(s.product_ids || [])],
    keyword_group_ids: [...(s.keyword_group_ids || [])],
  })
  showSceneModal.value = true
}

async function saveScene() {
  try {
    if (editingSceneId.value) {
      await api.put(`/api/v1/merchant/live/scenes/${editingSceneId.value}`, sceneForm)
      pushToast('直播场景已更新', 'success')
    } else {
      await api.post('/api/v1/merchant/live/scenes', sceneForm)
      pushToast('直播场景已创建', 'success')
    }
    showSceneModal.value = false
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存场景失败', 'error')
  }
}

async function copyScene(id: number) {
  await api.post(`/api/v1/merchant/live/scenes/${id}/copy`)
  pushToast('场景已复制', 'success')
  await loadAll()
}

async function deleteScene(id: number) {
  if (!confirm('确认删除该直播场景吗？')) return
  await api.delete(`/api/v1/merchant/live/scenes/${id}`)
  pushToast('场景已删除', 'success')
  await loadAll()
}

async function saveLiveConfig() {
  try {
    const payload = {
      ...liveConfig,
      avoid_keywords: avoidInput.value.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean),
    }
    await api.put('/api/v1/merchant/live/config', payload)
    pushToast('直播全局配置与门店知识已保存', 'success')
  } catch (e: any) {
    pushToast(e.message || '保存配置失败', 'error')
  }
}

async function aiPolishKnowledge() {
  if (polishSubmitting.value) return
  polishSubmitting.value = true
  try {
    const res = await api.post(
      '/api/v1/merchant/live/config/ai-polish',
      { raw_text: liveConfig.store_knowledge },
      { idempotencyKey: makeIdempotencyKey('live_polish') },
    )
    liveConfig.store_knowledge = res.polished_text || liveConfig.store_knowledge
    pushToast(`AI 资料整理完成（扣 ${res.charged_points} 点）`, 'success')
    await Promise.all([loadUsage(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || 'AI 整理失败', 'error')
  } finally {
    polishSubmitting.value = false
  }
}

async function submitCloneVoice() {
  if (cloneSubmitting.value) return
  cloneSubmitting.value = true
  try {
    const key = makeIdempotencyKey('live_clone')
    if (cloneFile.value) {
      const fd = new FormData()
      fd.append('name', cloneName.value.trim() || '定制音色')
      fd.append('file', cloneFile.value)
      await api.post('/api/v1/merchant/live/voices/clone', fd, { isFormData: true, idempotencyKey: key })
    } else {
      await api.post('/api/v1/merchant/live/voices/clone', { name: cloneName.value.trim() || '定制音色' }, { idempotencyKey: key })
    }
    pushToast('专属声音克隆完成', 'success')
    cloneFile.value = null
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '克隆失败', 'error')
  } finally {
    cloneSubmitting.value = false
  }
}

async function createAudioClip() {
  if (clipSubmitting.value) return
  clipSubmitting.value = true
  try {
    await api.post('/api/v1/merchant/live/audio-clips', clipForm, { idempotencyKey: makeIdempotencyKey('live_clip') })
    pushToast('讲解语音已合成入库', 'success')
    clipForm.name = ''
    await Promise.all([loadAll(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '语音合成失败', 'error')
  } finally {
    clipSubmitting.value = false
  }
}

async function createAudioGroup() {
  try {
    await api.post('/api/v1/merchant/live/audio-groups', groupForm)
    pushToast('语音组已保存', 'success')
    groupForm.name = ''
    groupForm.clip_ids = []
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '创建语音组失败', 'error')
  }
}

async function createProduct() {
  try {
    await api.post('/api/v1/merchant/live/products', { ...prodForm, enabled: true })
    pushToast('直播商品已保存', 'success')
    prodForm.title = ''
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '添加商品失败', 'error')
  }
}

async function createKeywordGroup() {
  try {
    const keywords = kwWordsInput.value.split(/[,，]+/).map((s) => s.trim()).filter(Boolean)
    const replies = kwRepliesInput.value.split('\n').map((s) => s.trim()).filter(Boolean)
    await api.post('/api/v1/merchant/live/keyword-groups', { ...kwForm, keywords, replies, enabled: true })
    pushToast('关键词回复组已保存', 'success')
    kwForm.name = ''
    kwWordsInput.value = ''
    kwRepliesInput.value = ''
    await loadAll()
  } catch (e: any) {
    pushToast(e.message || '保存关键词组失败', 'error')
  }
}

function quickTest(text: string) {
  testComment.value = text
  runTestReply()
}

async function runTestReply() {
  if (!testSceneId.value) return pushToast('请先选择直播场景', 'warn')
  try {
    testResult.value = await api.post('/api/v1/merchant/live/test-reply', {
      scene_id: testSceneId.value,
      comment_text: testComment.value,
      nickname: '展厅观众',
    })
    await Promise.all([loadReplyLib(), loadUsage(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '测试评论失败', 'error')
  }
}

async function loadReplyLib() {
  const res = await api.get('/api/v1/merchant/live/reply-library', { scene_id: testSceneId.value || undefined })
  replyLib.value = Array.isArray(res) ? res : res?.items || []
}

async function loadUsage() {
  const res = await api.get('/api/v1/merchant/live/ai-usage')
  aiUsage.value = Array.isArray(res) ? res : res?.items || []
}

async function loadAll() {
  try {
    const [ov, sc, cfg, vc, ac, ag, pr, kw] = await Promise.all([
      api.get('/api/v1/merchant/live/overview'),
      api.get('/api/v1/merchant/live/scenes'),
      api.get('/api/v1/merchant/live/config'),
      api.get('/api/v1/merchant/live/voices'),
      api.get('/api/v1/merchant/live/audio-clips'),
      api.get('/api/v1/merchant/live/audio-groups'),
      api.get('/api/v1/merchant/live/products'),
      api.get('/api/v1/merchant/live/keyword-groups'),
    ])
    overview.value = ov
    scenes.value = Array.isArray(sc) ? sc : sc?.items || []
    Object.assign(liveConfig, cfg || {})
    avoidInput.value = (liveConfig.avoid_keywords || []).join('，')
    voices.value = Array.isArray(vc) ? vc : vc?.items || []
    audioClips.value = Array.isArray(ac) ? ac : ac?.items || []
    audioGroups.value = Array.isArray(ag) ? ag : ag?.items || []
    products.value = Array.isArray(pr) ? pr : pr?.items || []
    keywordGroups.value = Array.isArray(kw) ? kw : kw?.items || []
    if (!pairSceneId.value && scenes.value[0]) pairSceneId.value = scenes.value[0].id
    if (!testSceneId.value && scenes.value[0]) testSceneId.value = scenes.value[0].id
    await Promise.all([loadReplyLib(), loadUsage()])
  } catch (e: any) {
    pushToast(e.message || '加载实景无人直播失败', 'error')
  }
}

onMounted(loadAll)
</script>
