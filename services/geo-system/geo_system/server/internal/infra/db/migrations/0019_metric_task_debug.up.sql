-- 给测效果任务加 debug 字段 + 新增 Ask 流程中间快照表。
--
-- 开 debug 后,Ask worker 在五个关键节点写一张截图到 metric_task_query_snapshots:
--   navigated   导航到 HomeURL 之后
--   input_ready 输入框出现之后
--   sent        消息发出之后
--   streaming   流式响应中途(首次内容稳定时)
--   done|error  Ask 正常返回 / 任一错误路径
--
-- 用途:诊断"任务跑了 244s 标'完成'但答复为空 + 截图 broken"这类失败,
-- 客户在任务详情页能看到中间每一步的真实画面,直接定位卡在哪一步。
ALTER TABLE `metric_tasks`
  ADD COLUMN `debug_enabled` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '是否启用调试模式(客户勾选),开启后 Ask 写中间快照';

CREATE TABLE IF NOT EXISTS `metric_task_query_snapshots` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `query_id` BIGINT NOT NULL,
  `task_id` BIGINT NOT NULL,
  `stage` VARCHAR(32) NOT NULL COMMENT 'navigated/input_ready/sent/streaming/done/error',
  `screenshot_path` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '相对 task 截图目录的文件名',
  `url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '截图时 chromium 当前 URL',
  `note` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '阶段附加信息(done 时记答复长度,error 时记报错)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_query_id` (`query_id`),
  KEY `idx_task_id` (`task_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
  COMMENT='Ask 流程中间快照(debug 模式专用)';
