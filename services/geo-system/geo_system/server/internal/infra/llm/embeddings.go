// embeddings.go OpenAI 兼容 /v1/embeddings 端点客户端。
//
// 大多数兼容厂商都支持(SiliconFlow / 智谱 / 通义 / OpenAI 等)。DeepSeek 暂无
// 自家 embedding,但可走 SiliconFlow / BAAI/bge-* 等。
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// EmbeddingRequest /v1/embeddings 入参。
//
// Input 可以是 string 或 []string;为统一接口这里只用 []string,单条传 [1]。
type EmbeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// EmbeddingResponse /v1/embeddings 返回。
type EmbeddingResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Model string `json:"model"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

// Embed 用 client 当前 baseURL+apiKey 调一次 /v1/embeddings。
// 输入字符串数组,返回等长的 [][]float32。
func (c *Client) Embed(ctx context.Context, model string, inputs []string) ([][]float32, error) {
	if model == "" {
		model = c.model
	}
	if len(inputs) == 0 {
		return nil, errors.New("empty inputs")
	}
	body, _ := json.Marshal(EmbeddingRequest{Model: model, Input: inputs})

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	cl := *c.httpC
	cl.Timeout = 60 * time.Second
	resp, err := cl.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("embeddings http %d: %s", resp.StatusCode, string(raw))
	}
	var out EmbeddingResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w: %s", err, truncate(string(raw), 500))
	}
	if out.Error != nil {
		return nil, errors.New(out.Error.Message)
	}
	if len(out.Data) != len(inputs) {
		return nil, fmt.Errorf("embeddings count mismatch: want %d got %d", len(inputs), len(out.Data))
	}
	// chromem 期望按输入顺序返回;OpenAI 协议本身保证 index 字段,但部分厂商不严格,
	// 这里按 index 排序兜底。
	result := make([][]float32, len(inputs))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(inputs) {
			return nil, fmt.Errorf("embeddings index out of range: %d", d.Index)
		}
		result[d.Index] = d.Embedding
	}
	return result, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...(truncated)"
}
