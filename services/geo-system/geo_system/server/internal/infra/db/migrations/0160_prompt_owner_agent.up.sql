-- 0160 中心代理的「提示词模板中心」:prompt_templates 增加归属代理维度。
--
-- owner_agent_id:0=平台(超管系统模板,现状全部行);>0=中心代理自建模板(值=代理的 orgs.id,
-- 与 orgs.parent_agent_id 同一 id 空间)。代理自建模板 tenant_id=0 + owner_agent_id=代理id,
-- 仅对该代理名下企业的「模板中心」可见/可拉取;联邦下发节点仅限 owner_agent_id=0 的平台模板。
-- 节点库该列恒 0(节点代理的自建模板就是节点库的 tenant_id=0,不需要该维度)。
ALTER TABLE prompt_templates
    ADD COLUMN owner_agent_id BIGINT NOT NULL DEFAULT 0 AFTER tenant_id;

-- 模板中心列表按 (tenant_id=0, owner_agent_id IN (0, 本企业代理), enabled=1) 查询。
CREATE INDEX idx_prompt_templates_owner_agent ON prompt_templates (tenant_id, owner_agent_id);
