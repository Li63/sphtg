// refund_outbox.go 节点 fed 退款的持久化重试 outbox(pricing_refund_outbox,迁移 0178)。
//
// 旧病:节点回中心的退款(serve-time 预扣冲销 / 代理批发冲销)失败只记一行 warn 即吞掉 ——
// 中心短暂故障窗口内的退款就永久丢失,代理被少退。中心侧退款按 (action, ref) 幂等、
// 可安全重复调用,所以正确姿势是失败落盘、后台按退避重试直至成功。
//
// 仅节点模式生效(fed 退款只存在于节点);(action, ref_id) 唯一,重复入队幂等刷新。
package pricing

import (
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// RefundOutboxRow 一笔待重试的 fed 退款。
type RefundOutboxRow struct {
	ID        int64      `gorm:"primaryKey"`
	Action    string     `gorm:"size:64;not null"`
	RefID     int64      `gorm:"not null"`
	Attempts  int        `gorm:"not null;default:0"`
	NextRetry *time.Time `gorm:"column:next_retry_at"`
	LastError string     `gorm:"size:500;not null;default:''"`
	Done      int8       `gorm:"not null;default:0"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (RefundOutboxRow) TableName() string { return "pricing_refund_outbox" }

// enqueueRefundOutbox 把失败的退款落盘等待重试(best-effort:落盘失败只能记日志,
// 但相比旧版"直接吞",绝大多数瞬时故障已被兜住)。同 (action, ref_id) 已存在则只刷新错误与重试时间。
//
// action 两种形态:
//   - "local:<refType>" → 本地账本冲销重试(refundLocalByRef;中心/节点两形态都可能用到);
//   - 其它              → 节点回中心的 fed 退款桶(fed.Refund)。
func (s *Service) enqueueRefundOutbox(action string, refID int64, cause error) {
	if refID <= 0 {
		return
	}
	msg := ""
	if cause != nil {
		msg = cause.Error()
		if r := []rune(msg); len(r) > 500 {
			msg = string(r[:500])
		}
	}
	next := time.Now().Add(time.Minute)
	row := RefundOutboxRow{Action: action, RefID: refID, LastError: msg, NextRetry: &next}
	if err := s.db.Create(&row).Error; err != nil {
		if strings.Contains(err.Error(), "Duplicate entry") {
			// 已在队:未完成行刷新错误即可;已完成(done=1)不动 —— 说明此前已退成功,本次调用是幂等重复。
			_ = s.db.Model(&RefundOutboxRow{}).
				Where("action = ? AND ref_id = ? AND done = 0", action, refID).
				Updates(map[string]any{"last_error": msg, "next_retry_at": next}).Error
			return
		}
		s.log.Error("pricing: enqueue refund outbox failed (refund may be lost, needs manual reconcile)",
			zap.String("action", action), zap.Int64("ref_id", refID), zap.Error(err))
	}
}

// refundOutboxBackoff 第 attempts 次失败后的重试间隔(1m/5m/15m/1h/4h,封顶 4h 长期重试)。
func refundOutboxBackoff(attempts int) time.Duration {
	steps := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour}
	if attempts < 0 {
		attempts = 0
	}
	if attempts >= len(steps) {
		return steps[len(steps)-1]
	}
	return steps[attempts]
}

// StartRefundOutbox 启动退款重试 loop(中心/节点都启:local: 行两形态都会产生;fed 行仅节点)。幂等。
func (s *Service) StartRefundOutbox() {
	if s.refundOutboxStop != nil {
		return
	}
	s.refundOutboxStop = make(chan struct{})
	stop := s.refundOutboxStop
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("pricing: refund outbox loop panicked (stopped)", zap.Any("panic", r))
			}
		}()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.tickRefundOutbox()
			}
		}
	}()
	s.log.Info("pricing: refund outbox loop started")
}

// StopRefundOutbox 停止退款重试 loop(幂等)。
func (s *Service) StopRefundOutbox() {
	if s.refundOutboxStop != nil {
		close(s.refundOutboxStop)
		s.refundOutboxStop = nil
	}
}

// tickRefundOutbox 单轮:取到期未完成行逐条重试。中心退款按 ref 幂等,偶发的双发无资金风险。
func (s *Service) tickRefundOutbox() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("pricing: refund outbox tick panicked (recovered)", zap.Any("panic", r))
		}
	}()
	var rows []RefundOutboxRow
	if err := s.db.Where("done = 0 AND (next_retry_at IS NULL OR next_retry_at <= ?)", time.Now()).
		Order("id ASC").Limit(20).Find(&rows).Error; err != nil {
		s.log.Warn("pricing: scan refund outbox failed", zap.Error(err))
		return
	}
	for _, row := range rows {
		var err error
		switch {
		case strings.HasPrefix(row.Action, "local:"):
			err = s.refundLocalByRef(strings.TrimPrefix(row.Action, "local:"), row.RefID)
		case s.fed != nil:
			err = s.fed.Refund(row.Action, row.RefID)
		default:
			continue // fed 桶行但本形态无 fed(如中心库混入节点行):跳过等人工核对,不误标完成
		}
		if err == nil {
			_ = s.db.Model(&RefundOutboxRow{}).Where("id = ?", row.ID).
				Updates(map[string]any{"done": 1, "last_error": ""}).Error
			s.log.Info("pricing: outbox refund succeeded",
				zap.String("action", row.Action), zap.Int64("ref_id", row.RefID), zap.Int("attempts", row.Attempts+1))
			continue
		}
		msg := err.Error()
		if r := []rune(msg); len(r) > 500 {
			msg = string(r[:500])
		}
		next := time.Now().Add(refundOutboxBackoff(row.Attempts))
		_ = s.db.Model(&RefundOutboxRow{}).Where("id = ?", row.ID).Updates(map[string]any{
			"attempts":      gorm.Expr("attempts + 1"),
			"next_retry_at": next,
			"last_error":    msg,
		}).Error
	}
}
