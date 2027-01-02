# v13 商业升级实施计划

用户需求作为已确认设计，直接在当前工作区增量实施，不提交、不推送。

## A 模型价格与权威报价
- 独立 `creative_pricing.py` 管理模型价格、继承规格、代理加价和短期快照；`billing.quote()` 原契约不变。
- 通道模型管理读写独立价格表；远程同步只更新目录，保留价格。
- 创作报价校验商家、模型、时长、模板、规格及价格版本；任务按快照扣费与退款；旧请求兼容。
- Task 增加可空计费单位，兼容旧库；视频生成秒数独立于计费数量。
- 前端模型卡即时计算总价，报价控制提交，重试保留幂等键。
- 离线测试覆盖价格舍入、继承、同步、失效、归属、幂等和退款。

## B 本地解析
- HTTP 专项提取、yt-dlp 下载、浏览器公开页渲染按落盘成功逐级回退。
- 网络白名单、SSRF 校验、Cookie 域隔离、文件上限、验证安全停止、浏览器资源释放。
- 统一脱敏诊断；封面失败不丢主媒体，失败不覆盖已有草稿。
- 管理状态/配置/测试接口与商家诊断 UI；模拟下载和浏览器完成离线测试。

## C 分镜优化
- 独立文本模型目录与收费优化接口，复用 A 定价及账本，不添加 call 规格。
- DashScope/OpenAI 请求适配，JSON 验证、口播规范、失败退款，明确缺少配置。
- 独立优化组件接入自由描述与做同款表单，保留原话与撤销。

## 验收
- 后端 `.venv/Scripts/python.exe -m pytest` 全量。
- 前端 `node --test tests/*.test.mjs` 与 `npm.cmd run build`。
- 对 `.review/v13-baseline/frozen.json` 校验冻结文件及真实数据库指纹。

## 交付文件清单

以下为本次 v13 范围；工作区进入本轮前已有的 v9–v12 改动保持原样。

### 模块 A
- 后端：`app/creative_pricing.py`、`app/billing.py`、`app/billing_models.py`、`app/ai_channels.py`、`app/creative.py`、`app/main.py`。
- 前端：`src/utils/creativePricing.ts`、`src/components/QuoteSummary.vue`、`src/components/AIChannelsManager.vue`、`src/components/ModelPickerModal.vue`、`src/views/merchant/VideoGenView.vue`、`src/views/merchant/ImageGenView.vue`。
- 测试：`tests/test_v13_model_pricing.py`、`tests/v13-pricing.test.mjs`；前端共用离线夹具 `tests/creative-fixtures.mjs`，同步 `tests/v8-ux.test.mjs`、`tests/v10-ai.test.mjs`、`tests/v11a-parser-asr-admin.test.mjs`。
- 初始化创建 `ai_model_prices` 与 `creative_quotes`；旧 `tasks` 表只增加可空 `billing_unit`，保留原行。没有给三个视频应用添加 `call` 规格。
- `GET /api/v1/merchant/creative/video-models`、`image-models` 增加模型商家价格投影。
- `POST /api/v1/merchant/creative/{app_code}/quote` 返回五分钟权威报价；`POST .../{app_code}/creations` 支持 `quote_id`，旧调用兼容。
- 分离生成秒数与计费数量；模型目录同步保留人工价格；单价先舍入再乘数量；失效报价返回 40009；失败按任务快照退款；未知提交结果用原请求和原幂等键查询。

### 模块 B
- 后端：`app/media_parser.py`、`app/media_parser_local.py`、`app/media_parser_worker.py`、`app/media_tools.py`、`app/platform_settings.py`、`app/viral_clone.py`、`pyproject.toml`。
- 前端：`src/views/admin/AdminSystemSettingsView.vue`、`src/views/merchant/ViralCloneView.vue`。
- 测试：`tests/test_v13_media_parser.py`、`tests/test_v13_local_engines.py`。
- `GET /api/v1/admin/media-parser/status` 检测 HTTP、yt-dlp、FFmpeg、Chrome/Edge。
- `POST /api/v1/admin/media-parser/test` 在隔离临时目录诊断，不注册商家素材。
- HTTP → yt-dlp → 浏览器 → 显式启用的商业接口；主素材落盘才结束。浏览器最多两并发、子进程十八秒硬截止，验证/强制登录安全停止。
- Cookie 按平台域隔离、不回显，可清空；诊断不包含凭据或签名媒体直链。失败不覆盖草稿；封面失败保留主素材。
- 媒体直链返回 HTML/JSON 错误页不保存为视频；HTTP 200/403 验证页与 yt-dlp 错误响应中的真实验证提示均停止解析链。

### 模块 C
- 后端：`app/creative_optimizer.py`、`app/creative_speech.py`（复用 A 定价、账本与初始化注册）。
- 前端：`src/components/PromptOptimizer.vue`、`src/views/merchant/VideoGenView.vue`。
- 测试：`tests/test_v13_prompt_optimizer.py`、`tests/v13-optimizer.test.mjs`。
- `GET /api/v1/merchant/creative/llm-models?app_code=...` 过滤语音模型，投影文本模型商家价格与余额。
- `POST /api/v1/merchant/creative/{app_code}/optimize-prompt` 支持视频生成、探店、短剧；DashScope 原生/OpenAI 兼容；事务扣费，任务、账本、代理结算及失败全额退款。
- 自由描述保留用户输入；快捷事实合并；优化回填分镜、建议标题与亮点，并可还原原话。

## 验证方式与实测边界

最终验收（2027-01-02）：

| 项目 | 结果 |
| --- | --- |
| 后端全量 pytest | 762 passed，0 failed，205.39 秒；包含既有 712 项与 v13 新增 50 项 |
| 前端 node --test tests/*.test.mjs | 82 passed，0 failed，0 skipped |
| npm.cmd run build | vue-tsc 与 Vite 均成功，0 错误、0 警告 |
| 冻结范围指纹 | 2810 个文件核对，changed=[]；包括 CustomerH5View.vue、受保护测试与真实 laike.db |
| 本机引擎依赖 | HTTP / FFmpeg / Chrome·Edge 可用；yt-dlp 2026.12.12、Playwright 1.66.1 可用 |

- 后端测试在隔离 SQLite/素材目录执行，外部平台 HTTP 与大模型响应使用 Mock，yt-dlp/Playwright 使用依赖注入；没有对真实商家库运行迁移或测试。
- 浏览器验收使用独立 Mock 预览：十五/三十秒实时价格、按次模型价格、过期报价禁用、优化回填及余额、后台引擎/Cookie 设置。三百九十像素移动视口无横向溢出、无 Vue 运行错误。
- 完整测试与构建输出保存于 `.review/v13-backend-final.log`、`.review/v13-frontend-final.log`、`.review/v13-build-final.log`；冻结校验保存于 `.review/v13-frozen-verification.json`。
- 真实平台分享链接成功率取决于公开访问状态、CDN、账号权限与有效 Cookie；需使用自有授权素材实测。验证码或强制登录会明确停止，不执行绕过。
- 生产文本模型需有效密钥；真实 DashScope/OpenAI 调用、真实视频生成、商家扣费及代理账单仍需部署环境小额联验。本轮没有发出真实付费调用，也没有修改真实密钥数据。
- 没有执行 Git commit 或 push。
