# 搜狐号 `sohu` 浏览器发文 — 接入笔记

> 列表第 4 个平台。样板 = 百家号(`internal/domain/platform/baijiahao/`),通用接入流程见
> [`selfmedia-browser-publisher-playbook.md`](./selfmedia-browser-publisher-playbook.md)。
> 本文只记**搜狐特有**的取值与命门,不重复 playbook。
>
> 代码:`internal/domain/platform/sohu/`(全自包含,`init()` 自注册 `code=sohu`,**不改**
> browserkit/platform/app,与其它平台 agent 零冲突)。
> 状态:**假 Quill 编辑器 hermetic 集成测试已绿**(`TestSohuRun_RealImages`:标题+封面 file
> input 上传+3 插图 paste 拿 CDN+Quill 正文 h2/strong 无 markdown 字面+li 发布+el-dialog
> 二次确认+抓链接)。真站校准/真发待用户提供 cookie(见下「待办」)。

## 关键 URL / selector(旧 sohu.py 2026-05 实测)

| 项 | 取值 |
|---|---|
| 后台首页 | `https://mp.sohu.com/` |
| 编辑器 URL | `https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1` |
| 内容管理 | `https://mp.sohu.com/mpfe/v4/contentManagement/first/page` |
| 登录跳转 | `https://passport.sohu.com/` |
| 标题 input | `input[placeholder*="请输入标题"]`(5-72 字硬限) |
| 正文编辑器 | **Quill** `.ql-editor[contenteditable="true"]`(**非 iframe**) |
| 发布按钮 | `li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])`(是 `<li>`!) |
| 存草稿 | `li[report-attr*="content-button-commitdraft"]` |
| 二次确认 | element-ui `.el-dialog` 里的「确认发布/确定」`<button>` |
| 文章公开链接 | `https://www.sohu.com/a/<id>_<authorid>` |

## 搜狐特有命门(踩过/会踩)

1. **进编辑器是 v4 SPA 两段式**:直接 `goto addarticle` 会被服务端**回弹**到后台首页。
   `openEditor` 先试直达,**标题框没出现**就回退:开后台首页 → 点「发布内容」→ 等标题框。
   (旧 v3 `mpfe/v3/main/write` 已整站 redirect,禁用。)
2. **标题是受控 input**:用原生 `HTMLInputElement.prototype.value` setter + dispatch
   `input`/`change` 注入,绕开 React/Vue 受控组件吃键(等价旧 sohu.py 的 `press_sequentially`)。
3. **正文 Quill**:优先 `Quill.find(el).clipboard.dangerouslyPasteHTML(0, html)` 整块灌,
   退路 `innerHTML` + 去 `ql-blank` + dispatch input。先 `browserkit.RenderMarkdownToHTML`
   (goldmark)把 md → 干净 HTML,**绝不让 `##`/`**`/`![]()` 字面漏进正文**。
4. **插图上传(旧 sohu.py 没做、直接剥图,无蓝本)**:仿百家号合成 `ClipboardEvent('paste')`
   喂图片文件给 Quill image handler,diff 出**新出现的 http(s) CDN img** 读回 URL(**拒
   `data:` base64** —— 那说明没走图床),原位替换 `<img src>`;传不上的整 `<img>` 删。
5. **封面非强制**:搜狐无封面会自动取正文首图。`uploadCover` best-effort 找 `input.cover-file`
   类专用 file input SetFiles,**找不到只 log 跳过、绝不阻断**(只匹配 cover 专用 selector,
   不兜底任意 image input,以免把封面误塞进正文)。
6. **发布是 `<li>` 不是 `<button>`**,且「存草稿」的 `report-attr` 含 `commit` 子串 →
   必须 `:not([report-attr*="commitdraft"])` 排除。
7. **`clickButtonByTexts` 命门**:命中目标文案的可能是**容器**(如 `.el-dialog`,textContent
   = 内部按钮文本),但 click 的 listener 常挂在内层 `<button>` 上 → 命中容器时优先点**内部
   "文本也命中"的真按钮**,否则点命中元素自身(兼容纯 div 按钮如首页「发布内容」)。
8. **风控多一道未实名闸**:未实名点「发布内容」会跳 `addmoment`(仅能发动态)或弹「您的账号未
   实名/仅支持发布动态」→ `ErrAccountBanned`。captcha/封号/passport 同百家号。
9. **发布阶段风控** `guardAfterPublish` 只看 URL(passport/captcha)+ captcha DOM,**不扫页面
   文案**——此时正文已灌入编辑器,扫 ban/未实名文案会被正文内容误伤。

## 错误码映射

| 情形 | platform.Err |
|---|---|
| passport 重定向 / cookie 失效 | `ErrLoginRequired` |
| 滑块/图形验证码 | `ErrCaptcha`(绝不模拟拖拽) |
| 未实名(addmoment/仅发动态) / 封号冻结 | `ErrAccountBanned` |
| 标题超 5-72 / 敏感词 / 违规 / 必填缺失 | `ErrContentRejected` |
| 操作过于频繁 | `ErrRateLimit` |

## 命令速查(从 `E:\yxj_geo\geo_system\server` 跑)

```powershell
# 假 Quill 编辑器集成测试(hermetic,需联网 yxjai.cn 取图;CI 可跑)
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuRun_RealImages ./internal/domain/platform/sohu/ -timeout 150s

# 交互式登录(有头,人工登录后自动存 cookie 到 %TEMP%\sohu-cookie.json)+ dry-run
$env:SOHU_LOGIN="1"
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuSmoke_InteractiveLogin ./internal/domain/platform/sohu/ -timeout 400s

# 真账号 dry-run(有头可见;到发布前停,不真发)
$env:SOHU_COOKIE="C:\Users\Administrator\AppData\Local\Temp\sohu-cookie.json"
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuSmoke_RealAccount ./internal/domain/platform/sohu/ -timeout 300s

# 真发一篇(有头可见)
$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_REAL_PUBLISH="1"
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuSmoke_RealAccount ./internal/domain/platform/sohu/ -timeout 300s

# 探真站 DOM / 插图上传机制 / 内容页文章链接
$env:SOHU_EXPLORE="1"; $env:SOHU_COOKIE="..."        # 基础 dump(标题/Quill/封面/file input/发布li)
$env:SOHU_PROBE_PASTE="1"                             # ⭐ 测 Quill paste 上传:src=http图床OK / data=base64 / 空=没反应
$env:SOHU_PROBE_TOOLBAR="1"                           # 测 toolbar .ql-image 上传(paste 不行时的备选)
$env:SOHU_PROBE_CONTENT="1"                           # 测内容页抓 www.sohu.com/a/<id> 链接
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuExplore ./internal/domain/platform/sohu/ -timeout 200s

# 有头打开任意 URL 看文章/审核状态;手动观察上传机制
$env:SOHU_OPEN_URL="https://www.sohu.com/a/<id>_<authorid>"; $env:SOHU_COOKIE="..."
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuOpenURL ./internal/domain/platform/sohu/ -timeout 180s
$env:SOHU_MANUAL="1"; $env:SOHU_COOKIE="..."
go test -C E:\yxj_geo\geo_system\server -v -run TestSohuOpenForManual ./internal/domain/platform/sohu/ -timeout 250s
```
失败会存截图到 `%TEMP%\sohu_*.png`,按截图修 selector。

## 真站调研记录(2026-06-07,用户登录测试号)

**核心阻塞:测试号未实名** —— 搜狐规定未实名账号仅能发**动态**(addmoment),不能发**文章**
(addarticle)。要继续验证文章发布,须给账号实名认证(后台右上「实名认证」黄色 badge)或换
已实名的号。

真站拿到的命门(已固化进 publisher.go):
1. **cookie 注入直达 addarticle 必回弹**到 `first/page`(只有刚交互登录、登录态新鲜时才能
   直达成功)。所以生产(用 cookie)**必走两段式第二段**:首页点「发布内容」进编辑器。
2. **发布入口 = `button[report-attr*="content-button-publish"]`**,首页 SPA **异步渲染**该
   按钮 → `clickPublishEntry` 必须**轮询等按钮出现再点**(立即点扑空 → 标题框永不出现,曾误判
   platform_down)。不能用短文本前缀匹配(按钮带 slogan「九层之台…」),也不能取文本最小元素
   (会误点左侧菜单的「发布内容」`<li>` 只展开菜单)。
3. **未实名识别**:未实名点「发布内容」→ 跳 `addmoment` + 弹 el-dialog「您的账号未实名仅支持
   发布动态」。`openEditor` 在标题框出现后**再 `guardRiskControl` 一次**确认不是被踢到
   addmoment(否则动态编辑器会假冒成功 —— 动态也有标题 input + `.ql-editor`,会误填标题正文)。
   已端到端验证 cookie 直连 dry-run 正确报 `account_banned: 账号未实名认证`。
4. 诊断分支 `SOHU_PROBE_ENTRY=1`:直达看回弹 + 点发布按钮看 URL 流向/弹窗/二次选择。

**已换实名号真发成功**(2026-06-07,URL=`https://www.sohu.com/a/1033431330_122806174`),文章
编辑器全部真站校准:

1. **插图 paste 上传**:搜狐 Quill 接 paste 图片文件传图床,但返回的 CDN URL 是
   **protocol-relative** `//res.mp.sohu.com/...` —— 读回判断必须接受 `//`(只判
   `startsWith('http')` 会漏掉 = 曾经 img:0 根因),拿到后补 `https:` 绝对 URL。
2. **正文 model 同步**:真站 `window.Quill` 不暴露,`innerHTML` 改 DOM **不更新** Quill 的
   Delta model(真发会丢正文)→ 用合成 `paste(text/html)` 让 clipboard 解析进 model(同知乎/
   头条);先 `execCommand selectAll+delete` 清空再 paste,DOM 仍空才 innerHTML 兜底。
3. **`<h2>` 丢失**:搜狐 Quill clipboard 不保留 header(没注册 header blot)→
   `demoteHeadingsToBold` 把 h1-h6 降级成加粗段落 `<p><strong>…</strong></p>`,标题文字与
   加粗视觉层级保住(strong 计数 13→21 验证)。
4. **摘要**:`textarea.abstract-main-textarea`(选填,搜狐截断到 120 字),fillSummary 原生 setter。
5. **封面非强制**:文章编辑器**无封面 file input**,是 `.change-cover`「编辑封面」按钮+「如不
   填系统自动从文中摘取图片」→ best-effort 跳过即可(自动取正文首图)。
6. **抓链接命门(同头条 pgc_id)**:审核中文章在管理列表**没有公开 `sohu.com/a/` 链接**(那种
   只属于顶部公告区,直接扫 `a[href*=sohu.com/a]` 会抓串成搜狐官方公告 authorId `119436`)→
   取列表第一篇 `[class*=content-item] a[href*=articlepreview]` 的 `?id=<articleId>&
   accountId=<accountId>` 拼 `https://www.sohu.com/a/<articleId>_<accountId>`。`ManageURL`=
   `contentManagement/first/page` 其实就是文章管理列表(`li.content-item` 时间倒序,第一篇=最新)。

> 注:测试连发多篇内容雷同的文章会被搜狐判重复/营销 → 审核「未通过」(非代码问题,真实业务
> 内容各异即可正常过审)。

## 企业号「选择账号登录」(矩阵号/子账号)+ 短信验证墙(2026-06-24 真站取证)

**现象**:企业主账号 cookie 登录后,若主体下管理多个媒体号,会先弹「选择账号登录」页
(`mp.sohu.com/mpfe/v4/accountSelect`),要选一个子账号身份才能进后台/编辑器。

**真站结构(已实测)**:
- 选择页独立 URL 含 `accountSelect`(最稳判定);标题 `section.select-login-title`「选择账号登录」。
- 子账号卡片 = `div.account-item`,名称 `.account-item-title-name`,卡内 `div.login-btn`「进入」。
- **命门:卡片容器 `.account-item` 是 `cursor:auto` 不可点;「进入」`.login-btn` 默认 `display:none`
  (hover 才显示)**。但**合成 `.login-btn.click()` 对隐藏元素照样触发 Vue @click**(真站实测策略 A
  生效)→ `matrixSelectJS` 直接点 `.login-btn`,**绝不按可见性过滤**(过滤掉就回落点不动的卡片容器
  → 卡死,这是初版 bug)。

**两个非 cookie 的状态(取证结论,决定整套方案)**:
1. **"选了哪个子账号"存在 `localStorage`(Vuex `currentAccount`),不在 cookie 里**。选号前后
   13 条 cookie 完全相同、无新增;localStorage 选号后才多出 `currentAccount:{id,name,...}`。**故任何
   新浏览器会话(localStorage 空)必回选择页 —— 没有任何 cookie 能跳过它**。(实测:注入 cookie+
   localStorage 确实能直达子账号跳过选择页,但 localStorage 是 13KB 前端版本相关状态、易随搜狐改版失效,
   故**不走 localStorage 捆绑**,改"发文时定向选号"。)
2. **短信验证墙**:在**新会话里选子账号 = 一次新登录**,会触发「安全中心-短信验证」(获取验证码),
   机器无法自动完成。设备信任锚在 `_dfp`(设备指纹 cookie)+ 服务端记忆 → **人工过一次短信后,这份
   cookie 之后再选号不再触发短信**。

**因此 cookie 捕获铁律(企业号)**:必须**人工登录 → 选目标子账号 → 过短信 → 进到子账号后台之后**
再导出/保存 cookie(① 把短信设备信任固化进 `_dfp`;② 自动记录"目标子账号名")。在选择页/短信页就保存
= 之后发文必撞短信墙。诊断/捕获工具:`TestSohuCaptureSubAccountCookie`(SOHU_CAPTURE_SUBACCOUNT=1,有头,
分阶段 await-login→await-subaccount→await-sms→backend-ready,只在后台稳定才存),它会从
`localStorage.currentAccount.name` 自动读子账号名写进 `CookieBundle.Extra["sohu_target_account_name"]`,
并把**完整 CookieBundle JSON**(cookies+extra)存盘 —— 运维把这份完整 JSON 粘进后台"导入 cookie"即可
(ParseCookieInput 保留 extra;`extra_config` 明文可编辑不用,Extra 在加密 blob 里**用户改不了**)。

**「固定子账号」模型(用户定档)**:一份凭证 = 一个固定子账号。目标子账号名存
`account.Cookies.Extra["sohu_target_account_name"]`(常量 `subAccountExtraKey`),随 cookie 一起 AES 加密
入库、完整 round-trip 到 publisher。要多个子账号 = 各捕获一份凭证(各是一个 sohu 账号)。

**发文侧实现(publisher.go)**:
- `Run` 从 `account.Cookies.Extra[subAccountExtraKey]` 取目标子账号名 `target`,穿进
  `openEditor(page,target)`→`handleAccountGate`→`selectMatrixAccount(page,target)`。
- `selectMatrixAccount`/`matrixSelectJS`:检测 accountSelect → **有 target:按 `.account-item-title-name`
  全名匹配(① 精确相等优先;② 退而只认「卡名包含 target」一个方向且**唯一命中**——去掉「target 包含卡名」
  这个会把短兄弟号「阿水」误命中的危险方向、歧义就不猜)点中那张卡的 `.login-btn`;不匹配绝不乱点**。
  target 为空(旧 cookie/个人号)→ 按 `accountRand` 随机选,向后兼容。点击命门:`.login-btn` 默认
  `display:none`(hover 才显示),合成 `.click()` 对隐藏元素照样触发 Vue @click,**绝不按可见性过滤**
  (否则回落点 cursor:auto 的卡片容器=卡死)。
- **错误码分类(经对抗式审查校正)**:① 选择页**枚举不到任何卡片**(主选择器+启发式兜底都失败=平台
  结构漂移)→ `ErrPlatformDown`(提示跑 SOHU_PROBE_ACCOUNT 校 selector),与有无 target 无关;② 卡片在
  **但没有绑定的目标子账号**(cookie 捕获于错误/失效子账号)→ `ErrLoginRequired`(与 passport 失效/短信墙
  同语义,派发层 `failRecord` 会翻账号健康+提示重导 cookie;**不可用 ErrContentRejected**——那会被当
  「内容被拒、不重试、不翻健康」掩盖凭证问题);③ 非选择页(个人号/已选子账号回弹首页)→ 2.5s 宽限内
  确认非 accountSelect 即早退,不空等满 8s(原来每段空转 8s、回弹两段≈16s)。
- `guardRiskControl` 加**短信验证墙检测**(`smsVerifyTextPattern`)→ 命中即 `ErrLoginRequired` 明确
  提示"请用『已登录子账号』的 cookie 重新导入",不再莫名超时。
- **真站验证链(都过)**:卡片识别(2 卡阿水啊多多/财源广进客满满)→ `.login-btn` 进编辑器
  (finalURL=addarticle,无短信)→ 完整 dry-run(标题/正文/3 图/封面齐,停发布前)→ localStorage/cookie
  取证 → localStorage 注入可跳选择页(证明 currentAccount 是选择态载体)。诊断 env:`SOHU_VERIFY_ACCOUNT`
  (+`SOHU_TARGET_SUB` 验证定向)/`SOHU_CLICK_DIAG`/`SOHU_STATE_PROBE`/`SOHU_LS_INJECT`/`SOHU_PROBE_ACCOUNT`/
  `SOHU_LIVE_PROBE`/`SOHU_CAPTURE_SUBACCOUNT`/`SOHU_OPEN_IDLE`。
- hermetic 回归(`account_select_test.go`,假站忠实复现 `.login-btn` display:none):随机选号挑第一/第二、
  **定向选号覆盖随机**、**目标不存在报 ErrContentRejected 不乱选**、个人号不误触发。**均未在真站跑,是逻辑护栏**。

## 生产接线现状 + 运维操作规范(2026-06-24 上线核对)

**已就绪(无需改动)**:① sohu 包已注册(`selfmedia/platforms_import.go` import);② spec `Enabled=true`
(`selfmedia/spec.go`);③ `browser.Manager` 已通过 `selfmedia.NewService(...browser.NewProvider...)` 注入
(`app.go`);④ **交互式登录已存在**(`POST /portal/selfmedia/login-sessions`,运维在弹出的浏览器里登录后点
「我已完成登录」→ `selfmedia/login.go saveAccountFromLogin` 落库);⑤ `collectBundle`(`selfmedia/cookies.go`)
登录时**通用抓取 cookies + localStorage + sessionStorage**,整个 CookieBundle AES 加密存 `platform_accounts.
cookies_cipher`,完整 round-trip 到 publisher。

**生产取目标子账号名(publisher.go `targetSubAccount`)**:① 优先 `Cookies.Extra[subAccountExtraKey]`;
② 回落解析 `Cookies.LocalStorage["currentAccount"].name`(交互式登录已抓到)→ **所以捕获侧零改动,现有
交互式登录产出的企业号凭证开箱即用**;③ 都没有→空→随机选(个人号/未选子账号向后兼容)。命门:`ApplyCookies`
**只注入 cookie 不注入 localStorage**,故发文时企业号仍落 accountSelect 页、必须靠按名定向选号(不能指望
注入 localStorage 跳过选择页)。

**⭐运维操作规范(企业号上线必读)**:给搜狐**企业号**做交互式登录时,**必须**:登录企业号 → 在「选择账号
登录」页**点进一个目标子账号** → **完成短信验证** → 进到该子账号后台 → **再点「我已完成登录」**。这样
`localStorage.currentAccount` 才会带上该子账号、被 `collectBundle` 抓到、绑定成"这份凭证的固定子账号"。若在
选择页/短信页就点完成,凭证不带子账号 → 发文随机选号(或一个企业号只想发某子账号时会选错)。**要多个子账号
各发各的 = 各做一次交互式登录(各选不同子账号),每个是一个独立 sohu 账号**。短信是一次性设备信任,过一次后
该凭证再选号不再触发(`_dfp` 设备指纹)。

**真站验证链(全过)**:卡片识别/`.login-btn`隐藏可点/选号进编辑器无短信/完整 dry-run/localStorage 取证/
**按名定向 A→A B→B 直证**/**生产路径 `targetSubAccount` 从捕获 localStorage 派生→真站定向选号**。

**可选增强(非阻塞,留作后续)**:① `CheckHealth` 目前对企业号落 accountSelect 返回 healthy(cookie 有效=对;
绑定子账号被删/改名的检测靠发文时 `ErrLoginRequired`→`failRecord` 翻账号健康,有一拍延迟);可加"选择页里核
目标子账号是否还在"提前判 expired。② 把 `TestSohuCaptureSubAccountCookie` 做成正式引导捕获端点(现交互式登录
已够用,仅在想强制校验"必须选了子账号"时才需要)。

## 待办(等用户提供搜狐 cookie)

1. **真站 explore 校准**:跑 `SOHU_EXPLORE` 确认标题/Quill/发布 li 的真实 selector 没漂移;
   重点跑 `SOHU_PROBE_PASTE` **确认 Quill 是否接 paste 上传图床** —— 这是 publisher.go 里
   唯一待收敛的不确定点。若 paste 只内联 base64/无反应,改走 `SOHU_PROBE_TOOLBAR` 验证的
   `.ql-image` toolbar file input 方案(把 `uploadInlineImage` 切到点按钮→SetFiles→读新 img)。
2. **封面控件 selector**:`SOHU_MANUAL` 手动点封面观察真实 file input 的 name/class,
   精化 `findCoverInput`。
3. **真发验证**:`SOHU_REAL_PUBLISH=1` 真发一篇,核验抓到的 `www.sohu.com/a/<id>` 链接可访问。
4. **上线接线**(同百家号,等若干平台 OK 后统一做):app 注册 `sohu.New` + `Deps.Browser`
   接 `browser.Manager`。

*最后更新:2026-06-07。仿百家号样板实现,hermetic 集成测试通过;真站待校准。*
