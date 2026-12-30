ALTER TABLE `batch_tasks`
  DROP COLUMN `rewrite_prompt_content`,
  DROP COLUMN `rewrite_prompt_version`,
  DROP COLUMN `optimize_for_llm`;
