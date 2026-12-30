# 测效果(metric)平台规则 DSL 规范

> 本文档面向**给「测效果」模块添加新 AI 平台**的同学。读完后你应该能在
> admin-web 的"测效果平台规则"页填一份完整规则,新平台 5 分钟接入,不改一行 Go 代码。

## 0. 设计原则

测效果模块没有"豆包专用代码"和"DeepSeek 专用代码"——所有平台特性都从 `metric_rules` 表的一条记录里读出来,由 `metric/prober/rule_prober.go` 这一个通用引擎执行。因此:

- **加新平台 = 加一条 DB 记录**(admin-web 有 GUI 编辑器,JSON 字段有 tab 分类)
- **改 selector** = 改 DB 字段,不必重启服务(下次 Ask 时自动用新规则)
- **删内置规则不会丢**:启动时 `SeedDefaults()` 把豆包/DeepSeek 默认规则幂等写回,用户改过(`updated_at - created_at > 5min`)就保留

## 1. metric_rules 字段总览

| 字段 | 类型 | 说明 |
|---|---|---|
| `platform_code` | VARCHAR(40) | **唯一 ID**,如 `doubao` / `deepseek` / `kimi`,英文小写无空格 |
| `platform_name` | VARCHAR(80) | 中文显示名,会展示在 portal "检测平台"复选框上 |
| `enabled` | TINYINT | 0/1,关闭后该平台不出现在 portal,Factory.Get 也返 error |
| `is_system` | TINYINT | 1 = 内置规则,启动期 SeedDefaults 会幂等覆盖未被改过的版本;新增平台填 0 |
| `home_url` | VARCHAR(500) | **主询问页 URL**,如 `https://chat.deepseek.com/` |
| `login_url` | VARCHAR(500) | 扫码登录页 URL,如 `https://chat.deepseek.com/sign_in`;可空 |
| `input_selectors` | JSON | 输入框 CSS 候选数组 |
| `send_selectors` | JSON | 发送按钮 CSS 候选数组(可空 → 回车发送) |
| `response_selectors` | JSON | AI 答复容器 CSS 候选数组 |
| `logged_in_selectors` | JSON | 已登录态特征 CSS(出现 = 登录成功) |
| `qrcode_selectors` | JSON | 二维码图片元素 CSS |
| `captcha_config` | JSON | 见 §3.2 |
| `prepare_steps` | JSON | 见 §3.3,发送询问前预备动作 |
| `done_detection` | JSON | 见 §3.4,流式完成检测 |
| `screenshot_config` | JSON | 见 §3.5,截图模式 |
| `health_check` | JSON | 见 §3.6,健康检查 |
| `ask_timeout_sec` | INT | 单次询问总超时,默认 240 秒 |

## 2. selectors 数组

5 个 `*_selectors` 字段都是字符串数组,值是合法 **CSS 选择器**(`querySelector` 那一套)。

引擎按数组顺序依次尝试,**先命中先用**。建议从最稳的(data-testid)排到最兜底的(`textarea`/`article`)。

```json
"input_selectors": [
  "textarea#chat-input",
  "textarea[placeholder*=\"发消息\"]",
  "textarea[data-testid=\"chat_input_input\"]",
  "textarea"
]
```

> **小技巧**:打开目标网站 → F12 → 右键目标元素 → Copy → Copy selector。
> 但 Chrome 给出的 selector 太长容易随版本变,自己用 `[data-*]` 或文本特征更稳。

## 3. JSON DSL 详解

### 3.1 logged_in_selectors / qrcode_selectors

`logged_in_selectors` 是"登录态特征":一旦页面 DOM 中出现这些 selector 的任意一个,且当前 URL 不在登录页,就视为登录成功 → 收割 cookies。

`qrcode_selectors` 是"二维码图片元素":登录页加载后,引擎用 `element.screenshot()` 截这些 selector 命中的第一个,base64 推给前端展示。

```json
"logged_in_selectors": ["textarea#chat-input"],
"qrcode_selectors": [
  "canvas[class*=\"qrcode\"]",
  "img[class*=\"qrcode\"]",
  "div[class*=\"qrcode\"] canvas"
]
```

### 3.2 captcha_config

人机验证检测。引擎会在以下时机轮询:页面打开后、等输入框失败时、流式等待结束后。

```json
"captcha_config": {
  "selectors": [
    ".vc-captcha-verify-visibility",
    "[class*=\"vc-captcha\"]",
    "[id*=\"captcha\"]"
  ],
  "keywords": [
    "请选择所有",
    "拖拽到这里",
    "完成安全验证"
  ]
}
```

- `selectors`:DOM 出现任一即判为有 captcha
- `keywords`:`body.innerText.slice(0,5000)` 中包含任一文本即判 captcha(兜底)
- 两者**或**关系,任一命中即返回 `ErrCaptcha` → scheduler 会标该 query failed 并冷却该账号

### 3.3 prepare_steps

发送询问**之前**要做的动作。比如 DeepSeek 必须先点开"深度思考"和"智能搜索"两个 toggle,豆包则不需要。

数组类型,按顺序执行;单步失败仅 warn,不中断主流程。

```json
"prepare_steps": [
  { "action": "click_by_text", "texts": ["深度思考","DeepThink","R1"], "ensure_active": true },
  { "action": "wait_ms", "value": 300 },
  { "action": "click_by_text", "texts": ["智能搜索","联网搜索","Web Search"], "ensure_active": true },
  { "action": "wait_ms", "value": 400 }
]
```

支持的 action:

| action | 字段 | 行为 |
|---|---|---|
| `click_by_text` | `texts: string[]`、`ensure_active?: bool` | 按 `innerText` 在 button/div[role=button]/a/label 等可点元素里查找首个匹配,点它。`ensure_active=true` 时若元素已有 `aria-pressed=true` 或 class 含 `active/selected/primary/on` 则跳过(避免开关被点回去) |
| `click` | `selector: string` | 按 CSS 选择器点击 |
| `wait_ms` | `value: int` | `time.Sleep(value ms)` |
| `eval` | `script: string` | 在 page 里 eval 任意 JS(逃生口,谨慎使用) |

### 3.4 done_detection

**流式输出完成检测**——AI 边打字边渲染,什么时候算"打完了"?

```json
"done_detection": {
  "mode": "both",
  "stable_for_ms": 4500,
  "interval_ms": 1200,
  "min_length": 20,
  "send_strategy": "",
  "require_stable_response": false,
  "extra_js": "(function(){ ... return true_if_done; })()"
}
```

- `mode`:
  - `content_stable`(纯内容稳定):`response_selectors` 命中的 innerText 长度连续 `stable_for_ms` 不变 + 曾经达到过 `min_length` → 判定完成
  - `extra_js`:达到 `min_length` 后每 `interval_ms` 跑一次 `extra_js`,连续两次返回 `true` 后完成
  - `both`(推荐):两者并存,先满足者优先——通常 `extra_js` 是"早停"信号(更快),`content_stable` 兜底(更稳)
- `stable_for_ms`:稳定时长,通常 4500(豆包 / DeepSeek 实测合适)
- `interval_ms`:轮询间隔,1200ms 是较好平衡
- `min_length`:至少要打到这么长才能 stable;防"还没开始打就被判完成"
- `send_strategy`:可选发送策略。空值保持现有 `JS dispatch → CDP click → Enter` 顺序；`cdp_click` 对首个可交互候选最多执行一次可信鼠标点击；`cdp_enter` 聚焦输入框并紧邻实际按键再次精确读回，只发送一次可信 Enter。两种显式策略一旦开始真实输入事件，无论输入框是否清空或调用是否抛错，单次提交锁都禁止任何 click/Enter 回落。当前仅腾讯元宝使用 `cdp_enter`，解决其发送锚点被覆盖层拦截的问题。
- `require_stable_response`:为 `true` 时，DOM 正文只有在上述完成检测明确成功后才可投影；发送前必须成功建立轮次基线和活动跟踪器，真实提交前会原子刷新基线并武装游标。完成判定所证明的节点 ID 必须与最终抽取节点一致，正文还需达到 `min_length`；生成状态脚本异常、停止复核失败、超时或空候选都按失败处理，不能用 `hard_stable_for_ms` 绕过。网络层已完整解析出的答案不受影响。当前仅腾讯元宝启用。
- `extra_js`:**关键**——平台特定的早停信号 JS。**必须返回 boolean**

**`extra_js` 示例 · 豆包**(检测"麦克风按钮 SVG"出现 = 流式结束):
```js
(function(){
  var paths = document.querySelectorAll('svg path[d^="M19.8628 9.29346"]');
  for (var i=0; i<paths.length; i++) {
    var svg = paths[i].closest('svg');
    if (!svg) continue;
    var r = svg.getBoundingClientRect();
    if (r.width > 0 && r.height > 0) return true;
  }
  return false;
})()
```

**`extra_js` 示例 · DeepSeek**(检测发送按钮 aria-disabled 切回 true = 流式结束):
```js
(function(){
  var ta = document.querySelector('textarea#chat-input');
  if (!ta) return false;
  var root = null;
  for (var p = ta; p && p !== document.body; p = p.parentElement) {
    if (p.querySelector('.ds-icon-button--sizing-container')) { root = p; break; }
  }
  if (!root) return false;
  var btns = root.querySelectorAll('.ds-icon-button--sizing-container');
  if (!btns.length) return false;
  return btns[btns.length-1].getAttribute('aria-disabled') === 'true';
})()
```

> 找 `extra_js` 的思路:**打开网站手动问一句话,观察流式期间和结束后哪些 DOM 节点/属性发生变化**(对比快照)。最稳的 3 类信号:
> 1. 发送按钮 → 停止按钮 SVG path 变化(豆包)
> 2. 发送按钮 aria-disabled 翻转(DeepSeek)
> 3. 出现"复制""重新生成"等仅完成后才出现的小按钮

### 3.5 screenshot_config

```json
"screenshot_config": {
  "mode": "long_expand",
  "expand_css": "[class*=\"v_list_row\"] { position: relative !important; transform: none !important; }",
  "scroll_repeats": 4,
  "selector": ""
}
```

`mode` 三种:

| mode | 行为 | 适用场景 |
|---|---|---|
| `fullpage` | 直接 `page.Screenshot(fullPage=true)` | 普通长文档 |
| `long_expand` | 注入 `expand_css` 把虚拟列表元素拍平为自然流,然后多次滚到底让所有 row mount,再 fullpage | 虚拟列表(豆包/DeepSeek 都用) |
| `element` | 只截 `selector` 命中的元素 | 极简,只要对话主体 |

`scroll_repeats` 默认 4 次足够。`expand_css` 是注入到 `<head>` 的 CSS,**对当前 page 一次性生效,截完会自动 remove**。

### 3.6 health_check

定期(或 admin 触发)用现有 cookie 探测账号是否健康。

```json
"health_check": {
  "url": "https://www.doubao.com/chat",
  "success_selector": "textarea.semi-input-textarea",
  "expired_selector": "a[href*=\"/login\"]",
  "banned_selector": ""
}
```

引擎打开 `url`,**按优先级**检查:
1. `banned_selector` 命中 → 标 `banned`(需要 admin 介入,后续 query 全 skip)
2. `expired_selector` 命中 → 标 `expired`(需重新扫码)
3. `success_selector` 命中 → 标 `healthy`
4. 都没命中 → `unknown`

## 4. 完整示例

### 4.1 豆包(`doubao`)

参见 `internal/domain/metric/rule/seed.go` 的 `buildDoubaoRule()`,主要特征:
- 输入框:`textarea.semi-input-textarea`
- 完成检测:麦克风 SVG path 出现 + 内容稳定 4.5s 兜底
- 截图:long_expand,展开虚拟列表
- captcha:`vc-captcha-*` selectors + "请选择所有"/"拖拽到这里"等关键词

### 4.2 DeepSeek(`deepseek`)

参见 `seed.go` 的 `buildDeepseekRule()`,主要特征:
- 输入框:`textarea#chat-input`
- prepare_steps:开"深度思考" + "智能搜索"
- 完成检测:发送按钮 aria-disabled 翻转 + 内容稳定 5s 兜底
- 截图:long_expand
- captcha:基本无,只防御性留几个 selector

## 5. 添加新平台 step-by-step

以接入"Kimi"为例:

### 步骤 1 · 调研页面

- 打开 `https://kimi.com/chat`(假设登录后能直接询问)
- F12 → Elements 找到:
  - 输入框 selector(优先 `data-testid` / `id`)
  - 发送按钮 selector(可空,试试回车)
  - AI 答复容器 selector
  - 登录态特征(随便一个登录后才有的元素)
- 退出登录,记录二维码 selector
- 手动发一句话,观察流式期间和结束后 DOM 变化,找早停信号

### 步骤 2 · 进入 admin-web "测效果平台规则"页

- 点"新增平台"
- "基本" tab 填:`platform_code=kimi`、`platform_name=Kimi`、`home_url=https://kimi.com/chat`、`login_url=https://kimi.com/login`
- "选择器" tab 填上 5 个数组
- "高级 DSL" tab 编辑 4 个 JSON:
  ```json
  "done_detection": { "mode": "both", "stable_for_ms": 4500, "interval_ms": 1200, "min_length": 20, "extra_js": "<你的早停 JS>" },
  "screenshot_config": { "mode": "long_expand", "expand_css": "<CSS>", "scroll_repeats": 4 },
  "captcha_config": { "selectors": [], "keywords": [] },
  "prepare_steps": []
  ```
- 保存,enabled=1

### 步骤 3 · 测试

1. 在 portal 点"管理 AI 账号登录" → 选 Kimi → 扫码
2. 创建一个测效果任务,平台勾上 Kimi
3. 任务详情看 query 是否完成 + 截图是否对、文本是否对
4. 看 server 日志(`metric:`/`prober:` 前缀)定位失败

### 步骤 4 · 上线

- 在 PR 中把这条规则同步写到 `seed.go` 的 `BuiltinRules()`,设 `is_system=1`
- 生产部署后,SeedDefaults 会幂等创建该平台规则,所有新部署的实例都有

## 6. 常见问题排错

| 现象 | 可能原因 | 处理 |
|---|---|---|
| 输入框找不到 | selector 改版 / 页面 SPA 加载中 | input_selectors 加更宽松的兜底如 `textarea` |
| 永远"进行中"直到超时 | `extra_js` 没正确返回 true | 在 F12 console 跑一遍 `extra_js`,看是否真返回 true |
| 截图全白 | `expand_css` 把对话主体也藏了 | 缩小 expand_css 范围,只针对 v_list_row 类 |
| captcha 没触发 | 验证码 selector 在 iframe 内 | 引擎遍历 frames,但确实有些 frame 跨域不可访问;考虑用 keywords 兜底 |
| 截图能写但 portal 404 | screenshot_path 老格式带 "storage/" 前缀 | resolveShotURL 已兼容老格式,新数据无此问题 |

## 7. 截图存储与周期清理

### 7.1 存储路径

- 实际写盘:`<cfg.Storage.Root>/metric-screenshots/<taskID>/<platform>-<queryID>.png`
- DB 字段 `metric_queries.screenshot_path` 只存 `<taskID>/<filename>`(相对路径)
- portal 访问走鉴权 API:`GET /api/v1/portal/metric/tasks/:id/screenshots/:filename`

### 7.2 清理策略(admin 端可配)

每小时跑一次 cleanup loop:

| settings key | 默认 | 说明 |
|---|---|---|
| `metric.shot_cleanup_enabled` | true | 总开关 |
| `metric.shot_compress_after_days` | 7 | N 天后 PNG → JPEG(0 = 不压缩) |
| `metric.shot_delete_after_days` | 60 | N 天后物理删除(0 = 永不删) |
| `metric.shot_compress_quality` | 75 | JPEG 质量 1-100 |

**典型节省效果**:截图原 PNG ~800KB,JPEG75 ~250KB,节省 ~70%。建议生产环境保持默认。
**安全保障**:压缩使用先写 `.tmp` 后 rename 的原子语义,DB 字段更新成功后才删 PNG,任何环节失败都不丢截图。
**任务删除时**:`Service.DeleteTask` 同步 `os.RemoveAll(shotRoot/<taskID>/)` 整个目录,孤儿文件由 cleanupLoop 兜底 GC。

## 8. 参考

- Server 入口:`internal/domain/metric/prober/rule_prober.go`
- DSL Go 类型:`internal/domain/metric/rule/models.go`
- 内置规则:`internal/domain/metric/rule/seed.go`
- 调度+清理:`internal/domain/metric/scheduler.go`(`cleanupLoop` / `runCleanupOnce`)
- admin 编辑器:`admin-web/src/views/MetricRulesView.vue`
