# 自媒体发文 4 平台修复 — 交接文档(新对话先读这个)

> 背景:微信公众号/简书/小红书/抖音 线上发文失败。已做「发文失败现场调试包」系统 + 一套「本机 live 调试」
> 闭环,迭代了 3 轮。本文是**当前状态 + 下一步怎么干**的自包含交接。配套长历史见记忆
> `selfmedia-debug-bundle-and-bili-douyin-0629.md`(MEMORY.md 已索引)。

环境:Windows,工作目录 `E:\yxj_geo\geo_system`。Python 端在 `geo_system\pybrowser`,Go 端在 `geo_system\server`。
回复用中文。GPT 在复审代码,注意规范与可行性。

---

## 一、4 平台当前状态(2026-06-29 第4轮:三平台修复+对抗复审+收口,待重打部署)

> ★★ 本轮最大发现:**生产代理是三平台失败的共同病根**。本机直连(失败包 cookie + app.devtest)把微信、简书
> **全部跑通**,只在生产代理下失败。代码大体是对的——代理慢(微信封面时序崩)、代理 IP 被风控(简书空 token)、
> 代理连不上(小红书 502)。代码侧已做「对慢代理鲁棒 + 优雅降级」,但**插图真正传上去 / 502 根治要换干净代理 IP**。

| 平台(code) | 现状 | 真因(本机直连实证) | 本轮修复 |
|---|---|---|---|
| **微信 weixin_mp** | ✅ 修复+复验(dry_run attempt0 设上封面) | 封面图 filetransfer 上传成功(ret:0)进库,但**代理慢→图片库缩略图服务端没就绪→无法选中→「下一步」永久置灰**→封面没设上→发表被「必须插入一张图片」拦 | 封面改**优先「从正文选择」**(`js_selectCoverFromContent`→`li.appmsg_content_img_item`→下一步→确认):正文图已快速上传 CDN(代理下也秒传),点它当封面下一步立即可点,绕开缩略图瓶颈。回退「从图片库上传指定封面」。**注意:健康环境也用正文首图当封面、非指定封面**(为稳定出文的取舍) |
| **简书 jianshu** | ✅ 修复+复验(清空/删坏图/识别弹窗均通过) | 代理 IP 被简书风控→服务端 `/upload_images/token.json` 返回**空 token**→七牛 400→插图留坏占位→点发布弹「有图片未上传成功」拦截整篇。另:复用旧草稿致正文累积 13005 字 | ①发文前 `_clear_editor` 清空防累积;②首张插图失败即认链路不可用、跳过余下(免逐张干等 40s);③`_remove_broken_images` 删坏占位→**纯文字长文照发**;④发布后弹「有图片未上传成功」→清坏图重发一次(安全网,真站未验) |
| **小红书 xiaohongshu** | ✅ 修复+复验(直连全链路通) | 发布页 **502「Host Not Found」= 代理连不上** creator.xiaohongshu.com,页面没加载(上轮相对坐标修复因此没机会跑到) | `open_editor` 导航**退避重试 4 次**(检 5xx/网关错误页),持续失败诚实报「代理不可用」;dry_run 校验对齐到真 `xhs-publish-btn` 组件 |
| **抖音 douyin**(图文) | ❌ 但链路全通(本轮无新包) | `create_v2` 返回 200+空 body = 字节**账号级风控软拦截** | **代码到顶**,需运维换干净独享代理 + 养号 |

**对抗复审结论(4 agent 并行)**:双发/成功误判风险均 false,11 项安全点确认;medium/low 收口项已全部应用并复验。
**已彻底修好的(前几轮)**:B站验证码(OCR 打包)、抖音登录卡死、简书标题框(bypass_csp)、抖音/微信图片上传。

## 一·B、发布记录管理(2026-06-29 新需求,Go+portal-web,已编译/构建通过待部署)
- **时间列**:`SelfMediaView.vue` 记录表加「时间」列(created_at 创建 + success 附 published_at 发布;`fmtTime` 用 `toLocaleString('zh-CN')` 正确转北京时区,非朴素 fmtShort 截 UTC)。`selfMedia.ts` 接口补 `published_at?`。
- **一键删除全部失败**:后端 `Service.DeleteAllFailed`+handler+`POST /selfmedia/records/delete-failed`(对称 `CancelPending`,只删 failed 终态,filter-aware);前端「停止全部排队中」旁加「删除全部失败」按钮。(手动多选批量删除 `batchDeleteRecords` 本就存在。)

---

## 二、本机 live 调试怎么跑(★最重要,别再说"跑不了 live")

本机 `geo_system\pybrowser\.venv` **已装** playwright==1.49.1 / patchright==1.50.0 / Pillow + chromium。
直接跑 `app.devtest` 驱动单平台发布器跑真站(默认 dry_run,停在真发前;封面/上传/填充全真跑)。

### 1) 从失败包提 cookie(每个平台一份)
用户把新失败包 zip 放在 **`E:\yxj_geo\debug文件`**(record id 通常 4299微信/4300简书/4302小红书/4303抖音)。
解压后每个包有 `cookies.json`(Playwright cookie 列表)+ `storage.json`。组装成 devtest 要的 CookieBundle JSON:

```python
# 把 bundle 的 cookies.json + storage.json 拼成 CookieBundle JSON(域名按平台填)
import json
ck=json.load(open(r'<解压目录>/cookies.json',encoding='utf-8'))
st=json.load(open(r'<解压目录>/storage.json',encoding='utf-8'))
cookies=[{'name':c['name'],'value':c['value'],'domain':c.get('domain',''),'path':c.get('path','/'),
          'secure':bool(c.get('secure')),'httpOnly':bool(c.get('httpOnly'))} for c in ck]
ls={};ss={}
for org,v in st.items():
    if '<平台域名关键词>' in org: ls.update(v.get('localStorage',{})); ss.update(v.get('sessionStorage',{}))
json.dump({'domain':'<平台域名>','cookies':cookies,'localStorage':ls,'sessionStorage':ss},
          open('X_ck.json','w',encoding='utf-8'),ensure_ascii=False)
```

### 2) 跑 devtest(dry_run,不真发)
```bash
cd /e/yxj_geo/geo_system/pybrowser
PYTHONUTF8=1 GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m app.devtest --platform weixin_mp \
  --cookies X_ck.json --article wx_article.json --account-id 81 --out dt-out --no-trace
```
- `--platform`: weixin_mp / jianshu / xiaohongshu / douyin(抖音图文加 `--category imagetext`)
- 默认 dry_run;真发要 `--real`(★会真发到账号,用户明确说**小红书等不要真发**,先别 --real)
- 产物 `dt-out/<平台>-<时间>/`:`run.log`(步骤+日志)、`logs.jsonl`、`NN-步骤.jpg`(每步截图)、`page.html`、`meta.json`、`network.jsonl`
- ⚠ dry_run **停在发布点击前**——所以小红书的"点击→发帖"、微信的"发表确认"在 dry_run **测不到**;封面/上传/填充能测
- 测试文章 `wx_article.json`:给 `cover_local_path` 指本机真实图(如 `E:\yxj_geo\logo.png`)+ 足够长 content

### 3) 专用 probe(逐步看弹窗/按钮,不真发)
- `tools/wx_cover_debug.py <ck.json> <封面图> <out>` — 微信封面流程逐步截图 + dump 弹窗 DOM(file input/按钮/封面是否设上)
- `tools/xhs_btn_debug.py <ck.json> <图> <out>` — 小红书发布键定位(只量坐标/截图,不点击)

### 4) 复原测试全绿(可选)
本机装了 playwright 后 `tests/test_drivers.py`(2)+`test_smoke`(1)会失败(它们断言"驱动缺失返 None"),**非回归**。
要绿:`.venv/Scripts/python.exe -m pip uninstall -y playwright patchright`。跑业务测试时 `--ignore` 这三个即可。

---

## 三、调试包系统(失败现场全留档)

线上发文失败时 `app/debugdump.py` 的 `FailureRecorder` 落盘到 `<storage根>/selfmedia_debug/<日期>/<包>/`,Go 侧
`publish_records.extra.debug_bundle_path` 记相对路径,超管**代入企业**(claims.Impersonator!=0)在门户失败卡片点
「下载调试包」zip 下载(`GET /api/v1/portal/selfmedia/records/:id/debug-bundle`,见 `handlers/selfmedia_debug.go`)。

**包内文件**:manifest.json(总览/网络失败概要)、error.txt(错误码+detail+traceback)、screenshot.png(+full)、
page.html、frames/、cookies.json、storage.json、console.log、network.json(请求/响应**含 API 请求体响应体**)、
pageerrors.log、**publisher.log**(★发布器动作轨迹:点击/坐标/封面阶段/它看到的API响应)、**timeline/**(★失败前
最近 16 帧截图,每 3.5s 一帧,看流程而非仅终态)。

排障套路:**page.html(DOM)+ network.json(API响应体)+ publisher.log(动作)+ timeline(流程) 四件套交叉验证**。
铁律:中途子流程失败被吞、page 在终态采集时,单看终态定位不到子步,要靠 publisher.log breadcrumb + timeline。

---

## 四、打包部署(改了 Python 必须重打 + 用户部署才生效)

```powershell
& 'E:\yxj_geo\geo_system\server\deploy.ps1' -SkipFrontend    # 前端已嵌入,跳过省时
```
- Windows 上靠 **Docker 起 `python:3.12-slim-bullseye`(老 glibc)** 打 Linux 冻结包(PyInstaller 不能跨平台)
- 构建末尾跑 `geo-pybrowser --selfcheck`(import+实例化 ddddocr/onnxruntime),**不过即 fail 整个构建**(防 B站 OCR 起不来)
- 产物 `E:\yxj_geo\geo_system\server\geo-system-release.tar.gz`(~338MB)→ 用户 scp 上服务器解压 + 重启 geo-server
- 长跑(Docker pip + PyInstaller ~10-15min),`run_in_background` + 看 `selfcheck result: PASS` 和产物路径

**坑(别踩)**:
- requirements.txt 已钉 `numpy==1.26.4`——**绝不让 numpy 2.x 进来**(PyInstaller 6.11.1 冻不动 numpy 2.x,
  ddddocr/onnxruntime 全挂)。spec 的 collect_all 含 ddddocr+onnxruntime。
- devtest 在 Windows 控制台打 emoji 会 GBK 崩——`_Tee.write` 已加 UnicodeEncodeError 兜底 + 跑时带 `PYTHONUTF8=1`。

---

## 五、本批改过的关键文件

Python(`pybrowser/app`):
- `debugdump.py`(新,失败调试包 + publisher.log 日志环 + timeline)、`imageutil.py`(新,上传前压缩)
- `api/publish.py`(接 recorder)、`config.py`(debug_* 开关)、`schemas.py`(PublishResult.debug_bundle)
- `pool/slot.py`(**bypass_csp=True**,根治简书类 nonce-CSP SPA)、`viewer/screencast.py`(任务泄漏修复)
- `publishers/`:`xiaohongshu.py`(红点质心+相对坐标 locator.click+关弹窗 _dismiss_overlays)、
  `douyin.py`(压缩+上传完成探针+空200诚实报错)、`weixin_mp.py`(封面 _cover_is_set 验证+重试+breadcrumb)、
  `jianshu.py`(加动作日志)、`bilibili.py`(OCR 失败原因透传)
- `devtest.py`(_Tee GBK 兜底)、`tools/wx_cover_debug.py` + `tools/xhs_btn_debug.py`(probe)
- `requirements.txt`(numpy 锁版)、`geo_pybrowser.spec`(收 onnxruntime)、`run.py`(--selfcheck)、`build-pybrowser.sh`(selfcheck 闸)

Go(`server/internal`):
- `infra/pybrowser/client.go`(PublishResultDTO/APIError 加 DebugBundle)、`domain/selfmedia/pypublisher.go`
  (debugBundleError 透传)、`domain/selfmedia/publish.go`(failRecord 落 extra.debug_bundle_path)、
  `app/handlers/selfmedia_debug.go`(新,super_admin 代入下载端点+防穿越+跳软链)、`app/handlers/selfmedia.go`
  (newRecordDTO 剥路径只给布尔位)、`app/app.go`(路由+DebugBundleRoot 接线)
- 测试:`client_contract_test.go`、`selfmedia/debug_bundle_test.go`、`handlers/selfmedia_debug_test.go`

---

## 六、新对话第一步该干啥(第4轮后)

1. **重打部署**:本轮改了 pybrowser(3 publisher)+ Go(records)+ portal-web 前端三处,**必须全量** `deploy.ps1`(不带
   `-SkipFrontend`,Docker 重建 pybrowser 冻结包 ~15min)→ 用户 scp 部署 → 重启 geo-server。
2. **部署后真站验证(本轮留的尾巴,务必真站验)**:
   - 微信:真发一篇含正文图的文章,确认封面用正文首图设上、发表过(本机 dry_run 已验封面设上,真发未验)。
   - 简书:用**仍被风控的代理**真发,确认「有图片未上传成功」弹窗出现时→清坏图重发→纯文字发成功;并去简书
     「文章管理」确认重发**没产生第二篇**(验证该弹窗是提交前拦截,把假设固化进注释)。关弹窗按钮文案("确定")真站确认。
   - 小红书:真发验证红点质心发布键点击命中(上轮因 502 没跑到,本轮直连 dry_run 校验已对齐 xhs-publish-btn)。
3. **根治插图/502 要换代理**:简书插图真正传上去、小红书不 502,需运维换**没被这些平台风控的干净代理 IP**(代码侧已做降级,但这是代理侧的事)。
4. **抖音**:别改代码(账号风控),换代理 + 养号。
5. 本机 live 调试已验证可用(失败包 cookie + `app.devtest` dry_run):微信/简书/小红书直连全部跑通。绝不盲改,有 live 就 live 验。
