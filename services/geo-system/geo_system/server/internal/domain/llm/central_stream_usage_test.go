package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

type usageTestCentral struct {
	payloads []string
	err      error
}

func (f *usageTestCentral) Completion(context.Context, CentralChatReq) (*infrallm.ChatResponse, error) {
	return nil, errors.New("not used")
}

func (f *usageTestCentral) StreamRaw(_ context.Context, _ CentralChatReq, onPayload func(string)) error {
	for _, payload := range f.payloads {
		onPayload(payload)
	}
	return f.err
}

type usageTestWriter struct {
	chunks []string
	done   chan struct{}
}

func (w *usageTestWriter) WriteChunk(data string) error {
	w.chunks = append(w.chunks, data)
	return nil
}
func (*usageTestWriter) Flush()                  {}
func (w *usageTestWriter) Done() <-chan struct{} { return w.done }

func TestCentralStreamConsumesUsageControlPayload(t *testing.T) {
	central := &usageTestCentral{payloads: []string{
		`{"delta":"正文"}`,
		`{"usage":{"prompt_tokens":11,"completion_tokens":22,"total_tokens":33}}`,
		`{"finish":"stop"}`,
		`[DONE]`,
	}}
	svc := NewService(nil)
	svc.SetCentral(central)
	w := &usageTestWriter{done: make(chan struct{})}
	var got []Usage
	if err := svc.Stream(context.Background(), ChatReq{}, w, func(usage Usage) {
		got = append(got, usage)
	}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	wantUsage := []Usage{{PromptTokens: 11, CompletionTokens: 22, TotalTokens: 33}}
	if !reflect.DeepEqual(got, wantUsage) {
		t.Fatalf("usage=%+v want %+v", got, wantUsage)
	}
	wantChunks := []string{`{"delta":"正文"}`, `{"finish":"stop"}`, `[DONE]`}
	if !reflect.DeepEqual(w.chunks, wantChunks) {
		t.Fatalf("chunks=%q want %q", w.chunks, wantChunks)
	}
}

func TestStreamPartialFinish(t *testing.T) {
	const delta = `{"delta":"已生成正文。"}`
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"deadline", fmt.Errorf("read: %w", context.DeadlineExceeded), `{"finish":"timeout","partial":true}`},
		{"network", io.ErrUnexpectedEOF, `{"finish":"interrupted","partial":true}`},
		{"canceled", context.Canceled, `{"finish":"interrupted","partial":true}`},
		{"EOF", io.EOF, ""},
		{"normal", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := partialStreamFinish(len(delta), tc.err); got != tc.want {
				t.Fatalf("partial finish=%q want %q", got, tc.want)
			}
			if got := partialStreamFinish(0, tc.err); got != "" {
				t.Fatalf("unexpected finish without output: %q", got)
			}
			svc := NewService(nil)
			svc.SetCentral(&usageTestCentral{payloads: []string{delta}, err: tc.err})
			writer := &usageTestWriter{}
			if err := svc.Stream(context.Background(), ChatReq{}, writer, nil); !errors.Is(err, tc.err) {
				t.Fatalf("proxy error=%v want %v", err, tc.err)
			}
			want := []string{delta}
			if tc.want != "" {
				want = append(want, tc.want)
			}
			if !reflect.DeepEqual(writer.chunks, want) {
				t.Fatalf("chunks=%q want %q", writer.chunks, want)
			}
		})
	}
}
