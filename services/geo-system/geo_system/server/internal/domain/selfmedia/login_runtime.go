package selfmedia

import (
	"context"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

const manualViewerDrainTimeout = 4 * time.Second

func (s *Service) registerLoginRuntime(id int64, ctx context.Context, cancel context.CancelFunc) {
	s.loginWorkersMu.Lock()
	s.loginWorkers[id] = cancel
	s.loginViewers[id] = platform.NewViewerSession(ctx)
	s.loginWorkersMu.Unlock()
}

func (s *Service) unregisterLoginRuntime(id int64) {
	s.loginWorkersMu.Lock()
	viewers := s.loginViewers[id]
	delete(s.loginWorkers, id)
	delete(s.loginViewers, id)
	s.loginWorkersMu.Unlock()
	if viewers != nil {
		viewers.BeginClose()
	}
}

func (s *Service) cancelLoginRuntime(id int64) {
	s.loginWorkersMu.Lock()
	cancel := s.loginWorkers[id]
	viewers := s.loginViewers[id]
	s.loginWorkersMu.Unlock()
	if viewers != nil {
		viewers.BeginClose()
	}
	if cancel != nil {
		cancel()
	}
}

func (s *Service) waitSessionViewers(id int64, timeout time.Duration) bool {
	s.loginWorkersMu.Lock()
	viewers := s.loginViewers[id]
	s.loginWorkersMu.Unlock()
	return viewers == nil || viewers.Wait(timeout)
}

func (s *Service) pauseSessionViewers(id int64, timeout time.Duration) bool {
	return s.waitSessionViewers(id, timeout)
}

func (s *Service) resumeSessionViewers(id int64) bool {
	s.loginWorkersMu.Lock()
	viewers := s.loginViewers[id]
	s.loginWorkersMu.Unlock()
	return viewers != nil && viewers.Reopen()
}

// AcquireSessionViewer atomically rejects late viewer connections once the
// worker starts teardown. The returned release function must be deferred.
func (s *Service) AcquireSessionViewer(id int64) (context.Context, func(), bool) {
	s.loginWorkersMu.Lock()
	viewers := s.loginViewers[id]
	s.loginWorkersMu.Unlock()
	if viewers == nil {
		return nil, nil, false
	}
	return viewers.Attach()
}
