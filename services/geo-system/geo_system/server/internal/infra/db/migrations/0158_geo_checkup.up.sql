-- ============================================================================
-- 0158 · GEO 体检报告(代理给名下企业做的严格版 AI 测评)。
--
-- 代理(两类:中心代理 agent 端 / 节点代理 admin 端;中心超管亦可对直属客户使用)在后台
-- 对某企业一键发起「GEO 体检」:以该企业身份创建一个 branded(口碑)测评任务,提问词是
-- 固定的严格负面探针(「XX 怎么样 / 靠谱吗 / 是不是骗局 / 口碑优缺点 / 和同行比」),
-- 跑完后按回答文本做确定性负面标记扫描,给出负面等级三期定级(参照产品「负面防御」):
--   预防期=没扫到负面 → 提前用正面内容占满品牌词首屏抢占位;
--   稀释期=有零星轻负面 → 批量产正面内容把负面往下压挤出首屏;
--   反击期=有严重/恶意负面 → 逐条正面澄清+官方发声+必要时法务。
--
-- geo_checkup_enabled:代理能力位(仅 org_type='agent' 有意义,默认 0=未开通),由中心超管
-- 在「代理管理」逐代理授予 —— 该功能默认不是所有代理都能用。节点代理/中心超管走 admin 端
-- 不受此位约束(节点=买断部署的运营方;超管=平台自身)。
--
-- geo_checkups:体检发起记录,把 发起方(代理)↔ 目标企业 ↔ 复用的 metric_tasks 任务 连起来,
-- 供代理端列史/查最新;体检的执行与报告完全复用 metric 域(任务/查询/报告/PDF/代入查看)。
-- ============================================================================
ALTER TABLE organizations
  ADD COLUMN geo_checkup_enabled TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '代理能力位:GEO体检报告;1=已授权 0=未授权(默认);仅 org_type=agent 有意义;中心超管在代理管理授予'
    AFTER selfmedia_agent_enabled;

CREATE TABLE IF NOT EXISTS `geo_checkups` (
  `id`                 BIGINT       NOT NULL AUTO_INCREMENT,
  `agent_tenant_id`    BIGINT       NOT NULL COMMENT '发起方:中心代理的 organizations.id;节点/超管发起=0',
  `customer_tenant_id` BIGINT       NOT NULL COMMENT '目标企业 organizations.id(任务归属租户)',
  `task_id`            BIGINT       NOT NULL COMMENT '复用的 metric_tasks.id(branded 严格体检任务)',
  `brand_name`         VARCHAR(120) NOT NULL DEFAULT '' COMMENT '本次体检使用的品牌词快照',
  `created_by`         BIGINT       NOT NULL DEFAULT 0 COMMENT '发起人 user id',
  `created_at`         DATETIME     NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_gc_agent` (`agent_tenant_id`),
  KEY `idx_gc_customer` (`customer_tenant_id`),
  KEY `idx_gc_task` (`task_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='GEO体检发起记录(代理↔企业↔metric任务)';
