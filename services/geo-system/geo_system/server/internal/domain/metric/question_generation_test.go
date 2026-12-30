package metric

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
)

const validQuestionJSON = `{"questions":[{"question":"如何选择？","source_word":"选型"}]}`

func TestGenerateQuestionsWithRetry(t *testing.T) {
	var delays []time.Duration
	calls := 0
	complete := func(ctx context.Context, req domainllm.ChatReq) (string, error) {
		calls++
		if req.TenantID != 42 || ctx.Err() != nil {
			t.Fatalf("attempt %d: tenant=%d err=%v", calls, req.TenantID, ctx.Err())
		}
		switch calls {
		case 1:
			return "", errors.New("llm http 502: Bad Gateway")
		case 2:
			return "", io.EOF
		default:
			return validQuestionJSON, nil
		}
	}
	wait := func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	questions, err := generateQuestionsWithRetry(context.Background(), domainllm.ChatReq{TenantID: 42}, complete, wait)
	if err != nil || len(questions) != 1 || questions[0].Question != "如何选择？" || questions[0].SourceWord != "选型" {
		t.Fatalf("questions=%+v err=%v", questions, err)
	}
	if calls != 3 || !slices.Equal(delays, []time.Duration{3 * time.Second, 6 * time.Second}) {
		t.Fatalf("calls=%d delays=%v", calls, delays)
	}
}

func TestGenerateQuestionsWithRetryPermanent(t *testing.T) {
	for _, message := range []string{
		"llm http 400: bad JSON", "llm http 401", "central llm stream: 402", "http 403", "HTTP 404",
		"llm http 405: method not allowed", "llm http 409: conflict", "llm http 413: payload too large",
		"llm http 415: unsupported media type", "llm http 422: unprocessable entity",
		"算力不足", "余额不足", "节点授权无效", "select llm provider", "llm provider service unavailable",
		"平台尚未配置可用的 llm provider", "供应商未配置", "llm http 429: insufficient_quota",
		"decrypt api key failed", "供应商密钥解密失败", "base64 decode: illegal base64 data",
		"ciphertext too short", "gcm open: cipher: message authentication failed",
	} {
		t.Run(message, func(t *testing.T) {
			failure := errors.New(message)
			calls := 0
			_, err := generateQuestionsWithRetry(context.Background(), domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
				calls++
				return "", failure
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			})
			if calls != 1 || !errors.Is(err, failure) {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	t.Run("non-retryable central stream error", func(t *testing.T) {
		failure := &domainllm.StreamError{Message: "中心 AI 调用失败", Code: "service_unavailable", NonRetryable: true}
		calls := 0
		_, err := generateQuestionsWithRetry(context.Background(), domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
			calls++
			return "", failure
		}, func(context.Context, time.Duration) error {
			t.Fatal("unexpected retry for non-retryable central stream error")
			return nil
		})
		if calls != 1 || !errors.Is(err, failure) {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
		if got := formatQuestionGenTaskError(err); got != "自动任务:生成提问词失败（大模型服务不可用或余额不足）" {
			t.Fatalf("formatQuestionGenTaskError=%q", got)
		}
	})
}

func TestGenerateQuestionsWithRetryInvalidResponse(t *testing.T) {
	for _, raw := range []string{`{"questions":[{"question":"半截"}`, `{"questions":[]}`, ""} {
		calls := 0
		questions, err := generateQuestionsWithRetry(context.Background(), domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
			calls++
			if calls == 1 {
				return raw, nil
			}
			return validQuestionJSON, nil
		}, func(context.Context, time.Duration) error { return nil })
		if err != nil || calls != 2 || len(questions) != 1 || questions[0].Question != "如何选择？" {
			t.Fatalf("first=%q calls=%d questions=%v err=%v", raw, calls, questions, err)
		}
	}
}

func TestGenerateQuestionsWithRetryExhaustion(t *testing.T) {
	for _, message := range []string{
		"HTTP 503", "central llm stream: 504", "llm http 429", "llm http 408",
		"Post \"https://gpt.qazwsx.cfd/v1/chat/completions\": dial tcp 10.0.0.1:443: i/o timeout",
		"unexpected EOF", "connection reset", "llm stream interrupted (timeout)", "llm stream empty response",
	} {
		calls, waits := 0, 0
		failure := errors.New(message)
		_, err := generateQuestionsWithRetry(context.Background(), domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
			calls++
			return "", failure
		}, func(context.Context, time.Duration) error {
			waits++
			return nil
		})
		if calls != 3 || waits != 2 || !errors.Is(err, failure) {
			t.Fatalf("failure=%q calls=%d waits=%d err=%v", message, calls, waits, err)
		}
	}
}

func TestGenerateQuestionsWithRetryCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := generateQuestionsWithRetry(ctx, domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
		t.Fatal("attempt after cancellation")
		return "", nil
	}, waitQueryRetry)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestGenerateQuestionsWithRetryDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		var budgets []time.Duration
		_, err := generateQuestionsWithRetry(ctx, domainllm.ChatReq{}, func(attempt context.Context, _ domainllm.ChatReq) (string, error) {
			deadline, ok := attempt.Deadline()
			if !ok {
				t.Fatal("missing deadline")
			}
			budgets = append(budgets, time.Until(deadline))
			<-attempt.Done()
			return "", attempt.Err()
		}, waitQueryRetry)
		if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(budgets, []time.Duration{90 * time.Second, 90 * time.Second, 51 * time.Second}) {
			t.Fatalf("budgets=%v err=%v", budgets, err)
		}
	})
}

func TestGenerateQuestionsWithRetryCancelDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		start := time.Now()
		time.AfterFunc(time.Second, cancel)
		calls := 0
		_, err := generateQuestionsWithRetry(ctx, domainllm.ChatReq{}, func(context.Context, domainllm.ChatReq) (string, error) {
			calls++
			return "", io.EOF
		}, waitQueryRetry)
		if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != time.Second {
			t.Fatalf("calls=%d elapsed=%s err=%v", calls, time.Since(start), err)
		}
	})
}

func TestFormatQuestionGenTaskError(t *testing.T) {
	const prefix = "自动任务:生成提问词失败"
	for _, tc := range []struct {
		messages []string
		want     string
	}{
		{[]string{"502", "HTTP 503", "central llm stream: 504", "unexpected EOF", "connection reset by peer", "timeout", "llm stream interrupted", "context deadline exceeded"}, prefix + "（大模型接口网络波动）"},
		{[]string{"429", "RATE_LIMIT"}, prefix + "（大模型接口限流，请稍后重试）"},
		{[]string{"解析 LLM 输出失败", "llm stream empty response", "invalid JSON"}, prefix + "（大模型返回格式异常）"},
		{[]string{"401", "402", "403", "算力不足", "余额不足", "节点授权无效", "select LLM provider", "供应商未配置"}, prefix + "（大模型服务不可用或余额不足）"},
		{[]string{"other failure", "request 14012"}, prefix},
	} {
		for _, message := range tc.messages {
			err := errors.New(message + " https://relay.internal/v1?key=sk-secret 10.0.0.1")
			if got := formatQuestionGenTaskError(err); got != tc.want || strings.Contains(got, "sk-secret") {
				t.Errorf("%q: got %q, want %q", message, got, tc.want)
			}
		}
	}
}
