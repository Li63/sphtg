# 线上发文结果核验上线门槛

当前线上平台共 19 个。新发文以最终发布按钮点击后的页面跳转为唯一成功判据：同页跳转、站内路由变化或本次点击打开的新标签页，进入已加载且经平台分类器校验的有效目标页，才确认成功。已接收接口响应、稿件 ID、文章链接和编辑器内成功提示仅用于诊断，不能单独改为成功。最终提交检查点、正文格式证据和禁重保护仍必须通过。没有有效跳转的记录保持待核验或原有明确失败状态，不自动重发。

最终提交开始后结果不明时，普通线上记录持久化为“自动核验中”（有已注册适配器）或“需人工处理”（适配器未就绪）；后台只读扫描与历史记录共用。发布进程硬超时和远端响应中断还会锁住账号，须先由运维确认旧浏览器进程已停止，记录保持人工处理。

本次变更为 19 个线上平台接入只读页面分类器。当前离线可验证的是平台公开文章页 URL、加载完成标志和可见标题；含草稿的管理列表及编辑器内提示不作为跳转目标。列表页若要纳入，仍需用原账号只读校准其“已投稿/审核中”专用页面和加载标志，并添加脱敏样本测试。没有经过校准的目标继续待核验。

## 历史记录

后端核验协议允许两种证据：

- 严格匹配：独立观察到的账号主体、规范化标题、提交窗口内的平台时间和唯一平台稿件。
- 旧记录推断：账号或平台时间缺失时，须独立确认当前登录账号，遍历完整已投稿及审核列表，且仅有一条同标题内容。结果写入 `verification_method=legacy_inferred`，界面标为“自动推断确认”。

草稿、登录失效、旧列表、重复标题、分页不完整、账号不符均不可确认。后台返回的 `complete`、`listing_exhaustive` 和 `current_account_verified` 必须来自平台只读适配器的实际遍历和账号观察，不能从请求回填。旧稿缺少明确平台时间时仍有误判风险，因此管理员撤销会保留最终提交检查点，并写审计日志。

## 启用前检查

目前 `pyBrowserUnknownReadOnlyPlatforms` 和 `READ_ONLY_UNKNOWN_VERIFIERS` 均为空。核验直接复用发布记录对应账号已保存的登录态和出口代理，无需另建账号。服务应只读打开该账号的已投稿、审核中后台，采集脱敏结构用于校准账号主体、标题、平台时间、稳定稿件 ID、状态、分页结束条件及登录失效；不进入编辑器，不点击提交。抖音图文和文章需单独识别列表类型。每个平台的适配器和离线样本测试通过后，才在两个显式注册表中开启。

上线前在只读数据库上按平台、状态统计带最终提交检查点的记录数，并对拟匹配结果抽样复核。记录每个平台待核验占比、自动确认占比、管理员撤销数；先单个平台开启，再逐个平台扩大。当前工作树无法访问生产运行环境或原账号后台，因此无法生成真实线上基线，也不应开启任何历史自动改状态。

可用以下只读查询计算发文记录基线；撤销数另从 `admin_audit_logs.action = 'revoke_selfmedia_auto_verification'` 按平台关联记录统计：

```sql
SELECT platform_code,
       COUNT(*) AS submitted,
       SUM(status = 'unknown' OR
           (status = 'failed' AND error_code IN ('unknown', 'submit_result_unknown'))) AS pending_verification,
       SUM(status = 'success' AND JSON_UNQUOTE(JSON_EXTRACT(extra, '$.verification_method')) IS NOT NULL) AS auto_confirmed
FROM publish_records
WHERE execution_channel = 'online'
  AND final_submit_started_at IS NOT NULL
  AND platform_code <> 'meiti'
GROUP BY platform_code
ORDER BY platform_code;
```
