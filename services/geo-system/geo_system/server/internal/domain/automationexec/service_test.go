package automationexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

func TestRunGenerationWithRetry(t *testing.T) {
	type response struct {
		out *generation.GenOutcome
		err error
	}
	success := &generation.GenOutcome{Article: &article.Article{ID: 33}, Complete: true, ContentComplete: true}
	draft := &generation.GenOutcome{Article: &article.Article{ID: 44, Status: article.StatusDraft}}
	upstream := fmt.Errorf("中心 AI 调用失败: HTTP 524: %w", io.ErrUnexpectedEOF)
	for _, tc := range []struct {
		name        string
		responses   []response
		wantRefunds []int
		wantError   string
		cancelAfter time.Duration
	}{
		{name: "first success", responses: []response{{out: success}}},
		{name: "saved draft", responses: []response{{out: draft}}},
		{
			name: "saved article with error stops retries", responses: []response{{draft, io.EOF}},
			wantRefunds: []int{1}, wantError: "生成文章失败: EOF",
		},
		{
			name:        "third success after missing article and upstream error",
			responses:   []response{{out: &generation.GenOutcome{}}, {&generation.GenOutcome{AttemptedSegments: 2}, upstream}, {out: success}},
			wantRefunds: []int{1, 2},
		},
		{
			name:      "third success after nil result and timeout",
			responses: []response{{}, {err: context.DeadlineExceeded}, {out: success}}, wantRefunds: []int{1, 1},
		},
		{
			name: "exhausted", responses: []response{{err: io.EOF}, {err: io.ErrUnexpectedEOF}, {err: upstream}},
			wantRefunds: []int{1, 1, 1}, wantError: "生成文章失败（已重试 2 次）: " + upstream.Error(),
		},
		{
			name: "all empty", responses: []response{{}, {}, {}},
			wantRefunds: []int{1, 1, 1}, wantError: "生成文章失败（已重试 2 次）: 生成内容为空",
		},
		{
			name: "cancel during first backoff", responses: []response{{err: upstream}}, cancelAfter: time.Second,
			wantRefunds: []int{1}, wantError: "生成文章失败: " + upstream.Error(),
		},
		{
			name: "cancel during second backoff", responses: []response{{err: io.EOF}, {err: upstream}}, cancelAfter: 4 * time.Second,
			wantRefunds: []int{1, 1}, wantError: "生成文章失败（已重试 1 次）: " + upstream.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelAfter > 0 {
					time.AfterFunc(tc.cancelAfter, cancel)
				}
				start := time.Now()
				attemptTimes := []time.Duration{0, 3 * time.Second, 9 * time.Second}
				refs := []int64{101}
				var refunds []int
				var calls int
				var previousCtx context.Context
				core, logs := observer.New(zap.WarnLevel)
				runner := generationRunner{
					log: zap.New(core),
					setRunBillRef: func(runID, ref int64) {
						if runID != 22 || ref <= 0 || slices.Contains(refs, ref) || len(refunds) != len(refs) ||
							calls >= len(tc.responses) || time.Since(start) != attemptTimes[calls] {
							t.Fatalf("invalid rotation run=%d ref=%d previous=%v refunds=%v elapsed=%s", runID, ref, refs, refunds, time.Since(start))
						}
						refs = append(refs, ref)
					},
					stream: func(callCtx context.Context, req generation.Req, _ generation.StreamCallback) (*generation.GenOutcome, error) {
						if calls >= len(tc.responses) || len(refs) != calls+1 || req.BillRefID != refs[calls] || time.Since(start) != attemptTimes[calls] {
							t.Fatalf("unexpected attempt %d ref=%d refs=%v elapsed=%s", calls+1, req.BillRefID, refs, time.Since(start))
						}
						deadline, ok := callCtx.Deadline()
						if !ok || time.Until(deadline) != generation.SingleCallTimeout(30*time.Minute) || callCtx.Err() != nil {
							t.Fatal("attempt must have a fresh timeout")
						}
						if previousCtx != nil && previousCtx.Err() == nil {
							t.Fatal("previous attempt context was not released")
						}
						previousCtx = callCtx
						next := tc.responses[calls]
						calls++
						return next.out, next.err
					},
					refund: func(action string, ref int64, segments int) {
						if action != pricing.ActionArticle || len(refunds) != calls-1 || ref != refs[calls-1] || time.Since(start) != attemptTimes[calls-1] {
							t.Fatalf("wrong refund: action=%q ref=%d calls=%d elapsed=%s", action, ref, calls, time.Since(start))
						}
						refunds = append(refunds, segments)
					},
				}
				req := generation.Req{AutomationTemplateID: 11, BillRefID: refs[0]}
				out, finalRef, err := runner.runGenerationWithRetry(ctx, 22, req)
				last := tc.responses[len(tc.responses)-1]
				if calls != len(tc.responses) || len(refs) != calls || finalRef != refs[calls-1] || !slices.Equal(refunds, tc.wantRefunds) {
					t.Fatalf("calls=%d refs=%v final=%d refunds=%v", calls, refs, finalRef, refunds)
				}
				if out != last.out || (err == nil) != (tc.wantError == "") || (err != nil && err.Error() != tc.wantError) {
					t.Fatalf("out=%+v err=%v, want out=%+v err=%q", out, err, last.out, tc.wantError)
				}
				if last.err != nil && !errors.Is(err, last.err) {
					t.Fatalf("lost upstream error: %v", err)
				}
				if tc.cancelAfter > 0 && time.Since(start) != tc.cancelAfter {
					t.Fatalf("cancellation delayed: %s", time.Since(start))
				}
				if calls == 3 && logs.FilterMessage("automationexec: generation failed; retrying").Len() != 2 {
					t.Fatalf("expected two retry warnings: %v", logs.All())
				}
			})
		})
	}
}

func TestGenerationPermanentFailure(t *testing.T) {
	for _, failure := range []error{
		errors.New("算力值不足"), errors.New("余额不足"), errors.New("HTTP 402"), errors.New("llm HTTP 401: unauthorized"),
		errors.New("http 400"), errors.New("http 403"), errors.New("http 404"),
		errors.New("central llm stream: 400 bad request"), errors.New("central llm stream: 401 unauthorized"),
		errors.New("central llm stream: 402 payment required"), errors.New("central llm stream: 403 forbidden"),
		errors.New("central llm stream: 404 not found"), errors.New("节点授权无效或已吊销"),
		errors.New("save article: driver: bad connection"),
		fmt.Errorf("build messages: %w", &generation.InputValidationError{}),
		errors.New("提示词模板不可用或已停用"), errors.New("template: record not found"), errors.New("internal prompt"),
		errors.New("encrypted template requires central proxy"), errors.New("select LLM provider"), errors.New("llm provider service unavailable"),
		errors.New("tenant_id required"), errors.New("prompt_template_id or prompt_code required"),
		errors.New("文章二次优化暂不可用"), errors.New("生成会话初始化失败"),
	} {
		t.Run(failure.Error(), func(t *testing.T) {
			var calls, refunds int
			runner := generationRunner{
				log: zap.NewNop(),
				stream: func(context.Context, generation.Req, generation.StreamCallback) (*generation.GenOutcome, error) {
					calls++
					return nil, failure
				},
				refund: func(_ string, ref int64, segments int) {
					if ref != 101 || segments != 1 {
						t.Fatalf("unexpected refund: ref=%d segments=%d", ref, segments)
					}
					refunds++
				},
				setRunBillRef: func(int64, int64) { t.Fatal("must not retry") },
			}
			_, _, err := runner.runGenerationWithRetry(t.Context(), 22, generation.Req{BillRefID: 101})
			if calls != 1 || refunds != 1 || !errors.Is(err, failure) || err.Error() != "生成文章失败: "+failure.Error() {
				t.Fatalf("calls=%d refunds=%d err=%v", calls, refunds, err)
			}
		})
	}
}

func TestRetryableGenerationError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, err := range []error{
		nil, io.EOF, io.ErrUnexpectedEOF, context.DeadlineExceeded, errors.New("生成内容为空"),
		errors.New("connection reset"), errors.New("timeout"), errors.New("中心 AI 调用失败"),
		errors.New("HTTP 429"), errors.New("HTTP 500"), errors.New("HTTP 502"), errors.New("HTTP 503"), errors.New("HTTP 504"), errors.New("HTTP 524"),
	} {
		if !isRetryableGenerationError(t.Context(), err) || isRetryableGenerationError(ctx, err) {
			t.Errorf("unexpected retry classification for %v", err)
		}
	}
}

func TestGenBudget(t *testing.T) {
	want := 3*generation.SingleCallTimeout(30*time.Minute) + 5*time.Minute
	if got := GenBudget("1500-2000"); got != want {
		t.Fatalf("GenBudget=%s, want %s", got, want)
	}
}

func TestCheckPublishReadiness(t *testing.T) {
	for _, tc := range []struct {
		name, finish, reason, warning, want string
	}{
		{"timeout", "timeout", "stream_timeout", "模型输出超时，已保留部分正文", "正文生成未完成"},
		{"topic", "stop", "", "正文未自然覆盖核心长尾词", "未通过发布校验"},
		{"rewrite", "stop", "", "二次优化失败，已保留初稿并转人工复核", "未通过发布校验"},
		{"approved", "stop", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.WarnLevel)
			svc := Service{log: zap.New(core)}
			result := generation.GenOutcome{
				Article: &article.Article{ID: 33}, ContentComplete: tc.reason == "", Complete: tc.want == "",
				IncompleteReason: tc.reason, FinishReason: tc.finish, Warning: tc.warning,
			}
			err := svc.checkPublishReadiness(11, 22, &result)
			if tc.want == "" {
				if err != nil || logs.Len() != 0 {
					t.Fatalf("ready article: err=%v logs=%v", err, logs.All())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "已保存为草稿") || !strings.Contains(err.Error(), tc.warning) || strings.Contains(err.Error(), "截断") {
				t.Fatalf("wrong draft message: %v", err)
			}
			if logs.Len() != 1 || logs.All()[0].Level != zap.WarnLevel {
				t.Fatalf("expected one warning: %v", logs.All())
			}
			fields := logs.All()[0].ContextMap()
			for key, want := range map[string]any{
				"template_id": int64(11), "run_id": int64(22), "article_id": int64(33),
				"content_complete": result.ContentComplete, "incomplete_reason": tc.reason, "finish_reason": tc.finish,
			} {
				if fields[key] != want {
					t.Errorf("%s=%v want %v", key, fields[key], want)
				}
			}
		})
	}
}
