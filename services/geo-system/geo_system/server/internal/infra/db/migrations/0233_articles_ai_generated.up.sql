-- 0233 · 文章来源展示标志持久化（默认手动，历史 AI 文章保持不变）
--
-- 此前 articles.ai_generated 由后端按 model_snapshot != '' 动态派生。
-- 改为落库字段且默认 0（手动）：历史 model_snapshot 非空的文章统一回填为 1（保持显示 AI），
-- 上线后新创建的文章（含 AI 生成与手动创建）均默认 0（显示手动）。
ALTER TABLE `articles`
  ADD COLUMN `ai_generated` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '来源展示标志:1=AI,0=手动(默认手动)'
    AFTER `token_completion`;

-- 历史 AI 文章回填为 1，保持历史展示不变；历史手动文章保持默认 0。
UPDATE `articles`
SET `ai_generated` = 1
WHERE `model_snapshot` <> '';
