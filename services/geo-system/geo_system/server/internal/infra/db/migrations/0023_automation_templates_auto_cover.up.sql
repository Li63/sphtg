-- 0023 给自动任务模板增加"自动 AI 配图"开关。
--
-- 业务背景:
--   单篇 SSE 生成入口同步支持 auto_cover 开关(请求字段,不入库)。
--   自动任务模板需要持久化字段:开关跟着模板走,scheduler/worker 重启后仍能按上次设置触发。
--
-- 默认 0(关闭):
--   - 旧模板不被静默改变行为,避免突然开始消耗生图额度
--   - 新建模板默认关闭,用户在 portal 主动勾选
ALTER TABLE `automation_templates`
  ADD COLUMN `auto_cover` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '自动 AI 配图开关:1=每次生成完成后异步触发封面图;0=不生成'
    AFTER `schedule_cron`;
