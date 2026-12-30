package pricing

import "gorm.io/gorm"

// node_sync.go 中心↔节点 定价规则同步:
//   - 节点本地算「客户应付价(含代理对客户加价)」需要该代理的定价规则(媒体差价 + 算力档),
//     但这些规则由代理/超管在【中心】配置。节点启动/周期 从中心拉取并 upsert 到本地,
//     使 ResolveMediaPrice/ResolveCreditConsume 在节点上能算出非零加价(custMk)。
//   - 中心用 ExportForNode 导出某代理相关规则;节点用 ImportForNode upsert。

// ExportForNode 只导出该代理【自己配置的】定价规则:媒体差价(scope=agent, target=agent_customer)
// 与算力客户价(level=agent_customer)。
//
// 【严禁下发】平台成本(LevelCost)与平台对该代理的进货加价(ScopePlatform/LevelAgent)规则——
// 否则代理(掌控节点本地库)能反推平台成本与平台利润。代理的「批发价(成本)」改由资源接口以
// 合并后的单一价返回(见 MediaResources),节点只在其上叠加自己的客户加价,看不到 base/agentMk 拆分。
func (s *Service) ExportForNode(agentID int64) ([]PricingRule, []CreditPricing, error) {
	var rules []PricingRule
	if err := s.db.
		Where("scope = ? AND scope_id = ?", ScopeAgent, agentID).
		Find(&rules).Error; err != nil {
		return nil, nil, err
	}
	// 算力档:代理客户价(LevelAgentCustomer,客户应付)+ 代理批发价(LevelAgent,代理的成本)。
	// LevelAgent 是代理自己付给平台的批发价(可见,代理本就按此被扣);严禁下发 LevelCost(平台成本)。
	var prices []CreditPricing
	if err := s.db.
		Where("level IN ? AND scope_id = ?", []string{LevelAgentCustomer, LevelAgent}, agentID).
		Find(&prices).Error; err != nil {
		return nil, nil, err
	}
	return rules, prices, nil
}

// ImportForNode 节点 upsert 从中心拉来的规则(按业务唯一键去重),覆盖本地同键值。
func (s *Service) ImportForNode(rules []PricingRule, prices []CreditPricing) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 防御:节点绝不该持有平台成本/进货加价规则(防泄露平台利润 + 防 ResolveMediaPrice 双算 agentMk +
		// 清理早期版本同步残留)。代理的「批发价(成本)」只经资源接口合并价/LevelAgent 单值体现。
		if e := tx.Where("scope = ?", ScopePlatform).Delete(&PricingRule{}).Error; e != nil {
			return e
		}
		if e := tx.Where("level = ?", LevelCost).Delete(&CreditPricing{}).Error; e != nil {
			return e
		}

		// 以中心为权威同步「对客户层」(scope=agent/target=agent_customer 媒体差价 + level=agent_customer 算力档):
		// 代理在节点清空某媒体差价/某动作客户价时,中心物理删行 → ExportForNode 不再返回该条;若只 upsert 不删,
		// 本地残留旧加价会让客户被按已废弃差价超额收费。故先删除本次中心未返回的本地残留,再下方 upsert。
		// 节点本地该层仅属本节点代理(scope_id=nodeAgentID),按"不在本次导入集合即删"安全。
		keepRule := make(map[int64]struct{}, len(rules)) // scope=agent/target=agent_customer 的 scope_id
		for i := range rules {
			if rules[i].Scope == ScopeAgent && rules[i].Target == LevelAgentCustomer {
				keepRule[rules[i].ScopeID] = struct{}{}
			}
		}
		var localCustRules []PricingRule
		if e := tx.Where("scope = ? AND target = ?", ScopeAgent, LevelAgentCustomer).Find(&localCustRules).Error; e != nil {
			return e
		}
		for _, lr := range localCustRules {
			if _, ok := keepRule[lr.ScopeID]; !ok {
				if e := tx.Where("scope = ? AND scope_id = ? AND target = ?", ScopeAgent, lr.ScopeID, LevelAgentCustomer).
					Delete(&PricingRule{}).Error; e != nil {
					return e
				}
			}
		}
		type priceKey struct {
			action  string
			scopeID int64
		}
		keepPrice := make(map[priceKey]struct{}, len(prices))
		for i := range prices {
			if prices[i].Level == LevelAgentCustomer {
				keepPrice[priceKey{prices[i].Action, prices[i].ScopeID}] = struct{}{}
			}
		}
		var localCustPrices []CreditPricing
		if e := tx.Where("level = ?", LevelAgentCustomer).Find(&localCustPrices).Error; e != nil {
			return e
		}
		for _, lp := range localCustPrices {
			if _, ok := keepPrice[priceKey{lp.Action, lp.ScopeID}]; !ok {
				if e := tx.Where("action = ? AND level = ? AND scope_id = ?", lp.Action, LevelAgentCustomer, lp.ScopeID).
					Delete(&CreditPricing{}).Error; e != nil {
					return e
				}
			}
		}

		for i := range rules {
			r := rules[i]
			var ex PricingRule
			err := tx.Where("scope = ? AND scope_id = ? AND target = ?", r.Scope, r.ScopeID, r.Target).First(&ex).Error
			switch {
			case err == nil:
				if e := tx.Model(&ex).Update("tiers_json", r.TiersJSON).Error; e != nil {
					return e
				}
			case err == gorm.ErrRecordNotFound:
				if e := tx.Create(&PricingRule{Scope: r.Scope, ScopeID: r.ScopeID, Target: r.Target, TiersJSON: r.TiersJSON}).Error; e != nil {
					return e
				}
			default:
				return err
			}
		}
		for i := range prices {
			p := prices[i]
			var ex CreditPricing
			err := tx.Where("action = ? AND level = ? AND scope_id = ?", p.Action, p.Level, p.ScopeID).First(&ex).Error
			switch {
			case err == nil:
				if e := tx.Model(&ex).Update("amount", p.Amount).Error; e != nil {
					return e
				}
			case err == gorm.ErrRecordNotFound:
				if e := tx.Create(&CreditPricing{Action: p.Action, Level: p.Level, ScopeID: p.ScopeID, Amount: p.Amount}).Error; e != nil {
					return e
				}
			default:
				return err
			}
		}
		return nil
	})
}
