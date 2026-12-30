# 多平台发布规则编写指南

> 本文档教你怎么手写一条 `platform_publish_rules` 记录,接入一个新平台。
> 全程**不需要改代码**——把规则 JSON 灌进数据库即可生效。

---

## 目录
1. [总览](#一总览)
2. [两种规则类型](#二两种规则类型)
3. [API 规则字段表](#三api-规则字段表publish_kindapi)
4. [浏览器规则字段表](#四浏览器规则字段表publish_kindbrowser)
5. [browser_steps DSL 全表](#五browser_steps-dsl-全表)
6. [占位符表](#六占位符表)
7. [health_check 配置](#七health_check-配置)
8. [extract_url 配置](#八extract_url-配置)
9. [账号 ExtraConfig](#九账号-extraconfig平台特有参数)
10. [完整示例:百家号(浏览器)](#十完整示例百家号浏览器)
11. [完整示例:某第三方 API](#十一完整示例某第三方-api)
12. [调试方法](#十二调试方法)
13. [错误码](#十三错误码)
14. [常见陷阱](#十四常见陷阱)

---

## 一、总览

每条记录 = 一个平台 = 一份"发布规则"。所有规则字段都在 `platform_publish_rules` 表里:

```sql
SELECT * FROM platform_publish_rules WHERE platform_code = 'baijiahao';
```

平台规则**与代码完全解耦**:平台改版了 → 改 JSON 字段重新入库 → scheduler/publisher 立即生效,不需要重启服务。

---

## 二、两种规则类型

`publish_kind` 字段决定走哪种 driver:

| publish_kind | driver 包 | 适用场景 |
|---|---|---|
| `browser` | `domain/platform/browserpub` | 平台无开放 API,需要扫码登录 + 编辑器投稿(百家号 / 知乎 / 头条号等) |
| `api` | `domain/platform/apipub` | 平台有官方/第三方发布 API(直接 POST JSON) |

**关键差异**:

| | `browser` | `api` |
|---|---|---|
| 企业能否自加账号 | **可以**(看 `allow_user_account`) | **不可以**,只允许超管在"平台账号池"配 |
| 默认审核流程 | 企业自有账号免审,公共池账号 → admin 审 | **所有发布**默认 → admin 审 |
| 自动任务豁免 | ✅ 若发布关联了 approved 的自动任务,免审 | ✅ 同 |
| 用代理池 | ✅ 同平台不同账号不复用 IP | ✅ 同 |

---

## 三、API 规则字段表(publish_kind=api)

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `platform_code` | varchar(40) | ✓ | 平台内部唯一标识,如 `xpub_api`、`duomi_pub` |
| `platform_name` | varchar(120) | ✓ | 中文展示名 |
| `publish_kind` | varchar(20) | ✓ | 固定 `api` |
| `api_endpoint` | varchar(500) | ✓ | 发布接口完整 URL |
| `api_method` | varchar(10) | | 默认 `POST` |
| `api_auth` | JSON | | 鉴权 + 超时配置,见下 |
| `api_async` | tinyint | | `0`=同步;`1`=异步(POST 拿 task_id 后轮询) |
| `api_fetch_url` | varchar(500) | 异步必填 | 轮询任务结果的 URL 模板,用 `{id}` 占位 task_id |
| `allow_user_account` | tinyint | | API 平台**永远** `0`(企业不能自加账号) |
| `enabled` | tinyint | | `1`=启用 `0`=停用 |

### api_auth 字段说明

```json
{
  "header": "Authorization",
  "value": "Bearer abcdef1234",
  "extra_headers": {
    "X-Custom-Header": "foo"
  },
  "request_timeout_sec": 30,
  "poll_timeout_sec": 180,
  "poll_interval_ms": 2000
}
```

| 子字段 | 默认 | 说明 |
|---|---|---|
| `header` / `value` | — | 鉴权 header 名和值(直接拼整段 `Bearer xxx`) |
| `extra_headers` | — | 额外 header,如 `Origin`、`Referer` |
| `request_timeout_sec` | `30` | 单次 HTTP 请求超时 |
| `poll_timeout_sec` | `180` | 异步任务总轮询超时 |
| `poll_interval_ms` | `2000` | 每次轮询间隔 |

### 请求体格式

`apipub` 会按下面的 JSON 固定结构 POST:

```json
{
  "title": "...",       "content": "...",       "summary": "...",
  "cover": "...",       "keywords": ["...","..."],
  "account_name": "...","login_name": "...",
  "category_id": "...", "tag": "..."
}
```

`account.extra_config` 里的所有 KV **会被平铺到顶层**——这就是给"平台特有参数"留的口子。

### 响应字段(同步)

`apipub` 会从响应里依次尝试取主图 URL:

```
data.url  >  url  >  output.url  >  result.url  >  data.images.0.url
```

post_id 字段顺序:

```
data.id  >  id  >  post_id  >  platform_post_id
```

### 响应字段(异步)

第一次 POST 后取 `id` 或 `data.id` 作为 task_id,然后 `GET {api_fetch_url 替换 {id}}` 轮询,
直到 `state`(或 `status`)字段命中 `succeeded` / `success` / `done` / `finished`,
再按同步规则取 URL。

---

## 四、浏览器规则字段表(publish_kind=browser)

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `platform_code` | varchar(40) | ✓ | 平台标识 |
| `platform_name` | varchar(120) | ✓ | 展示名 |
| `publish_kind` | varchar(20) | ✓ | 固定 `browser` |
| `browser_steps` | JSON | ✓ | 发布流程 DSL 步骤数组 |
| `health_check` | JSON | | 账号活性检测规则 |
| `extract_url` | JSON | | step 没抓到 URL 时的兜底规则 |
| `allow_user_account` | tinyint | | `1`=企业可自加账号,`0`=只允许公共池 |
| `enabled` | tinyint | | 启用/停用 |

---

## 五、browser_steps DSL 全表

`browser_steps` 是一个 JSON 数组,每个元素是一个 step 对象,**按顺序执行**。

### 5.1 步骤通用属性

```json
{ "action": "...",  "selector": "...",  "value": "...", "timeout_sec": 15 }
```

| 属性 | 说明 |
|---|---|
| `action` | 必填,见下表 |
| `selector` | 元素选择器;默认 CSS,可改 `selector_kind` 切换 XPath / 文本匹配 |
| `selector_kind` | `css`(默认) / `xpath` / `text` / `regex`,见 5.1.1 |
| `match_text` | `selector_kind=text/regex` 时的文本(或 JS 正则字面),**可含占位符**;留空则把 `selector` 当文本/正则 |
| `value` | 各 action 的参数值;**可含占位符** |
| `url` | 各 action 的 URL 参数;可含占位符 |
| `path` | 文件路径;可含占位符 |
| `attr` | 取属性时用 |
| `timeout_sec` | 仅 `wait` 用,默认 15 |

#### 5.1.1 `selector_kind` 切换器

| kind | 行为 | 等价 Playwright 写法 |
|---|---|---|
| `css` / 留空 | `page.Element(selector)` | `page.locator("button.publish-btn")` |
| `xpath` | `page.ElementX(selector)`(selector 写 XPath) | `page.locator("xpath=//button[contains(text(),'发布')]")` |
| `text` / `regex` | `page.ElementR(selector, match_text)`,在 `selector` 范围内挑文本匹配 `match_text` 的元素;`match_text` 当作 JS 正则字面(中文按钮文案大多无需转义) | `page.locator("button:has-text(\"发布\")")` / `page.get_by_text("发布")` |

**典型用例**:

```json
// 1) 在所有 button 里找文本含"发布博客"的那个,点
{ "action": "click", "selector": "button", "selector_kind": "text", "match_text": "发布博客" }

// 2) 等 XPath 节点出现
{ "action": "wait", "selector": "//div[@class='editor']//textarea", "selector_kind": "xpath" }

// 3) selector 留空,直接全页面找包含"刚刚 · 草稿"文本的任何元素
{ "action": "wait", "selector_kind": "text", "match_text": "刚刚 · 草稿" }

// 4) 兜底:任意 JS 还是可以走 eval(参考 5.2)
{ "action": "eval", "script": "document.querySelector('button.btn-publish').click()" }
```

注意:`go-rod ElementR` 第二参数是 JS 正则字面内容(不含两端 `/.../`),所以 `match_text="^发布$"` 表示精确匹配,`match_text="发布|确认"` 表示二选一。中文按钮文案没有正则元字符时直接写文本即可。

### 5.2 action 全表

| action | 必填属性 | 行为 | 失败错误码 |
|---|---|---|---|
| `goto` | `url` | 跳转(支持 `{{...}}` 占位符) | `ErrPlatformDown` |
| `set_cookies` | — | 显式注入 account.Cookies(其实 Publish 入口已自动注入,这步可省) | `ErrLoginRequired` |
| `wait` | `selector` | 等元素可见,默认 15s。可选 `best_effort`(默认 false,true=超时不报错继续) | `ErrPlatformDown` |
| `wait_text_any` | `match_texts`(数组) | 在 `selector`(默认 `*`)范围内等任意一个文本出现;支持 `timeout_sec`(默认 15)、`best_effort`(默认 false,true=超时不报错继续后续步骤)。用途:平台 UI 文案漂移时不被单一 `match_text` 卡死 | `ErrPlatformDown` |
| `wait_ms` | `value` | 死等 N 毫秒(尽量少用,优先 `wait`) | — |
| `press_key` | `key` | 按一个键(rod 真键盘,`isTrusted=true`)。`key` 支持 `Enter`/`Tab`/`Backspace`/`Escape`/`Space`/`Arrow{Up,Down,Left,Right}`(大小写不敏感)。可选 `selector`(先 focus 该元素)、`repeat`(重复次数,默认 1)。用途:React/Vue 受控组件 / Draft.js / Quill 严校验 `isTrusted`,DSL 的 `eval` dispatch 假事件会被忽略 — CSDN 标签提交、富文本段落 Enter 都吃这套 | `ErrUnknown` |
| `fill` | `selector`, `value` | 输入文本(模拟按键)。可选 `best_effort`(默认 false,true=selector 找不到/输入失败时跳过) | `ErrUnknown` |
| `set_value` | `selector`, `value` | 直接 `.value=` 并 dispatch input/change(适合 React/Vue 受控组件) | `ErrUnknown` |
| `click` | `selector` | 点元素。可选 `best_effort`(默认 false,true=元素找不到或 click 失败时跳过)。用途:二次确认 modal、封面 modal 等「有则点,无则跳过」环节 | `ErrUnknown` |
| `select` | `selector`, `value` | `<select>` 按 option text 选;`value` 是 option 显示文本 | `ErrUnknown` |
| `upload_image` | `selector`, `path` | 给 `<input type=file>` 喂本地文件。可选 `best_effort`(默认 false,true=`path` 为空或文件不存在时跳过 — 用于"封面可选"的平台,例:文章 `CoverURL` 空时 `{{image.cover.path}}` 替换为空串,标 best_effort 后跳过封面模块,DSL 继续往下走) | `ErrUnknown` |
| `upload_image_into_editor` | `toolbar_btn_svg_prefix` | 富文本编辑器(ProseMirror 等)正文图片专用:focus 编辑器 → 按 SVG path d 起首找工具栏图片按钮 → 点击 → modal `<input type=file>` set → 轮询 modal `img.src` 拿图床 CDN URL → 点确定让编辑器 commit `<img>`。可选:`editor_selector`(默认 `.ProseMirror`)、`toolbar_btn_container`(默认 `.syl-toolbar-button`)、`file_input_selector`、`modal_img_selector`、`cdn_hosts`(数组,空时不校验 host)、`confirm_btn_selector`、`image_paths`(数组,空时自动从 `{{image.N.path}}` 收集)、`skip_cover`(默认 true,跳过 image.0 避免封面重复插正文)、`per_image_timeout_sec`(默认 30)、`best_effort`(默认 true,单张失败不阻断整次发布) | `ErrUnknown` |
| `eval` | `script` | 在 page 里跑任意 JS(逃生口);**script 里的 `{{var}}` 占位符会被 JSON 安全替换**(strconv.Quote 包成合法 JS 字符串字面量),DSL 作者把 `{{title}}` 直接当 JS 值嵌进去即可,不必担心标题含双引号 / 反斜杠 / 换行把脚本搞炸。**IIFE 自动剥壳**:rod page.Eval 会把脚本包成 `function(){return (JS).apply(this, arguments)}`,若 JS 是 IIFE `(function(){...})()`(JS)求值为 IIFE 返回值(`undefined`/字符串/布尔),没有 `.apply` 方法会抛 TypeError。引擎自动检测 `)()` 结尾的 IIFE 剥成裸函数表达式,旧 IIFE 脚本和新写的裸函数表达式都能跑 | `ErrUnknown` |
| `screenshot` | `path`(可选) | 把当前页存成 png(调试用) | — |
| `extract_url` | `selector`, `attr` | 取节点属性作为最终发布 URL | `ErrUnknown` |
| `extract_url_from_page` | — | 直接读 `window.location.href`(发布后跳详情页的场景) | — |
| `extract_url_eval` | `script` | 跑 JS 计算最终 URL,返回非空字符串。脚本同 `eval` 自动剥 IIFE,所以裸函数表达式或 `(function(){...})()` 都行。例:`function(){var m=location.href.match(/article_id=(\d+)/);return m?'https://baijiahao.baidu.com/s?id='+m[1]:'';}`。`{{title}}` 等占位符走 `substituteJS`(strconv.Quote 包成合法 JS 字符串字面量) | `ErrUnknown` |
| `wait_for_url` | `contains` | 等 `page.URL()` 包含子串。可选:`timeout_sec`(默认 15)、`best_effort`(默认 false)。用途:存草稿后 URL 加 `?article_id=`、发布后跳 `/p/<id>` 等以 URL 变化判定的场景 | `ErrPlatformDown` |

---

## 六、占位符表

所有 `url` / `value` / `path` / `script` 字段里的 `{{...}}` 都会替换:

| 占位符 | 取值 |
|---|---|
| `{{title}}` | 文章标题 |
| `{{content}}` | 正文(平台需要的最终格式) |
| `{{content_no_images}}` | `{{content}}` 同源,但 markdown `![alt](url)` 与 html `<img>` 字面 syntax 被剥光。配合 `upload_image_into_editor` 用:富文本编辑器(ProseMirror 等)不解析 markdown,fill `{{content}}` 会把图片语法当字面文本敲进正文,改 fill `{{content_no_images}}` 后再点工具栏上传 |
| `{{summary}}` | 摘要 |
| `{{cover}}` | 封面图 URL |
| `{{keywords}}` | 关键词,逗号分隔 |
| `{{account.name}}` | 账号名 |
| `{{account.login}}` | 登录名 |
| `{{extra.xxx}}` | `account.extra_config[xxx]`,典型如 `category_id` / `tag` / `privacy` |
| `{{image.N.path}}` | 第 N 张图片下载到的**本地路径**(N 从 0 起) |
| `{{image.N.url}}` | 第 N 张图片的原始 URL |
| `{{image.cover.path}}` | = `{{image.0.path}}`,可读性更好 |
| `{{image.cover.url}}` | = `{{image.0.url}}` |

**注**:发布器在执行 steps 之前,会扫描 `article.Content`+`CoverURL` 里所有 `http(s)://...png/jpg/...` 图片,**统一下载到一次性 tmp 目录**;tmp 在 step 结束后自动清理。

### 6.1 未匹配占位符的兜底行为

如果 DSL 写了 `{{extra.tags}}` 但当前账号 `extra_config` 里没有 `tags` 键,引擎会兜底:

- **常规字段(url / value / path / selector / match_text)**:残留占位符整段替换为空字符串。例如 `<input value={{extra.tags}}>` → `<input value=>`,典型表现是"该字段就没填"而不是字面字符串 `{{extra.tags}}` 被灌到平台。
- **eval action 的 script**:残留占位符替换为合法 JS 字面量 `""`。例如 `vm.tags = {{extra.tags}}` → `vm.tags = ""`,避免裸赋值导致语法错。

兜底是**静默**的:不会报错,也不会写日志。这是 DSL 设计的 trade-off — 让"漏配 extra"在多平台批量发布时不会一棵树倒下整片林。如果运营希望"漏配即拒发",可以在 step 前加 `{"action":"eval","script":"if (!{{extra.tags}}) throw new Error('tags required')"}` 的硬断言。

---

## 七、health_check 配置

最小配置(纯 CSS):

```json
{
  "url": "https://baijiahao.baidu.com/builder/rc/home",
  "success_selector": ".user-avatar",
  "expired_selector": ".relogin-btn",
  "banned_selector":  ".banned-tip",
  "login_url": "https://baijiahao.baidu.com/builder/rc/login"
}
```

每对 `*_selector` 都可选地配 `*_selector_kind` + `*_match_text`,语义与 5.1.1 一致:

```json
{
  "url": "https://i.cnblogs.com/",
  "success_selector": "a",
  "success_selector_kind": "text",
  "success_match_text": "退出",
  "expired_selector": "//form[@action='/signin']",
  "expired_selector_kind": "xpath"
}
```

| 字段 | 说明 |
|---|---|
| `url` | 检测时打开的页面;**支持 `{{extra.xxx}}` 占位符**(如 sxz 的 `https://{{extra.user_subdomain}}.shangyexinzhi.com/admin/#/`)|
| `success_selector` / `success_selector_kind` / `success_match_text` | 出现这个 → `healthy`(已登录) |
| `expired_selector` / `expired_selector_kind` / `expired_match_text` | 出现这个 → `expired`(需重新登录) |
| `banned_selector` / `banned_selector_kind` / `banned_match_text` | 出现这个 → `banned`(被封号),优先级最高 |
| `login_url` | `Login()` 流程跳转的页面(扫码登录用) |

判定顺序:`banned` > `expired` > `success`。

---

## 八、extract_url 配置

`browser_steps` 走完后**没有任何 step 设置了 URL**时,用这里的规则兜底抓取:

```json
{
  "selector": ".pub-success a",
  "attr": "href",
  "wait_sec": 10
}
```

同样支持 `selector_kind` + `match_text`:

```json
{
  "selector": "a",
  "selector_kind": "text",
  "match_text": "查看文章",
  "attr": "href",
  "wait_sec": 15
}
```

---

## 九、账号 ExtraConfig(平台特有参数)

`platform_accounts.extra_config` JSON 存放该账号在该平台的特有参数,例如:

```json
{
  "category_id": "12",
  "category_name": "科技",
  "tags": "AI,数字化",
  "privacy": "public",
  "allow_comment": "true"
}
```

在 `browser_steps` 里通过 `{{extra.category_id}}` 引用;在 `api` 模式下会自动平铺到请求 body 顶层。

**好处**:同一个平台 N 个企业账号,每个账号可以填自己常用的分类/标签,**而不需要改规则**。

---

## 十、完整示例:百家号(浏览器)

```sql
INSERT INTO platform_publish_rules (
  platform_code, platform_name, publish_kind,
  browser_steps, health_check, extract_url,
  allow_user_account, enabled
) VALUES (
  'baijiahao',
  '百家号',
  'browser',
  JSON_ARRAY(
    JSON_OBJECT('action','goto', 'url','https://baijiahao.baidu.com/builder/rc/edit?type=news'),
    JSON_OBJECT('action','wait', 'selector','.edit-title-input', 'timeout_sec',15),
    JSON_OBJECT('action','fill', 'selector','.edit-title-input', 'value','{{title}}'),
    JSON_OBJECT('action','upload_image', 'selector','input.cover-upload[type=file]', 'path','{{image.cover.path}}'),
    JSON_OBJECT('action','wait', 'selector','.cover-preview img', 'timeout_sec',30),
    JSON_OBJECT('action','set_value', 'selector','.edit-body[contenteditable=true]', 'value','{{content}}'),
    JSON_OBJECT('action','select', 'selector','.category-select', 'value','{{extra.category_name}}'),
    JSON_OBJECT('action','fill', 'selector','.tag-input', 'value','{{extra.tags}}'),
    JSON_OBJECT('action','click', 'selector','.btn-publish'),
    JSON_OBJECT('action','wait', 'selector','.publish-success-modal', 'timeout_sec',45),
    JSON_OBJECT('action','extract_url', 'selector','.publish-success-modal a.view-article', 'attr','href')
  ),
  JSON_OBJECT(
    'url','https://baijiahao.baidu.com/builder/rc/home',
    'success_selector','.user-avatar',
    'expired_selector','.relogin-btn',
    'banned_selector','.banned-tip',
    'login_url','https://baijiahao.baidu.com/builder/rc/login'
  ),
  JSON_OBJECT('selector','.publish-success a','attr','href','wait_sec',15),
  1,  -- allow_user_account: 企业可自加百家号账号
  1
);
```

每个账号在企业端配 `extra_config`:

```json
{ "category_name": "科技", "tags": "AI,自动化,工业互联网" }
```

---

## 十一、完整示例:某第三方 API

```sql
INSERT INTO platform_publish_rules (
  platform_code, platform_name, publish_kind,
  api_endpoint, api_method, api_auth, api_async, api_fetch_url,
  allow_user_account, enabled
) VALUES (
  'xpub_async',
  '某 X 发布平台',
  'api',
  'https://api.xpub.com/v1/articles',
  'POST',
  JSON_OBJECT(
    'header','Authorization',
    'value','Bearer secret_token_xxx',
    'request_timeout_sec',30,
    'poll_timeout_sec',300,
    'poll_interval_ms',3000
  ),
  1,
  'https://api.xpub.com/v1/articles/{id}',
  0,  -- API 平台,企业不能自加账号
  1
);
```

平台公共账号在"平台账号池"配:

```json
{ "channel_id": "xxx", "category": "tech", "lang": "zh-CN" }
```

`apipub` 会自动拼出 POST body:

```json
{
  "title": "...", "content": "...", "summary": "...",
  "cover": "...", "keywords": [...],
  "account_name": "...", "login_name": "...",
  "channel_id": "xxx", "category": "tech", "lang": "zh-CN"
}
```

---

## 十二、调试方法

### 12.1 看流程出错在哪一步

发布失败时 `publish_records.error_code` + `error_message` 形如:

```
content_rejected: step #5 "click": context deadline exceeded
```

说明第 5 步(从 0 起)失败,通常是 selector 写错或元素没出现。

### 12.2 跑有头浏览器看一眼

把 `geo-server` 启动时 `browser.Options.Headless` 设为 `false`,
启动后在桌面上看 chromium 真实跑了什么。

### 12.3 加 `screenshot` step

在怀疑的步骤前后插一个:

```json
{ "action": "screenshot", "path": "/tmp/geo-debug-1.png" }
```

跑完去看截图,看页面状态。

### 12.4 用浏览器开发者工具拿 selector

打开平台编辑器 → F12 → Elements → 选中目标元素 → 右键 Copy → Copy selector。
**不要直接用 Copy selector 的全路径**(通常太脆,如 `div:nth-child(3) > ...`)。挑一个有 class 或 data 属性的祖先做语义化选择器。

---

## 十三、错误码

publisher 内部错误**必须**包装成下列之一,`publish.Service` 据此决定:

| 错误码 | 含义 | Service 反应 |
|---|---|---|
| `ErrLoginRequired` | 登录态失效 | 把 account 标 `expired`,后续触发重登 |
| `ErrCaptcha` | 触发验证码 | 短暂退避后通知运维 |
| `ErrRateLimit` | 触发限流 | 退避重试 |
| `ErrContentRejected` | 内容被平台拒绝 | **不重试**,直接 failed |
| `ErrAccountBanned` | 账号被封 | 标 `banned`,不再尝试 |
| `ErrPlatformDown` | 平台 5xx / 网络问题 | 退避重试 |
| `ErrUnsupported` | 配置错(未注册 / kind 错) | 直接 failed |
| `ErrUnknown` | 兜底 | 重试一次 |

---

## 十四、常见陷阱

1. **占位符大小写敏感**:`{{Title}}` 不会被替换,必须 `{{title}}`。
2. **`fill` 在 React 受控组件上失效**:React 用了自定义 setter,直接 input.value=v 是无效的——这种用 `set_value`。
3. **CDN 图片 403**:平台编辑器拿不到你的图,改用 `upload_image` 让浏览器**当本地文件**喂进去,而不是直接把外链 URL 写到 `content` 里。
4. **代理 IP**:每次 publish 都会自动从 `proxy_pool` 分配一个 IP,**同账号一旦分到的 healthy IP 不会换**——这是设计如此(尽量不换 IP 避免触发风控)。
5. **指纹隔离**:**每个账号自动派生稳定指纹**(UA / 视口 / 时区 / WebGL 等),不需要在 rule 里手动配。同账号永远拿到同一组指纹,跨账号必然不同。
6. **`fill` 长 content 卡顿**:复制粘贴 N 千字进编辑器有时会很慢,优先用 `set_value`。
7. **同账号并发**:scheduler 自带 `SkipIfStillRunning` 防止同模板并发,但**不同模板触发同账号**没加锁——如果你给一个账号挂了多条 automation_template 且时间重叠,会冲突。

---

## 附:管理流程

1. **超管**通过 SQL 或 admin 端"平台规则"页(后续 UI 化)灌入一条规则
2. **超管**在 admin "平台账号池"维护公共账号(API 平台必须这样)
3. **企业**在 portal "平台账号"添加自己的账号(仅 browser 平台、且 `allow_user_account=1` 时可以)
4. **企业**手动发布或建自动任务 → publish.Service 按 `publish_kind` 选 driver
5. 自动任务发布前由超管审过 → `auto_approved`;企业临时发公共池账号 → `pending` 进 admin "发布记录审核"页

**改平台规则不需要重启服务,scheduler 会在下一个 cron tick 看到新规则。**

---

## 附录 A:内置平台规则集

两条迁移协同灌入 15 个内置平台:

- `0029_seed_platform_publish_rules` — 平台基线(`platform_code` / `health_check` / `extract_url` / `allow_user_account` / `enabled=0`),`browser_steps` 留 `JSON_ARRAY()`。
- `0031_fill_platform_browser_steps` — 把 `yuanxujie-geo/worker/geo_worker/publishers/*.py` 实测过的 Playwright 流程翻译成本 DSL,UPDATE 写入 `browser_steps`。

| 参考项目实装度 | 平台 | 翻译版 DSL |
|---|---|---|
| 全自动闭环 | 百家号 / 搜狐号 / 博客园 / CSDN / 简书 | 完整翻译,含编辑器入口 → 标题 → 正文 → 发布按钮 → 抓 URL |
| 实测可跑 | 知乎 / 今日头条 | 完整翻译,但 Draft.js / ProseMirror 通常需运营本地改成多步 keyboard 节奏 |
| 仅 verify_login | 微信公众号 / 网易号 / 微博 / B 站专栏 / 企鹅号 | 占位 DSL(goto + screenshot),因为参考项目 publish 也未实装 |
| 仅探查 | 商业新知 / 列举网 / 无忧商务网 | sxz 走 eval 调 Vue vm.handleSave;lieju / wuyou 表单 form submit |

**基线行为**:

- 所有 15 个平台 `enabled=0`。
- `health_check` 写好,账号添加后能立刻保活检测、刷 `status` 为 healthy/expired/banned。
- `browser_steps` 是「参考翻译版」 — **DOM / 按钮文案可能已随平台改版漂移**,运营在改 `enabled=1` 启用前必须本地校准一遍(详见 [`platform-publisher-rules.md`](./platform-publisher-rules.md) 第 4.A 节)。

**为什么默认仍 enabled=0?**

- 参考项目 `yuanxujie-geo` 走 Playwright,大量用 `:has-text(...)` / `get_by_text(...)`。本项目用 go-rod DSL,虽然 `selector_kind=text` 能等价,但 selector 是否还鲜活、按钮文案是否还一致需要运营本地真跑一遍才知道。
- 平台 DOM 经常改版,半成品 DSL 投入生产容易污染账号或卡死流程。
- 强制运营人工跑一遍编辑器、写 `screenshot` debug step,反而是把平台规则刻进运营肌肉记忆的最快路径。

**各平台的 selector 字典 / 字段约束 / cookie 必填项 / 风控经验**,以及 `extra_config` 必填字段(如商业新知的 `user_subdomain`、列举网的 `linkman/mobphone/dizhi/category_code`),全部记录在:

> [`platform-publisher-rules.md`](./platform-publisher-rules.md) — 这是参考项目历经 6 个月实测验证后沉淀的"平台规则字典",维护内置平台时**先查这里**,再决定怎么写 `browser_steps`。该文档第 4.A 节给了"校准 selector 的标准流程"。

**幂等性**:0029 迁移用 `INSERT ... ON DUPLICATE KEY UPDATE` 模式,重跑会覆盖手工通过 admin UI 改过的 DSL。线上变更应只通过 `publishrule.Service.Save`(即 admin "平台发布规则" 页)而不是改迁移。
