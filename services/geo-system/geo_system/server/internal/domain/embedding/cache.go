// cache.go 进程内 LRU 缓存,key = sha256(provider|model|text)。
//
// 用途:
//   - AI 客服公开访问的高频 query("价格""试用")避免每次都打 /v1/embeddings
//   - 同一篇 knowledge 重新编辑时,未变动的 chunk 直接命中缓存
//
// 不持久化:进程重启即清。对成本/延迟优化是 best-effort,正确性不依赖它。
package embedding

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// embeddingCache 简易 TTL+LRU 缓存。
//
// 内部用一个 doubly linked list 维护 LRU 顺序,容量到上限时淘汰队尾。
// TTL 在 Get 时惰性检查:过期条目不返回但保留在链表,等被淘汰或重写时被覆盖。
type embeddingCache struct {
	mu       sync.Mutex
	capacity int
	ttl      time.Duration
	ll       *list.List
	items    map[string]*list.Element

	hits   uint64 // 监控用,运维 endpoint 可读
	misses uint64
}

type cacheEntry struct {
	key       string
	vec       []float32
	expiresAt time.Time
}

// newEmbeddingCache 创建缓存。capacity<=0 或 ttl<=0 时禁用(Get 永远 miss)。
func newEmbeddingCache(capacity int, ttl time.Duration) *embeddingCache {
	return &embeddingCache{
		capacity: capacity,
		ttl:      ttl,
		ll:       list.New(),
		items:    make(map[string]*list.Element),
	}
}

// cacheKey 拼 provider+model+text 的 sha256,避免 model 切换时命中旧向量。
func cacheKey(providerKey, model, text string) string {
	h := sha256.New()
	h.Write([]byte(providerKey))
	h.Write([]byte{0})
	h.Write([]byte(model))
	h.Write([]byte{0})
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

// Get 命中返回向量副本(不直接返回内部 slice,避免外部修改污染)。
func (c *embeddingCache) Get(key string) ([]float32, bool) {
	if c == nil || c.capacity <= 0 || c.ttl <= 0 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		c.misses++
		return nil, false
	}
	ent := el.Value.(*cacheEntry)
	if time.Now().After(ent.expiresAt) {
		c.ll.Remove(el)
		delete(c.items, key)
		c.misses++
		return nil, false
	}
	c.ll.MoveToFront(el)
	c.hits++
	out := make([]float32, len(ent.vec))
	copy(out, ent.vec)
	return out, true
}

// Put 写入并淘汰最旧。
func (c *embeddingCache) Put(key string, vec []float32) {
	if c == nil || c.capacity <= 0 || c.ttl <= 0 || len(vec) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*cacheEntry)
		ent.vec = make([]float32, len(vec))
		copy(ent.vec, vec)
		ent.expiresAt = time.Now().Add(c.ttl)
		c.ll.MoveToFront(el)
		return
	}
	cp := make([]float32, len(vec))
	copy(cp, vec)
	ent := &cacheEntry{key: key, vec: cp, expiresAt: time.Now().Add(c.ttl)}
	el := c.ll.PushFront(ent)
	c.items[key] = el
	for c.ll.Len() > c.capacity {
		tail := c.ll.Back()
		if tail == nil {
			break
		}
		c.ll.Remove(tail)
		delete(c.items, tail.Value.(*cacheEntry).key)
	}
}

// Stats 暴露命中/未命中计数,供运维 endpoint 读取。
type CacheStats struct {
	Hits     uint64 `json:"hits"`
	Misses   uint64 `json:"misses"`
	Size     int    `json:"size"`
	Capacity int    `json:"capacity"`
}

func (c *embeddingCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{
		Hits:     c.hits,
		Misses:   c.misses,
		Size:     c.ll.Len(),
		Capacity: c.capacity,
	}
}
