<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>{{ tab === 'create' ? '视频矩阵 · 创作工作台' : '视频矩阵工作台（自媒体账号 · 视频剪辑 · 发布演示）' }}</h2>
        <div class="page-subtitle">{{ tab === 'create' ? '选择合适的模型，把门店灵感变成图片与视频。' : '管理多平台账号、混剪成片并演练多账号发布。当前只生成模拟记录或加入队列，不会向外部平台发送内容。' }}</div>
      </div>
      <button class="btn btn-sm" @click="loadAll">刷新矩阵数据</button>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'create' }" @click="tab = 'create'">1. 创作工作台（生图/生视频）</button>
      <button class="tab-btn" :class="{ active: tab === 'mashup' }" @click="tab = 'mashup'">2. 多素材混剪成片</button>
      <button class="tab-btn" :class="{ active: tab === 'items' }" @click="tab = 'items'">3. 发布素材（与原文件分离）</button>
      <button class="tab-btn" :class="{ active: tab === 'accounts' }" @click="tab = 'accounts'">4. 多平台账号与分组</button>
      <button class="tab-btn" :class="{ active: tab === 'publish' }" @click="tab = 'publish'">5. 模拟发布与轮排计划</button>
      <button class="tab-btn" :class="{ active: tab === 'records' }" @click="tab = 'records'">6. 逐账号发布记录</button>
    </div>

    <!-- 1. 创作工作台 -->
    <section v-if="tab==='create'" class="matrix-studio">
      <p v-if="studioCatalogMessage" class="studio-warning" role="status">{{ studioCatalogMessage }}</p>
      <header class="studio-heading"><div><h2>把灵感，变成下一支好作品</h2><p>从一句想法开始，创作属于你的门店内容。</p></div><div class="row"><button class="btn" @click="tab='mashup'">🎬 混剪成片剪辑</button><button class="btn" @click="showTasks=true">☰ 生成任务</button></div></header>
      <div class="studio-toolbar"><div class="capability-tags"><span>多模型创作</span><span>图片 · 视频</span><span>参考图 · 首尾帧</span></div><div class="row"><button class="btn btn-sm" @click="showHistory=true">🕒 历史对话</button><button class="btn btn-sm" @click="newConversation">📝 新建对话</button></div></div>
      <div v-if="!activeGenerations.length" class="studio-empty">
        <svg class="studio-orb" viewBox="0 0 300 260" role="img" aria-label="灵感星球"><defs><radialGradient id="orb-surface" cx="32%" cy="24%" r="80%"><stop offset="0" stop-color="#fff7fc"/><stop offset=".4" stop-color="#f1cadb"/><stop offset=".8" stop-color="#c17c9b"/><stop offset="1" stop-color="#7b375c"/></radialGradient><clipPath id="orb-clip"><circle cx="150" cy="128" r="88"/></clipPath><filter id="orb-shadow"><feGaussianBlur stdDeviation="7"/></filter></defs><ellipse cx="152" cy="233" rx="75" ry="9" fill="#8c4261" opacity=".13" filter="url(#orb-shadow)"/><circle cx="150" cy="128" r="88" fill="url(#orb-surface)"/><g clip-path="url(#orb-clip)" stroke="#fff3fa" stroke-width=".9" fill="none" opacity=".8"><ellipse cx="150" cy="128" rx="29" ry="88"/><ellipse cx="150" cy="128" rx="61" ry="88"/><ellipse cx="150" cy="128" rx="88" ry="30"/><ellipse cx="150" cy="128" rx="88" ry="61"/><path d="M62 128h176M150 40v176M71 89q79 24 158 0M71 167q79-24 158 0"/></g><path d="M211 42l8 23 23 8-23 8-8 23-8-23-23-8 23-8z" fill="#914468"/><path d="M76 169l5 15 15 5-15 5-5 15-5-15-15-5 15-5z" fill="#f2d5e2"/><circle cx="240" cy="144" r="3" fill="#ac698a"/></svg>
        <h3>今天，想创作什么？</h3><p>新品展示、探店故事、节日活动，让一个好想法开始生长。</p><div class="idea-prompts"><button @click="genForm.prompt='用温暖自然光拍摄门店新品，镜头缓慢推近，突出产品细节'">拍一支新品短片 ↗</button><button @click="switchGenMode('image');genForm.prompt='为门店新品设计一张简洁有质感的宣传图'">设计新品宣传图 ↗</button></div>
      </div>
      <div v-else class="studio-conversation"><article v-for="g in activeGenerations" :key="g.task_id" class="studio-turn"><p class="user-brief">{{ g.prompt }}</p><div class="turn-result"><div class="row"><strong>{{ g.model_code }}</strong><span>{{ g.status==='completed'?'创作完成':g.status==='failed'?'生成失败':'正在生成' }}</span></div><video v-if="g.mode==='video' && g.result_url" :src="g.result_url" controls playsinline preload="metadata"></video><img v-else-if="g.result_url" :src="g.result_url" alt="生成的作品" /><p v-if="g.failure_reason">{{ g.failure_reason }}</p><div class="row"><a v-if="g.result_url" :href="g.result_url" download class="btn btn-sm">下载作品</a><button v-if="g.result_asset_id" class="btn btn-sm" @click="openQuickPublish(g)">一键发布</button><span>{{ g.charged_points }} 积分</span></div></div></article></div>
      <div class="studio-composer">
        <div class="composer-top"><select v-model="genForm.mode" class="select" aria-label="创作类型" @change="switchGenMode(genForm.mode)"><option value="video">视频生成</option><option value="image">图片生成</option></select><select v-model="genForm.generation_mode" class="select" aria-label="生成方式"><option value="text">按文字</option><option v-if="genForm.mode==='video'" value="first_last_frame">首尾帧</option><option value="reference_images">参考图</option></select><button class="composer-model" @click="showStudioModels=true">{{ selectedModel?.short_label || selectedModel?.label || selectedModel?.spec_label || '选择模型' }} <small>{{ selectedModel?.price_label || '比较模型价格' }}</small>⌄</button></div>
        <p v-if="studioWarning" class="studio-warning">{{ studioWarning }} <button class="btn btn-sm" @click="recommendStudioModel">推荐支持模型</button></p>
        <textarea v-model="genForm.prompt" class="composer-input" rows="3" placeholder="描述你的创意，输入 @ 引用门店或商品图片…" aria-label="创作描述" @keydown="onComposerKeydown" @input="onComposerInput"></textarea>
        <div v-if="genForm.generation_mode==='first_last_frame'" class="composer-frames"><button class="btn" @click="openStudioAssets('first')">{{ genForm.first_frame_asset_id?`首帧 #${genForm.first_frame_asset_id} · 替换`:'＋ 添加首帧' }}</button><button class="btn" aria-label="互换首尾帧" @click="swapStudioFrames">⇄</button><button class="btn" @click="openStudioAssets('last')">{{ genForm.last_frame_asset_id?`尾帧 #${genForm.last_frame_asset_id} · 替换`:'＋ 添加尾帧' }}</button></div>
        <div v-if="genForm.generation_mode==='reference_images' && genForm.ref_asset_ids.length" class="composer-refs"><button v-for="(id,index) in genForm.ref_asset_ids" :key="id" class="btn btn-sm" @click="openStudioAssets('references')">{{ index+1 }} · 素材 #{{ id }} ↗</button></div>
        <div class="composer-controls"><div class="row composer-specs"><select v-model="genForm.aspect_ratio" class="select" aria-label="比例"><option v-for="r in availableRatios" :key="r">{{ r }}</option></select><select v-model="genForm.resolution" class="select" aria-label="清晰度"><option v-for="r in availableResolutions" :key="r">{{ r }}</option></select><select v-if="genForm.mode==='video' && availableDurations.length" v-model.number="genForm.duration_sec" class="select" aria-label="时长"><option v-for="d in availableDurations" :key="d" :value="d">{{ d }} 秒</option></select><label v-else-if="genForm.mode==='video'" class="composer-duration"><input v-model.number="genForm.duration_sec" type="number" min="1" max="60" aria-label="时长秒数" />秒</label><label v-if="genForm.mode==='video'" class="composer-audio"><input type="checkbox" :disabled="selectedModel?.audio_mode!=='toggle'" :checked="selectedModel?.audio_mode==='fixed_on'||!!genForm.generate_audio" @change="genForm.generate_audio=($event.target as HTMLInputElement).checked" />{{ selectedModel?.audio_mode==='fixed_on'?'固定音频':'生成音频' }}</label></div><div class="row"><button class="btn btn-sm" @click="openStudioAssets('references')">@ 引用素材 / 上传</button><button v-if="genForm.mode==='video'" class="btn btn-sm" @click="showOptimizer=!showOptimizer">✨ 优化分镜</button><button class="studio-send" :disabled="genLoading || studioRetryAvailable || !!studioWarning || !studioQuote?.can_submit" aria-label="发送生成任务" @click="submitGeneration">{{ genLoading?'…':'↑' }}</button></div></div>
        <PromptOptimizer :variables="{}" v-if="showOptimizer && genForm.mode==='video'" :app-code="genForm.mode==='video'?'video_gen':'product_image'" :raw-prompt="genForm.prompt" :duration-sec="genForm.duration_sec" :aspect-ratio="genForm.aspect_ratio" :collapsed="false" @optimized="genForm.prompt=$event.optimized_prompt" @restore="genForm.prompt=$event" />
        <details class="composer-notes"><summary>补充要求</summary><textarea v-model="genForm.extra_notes" class="textarea" rows="2" maxlength="4000" placeholder="光线、节奏或需要避免的内容"></textarea></details>
        <div class="composer-bottom"><span>参考图 {{ genForm.ref_asset_ids.length }}/{{ selectedModel?.max_ref_images ?? 0 }}</span><strong>预计消耗 {{ studioQuote?.estimated_total || studioEstimate }} 积分</strong><span>输入 @ 引用素材 · Enter 发送</span></div>
        <button v-if="studioRetryAvailable" class="btn" :disabled="genLoading" @click="replayStudioSubmission">查询上次提交（保留原请求，不重复扣费）</button><p v-if="studioQuoteError" class="studio-warning" role="alert">{{ studioQuoteError }} <button class="btn btn-sm" @click="refreshStudioQuote">重新报价</button></p>
      </div>
      <div class="studio-drafts"><CreativeDraftBar entry="matrix_studio" app-code="matrix" :title="genForm.prompt.slice(0,40)" :form="studioDraftForm" :existing-id="genForm.draft_id" :existing-version="genForm.draft_version" @restore="Object.assign(genForm,$event)" @saved="genForm.draft_id=$event.id;genForm.draft_version=$event.version" /></div>
      <ModelPickerModal :open="showStudioModels" :models="currentModels" :duration-sec="genForm.duration_sec" :selected-key="studioModelSelection" @select="studioModelSelection=$event" @close="showStudioModels=false" />
      <AssetPickerModal :open="studioAssetsOpen" :selected="studioPickerSelection" :max="studioPickerTarget==='references'?(selectedModel?.max_ref_images || 9):1" :mode="genForm.generation_mode" @select="selectStudioAssets" @uploaded="assets.push($event)" @close="studioAssetsOpen=false" />
      <div v-if="showHistory || showTasks" class="studio-history-mask" @click.self="showHistory=false;showTasks=false"><aside class="studio-history" role="dialog" aria-modal="true" :aria-label="showTasks?'生成任务':'历史对话'" @keydown.esc="showHistory=false;showTasks=false"><header><h3>{{ showTasks?'生成任务':'历史对话' }}</h3><button class="btn" @click="showHistory=false;showTasks=false">关闭</button></header><p v-if="!conversations.length">暂无记录，发送第一条创作描述开始。</p><button v-for="c in conversations" :key="c.id" class="history-conversation" @click="selectConversation(c);showHistory=false;showTasks=false"><strong>{{ c.title || '未命名对话' }}</strong><span>{{ c.last_prompt }}</span><small v-for="g in c.generations || []" :key="g.id">{{ g.model_code }} · {{ g.status }} · {{ g.charged_points }} 积分</small></button></aside></div>
    </section>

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

        <div class="mashup-sections">
          <section v-for="section in mashupSections" :key="section.key" class="mashup-section">
            <div class="row" style="justify-content: space-between"><strong>{{ section.title }}</strong><span class="badge badge-gray">{{ section.key === 'clips' ? '必选 · 可多段' : '可选 · 1 段' }}</span></div>
            <p class="field-hint">{{ section.hint }}</p>
            <details class="mashup-library"><summary>＋ 从素材库选择{{ section.key === 'clips' ? '片中内容' : section.key === 'intro' ? '片头' : '片尾' }}</summary><div class="mashup-assets">
              <button v-for="a in mediaAssets" :key="a.id" type="button" class="btn btn-sm" @click="addClip(a, section.key)">＋ {{ a.name }} · {{ (a.asset_type || a.file_type) === 'image' ? '图片' : '视频' }}</button>
              <span v-if="!mediaAssets.length" class="field-hint">素材库暂无视频或图片，请先到素材中心上传。</span>
            </div></details>
            <div v-for="(clip, idx) in sectionClips(section.key)" :key="`${section.key}-${idx}`" class="mashup-clip">
              <div class="row" style="justify-content: space-between; flex-wrap: wrap"><strong>{{ section.key === 'clips' ? `第 ${idx + 1} 段 · ` : '' }}{{ clip._name || `素材 #${clip.asset_id}` }}</strong><div class="row">
                <template v-if="section.key === 'clips'"><button class="btn btn-sm" :disabled="idx === 0" @click="moveClip(idx, -1)">上移</button><button class="btn btn-sm" :disabled="idx === mashupForm.clips.length - 1" @click="moveClip(idx, 1)">下移</button></template>
                <button class="btn btn-sm btn-soft" @click="removeSectionClip(section.key, idx)">{{ section.key === 'clips' ? '移出' : '清除' }}</button>
              </div></div>
              <div class="row" style="margin-top: 12px; flex-wrap: wrap">
                <template v-if="clip.media_type === 'video'"><label class="field-hint">开始（毫秒）<input v-model.number="clip.start_ms" type="number" min="0" step="1" class="input mono" style="width: 120px" /></label><label class="field-hint">结束（留空=整段视频）<input v-model.number="clip.end_ms" type="number" min="1" step="1" class="input mono" style="width: 180px" placeholder="留空=整段视频" aria-label="结束时间（毫秒），留空=整段视频" /></label></template>
                <label v-else class="field-hint">图片展示时长（毫秒）<input v-model.number="clip.display_ms" type="number" min="500" max="30000" step="100" class="input mono" style="width: 140px" /></label>
              </div>
            </div>
            <p v-if="!sectionClips(section.key).length" class="mashup-empty">{{ section.key === 'clips' ? '添加至少一段主内容，可上下调整镜头顺序。' : '未选择，可跳过此段。' }}</p>
          </section>
        </div>

        <div v-if="mashupError" class="alert alert-red" role="alert">{{ mashupError }}</div>
        <div class="row">
          <span class="field-hint">视频默认使用整段，结束时间超过片长时自动截断；成片保存到素材中心。</span>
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
                    <button v-if="m.result_url" class="btn btn-primary" @click="mashupPreview = m">👁 预览播放</button>
                    <button v-if="m.result_asset_id" class="btn btn-primary" @click="openQuickPublish(m)">🚀 一键发布</button>
                    <a v-if="m.result_url" :href="m.result_url" :download="`${m.name || '混剪成片'}.mp4`" class="btn">下载成片</a>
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
            <div v-if="qrImageUrl" style="text-align: center">
              <img :src="qrImageUrl" alt="平台账号绑定二维码" style="width: 260px; height: 260px; max-width: 100%; border: 14px solid white; background: white; border-radius: 12px" />
              <p class="field-hint">请使用所选平台扫码，完成后点击下方「扫码确认绑定」。二维码 5 分钟内有效。</p>
              <p v-if="qrProvider === 'mock'" class="alert alert-info">当前为演示绑定二维码，仅用于体验流程，不会登录真实平台账号。</p>
            </div>
          </div>
          <div class="modal-footer">
            <button class="btn" :disabled="qrLoading" @click="requestQr">{{ qrLoading ? '正在生成…' : qrImageUrl ? '刷新登录二维码' : '获取登录二维码' }}</button>
            <button class="btn btn-primary" style="min-height: 48px" :disabled="!qrTicket || qrLoading" @click="confirmQrBind">扫码确认绑定</button>
          </div>
        </div>
      </div>
    </div>

    <!-- 5. 立即发布与轮排计划 -->
    <div v-if="tab === 'publish'" class="grid-2">
      <div class="card stack">
        <div class="card-title">多账号模拟发布（保存计划时冻结成员与素材快照）</div>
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
          <button class="btn" :disabled="previewLoading" @click="previewPlan('immediate')">预览模拟发布</button>
          <button class="btn btn-soft" :disabled="publishSubmitting" @click="submitImmediate">
            {{ publishSubmitting ? '正在模拟…' : '按当前匹配模拟发布' }}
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
        <div class="card-title">已保存模拟计划（含固化快照）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>计划名</th><th>节奏</th><th>快照成员 / 素材</th><th>下次执行(北京)</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="p in plans" :key="p.id">
                <td><strong>{{ p.name }}</strong></td>
                <td class="mono">日 {{ p.daily_target }} / 总 {{ p.total_target }}</td>
                <td class="mono">{{ (p.members_snapshot || []).length }} 账号 / {{ (p.items_snapshot || []).length }} 素材</td>
                <td class="mono">{{ String(p.next_run_at || '-').slice(0, 19).replace('T', ' ') }}</td>
                <td><span class="badge badge-blue">{{ planStatusLabels[p.status] || p.status }}</span></td>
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
        <span>逐账号发布记录（模拟和排队均未外发，待核对时请勿整批重发）</span>
        <button class="btn btn-sm" @click="loadRecords">刷新记录</button>
      </div>
      <div class="toolbar">
        <input v-model="recordFilter.batch_id" class="input mono" style="width: 210px" placeholder="按批次号筛选" @keyup.enter="loadRecords" />
        <select v-model="recordFilter.account_id" class="select" style="width: 180px" @change="loadRecords">
          <option value="">全部发布账号</option>
          <option v-for="acc in accounts" :key="acc.id" :value="String(acc.id)">[{{ acc.platform }}] {{ acc.nickname }}</option>
        </select>
        <select v-model="recordFilter.status" class="select" style="width: 180px" @change="loadRecords">
          <option value="">全部状态</option>
          <option v-for="(state, code) in publishStatuses" :key="code" :value="code">{{ state.label }}</option>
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
                <span class="badge" :class="publishStatus(r).badge">
                  {{ publishStatus(r).label }}
                </span>
              </td>
              <td class="mono">{{ String(r.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
              <td><button class="btn btn-sm" @click="selectedRecord = r">详情</button></td>
            </tr>
            <tr v-if="!records.length"><td colspan="7" class="empty-state">{{ recordHint || '暂无发布记录' }}</td></tr>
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
            <div><strong>当前状态：</strong><span class="badge" :class="publishStatus(selectedRecord).badge">{{ publishStatus(selectedRecord).label }}</span></div>
            <div><strong>处理说明：</strong>{{ selectedRecord.reason || selectedRecord.failure_reason || selectedRecord.detail || '暂无其他说明' }}</div>
            <div><strong>记录时间：</strong><span class="mono">{{ selectedRecord.created_at }}</span></div>
            <div v-if="selectedRecord.status === 'pending_verify'" class="alert alert-warn">
              请先逐一核对账号和作品状态，切勿整批重发。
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
    <div v-if="mashupPreview" class="modal-mask" role="dialog" aria-modal="true" aria-label="混剪成片预览" @click.self="mashupPreview = null" @keydown.esc="mashupPreview = null">
      <div class="modal-box" style="width: min(800px, 94vw)">
        <div class="modal-header"><h3>{{ mashupPreview.name }}</h3><button class="btn" @click="mashupPreview = null">关闭预览</button></div>
        <video :src="mashupPreview.result_url" controls autoplay playsinline style="width: 100%; max-height: 65vh; background: #111; border-radius: 12px"></video>
        <div class="modal-footer"><a :href="mashupPreview.result_url" download class="btn">下载成片</a><button class="btn btn-primary" @click="openQuickPublish(mashupPreview); mashupPreview = null">🚀 一键发布</button></div>
      </div>
    </div>
    <QuickPublishModal
      :visible="showQuickPub"
      :asset-id="quickPubAssetId"
      :default-title="quickPubTitle"
      @close="showQuickPub = false"
    />
  </div>
</template>

<script setup lang="ts">
import AssetPickerModal from '@/components/AssetPickerModal.vue'
import CreativeDraftBar from '@/components/CreativeDraftBar.vue'
import ModelPickerModal from '@/components/ModelPickerModal.vue'
import PromptOptimizer from '@/components/PromptOptimizer.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary, session } from '@/store/session'
import QuickPublishModal from '@/components/QuickPublishModal.vue'
import { publishBatchSummary, publishStatus, publishStatuses } from '@/components/matrixPublishStatus'

const route = useRoute()
const tab = ref<'create' | 'mashup' | 'items' | 'accounts' | 'publish' | 'records'>(route.query.tab === 'records' ? 'records' : 'create')
const models = ref<any[]>([])
const studioCatalogMessage = ref('')
const assets = ref<any[]>([])
const conversations = ref<any[]>([])
const mashups = ref<any[]>([])
const itemGroups = ref<any[]>([])
const publishItems = ref<any[]>([])
const accountGroups = ref<any[]>([])
const accounts = ref<any[]>([])
const plans = ref<any[]>([])
const records = ref<any[]>([])
const recordHint = ref('')
const planStatusLabels: Record<string, string> = { scheduled: '待模拟', running: '模拟中', completed: '计划结束' }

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
  channel_id: null, generation_mode:'text', first_frame_asset_id:null, last_frame_asset_id:null, generate_audio:null, extra_notes:'', draft_id:null,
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
const selectedModel = computed(() => currentModels.value.find((m) => m.model_code === genForm.model_code && (m.channel_id??null)===(genForm.channel_id??null)) || currentModels.value[0])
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
  const first = currentModels.value[0]
  if (first) {genForm.model_code = first.model_code;genForm.channel_id=first.channel_id??null}
}

function newConversation() {
  if(studioRetryAvailable.value)return pushToast('请先查询上次提交结果','warn')
  genForm.draft_id=null;genForm.draft_version=0
  genForm.conversation_id = null
  genForm.prompt = ''
}

function selectConversation(c: any) {
  const latest = (c.generations || []).at(-1)
  const targetMode: 'image' | 'video' = (latest?.mode || c.mode) === 'image' ? 'image' : 'video'
  genForm.conversation_id = c.id
  genForm.mode = targetMode
  genForm.prompt = latest?.prompt || c.last_prompt || ''
  Object.assign(genForm,{generation_mode:latest?.generation_mode || (latest?.ref_asset_ids?.length?'reference_images':'text'),first_frame_asset_id:latest?.first_frame_asset_id??null,last_frame_asset_id:latest?.last_frame_asset_id??null,generate_audio:latest?.generate_audio??null,extra_notes:latest?.extra_notes||''})

  const modeModels = models.value.filter((m) => (targetMode === 'video' ? m.service_type === 'video_gen' : m.service_type === 'image_gen'))
  const matchedModel = modeModels.find((m) => m.model_code === latest?.model_code && (m.channel_id??null)===(latest?.channel_id??null)) || modeModels[0]
  const fallbacks: string[] = []
  if (matchedModel) {
    if (latest?.model_code && matchedModel.model_code !== latest.model_code) {
      fallbacks.push(`模型 ${latest.model_code} 不可用，已切换为 ${matchedModel.spec_label}`)
    }
    genForm.model_code = matchedModel.model_code
    genForm.channel_id = matchedModel.channel_id ?? null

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
  genForm.ref_asset_ids = restoredRefs
  if(restoredRefs.length>maxRef)fallbacks.push('已保留超出当前模型上限的参考图，请调整后提交')
  if (fallbacks.length) {
    pushToast(`已恢复历史对话（规格调整：${fallbacks.join('；')}）`, 'warn')
  }
}

const showHistory=ref(false),showTasks=ref(false),showStudioModels=ref(false),showOptimizer=ref(false)
const activeGenerations=computed(()=>conversations.value.find(c=>c.id===genForm.conversation_id)?.generations || [])
const studioQuote=ref<any>(null),studioQuoteError=ref(''),studioRetryAvailable=ref(false)
let studioQuoteRevision=0,studioRequestKey='',studioRequestBody:any=null,studioQuotedContext=''
const studioModelSelection=computed({get:()=>`${genForm.channel_id??'legacy'}:${genForm.model_code}`,set:(key:string)=>{const model=currentModels.value.find(m=>`${m.channel_id??'legacy'}:${m.model_code}`===key);if(model){genForm.channel_id=model.channel_id??null;genForm.model_code=model.model_code;syncSpecDefaults(model)}}})
const studioWarning=computed(()=>selectedModel.value?.supported_modes && !selectedModel.value.supported_modes.includes(genForm.generation_mode)?'当前模型不支持此生成方式，已保留图片。':'')
function recommendStudioModel(){const m=currentModels.value.find(m=>m.supported_modes?.includes(genForm.generation_mode));if(m)studioModelSelection.value=`${m.channel_id??'legacy'}:${m.model_code}`;else pushToast('暂无支持的模型','warn')}
const studioEstimate=computed(()=>{const m=selectedModel.value;const unit=Number(m?.sale_unit_price??m?.sale_price_points);return Number.isFinite(unit)&&m?.priced?(unit*(m.billing_unit==='second'?Number(genForm.duration_sec):1)).toFixed(2):'—'})
const studioDraftForm=computed(()=>{const {draft_id,draft_version,...rest}=genForm;return rest})
function studioParams(){const {draft_version,...values}=genForm;return {...values,ref_asset_ids:genForm.generation_mode==='reference_images'?genForm.ref_asset_ids:[],first_frame_asset_id:genForm.generation_mode==='first_last_frame'?genForm.first_frame_asset_id:null,last_frame_asset_id:genForm.generation_mode==='first_last_frame'?genForm.last_frame_asset_id:null,generate_audio:selectedModel.value?.audio_mode==='fixed_on'?true:selectedModel.value?.audio_mode==='unsupported'?false:genForm.generate_audio}}
function studioQuoteContext(){return JSON.stringify([genForm.extra_notes||'',genForm.draft_id??null])}
async function refreshStudioQuote(){const revision=++studioQuoteRevision,context=studioQuoteContext();studioQuote.value=null;studioQuoteError.value='';if(!genForm.model_code)return;try{const result=await api.post('/api/v1/merchant/matrix/studio/quote',studioParams());if(revision===studioQuoteRevision){studioQuote.value=result;studioQuotedContext=context}}catch(e:any){if(revision===studioQuoteRevision)studioQuoteError.value=e.message||'报价失败'}}
watch(()=>JSON.stringify([
  genForm.mode, genForm.channel_id, genForm.model_code, genForm.generation_mode,
  genForm.duration_sec, genForm.aspect_ratio, genForm.resolution, genForm.generate_audio,
  genForm.ref_asset_ids, genForm.first_frame_asset_id, genForm.last_frame_asset_id,
]),()=>{void refreshStudioQuote()})
const studioAssetsOpen=ref(false),studioPickerTarget=ref('references')
const studioPickerSelection=computed(()=>studioPickerTarget.value==='references'?genForm.ref_asset_ids:[studioPickerTarget.value==='first'?genForm.first_frame_asset_id:genForm.last_frame_asset_id].filter(Boolean))
function openStudioAssets(target:string){studioPickerTarget.value=target;if(target==='references')genForm.generation_mode='reference_images';studioAssetsOpen.value=true}
function selectStudioAssets(ids:number[]){if(studioPickerTarget.value==='references')genForm.ref_asset_ids=ids;else genForm[studioPickerTarget.value==='first'?'first_frame_asset_id':'last_frame_asset_id']=ids[0]??null}
function swapStudioFrames(){[genForm.first_frame_asset_id,genForm.last_frame_asset_id]=[genForm.last_frame_asset_id,genForm.first_frame_asset_id]}
function onComposerInput(event:Event){const target=event.target as HTMLTextAreaElement;if(target.value.slice(0,target.selectionStart).endsWith('@'))openStudioAssets('references')}
async function onComposerKeydown(event:KeyboardEvent){if(event.key==='Enter'&&!event.shiftKey&&!event.isComposing&&event.keyCode!==229){event.preventDefault();await submitGeneration()}}
async function submitGeneration() {
  if(genLoading.value)return
  if(studioRetryAvailable.value)return replayStudioSubmission()
  if (!genForm.prompt.trim()) return pushToast('请先输入创作描述', 'warn')
  if(studioWarning.value)return pushToast(studioWarning.value,'warn')
  genLoading.value = true
  try {
    if(!studioQuote.value || Date.parse(studioQuote.value.expires_at)<=Date.now() || studioQuotedContext!==studioQuoteContext())await refreshStudioQuote()
    if(!studioQuote.value?.can_submit)return pushToast(studioQuoteError.value||'请先确认报价与余额','warn')
    const body={...studioParams(),quote_id:studioQuote.value.quote_id}
    if(!studioRequestBody || JSON.stringify({...studioRequestBody,quote_id:null})!==JSON.stringify({...body,quote_id:null})){studioRequestKey=makeIdempotencyKey('matrix_studio');studioRequestBody=JSON.parse(JSON.stringify(body))}
    const res = await api.post('/api/v1/merchant/matrix/studio/generations', studioRequestBody, { idempotencyKey:studioRequestKey })
    studioRequestBody=null;studioRequestKey=''
    pushToast(`生成任务已提交：${res.task_id}`, 'success')
    genForm.conversation_id = res.conversation_id
    await Promise.all([loadConversations(), loadAssets(), refreshMerchantSummary()])
    void refreshStudioQuote()
  } catch (e: any) {
    if(e.code===40009 || e.data?.task_id){studioRequestBody=null;studioRequestKey='';void refreshStudioQuote()}
    else if(!e.code || e.code===-1)studioRetryAvailable.value=true
    pushToast(e.message || '提交生成失败，可重试查询原任务', 'error')
  } finally { genLoading.value = false }
}

async function replayStudioSubmission(){
  if(genLoading.value || !studioRequestBody)return
  genLoading.value=true
  try {
    const result=await api.post('/api/v1/merchant/matrix/studio/generations',studioRequestBody,{idempotencyKey:studioRequestKey})
    studioRequestBody=null;studioRequestKey='';studioRetryAvailable.value=false
    genForm.conversation_id=result.conversation_id
    await Promise.all([loadConversations(),loadAssets(),refreshMerchantSummary()])
    void refreshStudioQuote()
  } catch(e:any){
    if(e.code>0){studioRequestBody=null;studioRequestKey='';studioRetryAvailable.value=false;void refreshStudioQuote()}
    pushToast(e.message||'结果仍未知，请继续查询原任务','error')
  } finally{genLoading.value=false}
}

// 2. Mashup
const mashupLoading = ref(false)
const mashupError = ref('')
const mashupPreview = ref<any>(null)
const mashupForm = reactive<any>({
  name: '咖啡店新品混剪成片',
  aspect_ratio: '9:16',
  bgm_style: 'upbeat',
  subtitle_preset: 'modern',
  output_count: 1,
  intro: null,
  outro: null,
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

type MashupSection = 'intro' | 'clips' | 'outro'
const mashupSections: { key: MashupSection; title: string; hint: string }[] = [
  { key: 'intro', title: '① 片头', hint: '用招牌、开场画面或品牌图片吸引注意。' },
  { key: 'clips', title: '② 片中主内容', hint: '添加实拍与生成镜头，按故事顺序编排。' },
  { key: 'outro', title: '③ 片尾', hint: '用门店地址或优惠信息收尾，引导到店。' },
]
function sectionClips(section: MashupSection): any[] { return section === 'clips' ? mashupForm.clips : mashupForm[section] ? [mashupForm[section]] : [] }
function removeSectionClip(section: MashupSection, index: number) { if (section === 'clips') mashupForm.clips.splice(index, 1); else mashupForm[section] = null }
function addClip(a: any, section: MashupSection = 'clips') {
  const t = a.asset_type || a.file_type
  const clip = {
    asset_id: a.id,
    _name: a.name,
    media_type: t === 'image' ? 'image' : 'video',
    start_ms: 0,
    end_ms: null,
    display_ms: 2500,
  }
  if (section === 'clips') mashupForm.clips.push(clip)
  else mashupForm[section] = clip
}

function moveClip(idx: number, delta: number) {
  const target = idx + delta
  if (target < 0 || target >= mashupForm.clips.length) return
  const tmp = mashupForm.clips[idx]
  mashupForm.clips[idx] = mashupForm.clips[target]
  mashupForm.clips[target] = tmp
}

async function submitMashup() {
  if (mashupLoading.value) return
  mashupError.value = ''
  if (!mashupForm.clips.length) { mashupError.value = '请至少添加一段片中主内容'; return }
  mashupLoading.value = true
  try {
    const payload = {
      name: mashupForm.name,
      aspect_ratio: mashupForm.aspect_ratio,
      bgm_style: mashupForm.bgm_style,
      subtitle_preset: mashupForm.subtitle_preset,
      output_count: 1,
      clips: [...sectionClips('intro'), ...mashupForm.clips, ...sectionClips('outro')].map((c: any, i: number) => ({
        asset_id: c.asset_id,
        media_type: c.media_type,
        start_ms: c.start_ms === '' ? 0 : c.start_ms,
        end_ms: c.end_ms === '' || c.end_ms == null ? null : c.end_ms,
        display_ms: c.display_ms,
        order: i + 1,
      })),
    }
    const res = await api.post('/api/v1/merchant/matrix/mashups', payload, { idempotent: true })
    pushToast(`混剪成片完成：${res.task_id}，成片已入素材库 #${res.result_asset_id}`, 'success')
    await Promise.all([loadMashups(), loadAssets(), refreshMerchantSummary()])
  } catch (e: any) {
    mashupError.value = `混剪失败：${e.message || '请检查素材是否可播放、开始时间是否小于片长，再重试。'}`
    pushToast(mashupError.value, 'error')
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
const qrImageUrl = ref('')
const qrProvider = ref('')
const qrLoading = ref(false)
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
  if (qrLoading.value) return
  qrLoading.value = true
  qrTicket.value = ''
  qrImageUrl.value = ''
  try {
    const res = await api.post('/api/v1/merchant/matrix/accounts/qr', {
      platform: bindForm.platform,
      group_id: bindForm.group_id,
      remark: bindForm.remark,
    })
    qrTicket.value = res.qr_ticket || res.qr_id || res.ticket
    qrImageUrl.value = res.qr_image_url || res.qr_url || ''
    qrProvider.value = res.provider || ''
  } catch (e: any) {
    pushToast(e.message || '获取二维码失败', 'error')
  } finally {
    qrLoading.value = false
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
    pushToast(`已生成${publishMode === 'immediate' ? '模拟发布' : '定时排期'}安排预览，请核对全部账号与内容匹配`, 'info')
  } catch (e: any) {
    if (seq !== previewSeq) return
    pushToast(e.message || '预览失败', 'error')
  } finally {
    if (seq === previewSeq) previewLoading.value = false
  }
}

async function submitImmediate() {
  if (publishSubmitting.value) return
  const view = viewVersion
  publishSubmitting.value = true
  try {
    const payload = buildPublishPayload(true)
    const res = await api.post('/api/v1/merchant/matrix/publish/immediate', payload, { idempotencyKey: immediateIdemKey })
    immediateIdemKey = makeIdempotencyKey('matrix_imm')
    if (view !== viewVersion) return
    pushToast(publishBatchSummary(res), 'info')
    Object.assign(recordFilter, { batch_id: '', account_id: '', status: '' })
    tab.value = 'records'
  } catch (e: any) {
    if (view === viewVersion) pushToast(e.message || '模拟发布失败', 'error')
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
    pushToast('定时模拟计划已保存，执行时仅生成记录，不会外发', 'info')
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
let viewVersion = 0
let recordRequest = 0
async function loadRecords() {
  const request = ++recordRequest
  records.value = []
  selectedRecord.value = null
  recordHint.value = '正在加载记录…'
  try {
    const res = await api.get('/api/v1/merchant/matrix/publish/records', {
      batch_id: recordFilter.batch_id.trim(),
      account_id: recordFilter.account_id,
      status: recordFilter.status,
    })
    if (request !== recordRequest) return
    records.value = Array.isArray(res) ? res : res?.items || []
    recordHint.value = ''
  } catch (e: any) {
    if (request === recordRequest) recordHint.value = e.message || '加载记录失败，请刷新重试'
  }
}

watch([tab, () => session.user?.id, () => session.user?.merchant_id], ([active, user, merchant], [, oldUser, oldMerchant]) => {
  viewVersion++
  recordRequest++
  if (user !== oldUser || merchant !== oldMerchant) {
    Object.assign(recordFilter, { batch_id: '', account_id: '', status: '' })
    records.value = []
    selectedRecord.value = null
    showQuickPub.value = false
  }
  if (active === 'records' && session.user?.role === 'merchant') loadRecords()
})
onBeforeUnmount(() => {
  viewVersion++
  recordRequest++
})

async function loadStudioModels() {
  studioCatalogMessage.value = ''
  try {
    const mRes = await api.get('/api/v1/merchant/matrix/studio/models')
    models.value = Array.isArray(mRes) ? mRes : mRes?.models || mRes?.items || []
    studioCatalogMessage.value = Object.values(mRes?.capabilities || {})
      .filter((item: any) => item.status === 'unavailable').map((item: any) => item.message).join('；')
    if (!genForm.model_code && currentModels.value[0]) {genForm.model_code = currentModels.value[0].model_code;genForm.channel_id=currentModels.value[0].channel_id??null;syncSpecDefaults()}
  } catch (e: any) {
    studioCatalogMessage.value = e.message || '模型目录暂不可用，请稍后刷新'
  }
}

async function loadAll() {
  const results = await Promise.allSettled([
    loadStudioModels(), loadAssets(), loadConversations(), loadMashups(), loadItems(), loadAccounts(), loadPlans(),
    ...(tab.value === 'records' ? [loadRecords()] : []),
  ])
  for (const result of results) {
    if (result.status === 'rejected') pushToast(result.reason?.message || '加载短视频矩阵失败', 'error')
  }
}

onMounted(loadAll)
</script>

<style scoped>
.mashup-sections { display: grid; gap: 18px; }
.mashup-section { padding: 18px; border: 1px solid var(--border-color); border-radius: 14px; background: #fcfcfd; }
.mashup-section > .field-hint { margin: 6px 0 14px; }.mashup-library summary { cursor: pointer; color: var(--brand-red); font-size: 13px; padding: 10px 0; }
.mashup-assets { display: flex; flex-wrap: wrap; gap: 8px; max-height: 220px; overflow: auto; }.mashup-clip { margin-top: 12px; background: white; border: 1px solid var(--border-color); padding: 14px; border-radius: 10px; }
.mashup-empty { font-size: 13px; color: #64748b; padding: 12px 0 0; margin: 0; }
</style>

<style scoped>
.matrix-studio{background:#fff;min-height:720px;padding:28px 38px 22px;border:1px solid #ece4e9;border-radius:20px;color:#382833}.studio-heading,.studio-toolbar{display:flex;justify-content:space-between;align-items:center;gap:16px;flex-wrap:wrap}.studio-heading h2{font-size:23px;margin:0}.studio-heading p{font-size:13px;color:#715c68;margin:10px 0 0}.studio-toolbar{margin-top:25px;padding-bottom:18px;border-bottom:1px solid #f0e9ed}.capability-tags{display:flex;gap:18px;font-size:12px;color:#735769}.studio-empty{text-align:center;padding:8px 10px 45px}.studio-orb{width:235px;height:215px;display:block;margin:auto}.studio-empty h3{font-size:23px;margin:0 0 12px;font-weight:600}.studio-empty>p{font-size:13px;color:#765f6c}.idea-prompts{display:flex;justify-content:center;gap:10px;flex-wrap:wrap;margin-top:20px}.idea-prompts button{border:1px solid #e7dbe3;color:#6b465d;background:#fff;border-radius:30px;font-size:12px;padding:9px 15px;cursor:pointer}.studio-composer{max-width:1000px;margin:auto;padding:18px 20px 0;border:1px solid #e5bfd1;border-radius:22px;box-shadow:0 7px 34px #c0477714,0 0 0 5px #fcf5f9;background:#fff}.composer-top,.composer-controls{display:flex;align-items:center;gap:10px;flex-wrap:wrap}.composer-top .select{width:auto;max-width:180px;background:#fcf7fa}.composer-model{display:flex;gap:9px;align-items:center;border:0;background:transparent;color:#4d3443;font-weight:600;font-size:13px;cursor:pointer}.composer-model small{font-weight:400;color:#876676}.composer-input{display:block;resize:vertical;min-height:100px;width:100%;padding:20px 1px;border:0;background:transparent;color:#372832;font:inherit;font-size:15px;line-height:1.7;outline-offset:2px}.composer-input::placeholder{color:#806a77}.composer-controls{justify-content:space-between;padding-bottom:15px}.composer-specs{flex-wrap:wrap;gap:7px}.composer-specs .select{width:auto;max-width:100px;font-size:12px;min-height:34px;padding:5px 7px}.composer-duration{display:flex;align-items:center;gap:4px;font-size:12px}.composer-duration input{width:46px;border:1px solid #e5dce2;border-radius:6px;padding:7px 2px}.composer-audio{display:flex;align-items:center;gap:5px;font-size:12px;white-space:nowrap}.composer-audio input{accent-color:#b33261}.studio-send{height:42px;width:42px;border:0;border-radius:50%;background:#b6315e;color:#fff;font-size:25px;cursor:pointer}.studio-send:disabled{background:#d9b4c2;cursor:default}.composer-bottom{border-top:1px solid #f0e5eb;padding:14px 0;display:flex;justify-content:space-between;gap:10px;flex-wrap:wrap;font-size:12px;color:#795e6d}.composer-bottom strong{color:#ab2852;font-weight:600}.composer-notes{font-size:12px;color:#75596a;padding-bottom:12px}.composer-notes textarea{margin-top:10px}.composer-frames,.composer-refs{display:flex;gap:8px;flex-wrap:wrap;margin-bottom:14px}.studio-warning{font-size:13px;color:#a1244c;background:#fff4f7;border-radius:8px;padding:10px}.studio-drafts{max-width:1000px;margin:18px auto 0}.studio-conversation{max-width:870px;margin:26px auto;max-height:58vh;overflow:auto;padding:0 8px}.studio-turn{margin-bottom:28px}.user-brief{background:#f8eef3;border-radius:18px 18px 3px 18px;padding:15px 20px;max-width:80%;margin-left:auto;line-height:1.7;white-space:pre-wrap}.turn-result{padding:18px 0;border-bottom:1px solid #eee4e9}.turn-result>.row{gap:15px;color:#775969;font-size:12px}.turn-result video,.turn-result>img{max-width:100%;max-height:340px;border-radius:12px;margin:14px 0}.studio-history-mask{position:fixed;inset:0;background:#2d182852;z-index:190;display:flex;justify-content:flex-end}.studio-history{width:min(480px,94vw);height:100dvh;overflow:auto;background:white;padding:24px}.studio-history header{display:flex;justify-content:space-between;align-items:center}.history-conversation{display:flex;flex-direction:column;gap:8px;width:100%;border:1px solid #e7dbe2;background:#fff;border-radius:12px;text-align:left;padding:16px;margin:14px 0;color:#493340;cursor:pointer}.history-conversation span{font-size:13px;max-height:3em;overflow:hidden}.history-conversation small{color:#795e6d}
@media(max-width:760px){.matrix-studio{padding:20px 14px;min-height:640px}.studio-heading h2{font-size:20px}.studio-heading>.row{flex-wrap:wrap}.capability-tags{gap:10px;flex-wrap:wrap}.studio-orb{width:185px;height:175px}.studio-empty{padding-bottom:32px}.studio-composer{padding:14px 12px 0}.composer-model{flex-wrap:wrap;text-align:left;max-width:100%}.composer-model small{display:none}.composer-controls>.row{flex-wrap:wrap}.composer-controls{gap:15px}.composer-top{gap:6px}.composer-top>.select{max-width:130px}.composer-bottom{line-height:1.8}.user-brief{max-width:95%}}
</style>
