-- 修历史 metric_queries.screenshot_path 误存绝对路径的问题。
--
-- 背景:scheduler.go 在 SetQueryDone 时把 res.ScreenshotPath 透传给 repo,
-- 而该字段是 prober 写文件用的**绝对路径**(/www/.../storage/.../1234/foo.png 或
-- C:\path\1234\foo.png)。DB 字段语义本应是**相对路径** "<taskID>/<filename>"——
-- portal 的 /screenshots/:filename handler 按 filename 在 shotRoot/<taskID>/ 下查。
-- 错的存法导致主截图前端展示 broken icon。代码侧已修(2026-05-23),这条 migration
-- 把历史失败任务的 SetQueryFailed 不影响,但成功任务 SetQueryDone 的 path 全是错的。
--
-- 提取规则:在 path 里取最后两段(taskID/filename),用 SUBSTRING_INDEX 两次。
-- 仅处理 path 以 '/' 开头(Linux 绝对) 或 包含 ':\' 或 ':/'(Windows 绝对) 的行;
-- 已经是相对路径(没分隔符前缀)的不动,保证幂等可重跑。
--
-- 注意:Windows 路径用反斜杠 \,但绝大多数生产部署在 Linux,REGEXP 主要拦 '/' 开头。
UPDATE `metric_queries`
SET `screenshot_path` = CONCAT(
    SUBSTRING_INDEX(SUBSTRING_INDEX(REPLACE(`screenshot_path`, '\\', '/'), '/', -2), '/', 1),
    '/',
    SUBSTRING_INDEX(REPLACE(`screenshot_path`, '\\', '/'), '/', -1)
  )
WHERE `screenshot_path` <> ''
  AND (
    `screenshot_path` LIKE '/%'         -- Linux 绝对路径
    OR `screenshot_path` LIKE '_:/%'    -- Windows 正斜杠 (如 C:/foo)
    OR `screenshot_path` LIKE '_:\\%'   -- Windows 反斜杠 (如 C:\foo)
  );
