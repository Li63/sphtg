package selfmedia

import "sync"

// concurrentLimiter 基于 mutex+counter 的并发限制器,支持运行时改 max(系统设置调整后立即生效)。
// 选 counter 而非 buffered channel:改 cap 不丢已占用 token(与 metric 调度器同款)。
type concurrentLimiter struct {
	mu  sync.Mutex
	cur int
	max int
}

func newLimiter(max int) *concurrentLimiter { return &concurrentLimiter{max: max} }

func (l *concurrentLimiter) setMax(m int) {
	if m < 1 {
		m = 1
	}
	l.mu.Lock()
	l.max = m
	l.mu.Unlock()
}

// tryAcquire 非阻塞占一个名额;满了返回 false。
func (l *concurrentLimiter) tryAcquire() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur >= l.max {
		return false
	}
	l.cur++
	return true
}

func (l *concurrentLimiter) release() {
	l.mu.Lock()
	if l.cur > 0 {
		l.cur--
	}
	l.mu.Unlock()
}

// tenantLimiters 每租户一个限制器(懒建),统一的 per-tenant max。
type tenantLimiters struct {
	mu  sync.Mutex
	max int
	m   map[int64]*concurrentLimiter
}

func newTenantLimiters(max int) *tenantLimiters {
	return &tenantLimiters{max: max, m: map[int64]*concurrentLimiter{}}
}

func (t *tenantLimiters) setMax(m int) {
	if m < 1 {
		m = 1
	}
	t.mu.Lock()
	t.max = m
	for _, l := range t.m {
		l.setMax(m)
	}
	t.mu.Unlock()
}

func (t *tenantLimiters) get(tenantID int64) *concurrentLimiter {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.m[tenantID]
	if !ok {
		l = newLimiter(t.max)
		t.m[tenantID] = l
	}
	return l
}
