// Package vector 封装 chromem-go 向量库,提供按租户隔离的 collection 视图。
//
// 数据布局:
//
//	storage/vectors/
//	  └─ chromem-default/          chromem 持久化数据
//	     ├─ geo_kb_t1/            tenant 1 的所有 chunk 向量
//	     ├─ geo_kb_t2/            tenant 2 ...
//	     └─ ...
//
// 隔离强度:
//
//	每个 tenant 一个独立 collection。chromem.Query 时只在自己 collection 内搜,
//	物理上不可能跨租户检索。
//
// embedding func 由调用方注入(domain/embedding 通过 apiprovider 选 OpenAI 兼容服务调用)。
//
// 优化点 (v2):
//   - AddChunks 接受调用方预计算好的向量,跳过 chromem 内部的逐条 embed,
//     由 embedding.Service 一次 batch 调 /v1/embeddings,把 N 次 HTTP 压成 1 次。
//   - Query 支持 where(metadata 精确匹配)与 whereDocument(关键词 contains),
//     可视性过滤直接在向量层完成,避免一次 DB 二查。
//   - 自动 clamp nResults:chromem-go 在 nResults > 集合大小时会 error,这里兜底。
package vector

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	chromem "github.com/philippgille/chromem-go"
)

// ErrDimensionMismatch 标识 chromem 集合里存在与 query 不同维度的向量。
//
// 触发场景:tenant 切换了 embedding provider/model(维度变了)但历史 chunk 没重建。
// 处理建议:上层把这个 error 翻译成"需要重建向量库"的结构化提示,引导运维/管理员
// 调 RebuildVectorStore endpoint。
var ErrDimensionMismatch = errors.New("vector dimension mismatch with existing collection; please rebuild this tenant's vector store")

// IsDimensionMismatch 判断 chromem 返回的 error 是否属于维度不一致。
//
// chromem-go v0.7.0 没有结构化 error,只能匹配错误信息子串:
//
//	couldn't calculate similarity for document '...': vectors must have the same length
//
// 如果未来 chromem 加了 sentinel error,这里改成 errors.Is 即可。
func IsDimensionMismatch(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "vectors must have the same length")
}

// Store chromem 持久化 DB 的薄封装。
//
// 每个 *Store 持有一个 chromem.DB 实例,所有租户的 collection 都挂在其下。
// chromem.GetOrCreateCollection 内部已并发安全,本类无需额外加锁。
type Store struct {
	db *chromem.DB

	// embedFnFactory 由调用方注入,根据 tenant_id 返回该租户应使用的 embedding 函数。
	// 同租户多次 Get 应返回同一个函数(或等价函数),避免向量空间不一致。
	//
	// 当 AddChunks/SearchEmbedding 由上层提前算好向量时,本工厂仍会被 chromem 持有,
	// 但实际不会再被调用——这是兼容 chromem 对 collection 必须配 embed fn 的约束。
	embedFnFactory EmbedFnFactory
}

// EmbedFn 把一段文本编码成定长 float32 向量。
type EmbedFn = chromem.EmbeddingFunc

// EmbedFnFactory 按租户产出 embed 函数。
type EmbedFnFactory func(tenantID int64) (EmbedFn, error)

// Open 在 dataDir(通常是 storage/vectors)下打开/创建 chromem 持久化 DB。
// compress=true 时 chromem 用 gzip 压缩 disk 数据(节省磁盘,小幅增加 CPU)。
func Open(dataDir string, compress bool, factory EmbedFnFactory) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("vectors dir is empty")
	}
	if factory == nil {
		return nil, errors.New("embed factory is required")
	}
	db, err := chromem.NewPersistentDB(dataDir, compress)
	if err != nil {
		return nil, fmt.Errorf("open chromem persistent db: %w", err)
	}
	return &Store{db: db, embedFnFactory: factory}, nil
}

// collectionName 拼按租户隔离的 collection 名。
// 强制 tenant_id > 0:tenant_id=0 是平台级,不允许有知识库。
func collectionName(tenantID int64) (string, error) {
	if tenantID <= 0 {
		return "", fmt.Errorf("tenant_id must be > 0 for knowledge collection, got %d", tenantID)
	}
	return fmt.Sprintf("geo_kb_t%d", tenantID), nil
}

// collection 取或建该租户的 collection,注入对应 embed 函数。
func (s *Store) collection(tenantID int64) (*chromem.Collection, error) {
	name, err := collectionName(tenantID)
	if err != nil {
		return nil, err
	}
	fn, err := s.embedFnFactory(tenantID)
	if err != nil {
		return nil, fmt.Errorf("build embed fn: %w", err)
	}
	c, err := s.db.GetOrCreateCollection(name, nil, fn)
	if err != nil {
		return nil, fmt.Errorf("get or create collection %s: %w", name, err)
	}
	return c, nil
}

// Chunk 入库前的最小单元。
//
// EmbedText:若非空,会被用来生成 query 的对应文本;入库时若 Embedding 已填,
// 则跳过 chromem 的 embed fn(也不再用 EmbedText)。
// Content:用于展示/喂给 LLM 的原文,Query 返回的 Content 即此字段。
type Chunk struct {
	ID        string            // 全局唯一,通常 = fmt.Sprintf("kb-%d-%d", itemID, chunkIndex)
	Content   string            // 展示/上下文用原文
	EmbedText string            // 入向量的文本(可在 Content 前拼 title 等增强语境);为空则用 Content
	Embedding []float32         // 预计算向量;非空则跳过 chromem 内部 embed
	Metadata  map[string]string // 含 item_id / chunk_index / tenant_id / visibility 等
}

// AddChunks 批量插入(若存在同 ID 会被 chromem 内部 upsert)。
//
// 调用方应在 SQL knowledge_chunks 写入成功后再调本方法。
// 当 chunks[i].Embedding 已填时,chromem 不会再为此 doc 触发 embed fn;
// 否则按 Content 走 chromem 内部并发 embed(并发度 4)。
func (s *Store) AddChunks(ctx context.Context, tenantID int64, chunks []Chunk) error {
	if len(chunks) == 0 {
		return nil
	}
	c, err := s.collection(tenantID)
	if err != nil {
		return err
	}
	docs := make([]chromem.Document, 0, len(chunks))
	for _, ck := range chunks {
		md := cloneMeta(ck.Metadata)
		md["tenant_id"] = fmt.Sprintf("%d", tenantID)
		// 入库时存进文本由 chromem 用于 whereDocument 关键词过滤(尽量保留原文).
		body := ck.Content
		if body == "" {
			body = ck.EmbedText
		}
		docs = append(docs, chromem.Document{
			ID:        ck.ID,
			Content:   body,
			Metadata:  md,
			Embedding: ck.Embedding,
		})
	}
	// concurrency=4:已预计算 Embedding 的 doc 不会真正调 embed fn,只走 normalize+落盘;
	// 没预计算的 fallback 仍受益于并发。
	return c.AddDocuments(ctx, docs, 4)
}

// QueryResult 单条命中。
type QueryResult struct {
	ID         string
	Content    string
	Metadata   map[string]string
	Similarity float32 // chromem 的 cosine similarity(越大越像)
}

// QueryOptions 检索可调项。
type QueryOptions struct {
	TopK            int
	Where           map[string]string // metadata 精确匹配,如 {"visibility":"site_public"}
	WhereDocument   map[string]string // chromem 支持 {"$contains":"关键词"} / {"$not_contains":"..."}
	QueryEmbedding  []float32         // 预计算的 query 向量;非空则跳过 chromem 内部 embed
	QueryTextBackup string            // 当 QueryEmbedding 为空时使用的 query 文本
}

// Query 在租户自己的 collection 内查 topK 相似 chunk。
//
// 物理上不可能跨租户:collection 名按 tenantID 拼接。
// 已自动 clamp:chromem-go 在 nResults > 集合文档数时会直接 error,这里把 K 收敛到合法范围。
func (s *Store) Query(ctx context.Context, tenantID int64, queryText string, topK int) ([]QueryResult, error) {
	return s.QueryWithOptions(ctx, tenantID, QueryOptions{TopK: topK, QueryTextBackup: queryText})
}

// QueryWithOptions 完整版 query 入口,支持预向量 + metadata where + 文档 $contains。
func (s *Store) QueryWithOptions(ctx context.Context, tenantID int64, opts QueryOptions) ([]QueryResult, error) {
	if opts.TopK <= 0 {
		opts.TopK = 5
	}
	if len(opts.QueryEmbedding) == 0 && strings.TrimSpace(opts.QueryTextBackup) == "" {
		return nil, errors.New("query text or embedding required")
	}
	c, err := s.collection(tenantID)
	if err != nil {
		return nil, err
	}
	// 空集合直接返回空 — 否则 chromem.queryEmbedding 会 panic-ish 报错。
	total := c.Count()
	if total == 0 {
		return nil, nil
	}
	if opts.TopK > total {
		opts.TopK = total
	}

	q := chromem.QueryOptions{
		NResults:       opts.TopK,
		Where:          opts.Where,
		WhereDocument:  opts.WhereDocument,
		QueryEmbedding: opts.QueryEmbedding,
		QueryText:      opts.QueryTextBackup,
	}
	res, err := c.QueryWithOptions(ctx, q)
	if err != nil {
		// chromem-go 在集合里某条 doc 维度 != query 维度时直接抛
		// "vectors must have the same length"。这种情况是 embedding provider/model
		// 切换后历史数据没重建,业务层需要识别并提示"重建向量库",不能当通用 5xx。
		if IsDimensionMismatch(err) {
			return nil, fmt.Errorf("%w: %v", ErrDimensionMismatch, err)
		}
		return nil, fmt.Errorf("chromem query: %w", err)
	}
	out := make([]QueryResult, 0, len(res))
	for _, r := range res {
		out = append(out, QueryResult{
			ID:         r.ID,
			Content:    r.Content,
			Metadata:   r.Metadata,
			Similarity: r.Similarity,
		})
	}
	return out, nil
}

// DeleteByItem 删除某个 knowledge_item 的全部 chunk vectors。
//
// chromem.Delete 用 where 过滤(metadata 完全匹配)。我们入库时写了 item_id 进 metadata。
func (s *Store) DeleteByItem(ctx context.Context, tenantID, itemID int64) error {
	c, err := s.collection(tenantID)
	if err != nil {
		return err
	}
	where := map[string]string{
		"item_id": fmt.Sprintf("%d", itemID),
	}
	return c.Delete(ctx, where, nil)
}

// UpdateMetadataByID 把 chromem doc 的 metadata 整体替换,适用于已知所有 doc ID 的批量更新。
//
// chromem-go v0.7.0 没有原生 update API,这里通过"读出 → 改 metadata → AddDocument upsert"实现。
// 注意:AddDocument 会按 ID upsert,且若 doc.Embedding 已填则不会再触发 embed fn,所以 0 网络代价。
func (s *Store) UpdateMetadataByID(ctx context.Context, tenantID int64, ids []string, mutate func(map[string]string)) error {
	if len(ids) == 0 || mutate == nil {
		return nil
	}
	c, err := s.collection(tenantID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		doc, err := c.GetByID(ctx, id)
		if err != nil {
			// 单条不存在不致命:可能是历史数据未同步,跳过让上层日志记。
			continue
		}
		md := cloneMeta(doc.Metadata)
		mutate(md)
		newDoc := chromem.Document{
			ID:        doc.ID,
			Content:   doc.Content,
			Metadata:  md,
			Embedding: doc.Embedding,
		}
		if err := c.AddDocument(ctx, newDoc); err != nil {
			return fmt.Errorf("update metadata for %s: %w", id, err)
		}
	}
	return nil
}

// DeleteCollection 整个删除某租户的知识库(谨慎,通常只在租户清退时调)。
func (s *Store) DeleteCollection(tenantID int64) error {
	name, err := collectionName(tenantID)
	if err != nil {
		return err
	}
	return s.db.DeleteCollection(name)
}

// CollectionCount 该租户当前向量条数(运维监控用)。
func (s *Store) CollectionCount(tenantID int64) (int, error) {
	c, err := s.collection(tenantID)
	if err != nil {
		return 0, err
	}
	return c.Count(), nil
}

// DimByID 用指定 doc ID 拿向量维度,常用于维度护栏。
// chromem-go v0.7.0 没有 List API,调用方需先从 SQL 拿到任一 chunk 的 vector_ref。
func (s *Store) DimByID(ctx context.Context, tenantID int64, sampleID string) (int, error) {
	c, err := s.collection(tenantID)
	if err != nil {
		return 0, err
	}
	doc, err := c.GetByID(ctx, sampleID)
	if err != nil {
		return 0, nil
	}
	return len(doc.Embedding), nil
}

// cloneMeta 浅拷贝 metadata,避免上游修改污染入库后的 doc。
func cloneMeta(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	maps.Copy(out, in)
	return out
}
