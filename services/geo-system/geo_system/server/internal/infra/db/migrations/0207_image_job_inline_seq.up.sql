ALTER TABLE `image_gen_jobs`
  ADD COLUMN `inline_seq` VARCHAR(24) NOT NULL DEFAULT ''
  COMMENT 'article_inline 对应的 inline://N 序号;失败、取消或重启收尸时清理占位符'
  AFTER `related_id`;
