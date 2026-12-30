-- 0197 · 批量文章二次优化快照
--
-- 同一批文章必须使用提交时锁定的同一版平台提示词。正文只在 batch_tasks
-- 保存一份，避免最多 1000 条 Redis job 重复携带最长 20000 字的提示词。
ALTER TABLE `batch_tasks`
  ADD COLUMN `optimize_for_llm` TINYINT NOT NULL DEFAULT 0
    COMMENT '1=本批每篇文章执行平台托管的二次全文优化' AFTER `model`,
  ADD COLUMN `rewrite_prompt_version` INT NOT NULL DEFAULT 0
    COMMENT '本批锁定的文章二次优化提示词版本' AFTER `optimize_for_llm`,
  ADD COLUMN `rewrite_prompt_content` MEDIUMTEXT NULL
    COMMENT '本批锁定的文章二次优化提示词正文;仅服务端使用' AFTER `rewrite_prompt_version`;
