// writer.go 把 llm.StreamWriter 适配成 generation.StreamCallback。
//
// llm.Service.Stream 内部按 SSE 协议产生原始字符串(每条 chunk 是一行 JSON 或心跳冒号注释),
// 通过 StreamWriter.WriteChunk 输出。但 generation 调用方(handler)更想要解构好的 delta /
// finish / usage,所以这层做拆包:
//   - "{...delta:...}"  → cb.OnDelta(text)
//   - "{...finish:...}" → cb.OnFinish(reason)
//   - "[DONE]"          → 不转发(LLM 流终止)
//   - ": ping"          → 不转发(心跳)
//   - 同时 buf 累积所有 delta,供 saveArticle 落库
package generation

import (
	"context"
	"encoding/json"
	"strings"
)

// callbackWriter 实现 llm.StreamWriter,在 WriteChunk 里解析后回调 cb 并写入 buf。
type callbackWriter struct {
	ctx context.Context
	cb  StreamCallback
	buf *strings.Builder
	// errMsg 捕获中心代理「已发 200 头后失败」时以 SSE data 行内传回的 {"error":...}。
	// 中心 LLMStream handler 在出错时只能写 data:{"error":...} 且 HTTP 仍是 200,
	// 若不在此捕获,该错误块会被当成普通 chunk 解析(error 字段无对应 delta)而静默丢弃,
	// 导致 Stream 误判为"空内容成功",上层不退掉 serve-time 对代理的预扣 → 代理被白扣。
	errMsg string
	// finishReason/partial 由 generation 在唯一一次流结束后做完整性判定。
	finishReason string
	partial      bool
}

func newCallbackWriter(ctx context.Context, cb StreamCallback, buf *strings.Builder) *callbackWriter {
	return &callbackWriter{ctx: ctx, cb: cb, buf: buf}
}

// chunkPayload 与 llm.Stream 输出的 JSON 形状对齐。
type chunkPayload struct {
	Delta   string `json:"delta,omitempty"`
	Finish  string `json:"finish,omitempty"`
	Partial bool   `json:"partial,omitempty"`
	Error   string `json:"error,omitempty"` // 中心代理失败时行内传回(HTTP 仍 200),在此捕获
}

func (w *callbackWriter) WriteChunk(data string) error {
	s := strings.TrimSpace(data)
	if s == "" || s == "[DONE]" || strings.HasPrefix(s, ":") {
		// 心跳 ": ping" / 结束 [DONE] 不需要解析
		return nil
	}
	var c chunkPayload
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		// 形态不对就忽略,但仍写 buf(尽量保留内容)
		w.buf.WriteString(s)
		return nil
	}
	if c.Error != "" {
		// 记录中心代理失败信号(不写 buf、不回调 delta),供 Stream 判定为失败并触发退款。
		w.errMsg = c.Error
		return nil
	}
	if c.Delta != "" {
		w.buf.WriteString(c.Delta)
		if w.cb != nil {
			w.cb.OnDelta(c.Delta)
		}
	}
	if c.Partial {
		w.partial = true
	}
	if c.Finish != "" {
		w.finishReason = c.Finish
		switch strings.ToLower(strings.TrimSpace(c.Finish)) {
		case "length", "max_tokens", "timeout", "interrupted":
			w.partial = true
		}
		if w.cb != nil {
			w.cb.OnFinish(c.Finish)
		}
	}
	return nil
}

func (w *callbackWriter) Flush() {
	// 这里不主动 flush。真正 flush 由 handler 层(写到 http.ResponseWriter)负责。
}

func (w *callbackWriter) Done() <-chan struct{} {
	return w.ctx.Done()
}
