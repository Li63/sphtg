// outbox.go 媒体广场「节点订单回调转发」:中心把节点订单(命名空间 customer_order_id)的供应商
// 回调解密后入队此表,节点经 /api/v1/node/media/callbacks 拉取并应用到本地 publish_records。
//
// 解决的结构性缺口:供应商回调只打中心、而节点订单真实记录在节点本地、中心查不到。
// 节点懒轮询(SyncStaleOrders/RefreshOrder)仍作最终兜底,故本通道允许"尽力而为"。
package meiti

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

// NodeCallbackOutbox 一条待投递给节点的媒体回调事件(已解密,无供应商密钥)。
type NodeCallbackOutbox struct {
	ID           int64      `gorm:"primaryKey" json:"id"`
	ProviderID   int64      `gorm:"column:provider_id;not null" json:"provider_id"`
	LicenseID    int64      `gorm:"column:license_id;not null" json:"license_id"`
	LocalOrderID int64      `gorm:"column:local_order_id;not null" json:"local_order_id"`
	Event        string     `gorm:"column:event;size:40;not null" json:"event"`     // order_progress/receipt/refund/rewrite/rewrite_result
	StatusCode   int        `gorm:"column:status_code;not null" json:"status_code"` // 外部状态码;rewrite_result 时=改稿 type(1同意/2拒绝),rewrite 时=0
	Detail       string     `gorm:"column:detail;type:text" json:"detail"`          // 回链/退稿原因/改稿留言
	DeliveredAt  *time.Time `gorm:"column:delivered_at" json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
}

// TableName 固定表名(避免 gorm 默认复数化)。
func (NodeCallbackOutbox) TableName() string { return "meiti_node_callback_outbox" }

// enqueueNodeCallback 中心侧:把节点订单回调事件入队 outbox。
func (s *Service) enqueueNodeCallback(providerID, licenseID, localOrderID int64, event string, st *OrderStatusResult) error {
	if licenseID <= 0 || localOrderID <= 0 || st == nil {
		return errors.New("enqueueNodeCallback: 参数非法")
	}
	return s.db.Create(&NodeCallbackOutbox{
		ProviderID:   providerID,
		LicenseID:    licenseID,
		LocalOrderID: localOrderID,
		Event:        event,
		StatusCode:   st.Status,
		Detail:       st.Detail,
		CreatedAt:    time.Now(),
	}).Error
}

// PullNodeCallbacks 节点侧拉取:返回本 license 未投递的事件(id 升序,限 limit)。
// 顺带清理本 license 7 天前已投递的事件,防 outbox 无界增长。
func (s *Service) PullNodeCallbacks(licenseID int64, limit int) ([]NodeCallbackOutbox, error) {
	if licenseID <= 0 {
		return nil, errors.New("PullNodeCallbacks: license 非法")
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	_ = s.db.Where("license_id = ? AND delivered_at IS NOT NULL AND delivered_at < ?",
		licenseID, time.Now().Add(-7*24*time.Hour)).Delete(&NodeCallbackOutbox{}).Error
	var rows []NodeCallbackOutbox
	err := s.db.Where("license_id = ? AND delivered_at IS NULL", licenseID).
		Order("id ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// MarkNodeCallbacksDelivered 节点回执后标记已投递(限定本 license,防越权改他人事件)。
func (s *Service) MarkNodeCallbacksDelivered(licenseID int64, ids []int64) error {
	if licenseID <= 0 || len(ids) == 0 {
		return nil
	}
	now := time.Now()
	return s.db.Model(&NodeCallbackOutbox{}).
		Where("license_id = ? AND id IN ?", licenseID, ids).
		Update("delivered_at", &now).Error
}

// PurgeStaleNodeCallbacks 中心 cron 兜底:删除 created_at 早于 d 之前的 outbox 行(无论是否已投递)。
// PullNodeCallbacks 内的清理只覆盖"在线节点已投递"的行;离线/吊销 license 的未投递孤儿行(永不被 pull)
// 靠此兜底 TTL 防无界堆积。懒轮询 getOrderStatus 是订单状态最终兜底,故过期未投递事件可直接删。
func (s *Service) PurgeStaleNodeCallbacks(d time.Duration) (int64, error) {
	res := s.db.Where("created_at < ?", time.Now().Add(-d)).Delete(&NodeCallbackOutbox{})
	return res.RowsAffected, res.Error
}

// ApplyCallback 节点侧:把中心转发来的(已解密)回调事件应用到本地订单。不需供应商密钥;
// localOrderID 为节点本地 record id。按 event 分派(本地无此订单一律返回 gorm.ErrRecordNotFound 供调用方 drop):
//   - rewrite:改稿留言(detail=留言内容)→ appendRewrite(message)
//   - rewrite_result:改稿结果(statusCode=type,1 同意/2 拒绝)→ appendRewrite(result)+updateRewriteStatus
//   - 其余(order_progress/receipt/refund):状态更新(statusCode+detail)→ applyExternalStatus
//     (已退稿会触发本地退款冲销 RefundByRef,按 ref 幂等)。
//
// 幂等性:status 三类经 applyExternalStatus 为覆盖写、幂等;rewrite 两类经 appendRewrite 是 INSERT,
// at-least-once 重投(节点崩在 apply 与 ack 之间,或 ack 失败)会重复一条改稿留言——罕见且仅 UI 观感,
// 不影响订单状态/资金。若要根除可给 meiti_rewrite_messages 加来源事件唯一键改 INSERT IGNORE。
func (s *Service) ApplyCallback(providerID int64, event string, localOrderID int64, statusCode int, detail string) error {
	if localOrderID <= 0 {
		return errors.New("ApplyCallback: order id 非法")
	}
	switch event {
	case "rewrite":
		return s.applyRewriteIn(providerID, localOrderID, RewriteKindMessage, detail, "")
	case "rewrite_result":
		content, rwStatus := "上游已同意改稿", "agreed"
		if statusCode == 2 {
			content, rwStatus = "上游已拒绝改稿", "rejected"
		}
		return s.applyRewriteIn(providerID, localOrderID, RewriteKindResult, content, rwStatus)
	default:
		return s.applyExternalStatusForProvider(providerID, localOrderID, &OrderStatusResult{Status: statusCode, Detail: detail})
	}
}

// applyRewriteIn 节点侧写入一条上游改稿留言/结果;校验订单存在(无单返回 not-found,供 loop drop)。
func (s *Service) applyRewriteIn(providerID, recID int64, kind, content, rewriteStatus string) error {
	tenantID, ok, providerOK := s.recordTenantForProvider(providerID, recID)
	if !ok {
		return gorm.ErrRecordNotFound
	}
	if !providerOK {
		return errors.New("回调平台与订单平台不匹配")
	}
	s.appendRewrite(recID, tenantID, RewriteIn, kind, content)
	if rewriteStatus != "" {
		s.updateRewriteStatus(recID, rewriteStatus)
	}
	return nil
}
