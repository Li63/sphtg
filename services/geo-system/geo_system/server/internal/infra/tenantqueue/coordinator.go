// Package tenantqueue provides a Redis-backed, per-tenant FIFO lease.
//
// It deliberately has no global capacity: different tenants may run in
// parallel, while callers for the same tenant are admitted one at a time.
package tenantqueue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	defaultLeaseTTL = 2 * time.Minute
	defaultWaitTTL  = 30 * time.Second
	defaultPoll     = 250 * time.Millisecond
)

var (
	enqueueScript = redis.NewScript(`
local seq = redis.call('INCR', KEYS[4])
redis.call('ZADD', KEYS[2], seq, ARGV[1])
redis.call('ZADD', KEYS[3], ARGV[2], ARGV[1])
return seq
`)
	acquireScript = redis.NewScript(`
local expired = redis.call('ZRANGEBYSCORE', KEYS[3], '-inf', ARGV[2])
for _, token in ipairs(expired) do
  redis.call('ZREM', KEYS[2], token)
end
if #expired > 0 then
  redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', ARGV[2])
end
if not redis.call('ZSCORE', KEYS[3], ARGV[1]) then
  return -1
end
redis.call('ZADD', KEYS[3], ARGV[3], ARGV[1])
local head = redis.call('ZRANGE', KEYS[2], 0, 0)
if #head == 1 and head[1] == ARGV[1] and redis.call('EXISTS', KEYS[1]) == 0 then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[4])
  redis.call('ZREM', KEYS[2], ARGV[1])
  redis.call('ZREM', KEYS[3], ARGV[1])
  return 1
end
return 0
`)
	tryAcquireScript = redis.NewScript(`
local expired = redis.call('ZRANGEBYSCORE', KEYS[3], '-inf', ARGV[2])
for _, token in ipairs(expired) do
  redis.call('ZREM', KEYS[2], token)
end
if #expired > 0 then
  redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', ARGV[2])
end
if redis.call('EXISTS', KEYS[1]) == 0 and redis.call('ZCARD', KEYS[2]) == 0 then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[4])
  return 1
end
return 0
`)
	renewScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)
	releaseScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)
	cancelTokenScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('DEL', KEYS[1])
end
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('ZREM', KEYS[3], ARGV[1])
return 1
`)
)

type heldKey struct{}

// Coordinator serializes work independently for each tenant and namespace.
type Coordinator struct {
	rdb       *redis.Client
	namespace string
	leaseTTL  time.Duration
	waitTTL   time.Duration
	poll      time.Duration
}

// Lease is an owned tenant slot. Release is idempotent.
type Lease struct {
	coord    *Coordinator
	tenantID int64
	token    string
	done     chan struct{}
	lost     chan struct{}
	once     sync.Once
	loseOnce sync.Once
	noop     bool
}

func New(rdb *redis.Client, namespace string) *Coordinator {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		namespace = "default"
	}
	return &Coordinator{
		rdb: rdb, namespace: namespace,
		leaseTTL: defaultLeaseTTL, waitTTL: defaultWaitTTL, poll: defaultPoll,
	}
}

// Context marks the namespace as already held, making nested model calls
// re-entrant without releasing the outer article-level lease.
func (l *Lease) Context(ctx context.Context) context.Context {
	if l == nil || l.noop || l.coord == nil {
		return ctx
	}
	held, _ := ctx.Value(heldKey{}).(map[string]bool)
	next := make(map[string]bool, len(held)+1)
	for k, v := range held {
		next[k] = v
	}
	next[l.coord.namespace] = true
	marked := context.WithValue(ctx, heldKey{}, next)
	derived, cancel := context.WithCancel(marked)
	go func() {
		select {
		case <-l.lost:
			cancel()
		case <-l.done:
			cancel()
		case <-derived.Done():
		}
	}()
	return derived
}

func (c *Coordinator) Held(ctx context.Context) bool {
	if c == nil {
		return true
	}
	held, _ := ctx.Value(heldKey{}).(map[string]bool)
	return held[c.namespace]
}

func noopLease() *Lease { return &Lease{noop: true} }

func (c *Coordinator) keys(tenantID int64) []string {
	// Hash tag keeps all Lua keys in one Redis Cluster slot as well as working
	// with the single-node deployment.
	base := fmt.Sprintf("geo:tenant-queue:{%s:%d}", c.namespace, tenantID)
	return []string{base + ":lock", base + ":wait", base + ":alive", base + ":seq"}
}

func token() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (c *Coordinator) TryAcquire(ctx context.Context, tenantID int64) (*Lease, bool, error) {
	// tenant_id=0 is platform/admin work rather than an enterprise. The product
	// decision intentionally adds no platform-wide cap, so it bypasses this gate.
	if c == nil || c.rdb == nil || tenantID <= 0 || c.Held(ctx) {
		return noopLease(), true, nil
	}
	tok, err := token()
	if err != nil {
		return nil, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	now := time.Now().UnixMilli()
	keys := c.keys(tenantID)
	opCtx, opCancel := context.WithTimeout(context.Background(), 5*time.Second)
	n, err := tryAcquireScript.Run(opCtx, c.rdb, keys, tok, now,
		now+c.waitTTL.Milliseconds(), c.leaseTTL.Milliseconds()).Int()
	opCancel()
	if err != nil || n != 1 {
		return nil, false, err
	}
	if err := ctx.Err(); err != nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = cancelTokenScript.Run(cleanupCtx, c.rdb, keys[:3], tok).Result()
		cleanupCancel()
		return nil, false, err
	}
	lease := &Lease{coord: c, tenantID: tenantID, token: tok, done: make(chan struct{}), lost: make(chan struct{})}
	lease.startRenewal()
	return lease, true, nil
}

func (c *Coordinator) Acquire(ctx context.Context, tenantID int64) (*Lease, error) {
	if c == nil || c.rdb == nil || tenantID <= 0 || c.Held(ctx) {
		return noopLease(), nil
	}
	tok, err := token()
	if err != nil {
		return nil, err
	}
	keys := c.keys(tenantID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	enqueueCtx, enqueueCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = enqueueScript.Run(enqueueCtx, c.rdb, keys, tok, now+c.waitTTL.Milliseconds()).Result()
	enqueueCancel()
	if err != nil {
		return nil, err
	}
	cleanup := func() error {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := cancelTokenScript.Run(cleanupCtx, c.rdb, keys[:3], tok).Result()
		return err
	}
	if err := ctx.Err(); err != nil {
		if cleanupErr := cleanup(); cleanupErr != nil {
			return nil, fmt.Errorf("%w (queue cleanup: %v)", err, cleanupErr)
		}
		return nil, err
	}
	ticker := time.NewTicker(c.poll)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			if cleanupErr := cleanup(); cleanupErr != nil {
				return nil, fmt.Errorf("%w (queue cleanup: %v)", err, cleanupErr)
			}
			return nil, err
		}
		now = time.Now().UnixMilli()
		opCtx, opCancel := context.WithTimeout(context.Background(), 5*time.Second)
		n, runErr := acquireScript.Run(opCtx, c.rdb, keys, tok, now,
			now+c.waitTTL.Milliseconds(), c.leaseTTL.Milliseconds()).Int()
		opCancel()
		if runErr != nil {
			if cleanupErr := cleanup(); cleanupErr != nil {
				return nil, fmt.Errorf("%w (queue cleanup: %v)", runErr, cleanupErr)
			}
			return nil, runErr
		}
		if err := ctx.Err(); err != nil {
			if cleanupErr := cleanup(); cleanupErr != nil {
				return nil, fmt.Errorf("%w (queue cleanup: %v)", err, cleanupErr)
			}
			return nil, err
		}
		if n == 1 {
			lease := &Lease{coord: c, tenantID: tenantID, token: tok, done: make(chan struct{}), lost: make(chan struct{})}
			lease.startRenewal()
			return lease, nil
		}
		if n == -1 {
			if cleanupErr := cleanup(); cleanupErr != nil {
				return nil, fmt.Errorf("tenant queue waiter lease expired (cleanup: %v)", cleanupErr)
			}
			return nil, errors.New("tenant queue waiter lease expired")
		}
		select {
		case <-ctx.Done():
			if cleanupErr := cleanup(); cleanupErr != nil {
				return nil, fmt.Errorf("%w (queue cleanup: %v)", ctx.Err(), cleanupErr)
			}
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *Lease) startRenewal() {
	if l == nil || l.noop || l.coord == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(l.coord.leaseTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-l.done:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				renewed, err := renewScript.Run(ctx, l.coord.rdb, []string{l.coord.keys(l.tenantID)[0]},
					l.token, l.coord.leaseTTL.Milliseconds()).Int()
				cancel()
				if err != nil || renewed != 1 {
					// Fail closed: once ownership cannot be renewed or proved, cancel
					// every operation derived from this lease so two instances never
					// continue model work under the same tenant slot.
					l.loseOnce.Do(func() { close(l.lost) })
					return
				}
			}
		}
	}()
}

func (l *Lease) Release() {
	if l == nil || l.noop || l.coord == nil {
		return
	}
	l.once.Do(func() {
		close(l.done)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = releaseScript.Run(ctx, l.coord.rdb, []string{l.coord.keys(l.tenantID)[0]}, l.token).Result()
	})
}
