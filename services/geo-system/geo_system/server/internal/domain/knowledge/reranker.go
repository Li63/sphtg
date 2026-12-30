// reranker.go 检索结果重排器。
//
// 当前默认 Noop(不重排,完全依赖 chromem cosine 顺序)。
// 后续可接入:
//   - BGE-reranker-v2-m3 自托管(/v1/rerank)
//   - SiliconFlow rerank 端点
//   - Cohere rerank
//
// 接入方法:实现 Reranker 接口,在 app.go 通过 Service.SetReranker 注入。
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// NoopReranker 不做任何重排,直接返回原顺序。
// 是 Service 默认状态(reranker == nil 时也走这个语义)。
type NoopReranker struct{}

func (NoopReranker) Rerank(_ context.Context, _ string, hits []SearchHit) ([]SearchHit, error) {
	return hits, nil
}

// HTTPReranker 调用 OpenAI 兼容的 /v1/rerank 端点。
//
// 协议参考 SiliconFlow / Jina / Cohere 通用形态:
//
//	POST {baseURL}/rerank
//	{
//	  "model":  "BAAI/bge-reranker-v2-m3",
//	  "query":  "用户问题",
//	  "documents": ["chunk1", "chunk2", ...],
//	  "top_n":  5
//	}
//
// 返回的 results[].relevance_score 作为新顺序。
//
// 失败/超时时由 Service.SearchWithOptions 自动回退到向量原序,不阻断检索。
type HTTPReranker struct {
	BaseURL string // 如 https://api.siliconflow.cn/v1
	APIKey  string
	Model   string // 如 BAAI/bge-reranker-v2-m3
	Client  *http.Client
}

// NewHTTPReranker 构造默认 30s 超时的 HTTP reranker。
func NewHTTPReranker(baseURL, apiKey, model string) *HTTPReranker {
	return &HTTPReranker{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:  apiKey,
		Model:   model,
		Client:  &http.Client{Timeout: 30 * time.Second},
	}
}

type rerankReq struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n,omitempty"`
}

type rerankResp struct {
	Results []struct {
		Index          int     `json:"index"`
		RelevanceScore float32 `json:"relevance_score"`
	} `json:"results"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (r *HTTPReranker) Rerank(ctx context.Context, query string, hits []SearchHit) ([]SearchHit, error) {
	if r == nil || r.BaseURL == "" || r.Model == "" {
		return hits, errors.New("reranker not configured")
	}
	if len(hits) == 0 {
		return hits, nil
	}
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.Content
	}
	body, _ := json.Marshal(rerankReq{
		Model:     r.Model,
		Query:     query,
		Documents: docs,
		TopN:      len(hits),
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.BaseURL+"/rerank",
		strings.NewReader(string(body)))
	if err != nil {
		return hits, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if r.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	resp, err := r.Client.Do(httpReq)
	if err != nil {
		return hits, err
	}
	defer resp.Body.Close()
	var out rerankResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return hits, fmt.Errorf("decode rerank: %w", err)
	}
	if out.Error != nil {
		return hits, errors.New(out.Error.Message)
	}
	if len(out.Results) == 0 {
		return hits, nil
	}
	// 按 relevance_score 降序,并把 score 覆盖到 Similarity 字段方便上层一致使用。
	sort.SliceStable(out.Results, func(i, j int) bool {
		return out.Results[i].RelevanceScore > out.Results[j].RelevanceScore
	})
	reordered := make([]SearchHit, 0, len(out.Results))
	for _, r := range out.Results {
		if r.Index < 0 || r.Index >= len(hits) {
			continue
		}
		h := hits[r.Index]
		h.Similarity = r.RelevanceScore
		reordered = append(reordered, h)
	}
	return reordered, nil
}
