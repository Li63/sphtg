DELETE FROM `prompt_templates`
WHERE `tenant_id` = 0
  AND `owner_agent_id` = 0
  AND `code` = 'article_llm_rewrite_v1';
