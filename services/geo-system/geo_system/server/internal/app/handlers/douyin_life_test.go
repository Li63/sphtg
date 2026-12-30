package handlers

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLifeRequestedGroupRejectsClientSubject(t *testing.T) {
	h := &DouyinLifeHandler{}
	for _, input := range []lifeBindingInput{
		{GroupID: "1862426664704395"},
		{OverviewURL: "https://life.douyin.com/p/liteapp/leads_analysis/home?groupid=1862426664704395"},
		{GroupID: " ", OverviewURL: " "},
	} {
		groupID, status, problem := h.requestedGroup(context.Background(), 7, input)
		if groupID != "" || status != http.StatusBadRequest || problem == "" {
			t.Fatalf("client supplied subject accepted: group=%q status=%d problem=%q", groupID, status, problem)
		}
	}
}

func TestLifeSessionCloseWaitsForActiveReaders(t *testing.T) {
	var releases atomic.Int32
	s := &lifeLoginSession{ID: 7, active: 2, Release: func() { releases.Add(1) }}
	h := &DouyinLifeHandler{sessions: map[string]*lifeLoginSession{"7": s}}
	h.closeSession("7")
	if releases.Load() != 0 {
		t.Fatal("page released while requests still use it")
	}
	var workers sync.WaitGroup
	workers.Add(2)
	for i := 0; i < 2; i++ {
		go func() { defer workers.Done(); h.finishSession(s) }()
	}
	workers.Wait()
	if releases.Load() != 1 {
		t.Fatalf("page release count = %d", releases.Load())
	}
	h.closeSession("7")
	if releases.Load() != 1 {
		t.Fatal("page released twice")
	}
}

func TestLifeSessionStatusReadIsSynchronized(t *testing.T) {
	s := &lifeLoginSession{ID: 8, Status: "pending"}
	h := &DouyinLifeHandler{}
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for i := 0; i < 100; i++ {
			h.mu.Lock()
			s.Status = "success"
			h.mu.Unlock()
		}
	}()
	go func() {
		defer workers.Done()
		for i := 0; i < 100; i++ {
			_ = h.sessionResponse(s)
		}
	}()
	workers.Wait()
}
