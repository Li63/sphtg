DROP INDEX idx_prompt_templates_owner_agent ON prompt_templates;
ALTER TABLE prompt_templates DROP COLUMN owner_agent_id;
