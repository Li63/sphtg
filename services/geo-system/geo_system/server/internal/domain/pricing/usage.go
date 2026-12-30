package pricing

import (
	"errors"
	"time"
)

// CustomerUsage 某客户(企业)在某时间段的用量/消费汇总(权威来源 revenue_shares)。
type CustomerUsage struct {
	PayerTenantID    int64 `json:"tenant_id"`
	Articles         int64 `json:"articles"`
	Images           int64 `json:"images"`
	Metrics          int64 `json:"metrics"`
	MediaPublishes   int64 `json:"media_publishes"`
	GrossCents       int64 `json:"gross_cents"`        // 客户消费总额(分,已净退款)
	GrossCredits     int64 `json:"gross_credits"`      // 客户消耗算力值(已净退款)
	AgentProfitCents int64 `json:"agent_profit_cents"` // 代理从该客户赚取的差价(分)
}

// ConsumeByAgent 按客户聚合本代理名下消费(revenue_shares.agent_tenant_id=代理,无需 join)。
// payerTenantID>0 时只统计该客户;from/to 为 nil 时不限时间(to 为开区间上界)。
// 退款行(event_type 形如 *_refund,金额为负)在 SUM 中自然抵扣金额;件数只计正向事件。
func (s *Service) ConsumeByAgent(agentTenantID, payerTenantID int64, from, to *time.Time) ([]CustomerUsage, error) {
	if agentTenantID <= 0 {
		return nil, errors.New("agent required")
	}
	q := s.db.Model(&RevenueShare{}).
		Select(
			"payer_tenant_id, "+
				"SUM(CASE WHEN event_type = 'credit_article' THEN 1 ELSE 0 END) AS articles, "+
				// 图片数含「生成 + 标注」(标注单列了独立分账事件,但用量「图片数」仍合计两者,避免拆分后既有用量统计骤降)。
				"SUM(CASE WHEN event_type IN ('credit_image','credit_image_annotate') THEN 1 ELSE 0 END) AS images, "+
				"SUM(CASE WHEN event_type = 'credit_metric' THEN 1 ELSE 0 END) AS metrics, "+
				"SUM(CASE WHEN event_type = 'media_publish' THEN 1 ELSE 0 END) AS media_publishes, "+
				"SUM(gross_cents) AS gross_cents, "+
				"SUM(gross_credits) AS gross_credits, "+
				"SUM(agent_profit_cents) AS agent_profit_cents").
		Where("agent_tenant_id = ?", agentTenantID)
	if payerTenantID > 0 {
		q = q.Where("payer_tenant_id = ?", payerTenantID)
	}
	if from != nil {
		q = q.Where("created_at >= ?", *from)
	}
	if to != nil {
		q = q.Where("created_at < ?", *to)
	}
	var rows []CustomerUsage
	if err := q.Group("payer_tenant_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
