-- LLM provider 增加单次输出 token 上限配置 max_tokens。
-- 所有 LLM 调用从此读 provider 配置(llm.resolveMaxTokens 作为权威输出上限),
-- 不再在各调用点散落硬编码;0 = 不限(底层 max_tokens 省略,用供应商 API 自身默认上限)。
ALTER TABLE api_providers ADD COLUMN max_tokens INT NOT NULL DEFAULT 0 AFTER multimodal;

-- 存量 LLM provider 回填 200000(沿用既定的统一输出上限,部署后行为不变);
-- 之后在「AI Provider」配置页按各模型真实输出上限逐个调整即可。
UPDATE api_providers SET max_tokens = 200000 WHERE kind = 'llm';
