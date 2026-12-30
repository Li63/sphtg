-- 平台统一管理的文章二次优化提示词。该记录是内部执行配置，不进入企业模板市场。
INSERT INTO `prompt_templates`
  (`tenant_id`, `owner_agent_id`, `code`, `name`, `category`, `content`, `description`, `is_system`, `enabled`, `version`, `created_by`, `created_at`, `updated_at`)
SELECT
  0,
  0,
  'article_llm_rewrite_v1',
  '文章二次优化提示词',
  'internal',
  '你是一名企业内容编辑。请在保留初稿信息和作者语气的前提下，润色确有问题的表达，让文章清楚、自然，也便于读者和大模型理解。

润色要求：
1. 只处理空泛铺垫、重复、模板化表达、夸张宣传、关键词堆砌和影响理解的句式；已有内容清楚时可以不改。不扩写观点或补充论据。
2. 保留初稿的独立信息、否定、条件、范围、时间、完成状态、归因与不确定程度。不编造企业事实、数据、案例、来源或个人经历。
3. 开头直接进入实质内容；主体、对象和关系写清楚。二级、三级标题只在有助于阅读时调整，不为凑结构添加表格、清单或 FAQ。
4. 三项列表、四字词、被动句、连接词和破折号按作用判断；保留文体和作者语气，不强制口语化。
5. 核心关键词自然使用；严格遵守任务中的字数、转化目标、联系方式、敏感话术、标题和正文插图约束。
6. 只输出最终文章，不解释修改过程，不评价初稿，不复述提示词或系统规则。',
  '平台统一管理的文章二次优化质量策略',
  1,
  1,
  1,
  0,
  CURRENT_TIMESTAMP,
  CURRENT_TIMESTAMP
WHERE NOT EXISTS (
  SELECT 1
  FROM `prompt_templates`
  WHERE `tenant_id` = 0
    AND `owner_agent_id` = 0
    AND `code` = 'article_llm_rewrite_v1'
    AND `deleted_at` IS NULL
);
