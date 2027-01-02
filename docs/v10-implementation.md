# v10 AI 多通道交付记录

## 四项核心升级

1. 新增持久化 `ai_provider_channels` 表和管理接口，启动时平滑建表；保留既有供应商接口。后台支持通道增删改、能力/供应商预设、密钥脱敏、启停、默认通道、手动维护模型、远程目录同步和零积分连通测试。
2. 接入 Joojo 图片/视频协议：参考图 multipart 上传、生成请求幂等键、完整任务状态及交付状态轮询；优先下载 result_url，content 跳转后清除供应商凭据，每跳执行 URL 校验；长视频按模型时长分段并使用现有 FFmpeg 拼接。失败/取消全额退款，演示兜底不会吞掉明确失败终态。
3. 图片和视频目录汇总已启用通道及旧配置；按通道 ID 与模型代码路由，区分跨通道同名模型。前端自由选择、规格对齐、模板切换后重新校验，兼容千里马图片系列。保留 OEM 隐式自有服务路径，显式平台通道按平台来源结算。
4. 使用主体动作、景别运镜、商业光影、环境声及口播、强无字约束。仅口播文本转换数字并拆分自然短句，保留原始商品文案、镜头时间轴及结构标记。后台原始模板预览继续保持单次变量替换，推理边界追加商业约束。

结构参考：[kling-prompt-engineering](https://github.com/Yuyyxz/kling-prompt-engineering)、[seedance-prompt-guide](https://github.com/rich5000/seedance-prompt-guide)。未复制示例视频、录音或音乐；原有背景音乐描述保持原样。

## 源码与测试文件

后端：

- `apps/api-server/app/ai_channels.py`：通道持久化、CRUD、同步、模型目录。
- `apps/api-server/app/ai_providers.py`：供应商类型、启动建表、旧接口兼容、运行配置与 OEM 隔离。
- `apps/api-server/app/ai_inference.py`：Joojo 上传、生成、轮询、下载和分段。
- `apps/api-server/app/creative.py`：双能力目录、模型校验、实际路由、结算与退款边界。
- `apps/api-server/app/creative_catalog.py`：模板口播预处理和公共商业提示词。
- `apps/api-server/app/creative_speech.py`：新增数字口语转换、停顿和视频提示词辅助函数。
- `apps/api-server/app/creative_media.py`：动态比例图片保留上游原生画布。
- `apps/api-server/app/main.py`：图片模型目录的创作路由权限分发。

前端：

- `apps/web-portal/src/components/AIChannelsManager.vue`：新增独立通道管理组件。
- `apps/web-portal/src/views/admin/AdminAppsPricingView.vue`：仅接入 AI 通道组件。
- `apps/web-portal/src/views/merchant/ImageGenView.vue`：显眼的模型选择与通道提交。
- `apps/web-portal/src/views/merchant/VideoGenView.vue`：跨通道模型、能力对齐、台词数字转换。

测试：

- `apps/api-server/tests/test_v10_multichannel_joojo.py`：35 项 v10 用例，包括模拟 HTTP 协议、CRUD/脱敏/权限/同步、零积分测试、跨通道路由、千里马旧模型、OEM 结算、终态退款、动态规格、口播和实际 FFmpeg 拼接可播放性。
- `apps/api-server/tests/test_v5_commercial_miniapp_templates.py`：更新视频上游提示词断言，反映 v10 在原始模板之外追加的商业约束。
- `apps/web-portal/tests/v10-ai.test.mjs`：新增 6 项真实 Vue 响应式行为测试。
- `apps/web-portal/tests/v8-ux.test.mjs`：更新口播价格断言为中文读法，其余兼容断言保留。

以上基于开始时已有的未提交工作区继续完成，未覆盖既有 v9 修改；`ai_channels.py` 和 v10 测试文件开始时已存在未完成内容。

## 最终验证

| 检查 | 结果 |
| --- | --- |
| 后端全量 pytest | 644 passed，0 failed，0 warnings，185.92 秒 |
| 前端 `node --test tests/*.test.mjs` | 47 passed，0 failed，无警告 |
| 前端 `npm.cmd run build` | vue-tsc 与 Vite 均成功，0 警告，0 构建错误 |
| 隔离浏览器预览 | 后台编辑/模拟连通、图片/视频跨通道选择、口播转换、长片时长显示通过；390px 无横向溢出 |
| 冻结检查 | 2774 个保护文件哈希一致，共享后台非 AI 区域一致 |

后端运行目录为 `apps/api-server`，命令为 `.venv/Scripts/python.exe -m pytest -q --basetemp=.pytest_tmp_v10`。额外环境变量 `PYTEST_ADDOPTS=-o cache_dir=.pytest_cache_v10` 仅指定可写缓存目录，不屏蔽任何警告。Windows 沙箱阻断测试客户端本地 socket，最终测试在批准的沙箱外执行，所有上游请求仍为模拟、使用合成凭据。

冻结结果详见 `.review/v10-frozen-verification.json`，界面截图为 `.review/v10-admin.png` 与 `.review/v10-admin-mobile.png`。

未写入真实密钥，未调用真实付费外网接口，未修改实际数据库；未提交、未推送、未重启 8000/5173。仅用于 UI 检查的 5190 模拟预览及浏览器任务均已关闭。真实供应商线上联调未执行。
