# v11-A 交付说明

## 核心改动

1. 五平台分享链接识别与公开结构化元数据解析，视频/图集分别归一化；内置解析受限、直链失效时依次转可配置的二级接口、本地上传。只读公开页面，不执行页面脚本、不绕过验证码，不改写水印接口。公开页无法提供完整可用媒体时明确提示上传兜底。
2. 视频 200MB、图片 20MB 的逐块下载，逐跳校验地址；暂存完成后重新核验草稿、授权和商家空间，登记私有素材和引用。网络等待不占用普通请求的 writer 信号量或数据库写锁。失败清理暂存文件。
3. 千问 `qwen3-asr-flash-filetrans`：FFmpeg 16kHz 单声道 MP3、临时 OSS 签名 URL、异步提交/轮询、独立无鉴权结果下载、全文和句级时间戳。生产环境禁止演示兜底；失败全额退回、重复幂等请求不重复扣费。ASR 复用追爆提取价格规格，任务类型独立标识为 `asr`。
4. 工作室第①步增加链接解析、本地上传/素材库选择、视频/图片预览、千问转写和时间戳原稿。第②至④步保留原流程。AI 通道与模型列表双层默认折叠，含模型计数、搜索、上架筛选、批量选择和 ASR 能力选项。
5. 模板后台展示全模型通用，移除绑定模型输入。推理只使用用户选择或通道默认模型；原模板计费规格校验与既有断言兼容。旧供应商目录默认仍返回三个传统能力，`GET /api/v1/admin/ai-providers?capability=asr` 可显式查询 ASR；新增配置首选 AI 多通道管理。

## 文件清单（相对 v11-A 开始前基线）

新增：

- `apps/api-server/app/media_parser.py`
- `apps/api-server/app/asr_service.py`
- `apps/api-server/tests/test_v11a_parser_asr_admin.py`
- `apps/web-portal/tests/v11a-parser-asr-admin.test.mjs`

更新：

- `apps/api-server/app/viral_clone.py`
- `apps/api-server/app/platform_settings.py`
- `apps/api-server/app/assets.py`
- `apps/api-server/app/ai_channels.py`
- `apps/api-server/app/ai_providers.py`
- `apps/api-server/app/billing.py`
- `apps/api-server/app/creative.py`
- `apps/api-server/app/main.py`
- `apps/web-portal/src/views/merchant/ViralCloneView.vue`
- `apps/web-portal/src/components/AIChannelsManager.vue`
- `apps/web-portal/src/views/admin/AdminTemplatesView.vue`
- `apps/web-portal/src/views/admin/AdminSystemSettingsView.vue`

交付记录：本说明、`docs/superpowers/plans/2027-01-01-v11a.md`、`.review/v11a-session-start.json`、`.review/v11a-frozen-verification.json`。

## 接口与配置

- `POST /api/v1/merchant/viral-clone/studios/{id}/parse-link`：`{source_url}`；内置解析不扣算力，二级通道仅在启用时调用。
- `POST /api/v1/merchant/viral-clone/studios/{id}/source-assets`：`{asset_ids}`；关联已上传的本商家音视频或图集。
- `POST /api/v1/merchant/viral-clone/studios/{id}/transcribe`：`{asset_id: null | int}`，强制 `X-Idempotency-Key`；默认使用解析的视频或上传的音频。
- 系统设置 `media_parser`：`enabled/provider/base_url/api_key/timeout_sec`，仅返回掩码密钥。TikHub 可配置完整平台专用地址；裸根地址使用抖音分享解析路径。极致了使用配置的完整接口地址；自定义 JSON 接口接收 `{url, platform}`，返回 `video_url/cover_url/image_urls/title/copy_text`。
- ASR 优先使用已配置通道密钥；官方百炼地址可从 `DASHSCOPE_API_KEY` 兜底。OEM 自有配置缺失密钥时不借用平台环境密钥。
- 本地音视频在线转写需要 OSS，或此前解析保留的有效公网音视频 URL。临时音轨正常结束及失败时均尝试删除；可为 OSS `asr-temp/` 前缀配置生命周期，处理进程意外终止。
- 启动迁移为旧工作室表补齐四个来源/转写字段，为平台设置补齐解析配置；本次没有重启现有服务或修改运行数据库。

## 验证方式与边界

- 新增外部解析、ASR、OSS 流程全部通过 Mock HTTP 验证，没有发起真实付费请求；实际平台公开页面和供应商可用性未做实网承诺。
- 未引入新依赖、GPL 代码或真实 API Key；复用已有 FFmpeg 与素材/计费模块。
- 后端执行用户指定 pytest 命令，附加环境变量 `PYTEST_ADDOPTS='-o cache_dir=.pytest_cache_v11a'`，仅将不可写的旧缓存目录迁移到可写测试缓存；未屏蔽警告、未跳过测试。Windows TestClient 的本地 socketpair 需要在沙箱外执行。
- 前端使用 `node --test tests/*.test.mjs`；构建使用 `npm.cmd run build`。
- 冻结板块使用既有冻结清单逐文件 SHA-256 比对，结果记录在 `.review/v11a-frozen-verification.json`。

## ??????

- ?????676 passed?0 failed?0 warnings??? 229.19 ???? v11-A ???? 32 ??
- ?????51 passed?0 failed?0 skipped?
- ???`npm.cmd run build` ???0 errors?0 warnings?
- ?????2773 ??????????0 ???
- ??????????? 8000 / 5173 ???
