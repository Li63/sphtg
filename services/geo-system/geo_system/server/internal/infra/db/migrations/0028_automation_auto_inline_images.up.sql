-- 0028_automation_auto_inline_images.up.sql
--
-- 自动任务模板增加 auto_inline_images 开关。
--
-- 语义:
--   - 0(默认):关闭,模板生成的文章只有正文,与历史行为一致
--   - 1:打开后 executor 在 generation.Req 里把 AutoInline 置 true,LLM 在文章里输出
--       ![描述](inline://N) 占位符;生成成功后 executor 扫描占位符为每个 N 提交一个
--       imagejob.SceneArticleInline 任务,worker 跑完会把占位符替换成本地生图 URL。
--
-- 默认关闭的考虑:正文插图会显著抬高生图额度消耗(单篇文章 2-4 张),
-- 与 auto_cover 一样,需要企业管理员显式打开。

ALTER TABLE `automation_templates`
  ADD COLUMN `auto_inline_images` TINYINT(1) NOT NULL DEFAULT 0
      COMMENT '是否在生成的文章正文里自动插入 AI 配图;0=关闭,1=开启'
      AFTER `auto_cover`;
