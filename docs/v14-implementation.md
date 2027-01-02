# v14 实施记录

继续恢复重启前工作区，沿用 `.review/v14-baseline` 中已验证的 820 项后端、84 项前端基线，没有重新执行开头的全量基线。保留已有 v9–v13 未提交变更；未执行 Git commit / push，未操作真实数据库。

## 模块 1：原生解析与完整下载

变更文件（相对 `apps/api-server/`）：

- `app/ai_http.py`：分享入口专用 HTTP 策略，精确主机与路径白名单、80 端口、无凭据 GET 首跳；`PublicTransport` 连接前解析并固定公网 IP。后续落地页、媒体与重定向必须 HTTPS，跨域不转发 Cookie / Authorization。
- 新增 `app/parsers/__init__.py`、`common.py`、`douyin.py`、`xiaohongshu.py`、`kuaishou.py`、`bilibili.py`、`weixin.py`：目标作品 ID 定位、图文原图、有序播放候选、快手公开路由及 GraphQL、B 站 BV/AV 与分 P、完整 progressive MP4 和 DASH、视频号本地上传引导。保留 `media_parser.py` 公开 API。
- `app/media_parser.py`：200/长度截断/验证页检查覆盖缓冲和 sink 下载；候选顺序轮试，验证要求立即停止所有引擎；失败不提交替换草稿素材。
- `app/media_parser_local.py`、`app/media_parser_worker.py`：FFprobe 后进行限时 FFmpeg 全片解码；浏览器提取目标作品 JSON 候选并交给受控完整下载，不把 206 分片当成片；子进程错误只返回脱敏阶段。
- `app/platform_settings.py`：补充 `link_check`、`public_extract`、`download`、`decode_verify`、`verification_required`、`timeout` 诊断。诊断不包含 Cookie、密钥或签名媒体直链。

没有开启 `LAIKE_ALLOW_HTTP_AI_GATEWAY`，没有为分享解析放宽 AI 网关配置。原有管理员显式 HTTP 网关兼容开关未被本轮启用；解析链独立强制媒体 HTTPS，不受该开关影响。原有可选商业解析配置保留兼容，原生链无需商业接口。没有加入验证码绕过、反爬破解或第三方账号代理。

## 模块 2：能力、协议、报价与草稿

变更文件（相对 `apps/api-server/`）：

- `app/creative_capabilities.py`（新增）、`app/ai_channels.py`：统一投影生成方式、音频模式和参考图上限，模型与规格取较小值；H3 首尾帧限制原生单段 4–15 秒。
- `app/ai_inference.py`：千里马 PNG/JPEG/WebP 预检、SHA-256 上传登记、READY 复用、HTTPS PUT 和 complete；首尾帧/参考图按角色传入 `/generations`。存储上传不携带网关凭据。百炼、即梦读取音频参数；可灵支持首帧与尾帧（必须有首帧）；未传参数保持旧默认。
- `app/creative.py`、`app/creative_pricing.py`：新增生成方式、帧素材、音频、补充要求、草稿 ID；报价和生成共用能力/归属校验，参数进入报价快照，变化后须重新报价。
- `app/creative_drafts.py`（新增）、`app/main.py`：注册 `creative_drafts` 表，含商家/代理归属、入口、应用、标题、JSON 表单、version 与更新时间；比较版本更新，冲突返回 40009；0 扣费，素材引用登记和释放。
- `app/matrix.py`：增量 studio 路由，复用全站多通道目录和 `video_gen` / `product_image` 实时价格；校验 matrix 权限、报价、对话归属；单事务关联 Conversation、Generation、Task、Asset，沿用幂等、失败退款与代理隔离。

| 方法 | 新增路径 | 用途 |
| --- | --- | --- |
| GET / POST | `/api/v1/merchant/creative/drafts` | 列表、创建和乐观锁更新 |
| DELETE | `/api/v1/merchant/creative/drafts/{id}` | 删除并释放素材引用 |
| GET | `/api/v1/merchant/matrix/studio/models` | 多通道能力与商家价格 |
| POST | `/api/v1/merchant/matrix/studio/quote` | 权威报价快照 |
| POST | `/api/v1/merchant/matrix/studio/generations` | 幂等生成和对话/素材落盘 |

旧 `/matrix/models`、`/matrix/generations` 契约保留。`generation_mode` 与原 `mode` 分离。新表随既有初始化机制注册，本轮没有启动生产迁移或写入真实 `data/laike.db`。

## 模块 3：两个工作台与共享素材选择

变更文件（相对 `apps/web-portal/`）：

- 新增 `src/components/AssetPickerModal.vue`：弹窗内本地上传、素材搜索选择、多图排序和数量限制；调用页支持首尾帧替换与互换；焦点约束与返回。
- 新增 `src/components/CreativeDraftBar.vue`：手动保存、1 秒防抖、恢复/删除、版本冲突提示；保存期间继续编辑会补存最新快照，切换创作隔离草稿身份。
- `src/views/merchant/VideoGenView.vue`：保留 3:4 画廊/筛选，右侧两栏创作抽屉，模板/团购信息、台词和分镜优化/还原、动态图片、规格音频与积分报价。切模型保图，不支持方式高亮并推荐。390px 单列无溢出。
- `src/views/merchant/MatrixView.vue`：Tab 1 对话创作台、SVG 经纬星球、玫瑰色输入卡、模型比价、规格音频、@ 素材、分镜优化、任务/历史抽屉与草稿；Enter 检查 `isComposing`。按通道和模型组合恢复历史；未知提交结果用原请求与幂等键查询。Tab 2–6 保留。

保留 `form`、`pickTemplate`、`submitVideo`、`modelSelection`、`genForm`、`submitGeneration`、`mashupForm` 等既有测试符号。三张参考图未随此次恢复消息提供，视觉按文字规格实现，无像素级复刻声明。

## 回归与验收

- 后端续写 `tests/test_v14_parser_native.py`、`test_v14_capabilities.py`、`test_v14_drafts.py`，新增 `test_v14_matrix_studio.py`。
- 前端 `tests/v14-studio.test.mjs` 覆盖切换保图、排序、互换、输入法、保存中编辑、模板草稿恢复与未知结果重试。
- 原 `test_v8_ux_qlmai.py` 仅修正首尾帧模型路由用例夹具：上传尺寸合规的测试图片并传首帧，保留原模型路由断言；不再用无图片的文本请求调用首尾帧模型。没有删除既有测试或降低断言。

最终验收（2027-01-02）：

| 检查 | 结果 | 证据 |
| --- | --- | --- |
| 后端全量 pytest | **903 passed，0 failed**，227.26 秒；既有 820 + v14 新增 83 | `.review/v14-backend-final.log` |
| 前端全部 node tests | **93 passed，0 failed，0 skipped**，3028.8294 毫秒；既有 84 + v14 新增 9 | `.review/v14-frontend-final.log` |
| `npm.cmd run build` | **退出码 0，0 错误、0 警告**；vue-tsc 通过，Vite 1697 模块，5.38 秒 | `.review/v14-build-final.log` |
| 冻结指纹 | **2810 文件，changed=[]，missing=[]** | `.review/v14-frozen-verification.json` |
| 受影响跟踪文件 diff 格式 | `git diff --check` 无输出，退出码 0 | 最终工具记录 |

后端命令：在 `apps/api-server` 执行 `.venv/Scripts/python.exe -m pytest -q --basetemp .pytest_tmp_v14_final9 -o cache_dir=.pytest_cache_v14_resume`。前端在 `apps/web-portal` 执行 `node --test tests/*.test.mjs` 与 `npm.cmd run build`。后端完成后再执行前端构建，避免并发资源竞争影响已有的总时限测试。

本地浏览器使用独立 Mock 预览，检查两栏抽屉、390px 单列、矩阵输入卡、素材选择、方式推荐、草稿保存/恢复；两页均 `window.__uiErrors=[]`，390px 时文档宽度为 390。截图：`.review/v14-video-desktop.png`、`v14-video-mobile.png`、`v14-matrix-desktop.png`、`v14-matrix-mobile.png`、`v14-matrix-composer-mobile.png`。预览页与临时预览进程已关闭。

## 冻结范围与真实联调边界

- 冻结四模块为直播、店铺码、NFC、GEO，连同关联服务、端侧代码、测试、公共 H5 和真实数据库，以 `.review/v14-baseline/frozen.json` 为准逐文件 SHA-256 核验：2810 文件零变更、零缺失。`apps/api-server/data/laike.db` 保持基线 SHA-256 `9f64c9fd9171708468fc9fc67de81281410a47d9fc96ef8da20d03a58d5678e4`。
- 测试使用隔离 SQLite、临时素材、MockTransport 与注入引擎。未改动真实密钥，未进行付费 AI 调用、真实平台抓取或生产扣费。
- FFmpeg 全片解码默认用于非离线合成环境；测试通过 monkeypatch 验证检查开关、损坏拒绝和候选轮试。真实平台成功率受公开访问、CDN 与登录要求影响；遇验证立即停止。
- 千里马、百炼、即梦、可灵有本地请求契约验证；实际账号、配额、价格与异步成片仍须部署后使用授权素材小额联验。
- Windows 沙箱内 TestClient socketpair 和 esbuild 父目录读取受限；经工具自动审批后运行相同隔离离线命令，没有修改业务逻辑规避环境限制。
