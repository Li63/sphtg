-- ============================================================================
-- 0115 · organizations 新增「企业选用的 LLM 模型」llm_provider_id。
--
-- 平台在 api_providers(tenant_id=0 公共池)配置多个 LLM 模型;企业可在门户(公告按钮旁的模型
-- 切换器)选用其中之一。llm_provider_id 即所选 api_providers.id;0=用平台默认(按 priority 自动选)。
-- 所选模型被平台删除/禁用时,LLM 选择层自动回落平台默认池(SelectByID 失败 → SelectActive)。
--
-- 作用范围:仅内容生成类 API(文章生成 / 标题优化 / AI 客服等);AI 测评走浏览器抓真站,不受影响。
-- 节点:节点本地 organizations 同列存的是「中心 provider id」(节点经联邦拉中心模型列表供选),
-- LLM 调用时把该 id 透传给中心,由中心 SelectByID 履约(密钥不下发)。
-- 默认 0:存量企业一律回落平台默认,行为与升级前完全一致(向后兼容)。
-- ============================================================================
ALTER TABLE `organizations`
  ADD COLUMN `llm_provider_id` BIGINT NOT NULL DEFAULT 0
    COMMENT '企业选用的LLM模型(api_providers.id,平台公共池);0=平台默认(按优先级自动);被删/禁用自动回落' AFTER `metric_enabled`;
