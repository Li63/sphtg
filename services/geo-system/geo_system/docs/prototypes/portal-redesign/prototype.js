(function () {
  'use strict'

  const root = document.querySelector('#prototype-root')
  if (!root) return

  const direction = document.body.dataset.direction || 'clear'
  const directions = {
    command: {
      code: 'A',
      name: '深空数据指挥舱',
      eyebrow: '高频运营模式 · 实时数据已连接',
      title: '让每一次内容生产，\n都有数据回声',
      subtitle: '聚合语料、创作、分发和 AI 可见度，用一张工作台判断今天最值得推进的事。',
    },
    clear: {
      code: 'B',
      name: '澄明企业工作台',
      eyebrow: '企业工作台 · 今日运行正常',
      title: '让品牌更容易被 AI\n理解、引用与推荐',
      subtitle: '从企业建档到效果复盘，沿用熟悉的七阶段路径，清楚看见内容资产如何变成品牌影响力。',
    },
    journey: {
      code: 'C',
      name: '引导式增长旅程',
      eyebrow: '本周增长旅程 · 已完成 5 项',
      title: '下一步，把优质内容\n送到更多答案里',
      subtitle: '我们已整理好今天的关键动作。顺着企业成长路径推进，每一步都能看见原因和结果。',
    },
  }

  const current = directions[direction] || directions.clear
  const paletteOptions = [
    { key: 'sand', label: '暖砂', note: '当前方案', color: '#f8f5ee', accent: '#c74f32' },
    { key: 'mist', label: '雾蓝', note: '清爽理性', color: '#f0f5f7', accent: '#49758b' },
    { key: 'sage', label: '鼠尾草', note: '自然可信', color: '#f2f4ec', accent: '#5d7d62' },
    { key: 'lilac', label: '柔紫', note: '柔和精致', color: '#f5f2f7', accent: '#7a628c' },
    { key: 'cloud', label: '云灰', note: '克制中性', color: '#f2f3f3', accent: '#53656c' },
  ]
  const paletteStorageKey = 'geo:prototype-c-palette'
  let activePalette = 'sand'
  if (direction === 'journey') {
    try {
      const savedPalette = window.localStorage.getItem(paletteStorageKey)
      if (paletteOptions.some((item) => item.key === savedPalette)) activePalette = savedPalette
    } catch { /* File previews may disable storage; the picker still works. */ }
    document.body.dataset.palette = activePalette
  }
  const iconBase = '../assets/icons/'
  const icon = (name) => `style="--icon:url('${iconBase}${name}.svg')"`

  const menuGroups = [
    {
      key: 'archive', label: '01 建档案', icon: 'target', children: [
        ['/enterprise-cert', '企业认证'],
      ],
    },
    {
      key: 'corpus', label: '02 备语料', icon: 'words', open: true, children: [
        ['/knowledge', '企业知识库'],
        ['/keyword-groups', '关键词矩阵'],
        ['/gallery', '媒体图库'],
        ['/prompts', '提示词模板'],
        ['/sensitive-templates', '敏感话术模板'],
        ['/conversion-goals', '转化目标'],
        ['/article-rule-templates', '文章规则模板'],
      ],
    },
    {
      key: 'endorse', label: '03 做背书', icon: 'doc', open: true, children: [
        ['/article-categories', '文章分类'],
        ['/articles', '文章列表'],
        ['/articles/generate', 'AI 生成文章'],
        ['/articles/batch', '批量生成文章'],
      ],
    },
    {
      key: 'matrix', label: '04 铺矩阵', icon: 'platforms', children: [
        ['/media-square', '媒体广场'],
        ['/media-orders', '媒体发布记录'],
        ['/selfmedia-accounts', '自媒体账号管理'],
        ['/custom-sites', '自定义站点'],
        ['/station-group', '站群发布'],
        ['/automation-templates', '自动任务模板'],
      ],
    },
    {
      key: 'storefront', label: '05 立门面', icon: 'globe', children: [
        ['/sites', '企业 AI 官网'],
        ['/article-collections', '文章集合'],
        ['/leads', '客户留资'],
        ['/chat-settings', 'AI 客服'],
      ],
    },
    {
      key: 'metric', label: '06 测效果', icon: 'trend', children: [
        ['/metric-dashboard', '效果看板'],
        ['/metric-accounts', 'AI 账号管理'],
        ['/metric/new', '新建测效果'],
        ['/metric/automation', '我的自动评测'],
      ],
    },
  ]

  const navGroup = (group) => `
    <details class="nav-group" data-group="${group.key}" ${group.open ? 'open' : ''}>
      <summary title="${group.label}">
        <span class="nav-icon" ${icon(group.icon)}></span>
        <span class="nav-text">${group.label}</span>
        <span class="nav-chevron" aria-hidden="true"></span>
      </summary>
      <div class="nav-children">
        ${group.children.map(([route, label]) => `
          <a class="nav-link" href="#${route}" data-route="${route}">
            <span class="nav-text">${label}</span>
          </a>
        `).join('')}
      </div>
    </details>
  `

  const kpis = [
    { route: '/knowledge', icon: 'words', color: '#7f75f5', label: '知识库条目', value: '1,248', caption: '38 份文件已完成切片', trend: '+12%' },
    { route: '/articles', icon: 'doc', color: '#2789f4', label: '文章累计', value: '386', caption: '近 7 天新增 28 篇', trend: '+8.4%' },
    { route: '/media-orders', icon: 'platforms', color: '#18a98d', label: '已发布内容', value: '241', caption: '覆盖 7 个发布渠道', trend: '+16%' },
    { route: '/automation-templates', icon: 'zap', color: '#e49325', label: '在线自动任务', value: '8', caption: '今日已执行 3 次', trend: '正常' },
    { route: '/articles/batch', icon: 'answers', color: '#df6679', label: '批量任务', value: '3', caption: '共生成 42 篇内容', trend: '运行中' },
    { route: '/metric-dashboard', icon: 'gauge', color: '#1a9db7', label: 'AI 可见度', value: '86', caption: '较上周期提升 5 分', trend: '+5' },
  ]

  const journey = [
    { route: '/enterprise-cert', no: '01', title: '建档案', desc: '企业认证与目标', state: '已完成', progress: '100%', color: '#4c9b72' },
    { route: '/knowledge', no: '02', title: '备语料', desc: '知识、词库与素材', state: '82%', progress: '82%', color: '#3976d9' },
    { route: '/articles', no: '03', title: '做背书', desc: '持续生产可信内容', state: '进行中', progress: '68%', color: '#c74f32' },
    { route: '/media-square', no: '04', title: '铺矩阵', desc: '多平台稳定分发', state: '64%', progress: '64%', color: '#9862c7' },
    { route: '/sites', no: '05', title: '立门面', desc: '官网、留资与客服', state: '已上线', progress: '100%', color: '#d08b2f' },
    { route: '/metric-dashboard', no: '06', title: '测效果', desc: '曝光与口碑趋势', state: '86 分', progress: '86%', color: '#188f9d' },
    { route: '/short-video', no: '07', title: '短视频', desc: '文章转视频文案', state: '可开始', progress: '22%', color: '#d2607a' },
  ]

  root.innerHTML = `
    <a class="skip-link" href="#main-content">跳到主要内容</a>
    <div class="app-shell">
      <aside class="sidebar" aria-label="企业门户主导航">
        <a class="brand" href="#/home" data-route="/home" aria-label="元序界 GEO 首页">
          <span class="brand-mark">元</span>
          <span class="brand-copy">
            <span class="brand-name">元序界 GEO</span>
            <span class="brand-sub">AI Growth OS</span>
          </span>
        </a>

        <nav class="side-nav">
          <a class="nav-link is-active" href="#/home" data-route="/home">
            <span class="nav-icon" ${icon('gauge')}></span>
            <span class="nav-text">首页</span>
          </a>
          <a class="nav-link" href="#/wallet" data-route="/wallet">
            <span class="nav-icon" ${icon('medal')}></span>
            <span class="nav-text">钱包</span>
            <span class="nav-badge">¥12k</span>
          </a>
          <a class="nav-link" href="#/wechat-ops" data-route="/wechat-ops">
            <span class="nav-icon" ${icon('bulb')}></span>
            <span class="nav-text">运营学堂</span>
            <span class="nav-badge">3</span>
          </a>
          ${menuGroups.map(navGroup).join('')}
          <a class="nav-link" href="#/short-video" data-route="/short-video">
            <span class="nav-icon" ${icon('rec')}></span>
            <span class="nav-text">07 短视频混剪</span>
          </a>
        </nav>

        <div class="sidebar-foot">
          <div class="sidebar-foot-label">System health</div>
          <div class="sidebar-foot-row"><span class="status-dot"></span>全部服务运行正常</div>
        </div>
      </aside>

      <button class="mobile-backdrop" type="button" data-mobile-close aria-label="关闭导航"></button>

      <div class="app-main">
        <header class="topbar">
          <div class="topbar-left">
            <button class="icon-button mobile-nav-toggle" type="button" data-mobile-toggle aria-label="打开导航" aria-expanded="false">☰</button>
            <button class="icon-button sidebar-toggle" type="button" data-sidebar-toggle aria-label="折叠侧栏" aria-expanded="true">☰</button>
            <div class="tenant-block">
              <div class="tenant-line">
                <span class="tenant-name">洛阳办事旅行社</span>
                <span class="plan-pill">企业专业版</span>
              </div>
              <div class="tenant-sub">企业已认证 · 服务期剩余 286 天</div>
            </div>
          </div>

          <div class="topbar-right">
            <div class="popover-wrap">
              <button class="utility-button" type="button" data-popover-button="model-popover" aria-expanded="false">
                <span class="button-icon" ${icon('sparkles')}></span>
                <span class="utility-label">DeepSeek V3</span>
              </button>
              <div class="popover" id="model-popover" role="menu">
                <div class="popover-title">本次工作使用的 AI 模型</div>
                <div class="popover-item" data-action="已切换至 DeepSeek V3"><span class="notice-dot"></span><div><strong>DeepSeek V3</strong><span>当前默认 · 均衡创作质量与速度</span></div></div>
                <div class="popover-item" data-action="已切换至通义千问"><span class="notice-dot" style="background:#597ef7"></span><div><strong>通义千问</strong><span>适合中文长文与企业知识问答</span></div></div>
              </div>
            </div>
            <div class="popover-wrap">
              <button class="icon-button" type="button" data-popover-button="notice-popover" aria-label="公告" aria-expanded="false">◎</button>
              <div class="popover" id="notice-popover" role="menu">
                <div class="popover-title">最新公告</div>
                <div class="popover-item"><span class="notice-dot"></span><div><strong>效果报告指标口径升级</strong><span>今天 09:30 · 测效果</span></div></div>
                <div class="popover-item"><span class="notice-dot" style="background:#18a98d"></span><div><strong>新增短视频文案转换模板</strong><span>昨天 16:45 · 内容创作</span></div></div>
              </div>
            </div>
            <button class="utility-button" type="button" data-density-toggle aria-pressed="false">
              <span class="button-icon" ${icon('platforms')}></span>
              <span class="utility-label" data-density-label>舒适</span>
            </button>
            <div class="popover-wrap">
              <button class="utility-button" type="button" data-popover-button="user-popover" aria-expanded="false">
                <span class="avatar">洛</span>
                <span class="utility-label">洛旅运营</span>
              </button>
              <div class="popover" id="user-popover" role="menu">
                <div class="popover-title">洛旅运营 · 企业管理员</div>
                <div class="popover-item" data-action="静态原型不会退出登录"><div><strong>退出登录</strong><span>安全结束当前会话</span></div></div>
              </div>
            </div>
          </div>
        </header>

        <main class="content" id="main-content">
          <nav class="prototype-nav" aria-label="设计方案切换">
            <span><strong>静态设计探索</strong> · 不连接后端，不改变现有使用逻辑</span>
            <div class="prototype-links">
              <a href="index.html">比较</a>
              <a href="direction-a-command.html" class="${direction === 'command' ? 'is-current' : ''}">A</a>
              <a href="direction-b-clear.html" class="${direction === 'clear' ? 'is-current' : ''}">B</a>
              <a href="direction-c-journey.html" class="${direction === 'journey' ? 'is-current' : ''}">C</a>
            </div>
          </nav>

          ${direction === 'journey' ? `
            <section class="palette-picker" aria-labelledby="palette-title">
              <div class="palette-copy">
                <span class="palette-kicker">Background palette</span>
                <strong id="palette-title">选择方案 C 的背景色调</strong>
                <span>只改变视觉氛围，页面结构与使用逻辑保持不变</span>
              </div>
              <div class="palette-options" role="group" aria-label="背景色调">
                ${paletteOptions.map((palette) => `
                  <button class="palette-option ${palette.key === activePalette ? 'is-active' : ''}" type="button" data-palette="${palette.key}" aria-pressed="${palette.key === activePalette}">
                    <span class="palette-swatch" style="--swatch:${palette.color};--swatch-accent:${palette.accent}"></span>
                    <span><b>${palette.label}</b><small>${palette.note}</small></span>
                  </button>
                `).join('')}
              </div>
            </section>
          ` : ''}

          <div class="dashboard">
            <section class="hero-card">
              <div class="hero-copy">
                <span class="eyebrow"><span class="status-dot"></span>${current.eyebrow}</span>
                <h1>${current.title.replace('\n', '<br>')}</h1>
                <p>${current.subtitle}</p>
                <div class="button-row">
                  <a class="primary-button" href="#/articles/generate" data-route="/articles/generate">
                    <span class="button-icon" ${icon('sparkles')}></span>
                    开始创作 AI 文章 <span class="button-arrow">→</span>
                  </a>
                  <a class="secondary-button" href="#/metric/new" data-route="/metric/new">
                    <span class="button-icon" ${icon('trend')}></span>
                    新建测效果
                  </a>
                </div>
              </div>
            </section>

            <section class="score-card" aria-labelledby="score-title">
              <div class="card-title-row">
                <span class="card-kicker" id="score-title">AI Visibility Score</span>
                <span class="soft-pill">↑ 5 分</span>
              </div>
              <div class="score-body">
                <div class="score-ring"><span class="score-value">86<small>/100</small></span></div>
                <div class="score-copy">
                  <strong>表现优秀</strong>
                  <p>品牌已进入主流 AI 的稳定推荐区间，建议补强本地旅游攻略信源。</p>
                </div>
              </div>
              <div class="score-foot">
                <div class="score-mini"><b>78%</b><span>品牌可见</span></div>
                <div class="score-mini"><b>61%</b><span>首位推荐</span></div>
                <div class="score-mini"><b>92%</b><span>正向口碑</span></div>
              </div>
            </section>

            <section class="kpi-section" aria-labelledby="asset-title">
              <div class="section-heading">
                <div><span class="section-kicker">Business pulse</span><h2 id="asset-title">今天的业务脉搏</h2></div>
                <span class="section-meta">数据更新于 10:32</span>
              </div>
              <div class="kpi-grid">
                ${kpis.map((item) => `
                  <a class="kpi-card" href="#${item.route}" data-route="${item.route}" style="--kpi-color:${item.color}">
                    <span class="kpi-icon-wrap"><span class="kpi-icon" ${icon(item.icon)}></span></span>
                    <span class="kpi-copy">
                      <span class="kpi-label">${item.label}</span>
                      <span class="kpi-value">${item.value}</span>
                      <span class="kpi-caption">${item.caption} · <b class="kpi-trend">${item.trend}</b></span>
                    </span>
                  </a>
                `).join('')}
              </div>
            </section>

            <section class="journey-card" aria-labelledby="journey-title">
              <div class="section-heading">
                <div><span class="section-kicker">GEO Journey</span><h2 id="journey-title">企业增长路径</h2></div>
                <span class="section-meta">保持现有 01–07 业务阶段与入口</span>
              </div>
              <div class="journey-grid">
                ${journey.map((step) => `
                  <a class="journey-step" href="#${step.route}" data-route="${step.route}" style="--step-color:${step.color};--progress:${step.progress}">
                    <span class="journey-meta"><span>${step.no}</span><span class="step-state">${step.state}</span></span>
                    <h3>${step.title}</h3>
                    <p>${step.desc}</p>
                    <span class="step-bar"><i></i></span>
                  </a>
                `).join('')}
              </div>
            </section>

            <section class="trend-card" aria-labelledby="trend-title">
              <div class="card-title-row">
                <div><span class="card-kicker">Content momentum</span><h2 id="trend-title">内容生产趋势</h2></div>
                <div class="segmented" role="group" aria-label="趋势周期">
                  <button type="button" data-period="day" class="is-active" aria-pressed="true">日</button>
                  <button type="button" data-period="week" aria-pressed="false">周</button>
                  <button type="button" data-period="month" aria-pressed="false">月</button>
                </div>
              </div>
              <div class="trend-summary"><strong class="trend-total" data-trend-total>28</strong><span data-trend-caption>近 7 天新增文章</span></div>
              <div class="bar-chart" data-bar-chart aria-label="近七天文章产量柱状图">
                ${['周一', '周二', '周三', '周四', '周五', '周六', '今天'].map((label, index) => `
                  <div class="bar-column"><span class="bar-value">${[3, 5, 2, 6, 4, 3, 5][index]}</span><span class="bar" style="height:${[36, 62, 27, 84, 49, 38, 68][index]}%"></span><span class="bar-label">${label}</span></div>
                `).join('')}
              </div>
            </section>

            <section class="work-card" aria-labelledby="work-title">
              <div class="card-title-row">
                <div><span class="card-kicker">Today</span><h2 id="work-title">今日重点</h2></div>
                <a class="text-button" href="#/automation-templates" data-route="/automation-templates">查看全部 →</a>
              </div>
              <div class="work-list">
                <a class="work-item" href="#/articles/batch" data-route="/articles/batch">
                  <span class="work-index">01</span><span class="work-copy"><strong>洛阳暑期亲子游攻略 · 批量生成</strong><span>18 / 24 篇已完成</span></span><span class="status-pill" style="--pill-color:#2789f4">生成中</span>
                </a>
                <a class="work-item" href="#/media-orders" data-route="/media-orders">
                  <span class="work-index">02</span><span class="work-copy"><strong>6 篇文章等待媒体审核</strong><span>预计今天 16:00 前反馈</span></span><span class="status-pill" style="--pill-color:#d08b2f">待审核</span>
                </a>
                <a class="work-item" href="#/metric-dashboard" data-route="/metric-dashboard">
                  <span class="work-index">03</span><span class="work-copy"><strong>周度 AI 可见度评测已完成</strong><span>7 个平台 · 120 个提问</span></span><span class="status-pill" style="--pill-color:#18a98d">可查看</span>
                </a>
              </div>
              <div class="work-footer" aria-label="AI 平台状态">
                <span class="platform-chip" style="--chip-color:#3678e8"><i></i>DeepSeek</span>
                <span class="platform-chip" style="--chip-color:#8f65e8"><i></i>通义千问</span>
                <span class="platform-chip" style="--chip-color:#36a890"><i></i>豆包</span>
                <span class="platform-chip" style="--chip-color:#e38b37"><i></i>元宝</span>
              </div>
            </section>

            <section class="activity-card" aria-labelledby="activity-title">
              <div>
                <div class="card-title-row">
                  <div><span class="card-kicker">Recent activity</span><h2 id="activity-title">最近动态</h2></div>
                  <a class="text-button" href="#/articles" data-route="/articles">文章列表 →</a>
                </div>
                <div class="activity-list">
                  <div class="activity-item"><span class="activity-person"><span class="activity-avatar" style="--avatar-color:#3976d9">刘</span><span class="activity-copy"><strong>刘运营发布《洛阳三日游路线怎么安排》</strong><span>同步到搜狐、知乎和企业官网</span></span></span><span class="activity-time">8 分钟前</span></div>
                  <div class="activity-item"><span class="activity-person"><span class="activity-avatar" style="--avatar-color:#9862c7">AI</span><span class="activity-copy"><strong>自动任务完成 6 篇目的地攻略</strong><span>已通过敏感词与联系方式校验</span></span></span><span class="activity-time">35 分钟前</span></div>
                  <div class="activity-item"><span class="activity-person"><span class="activity-avatar" style="--avatar-color:#4c9b72">测</span><span class="activity-copy"><strong>“洛阳当地旅行社推荐”进入 Top 3</strong><span>DeepSeek 与通义千问均已命中</span></span></span><span class="activity-time">2 小时前</span></div>
                </div>
              </div>
              <aside class="insight-panel" aria-label="AI 运营建议">
                <div class="insight-head"><span class="insight-icon-wrap"><span class="insight-icon" ${icon('bulb')}></span></span><span><strong>AI 运营建议</strong><span>基于本周内容与效果数据</span></span></div>
                <p>补充“亲子研学”真实案例，预计可提升 7–11% 推荐率。</p>
                <ul><li>当前相关知识条目仅 3 条</li><li>竞品近 14 天新增 8 篇案例内容</li><li>建议优先更新知识库，再生成专题文章</li></ul>
              </aside>
            </section>
          </div>
        </main>
      </div>
    </div>
    <div class="toast" role="status" aria-live="polite" data-toast></div>
  `

  const body = document.body
  const toast = document.querySelector('[data-toast]')
  let toastTimer = 0

  function showToast(message) {
    if (!toast) return
    toast.textContent = message
    toast.classList.add('is-visible')
    window.clearTimeout(toastTimer)
    toastTimer = window.setTimeout(() => toast.classList.remove('is-visible'), 2400)
  }

  function closePopovers(exceptId) {
    document.querySelectorAll('.popover').forEach((popover) => {
      if (popover.id === exceptId) return
      popover.classList.remove('is-open')
      const trigger = document.querySelector(`[data-popover-button="${popover.id}"]`)
      trigger?.setAttribute('aria-expanded', 'false')
    })
  }

  document.querySelector('[data-sidebar-toggle]')?.addEventListener('click', (event) => {
    body.classList.toggle('sidebar-collapsed')
    event.currentTarget.setAttribute('aria-expanded', String(!body.classList.contains('sidebar-collapsed')))
  })

  document.querySelector('[data-mobile-toggle]')?.addEventListener('click', (event) => {
    body.classList.toggle('mobile-open')
    event.currentTarget.setAttribute('aria-expanded', String(body.classList.contains('mobile-open')))
  })

  document.querySelector('[data-mobile-close]')?.addEventListener('click', () => {
    body.classList.remove('mobile-open')
    document.querySelector('[data-mobile-toggle]')?.setAttribute('aria-expanded', 'false')
  })

  document.querySelector('[data-density-toggle]')?.addEventListener('click', (event) => {
    body.classList.toggle('compact')
    const compact = body.classList.contains('compact')
    event.currentTarget.setAttribute('aria-pressed', String(compact))
    const label = document.querySelector('[data-density-label]')
    if (label) label.textContent = compact ? '紧凑' : '舒适'
    showToast(`已切换为${compact ? '紧凑' : '舒适'}密度`)
  })

  document.querySelectorAll('[data-palette]').forEach((button) => {
    button.addEventListener('click', () => {
      const palette = paletteOptions.find((item) => item.key === button.dataset.palette)
      if (!palette) return
      body.dataset.palette = palette.key
      document.querySelectorAll('[data-palette]').forEach((item) => {
        const selected = item === button
        item.classList.toggle('is-active', selected)
        item.setAttribute('aria-pressed', String(selected))
      })
      try { window.localStorage.setItem(paletteStorageKey, palette.key) } catch { /* Optional preference only. */ }
      showToast(`方案 C 已切换为「${palette.label}」背景`)
    })
  })

  document.querySelectorAll('[data-popover-button]').forEach((button) => {
    button.addEventListener('click', (event) => {
      event.stopPropagation()
      const id = button.dataset.popoverButton
      const popover = id ? document.getElementById(id) : null
      if (!popover) return
      const willOpen = !popover.classList.contains('is-open')
      closePopovers(id)
      popover.classList.toggle('is-open', willOpen)
      button.setAttribute('aria-expanded', String(willOpen))
    })
  })

  document.querySelectorAll('[data-route]').forEach((link) => {
    link.addEventListener('click', () => {
      const route = link.dataset.route || '/home'
      document.querySelectorAll('.nav-link').forEach((item) => item.classList.remove('is-active'))
      const matchingNav = document.querySelector(`.nav-link[data-route="${route}"]`)
      matchingNav?.classList.add('is-active')
      matchingNav?.closest('details')?.setAttribute('open', '')
      body.classList.remove('mobile-open')
      showToast(`静态原型：保留现有入口 ${route}`)
    })
  })

  const trendData = {
    day: { total: '28', caption: '近 7 天新增文章', values: [3, 5, 2, 6, 4, 3, 5], heights: [36, 62, 27, 84, 49, 38, 68], labels: ['周一', '周二', '周三', '周四', '周五', '周六', '今天'] },
    week: { total: '106', caption: '近 7 周新增文章', values: [12, 16, 11, 20, 14, 15, 18], heights: [46, 64, 39, 88, 54, 59, 76], labels: ['W1', 'W2', 'W3', 'W4', 'W5', 'W6', '本周'] },
    month: { total: '386', caption: '近 7 月累计文章', values: [31, 42, 38, 55, 61, 74, 85], heights: [31, 43, 38, 57, 65, 78, 92], labels: ['2月', '3月', '4月', '5月', '6月', '7月', '8月'] },
  }

  document.querySelectorAll('[data-period]').forEach((button) => {
    button.addEventListener('click', () => {
      const key = button.dataset.period
      const data = trendData[key]
      if (!data) return
      document.querySelectorAll('[data-period]').forEach((item) => {
        item.classList.toggle('is-active', item === button)
        item.setAttribute('aria-pressed', String(item === button))
      })
      document.querySelector('[data-trend-total]').textContent = data.total
      document.querySelector('[data-trend-caption]').textContent = data.caption
      document.querySelectorAll('.bar-column').forEach((column, index) => {
        column.querySelector('.bar-value').textContent = data.values[index]
        column.querySelector('.bar').style.height = `${data.heights[index]}%`
        column.querySelector('.bar-label').textContent = data.labels[index]
      })
    })
  })

  document.querySelectorAll('[data-action]').forEach((item) => {
    item.addEventListener('click', () => {
      showToast(item.dataset.action)
      closePopovers()
    })
  })

  document.addEventListener('click', (event) => {
    if (!event.target.closest('.popover-wrap')) closePopovers()
  })

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      closePopovers()
      body.classList.remove('mobile-open')
    }
  })
})()
