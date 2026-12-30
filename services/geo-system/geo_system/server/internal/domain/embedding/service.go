// Package embedding 是业务层 embedding 服务。
//
// 职责:
//   - 选 embedding 后端,按以下优先级:
//     1) tenant 配置的 apiprovider(OpenAI 兼容 /v1/embeddings)
//     2) 内置 backend(embedder.Installer 提供的本地 ONNX 模型 bge-small-zh)
//     3) LocalEmbed hash trick(仅 env GEO_ALLOW_LOCAL_EMBED=1 时启用,质量差)
//     4) 都没有 → 返回 ErrNoProvider,调用方提示用户
//   - 一次 batch 调底层 embedding,把 N 次调用压成 1 次
//   - LRU 缓存命中(provider+model+text sha256),线上高频 query 不重复算
//
// 实际模型名以 provider.model / backend.ModelID 为准。
package embedding

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/vector"
)

// ErrNoProvider 表示当前租户没有任何可用 embedding 来源。
//
// 含义:
//   - tenant 没配 apiprovider
//   - 且内置 embedder backend 未就绪(下载失败 / 平台不支持 / 未编译)
//   - 且 GEO_ALLOW_LOCAL_EMBED=1 没开
//
// 调用方应据此向用户给出明确提示,而不是退化到低质量召回。
var ErrNoProvider = errors.New("embedding: no provider configured")

// LocalBackendProvider 抽出来一个最小接口,避免 domain/embedding 反向依赖
// infra/embedder 的整套类型。Installer 在 ready 状态下 .Backend() 返回非 nil。
type LocalBackendProvider interface {
	// Backend 返回当前就绪的本地 backend;未就绪返回 nil。
	Backend() embedder.Backend
}

// Service embedding 域服务。
type Service struct {
	providers *apiprovider.Service

	// localProvider 内置 backend 入口,nil 时跳过这一层。
	localProvider LocalBackendProvider

	// allowLocal 控制无 provider + 无 backend 时是否退化到 hash embedding。
	allowLocal bool

	// cache 进程内 LRU。
	cache *embeddingCache
}

// NewService 构造 embedding 服务。
// 默认 LRU 容量 5000 条、TTL 30 分钟,可通过 env 覆盖:
//   - GEO_EMBED_CACHE_CAP   (int, 0 关闭缓存)
//   - GEO_EMBED_CACHE_TTL_S (int, 秒)
//
// localProvider 可空(返回的 Service.Embed 会跳过本地 backend 层)。
func NewService(p *apiprovider.Service, localProvider LocalBackendProvider) *Service {
	capacity := envInt("GEO_EMBED_CACHE_CAP", 5000)
	ttl := time.Duration(envInt("GEO_EMBED_CACHE_TTL_S", 30*60)) * time.Second
	return &Service{
		providers:     p,
		localProvider: localProvider,
		allowLocal:    strings.EqualFold(os.Getenv("GEO_ALLOW_LOCAL_EMBED"), "1"),
		cache:         newEmbeddingCache(capacity, ttl),
	}
}

// envInt 从环境变量读 int,失败/为空返回 def。
func envInt(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// AllowLocalFallback 切换 hash 兜底。仅供测试代码或运维使用。
func (s *Service) AllowLocalFallback(on bool) { s.allowLocal = on }

// LocalFallbackEnabled 暴露当前状态,portal 端可据此提示。
func (s *Service) LocalFallbackEnabled() bool { return s.allowLocal }

// LocalBackendReady 内置 backend 是否就绪。
func (s *Service) LocalBackendReady() bool {
	if s.localProvider == nil {
		return false
	}
	return s.localProvider.Backend() != nil
}

// Signature 返回当前 tenant 的 embedding 来源签名(来源|模型),与 Embed 的选源优先级一致。
// 用于把图片向量绑定到"它是用哪个源/模型算的":换源后旧向量签名不匹配则跳过,避免跨模型余弦失真。
// 无任何可用源时返回 ""(调用方据此跳过向量选图、回落关键词/随机)。
func (s *Service) Signature(tenantID int64) string {
	if provider, _, perr := s.providers.SelectActive(tenantID, apiprovider.KindEmbedding); perr == nil {
		return provider.BaseURL + "|" + provider.Model
	}
	if s.localProvider != nil {
		if be := s.localProvider.Backend(); be != nil {
			return "local-backend|" + be.ModelID()
		}
	}
	if s.allowLocal {
		return "local-hash|hash384"
	}
	return ""
}

// Embed 接 []string 返 [][]float32,按优先级选后端 + 走缓存。
//
// 选源优先级:
//  1. tenant 私有/平台默认 apiprovider(若 SelectActive 成功)
//  2. 内置 backend(localProvider.Backend() 非 nil)
//  3. hash 兜底(allowLocal=true)
//  4. ErrNoProvider
//
// 缓存 key 包含 source identifier,源切换不会污染。
func (s *Service) Embed(ctx context.Context, tenantID int64, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, errors.New("empty inputs")
	}
	provider, key, perr := s.providers.SelectActive(tenantID, apiprovider.KindEmbedding)

	// 路由判断 + 锁定一次 backend 引用,避免在 Embed 跑到一半时被 Reinstall 切到 nil
	// 触发 nil pointer。整个 Embed 调用以"开始时刻"看到的 backend 为准。
	var (
		sourceKey  string
		modelLabel string
		localBE    embedder.Backend // 非 nil 则走 backend 路径
		useAPI     = perr == nil
	)
	if !useAPI && s.localProvider != nil {
		localBE = s.localProvider.Backend()
	}
	useBackend := !useAPI && localBE != nil
	useHash := !useAPI && !useBackend && s.allowLocal
	switch {
	case useAPI:
		sourceKey = provider.BaseURL
		modelLabel = provider.Model
	case useBackend:
		sourceKey = "local-backend"
		modelLabel = localBE.ModelID()
	case useHash:
		sourceKey = "local-hash"
		modelLabel = "hash384"
	default:
		return nil, ErrNoProvider
	}

	out := make([][]float32, len(inputs))
	missIdx := make([]int, 0, len(inputs))
	missText := make([]string, 0, len(inputs))
	missKey := make([]string, 0, len(inputs))
	for i, txt := range inputs {
		k := cacheKey(sourceKey, modelLabel, txt)
		if v, ok := s.cache.Get(k); ok {
			out[i] = v
			continue
		}
		missIdx = append(missIdx, i)
		missText = append(missText, txt)
		missKey = append(missKey, k)
	}
	if len(missIdx) == 0 {
		return out, nil
	}

	var (
		fresh [][]float32
		err   error
	)
	switch {
	case useAPI:
		client := infrallm.New(provider.BaseURL, key, provider.Model)
		fresh, err = client.Embed(ctx, provider.Model, missText)
	case useBackend:
		// 用上面锁定的 localBE,而不是再调一次 .Backend(),否则 Reinstall 期间会拿到 nil
		fresh, err = localBE.Embed(ctx, missText)
	case useHash:
		fresh = localBatch(missText)
	}
	if err != nil {
		return nil, err
	}
	for j, idx := range missIdx {
		if j < len(fresh) {
			out[idx] = fresh[j]
			s.cache.Put(missKey[j], fresh[j])
		}
	}
	return out, nil
}

// CacheStats 暴露 LRU 命中情况。
func (s *Service) CacheStats() CacheStats {
	return s.cache.Stats()
}

// ProviderSignature 返回当前 tenant 实际生效的 (sourceKey, model)。
// 用于 knowledge.assertVectorDim 检测维度切换。
//
// 没有任何可用源时返回 ("","")。
func (s *Service) ProviderSignature(tenantID int64) (string, string) {
	provider, _, err := s.providers.SelectActive(tenantID, apiprovider.KindEmbedding)
	if err == nil {
		return provider.BaseURL, provider.Model
	}
	if s.localProvider != nil {
		// 锁一次 Backend(),避免 LocalBackendReady() 与下行 .ModelID() 之间 Reinstall 把它置 nil
		if be := s.localProvider.Backend(); be != nil {
			return "local-backend", be.ModelID()
		}
	}
	if s.allowLocal {
		return "local-hash", "hash384"
	}
	return "", ""
}

// localBatch hash 兜底批量。
func localBatch(inputs []string) [][]float32 {
	out := make([][]float32, len(inputs))
	for i, s := range inputs {
		out[i] = vector.LocalEmbed(s)
	}
	return out
}

// Factory 给 vector.Store 用的 EmbedFnFactory。
//
// 返回一个闭包,把 chromem 的 (ctx, text) 接口适配到 Service.Embed。
// 每次调用都重新走 SelectActive,所以 provider/backend 变更不需要重启 server。
//
// 注意:本闭包仍是单条 text → 单次 embed 的兜底路径。
// 高吞吐路径请直接调 Service.Embed([]string) 拿 batch,由调用方一次性把
// 全部向量预填到 vector.Chunk.Embedding 字段。
func (s *Service) Factory() vector.EmbedFnFactory {
	return func(tenantID int64) (vector.EmbedFn, error) {
		return func(ctx context.Context, text string) ([]float32, error) {
			vecs, err := s.Embed(ctx, tenantID, []string{text})
			if err != nil {
				return nil, err
			}
			if len(vecs) == 0 || len(vecs[0]) == 0 {
				return nil, errors.New("empty embedding result")
			}
			return vecs[0], nil
		}, nil
	}
}
