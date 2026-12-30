-- ============================================================================
-- 0162 · GEO 体检报告改为「售前模式」。
--
-- 产品定调(2026-07-09):体检报告是【售前】给潜在客户出的报告 —— 此时对方还不是
-- 平台客户,没有企业资料、没有已登录的测评账号、更不该消耗任何企业的算力。因此:
--   - 体检对象改为运营方手填的「公司/品牌词 + 行业」,不再绑定 organizations 里的企业;
--   - 执行用的 AI 账号改为发起方【自己】登录维护的账号池(中心超管/节点=tenant_id 0,
--     中心代理=其代理组织 id;复用 metric 的账号体系与交互式登录,只是归属换成发起方);
--   - 体检任务(metric_tasks)也建在发起方名下:非企业租户的任务跳过企业认证/测评开关
--     门禁且不计费(售前工具,授权代理与超管本就是被信任的发起方)。
--
-- 超管/节点的账号池归属在一个懒创建的内部组织(org_type='internal',名称
-- __presales_checkup_ops__):tenant_id=0 在 platform_accounts 里是「平台公共池」的保留
-- 语义(Save/List 都按公共池处理),不能挪用;内部组织是 >0 的真实 org,metric 全链路零特判。
--
-- 本迁移只动 geo_checkups:
--   - industry:行业快照(问法限定 + 报告回显);
--   - customer_tenant_id:售前模式恒 0(无目标企业);>0 仅为 0158 旧版遗留数据;
--   - agent_tenant_id:语义升级为「发起方操作租户」= metric 任务归属租户
--     (中心代理=代理 org id;超管/节点=内部售前工作台 org id;0 仅为 0158 旧版超管发起的遗留)。
-- ============================================================================
ALTER TABLE `geo_checkups`
  ADD COLUMN `industry` VARCHAR(60) NOT NULL DEFAULT ''
    COMMENT '本次体检使用的行业快照(可空;只影响「和同行比」探针问法的限定)'
    AFTER `brand_name`,
  MODIFY COLUMN `agent_tenant_id` BIGINT NOT NULL
    COMMENT '发起方操作租户=体检任务归属租户:中心代理=代理org id;超管/节点=内部售前工作台org id;0=0158旧版超管发起遗留',
  MODIFY COLUMN `customer_tenant_id` BIGINT NOT NULL DEFAULT 0
    COMMENT '售前模式恒0(体检对象为手填公司,非平台企业);>0=0158旧版按企业体检的遗留记录';
