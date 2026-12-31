<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>视频矩阵工作台（自媒体账号 · 视频剪辑 · 一键发布）</h2>
        <div class="page-subtitle">统一管理微信视频号、抖音、小红书、快手账号及浏览器登录态 Cookie；内置视频剪辑混剪模块，成片支持平台内一键多账号发布并挂载团购 POI</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新矩阵数据</button>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">1. 创作工作台（生图/生视频）</button>
      <button class="tab-btn" :class="{ active: tab === 'mashup' }" @click="tab = 'mashup'">2. 多素材混剪成片</button>
      <button class="tab-btn" :class="{ active: tab === 'items' }" @click="tab = 'items'">3. 发布素材（与原文件分离）</button>
      <button class="tab-btn" :class="{ active: tab === 'accounts' }" @click="tab = 'accounts'">4. 多平台账号与分组</button>
      <button class="tab-btn" :class="{ active: tab === 'publish' }" @click="tab = 'publish'">5. 立即发布与轮排计划</button>
      <button class="tab-btn" :class="{ active: tab === 'records' }" @click="tab = 'records'">6. 逐账号发布记录</button>
    </div>

    <!-- 1. 创作工作台 -->
    <div v-if="tab === 'create'" class="grid-2">
      <div class="card stack">
        <div class="card-title">
          <span>AI 创作工作台</span>
          <div class="row">
            <button class="btn btn-sm" :class="{ 'btn-primary': genForm.mode === 'video' }" @click="switchGenMode('video')">视频生成</button>
            <button class="btn btn-sm" :class="{ 'btn-primary': genForm.mode === 'image' }" @click="switchGenMode('image')">图片生成</button>
            <button class="btn btn-sm" @click="newConversation">新建对话</button>
          </div>
        </div>

        <div class="form-grid">
          <div class="form-field">
            <label>选择模型（{{ genForm.mode === 'video' ? '视频模型' : '图片模型' }}）</label>
            <select v-model="genForm.model_code" class="select">
              <option v-for="m in currentModels" :key="m.model_code + m.spec_key" :value="m.model_code">
                {{ m.spec_label }} ({{ m.priced ? `${m.sale_price_points} 点/${unitZh(m.billing_unit)}` : '暂未配置底价' }})
              </option>
            </select>
          </div>
          <div class="form-field">
            <label>画幅比例</label>
            <select v-model="genForm.aspect_ratio" class="select">
              <option v-for="r in availableRatios" :key="r" :value="r">{{ r }}</option>
            </select>
          </div>
          <div class="form-field">
            <label>清晰度</label>
            <select v-model="genForm.resolution" class="select">
              <option v-for="res in availableResolutions" :key="res" :value="res">{{ res }}</option>
            </select>
          </div>
          <div class="form-field" v-if="genForm.mode === 'video'">
            <label>片长（秒）</label>
            <select v-if="availableDurations.length" v-model.number="genForm.duration_sec" class="select mono">
              <option v-for="d in availableDurations" :key="d" :value="d">{{ d }} 秒</option>
            </select>
            <input v-else v-model.number="genForm.duration_sec" type="number" min="3" max="30" class="input mono" />
          </div>
          <div class="form-field full">
            <label>
              @ 引用共享素材参考图（当前已选 {{ genForm.ref_asset_ids.length }} / {{ selectedModel?.max_ref_images ?? 0 }}）
            </label>
            <div class="row" v-if="(selectedModel?.max_ref_images ?? 0) > 0">
              <label v-for="img in imageAssets" :key="img.id" style="display:flex;align-items:center;gap:4px;font-weight:400;font-size:12px">
                <input type="checkbox" :value="img.id" v-model="genForm.ref_asset_ids" />
                #{{ img.id }} {{ img.name }}
              </label>
              <span v-if="!imageAssets.length" class="field-hint">素材中心暂无图片，可先去上传包装图</span>
            </div>
            <div v-else class="field-hint">当前模型参考图上限为 0/0（不支持引用参考图）</div>
          </div>
          <div class="form-field full">
            <label>{{ genForm.mode === 'video' ? '镜头描述（例如：冰块落杯、浓缩咖啡缓慢注入、镜头缓慢推近）' : '画面描述（主体、背景、光线与构图）' }}</label>
            <textarea v-model="genForm.prompt" class="textarea" rows="3" placeholder="描述你想生成的镜头或新品宣传图..."></textarea>
          </div>
        </div>

        <div class="row">
          <div class="badge badge-amber">
            预计消耗：{{ estimatedGenCost }}
          </div>
          <div class="spacer"></div>
          <button class="btn btn-primary" :disabled="genLoading" @click="submitGeneration">
            {{ genLoading ? '提交中...' : '发送生成任务' }}
          </button>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">
          <span>历史对话与生成结果（点击对话可继续改稿）</span>
          <span class="field-hint">{{ conversations.length }} 段对话</span>
        </div>
        <div class="stack" style="max-height: 460px; overflow-y: auto">
          <div
            v-for="c in conversations"
            :key="c.id"
            class="stat-card"
            :style="{ borderColor: genForm.conversation_id === c.id ? 'var(--brand-red)' : undefined, cursor: 'pointer' }"
            @click="selectConversation(c)"
          >
            <div class="row" style="justify-content: space-between">
              <strong>{{ c.title || `对话 #${c.id}` }}</strong>
              <span class="badge badge-blue">{{ c.mode }}</span>
            </div>
            <div class="field-hint" style="margin-top: 4px">{{ c.last_prompt || '' }}</div>
            <div v-for="g in c.generations || []" :key="g.id" style="margin-top: 6px; padding-top: 6px; border-top: 1px dashed var(--border-color); font-size: 12px">
              <span class="mono">{{ g.task_id }}</span> · {{ g.model_code }} ·
              <span class="badge badge-green">{{ g.status }}</span>
              <span v-if="g.result_asset_id"> → 素材 #{{ g.result_asset_id }}</span>
            </div>
          </div>
          <div v-if="!conversations.length" class="empty-state">暂无创作对话，请在左侧提交首个文生图或文生视频任务</div>
        </div>
      </div>
    </div>

    <!-- 2. 多素材混剪成片 -->
    <div v-if="tab === 'mashup'" class="grid-2">
      <div class="card stack">
        <div class="card-title">多素材混剪编排（实拍 + 生成镜头 → 完整成片，不删原片）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>混剪任务名称</label>
            <input v-model="mashupForm.name" class="input" placeholder="如：冰拿铁上新宣传片 v1" />
          </div>
          <div class="form-field">
            <label>输出比例</label>
            <select v-model="mashupForm.aspect_ratio" class="select">
              <option value="9:16">9:16 竖屏</option>
              <option value="16:9">16:9 横屏</option>
              <option value="1:1">1:1 方形</option>
            </select>
          </div>
          <div class="form-field">
            <label>背景配乐风格（BGM）</label>
            <select v-model="mashupForm.bgm_style" class="select">
              <option value="none">保留原声 / 无配乐</option>
              <option value="upbeat">轻快种草节奏</option>
              <option value="warm">温暖探店氛围</option>
              <option value="cinematic">大气品牌大片</option>
            </select>
          </div>
          <div class="form-field">
            <label>字幕视觉样式</label>
            <select v-model="mashupForm.subtitle_preset" class="select">
              <option value="modern">现代简约白字</option>
              <option value="warm">团购暖橙高亮</option>
              <option value="tech_blue">科技清爽蓝</option>
            </select>
          </div>
        </div>

        <div class="form-field">
          <label>从共享素材库点选加入片段（支持视频与图片混排）</label>
          <div class="row">
            <button
              v-for="a in mediaAssets"
              :key="a.id"
              type="button"
              class="btn btn-sm"
              @click="addClip(a)"
            >
              + [{{ a.asset_type || a.file_type }}] #{{ a.id }} {{ a.name }}
            </button>
            <span v-if="!mediaAssets.length" class="field-hint">请先在「素材中心」上传实拍或完成生成任务</span>
          </div>
        </div>

        <div class="stack">
          <div v-for="(clip, idx) in mashupForm.clips" :key="idx" class="stat-card">
            <div class="row" style="justify-content: space-between">
              <strong>第 {{ idx + 1 }} 段 · #{{ clip.asset_id }} {{ clip._name }} ({{ clip.media_type }})</strong>
              <div class="row">
                <button class="btn btn-sm" :disabled="idx === 0" @click="moveClip(idx, -1)">上移</button>
                <button class="btn btn-sm" :disabled="idx === mashupForm.clips.length - 1" @click="moveClip(idx, 1)">下移</button>
                <button class="btn btn-sm btn-soft" @click="mashupForm.clips.splice(idx, 1)">移出</button>
              </div>
            </div>
            <div class="row" style="margin-top: 8px">
              <template v-if="clip.media_type === 'video'">
                <span class="field-hint">截取(ms):</span>
                <input v-model.number="clip.start_ms" type="number" class="input mono" style="width: 100px" placeholder="开始 ms" />
                <span>~</span>
                <input v-model.number="clip.end_ms" type="number" class="input mono" style="width: 100px" placeholder="结束 ms" />
              </template>
              <template v-else>
                <span class="field-hint">图片展示时长(ms):</span>
                <input v-model.number="clip.display_ms" type="number" class="input mono" style="width: 120px" />
              </template>
            </div>
          </div>
          <div v-if="!mashupForm.clips.length" class="empty-state">尚未添加任何镜头片段</div>
        </div>

        <div class="row">
          <span class="field-hint">调用本机 FFmpeg（并预留公共 ICE 接口）合成标准 MP4 自动入素材库</span>
          <div class="spacer"></div>
          <button class="btn btn-primary" :disabled="!mashupForm.clips.length || mashupLoading" @click="submitMashup">
            {{ mashupLoading ? '混剪合成中...' : '提交混剪生成成片' }}
          </button>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">混剪成片记录</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>任务号</th><th>成片名</th><th>片段数</th><th>状态</th><th>产出素材</th></tr></thead>
            <tbody>
              <tr v-for="m in mashups" :key="m.id">
                <td class="mono">{{ m.task_id }}</td>
                <td>{{ m.name }}</td>
                <td class="mono">{{ m.clip_count ?? (m.clips || []).length }}</td>
                <td><span class="badge badge-green">{{ m.status }}</span></td>
                <td>
                  <div class="row" style="gap: 6px; flex-wrap: wrap">
                    <span v-if="m.result_asset_id" class="mono">素材 #{{ m.result_asset_id }}</span>
                    <a v-if="m.result_url" :href="m.result_url" target="_blank" class="btn btn-sm">播放</a>
                    <button v-if="m.result_asset_id" class="btn btn-sm btn-primary" @click="openQuickPublish(m)">🚀 一键发布</button>
                    <button v-if="m.result_asset_id" class="btn btn-sm btn-soft" @click="quickPublishToGroupBuy(m)">挂团购发布</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!mashups.length"><td colspan="5" class="empty-state">暂无混剪成片</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 3. 发布素材 -->
    <div v-if="tab === 'items'" class="grid-2">
      <div class="card stack">
        <div class="card-title">
          <span>新增发布素材（原文件必须配置平台与文案才可参与发布）</span>
          <button class="btn btn-sm" @click="createItemGroup">新建素材分组</button>
        </div>
        <div class="form-grid">
          <div class="form-field">
            <label>素材分组</label>
            <select v-model.number="itemForm.group_id" class="select">
              <option v-for="g in itemGroups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </select>
          </div>
          <div class="form-field">
            <label>媒体类型</label>
            <select v-model="itemForm.media_type" class="select">
              <option value="video">单视频（最多 1 个）</option>
              <option value="image_set">图片 / 图集</option>
            </select>
          </div>
          <div class="form-field full">
            <label>从素材中心选取原文件</label>
            <div class="row">
              <label v-for="a in selectableItemAssets" :key="a.id" style="display:flex;align-items:center;gap:4px;font-weight:400;font-size:12px">
                <input type="checkbox" :value="a.id" v-model="itemForm.asset_ids" />
                #{{ a.id }} {{ a.name }}
              </label>
            </div>
          </div>
          <div class="form-field full">
            <label>适用平台（快手话题上限 4 个，抖音/视频号上限 5 个）</label>
            <div class="row">
              <label v-for="p in platformOptions" :key="p.code" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="p.code" v-model="itemForm.platforms" />
                {{ p.label }}
              </label>
            </div>
          </div>
          <div class="form-field full">
            <label>发布标题（{{ itemForm.title.length }} / 30 字）</label>
            <input v-model="itemForm.title" maxlength="30" class="input" placeholder="如：夏日冰萃上新，第二杯半价！" />
          </div>
          <div class="form-field full">
            <label>发布描述</label>
            <textarea v-model="itemForm.description" class="textarea" rows="2"></textarea>
          </div>
          <div class="form-field full">
            <label>话题标签（空格或逗号分隔，自动去重）</label>
            <input v-model="hashtagInput" class="input" placeholder="#咖啡上新 #同城探店 #夏日饮品" />
          </div>
        </div>
        <div class="row">
          <div class="spacer"></div>
          <button class="btn btn-primary" @click="savePublishItem">保存发布素材</button>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">
          <span>发布素材库</span>
          <label style="display:flex;align-items:center;gap:5px;font-size:12px;font-weight:500">
            <input type="checkbox" v-model="unusedOnly" @change="loadItems" /> 仅看未使用
          </label>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>标题</th><th>类型</th><th>适用平台</th><th>话题</th><th>使用次数</th></tr></thead>
            <tbody>
              <tr v-for="it in publishItems" :key="it.id">
                <td>
                  <strong>{{ it.title }}</strong>
                  <div class="field-hint">素材 IDs: {{ (it.asset_ids || []).join(',') }}</div>
                </td>
                <td><span class="badge badge-blue">{{ it.media_type }}</span></td>
                <td>{{ (it.platforms || []).join('、') }}</td>
                <td class="field-hint">{{ (it.hashtags || []).join(' ') }}</td>
                <td class="mono">{{ it.used_count ?? 0 }}</td>
              </tr>
              <tr v-if="!publishItems.length"><td colspan="5" class="empty-state">暂无发布素材（即使素材中心有原文件，也须先在此创建发布素材）</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 4. 账号绑定与分组 -->
    <div v-if="tab === 'accounts'" class="stack">
      <div class="card">
        <div class="card-title">
          <span>多平台账号绑定（支持按门店分组、授权检测与扫码确认）</span>
          <div class="row">
            <button class="btn btn-sm" @click="createAccountGroup">新建账号分组</button>
            <button class="btn btn-primary btn-sm" @click="showBindModal = true">绑定新账号</button>
          </div>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>平台</th><th>昵称 / 标识</th><th>所属分组</th><th>浏览器登录态 (Cookie)</th><th>授权状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="acc in accounts" :key="acc.id">
                <td><span class="badge badge-blue">{{ acc.platform }}</span></td>
                <td><strong>{{ acc.nickname }}</strong><div class="field-hint">{{ acc.remark || acc.account_uid || '-' }}</div></td>
                <td>{{ groupNameById(acc.group_id) }}</td>
                <td>
                  <span class="badge" :class="acc.has_cookie ? 'badge-green' : 'badge-gray'">
                    {{ acc.has_cookie ? 'Cookie 已保存' : '未配置 Cookie' }}
                  </span>
                  <div v-if="acc.browser_profile_name" class="field-hint mono">{{ acc.browser_profile_name }}</div>
                </td>
                <td>
                  <span class="badge" :class="acc.auth_status === 'active' || acc.status === 'active' ? 'badge-green' : 'badge-amber'">
                    {{ acc.auth_status === 'active' || acc.status === 'active' ? '已绑定' : '需重新授权' }}
                  </span>
                </td>
                <td>
                  <div class="row" style="gap: 6px">
                    <button class="btn btn-sm btn-primary" @click="openCookieModal(acc)">配置 Cookie</button>
                    <button class="btn btn-sm" @click="checkAccount(acc.id)">检测</button>
                    <button class="btn btn-sm btn-soft" @click="unbindAccount(acc.id)">解绑</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!accounts.length"><td colspan="6" class="empty-state">尚未绑定任何平台账号</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-if="showBindModal" class="modal-mask" @click.self="showBindModal = false">
        <div class="modal-box" style="max-width: 480px">
          <div class="modal-header">
            <h3>扫码绑定平台账号</h3>
            <button class="btn btn-sm" @click="showBindModal = false">关闭</button>
          </div>
          <div class="stack">
            <div class="form-field">
              <label>选择平台</label>
              <select v-model="bindForm.platform" class="select">
                <option v-for="p in platformOptions" :key="p.code" :value="p.code">{{ p.label }}</option>
              </select>
            </div>
            <div class="form-field">
              <label>账号分组</label>
              <select v-model.number="bindForm.group_id" class="select">
                <option :value="null">未分组</option>
                <option v-for="g in accountGroups" :key="g.id" :value="g.id">{{ g.name }}</option>
              </select>
            </div>
            <div class="form-field">
              <label>账号昵称（扫码确认演示）</label>
              <input v-model="bindForm.nickname" class="input" placeholder="如：拾光咖啡·城东店" />
            </div>
            <div class="form-field">
              <label>用途备注（禁止写密码或验证码）</label>
              <input v-model="bindForm.remark" class="input" placeholder="如：城东分店抖音主号" />
            </div>
            <div v-if="qrTicket" class="alert alert-info">
              登录二维码已生成（Ticket: <span class="mono">{{ qrTicket }}</span>），请由账号持有人扫码后点击「模拟扫码确认」。
            </div>
          </div>
          <div class="modal-footer">
            <button class="btn" @click="requestQr">获取登录二维码</button>
            <button class="btn btn-primary" :disabled="!qrTicket" @click="confirmQrBind">扫码确认绑定</button>
          </div>
        </div>
      </div>
    </div>

    <!-- 5. 立即发布与轮排计划 -->
    <div v-if="tab === 'publish'" class="grid-2">
      <div class="card stack">
        <div class="card-title">多账号轮流定时发布计划（保存时冻结成员与素材快照）</div>
        <div class="form-grid">
          <div class="form-field">
            <label>计划名称</label>
            <input v-model="planForm.name" class="input" placeholder="如：咖啡上新日发6条计划" />
          </div>
          <div class="form-field">
            <label>执行方式（北京时间）</label>
            <select v-model="planForm.schedule_type" class="select">
              <option value="daily">每日</option>
              <option value="weekdays">指定星期</option>
              <option value="once">一次性定时</option>
            </select>
          </div>
          <div class="form-field full" v-if="planForm.schedule_type === 'weekdays'">
            <label>选择执行星期（至少选 1 天）</label>
            <div class="row">
              <label v-for="w in weekdayOptions" :key="w.value" style="display:flex;align-items:center;gap:4px;font-weight:400">
                <input type="checkbox" :value="w.value" v-model="planForm.weekdays" /> {{ w.label }}
              </label>
            </div>
          </div>
          <div class="form-field full" v-if="planForm.schedule_type === 'once'">
            <label>一次性执行时间（北京时间，不可早于当前时刻）</label>
            <input v-model="onceRunAtLocal" type="datetime-local" class="input mono" />
          </div>
          <div class="form-field">
            <label>每日目标（整个计划合计条数）</label>
            <input v-model.number="planForm.daily_target" type="number" min="1" max="200" class="input mono" />
          </div>
          <div class="form-field">
            <label>本次安排总数（上限 200）</label>
            <input v-model.number="planForm.total_target" type="number" min="1" max="200" class="input mono" />
          </div>
          <div class="form-field" v-if="planForm.schedule_type !== 'once'">
            <label>每日时间段（开始）</label>
            <input v-model="planForm.time_window_start" class="input mono" />
          </div>
          <div class="form-field" v-if="planForm.schedule_type !== 'once'">
            <label>每日时间段（结束）</label>
            <input v-model="planForm.time_window_end" class="input mono" />
          </div>
          <div class="form-field">
            <label>账号选择方式</label>
            <select v-model="planForm.account_select_mode" class="select">
              <option value="group">按账号组</option>
              <option value="accounts">多选账号（最多 20 个）</option>
            </select>
          </div>
          <div class="form-field" v-if="planForm.account_select_mode === 'group'">
            <label>选择发布账号组（最多 20 账号）</label>
            <select v-model.number="planForm.account_group_id" class="select">
              <option v-for="g in accountGroups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </select>
          </div>
          <div class="form-field full" v-if="planForm.account_select_mode === 'accounts'">
            <label>勾选目标发布账号（已选 {{ planForm.account_ids.length }} / 20）</label>
            <div class="row">
              <label v-for="acc in accounts" :key="acc.id" style="display:flex;align-items:center;gap:4px;font-weight:400;font-size:12px">
                <input type="checkbox" :value="acc.id" v-model="planForm.account_ids" />
                [{{ acc.platform }}] {{ acc.nickname }}
              </label>
            </div>
          </div>
          <div class="form-field">
            <label>选择发布素材组</label>
            <select v-model.number="planForm.item_group_id" class="select">
              <option v-for="g in itemGroups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </select>
          </div>
          <div class="form-field full">
            <label style="display:flex;align-items:center;gap:6px">
              <input type="checkbox" v-model="planForm.allow_reuse" /> 允许重复使用素材（关闭时每条仅分配一次并校验预占）
            </label>
          </div>
        </div>

        <div class="row">
          <button class="btn" :disabled="previewLoading" @click="previewPlan('plan')">预览定时排期</button>
          <button class="btn" :disabled="previewLoading" @click="previewPlan('immediate')">预览立即发布</button>
          <button class="btn btn-soft" :disabled="publishSubmitting" @click="submitImmediate">
            {{ publishSubmitting ? '发布中...' : '按当前匹配立即发布' }}
          </button>
          <button class="btn btn-primary" :disabled="planSubmitting" @click="savePlan">
            {{ planSubmitting ? '保存中...' : '保存定时计划（冻结快照）' }}
          </button>
        </div>

        <div v-if="previewResult" class="card" style="background: var(--bg-subtle)">
          <div class="card-title">
            <span>发布安排预览（完整展示全部 {{ (previewResult.assignments || []).length }} 条）</span>
            <span class="field-hint">{{ previewResult.warning || '逐账号轮流分配（修改表单将清空旧预览）' }}</span>
          </div>
          <div style="max-height: 260px; overflow-y: auto">
            <div v-for="(item, idx) in previewResult.assignments || []" :key="idx" style="font-size: 12px; padding: 3px 0; border-bottom: 1px dashed var(--border-color)">
              #{{ idx + 1 }} [{{ item.platform }}] <strong>{{ item.account_nickname }}</strong> ← 《{{ item.item_title }}》
              <span v-if="item.scheduled_at" class="mono field-hint">({{ item.scheduled_at }})</span>
            </div>
          </div>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">已保存发布计划（含固化快照）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>计划名</th><th>节奏</th><th>快照成员 / 素材</th><th>下次执行(北京)</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="p in plans" :key="p.id">
                <td><strong>{{ p.name }}</strong></td>
                <td class="mono">日 {{ p.daily_target }} / 总 {{ p.total_target }}</td>
                <td class="mono">{{ (p.members_snapshot || []).length }} 账号 / {{ (p.items_snapshot || []).length }} 素材</td>
                <td class="mono">{{ String(p.next_run_at || '-').slice(0, 19).replace('T', ' ') }}</td>
                <td><span class="badge badge-green">{{ p.status }}</span></td>
              </tr>
              <tr v-if="!plans.length"><td colspan="5" class="empty-state">暂无已保存发布计划</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 6. 逐账号发布记录 -->
    <div v-if="tab === 'records'" class="card">
      <div class="card-title">
        <span>逐账号发布记录（「待核对」先去平台核实作品，切勿整批重发）</span>
        <button class="btn btn-sm" @click="loadRecords">刷新记录</button>
      </div>
      <div class="toolbar">
        <input v-model="recordFilter.batch_id" class="input mono" style="width: 210px" placeholder="按批次号筛选" @keyup.enter="loadRecords" />
        <select v-model="recordFilter.account_id" class="select" style="width: 180px" @change="loadRecords">
          <option value="">全部发布账号</option>
          <option v-for="acc in accounts" :key="acc.id" :value="String(acc.id)">[{{ acc.platform }}] {{ acc.nickname }}</option>
        </select>
        <select v-model="recordFilter.status" class="select" style="width: 160px" @change="loadRecords">
          <option value="">全部状态</option>
          <option value="success">已发布成功</option>
          <option value="pending_verify">待核对</option>
          <option value="failed">发布失败</option>
          <option value="cancelled_before_submit">已取消（未提交）</option>
        </select>
        <button class="btn" @click="loadRecords">查询</button>
        <button class="btn" @click="resetRecordFilter">重置</button>
      </div>
      <div class="table-wrap">
        <table class="data-table">
          <thead><tr><th>批次号</th><th>平台</th><th>发布账号</th><th>作品标题</th><th>状态</th><th>时间</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="r in records" :key="r.id">
              <td class="mono">{{ r.batch_id }}</td>
              <td><span class="badge badge-blue">{{ r.platform }}</span></td>
              <td>{{ r.account_nickname }}</td>
              <td>{{ r.item_title }}</td>
              <td>
                <span class="badge" :class="r.status === 'success' ? 'badge-green' : r.status === 'pending_verify' ? 'badge-amber' : 'badge-red'">
                  {{ recordStatusLabel(r.status) }}
                </span>
              </td>
              <td class="mono">{{ String(r.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td><button class="btn btn-sm" @click="selectedRecord = r">详情</button></td>
            </tr>
            <tr v-if="!records.length"><td colspan="7" class="empty-state">暂无发布记录</td></tr>
          </tbody>
        </table>
      </div>

      <div v-if="selectedRecord" class="modal-mask" @click.self="selectedRecord = null">
        <div class="modal-box" style="max-width: 520px">
          <div class="modal-header">
            <h3>发布记录详情 · <span class="mono">{{ selectedRecord.batch_id }}</span></h3>
            <button class="btn btn-sm" @click="selectedRecord = null">关闭</button>
          </div>
          <div class="stack" style="font-size: 13px">
            <div><strong>目标平台与账号：</strong>{{ selectedRecord.platform }} / {{ selectedRecord.account_nickname }}</div>
            <div><strong>作品标题：</strong>{{ selectedRecord.item_title }}</div>
            <div><strong>当前状态：</strong><span class="badge badge-amber">{{ recordStatusLabel(selectedRecord.status) }}</span></div>
            <div><strong>平台回执与说明：</strong>{{ selectedRecord.detail || selectedRecord.failure_reason || '无额外异常说明' }}</div>
            <div><strong>记录时间：</strong><span class="mono">{{ selectedRecord.created_at }}</span></div>
            <div v-if="selectedRecord.status === 'pending_verify'" class="alert alert-warn">
              该记录处于【待核对】状态：请先前往对应平台作品管理页核查是否已发布或处于审核中，切勿对同批次已成功账号重复提交发布。
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 混剪成片挂载团购确认弹窗（必须由用户显式核对 POI 与在售套餐） -->
    <div v-if="gbPubModal.open" class="modal-mask" @click.self="gbPubModal.open = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3>确认挂载团购套餐与门店 POI 发布</h3>
          <button class="btn btn-sm" @click="gbPubModal.open = false">关闭</button>
        </div>
        <div class="form-grid">
          <div class="form-field full"><label>发布标题</label><input v-model="gbPubModal.title" class="input" /></div>
          <div class="form-field">
            <label>选择挂载门店 POI</label>
            <select v-model.number="gbPubModal.poi_id" class="select">
              <option v-for="p in gbPubModal.pois" :key="p.id" :value="p.id">{{ p.poi_name }}</option>
            </select>
          </div>
          <div class="form-field">
            <label>选择在售团购套餐</label>
            <select v-model.number="gbPubModal.product_id" class="select">
              <option :value="0">仅挂门店 POI（不绑套餐）</option>
              <option v-for="pr in gbPubModal.products" :key="pr.id" :value="pr.id">{{ pr.title }} (¥{{ (pr.price_fen / 100).toFixed(2) }})</option>
            </select>
          </div>
          <div class="form-field full"><label>视频配文</label><textarea v-model="gbPubModal.content" class="textarea" rows="2"></textarea></div>
        </div>
        <div class="modal-footer">
          <button class="btn" @click="gbPubModal.open = false">取消</button>
          <button class="btn btn-primary" @click="confirmPublishToGroupBuy">确认提交团购发布</button>
        </div>
      </div>
    </div>

    <!-- 账号浏览器登录态 Cookie 配置弹窗（预留给后台默认浏览器模拟点击自动发布） -->
    <div v-if="cookieTarget" class="modal-mask" @click.self="cookieTarget = null">
      <div class="modal-box" style="max-width: 560px">
        <div class="modal-header">
          <h3>配置自媒体账号浏览器登录态 · {{ cookieTarget.nickname }}</h3>
          <button class="btn btn-sm" @click="cookieTarget = null">关闭</button>
        </div>
        <div class="stack" style="gap: 10px">
          <div class="alert alert-info" style="margin: 0">
            当前阶段用于登记该账号的后台浏览器 Profile 并在服务端保存不可逆安全校验摘要（绝不存储或回显明文 Cookie）；后续正式启用后台默认浏览器自动发布引擎时，需完成一次真机扫码授权。
          </div>
          <div class="form-field">
            <label>当前状态</label>
            <div>
              <span class="badge" :class="cookieTarget.has_cookie ? 'badge-green' : 'badge-gray'">
                {{ cookieTarget.has_cookie ? '已保存浏览器登录态' : '尚未保存 Cookie' }}
              </span>
              <span v-if="cookieTarget.cookie_updated_at" class="field-hint mono" style="margin-left: 8px">
                更新于 {{ String(cookieTarget.cookie_updated_at).slice(0, 19).replace('T', ' ') }}
              </span>
            </div>
          </div>
          <div class="form-field">
            <label>后台默认浏览器 Profile 名称</label>
            <input v-model="cookieForm.browser_profile_name" class="input mono" placeholder="如：chrome_store_main" />
          </div>
          <div class="form-field">
            <label>粘贴平台登录 Cookie（JSON 或 Header Cookie 文本；留空不覆盖已有 Cookie）</label>
            <textarea v-model="cookieForm.cookie_text" class="textarea mono" rows="4" placeholder="粘贴从微信视频号助手 / 抖音创作者中心导出的 Cookie..."></textarea>
          </div>
        </div>
        <div class="modal-footer">
          <button v-if="cookieTarget.has_cookie" class="btn btn-soft" @click="saveCookieSession(true)">清空登录态</button>
          <div class="spacer"></div>
          <button class="btn" @click="cookieTarget = null">取消</button>
          <button class="btn btn-primary" @click="saveCookieSession(false)">保存浏览器登录态</button>
        </div>
      </div>
    </div>

    <!-- 全站统一多平台一键发布弹窗 -->
    <QuickPublishModal
      :visible="showQuickPub"
      :asset-id="quickPubAssetId"
      :default-title="quickPubTitle"
      @close="showQuickPub = false"
      @published="loadRecords"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'

const tab = ref<'create' | 'mashup' | 'items' | 'accounts' | 'publish' | 'records'>('create')
const models = ref<any[]>([])
const assets = ref<any[]>([])
const conversations = ref<any[]>([])
const mashups = ref<any[]>([])
const itemGroups = ref<any[]>([])
const publishItems = ref<any[]>([])
const accountGroups = ref<any[]>([])
const accounts = ref<any[]>([])
const plans = ref<any[]>([])
const records = ref<any[]>([])

const platformOptions = [
  { code: 'douyin', label: '抖音' },
  { code: 'kuaishou', label: '快手' },
  { code: 'channels', label: '视频号' },
  { code: 'xiaohongshu', label: '小红书' },
  { code: 'bilibili', label: 'B 站' },
]

// 1. Create
const genLoading = ref(false)
const genForm = reactive<any>({
  conversation_id: null,
  mode: 'video',
  model_code: '',
  aspect_ratio: '9:16',
  resolution: '480P',
  duration_sec: 5,
  prompt: '特写镜头：晶莹冰块落入玻璃杯，深烘浓缩咖啡缓慢注入形成渐变分层，镜头轻推',
  ref_asset_ids: [] as number[],
})

const currentModels = computed(() =>
  models.value.filter((m) => (genForm.mode === 'video' ? m.service_type === 'video_gen' : m.service_type === 'image_gen')),
)
const selectedModel = computed(() => currentModels.value.find((m) => m.model_code === genForm.model_code) || currentModels.value[0])
const availableRatios = computed<string[]>(() => selectedModel.value?.aspect_ratios?.length ? selectedModel.value.aspect_ratios : ['9:16', '1:1', '16:9'])
const availableResolutions = computed<string[]>(() =>
  selectedModel.value?.resolutions?.length ? selectedModel.value.resolutions : (genForm.mode === 'video' ? ['480P', '720P'] : ['1K', '2K']),
)
const availableDurations = computed<number[]>(() => selectedModel.value?.durations?.length ? selectedModel.value.durations : [])
const imageAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type) === 'image'))
const mediaAssets = computed(() => assets.value.filter((a) => ['video', 'image'].includes(a.asset_type || a.file_type)))

function unitZh(u: string) {
  const m: Record<string, string> = { second: '秒', image: '张', call: '次', item: '条' }
  return m[u] || u
}

function syncSpecDefaults(m?: any) {
  const target = m || selectedModel.value
  if (!target) return
  if (target.aspect_ratios?.length && !target.aspect_ratios.includes(genForm.aspect_ratio)) {
    genForm.aspect_ratio = target.aspect_ratios[0]
  }
  if (target.resolutions?.length) {
    const matchedRes = target.resolutions.find((r: string) => r.toUpperCase() === String(genForm.resolution).toUpperCase())
    genForm.resolution = matchedRes || target.resolutions[0]
  }
  if (genForm.mode === 'video' && target.durations?.length && !target.durations.includes(genForm.duration_sec)) {
    genForm.duration_sec = target.durations[0]
  }
}

watch(() => genForm.model_code, () => syncSpecDefaults())
const estimatedGenCost = computed(() => {
  const m = selectedModel.value
  if (!m) return '请选择模型'
  if (!m.priced) return '暂未配置底价（提交将被拦截）'
  const unitCents = Math.round(Number(m.sale_price_points || 0) * 100)
  const qty = genForm.mode === 'video' ? Number(genForm.duration_sec || 5) : 1
  return `${((unitCents * qty) / 100).toFixed(2)} 点（${m.sale_price_points} 点/${unitZh(m.billing_unit)}）`
})

function switchGenMode(mode: 'video' | 'image') {
  genForm.mode = mode
  genForm.resolution = mode === 'video' ? '480P' : '1K'
  genForm.ref_asset_ids = []
  const first = currentModels.value[0]
  if (first) genForm.model_code = first.model_code
}

function newConversation() {
  genForm.conversation_id = null
  genForm.prompt = ''
}

function selectConversation(c: any) {
  const latest = (c.generations || [])[c.generations.length - 1]
  const targetMode: 'image' | 'video' = (latest?.mode || c.mode) === 'image' ? 'image' : 'video'
  genForm.conversation_id = c.id
  genForm.mode = targetMode
  genForm.prompt = latest?.prompt || c.last_prompt || ''

  const modeModels = models.value.filter((m) => (targetMode === 'video' ? m.service_type === 'video_gen' : m.service_type === 'image_gen'))
  const matchedModel = modeModels.find((m) => m.model_code === latest?.model_code) || modeModels[0]
  const fallbacks: string[] = []
  if (matchedModel) {
    if (latest?.model_code && matchedModel.model_code !== latest.model_code) {
      fallbacks.push(`模型 ${latest.model_code} 不可用，已切换为 ${matchedModel.spec_label}`)
    }
    genForm.model_code = matchedModel.model_code

    const ratios: string[] = matchedModel.aspect_ratios || []
    if (latest?.aspect_ratio && (!ratios.length || ratios.includes(latest.aspect_ratio))) {
      genForm.aspect_ratio = latest.aspect_ratio
    } else if (ratios.length) {
      if (latest?.aspect_ratio) fallbacks.push(`画幅 ${latest.aspect_ratio} 不可用，已重置为 ${ratios[0]}`)
      genForm.aspect_ratio = ratios[0]
    }

    const resList: string[] = matchedModel.resolutions || []
    const matchedRes = resList.find((x) => x.toUpperCase() === String(latest?.resolution || '').toUpperCase())
    if (matchedRes) {
      genForm.resolution = matchedRes
    } else if (resList.length) {
      if (latest?.resolution) fallbacks.push(`清晰度 ${latest.resolution} 在当前通道不可用，已重置为 ${resList[0]}`)
      genForm.resolution = resList[0]
    }

    if (targetMode === 'video') {
      const durs: number[] = matchedModel.durations || []
      if (latest?.duration_sec && (!durs.length || durs.includes(latest.duration_sec))) {
        genForm.duration_sec = latest.duration_sec
      } else if (durs.length) {
        if (latest?.duration_sec) fallbacks.push(`时长 ${latest.duration_sec}s 不可用，已重置为 ${durs[0]}s`)
        genForm.duration_sec = durs[0]
      }
    }
  }

  const validImgIds = new Set(imageAssets.value.map((a) => a.id))
  const origRefs: number[] = latest?.ref_asset_ids || []
  const restoredRefs = origRefs.filter((id: number) => validImgIds.has(id))
  if (origRefs.length > restoredRefs.length) {
    fallbacks.push(`历史参考图中有 ${origRefs.length - restoredRefs.length} 张已删除或超出可见列表`)
  }
  const maxRef = matchedModel?.max_ref_images ?? 0
  genForm.ref_asset_ids = restoredRefs.slice(0, maxRef)
  if (fallbacks.length) {
    pushToast(`已恢复历史对话（规格调整：${fallbacks.join('；')}）`, 'warn')
  }
}

async function submitGeneration() {
  if (!genForm.prompt.trim()) return pushToast('请先输入创作描述', 'warn')
  genLoading.value = true
  try {
    const res = await api.post('/api/v1/merchant/matrix/generations', genForm, { idempotent: true })
    pushToast(`生成任务已提交：${res.task_id}（已扣 ${res.charged_points} 点）`, 'success')
    genForm.conversation_id = res.conversation_id
    await Promise.all([loadConversations(), loadAssets(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '提交生成失败', 'error')
  } finally {
    genLoading.value = false
  }
}

// 2. Mashup
const mashupLoading = ref(false)
const mashupForm = reactive<any>({
  name: '咖啡店新品混剪成片',
  aspect_ratio: '9:16',
  bgm_style: 'upbeat',
  subtitle_preset: 'modern',
  output_count: 1,
  clips: [] as any[],
})

const gbPubModal = reactive<any>({
  open: false,
  asset_id: 0,
  title: '',
  poi_id: 0,
  product_id: 0,
  content: '',
  pois: [] as any[],
  products: [] as any[],
})

async function quickPublishToGroupBuy(m: any) {
  try {
    const [poisRes, prodsRes] = await Promise.all([
      api.get('/api/v1/merchant/group-buy/pois'),
      api.get('/api/v1/merchant/group-buy/products'),
    ])
    const poiList = Array.isArray(poisRes) ? poisRes : poisRes?.items || []
    const onSaleProds = (Array.isArray(prodsRes) ? prodsRes : prodsRes?.items || []).filter((p: any) => p.status === 'on_sale')
    if (!poiList.length) return pushToast('请先在「视频号团购 → POI」添加门店挂载地址', 'warn')
    gbPubModal.pois = poiList
    gbPubModal.products = onSaleProds
    gbPubModal.asset_id = m.result_asset_id
    gbPubModal.title = m.name || '混剪团购推广视频'
    gbPubModal.poi_id = poiList[0].id
    gbPubModal.product_id = onSaleProds[0]?.id || 0
    gbPubModal.content = `${m.name || '门店精选团购'}，点击左下角门店定位立即核销下单！`
    gbPubModal.open = true
  } catch (e: any) {
    pushToast(e.message || '加载门店与团购商品失败', 'error')
  }
}

async function confirmPublishToGroupBuy() {
  if (!gbPubModal.poi_id || !gbPubModal.asset_id) return pushToast('请选择挂载门店 POI', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/publish-tasks', {
      poi_id: gbPubModal.poi_id,
      product_id: gbPubModal.product_id || null,
      asset_id: gbPubModal.asset_id,
      title: gbPubModal.title,
      content: gbPubModal.content,
    }, { idempotencyKey: makeIdempotencyKey('mx_gb_pub') })
    gbPubModal.open = false
    pushToast('混剪成片已提交团购挂载发布！', 'success')
  } catch (e: any) {
    pushToast(e.message || '挂团购发布失败', 'error')
  }
}

function addClip(a: any) {
  const t = a.asset_type || a.file_type
  mashupForm.clips.push({
    asset_id: a.id,
    _name: a.name,
    media_type: t === 'image' ? 'image' : 'video',
    start_ms: 0,
    end_ms: 4000,
    display_ms: 2500,
  })
}

function moveClip(idx: number, delta: number) {
  const target = idx + delta
  if (target < 0 || target >= mashupForm.clips.length) return
  const tmp = mashupForm.clips[idx]
  mashupForm.clips[idx] = mashupForm.clips[target]
  mashupForm.clips[target] = tmp
}

async function submitMashup() {
  mashupLoading.value = true
  try {
    const payload = {
      name: mashupForm.name,
      aspect_ratio: mashupForm.aspect_ratio,
      bgm_style: mashupForm.bgm_style,
      subtitle_preset: mashupForm.subtitle_preset,
      output_count: 1,
      clips: mashupForm.clips.map((c: any, i: number) => ({
        asset_id: c.asset_id,
        media_type: c.media_type,
        start_ms: c.start_ms,
        end_ms: c.end_ms,
        display_ms: c.display_ms,
        order: i + 1,
      })),
    }
    const res = await api.post('/api/v1/merchant/matrix/mashups', payload, { idempotent: true })
    pushToast(`混剪成片完成：${res.task_id}，成片已入素材库 #${res.result_asset_id}`, 'success')
    await Promise.all([loadMashups(), loadAssets(), refreshMerchantSummary()])
  } catch (e: any) {
    pushToast(e.message || '混剪失败', 'error')
  } finally {
    mashupLoading.value = false
  }
}

// 3. Publish Items
const unusedOnly = ref(false)
const hashtagInput = ref('#咖啡上新 #冰拿铁 #门店打卡')
const itemForm = reactive<any>({
  group_id: null,
  media_type: 'video',
  asset_ids: [] as number[],
  platforms: ['douyin', 'channels'],
  title: '新品冰萃限时上新',
  description: '到店点单立享开业福利，双门店同步供应',
})
const selectableItemAssets = computed(() =>
  assets.value.filter((a) => (itemForm.media_type === 'video' ? (a.asset_type || a.file_type) === 'video' : (a.asset_type || a.file_type) === 'image')),
)

async function createItemGroup() {
  const name = prompt('请输入新的发布素材分组名称（如：咖啡上新活动）')
  if (!name?.trim()) return
  await api.post('/api/v1/merchant/matrix/publish-item-groups', { name: name.trim() })
  await loadItems()
  pushToast('素材分组已创建', 'success')
}

async function savePublishItem() {
  const hashtags = hashtagInput.value
    .split(/[\s,，]+/)
    .map((x) => x.trim().replace(/^#/, ''))
    .filter(Boolean)
  try {
    const res = await api.post('/api/v1/merchant/matrix/publish-items', { ...itemForm, hashtags })
    const warn = res.hashtag_warnings?.length ? `（提示：${res.hashtag_warnings.join('；')}）` : ''
    pushToast(`发布素材已保存${warn}`, 'success')
    await loadItems()
  } catch (e: any) {
    pushToast(e.message || '保存发布素材失败', 'error')
  }
}

// 4. Accounts
const showBindModal = ref(false)
const qrTicket = ref('')
const bindForm = reactive<any>({
  platform: 'douyin',
  group_id: null,
  nickname: '拾光咖啡·一分店',
  remark: '一分店抖音主号',
})

function groupNameById(gid?: number) {
  return accountGroups.value.find((g) => g.id === gid)?.name || '未分组'
}

async function createAccountGroup() {
  const name = prompt('请输入账号分组名称（如：咖啡双店矩阵组）')
  if (!name?.trim()) return
  await api.post('/api/v1/merchant/matrix/account-groups', { name: name.trim() })
  await loadAccounts()
  pushToast('账号分组已创建', 'success')
}

async function requestQr() {
  try {
    const res = await api.post('/api/v1/merchant/matrix/accounts/qr', {
      platform: bindForm.platform,
      group_id: bindForm.group_id,
      remark: bindForm.remark,
    })
    qrTicket.value = res.qr_ticket || res.ticket
  } catch (e: any) {
    pushToast(e.message || '获取二维码失败', 'error')
  }
}

async function confirmQrBind() {
  try {
    await api.post('/api/v1/merchant/matrix/accounts/bind-confirm', {
      qr_ticket: qrTicket.value,
      platform: bindForm.platform,
      group_id: bindForm.group_id,
      nickname: bindForm.nickname,
      remark: bindForm.remark,
    })
    pushToast('账号扫码绑定成功', 'success')
    qrTicket.value = ''
    showBindModal.value = false
    await loadAccounts()
  } catch (e: any) {
    pushToast(e.message || '绑定确认失败', 'error')
  }
}

async function checkAccount(id: number) {
  const res = await api.post(`/api/v1/merchant/matrix/accounts/${id}/check`)
  pushToast(`账号检测结果：${res.auth_status}`, 'info')
  await loadAccounts()
}

async function unbindAccount(id: number) {
  if (!confirm('解绑后将清理该账号登录环境，确定解绑吗？')) return
  await api.delete(`/api/v1/merchant/matrix/accounts/${id}`)
  pushToast('账号已解绑', 'success')
  await loadAccounts()
}

// 4.1 Browser Cookie session + Quick Publish
const cookieTarget = ref<any>(null)
const cookieForm = reactive({ browser_profile_name: 'default_chrome', cookie_text: '' })
const showQuickPub = ref(false)
const quickPubAssetId = ref<number | null>(null)
const quickPubTitle = ref('')

function openCookieModal(acc: any) {
  cookieTarget.value = acc
  cookieForm.browser_profile_name = acc.browser_profile_name || `profile_${acc.platform}_${acc.id}`
  cookieForm.cookie_text = ''
}

async function saveCookieSession(clear = false) {
  if (!cookieTarget.value) return
  try {
    await api.put(`/api/v1/merchant/matrix/accounts/${cookieTarget.value.id}/browser-session`, {
      auth_mode: clear ? 'demo' : 'browser_cookie',
      browser_profile_name: cookieForm.browser_profile_name.trim(),
      cookie_text: clear ? '' : cookieForm.cookie_text.trim(),
      clear_cookie: clear,
    })
    pushToast(clear ? '已清空浏览器登录态' : '账号浏览器登录态 Cookie 已安全保存', 'success')
    cookieTarget.value = null
    await loadAccounts()
  } catch (e: any) {
    pushToast(e.message || '保存登录态失败', 'error')
  }
}

function openQuickPublish(m: any) {
  quickPubAssetId.value = m.result_asset_id || m.asset_id || null
  quickPubTitle.value = m.name || '混剪推广短视频'
  showQuickPub.value = true
}

// 5. Publish & Plans
const weekdayOptions = [
  { value: 1, label: '周一' },
  { value: 2, label: '周二' },
  { value: 3, label: '周三' },
  { value: 4, label: '周四' },
  { value: 5, label: '周五' },
  { value: 6, label: '周六' },
  { value: 7, label: '周日' },
]
const onceRunAtLocal = ref('')
const previewResult = ref<any>(null)
const selectedRecord = ref<any>(null)
const recordFilter = reactive({ batch_id: '', account_id: '', status: '' })
const planForm = reactive<any>({
  name: '咖啡上新两平台三号日发6条',
  schedule_type: 'daily',
  weekdays: [3, 5] as number[],
  time_window_start: '09:00',
  time_window_end: '21:00',
  daily_target: 6,
  total_target: 18,
  account_select_mode: 'group',
  account_ids: [] as number[],
  account_group_id: null,
  item_group_id: null,
  allow_reuse: true,
})

const previewLoading = ref(false)
const publishSubmitting = ref(false)
const planSubmitting = ref(false)
let previewSeq = 0
let immediateIdemKey = makeIdempotencyKey('matrix_imm')
let planIdemKey = makeIdempotencyKey('matrix_plan')

watch([() => ({ ...planForm }), onceRunAtLocal], () => {
  previewSeq++
  previewLoading.value = false
  previewResult.value = null
  immediateIdemKey = makeIdempotencyKey('matrix_imm')
  planIdemKey = makeIdempotencyKey('matrix_plan')
}, { deep: true })

function buildPublishPayload(forImmediate = false) {
  const payload: any = {
    name: planForm.name,
    schedule_type: planForm.schedule_type,
    time_window_start: planForm.time_window_start,
    time_window_end: planForm.time_window_end,
    daily_target: planForm.daily_target,
    total_target: planForm.total_target,
    account_select_mode: planForm.account_select_mode,
    item_group_id: planForm.item_group_id,
    allow_reuse: planForm.allow_reuse,
  }
  if (planForm.account_select_mode === 'accounts') {
    payload.account_ids = [...planForm.account_ids]
  } else {
    payload.account_group_id = planForm.account_group_id
  }
  if (!forImmediate && planForm.schedule_type === 'weekdays') {
    payload.weekdays = [...planForm.weekdays]
  }
  if (!forImmediate && planForm.schedule_type === 'once') {
    if (!onceRunAtLocal.value) {
      throw new Error('请先选择一次性定时的执行日期与时间（北京时间）')
    }
    const iso = `${onceRunAtLocal.value.length === 16 ? onceRunAtLocal.value + ':00' : onceRunAtLocal.value}+08:00`
    if (new Date(iso).getTime() <= Date.now()) {
      throw new Error('一次性定时时间不能早于当前北京时间')
    }
    payload.run_at = iso
  }
  return payload
}

async function previewPlan(publishMode: 'plan' | 'immediate' = 'plan') {
  const seq = ++previewSeq
  previewLoading.value = true
  previewResult.value = null
  try {
    const payload = { ...buildPublishPayload(publishMode === 'immediate'), publish_mode: publishMode }
    const res = await api.post('/api/v1/merchant/matrix/publish/preview', payload)
    // 丢弃并发乱序迟到的旧表单预览响应
    if (seq !== previewSeq) return
    previewResult.value = res
    pushToast(`已生成${publishMode === 'immediate' ? '立即发布' : '定时排期'}安排预览，请核对全部账号与内容匹配`, 'info')
  } catch (e: any) {
    if (seq !== previewSeq) return
    pushToast(e.message || '预览失败', 'error')
  } finally {
    if (seq === previewSeq) previewLoading.value = false
  }
}

async function submitImmediate() {
  if (publishSubmitting.value) return
  publishSubmitting.value = true
  try {
    const payload = buildPublishPayload(true)
    const res = await api.post('/api/v1/merchant/matrix/publish/immediate', payload, { idempotencyKey: immediateIdemKey })
    immediateIdemKey = makeIdempotencyKey('matrix_imm')
    pushToast(`已提交立即发布批次 ${res.batch_id}，共 ${(res.records || []).length} 条`, 'success')
    await loadRecords()
    tab.value = 'records'
  } catch (e: any) {
    pushToast(e.message || '立即发布失败', 'error')
  } finally {
    publishSubmitting.value = false
  }
}

async function savePlan() {
  if (planSubmitting.value) return
  planSubmitting.value = true
  try {
    const payload = buildPublishPayload()
    await api.post('/api/v1/merchant/matrix/publish/plans', payload, { idempotencyKey: planIdemKey })
    planIdemKey = makeIdempotencyKey('matrix_plan')
    pushToast('定时发布计划已保存，账号成员与素材快照已冻结', 'success')
    await loadPlans()
  } catch (e: any) {
    pushToast(e.message || '保存计划失败', 'error')
  } finally {
    planSubmitting.value = false
  }
}

function resetRecordFilter() {
  recordFilter.batch_id = ''
  recordFilter.account_id = ''
  recordFilter.status = ''
  loadRecords()
}

function recordStatusLabel(s: string) {
  const m: Record<string, string> = {
    success: '已发布成功',
    failed: '发布失败',
    pending_verify: '待核对（请先去平台确认）',
    cancelled_before_submit: '已取消（未提交平台）',
  }
  return m[s] || s
}

async function loadAssets() {
  const res = await api.get('/api/v1/merchant/assets', { page_size: 200 })
  assets.value = Array.isArray(res) ? res : res?.items || []
}
async function loadConversations() {
  const res = await api.get('/api/v1/merchant/matrix/conversations')
  conversations.value = Array.isArray(res) ? res : res?.items || []
}
async function loadMashups() {
  const res = await api.get('/api/v1/merchant/matrix/mashups')
  mashups.value = Array.isArray(res) ? res : res?.items || []
}
async function loadItems() {
  const [g, it] = await Promise.all([
    api.get('/api/v1/merchant/matrix/publish-item-groups'),
    api.get('/api/v1/merchant/matrix/publish-items', { unused_only: unusedOnly.value ? 'true' : '' }),
  ])
  itemGroups.value = Array.isArray(g) ? g : g?.items || []
  publishItems.value = Array.isArray(it) ? it : it?.items || []
  if (!itemForm.group_id && itemGroups.value[0]) itemForm.group_id = itemGroups.value[0].id
  if (!planForm.item_group_id && itemGroups.value[0]) planForm.item_group_id = itemGroups.value[0].id
}
async function loadAccounts() {
  const [g, a] = await Promise.all([
    api.get('/api/v1/merchant/matrix/account-groups'),
    api.get('/api/v1/merchant/matrix/accounts'),
  ])
  accountGroups.value = Array.isArray(g) ? g : g?.items || []
  accounts.value = Array.isArray(a) ? a : a?.items || []
  if (!planForm.account_group_id && accountGroups.value[0]) planForm.account_group_id = accountGroups.value[0].id
}
async function loadPlans() {
  const res = await api.get('/api/v1/merchant/matrix/publish/plans')
  plans.value = Array.isArray(res) ? res : res?.items || []
}
async function loadRecords() {
  const res = await api.get('/api/v1/merchant/matrix/publish/records', {
    batch_id: recordFilter.batch_id.trim(),
    account_id: recordFilter.account_id,
    status: recordFilter.status,
  })
  records.value = Array.isArray(res) ? res : res?.items || []
}

async function loadAll() {
  try {
    const mRes = await api.get('/api/v1/merchant/matrix/models')
    models.value = Array.isArray(mRes) ? mRes : mRes?.items || []
    if (!genForm.model_code && currentModels.value[0]) genForm.model_code = currentModels.value[0].model_code
    await Promise.all([loadAssets(), loadConversations(), loadMashups(), loadItems(), loadAccounts(), loadPlans(), loadRecords()])
  } catch (e: any) {
    pushToast(e.message || '加载短视频矩阵失败', 'error')
  }
}

onMounted(loadAll)
</script>
