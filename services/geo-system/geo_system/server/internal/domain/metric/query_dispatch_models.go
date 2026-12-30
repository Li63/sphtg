package metric

import "time"

// QueryWaiter records the next pending question for a task/account pair.
type QueryWaiter struct {
	QueryID        int64 `gorm:"primaryKey"`
	TaskID         int64
	TenantID       int64
	AccountID      int64
	ProxyID        int64
	WaitReason     string
	WaitingSince   time.Time
	NextEligibleAt *time.Time
}

func (QueryWaiter) TableName() string { return "metric_query_waiters" }
