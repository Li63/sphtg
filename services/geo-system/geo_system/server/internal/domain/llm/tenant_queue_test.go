package llm

import (
	"context"
	"sync"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"

	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
)

type concurrencyCentral struct {
	mu       sync.Mutex
	active   int
	max      int
	requests []CentralChatReq
	delay    time.Duration
}

func (f *concurrencyCentral) Completion(_ context.Context, req CentralChatReq) (*infrallm.ChatResponse, error) {
	f.mu.Lock()
	f.active++
	if f.active > f.max {
		f.max = f.active
	}
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	time.Sleep(f.delay)
	f.mu.Lock()
	f.active--
	f.mu.Unlock()
	return &infrallm.ChatResponse{}, nil
}

func (*concurrencyCentral) StreamRaw(context.Context, CentralChatReq, func(string)) error { return nil }

func newQueuedLLMService(t *testing.T, central CentralProxy) *Service {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := NewService(nil)
	svc.SetCentral(central)
	svc.SetTenantQueue(tenantqueue.New(client, "llm-concurrency-test"))
	return svc
}

func TestTenantQueueKeepsSameEnterpriseAtOneModelCall(t *testing.T) {
	central := &concurrencyCentral{delay: 25 * time.Millisecond}
	svc := newQueuedLLMService(t, central)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(ref int64) {
			defer wg.Done()
			if _, err := svc.Completion(context.Background(), ChatReq{TenantID: 11, BillRefID: ref}); err != nil {
				t.Errorf("completion: %v", err)
			}
		}(int64(i + 1))
	}
	wg.Wait()
	if central.max != 1 {
		t.Fatalf("same-enterprise max in-flight=%d, want 1", central.max)
	}
	if len(central.requests) != 6 {
		t.Fatalf("requests=%d, want six independent calls", len(central.requests))
	}
}

func TestTenantQueueAllowsDifferentEnterprisesAndPreservesRequests(t *testing.T) {
	central := &concurrencyCentral{delay: 60 * time.Millisecond}
	svc := newQueuedLLMService(t, central)
	var wg sync.WaitGroup
	for _, input := range []struct {
		tenant int64
		ref    int64
		text   string
	}{{21, 901, "企业甲独立正文"}, {22, 902, "企业乙独立正文"}} {
		input := input
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Completion(context.Background(), ChatReq{
				TenantID: input.tenant, BillRefID: input.ref,
				Messages: []infrallm.Message{{Role: "user", Content: input.text}},
			})
			if err != nil {
				t.Errorf("completion tenant %d: %v", input.tenant, err)
			}
		}()
	}
	wg.Wait()
	if central.max < 2 {
		t.Fatalf("different enterprises did not run in parallel; max in-flight=%d", central.max)
	}
	seen := map[int64]string{}
	for _, req := range central.requests {
		if len(req.Messages) != 1 {
			t.Fatalf("request messages=%v", req.Messages)
		}
		seen[req.BillRefID] = infrallm.ContentAsString(req.Messages[0].Content)
	}
	if seen[901] != "企业甲独立正文" || seen[902] != "企业乙独立正文" {
		t.Fatalf("request content/billing isolation lost: %v", seen)
	}
}
