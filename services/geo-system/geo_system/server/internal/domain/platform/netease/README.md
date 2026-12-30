# 网易号(netease)发文适配器 — 接入流程记忆

> 样板 = 百家号(`../baijiahao/`)。本包照其结构落地,只换 selector/流程。
> 总纲见 `docs/selfmedia-browser-publisher-playbook.md`。

## 当前状态(2026-06-07,已入驻账号真站校准完成)

| 环节 | 状态 | 说明 |
|---|---|---|
| 架构/接口/注册 | ✅ 完成 | `init()` 注册 `code=netease`,实现 `platform.Publisher` 全部方法 |
| 登录态/验证码/封号/未入驻检测 | ✅ **真账号验证** | 移植 Phase 2 + 未入驻识别;真 cookie 实测正确分流 |
| 交互式登录存 cookie | ✅ **真账号验证** | 等通行证 `S_INFO`/`P_INFO` 出现判登录成功(存 `%TEMP%\netease-cookie.json`)|
| 标题 | ✅ **真站验证** | `textarea.netease-textarea`,原型 setter + input/change 事件 |
| 正文文字/段落/列表/加粗 | ✅ **真站验证** | Draft.js 合成 paste(text/html);标题转加粗段落(平台无标题块)|
| 标题(限 30 字,自适应截断) | ✅ **真站验证** | `textarea.netease-textarea`;读「N/30」计数器(两 span 拼)超限就砍尾,超限会让发布静默卡死 |
| 正文插图(3张) | ✅ **真站验证** | 工具栏图片按钮 → picture modal → SetFiles → 「确定」插 `dingyue.ws.126.net` 图床 |
| 封面 | ✅ **真站验证** | 选「自动」模式(平台从正文 3 图生成封面);单图自定义封面要 >336×252 + 裁剪,易碎,故用自动 |
| **真发完成(文章入列)** | ✅✅ **真站真发验证通过** | 内容管理出现「1 条内容」:标题 + 封面 + 创建时间俱在 —— **端到端真发成功** |

> **真发已验证**:`TestNeteaseSmoke_RealAccount` + `NETEASE_REAL_PUBLISH=1` 跑通,文章进内容管理。
> dry-run 结构核验:`{img:3, coverCdn:3, boldish:42, rawHashes:0, rawStars:0, rawImgSyntax:0}` —— 3 插图 + 封面 + 加粗(含标题转加粗)+ 列表,无 markdown 字面。
> ⚠️ 用的测试文章是推广「元序界」的硬广,被网易号审核判「未通过(内容涉嫌营销推广)」—— 这是**内容审核**,非代码问题;换非推广文章可过审。

## 前提:账号必须已「入驻」网易号

网易号**新号禁止发布**。普通账号登录后后台 SPA 停 `#/layout/register` 入驻页(需实名/营业执照
等资质审核),进不了编辑器。代码识别此态报 `ErrContentRejected`(`未入驻网易号...`)。**已入驻账号**
(能进创作中心写文章)才能发文 —— 校准就是用已入驻账号完成的。

## 网易号已确认事实(真站校准)

- 后台 = **SPA** `https://mp.163.com/subscribe_v4/index.html`(hash 路由)。`mp.163.com/` 重定向到此。
- **图文文章编辑器 = `#/article-publish`**(`#/video-publish` 视频、`#/dynamic-publish` 动态)。旧 `mp.163.com/edit` 全 404。
- 未登录 → `dl.reg.163.com`/`reg.163.com`;登录种 `S_INFO`/`P_INFO`;未入驻 → `#/layout/register`(含「选择账号类别」)。
- **标题** = `textarea.netease-textarea`(placeholder「请输入标题 (5~30个字)」)。
- **正文 = Draft.js**(`div.public-DraftEditor-content`)。不认 execCommand insertHTML,必须合成 **paste(text/html)**;
  工具栏**无标题(H1/H2)块**,`##` 标题会被拍平 → 代码转成**加粗段落**保留强调;加粗/列表 Draft 支持。
- **插图** = 工具栏 `.rich-editor-panel-item.mt-9.mb-11` 第一个(第二个=视频)→ `picture-uploader` modal
  (tabs 本地上传/手机上传/素材库)→ 隐藏 `input[type=file][accept*=image]` SetFiles → 图床 `dingyue.ws.126.net`
  → 「确定 (n)」插入。封面与插图**共用**此 modal(`uploadViaPictureModal`)。
- **封面** = `cover-pic` 区,选项 `三图/单图/大图/自动`(`label.ne-switch-base`)。选「单图」后区域**重渲染**,
  上传按钮 class 由 `.cover-pic__content-btn` 变 `.cover-pic__single__content-btn`(两者都试)。
  **顺序命门**:封面必须在**正文之后**(正文已有图),否则点封面弹「正文中至少上传一张图片」挡流程。
- **标题** 限 **30 字**,input 不拦超长输入,超限计数器(两个彩色 span 拼成「32/30」)标红、**点发布静默卡死**;
  代码读计数器自适应砍尾到限内(`fillTitle`/`titleOverBy`)。
- **发布是两步(命门)**:① 点「发布」(`button.ne-button-color-primary`)→ 触发「**发文前检测**」
  (诊断助手面板 `.assistent-board`,报硬广/错别字等**非阻塞建议** + 「重新检测」,**无**「继续发布」按钮);
  ② **再点一次「发布」**才真正提交 → 跳转 `#/content-manage`。只点一次会卡在检测面板(loading 转不完)。
- **成功判定** = 跳离 `#/article-publish` 到 `#/content-manage`(**不能**用"URL 不含 /edit",对网易号永远为真→误报)。
- 验证码 = 网易盾(`yidun`);封号文案见 `banTextHints`。

## 残留与限制

- **内容审核**:测试文章是推广「元序界」的硬广,真发后被网易号判「未通过(内容涉嫌营销推广)」(发文前检测也提示了)。
  这是**平台内容审核**,非代码问题 —— 发非推广文章可过审。
- **指定封面**:用「自动」封面(正文图生成)。要发用户指定封面图,需走单图模式 + 图 >336×252 + 裁剪确认,
  见 `maybeUploadCover` 注释(当前未启用,因易踩封面校验)。
- **标题块**:网易号编辑器无 H1/H2,`##` 标题以**加粗段落**呈现(非真标题)。平台限制,非 bug。
- **公开链接**:`extractArticleURL` 按 `www.163.com/dy/article/<id>.html` 从内容管理页抓;当前**抓不到返空**(不致命,
  文章已发,链接待校准内容列表项 selector)。内容管理路由 = `#/content-manage`(`#/article-manage` 是 404)。
- **真站偶发**:图床上传/发布有网络时序依赖,偶发「当前网络未连接」瞬断弹窗(代码 `dismissBlockingAlert` 自动点掉重试);
  单张插图失败不阻塞整篇,关键步失败明确报错 + 存截图 `%TEMP%\netease_smoke.png`。
- **新增探针**:`NETEASE_PROBE_TITLE`(验证标题截断)、`NETEASE_PROBE_PUBLISH`(探发布两步 + 发文前检测)、`NETEASE_PROBE_CONTENT`(查内容管理)。

## explore 子探针(env-gated,配合 `NETEASE_EXPLORE=1`)

- `NETEASE_PROBE_SPA=1`:dump subscribe_v4 SPA 的路由/正文/菜单/按钮(判入驻、找编辑器入口 `#/article-publish`)。
- `NETEASE_PROBE_IMG=1`:探插图——工具栏图标(位置法)、点图片按钮、picture modal、SetFiles 上传 dingyue。
- `NETEASE_PROBE_COVER=1`:探封面——cover-pic 区三图/单图选项、`.cover-pic__single__content-btn`、上传。
- `NETEASE_PROBE_EDIT=1`:探正文编辑器对 insertHTML/各标签的接受度。
- `NETEASE_EDITOR_URL=...`:覆盖编辑器 URL(默认 `#/article-publish`)。

## 命令速查(从 `E:\yxj_geo\geo_system\server` 跑)

```powershell
# ① 假编辑器集成测试(hermetic,CI 可跑,需联网 yxjai.cn 下图)—— 已通过
go test -v -run TestNeteaseRun_RealImages ./internal/domain/platform/netease/ -timeout 150s

# ② 交互式登录(有头,人工登录 mp.163.com 过网易盾后自动存 cookie 到 %TEMP%\netease-cookie.json)
$env:NETEASE_LOGIN="1"
go test -v -run TestNeteaseSmoke_InteractiveLogin ./internal/domain/platform/netease/ -timeout 400s

# ③ 探真站 DOM(校准 selector;基础 dump)
$env:NETEASE_EXPLORE="1"; $env:NETEASE_COOKIE="C:\Users\Administrator\AppData\Local\Temp\netease-cookie.json"
go test -v -run TestNeteaseExplore ./internal/domain/platform/netease/ -timeout 240s
#   子探针:$env:NETEASE_PROBE_SPA/PROBE_IMG/PROBE_COVER/PROBE_EDIT="1"(见上"explore 子探针")
#   指定编辑器 URL:$env:NETEASE_EDITOR_URL="https://mp.163.com/subscribe_v4/index.html#/article-publish"

# ④ 真账号 dry-run(有头可见;到发布前停,不真发)
$env:NETEASE_COOKIE="...\netease-cookie.json"
go test -v -run TestNeteaseSmoke_RealAccount ./internal/domain/platform/netease/ -timeout 300s

# ⑤ 真发一篇(确认 selector 没问题后)
$env:NETEASE_COOKIE="...\netease-cookie.json"; $env:NETEASE_REAL_PUBLISH="1"
go test -v -run TestNeteaseSmoke_RealAccount ./internal/domain/platform/netease/ -timeout 300s

# ⑥ 手动观测编辑器机制(有头,挂探针记录你的点击/弹窗/file input)
$env:NETEASE_MANUAL="1"; $env:NETEASE_COOKIE="...\netease-cookie.json"
go test -v -run TestNeteaseOpenForManual ./internal/domain/platform/netease/ -timeout 250s
```
失败会存截图到 `%TEMP%\netease_*.png`,按截图修 `publisher.go` 选择器。

## 跨平台命门(踩百家号的坑,网易号大概率同样踩)

1. 新手引导全屏遮罩吞点击 → `dismissTour`(已内置)。
2. 可点元素 ≠ 文字中心:点的是**叶子按钮**(`.cover-pic__single__content-btn` / 工具栏 panel-item),别点外层容器(点了无效)。
3. 文件上传:开 modal 后对隐藏 `input[type=file][accept*=image]` 直接 `SetFiles`,别点"本地上传"触发原生文件框。
4. 正文别漏 markdown 字面:`RenderMarkdownToHTML` 渲染 → Draft 合成 `paste(text/html)`;发完核验 `##`/`**`/`![` 计数=0。
5. 受控 `textarea`/`input` 标题:用原型 value setter + 派发 input/change 事件(直接赋 `.value` 不触发框架状态)。
6. **顺序**:正文(含插图)→ 封面,否则封面校验"正文中至少上传一张图片"挡流程。
7. 选「单图」后封面区**重渲染**,按钮 class 加 `__single`(`.cover-pic__content-btn`→`.cover-pic__single__content-btn`)。
