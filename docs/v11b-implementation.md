# v11-B 图文工作台

## 已确定的设计与约束

按用户提供的接口、画布和验收规范实现。不提交、不推送、不启动或重启现有服务；四个冻结板块文件不改动。保留工作区已有修改，以 `.review/v11b-baseline.json` 记录本轮基线。

采用独立 `viral_graphic.py` 管理校验、生成、保存和导出；沿用增强文案单次计费规格、幂等回执、失败退款和私有素材存储。生成只更新图文 JSON，不改变视频状态。在线文本通道在运行时可用，测试全部离线或 MockTransport，禁止真实付费请求。

Vue 编辑器采用三栏布局：缩略图、原生 Canvas、属性。纯 TypeScript 渲染与页面操作模块复用到缩略图和高清导出；无新增 npm 库。导出前保存，整批 PNG 入库后使用 QuickPublishModal 发布有序多图笔记，兼容原有单视频入参。

## 执行与验证

- [x] 补充后端接口测试，并通过失败回归验证多图发布与并发保护。
- [x] 实现平滑迁移、双模式结构化草稿、校验与幂等计费/退款。
- [x] 实现 PNG 解码验证、配额检查、原子入库与素材引用。
- [x] 先添加前端行为测试，再实现画布多页操作、配图、主题、文字排版与导出。
- [x] 集成工作台和多图发布，验证原视频流程兼容。
- [x] 后端全量 pytest、前端 node 单元测试、vue-tsc 与 Vite build。
- [x] 对照本轮基线逐文件检查改动范围，确认冻结板块零改动。

## 本轮文件清单

新增：

- `apps/api-server/app/viral_graphic.py`：草稿模型、本地/在线生成、免费保存、PNG 导出。
- `apps/api-server/tests/test_v11b_viral_graphic.py`：25 项隔离回归，覆盖两种模式、收费回放和退款、迁移、授权与租户隔离、文件校验、配额、批量回滚、版本冲突、超时恢复和多图发布。
- `apps/web-portal/src/components/GraphicCanvasEditor.vue`：三栏多页编辑器与配图选择、上传、保存、导出。
- `apps/web-portal/src/components/graphicCanvas.ts`：原生 Canvas 渲染、四种版式和配色、自动换行及溢出检查。
- `apps/web-portal/tests/v11b-graphic.test.mjs`：8 项画布与生成重试回归。
- 本文与 `.review/v11b-*` 本地验收记录、独立预览脚本和截图。

修改：

- `apps/api-server/app/viral_clone.py`：JSON 字段迁移与草稿版本。
- `apps/api-server/app/billing.py`：图文复用文案增强计费规格。
- `apps/api-server/app/main.py`：路由注册、强制幂等与任务回执事务。
- `apps/api-server/app/matrix_publish.py`：快捷发布接收有序多图，保留原单视频协议。
- `apps/web-portal/src/views/merchant/ViralCloneView.vue`：双模式生成入口、工作台集成与重试幂等。
- `apps/web-portal/src/components/QuickPublishModal.vue`：有序多图参数，沿用现有模拟发布/排队模式。

## 并发和失败语义

生成成功仅更新图文内容，不覆盖原视频状态、任务或音视频地址。未知网络错误重试复用生成键；退款与超时恢复更新幂等回执。

保存支持 `expected_revision`，导出 JSON/表单支持 `draft_revision`；原协议仍兼容。编辑器自动携带版本，409 后需加载最新草稿。无改动保存保留服务端导出关联，实际编辑使关联失效。重复导出的不确定失败复用导出键，成功后下一次明确导出使用新键。

Canvas 同一渲染函数用于预览与导出。密集要点自动分栏，无法容纳的文字明确提示并阻止导出；单页错误不阻断其他页预览。

## 已完成的界面验收

独立 5197 端口使用模拟 API，已关闭。桌面与 390px 移动端没有横向溢出；增删排序、主题切换、素材弹窗选图均验证通过。浏览器实际导出四页 PNG，两种画幅分别解码为 1080×1440 与 1080×1080。未修改 8000/5173 服务。

冻结检查记录：`.review/v11b-frozen-verification.json`，2,764 个相关文件与任务开始指纹一致。本轮既有文件修改共 6 个；没有新增依赖。

## 最终验收结果

- 后端：`apps/api-server/.venv/Scripts/python.exe -m pytest -q --basetemp=.pytest_tmp_v11b`（在 `apps/api-server` 下执行相对解释器路径），**701 passed，0 failed，0 warnings**，241.27 秒。
- 前端：在 `apps/web-portal` 执行 `node --test tests/*.test.mjs`，**59 passed，0 failed，0 warnings**。
- 构建：`npm.cmd run build`，vue-tsc 与 Vite 成功，**0 errors，0 warnings**。
- Windows 沙箱内的 Python socketpair 和 esbuild 父目录读取受限；最终验收通过批准后的沙箱外进程运行，未修改测试断言或屏蔽警告。
- 未提交、未推送、未重启 8000/5173；未发起真实付费请求。新增多图快捷发布沿用现有模拟/排队能力。
