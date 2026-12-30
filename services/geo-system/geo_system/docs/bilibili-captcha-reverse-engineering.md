# B站专栏发布验证码 —— JS 逆向实战手册

> 目标读者:想边做边学 JS 逆向的工程师。
> 配套代码:`internal/domain/platform/bilibili/explore_test.go` 的 `BILIBILI_PROBE_CAPTCHA` 探针。
> 现状:B站专栏「发布」会弹验证码,目前 publisher 检测到就归 `ErrCaptcha` 中止,真发只能交互式人工填码(`BILIBILI_INTERACTIVE_PUBLISH=1`)。本手册的目标是把这一步**自动化**,并把过程拆成可学习的逆向步骤。

---

## 0. 先纠正一个最常见的误解

**"JS 逆向" ≠ "破解验证码"。** 这两件事经常被混为一谈,但它们是两个独立的问题:

| 子问题 | 本质 | 解决手段 |
|---|---|---|
| **A. 看懂并复现"请求流程/签名"** | 工程/密码学 | JS 逆向(本手册的主线) |
| **B. 把验证码图变成答案(识别)** | 计算机视觉 / OCR | 模型 / 打码平台(**不是** JS 逆向能解决的) |

任何"过码"方案都 = A + B。纯靠 JS 逆向**永远过不了**一个需要"看图认字"的验证码——逆向最多帮你把答案**正确地提交上去**,但"答案是什么"得靠识别。

> 这条认知直接决定了我们的工期和选型,后面 §6 会展开。**绝大多数人卡死在 B(识别),而不是 A(逆向)。**

---

## 1. 逆向的通用方法论(可迁移到任何站点)

记住这五步,顺序不能乱:

```
侦察 → 仪表化 → 定位入口 → 看懂算法 → 复现/绕过
Recon  Instrument  Locate     Understand  Replicate
```

1. **侦察 Recon** — 打开 DevTools,触发目标行为,在 Network 面板看**哪些请求发出去了**。识别验证码厂商(请求域名、加载的 JS 文件、`window` 上的全局对象)。
2. **仪表化 Instrument** — 把整条流程的请求/响应(尤其 **POST 体**)完整抓下来。我们的 `BILIBILI_PROBE_CAPTCHA` 探针就是干这个的(见 §3)。
3. **定位入口 Locate** — 找到"生成关键参数(签名/答案)的那行 JS"。三大法宝:
   - **XHR/fetch 断点**:DevTools → Sources → XHR/fetch Breakpoints → 填提交接口的 URL 关键字。请求一发就断住,看**调用栈**往上爬,就能找到组装参数的地方。
   - **全局搜索**:`Cmd/Ctrl+Shift+F` 搜参数名(如 `w_rid`、`validate`、`seccode`、`token`、`csrf`),直接跳到赋值处。
   - **Hook 大法**:在最前面注入脚本劫持 `XMLHttpRequest.prototype.send` / `fetch` / `JSON.stringify` / `btoa` / `encodeURIComponent`,敏感数据流过时 `console.trace()` 或 `debugger`。
4. **看懂算法 Understand** — 到了关键代码就读它。混淆代码先点 `{}` 美化;用断点 watch 变量真实值;在 Console 直接调函数验证。
5. **复现/绕过 Replicate** — 两条路,**选错路会浪费几周**:
   - **算法还原**:把签名算法用 Go/Python 重写。运行最快,但混淆一更新就废,维护成本高。
   - **挂真浏览器(我们的情况)**:已经有 rod 驱动的真浏览器了,**让页面自己的 JS 去签名/提交**,我们只负责"填对答案 + 点确定"。**这条路绕开了整个签名逆向**,是本项目的最优解(见 §5)。

---

## 2. 这个目标到底是什么?(动手前必须实证)

逆向铁律:**绝不基于假设动手。** 现有材料里有两处互相矛盾的记录:

- 迁移 `0029` 的注释写 `captcha 类型:geetest` —— 这是项目早期**没实测的猜测**(旧 Python 的 publish 压根没实现,captcha 检测是从别处抄的模板)。
- `docs/platform-publisher-rules.md` 是 **2026-06-07 真站实测后**写的,记录为:**字符图片验证码(扭曲字符图,看图填字,不是滑块、不是点选)**。

**以实测为准 → 工作假设:传统扭曲字符验证码。** 但"工作假设"必须用 §3 的探针在真站再确认一次,因为类型直接决定打法:

| 真实类型 | A(流程/签名)难度 | B(识别)难度 | 推荐打法 |
|---|---|---|---|
| **扭曲字符码(填字)** | 低(看图→填 input→页面自己提交) | 中(`ddddocr` 多数能过) | 挂浏览器 + OCR,本项目首选 |
| 极验/点选/滑块 | **极高**(`w` 参数 = RSA+AES+重混淆,且频繁换版) | 高(需目标检测+顺序识别模型) | 打码平台,**别自己还原** |

---

## 3. 抓包探针 `BILIBILI_PROBE_CAPTCHA` 怎么用

这是逆向的"仪器"。它会进编辑器→填稿→**开 CDP 全程网络抓包**→点「发布」触发验证码,然后 dump:

- 全程网络请求(URL / 方法 / 状态 / **POST 体** / 关键请求的响应体)
- 验证码弹窗 `outerHTML`、`input` 框、页内 `iframe`
- 验证码相关**全局对象**(`initGeetest`/`Geetest`/`gt`…)和**已加载资源 URL**(判类型)
- 把弹窗里的验证码图(`data:base64` / `canvas`)解码存盘 → `%TEMP%\bili_captcha_img.png`
- 整页截图 → `%TEMP%\bili_captcha.png`

运行(PowerShell,需先有 cookie):

```powershell
$env:BILIBILI_EXPLORE="1"
$env:BILIBILI_PROBE_CAPTCHA="1"
$env:BILIBILI_COOKIE="$env:TEMP\bilibili-cookie.json"   # SESSDATA/bili_jct/DedeUserID
go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliExplore ./internal/domain/platform/bilibili/ -timeout 240s
```

- **默认只触发不求解**(不会真发),足够看清验证码长相 + 取图请求。
- 想连"**提交答案**"那条请求一起抓(逆向提交流程的关键),加 `$env:BILIBILI_CAPTCHA_INTERACTIVE="1"`,你手动解一次码点确定(⚠ **会真发一篇**),探针把提交请求的 POST 体也记进网络日志。

没 cookie?先交互式登录存一份:
```powershell
$env:BILIBILI_LOGIN="1"
go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliSmoke_InteractiveLogin ./internal/domain/platform/bilibili/ -timeout 400s
# 登录成功后 cookie 存到 %TEMP%\bilibili-cookie.json
```

---

## 4. 抓到数据后怎么读(逆向的核心判断)

按探针输出依次回答四个问题:

1. **它是什么?** 看「验证码全局对象」「已加载资源」。出现 `initGeetest`/`geetest.com` → 极验(走 §6 打码);只有 B站自家域名 + 一张字符图 → 自研字符码(走 §5)。
2. **图从哪来?** 看「验证码图」存盘结果 + 网络日志里 `mime=image/*` 那条。是 `data:base64`(已存盘)还是一个带 token 的 URL?URL 里的 token 通常要和"提交"时带上的对应。
3. **答案提交到哪?** 看网络日志里**带 POST 体**的请求。POST 体里哪个字段是验证码答案?哪个是会话 token/challenge?
4. **有没有客户端签名?** B站很多接口带 **wbi 签名**(`w_rid` + `wts`,由 `img_key`/`sub_key` 计算)或 `csrf`(= cookie 里的 `bili_jct`)。POST 体里出现这些 → 走 §1 第 3 步定位它们的生成处。**但如果走 §5 挂浏览器方案,签名页面自己算,这步可跳过。**

---

## 5. 首选方案:挂浏览器 + OCR(针对字符码)

既然我们用 rod 驱动真浏览器,**就别去逆向签名**。验证码退化成一个纯粹的"识别 + 填表"问题:

```
检测到验证码弹窗
  → 截图/取弹窗里的验证码 <img>(DOM,零逆向)
  → 送识别(OCR)得到字符串            ← 唯一的技术核心(问题 B)
  → 原生 value setter 填进 input + 派发 input 事件
  → 点「确定」(页面自己的 JS 负责签名+提交,我们不碰)
  → 轮询:成功跳转? 还是"验证码错误"重出一张图?
  → 错了就重试(换图 → 重新 OCR),最多 N 次
  → N 次全败 → 回落交互式人工(保留现有 BILIBILI_INTERACTIVE_PUBLISH 兜底)
```

**识别(问题 B)选型:**

| 方案 | 成本 | 准确率 | 适用 |
|---|---|---|---|
| **ddddocr**(开源,本地,Python) | 免费 | 扭曲字符/数字字母多数 80–95% | **首选**,起一个 Python sidecar 或子进程 |
| 打码平台(图鉴/云码/YesCaptcha) | 按次付费(¥0.01~) | 高,且能接极验 | 字符码兜底 / 真是极验时的唯一现实选择 |

**为什么重试就够用:** 单次 85% 正确率,4 次重试后成功率 = 1−0.15⁴ ≈ **99.95%**。验证码本来就允许重试,这是最省事的工程化手段。

> 真要做"纯 API 发布(不挂浏览器)"才需要逆向 wbi/`w_rid` 签名——那是另一个项目,且失去浏览器指纹后风控更严。当前发布是浏览器自动化,**没必要**。

---

## 6. 如果实证发现是极验(Plan B)

那 §1 第 5 步的"算法还原"路**直接放弃**——极验的 `w` 参数是 RSA 加密随机 AES key + AES-CBC 加密行为轨迹/答案,JS 重度混淆且频繁换版,自研还原是个无底洞且要常年维护。现实做法只有两个:

1. **打码平台**:把 `gt`/`challenge`(或截图)发给平台 API,拿回 `validate`/`seccode` 直接填。平台已经替你做完了 A+B。
2. **行为伪装碰运气**:把自动化的鼠标轨迹/指纹做得足够像人,有时极验直接放行(no-captcha)。对"发布"这种高风险操作不可靠。

无论哪种,**保留交互式人工兜底**。

---

## 7. 维护现实

验证码是攻防军备竞赛:平台随时改图、改接口、换厂商。任何自动过码方案都会周期性失效。因此:

- **交互式人工兜底永远保留**(就是现在的 `BILIBILI_INTERACTIVE_PUBLISH` 路径,别删)。
- 自动失败 N 次 → 自动降级到人工 → 告警,而不是硬失败。
- 把"识别后端""重试次数""选择器"做成配置,改版时不用动主流程代码。

---

## 8. 落地结论(2026-06-10 已实装)

真站抓包 + 真发证明的最终结论:

- **类型**:B站自研 gaia 字符验证码 `.bili-img-verify`(扭曲小写字母+数字,看图填字),**不是极验**(极验 SDK 也加载,gaia 按风险择一下发)。
- **流程**:`create/opus → code:-352(风控)+v_voucher → gaia-vgate/v2/register(token) → v1/img(图) → validate(答案) → 重提交 create/opus 发布`。`w_rid`/`wts`=wbi 签名、`dm_*`=指纹,**驱动浏览器全程无需还原**(页面自签)。
- **识别**:`ddddocr` 的 `common_old.onnx`(默认模型,13MB,**非** beta 的 common.onnx——后者输出元数据有 bug)。
- **真发证明**:OCR→回填→点 `a.confirm`→弹窗消失→真发成功,**attempt 1 一次过**(OCR `su4mt`)。

实装(纯 Go,无 Python):

- **OCR 引擎** `internal/domain/platform/captchaocr`(`//go:build cgo`):`onnxruntime_go` 加载 **go:embed 的 common_old.onnx** + 复刻预处理(灰度/resize H=64/`/255`)+ CTC 贪心解码 + go:embed charset。`TestOCRVerify` 核验 Go 输出 == Python ddddocr(`su4mt`/`b4qyn`)。复用 embedder 的 onnxruntime 共享库(installer 下载的),无新部署项;模型随二进制走。
- **接口** `platform.Deps.Captcha`(`CaptchaSolver`,可选;nil 则回落 `ErrCaptcha` 人工)。
- **publisher** `clickPublishAndExtract`:检测 `.bili-img-verify` → `solveCharCaptcha`(OCR 回填 `input.code-input` + 点 `a.confirm` + 失败点 `span.img-reset`「换一张」重试 ≤6 次)→ 全失败回落 `ErrCaptcha`。其它形态(滑块/极验)仍绝不模拟、直接人工。

## 9. 最后接线(随"浏览器 publisher 上线派发"统一步骤做)

浏览器 publisher 当前 init 自注册但 app 未 import(playbook §6 统一上线步骤)。届时构造 OCR 引擎一次、注入 Deps:

```go
eng, err := captchaocr.New(installer.Status().RuntimePath) // onnxruntime .so/.dll 路径
// eng 复用(模型加载贵),别每篇 new;失败/nil 则不传 → 自动回落人工
deps := platform.Deps{Browser: bm, Captcha: eng}
```

须 **CGO_ENABLED=1** 编译(geo-server 恒 CGO;同 embedder)。onnxruntime 库未就绪时 `New` 失败 → 不注入 → 优雅回落人工。

## 10. 维护

验证码是军备竞赛:gaia 可能改图/换极验。命门:
- **保留人工兜底**(`BILIBILI_INTERACTIVE_PUBLISH`)永不删;自动失败 N 次→人工+告警。
- gaia 改下发极验时,字符码分支失效→回落人工(不会误发),按 §6 上打码平台。
- 重抓样本/重导 charset:跑 `BILIBILI_PROBE_CAPTCHA` 存图,Python `ddddocr.DdddOcr().get_charset()` 重导(idx0=blank)。
- ddddocr 升级换默认模型时,重核 `TestOCRVerify`。
