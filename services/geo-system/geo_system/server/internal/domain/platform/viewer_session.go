package platform

import (
	"context"
	"sync"
	"time"
)

// ViewerSession ties every WebSocket viewer for one login/browser session to
// the worker context that owns the underlying page. Once closing begins no new
// viewer can attach, and existing viewers are woken by the cancelled context.
type ViewerSession struct {
	parent context.Context
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	closing bool
	active  int
	idle    chan struct{}
}

func NewViewerSession(ctx context.Context) *ViewerSession {
	if ctx == nil {
		ctx = context.Background()
	}
	viewerCtx, cancel := context.WithCancel(ctx)
	idle := make(chan struct{})
	close(idle)
	return &ViewerSession{parent: ctx, ctx: viewerCtx, cancel: cancel, idle: idle}
}

// Attach registers one viewer. release must be called exactly once when the
// handler exits. A false result means session teardown has already started.
func (s *ViewerSession) Attach() (ctx context.Context, release func(), ok bool) {
	if s == nil {
		return nil, nil, false
	}
	s.mu.Lock()
	if s.closing || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, false
	}
	if s.active == 0 {
		s.idle = make(chan struct{})
	}
	s.active++
	s.mu.Unlock()

	var once sync.Once
	return s.ctx, func() {
		once.Do(func() {
			s.mu.Lock()
			if s.active > 0 {
				s.active--
				if s.active == 0 {
					close(s.idle)
				}
			}
			s.mu.Unlock()
		})
	}, true
}

// BeginClose seals the session against new viewers.
func (s *ViewerSession) BeginClose() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closing = true
	s.cancel()
	s.mu.Unlock()
}

// Reopen creates a fresh child context after a validation failure returned the
// database phase to manual_browse. It is only safe after old viewers drained.
func (s *ViewerSession) Reopen() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parent.Err() != nil || s.active != 0 {
		return false
	}
	s.ctx, s.cancel = context.WithCancel(s.parent)
	s.closing = false
	return true
}

// Wait blocks until every attached viewer has returned, bounded by timeout.
func (s *ViewerSession) Wait(timeout time.Duration) bool {
	if s == nil {
		return true
	}
	s.BeginClose()
	s.mu.Lock()
	idle := s.idle
	s.mu.Unlock()
	if timeout <= 0 {
		select {
		case <-idle:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}
