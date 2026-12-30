package tenantqueue

import (
	"context"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
)

func testCoordinator(t *testing.T, server *miniredis.Miniredis, namespace string) (*Coordinator, *redis.Client) {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	q := New(client, namespace)
	q.poll = 5 * time.Millisecond
	return q, client
}

func TestCoordinatorSerializesOneTenantAndAllowsOtherTenants(t *testing.T) {
	server := miniredis.RunT(t)
	firstQueue, _ := testCoordinator(t, server, "text-test")
	secondQueue, _ := testCoordinator(t, server, "text-test")

	first, err := firstQueue.Acquire(context.Background(), 101)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()

	type result struct {
		lease *Lease
		err   error
	}
	waiting := make(chan result, 1)
	go func() {
		lease, acquireErr := secondQueue.Acquire(context.Background(), 101)
		waiting <- result{lease: lease, err: acquireErr}
	}()

	select {
	case got := <-waiting:
		if got.lease != nil {
			got.lease.Release()
		}
		t.Fatalf("same tenant acquired concurrently: %v", got.err)
	case <-time.After(40 * time.Millisecond):
	}

	other, err := secondQueue.Acquire(context.Background(), 202)
	if err != nil {
		t.Fatalf("different tenant should acquire immediately: %v", err)
	}
	other.Release()

	first.Release()
	select {
	case got := <-waiting:
		if got.err != nil {
			t.Fatal(got.err)
		}
		got.lease.Release()
	case <-time.After(time.Second):
		t.Fatal("queued same-tenant caller did not acquire after release")
	}
}

func TestCoordinatorUsesFIFOAcrossInstances(t *testing.T) {
	server := miniredis.RunT(t)
	ownerQueue, client := testCoordinator(t, server, "fifo-test")
	waiterQueue, _ := testCoordinator(t, server, "fifo-test")

	owner, err := ownerQueue.Acquire(context.Background(), 303)
	if err != nil {
		t.Fatal(err)
	}

	type acquired struct {
		name  string
		lease *Lease
		err   error
	}
	results := make(chan acquired, 2)
	start := func(name string) {
		go func() {
			lease, acquireErr := waiterQueue.Acquire(context.Background(), 303)
			results <- acquired{name: name, lease: lease, err: acquireErr}
		}()
	}
	waitForQueueSize := func(want int64) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if n, cardErr := client.ZCard(context.Background(), ownerQueue.keys(303)[1]).Result(); cardErr == nil && n == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("wait queue never reached size %d", want)
	}

	start("first")
	waitForQueueSize(1)
	start("second")
	waitForQueueSize(2)
	owner.Release()

	var gotFirst acquired
	select {
	case gotFirst = <-results:
	case <-time.After(time.Second):
		t.Fatal("first FIFO waiter did not acquire")
	}
	if gotFirst.err != nil {
		t.Fatal(gotFirst.err)
	}
	if gotFirst.name != "first" {
		t.Fatalf("FIFO violated: first owner was %q", gotFirst.name)
	}
	gotFirst.lease.Release()

	select {
	case gotSecond := <-results:
		if gotSecond.err != nil {
			t.Fatal(gotSecond.err)
		}
		if gotSecond.name != "second" {
			t.Fatalf("FIFO violated: second owner was %q", gotSecond.name)
		}
		gotSecond.lease.Release()
	case <-time.After(time.Second):
		t.Fatal("second FIFO waiter did not acquire")
	}
}

func TestCoordinatorExpiredLeaseRecoversAndOldTokenCannotReleaseNewOwner(t *testing.T) {
	server := miniredis.RunT(t)
	oldQueue, client := testCoordinator(t, server, "recovery-test")
	newQueue, _ := testCoordinator(t, server, "recovery-test")
	oldQueue.leaseTTL = 100 * time.Millisecond
	newQueue.leaseTTL = 100 * time.Millisecond

	oldLease, err := oldQueue.Acquire(context.Background(), 404)
	if err != nil {
		t.Fatal(err)
	}
	leaseCtx := oldLease.Context(context.Background())
	oldLease.loseOnce.Do(func() { close(oldLease.lost) })
	select {
	case <-leaseCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("lost lease did not cancel derived work context")
	}
	// Simulate an instance crash: stop renewal without deleting its lock.
	oldLease.once.Do(func() { close(oldLease.done) })
	server.FastForward(150 * time.Millisecond)

	newLease, err := newQueue.Acquire(context.Background(), 404)
	if err != nil {
		t.Fatalf("new instance did not recover expired lease: %v", err)
	}
	defer newLease.Release()

	lockKey := oldQueue.keys(404)[0]
	if _, err := releaseScript.Run(context.Background(), client, []string{lockKey}, oldLease.token).Result(); err != nil {
		t.Fatal(err)
	}
	owner, err := client.Get(context.Background(), lockKey).Result()
	if err != nil {
		t.Fatal(err)
	}
	if owner != newLease.token {
		t.Fatal("stale token released the new owner's lease")
	}
}

func TestCoordinatorPlatformCallsBypassTenantGate(t *testing.T) {
	q := New(nil, "text-test")
	lease, err := q.Acquire(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
}

func TestCoordinatorCanceledWaiterIsRemoved(t *testing.T) {
	server := miniredis.RunT(t)
	ownerQueue, client := testCoordinator(t, server, "cancel-test")
	waiterQueue, _ := testCoordinator(t, server, "cancel-test")
	owner, err := ownerQueue.Acquire(context.Background(), 505)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Release()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, acquireErr := waiterQueue.Acquire(ctx, 505)
		done <- acquireErr
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if n, _ := client.ZCard(context.Background(), ownerQueue.keys(505)[1]).Result(); n == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	var waitErr error
	select {
	case waitErr = <-done:
		if waitErr == nil {
			t.Fatal("canceled waiter returned nil error")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter did not return")
	}
	if n, err := client.ZCard(context.Background(), ownerQueue.keys(505)[1]).Result(); err != nil || n != 0 {
		waiters, _ := client.ZRange(context.Background(), ownerQueue.keys(505)[1], 0, -1).Result()
		alive, _ := client.ZRange(context.Background(), ownerQueue.keys(505)[2], 0, -1).Result()
		lock, _ := client.Get(context.Background(), ownerQueue.keys(505)[0]).Result()
		t.Fatalf("canceled waiter remains in FIFO: n=%d err=%v wait_err=%v waiters=%v alive=%v lock=%q", n, err, waitErr, waiters, alive, lock)
	}
}

func TestCancelTokenScriptRemovesAllOwnership(t *testing.T) {
	server := miniredis.RunT(t)
	q, client := testCoordinator(t, server, "remove-test")
	keys := q.keys(707)
	const tok = "known-token"
	if err := client.ZAdd(context.Background(), keys[1], &redis.Z{Score: 1, Member: tok}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.ZAdd(context.Background(), keys[2], &redis.Z{Score: 1, Member: tok}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(context.Background(), keys[0], tok, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := cancelTokenScript.Run(context.Background(), client, keys[:3], tok).Result(); err != nil {
		t.Fatal(err)
	}
	if owner, err := client.Get(context.Background(), keys[0]).Result(); err != redis.Nil || owner != "" {
		t.Fatalf("lock remains: owner=%q err=%v", owner, err)
	}
	if wait, _ := client.ZCard(context.Background(), keys[1]).Result(); wait != 0 {
		t.Fatalf("wait token remains: %d", wait)
	}
	if alive, _ := client.ZCard(context.Background(), keys[2]).Result(); alive != 0 {
		t.Fatalf("alive token remains: %d", alive)
	}
}

func TestCoordinatorDeferredReleaseSurvivesPanic(t *testing.T) {
	server := miniredis.RunT(t)
	firstQueue, _ := testCoordinator(t, server, "panic-test")
	secondQueue, _ := testCoordinator(t, server, "panic-test")
	func() {
		defer func() { _ = recover() }()
		lease, err := firstQueue.Acquire(context.Background(), 606)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		panic("simulated worker panic")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lease, err := secondQueue.Acquire(ctx, 606)
	if err != nil {
		t.Fatalf("lease remained held after panic: %v", err)
	}
	lease.Release()
}
