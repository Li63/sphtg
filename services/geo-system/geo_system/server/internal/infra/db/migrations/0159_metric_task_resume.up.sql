-- ============================================================================
-- 0159 · 测评僵尸任务自动续跑(resume)。
--
-- query 逐条落库天然是断点:任务因进程重启 / executeTask 90min 超时中断后,不再一刀标
-- failed+退费(客户被迫手动重发、整单已跑的 query 作废),而是把任务翻回 queued,由调度器
-- 重新拉起、跳过已终态 query 只跑剩余。resume_count 记录已续跑次数,防病态任务无限循环:
-- 达到上限(scheduler.maxTaskResumes)才真正 fail+退费。
-- ============================================================================
ALTER TABLE metric_tasks
  ADD COLUMN resume_count TINYINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '任务被中断后自动续跑的次数;达上限才标失败退费(迁移0159)'
    AFTER error;
