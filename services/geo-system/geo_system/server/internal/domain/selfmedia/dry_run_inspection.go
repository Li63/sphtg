package selfmedia

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

const dryRunInspectionTTL = 15 * time.Minute

var ErrDryRunInspectionBusy = errors.New("发布前查看会话正在关闭")

type dryRunInspection struct {
	tenantID    int64
	userID      int64
	finishLease func(bool)
	timer       *time.Timer
	closing     bool
}

func newDryRunInspectionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *Service) registerDryRunInspection(id string, tenantID, userID int64, finishLease func(bool)) error {
	s.inspectionMu.Lock()
	defer s.inspectionMu.Unlock()
	if s.inspections == nil {
		s.inspections = make(map[string]*dryRunInspection)
	}
	if _, exists := s.inspections[id]; exists {
		return errors.New("发布前查看会话 ID 冲突")
	}
	item := &dryRunInspection{tenantID: tenantID, userID: userID, finishLease: finishLease}
	s.inspections[id] = item
	item.timer = time.AfterFunc(dryRunInspectionTTL, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.closeDryRunInspection(ctx, id); err != nil && s.log != nil {
			s.log.Warn("local dry-run inspection expiry could not close browser")
		}
	})
	return nil
}

func (s *Service) CanViewDryRunInspection(tenantID, userID int64, orgAdmin bool, id string) bool {
	s.inspectionMu.Lock()
	defer s.inspectionMu.Unlock()
	item := s.inspections[id]
	return item != nil && !item.closing && item.tenantID == tenantID && (orgAdmin || item.userID == userID)
}

func (s *Service) CloseDryRunInspection(ctx context.Context, tenantID, userID int64, orgAdmin bool, id string) error {
	if !s.CanViewDryRunInspection(tenantID, userID, orgAdmin, id) {
		return ErrNotFound
	}
	return s.closeDryRunInspection(ctx, id)
}

func (s *Service) closeDryRunInspection(ctx context.Context, id string) error {
	s.inspectionMu.Lock()
	item := s.inspections[id]
	if item == nil {
		s.inspectionMu.Unlock()
		return ErrNotFound
	}
	if item.closing {
		s.inspectionMu.Unlock()
		return ErrDryRunInspectionBusy
	}
	item.closing = true
	s.inspectionMu.Unlock()

	closed, err := s.pyClient.CloseDryRunInspection(ctx, id)
	if err != nil || !closed {
		s.inspectionMu.Lock()
		item.closing = false
		s.inspectionMu.Unlock()
		if err != nil {
			return err
		}
		return fmt.Errorf("发布前查看页面关闭结果未确认")
	}

	s.inspectionMu.Lock()
	delete(s.inspections, id)
	s.inspectionMu.Unlock()
	item.timer.Stop()
	item.finishLease(false)
	return nil
}

func (s *Service) closeAllDryRunInspections() {
	s.inspectionMu.Lock()
	ids := make([]string, 0, len(s.inspections))
	for id := range s.inspections {
		ids = append(ids, id)
	}
	s.inspectionMu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = s.closeDryRunInspection(ctx, id)
		}(id)
	}
	wg.Wait()
}
