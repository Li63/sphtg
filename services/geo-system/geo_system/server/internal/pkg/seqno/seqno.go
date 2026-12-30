// Package seqno 为「每租户展示序号 seq_no」提供原子分配。
//
// 背景:业务表主键 id 全局自增,企业在列表里看到的不是「本企业第几条」。
// 我们给业务表加一个【每租户独立递增】的 seq_no 仅供展示(业务 / 外键 / API 仍用 id)。
//
// 分配方式(并发安全、绝不重号):
//
//	INSERT INTO tenant_seq_counters (tenant_id, entity, seq) VALUES (?, ?, LAST_INSERT_ID(1))
//	  ON DUPLICATE KEY UPDATE seq = LAST_INSERT_ID(seq + 1);
//	SELECT LAST_INSERT_ID();
//
// 原理:
//   - upsert 命中计数器行时持有该行排它锁直到事务提交,同租户并发插入会串行化 → 不重号。
//   - LAST_INSERT_ID(expr) 把会话的 last_insert_id 置为 expr 并返回;首次插入用 1,后续用 seq+1。
//   - LAST_INSERT_ID() 是连接级状态,GORM 默认把单条 Create 包在事务里(BeforeCreate 收到的 tx
//     就是该事务),Exec 与随后的 Raw 跑在同一连接 → 读到的就是本次分配值。
//
// 用法:在各 model 的 BeforeCreate 钩子里调用,见 pkg/seqno 的调用方。
package seqno

import (
	"errors"

	"gorm.io/gorm"
)

// 各业务表的 entity 常量(= 表名),与迁移 0090 回填时写入计数器的 entity 一致。
const (
	EntityArticles                 = "articles"
	EntityBatchTasks               = "batch_tasks"
	EntityKeywordGroups            = "keyword_groups"
	EntityKeywordTargets           = "keyword_targets"
	EntityKnowledgeItems           = "knowledge_items"
	EntityPromptTemplates          = "prompt_templates"
	EntityAutomationTemplates      = "automation_templates"
	EntityConversionGoals          = "conversion_goals"
	EntityMetricTasks              = "metric_tasks"
	EntityLeads                    = "leads"
	EntitySensitiveTemplates       = "sensitive_phrase_templates"
	EntityArticleRules             = "article_rule_templates"
	EntityArticleRuleCats          = "article_rule_categories"
	EntityKnowledgeQnr             = "knowledge_questionnaires"
	EntityCustomSites              = "custom_site_configs"
	EntityPromptTplCats            = "prompt_template_categories"
	EntityStationGroupPublishTasks = "station_group_publish_tasks"
)

// AllEntities 列出所有带 seq_no 的业务表(= 表名)。供需要按实体批处理的场景复用,
// 例如 node 数据导入后按实际数据回种 tenant_seq_counters。entity 串恒等于其表名。
var AllEntities = []string{
	EntityArticles, EntityBatchTasks, EntityKeywordGroups, EntityKeywordTargets,
	EntityKnowledgeItems, EntityPromptTemplates, EntityAutomationTemplates,
	EntityConversionGoals, EntityMetricTasks, EntityLeads,
	EntitySensitiveTemplates, EntityArticleRules, EntityArticleRuleCats, EntityKnowledgeQnr,
	EntityCustomSites, EntityPromptTplCats, EntityStationGroupPublishTasks,
}

// Next 原子分配 tenant 下 entity 的下一个展示序号。tx 必须是当前写入所在的 *gorm.DB
// (BeforeCreate 钩子传入的 tx,或显式事务),以保证 Exec 与 LAST_INSERT_ID 读取同连接。
func Next(tx *gorm.DB, tenantID int64, entity string) (int64, error) {
	if tx == nil {
		return 0, errors.New("seqno: tx required")
	}
	if tenantID <= 0 {
		return 0, errors.New("seqno: tenant_id required")
	}
	if entity == "" {
		return 0, errors.New("seqno: entity required")
	}
	if err := tx.Exec(
		"INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) VALUES (?, ?, LAST_INSERT_ID(1)) "+
			"ON DUPLICATE KEY UPDATE `seq` = LAST_INSERT_ID(`seq` + 1)",
		tenantID, entity,
	).Error; err != nil {
		return 0, err
	}
	var seq int64
	if err := tx.Raw("SELECT LAST_INSERT_ID()").Scan(&seq).Error; err != nil {
		return 0, err
	}
	return seq, nil
}

// Assign 是给 BeforeCreate 钩子用的便捷封装:仅当 *cur==0 时才分配并写回 *cur。
// tenantID<=0 时静默跳过(不报错,交由后续业务校验),避免在某些无租户上下文的内部写入里炸掉。
func Assign(tx *gorm.DB, cur *int64, tenantID int64, entity string) error {
	if cur == nil || *cur != 0 || tenantID <= 0 {
		return nil
	}
	n, err := Next(tx, tenantID, entity)
	if err != nil {
		return err
	}
	*cur = n
	return nil
}
