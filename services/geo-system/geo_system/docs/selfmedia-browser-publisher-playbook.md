# 自媒体浏览器发文 — 平台接入 Playbook（给自动调研/实现 agent）

> 目标读者:**接手某一个自媒体平台、要把它从零调到能真发的 agent**。
> 读完本文你应能独立完成一个平台(头条/搜狐/CSDN/知乎/…)的接入与真发验证。
> 已跑通的**样板 = 百家号**(`internal/domain/platform/baijiahao/`),照抄它。

---

## 0. 背景(为什么这么做)

- 新系统(geo_system,Go)要做"自媒体自有平台浏览器发文":用真浏览器登录百家号/头条/搜狐/CSDN/知乎等,把文章(标题+封面+正文+插图)填进编辑器并发布。
- **蓝本**是旧 Python worker(实测验证过 6 个月):
  `E:\yxj_geo\yuanxujie-geo-prod-snapshot-20260520-1853\yuanxujie-geo\worker\geo_worker\publishers\<platform>.py`
- 新系统**曾做过**一套"体系A:通用 JSON DSL 发文"(go-rod 跑 DB 里的步骤),**没调通**,迁移 `0048` 整体下线(改走媒体广场 API)。教训:**通用 DSL 啃不动各家复杂编辑器**。所以这次改 **每平台一个专用 Go publisher**(仿旧 Python 的 per-platform 写法)。
- 用 **go-rod** 驱动浏览器(go.mod 已有 `github.com/go-rod/rod`)。本机 Chrome:`C:\Program Files\Google\Chrome\Application\chrome.exe`。测试图源 `https://www.yxjai.cn/...`(可达)。

---

## 1. 架构与复用件(动手前必读)

### 1.1 平台接口与注册(已存在,直接用)
- `internal/domain/platform/publisher.go`:
  - `Publisher` 接口:`Code/Name/Login/CheckHealth/Publish/FetchStats`。
  - 错误码(所有内部错误必须包成其一):`ErrLoginRequired / ErrCaptcha / ErrRateLimit / ErrContentRejected / ErrAccountBanned / ErrPlatformDown / ErrUnsupported / ErrUnknown`。
  - 数据类型:`Account`(含 Cookies/ExtraConfig)、`CookieBundle`(Cookies+LocalStorage+SessionStorage+Extra 四存储)、`Article`(Title/Content(markdown)/Summary/CoverURL/Keywords + **CoverLocalPath** + **InlineImages map[原始URL]本地路径**)、`PublishOpts`(**DryRun**/Category/OnStep/SnapshotDir)、`PublishResult`(URL/PlatformPostID/PublishedAt)。
- `registry.go`:`platform.Register(code, ctor)`(在子包 init() 调);`Deps.Browser BrowserProvider`(`Available()` + `NewPageForAccount(accountID,proxyURL)(PageSession,error)`,`PageSession.Page()` 拿 `*rod.Page`)。
- `cookieparse.go`:`platform.ParseCookieInput(raw)` 吃 Cookie-Editor 导出的 JSON 数组 → `CookieBundle`。

### 1.2 共享原语库 `internal/domain/platform/browserkit/`(每平台都用)
- **images.go**:`DownloadImagesV2`(并发下载网络图到 tmp,UA/Referer 反盗链/重试/**webp→jpg**)、`ExtractImageURLs`、`StripMarkdownImages`、`MarkdownImagesToHTML`、`ReplaceImagesInContent`、`CleanupImages`。
- **render.go**:`RenderMarkdownToHTML`(goldmark GFM,**与 meiti/article_preview 同款**,把 `##`→`<h2>`、`**`→`<strong>`、`-`→`<ul>`、`![]()`→`<img>`)、`StripLeadingTitle`(去正文开头 `# 一级标题`,标题单独填)。
- **primitives.go**:`ApplyCookies`、`EvalScript`(自动剥 IIFE)、`WaitVisibleBy(kind=css|xpath|text|regex)`、`HasElementBy`、`SetFilesOnInput`(给隐藏 file input 喂本地文件)、`WaitImagePreview`(轮询预览图就绪)。
- **resolve.go**:`ResolveLocalPath(url, uploadsDir, publicBase)`(把 `/uploads/...` 反解成磁盘绝对路径,防目录穿越)。
- 纯逻辑单测:`images_test.go`、`resolve_test.go`(go test 直接跑)。

### 1.3 浏览器底座(已存在,生产在用)
- `internal/infra/browser`:go-rod `Manager`,按账号隔离 incognito + 稳定指纹反检测 + 代理 + chromium 自动安装。metric(AI 测评)模块在用,已验证。

### 1.4 样板
- `internal/domain/platform/baijiahao/`:**百家号已端到端真发跑通**。新平台 = 复制这个包的结构,改 selector/流程。

---

## 2. 旧 Python 蓝本(每平台的 selector/字段/风控已沉淀)

- 代码:`...\yuanxujie-geo\worker\geo_worker\publishers\<platform>.py`(base.py 是基类 + rewrite_body_images 图片入口)。
- 字典:`geo_system/docs/platform-publisher-rules.md`(15 平台:后台/编辑器 URL、标题/正文/发布按钮 selector、cookie 必填项、字段约束、风控经验)、`platform-publisher-spec.md`(DSL/错误码/陷阱)。
- ⚠️ **DOM 会随平台改版漂移,一切以真站 explore 校准为准**(百家号 2026 版就和旧 Python 大不同)。

---

## 3. 逐平台接入流程(agent 照做)

### 3.1 拿到登录态(交互式登录,存 cookie 复用)
仿百家号 `publisher_smoke_test.go: TestBaijiahaoSmoke_InteractiveLogin`:有头 Chrome 打开后台 → 人工扫码/账密登录 → 程序轮询检测登录成功 → `collectAndSaveCookies` 存 `%TEMP%\<platform>-cookie.json`。之后用 `<PLATFORM>_COOKIE=路径` 免登录复用。

### 3.2 探真站 DOM(写 explore 探针)
仿百家号 `explore_test.go`(env gated)。用 cookie 开真编辑器,`page.Eval` dump 出真实结构:
- 标题输入框、正文编辑器(**是 iframe 还是 contenteditable div?**)、封面控件、所有 `input[type=file]`(及 accept)、发布按钮(找 `data-testid` / 文案)。
- 点开各 modal(封面/插图)dump 内部结构与 file input、确认按钮文案。
- 调试手法(百家号实测有效):`document.elementFromPoint(x,y)` 看点击点**上方真实元素**;扫高 z-index 全屏遮罩;dump 祖先链**尺寸**找真正可点的 tile;探 `execCommand insertHTML` 对各类标签(h2/strong/ul/img)的接受度。

### 3.3 ⚠️ 跨平台命门(百家号踩出来的,其它平台大概率同样踩)
1. **新手引导全屏遮罩**(百家号是 `cheetah-tour-mask` z-index 1001 的 SVG,**吞掉所有点击**)。→ `dismissTour`:`.remove()` 掉 `[class*=tour]/[class*=guide-mask]` 等 + 点掉"我知道了/跳过/完成"。
2. **可点元素 ≠ 文字中心**:容器常很宽(如 612px),文字落在右侧空白,点中心没反应。→ 在容器内**按尺寸**找真正的可点方框(如 120~300 宽);或直接**合成 `element.click()`**(React 事件委托能收到合成 click;**rod 真实 Click 常被浮层命中检测卡 `context deadline exceeded`**)。
3. **文件上传**:开 modal 后**直接对隐藏 `input[type=file][accept*=image]` 调 `SetFiles`**(CDP `DOM.setFileInputFiles`,隐藏 input 也生效)。**别用 `HandleFileDialog`**(arm/click 有竞态)、**别去点"本地上传"**触发原生文件框。
4. **正文(核心,别漏 markdown 字面)**:`browserkit.RenderMarkdownToHTML` 渲染 md→HTML → 每个 `<img>` 上传到平台图床换 CDN URL **原位替换**(传不上的整 `<img>` 删,不留外链/语法)→ 按编辑器类型灌入:
   - **UEditor(百家号)**:`focus → selectAll → execCommand('insertHTML', html)` **整块一次**。坑:selectAll 后**别 delete**(会清空选区→insertHTML 落空→正文全空);**别逐块插**(caret 落前块内→h2 套 span/ul 里塞 h2 结构错乱)。
   - **CKEditor(CSDN)**:`CKEDITOR.instances[k].setData(html)`。
   - **Draft.js(知乎)/Kalamu(简书)**:必须**真键盘**逐字(`page.Keyboard`/insertText),DOM 注入不认。
   - **Quill(搜狐)**:`clipboard.dangerouslyPasteHTML`。
   - **ProseMirror(头条)**:真键盘+快捷键,图片走工具栏 SVG 指纹按钮上传。
   - **发完务必核验**:iframe/编辑器 body 里 `##`/`**`/`![` 计数=0,h2/strong/img 计数>0。
5. **确认按钮带后缀**(百家号"确定 (1)")→ `startsWith('确定')` 别 `===`。
6. **抓文章链接**:发布成功后到**内容管理页**取最新一篇文章 id → 拼平台公开链接。百家号 = `https://baijiahao.baidu.com/s?id=<id>`(审核中文章在列表里是 `builder/preview/s?id=<id>`,取其 id 即可;审核通过后公开链接生效)。
7. **登录态/风控**:被踢到 passport=expired(`ErrLoginRequired`);验证码=`ErrCaptcha` **绝不模拟拖拽**;封号/配额满=对应错误码。

### 3.4 实现 publisher(照 `baijiahao/publisher.go`)
子包 `internal/domain/platform/<code>`,`package <code>`,`init()` 注册 code,实现 `platform.Publisher`。复用 browserkit 原语 + RenderMarkdownToHTML。方法拆:`Run`(可测核心:导航→ApplyCookies→fillTitle→uploadCover→fillBody→clickPublishAndExtract)、`Publish`(从 Deps 取 page 调 Run)、`CheckHealth`、`Login`(无自动登录就 ErrUnsupported)。URL 设成可覆盖字段(测试指向假编辑器)。

### 3.5 测试三件套(每平台必做)
- **假编辑器集成测试**(`publisher_integration_test.go` 式):用 `httptest` 起一个**选择器与真站一致**的假 DOM(标题框/封面 modal/编辑器 iframe/发布按钮/成功弹窗)+ 真 Chrome 驱动 `Run`,断言:封面网络图上传、插图上传、正文有 h2/strong/img、**无 `##`/`**`/`![` 字面**、抓到链接。**hermetic、CI 可跑**(图源 yxjai.cn 需联网,否则 skip)。
- **真账号 smoke**(`publisher_smoke_test.go` 式,env gated):`<PLATFORM>_COOKIE=cookie 路径`,默认 **dry-run**(走完填稿+上传,到点发布前停),`<PLATFORM>_REAL_PUBLISH=1` 才真发;**默认有头可见**(`<PLATFORM>_SMOKE_HEADLESS=1` 才无头)。
- **explore/manual 探针**(env gated):真站 dump DOM / 开浏览器停着供人工观察。

---

## 4. 命令速查(百家号;新平台把前缀和 -run 改成对应名)
从 `E:\yxj_geo\geo_system\server` 跑(或 `go test -C E:\yxj_geo\geo_system\server ...`):
```powershell
# 交互式登录(有头,人工登录后自动存 cookie 到 %TEMP%\baijiahao-cookie.json)
$env:BAIJIAHAO_LOGIN="1"
go test -v -run TestBaijiahaoSmoke_InteractiveLogin ./internal/domain/platform/baijiahao/ -timeout 560s

# 假编辑器集成测试(hermetic,需联网到 yxjai.cn)
go test -v -run TestBaijiahaoRun_RealImages ./internal/domain/platform/baijiahao/ -timeout 120s

# 真账号 dry-run(有头可见;到发布前停,不真发)
$env:BAIJIAHAO_COOKIE="C:\Users\Administrator\AppData\Local\Temp\baijiahao-cookie.json"
go test -v -run TestBaijiahaoSmoke_RealAccount ./internal/domain/platform/baijiahao/ -timeout 300s

# 真发一篇(有头可见)
$env:BAIJIAHAO_COOKIE="...\baijiahao-cookie.json"; $env:BAIJIAHAO_REAL_PUBLISH="1"
go test -v -run TestBaijiahaoSmoke_RealAccount ./internal/domain/platform/baijiahao/ -timeout 300s

# 探真站 DOM / 探 UEditor insertHTML / 探内容页文章id
$env:BAIJIAHAO_EXPLORE="1"; $env:BAIJIAHAO_COOKIE="..."        # 基础 dump
$env:BAIJIAHAO_PROBE_UE="1"                                     # 探编辑器 insertHTML 接受度
$env:BAIJIAHAO_PROBE_CONTENT="1"                               # 探内容页文章链接/id
go test -v -run TestBaijiahaoExplore ./internal/domain/platform/baijiahao/ -timeout 120s

# 用 cookie 有头打开任意 URL(看文章/审核状态)
$env:BAIJIAHAO_OPEN_URL="https://baijiahao.baidu.com/s?id=<id>"; $env:BAIJIAHAO_COOKIE="..."
go test -v -run TestBaijiahaoOpenURL ./internal/domain/platform/baijiahao/ -timeout 180s
```
失败会存截图到 `%TEMP%\baijiahao_*.png`,按截图修 selector。

---

## 5. 百家号已完成状态(样板基线)
- **真发端到端验证通过**(用真实文章 `E:\yxj_geo\测试.md` + 真实 yxjai.cn 封面/3 插图):标题 + 封面(网络图 `SetFiles`)+ 正文(goldmark 渲染:5 个 h2、16 个 strong、ul)+ 3 张插图(原位 picproxy URL)+ 点发布 + 抓链接。结构核验 `{h2h3:5, strong:16, img:3, rawHashes:0, rawStars:0, rawImgSyntax:0}`。
- 文章链接 = `https://baijiahao.baidu.com/s?id=<id>`(代码自动从内容管理页抓 id 拼出)。新发文章"审核中",作者带 cookie 可看,审核通过后公开;**账号配额 0("今日可发 0 篇")会被平台拒 → `ErrContentRejected`**(非代码 bug,换有配额账号即可)。

---

## 5b. CSDN 已完成状态(**真发端到端成功**,2026-06-07)
- 包 `internal/domain/platform/csdn/`,仿百家号样板。**hermetic 集成测试绿 + 真账号 dry-run 3/3 稳定 + 真发成功 1 篇**(`https://blog.csdn.net/<uid>/article/details/<id>`,审核中)。链路:标题 + 正文(goldmark 渲染 h2/strong/ul,无 `##`/`**`/`![` 字面)+ 3 插图(合成 paste 上传换 csdnimg.cn,原位,3/3)+ 摘要(可选)+ 标签必填 + 点「发布博客」+ 抓 `/article/details/<id>` 链接。达百家号同级里程碑。另有纯逻辑单测。
  - ⚠️ **测试坑(真发暴露已修)**:真发成功后页面跳到**成功页**(离开编辑器),smoke 的发布后核验若用 `page.Element("iframe.cke_wysiwyg_frame")`(无超时)会**死等不存在的 iframe** 到测试超时 → 误判"真发失败"(其实已发成功)。修法=核验加 `page.Timeout` 且**真发分支跳过编辑器核验**。
- **CSDN 命门(★ = 真站实测纠正了旧 2026-05-17 蓝本)**:
  1. **★登录态判定用 cookie,不是 URL/DOM**:CSDN 是 **passport iframe 弹窗登录**,登录全程 URL 停在 `mp.csdn.net`、顶层 DOM 也扫不到 iframe 里的弹窗。判据=出现 auth cookie(`UserNick`/`UserName`/`UserToken`/`UserInfo`/`p-uid`/`dc_user` 任一非空;未登录只有 `c_*`/`dc_*`/`SESSION`)。
  2. 编辑器 = **CKEditor 4**(`window.CKEDITOR.instances.editor`):正文用**父页面** `CKEDITOR.instances[k].setData(html)`(不是 iframe 内),拿不到实例兜底写 `iframe.cke_wysiwyg_frame` 内 `body.innerHTML`+派发 input/change。⚠️ **没登录时编辑器会被登录弹窗挡住、`#txtTitle` 等不到**(别误判 selector 漂移)。
  3. 标题 `textarea#txtTitle`(5~100 字):`el.Input` 后回读校验,不一致用原生 `value` setter 兜底。
  4. **★标签必填**:触发是 `button.tag__btn-tag`,**必须 rod 真实点击该按钮**才显出输入框 —— 点外层容器 div / 合成 `.click()` 都不生效(`revealTagInput`)。输入框 `input.el_mcm-input__inner`(placeholder 含「标签」)默认隐藏,显出后逐个 `Input`+Enter;`.el_mcm-tag` 是**推荐标签**不是已加标签。
  5. **★插图 paste 偶发丢图,必须重试**:CKEditor 收 paste 会**瞬间**插入图片 widget(含 `cke_widget_drag_handler` 的 `data:gif` 拖拽手柄——**那不是内容图**),"3s 内无任何新 img"=合成 paste 没被接住→重新 paste;已接住就等上传出 `csdnimg.cn`。读 URL 优先 `data-cke-saved-src`(CKEditor 存真 URL 处)。不删捕获图(动 widget 会被模型回灌),改标记 seen,最后 `setData` 整体重灌。不重试实测 3 张偶发只成 2 张。
  6. 封面/摘要 CSDN **均不强制**:封面本适配器不设(平台自动取正文首图);摘要走可见 `textarea[placeholder*=摘要]`(注意 `#txtTitle` 同 `el_mcm-textarea__inner` 类名,靠 placeholder 区分;`#txtSammary` 是隐藏旧框 vis=false),`article.Summary` 非空才填、≤256 字、best-effort 不阻断。
  7. 发布按钮取 `button>span` 精确「发布博客」(el_mcm-button;避开 dropdown/toast),点后 best-effort 点二次确认(确认发布/立即发布,**只点确认类、不点裸"确定"**)。**真发实测**:点后跳成功页「**发布成功!正在审核中**」+「查看文章」链接(指向 `blog.csdn.net/<uid>/article/details/<id>`)。成功判定 = 当前页出现 article/details 直链(`articleHrefOnPage`,不依赖文案、早判别等 60s)→ 拿不到再凭「发布成功」文案去**内容管理页**(`mp_blog/manage/article`)取最新一篇 `/article/details/<id>`(`extractArticleURL`)。新号/新内容首发常「审核中」,链接先有、审核过才公开。
  8. 风控错误码:passport→`ErrLoginRequired`、验证码文案/URL→`ErrCaptcha`(**绝不模拟拖拽**)、账号异常/违规→`ErrAccountBanned`、操作过于频繁→`ErrRateLimit`、必填缺失→`ErrContentRejected`。
- 命令(从 `E:\yxj_geo\geo_system\server`):
  ```powershell
  # 假编辑器集成测试(hermetic,需联网 yxjai.cn)
  go test -v -run TestCsdnRun_RealImages ./internal/domain/platform/csdn/ -timeout 150s
  # 交互式登录(有头;登录后存 %TEMP%\csdn-cookie.json)
  $env:CSDN_LOGIN="1"; go test -v -run TestCsdnSmoke_InteractiveLogin ./internal/domain/platform/csdn/ -timeout 400s
  # 真账号 dry-run(到发布前停);真发加 $env:CSDN_REAL_PUBLISH="1"
  $env:CSDN_COOKIE="C:\Users\Administrator\AppData\Local\Temp\csdn-cookie.json"; go test -v -run TestCsdnSmoke_RealAccount ./internal/domain/platform/csdn/ -timeout 300s
  # 探真站 DOM / 验证 paste 上传 / 探文章链接
  $env:CSDN_EXPLORE="1"; $env:CSDN_COOKIE="..."           # 基础 dump(标题/CKEditor/标签/摘要/发布按钮)
  $env:CSDN_PROBE_PASTE="1"                                # 连传 3 张验证 uploadInlineImage(复现丢图)
  $env:CSDN_PROBE_TAG="1"                                  # 校准标签流程(button.tag__btn-tag→input→chip)
  $env:CSDN_PROBE_CONTENT="1"                              # 探内容页 article/details 链接
  go test -v -run TestCsdnExplore ./internal/domain/platform/csdn/ -timeout 200s
  ```
  失败存截图 `%TEMP%\csdn_*.png`,按截图修 selector。

---

## 5c. 今日头条 已完成状态(hermetic 绿;**真站全链路已验证通过含真发 2026-06-07**)
> 真站 dry-run 实测(用户登录真号):登录 mp.toutiao.com→33 cookies→打开编辑器→填标题→填正文与插图→到发布前停全跑通。**ProseMirror 确认吃合成 paste**(结构 `{h2h3:5, strong:16, ul:1, rawHashes:0, rawStars:0, rawImgSyntax:0}` 零 markdown 字面),无需退回逐块快捷键。3 插图真上传到 `image-tt-private.toutiao.com`;⚠️ `img` 节点数=6 是头条 SYL **每图块渲 2 个 `<img>`(实图+占位)**,块级核验 `imgBlockCount:3, uniqueSrcs:3` = 3 张图零重复(smoke 报告已加块级 dump 永久定性)。**真发已验证(用户授权真发一篇,审核中,pgc_id=7648584947908739594)**。⚠️ 抓链接命门:**审核中文章在内容管理页无公开 `toutiao.com/item` 链接**(审核通过才有),pgc_id 藏在列表行 `div.article-card` 的 `/profile_v4/graphic/preview?pgc_id=<id>`;extractArticleURL 已修为优先公开 item、再取 article-card 的 pgc_id 拼 `https://www.toutiao.com/item/<pgc_id>/`(真站 PROBE_CONTENT 实测返回 `item/7648584947908739594/` 验证通过)。
- 包 `internal/domain/platform/toutiao/`,仿百家号样板,**假编辑器集成测试 `TestToutiaoRun_RealImages` 端到端绿**(真下 yxjai.cn 图,两阶段):①dry-run 停编辑器页断言标题截断填入 + 正文 h2/strong(无 `##`/`**`/`![` 字面)+ 3 插图 commit 成头条 CDN `<img>`;②完整发布断言抓到 `toutiao.com/item/<id>`。另有纯逻辑单测(`truncateToutiaoTitle`/`splitBodySegments`/`resolveInlineLocal`/`firstNRunes`)。
- **今日头条命门**:
  1. 编辑器 = 字节系 byte-design + **ProseMirror**(`.ProseMirror` contenteditable,非 iframe)。正文不认 innerHTML 注入,用**合成 `ClipboardEvent('paste')` 带 `text/html`** 灌(`pasteHTML`);灌前 `focusEditor` 把光标折到末尾,保证图文追加保序。
  2. 正文按「文字块 / 独立图片行」**分段顺序**处理(`splitBodySegments`):文字块 goldmark 渲染干净 HTML(剥残留 `<img>`)合成 paste;独立图片行走工具栏上传。
  3. 标题 = `textarea[placeholder*=标题]`,**硬限 2~30 字**(`truncateToutiaoTitle` 超长截到 28+「…」,不足 2 字 `ErrContentRejected`),原生 `value` setter + 派发 input/change 灌(React 受控;真键盘 type 中英边界丢字)。
  4. 插图 = **工具栏 SVG path 指纹按钮**(`.syl-toolbar-button` 里 `svg path` 的 `d` 起首 `M1 12.5l7.921`,index 随改版漂移用指纹更稳)→ 开 modal → 隐藏 `input[type=file][accept^=image]` 直接 `SetFiles` → 轮询 modal 预览出头条 CDN URL(`image-tt-private.toutiao.com`/`*.toutiaoimg.com`/`byteimg.com`/`tos-cn-i-`)→ 点「确定」让 ProseMirror **commit 真 `<img>`**(头条不渲染 `![]()`,只有 commit 出真图;上传失败的图整段跳过)。
  5. 封面 = **选「无封面」**(`.article-cover-radio-group` label「无封面」),不用 `Article.CoverLocalPath`。
  6. 发布 = **两段式**:①`clickPrimaryByText`「预览并发布」展开发布设置面板(非预览页)→②选无封面→③再点「确认发布/立即发布/预览并发布/发布」(优先级 startsWith 匹配)→④best-effort 点二次「确认发布」模态。合成 click(rod 真点被字节系浮层卡 deadline)。
  7. 抓链接到内容管理页 `/profile_v4/graphic/articles` 取最新 `toutiao.com/item/<数字id>`(标题前缀匹配优先);**会导航离开编辑器页**,故 hermetic 测试拆两阶段断言。
  8. cookie 必填 `sessionid/sid_tt/ttwid`(`checkRequiredCookies` 在 Publish/CheckHealth 校验,Run 不校验便于测试);`classifyPage` 分类 passport/sso→`ErrLoginRequired`、验证码文案/URL/DOM→`ErrCaptcha`(**绝不模拟拖拽**)、封禁→`ErrAccountBanned`、限频→`ErrRateLimit`、拒收→`ErrContentRejected`、未开通创作者=弱信号不中断发布。
- 命令(从 `E:\yxj_geo\geo_system\server`):
  ```powershell
  # 假编辑器集成测试(hermetic,需联网 yxjai.cn)
  go test -v -run TestToutiaoRun_RealImages ./internal/domain/platform/toutiao/ -timeout 200s
  # 交互式登录(有头;登录后存 %TEMP%\toutiao-cookie.json)
  $env:TOUTIAO_LOGIN="1"; go test -v -run TestToutiaoSmoke_InteractiveLogin ./internal/domain/platform/toutiao/ -timeout 400s
  # 真账号 dry-run(到发布前停);真发加 $env:TOUTIAO_REAL_PUBLISH="1"
  $env:TOUTIAO_COOKIE="C:\Users\Administrator\AppData\Local\Temp\toutiao-cookie.json"; go test -v -run TestToutiaoSmoke_RealAccount ./internal/domain/platform/toutiao/ -timeout 300s
  # 探真站 DOM / 验证 ProseMirror paste 接受度 / 探文章链接
  $env:TOUTIAO_EXPLORE="1"; $env:TOUTIAO_COOKIE="..."        # 基础 dump(工具栏 SVG 指纹/封面 radio/file input)
  $env:TOUTIAO_PROBE_PM="1"                                  # 验证合成 paste(text/html)能否灌进 ProseMirror
  $env:TOUTIAO_PROBE_CONTENT="1"                             # 探内容页 toutiao.com/item/<id>
  go test -v -run TestToutiaoExplore ./internal/domain/platform/toutiao/ -timeout 200s
  ```
  失败存截图 `%TEMP%\toutiao_*.png`,按截图修 selector。⚠️ 真站第一道校准点 = `TOUTIAO_PROBE_PM` 确认 ProseMirror 吃合成 paste;若不吃,改走工具栏快捷键逐块(参旧 `toutiao.py` format_polish)或 commit=true 逐段插。

---

## 5d. 简书 已完成状态(hermetic 绿;**真发端到端跑通 2026-06-07** — `jianshu.com/p/ee966b5e62d7`)
> ⚠️ **真发命门:必须无头单窗口**——和后台绑定/诊断的 headed 窗口同时开会抢同一账号会话 → headed 发布卡死超时(实测);无头单窗口 32s 一次过(`JIANSHU_SMOKE_HEADLESS=1`)。账号须先绑**手机+微信**(简书公开发文门禁)。
> ⚠️ **真站校准颠覆了旧 Python 蓝本的「Kalamu 敲 markdown 现场转」假设**(逐一证伪,别再走老路):
> ① 敲 markdown(`InsertText` 或 go-rod `Keyboard` 真物理键 ASCII + 中文 InsertText 混合)→ **留 `##`/`**` 字面**,不转;② 粘 `text/plain` markdown → **留字面**;③ 粘 `text/html` → Kalamu **净化**:`<h2>`→`<p>`、`<ul><li>`→`<p>`(标题/列表降级),**只保留 `<b>`**;④ 合成 `paste` 图片 File → **不上传**。(go-rod `Keyboard.Type` 对中文 rune 直接 panic。)
- 包 `internal/domain/platform/jianshu/`,**假编辑器集成测试端到端绿**:`TestJianshuRun_RealImages`(真下 yxjai.cn 图,dry-run 断言标题填对+诱饵框没写脏+3 张 jianshu.io 插图+正文有 `<strong>`+`•` 列表项+**无 `##`/`**`/`![` 字面**)、`TestJianshuPublish_Extract`(抓 `/p/<slug>`)、`TestJianshuPublish_BindPhoneGate`(未绑→`ErrAccountBanned`)。另有纯逻辑单测(`buildJianshuHTML`/`inlineBoldHTML`/`splitBodySegments`/`resolveInlineLocal`/`slugRE`…)。**真站 dry-run 核验 `{strong:7, img:3, cdnImg:3, rawHashes:0, rawStars:0}`** = 完整图文零字面。
- **简书命门(真站验证后的可靠方案)**:
  1. 编辑器 = **Kalamu(`div.kalamu-area[contenteditable="true"]`)**,2026 真站**不现场转 markdown**(见上)。**正文走「降级 HTML 粘贴」**(`buildJianshuHTML`):`## 标题`→`<p><strong>标题</strong></p>`、`- 项`→`<p>• 项</p>`、`**x**`→`<strong>x</strong>`,其余→`<p>` —— 全是 Kalamu 粘贴**保留**的标签 → `pasteHTML` 合成 ClipboardEvent 灌入,**零 markdown 字面**。
  2. 标题 = `input[type="text"]:not([placeholder]):not([name])`(真站标题框没 placeholder/没 name,属性选择器**排除带 placeholder+name 的「新建文集」诱饵框**)。`el.Input`+原生 `value` setter 兜底。
  3. 插图 = **点工具栏图片按钮 `a.fa-picture-o`**(真站 dump:Bold=`fa-bold`、图片=`fa-picture-o`、标题下拉=`fa-undefined`文本H1/H2/H3)→ 它建隐藏 `input[type=file][accept*=image]` → 直接 `SetFiles`(`suppressFileDialog` 屏蔽原生框,仿 zhihu)→ 轮询 `jianshu.io` CDN 图**计数增量**(`cdnImageCount`)判完成;失败整段跳过,绝不留 `![]()`。(合成 paste 图 File 真站不上传,故走工具栏。)
  4. 发布 = `a[data-action="publicize"]` →弹窗内「直接发布」。简书发布后**编辑器 URL 不跳转**,靠「发布成功」toast + 抓 `a[href*="/p/"]` 拿 **slug(字母数字)**→ `https://www.jianshu.com/p/<slug>`。
  5. **公开发文门禁**:账号**未绑手机号+微信**点发布会弹「绑定手机号和微信…才能公开发文章」→ `bindPhoneGate` 判 `ErrAccountBanned`(真站实测命中,正确识别没硬发;需用户去简书绑手机+微信)。
  6. **登录检测命门**(smoke):`/writer` 是 **hash 路由**,未登录 URL 也停 `/writer#/`,**不能只看 URL**(初版误判)→ 看 DOM(创作中心/编辑器在场且无登录表单);cookie 只认 `remember_user_token`(`_m7e_session_core`/`web_session` **匿名也设别当 auth**)。风控:`/sign_in`→`ErrLoginRequired`、captcha→`ErrCaptcha`(**绝不拖拽**)、风控→`ErrAccountBanned`、过频→`ErrRateLimit`。冷却/限流不在 publisher(service 编排层)。
- **已知降级**:标题以**加粗**呈现(非真 H2)、列表以 `• ` 呈现(非真 `<ul>`)—— Kalamu 粘贴净化所致。升级真 heading/列表须走工具栏 H2 下拉(`<a>`文本H1/H2/H3),但**下拉的选区/焦点处理未攻克**(`JIANSHU_PROBE_TOOLBAR` 实测点 H2 后 `<p>` 没变 heading)。
- 命令(从 `E:\yxj_geo\geo_system\server`):
  ```powershell
  # 假编辑器集成测试(hermetic,需联网 yxjai.cn)
  go test -v -run 'TestJianshuRun_RealImages|TestJianshuPublish_Extract|TestJianshuPublish_BindPhoneGate' ./internal/domain/platform/jianshu/ -timeout 300s
  # 交互式登录(有头;登录后存 %TEMP%\jianshu-cookie.json)
  $env:JIANSHU_LOGIN="1"; go test -v -run TestJianshuSmoke_InteractiveLogin ./internal/domain/platform/jianshu/ -timeout 400s
  # 真账号 dry-run(到发布前停);真发加 $env:JIANSHU_REAL_PUBLISH="1";默认有头($env:JIANSHU_SMOKE_HEADLESS="1" 才无头)
  $env:JIANSHU_COOKIE="C:\Users\Administrator\AppData\Local\Temp\jianshu-cookie.json"; go test -v -run TestJianshuSmoke_RealAccount ./internal/domain/platform/jianshu/ -timeout 300s
  # 探真站 DOM / 工具栏(图片+标题按钮)/ 已证伪的各正文灌入法
  $env:JIANSHU_EXPLORE="1"; $env:JIANSHU_COOKIE="..."        # 基础 dump(标题候选/kalamu-area/file input/发布按钮)
  $env:JIANSHU_PROBE_TOOLBAR="1"                             # ⭐dump 工具栏 fa 图标 + 测 H2 下拉/图片按钮 file input
  $env:JIANSHU_PROBE_TYPE="1"; $env:JIANSHU_PROBE_HTMLPASTE="1"; $env:JIANSHU_PROBE_PASTE="1"  # 复现「markdown不转/粘HTML降级/paste图不上传」
  go test -v -run TestJianshuExplore ./internal/domain/platform/jianshu/ -timeout 200s
  # 有头挂探针看真 Kalamu 输入事件(beforeinput/input)/ 用 JIANSHU_OPEN_URL+JIANSHU_OPEN_SECS 开窗供绑定
  $env:JIANSHU_MANUAL="1"; $env:JIANSHU_COOKIE="..."; go test -v -run TestJianshuOpenForManual ./internal/domain/platform/jianshu/ -timeout 250s
  ```
  失败存截图 `%TEMP%\jianshu_*.png`,按截图修 selector。只新建包**不碰共享文件**,app 暂未 import。

---

## 5e. 博客园 已完成状态(hermetic 绿;真站待 smoke 校准)
- 包 `internal/domain/platform/cnblogs/`,仿百家号样板,**hermetic 全绿**:纯逻辑单测 + 假编辑器集成测试 `TestCnblogsRun_RealImages`(真下 yxjai.cn 图,端到端:标题 + markdown 正文 + 3 张图床上传 + 监听 `/api/posts` 判成功 + 抓链接)+ `TestCnblogsRun_DryRun`(dry-run 到发布前停、不误发)。
- **博客园三大差异(与所有富文本平台正相反,接手必懂)**:
  1. **正文是原生 Markdown 编辑器**(`textarea#md-editor`)。正文**保持 markdown 原文直填**(原生 value setter + 派发 input 让 Angular ngModel 同步),**绝不 `browserkit.RenderMarkdownToHTML`** —— 转 HTML 反而把 `<h2>/<strong>` 标签当字面文本污染正文。故 hermetic 断言正文**含** `##`/`**`/`![` 字面(与百家号/CSDN「零字面」断言**正相反**)。
  2. **插图走 HTTP API 上传**:页面内 `fetch`+FormData POST `https://upload.cnblogs.com/imageuploader/CorsUpload`(`credentials:'include'` 复用浏览器登录态/代理,CorsUpload 支持跨子域 CORS),返回 `{"success":true,"message":"<图床URL>"}` —— **成功 URL 在 message 字段**(失败时 message 是中文错因)。article 编辑器**无 file input**,故不走 SetFiles / 合成 paste。markdown 里 `![](url)` 原位换图床 URL、上传失败剥除、已是 `*.cnblogs.com` 图床的保留。
  3. **发布成功靠被动监听 `POST i.cnblogs.com/api/posts` 响应码**:博客园发布后**编辑器 URL 不变**,不能靠跳转/成功弹窗判。用 CDP `NetworkResponseReceived`+`NetworkGetResponseBody` 被动观察(页面自己发的请求带真实 cookie;**不能用会丢 cookie 的重发式 hijack**)。命门(旧 cnblogs.py 实测):企业博客额度满返回 400 `{"errors":["企业博客发文额度已用完..."]}`,**不看响应码会误判成功**(文章没发出)→ 额度满归 `ErrContentRejected`(重试无用,不用平台字典早期写的 ErrPlatformDown)。
- 其它命门:发到「文章」`i.cnblogs.com/articles/edit` 而非「随笔」(2026-05-13 策略);抓链接 = 2xx 响应 `url` 字段 / `id`+`blogApp` 拼 `www.cnblogs.com/<app>/p/<id>.html` / 兜底去 `/articles` 列表抓首条 `/p/<id>.html`;标题 `input#post-title`(5~150 字);发布按钮 `button[data-el-locator="publishBtn"]`;博客园对自动化几乎不设防(无 captcha 常态化、无引导浮层),流程比百家号简化。
- **测试命门**:hermetic 假图床 handler **必须先 `io.Copy(io.Discard, r.Body)` drain 请求体**再返回,否则 Chrome 还在发几十 KB multipart 文件 body 时服务端关连接 → fetch 抛 `Failed to fetch`(空 FormData 侥幸过、带真文件就 RST;真站博客园会读 body 故无此问题,曾误判成 publisher bug)。
- 命令(从 `E:\yxj_geo\geo_system\server` 跑):
  ```powershell
  # 假编辑器集成测试(hermetic,需联网 yxjai.cn)
  go test -v -run TestCnblogsRun_RealImages ./internal/domain/platform/cnblogs/ -timeout 240s
  # 交互式登录(有头;登录后存 %TEMP%\cnblogs-cookie.json)
  $env:CNBLOGS_LOGIN="1"; go test -v -run TestCnblogsSmoke_InteractiveLogin ./internal/domain/platform/cnblogs/ -timeout 400s
  # 真账号 dry-run(到发布前停);真发加 $env:CNBLOGS_REAL_PUBLISH="1"
  $env:CNBLOGS_COOKIE="C:\Users\Administrator\AppData\Local\Temp\cnblogs-cookie.json"; go test -v -run TestCnblogsSmoke_RealAccount ./internal/domain/platform/cnblogs/ -timeout 300s
  # 探真站 DOM / 验证 CorsUpload 图床 / 探文章列表链接
  $env:CNBLOGS_EXPLORE="1"; $env:CNBLOGS_COOKIE="..."          # 基础 dump(标题/md-editor/发布按钮/file inputs 预期空)
  $env:CNBLOGS_PROBE_UPLOAD="1"                                 # 真站验证 CorsUpload 返回 {success,message:URL}
  $env:CNBLOGS_PROBE_CONTENT="1"                                # 探文章列表 /p/<id>.html 链接
  go test -v -run TestCnblogsExplore ./internal/domain/platform/cnblogs/ -timeout 200s
  ```
  失败存截图 `%TEMP%\cnblogs_*.png`,按截图修 selector。⚠️ 真站第一道校准点 = `CNBLOGS_PROBE_UPLOAD` 确认 CorsUpload 图床返回结构;再 `CNBLOGS_LOGIN` 校准 auth cookie 与编辑器 selector。

---

## 6. 待办(多 agent 可并行)
- **各平台接入**(每个一个 agent,照本 playbook):**今日头条 ✅已实现(见 5c)**、**搜狐号 ✅真发成功(Quill,2026-06-10 真站 dry-run+真发 https://www.sohu.com/a/1034769977_122806174,含链接抽取)**、**CSDN ✅已实现(见 5b)**、知乎(Draft.js 真键盘 + OSS 签名抓 object_key)、**简书 ✅已实现(见 5d)**、**博客园 ✅已实现(见 5e)**、**网易 ✅真发成功(Draft.js 合成 paste,2026-06-10 真发+URL 抽取修好=审核中文章 docId 藏 #/layout/article-preview?articleId 拼 /dy/article/<docId>.html)**、**B站 🟡文字真发OK,内联图路已探明=工具栏 web component `<eva3-toolbar-image>`(shadow dropdown「上传图片」),待今日额度重置/LV4+ 账号校准 file input+CDN 后写 insertImages(见记忆 [[selfmedia-bilibili-column-publish]])**、企鹅号/微博/商业新知(Vue vm.postImg 绕 cropper)/列举网/无忧 等。各自 explore→实现→三件套测试→真发验证。
- **上线接线**(等若干平台 OK 后):`Deps.Browser` 接 `browser.Manager` 适配器 + app 注册各 publisher;service 发布前把文章 content 里的图 URL 本地化(`browserkit.ResolveLocalPath` 或 `articlecover.LocalizeRemoteImage`)填进 `Article.CoverLocalPath/InlineImages`;任务编排照搬 `batchpublish` reconcile;计费 + 审核门禁 + 前端账号管理/发文进度;时间判断用 DB `NOW()`;`COOKIES_MASTER_KEY` 与旧 Python 逐字节一致(密文互通)。

---
*最后更新:2026-06-10。样板:百家号(真发验证通过);CSDN/搜狐/网易/头条/简书 **真发成功**;博客园 hermetic 绿;B站文字真发 OK(内联图待额度重置校准)。已真发验证平台=8 个。*
