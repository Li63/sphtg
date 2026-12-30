# 内置平台发布规则参考

> 本文档汇总 **geo_system** 内置 15 个内容平台的发布规则字典，作为 `platform_publish_rules` 表种子数据（迁移 `0029_seed_platform_publish_rules`）的解释手册。
>
> 数据来源：参考项目 `yuanxujie-geo` (`worker/geo_worker/publishers/*.py`) 经实测验证的 selector / URL / 字段约束 / 风控经验。
>
> 编写一条 `browser_steps` DSL 的语法、占位符、错误码请看 [`platform-publisher-spec.md`](./platform-publisher-spec.md)。本文档不重复 DSL 教学，只列**各平台的具体规则取值**。

---

## 一、平台总表

| code | 中文名 | publish_kind | 基线 enabled | allow_user_account | 参考项目实装度 | 备注 |
|---|---|---|---|---|---|---|
| `baijiahao` | 百家号 | browser | 0 | 1 | 全自动闭环 | 强制封面；标题 5–64；正文 ≥200 |
| `sohu` | 搜狐号 | browser | 0 | 1 | 全自动闭环 | 60 秒账号冷却 |
| `cnblogs` | 博客园 | browser | 0 | 1 | 全自动闭环 | 企业博客有付费额度 |
| `csdn` | CSDN | browser | 0 | 1 | 全自动闭环 | 标签必填；60 秒账号冷却 |
| `jianshu` | 简书 | browser | 0 | 1 | 全自动闭环 | 需绑手机；60 秒账号冷却；标题 5–100，正文 ≥50 |
| `zhihu` | 知乎 | browser | 0 | 1 | 实测可跑 | Draft.js 必须真键盘；标题 ≤100 |
| `toutiao` | 今日头条 | browser | 0 | 1 | 实测可跑 | ProseMirror；标题 2–30（自动截断） |
| `weixin_mp` | 微信公众号 | browser | 0 | 0 | 仅 verify | 只支持扫码 + 7 天免登录 cookie；公共池统管 |
| `netease` | 网易号 | browser | 0 | 1 | 仅 verify | 编辑器 DOM 待 explore |
| `weibo` | 微博 | browser | 0 | 1 | 仅 verify | 长文要求账号实名 + 养号期 |
| `bilibili` | B 站专栏 | browser | 0 | 1 | 仅 verify | 创作中心 |
| `om_qq` | 企鹅号 | browser | 0 | 1 | 仅 verify | 腾讯内容开放平台 |
| `sxz` | 商业新知 | browser | 0 | 1 | 仅探查 | 编辑器域名按子账号变化（`{user}.shangyexinzhi.com`） |
| `lieju` | 列举网 | browser | 0 | 1 | 仅探查 | B2B 信息平台；最多 2 张图（免费套餐） |
| `wuyou` | 无忧商务网 | browser | 0 | 1 | 仅探查 | HTTP 站点；safedog WAF |

> **基线一律 `enabled=0`，且 `browser_steps` 留空数组**——本文档列的是"参考项目（Playwright）实测验证过的 selector 字典"。`geo_system` 用 `go-rod` 跑 DSL，CSS 选择器直接通用；Playwright 的 `:has-text("发布")` / `get_by_text(...)` 需改写为 `selector_kind: "text"` + `match_text: "发布"`（一等公民，详见 [`platform-publisher-spec.md`](./platform-publisher-spec.md) 第 5.1.1 节）。XPath 改 `selector_kind: "xpath"`。运营仍需照编辑器实测一遍 selector 是否还鲜活，但**不必把 has-text 翻译成裸 JS**。
>
> **接入流程**：
> 1. 运营在 portal "平台账号" 给目标平台添加账号 → cookies 落 `platform_accounts`。
> 2. 后端按 `health_check` JSON 跑保活检测（这部分基线已写好，账号 `status` 会被刷成 `healthy/expired/banned`）。
> 3. 运营在 admin "平台发布规则" 页打开有头浏览器 → 用 F12 重新校准编辑器各字段的 CSS selector → 按 [`platform-publisher-spec.md`](./platform-publisher-spec.md) 第 5 节 DSL 语法填 `browser_steps` JSON 数组 → 保存。
> 4. 改 `enabled=1` 启用真发。
>
> **优先校准顺序**：`全自动闭环` → `实测可跑` → `仅 verify` → `仅探查`。参考项目里"全自动闭环"5 个平台已经走通 Playwright 流程，selector 字典最完整，校准成本最低。

---

## 二、共用约定

所有平台（除 cn5135 用 HTTP）都遵循：

- **登录态**：账号 cookies 由企业用 Cookie-Editor 浏览器插件导出 → portal "平台账号" 页粘贴 JSON 数组 → 服务端 AES-256-GCM 加密落 `platform_accounts.cookies_cipher`。
- **指纹隔离**：`browserpub` 为每个 `account_id` 派生稳定指纹（UA / 视口 / 时区 / WebGL / `navigator.webdriver=false`），同账号永远拿到同一组指纹。
- **反风控**：注入 stealth init script（参考 `yuanxujie-geo/worker/geo_worker/publishers/baijiahao.py:61-129` 里的 `_STEALTH_JS`），覆盖 webdriver / plugins / languages / chrome / permissions / WebGL 等指纹点。
- **验证码**：触发任意 captcha（URL 含 `captcha/verify/challenge`、页面文本含"环境异常/拖动滑块/请完成验证"、DOM 含 `[class*=captcha]`）→ 抛 `ErrCaptcha`，绝不模拟拖拽。
- **账号风控**：页面文本命中"账号已封禁/被冻结/已注销/永久封禁/账号异常/您的账号存在违规" → 抛 `ErrAccountBanned`。
- **冷却**：每个平台至少 30 秒的 verify 冷却 + 60 秒的 publish 冷却（同账号）；全局并发由 `publishqueue.Service.maxConcurrency` 限制（默认 3）。
- **图片**：`browser_steps` 用 `upload_image` action 把 `{{image.N.path}}` 喂给隐藏 `<input type=file>`。`browserpub` 会先把文章正文里的 `http(s)://...` 图片下载到一次性 tmp，发布完自动清理。

---

## 三、各平台规则详解

### 3.1 百家号 `baijiahao`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://baijiahao.baidu.com/` |
| 编辑器 URL | `https://baijiahao.baidu.com/builder/rc/edit?type=news` |
| 登录跳转 | `https://passport.baidu.com/` |
| 健康检查页 | `https://baijiahao.baidu.com/builder/rc/home` |
| 标题 selector | `[data-testid="news-title-input"] [contenteditable="true"]`（lexical editor）|
| 正文 selector | `iframe#ueditor_0` 内的 `body`（UEditor 经典 iframe）|
| 自动保存指示 | `#editShowSave`（文本变"已保存"）|
| 发布按钮 | `button[data-testid="publish-btn"]` |
| 标题长度 | 5–64 字 |
| 正文长度 | ≥200 字（低于会被判低质，本地预校验拦截）|
| 封面 | **必填**，jpg/png ≤ 5 MB；无封面 `publish-btn` 会静默拒 |
| 关键 cookie | `BDUSS`、`STOKEN`、`BAIDUID` |

**填写策略**：
- 标题用 `document.execCommand('insertText')` 注入 lexical editor（`keyboard.type` 会被新手引导浮层吞键）。
- 正文走 iframe `frameLocator("iframe#ueditor_0").locator("body")` + 段落级 `press_sequentially`。
- 关闭新手引导浮层（SVG mask 拦点击）。

**详见**：`yuanxujie-geo/worker/geo_worker/publishers/baijiahao.py:1-1171` 与 `yuanxujie-geo/docs/baijiahao-risk-and-mitigations.md`。

---

### 3.2 搜狐号 `sohu`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.sohu.com/` |
| 创作中心 | `https://mp.sohu.com/profile?from=newhome` |
| 编辑器 URL | `https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1` |
| 内容管理 | `https://mp.sohu.com/mpfe/v4/contentManagement/first/page` |
| 登录跳转 | `https://passport.sohu.com/` |
| publish 冷却 | 60 秒 |

> 旧 v3 路径 `https://mp.sohu.com/mpfe/v3/main/write` 已被服务端整站 redirect 到 v4 后台首页，**禁止使用**。
>
> 详见 `yuanxujie-geo/worker/geo_worker/publishers/sohu.py:1-733`。

---

### 3.3 博客园 `cnblogs`

| 项 | 取值 |
|---|---|
| 作者后台 | `https://i.cnblogs.com/` |
| 文章编辑器 | `https://i.cnblogs.com/articles/edit`（默认发到「文章」tab）|
| 随笔编辑器 | `https://i.cnblogs.com/posts/edit`（备用）|
| 文章列表 | `https://i.cnblogs.com/articles` |
| 登录跳转 | `https://account.cnblogs.com/signin` |
| 配额错误 | 企业博客付费额度耗尽 → 抛 `ErrPlatformDown`，文字判定 "额度/套餐" |

> 注：必须发到"文章"而非"随笔"（2026-05-13 起策略）。详见 `yuanxujie-geo/worker/geo_worker/publishers/cnblogs.py:1-658`。

---

### 3.4 CSDN `csdn`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.csdn.net/` |
| 编辑器 URL | `https://mp.csdn.net/mp_blog/creation/editor` |
| 内容管理 | `https://mp.csdn.net/mp_blog/manage/article` |
| 登录跳转 | `https://passport.csdn.net/` |
| 标题 selector | `#txtTitle` |
| 正文 selector | iframe `.cke_wysiwyg_frame` 内的 `body.cke_editable`（CKEditor 4）|
| 发布按钮 | `<span>发布博客</span>` |
| 草稿按钮 | `<span>保存草稿</span>` |
| 标签 | **必填**，至少 1 个；fallback 默认 `["AI", "经验分享"]` |
| 默认配置 | "原创" + "全部可见" |
| publish 冷却 | 60 秒 |

> 新号有"新手任务"机制，首次发布可能进审核；短时多次发布会限流。详见 `yuanxujie-geo/worker/geo_worker/publishers/csdn.py:1-751`。

---

### 3.5 简书 `jianshu`

| 项 | 取值 |
|---|---|
| 创作中心 | `https://www.jianshu.com/writer`（不带 `#/notebooks`，会 404）|
| 编辑器 URL | 同上（会 redirect 到最近编辑的文章）|
| 登录跳转 | `https://www.jianshu.com/sign_in` |
| 用户主页 | `https://www.jianshu.com/u/<userid>` |
| 已发文章 | `https://www.jianshu.com/p/{shortid}` |
| 标题 selector | `input[type="text"]:not([placeholder]):not([name])` |
| 正文 selector | `div.kalamu-area[contenteditable="true"]`（Kalamu 编辑器，支持 markdown 即时渲染）|
| 新建文章 | 侧栏文本"新建文章"（无稳定 class，用 `get_by_text`）|
| 发布按钮 | `a[data-action="publicize"]` → modal 内"直接发布" |
| 自动保存指示 | 页面文本"已保存" |
| 标题长度 | 5–100 字 |
| 正文长度 | ≥50 字 |
| publish 冷却 | 60 秒 |
| 实名 | **必须绑手机号**，否则点发布会弹"绑定手机"占位 → 抛 `ErrAccountBanned` |

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/jianshu.py:1-561`。

---

### 3.6 知乎 `zhihu`

| 项 | 取值 |
|---|---|
| 首页 | `https://www.zhihu.com/` |
| 编辑器 URL | `https://zhuanlan.zhihu.com/write` |
| 我的信息 API | `https://www.zhihu.com/api/v4/me`（HTTP 200 = 已登录）|
| 标题 selector | `textarea.Input`（placeholder=`请输入标题（最多 100 个字）`）|
| 正文 selector | `.public-DraftEditor-content`（Draft.js，**必须真键盘**输入）|
| 草稿保存指示 | 页面文本"刚刚 · 草稿" |
| 发布按钮 | `button:has-text("发布"):not([disabled])`（初始 disabled，填完才启用）|
| 已发文章 | `https://zhuanlan.zhihu.com/p/<id>`（发布后自动 redirect）|
| 关键 cookie | `z_c0`（登录令牌，必须非空）|

> Draft.js 不接受 `innerHTML` 改 DOM，必须真键盘事件让 reducer 接管。详见 `yuanxujie-geo/worker/geo_worker/publishers/zhihu.py:1-888`。

---

### 3.7 今日头条 `toutiao`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.toutiao.com/` |
| 发布 URL | `https://mp.toutiao.com/profile_v4/graphic/publish` |
| 登录跳转 | `https://sso.toutiao.com/` |
| 标题 selector | `textarea[placeholder*="文章标题"]` |
| 正文 selector | `.ProseMirror` |
| 发布按钮 | 右上"预览并发布" → 预览页"确认发布"（**两步**）|
| 已发文章 | API `/mp/agw/article/publish` 响应 `data.pgc_id`（带 `_signature` 参数的 POST 为真发；不带的为 auto-save）|
| 标题长度 | 2–30 字（超出自动截断到 28 字 + "…"）|
| 关键 cookie | `sessionid`、`sid_tt`、`ttwid`（三者同时非空）|
| 特殊 | `has_biz_token=false` → 账号未开通头条号创作者权限，verify 阶段单独识别 |

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/toutiao.py:1-1189`。

---

### 3.8 微信公众号 `weixin_mp`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.weixin.qq.com/` |
| 草稿箱 | `https://mp.weixin.qq.com/cgi-bin/appmsg` |
| 已登录 URL | `https://mp.weixin.qq.com/cgi-bin/home?t=home/index&token=xxx&lang=zh_CN` |
| 关键 cookie | `slave_user`、`slave_sid`、`data_bizuin` |
| 登录方式 | **仅扫码**，无用户名密码 cookie |
| 操作要求 | 浏览器登录后必须勾选**"7 天免登录"**再用 Cookie-Editor 导出 |
| 政策 | `allow_user_account=0`，**仅平台公共账号池**；发布 → 进 admin 审核 |

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/weixin.py:1-291`。

---

### 3.9 网易号 `netease`

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.163.com/` |
| 编辑器（占位）| `https://mp.163.com/edit` |
| 登录跳转 | `https://dl.reg.163.com/`、`https://reg.163.com/` |
| 关键 cookie | 由 reg.163.com 颁发（具体字段待 explore） |

> verify_login_state 已实装；publish DOM selector 待 explore。详见 `yuanxujie-geo/worker/geo_worker/publishers/netease.py:1-273`。

---

### 3.10 微博 `weibo`

| 项 | 取值 |
|---|---|
| 首页 | `https://weibo.com/` |
| 长文编辑器（占位）| `https://card.weibo.com/article/v3/editor` |
| 登录跳转 | `https://passport.weibo.com/`、`https://login.sina.com.cn/` |
| 特殊 | **新号实名+养号窗口期（3–7 天）**，publish 任务直接 `skipped`，不进 publisher |

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/weibo.py:1-278`。

---

### 3.11 B 站专栏 `bilibili`

| 项 | 取值 |
|---|---|
| 投稿落地页 | `https://member.bilibili.com/platform/upload/text/new-article`（**不是编辑器**，是草稿箱+"新的创作"）|
| 真编辑器 | 点"新的创作"→ 顶层导航到 `.../upload/text/new-edit`，编辑器在 iframe `member.bilibili.com/york/read-editor` 内 |
| 文章公开链接 | `https://www.bilibili.com/read/cv<id>`（**审核通过后才分配 cvid**，在审文章无公开链接）|
| 登录跳转 | `https://passport.bilibili.com/login` |
| captcha 类型 | **字符图片验证码**（发布时弹「请完成验证」扭曲字符图，**不是滑块**）|
| 账号门槛 | 可发专栏数需 **LV1+**（LV1-3 每天1篇，LV4-6 每天5篇）|

**浏览器发文 publisher 已实现 + 真站校准 + 交互式真发成功**（2026-06-07，`internal/domain/platform/bilibili/`，仿百家号样板，hermetic `TestBilibiliRun_RealText` 绿）。⚠️ 旧 Python `bilibili.py` 只做了 verify_login，**publish 从未实装**，整条流程按真站从零调。

真实架构（实测，**注意网传/初版假设多错**）：

| 部位 | 形态 / 手法（真站实测）|
|---|---|
| 进编辑器 | 落地页嵌 iframe `york/read-draft`（草稿箱+"新的创作"）；点"新的创作"→ 顶层导航 new-edit，编辑器整体在 iframe `york/read-editor` 内（同源可访问），**所有操作在此 frame** |
| 标题 | `textarea.title-input__inner`；原型链原生 value setter + 派发 input/change |
| 正文 | **TipTap/ProseMirror**（`.tiptap.ProseMirror`）；注入靠**合成 `ClipboardEvent('paste')` 带 text/html**（PM clipboard 解析器转节点；innerHTML/execCommand 都不认）|
| 分类 | **无分类必填项**（专栏投稿不选分类）|
| 封面 | 可选，不设自动抓取正文开头；v1 跳过用 B站自动 |
| 内联图 | **v1 剥掉只发文字+排版**：合成 paste 图片文件 B站试上传但 9999ms 超时失败（isTrusted=false 没走真上传）；工具栏图标纯 CSS 背景图无 DOM 指纹（无 svg/use/path/aria-label）难定位、且多半触发原生文件框 —— 待生产网络/file input 进一步校准 |
| 发布 | 编辑器 frame 底部"发布"按钮，**精确匹配"发布"(===)** 别 startsWith（撞"发布设置"）|

命门：①**"新的创作"只认 isTrusted 真实点击**（`el.MustClick`）——合成 `el.click()` 静默无反应不导航；但 rod 真实点击在 **headless 嵌套 iframe 里点不中**（假编辑器集成测试）→ `enterEditor` 周期性重试 + **合成/真实跨重试轮流单发**（两者同次调用会互相干扰），编辑器按 `.ProseMirror` 存在性认（不死磕 src hint）。②**发布弹字符图片验证码**：全自动发布检测到"请完成验证"归 `ErrCaptcha` 中止（绝不 OCR/模拟绕）；**真发只能交互式**（`TestBilibiliSmoke_InteractivePublish` + `BILIBILI_INTERACTIVE_PUBLISH=1`，人工读图填码点确定），生产自动发布须接人工解码环节（类似 metric viewer）。③审核中文章无公开 read/cv（cvid 审核后才有）→ `extractArticleURL` 返空不算失败。

> 🔧 **验证码自动化（已实装，2026-06-10 真发证明成功）**：详见 `docs/bilibili-captcha-reverse-engineering.md`。真站实测=B站自研 gaia 字符码 `.bili-img-verify`（看图填字，**非极验/滑块**；迁移 0029 注释"geetest"是早期误标）。**纯 Go OCR**（无 Python）`internal/domain/platform/captchaocr`=`onnxruntime_go` + go:embed ddddocr `common_old.onnx`（**坑：默认模型非 `common.onnx`，后者 beta 且输出元数据有 bug**），`TestOCRVerify` 核验 == Python ddddocr。`platform.Deps.Captcha`（可选 `CaptchaSolver`）→ publisher `solveCharCaptcha`（OCR 回填 `input.code-input` + 点 `a.confirm` + `span.img-reset` 换一张重试 ≤6）→ 全败回落 `ErrCaptcha` 人工兜底；滑块/极验仍绝不模拟。核心认知：**逆向只解决流程/签名，"看图认字"靠 OCR**；挂真浏览器发文最优解=OCR 填字 + 页面自签提交，不必还原 wbi。接线（随 §6 上线统一做）：`captchaocr.New(installer.Status().RuntimePath)` → `Deps.Captcha`（须 CGO=1）。逆向抓包仪器=`explore_test.go` 的 `BILIBILI_PROBE_CAPTCHA`/`BILIBILI_PROBE_SOLVE`。

校准命令（前缀 `BILIBILI_*`，cookie 存 `%TEMP%\bilibili-cookie.json`）：`BILIBILI_LOGIN=1` 交互登录 → `BILIBILI_PROBE_ENTER/EDIT/IMG/CONTENT/RETRY/PUBLISH=1` 各探针 → `BILIBILI_COOKIE=...` 跑 `TestBilibiliSmoke_RealAccount` dry-run → `BILIBILI_INTERACTIVE_PUBLISH=1` 跑 `TestBilibiliSmoke_InteractivePublish` 交互式真发。

> 旧 Python 蓝本（仅登录态校验）：`yuanxujie-geo/worker/geo_worker/publishers/bilibili.py:1-271`。

---

### 3.12 企鹅号 `om_qq`

| 项 | 取值 |
|---|---|
| 创作中心 | `https://om.qq.com/main/index` |
| 文章编辑器 | `https://om.qq.com/main/creation/article` |
| 登录跳转 | `https://om.qq.com/login`、`https://xui.ptlogin2.qq.com/` |
| captcha 类型 | tcaptcha（`#tcaptcha_iframe` / `.tcaptcha_drag_button`）|

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/om_qq.py:1-240`。

---

### 3.13 商业新知 `sxz`

| 项 | 取值 |
|---|---|
| 主域 | `https://www.shangyexinzhi.com/` |
| Admin 模板 | `https://{user}.shangyexinzhi.com/admin/#/` |
| 编辑器模板 | `https://{user}.shangyexinzhi.com/admin/#/addTuwen`（图文）|
| 子账号 `{user}` 来源 | `account.extra_config.user_subdomain`（如 `191604`）|
| 登录态判定 | URL 含 `/login` = 未登录 |

> **重要**：`{user}` 是账号特有的子域，必须在 `platform_accounts.extra_config` 里配 `user_subdomain` 字段，`browser_steps` 里用 `{{extra.user_subdomain}}` 占位符引用。详见 `yuanxujie-geo/worker/geo_worker/publishers/sxz.py:1-701`。

---

### 3.14 列举网 `lieju`

| 项 | 取值 |
|---|---|
| 首页 | `https://www.lieju.com/` |
| 发布入口 | `https://post.lieju.com/<city>/<cat>/`（如 `108=保定`、`103=商务设计`）|
| 关键 cookie | `lieju_passport`、`token_secret`、`USR`（全部非空）|
| `USR` 格式 | `<username>%09<uid>%09<login_ts>%09<referrer>`（URL-encoded tab 分隔）|
| 图片限制 | 最多 **2 张**（免费套餐；付费可升至 4），单图 ≤ 1 MB，扩展 jpg/jpeg/png/gif |
| 平台特有字段 | `city_code`、`category_code`、`zone_id`，以及可选的 `street_id`、`category_type` |
| 敏感字段 | 联系人、电话、地址只能来自站内账号资料或加密 `sensitive_config`；禁止写入明文 `extra_config` |
| 草稿能力 | 无草稿/autosave；dry-run 仅做提交前只读回读，真实成功必须额外核对实际 POST 载荷 |
| 成功证据 | 稳定文章 ID 必须来自本次响应或本次导航，禁止从页面历史管理链接推断 |

> 当前实现以 `geo_system/pybrowser/app/publishers/lieju.py` 为准；旧 worker 文档不得作为发布授权依据。

---

### 3.15 无忧商务网 `wuyou`

| 项 | 取值 |
|---|---|
| 用户后台 | `http://ua.cn5135.com/_App/Users/Enterprise/Default.aspx` |
| 发资讯 | `http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Add.aspx?Action=Add` |
| 管资讯 | `http://ua.cn5135.com/_App/Users/Enterprise/tech/tech_Manage.aspx` |
| 登录页 | `http://ua.cn5135.com/_App/Login.aspx` |
| 公开详情 | `http://www.cn5135.com/OfferDetail-<id>.html` |
| 关键 cookie | `UsersInfo`（值含 `SessionID=` / `MemberID=`）|
| 协议 | **HTTP**（不是 HTTPS），cookie `secure=false` |
| WAF | safedog（`safedog-flow-item` cookie 暴露），需 stealth |
| Captcha | 2026-05 实测**无**滑块/图形码，但保留检测 |

> 详见 `yuanxujie-geo/worker/geo_worker/publishers/wuyou.py:1-596`。

---

## 四、迁移产物

两个迁移协同灌入 15 个内置平台的发布规则：

| 迁移 | 字段 | 数据 |
|---|---|---|
| `0029_seed_platform_publish_rules` | `platform_code` / `platform_name` / `publish_kind` / `health_check` / `extract_url` / `allow_user_account` / `enabled=0` | 平台基线（含完整 `health_check`，`browser_steps=JSON_ARRAY()`） |
| `0031_fill_platform_browser_steps` | 仅 `browser_steps` | 「参考翻译版」DSL — 把 `yuanxujie-geo/worker/geo_worker/publishers/*.py` 实测验证过的 Playwright 流程逐平台改写为本项目 DSL |

基线灌入策略：

- **0029 = INSERT ... ON DUPLICATE KEY UPDATE**：幂等，重跑不报错。
- **0031 = UPDATE WHERE platform_code = ?**：只动 `browser_steps`，不动 health_check / enabled。
- **`health_check` 写好**：账号添加后 `platformaccount.Service` 调 `Publisher.CheckHealth` 能立刻判定 healthy/expired/banned。
- **`browser_steps` 为「参考翻译版」**：步骤顺序 / 入口 URL / 关键 selector 已经从 Python Playwright 流程翻译过来，但 **DOM 与按钮文案可能已随平台改版漂移**，运营在改 `enabled=1` 启用前必须本地校准一遍。
- **所有平台 `enabled=0`**：`publish.Service.PublishNow` 会被 `publishrule.Service.Get` 过滤掉，前端"发布"按钮表现为"该平台未启用，请联系超管"。

> ⚠️ 警告：**手工通过 admin "平台发布规则" 页改过的 `browser_steps` 会被 0029 / 0031 重跑覆盖**。这两条迁移设计为**首次部署 / 重置环境**时灌基线 + 翻译版；后续运营维护应该走 `publishrule.Service.Save`（即 admin UI 的"保存"按钮），它走 `UPDATE` 而非迁移，且会被 `publish_kind='browser'` 强制归一。回滚 0031 会把 `browser_steps` 清回空数组（等价 0029 基线），所以**回滚前请到 admin 另存 JSON 备份**。

如果将来需要新增内置平台：

1. 在本文档增加一节"3.16 xx"，记录 URL / selector / 字段 / 风控经验。
2. 新建 `00NN_seed_xx_publisher.up.sql`，**只 INSERT 新平台**（不要再动旧平台行，避免回滚困难）。
3. （可选）若是从 yuanxujie-geo 迁过来的新平台，再起一条 `00MM_fill_xx_browser_steps.up.sql` 走 UPDATE 灌 DSL。
4. 更新一览表。

### 4.0 翻译版 DSL 的覆盖度

0031 翻译版的完成度与参考项目实装度一一对应：

| 实装度 | 平台 | 翻译版 DSL 覆盖 |
|---|---|---|
| 全自动闭环 | `baijiahao` / `sohu` / `cnblogs` / `csdn` / `jianshu` | **完整翻译**：开编辑器 → 填标题 → 填正文 → 发布按钮 → 抓 URL，全链路 step |
| 实测可跑 | `zhihu` / `toutiao` | **完整翻译**，但 zhihu 的 Draft.js / toutiao 的 ProseMirror 用 `fill`/`set_value` 模拟，运营首次跑通时通常需要改成多个 keyboard 节奏 step |
| 仅 verify_login | `weixin_mp` / `netease` / `weibo` / `bilibili` / `om_qq` | **占位 DSL**：仅 `goto` + `screenshot`，因为参考项目 publish 也未实装。运营接通后从这一步起补 |
| 仅探查 | `sxz` / `lieju` / `wuyou` | `sxz` 用 `eval` 调 Vue `vm.handleSave`（参考项目同款做法）；`lieju` / `wuyou` 是纯表单 form submit，已写完整 step。三者都还没有任何真实发布成功的反馈，仍需运营在生产首跑前校准 |

### 4.1 DSL 里 `{{占位符}}` 在 eval 脚本里的 JSON 安全语义

参考项目把数据直接拼进 JS 字符串（`"标题"+title`），翻译到本项目时如果照搬就有两个隐患：① 标题里有双引号会破坏 JS 语法；② 故意构造的标题可以注入 JS。

为此 `browserpub` 的 `eval` action 走的是 `substituteJS()`：每个 `{{var}}` 会被 `strconv.Quote` 包成合法 JS 字符串字面量。**DSL 作者在 eval 脚本里只管把占位符当 JS 值嵌进去**，比如：

```javascript
document.execCommand('insertText', false, {{title}})
// title="他说\"嗨\""  →  执行时变成
document.execCommand('insertText', false, "他说\"嗨\"")
```

`fill` / `set_value` / `click` 等其他 action 的占位符仍是 raw 替换（`substitute()`），因为 DOM 文本输入本来就接受任意字符，无需转义。两套替换策略的单元测试见 `browserpub/publisher_test.go`。

---

## 4.A 校准 selector 的标准流程

新接一个平台 / 修旧平台 selector 时按下面做：

1. **打开本项目 `architecture.md` 与 `platform-publisher-spec.md`** 复习一遍 DSL 语法和占位符表。
2. **在本文档找到对应平台**（第三节 3.x），看好"参考项目实测"的入口 URL、关键 selector、字段约束、cookie 必填项。
3. **本机 chrome 登录该平台后台 → 进编辑器 → F12**，对照本文档列的 selector 找对应 DOM 节点。
4. **逐字段验证**：标题输入框、正文 contenteditable、封面 `<input type=file>`、分类下拉、发布按钮、发布后 URL 锚点。每个写一条 `wait` + `fill/set_value/click` step。
5. **想按文本匹配时,用 `selector_kind: "text"` + `match_text` 字段**(等价 Playwright 的 `:has-text(...)` / `get_by_text(...)`),不要硬塞到 CSS selector 里。例如点"发布博客"按钮:`{"action":"click","selector":"button","selector_kind":"text","match_text":"发布博客"}`。XPath 同理用 `selector_kind: "xpath"`。复杂场景 `eval` action 始终是兜底逃生口。详见 [`platform-publisher-spec.md`](./platform-publisher-spec.md) 第 5.1.1 节。
6. **在 admin "平台发布规则" 页填 JSON 数组 → 保存**。立刻点"试运行"（如有 UI），或在 portal 端发一条短测试文章。
7. **跑通后改 `enabled=1`**。失败时改回 `0`、修 DSL、再试。
8. **把改动同步回本文档**：在该平台节里补"go-rod 实测"段，写当前 DSL 的最稳 selector，方便下次失效时回查。

---

## 五、与 `platform_publisher_spec.md` 的关系

| 文档 | 受众 | 内容 |
|---|---|---|
| [`platform-publisher-spec.md`](./platform-publisher-spec.md) | 接入新平台的工程师 / 运营 | DSL 语法、占位符、错误码、调试方法 |
| **本文档** | 维护内置平台的工程师 / 运营 | 各平台的具体规则取值与历史教训 |
| [`architecture.md`](./architecture.md) | 全员 | 系统全景与设计原则 |

---

*末次更新：2026-05-26（新增 0031 翻译版 DSL 与 substituteJS 安全替换说明）*
