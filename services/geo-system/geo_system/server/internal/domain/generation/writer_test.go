package generation

import (
	"context"
	"strings"
	"testing"
)

// TestCallbackWriter_CapturesErrorChunk 钉住代理白扣根因修复:中心代理"已发 200 头后失败"会以
// SSE data 行内传回 {"error":...}(HTTP 仍 200)。callbackWriter 必须【捕获】到 errMsg 而非静默吞掉,
// 否则 Stream 误判为"空内容成功"→ 不退 serve-time 预扣 → 代理被白扣。
func TestCallbackWriter_CapturesErrorChunk(t *testing.T) {
	var buf strings.Builder
	w := newCallbackWriter(context.Background(), nil, &buf)
	if err := w.WriteChunk(`{"error":"中心 AI 调用失败"}`); err != nil {
		t.Fatalf("WriteChunk error 块不应返回 err: %v", err)
	}
	if w.errMsg != "中心 AI 调用失败" {
		t.Errorf("error 块未被捕获到 errMsg,实际=%q(将导致代理被白扣)", w.errMsg)
	}
	if buf.Len() != 0 {
		t.Errorf("error 块不应写入正文 buf,实际=%q", buf.String())
	}
}

// TestCallbackWriter_DeltaAndHeartbeat delta 正常累积、心跳/DONE 忽略、不误置 errMsg。
func TestCallbackWriter_DeltaAndHeartbeat(t *testing.T) {
	var buf strings.Builder
	w := newCallbackWriter(context.Background(), nil, &buf)
	for _, chunk := range []string{`{"delta":"你好"}`, `: ping`, `{"delta":"世界"}`, `{"finish":"stop"}`, `[DONE]`} {
		if err := w.WriteChunk(chunk); err != nil {
			t.Fatalf("WriteChunk(%q) 返回 err: %v", chunk, err)
		}
	}
	if buf.String() != "你好世界" {
		t.Errorf("delta 累积错误,实际=%q", buf.String())
	}
	if w.errMsg != "" {
		t.Errorf("正常流不应置 errMsg,实际=%q", w.errMsg)
	}
}

func TestCallbackWriterPartialFinish(t *testing.T) {
	for _, finish := range []string{"length", "MAX_TOKENS", "timeout", "interrupted", "stop"} {
		writer := newCallbackWriter(context.Background(), nil, &strings.Builder{})
		if err := writer.WriteChunk(`{"finish":"` + finish + `"}`); err != nil {
			t.Fatal(err)
		}
		if writer.finishReason != finish || writer.partial != (finish != "stop") {
			t.Errorf("finish=%q partial=%v for %q", writer.finishReason, writer.partial, finish)
		}
	}
	writer := newCallbackWriter(context.Background(), nil, &strings.Builder{})
	_ = writer.WriteChunk(`{"partial":true}`)
	_ = writer.WriteChunk(`{"finish":"stop"}`)
	if !writer.partial {
		t.Fatal("stop cleared earlier partial signal")
	}
}
