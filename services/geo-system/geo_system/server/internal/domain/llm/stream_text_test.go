package llm

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

type fakeStreamClient struct{ err error }

func (client fakeStreamClient) ChatStream(_ context.Context, _ infrallm.ChatRequest, emit func(infrallm.StreamChunk)) error {
	emit(infrallm.StreamChunk{Delta: " 第一行\n"})
	if client.err != nil {
		return client.err
	}
	emit(infrallm.StreamChunk{Delta: "第二行\" ", FinishReason: "stop"})
	return nil
}

func checkStreamText(t *testing.T, svc *Service, wantText, wantErr string) {
	t.Helper()
	text, err := svc.CompleteStreamText(context.Background(), ChatReq{})
	var message string
	if err != nil {
		message = err.Error()
	}
	if text != wantText || message != wantErr {
		t.Fatalf("text=%q err=%v, want %q %q", text, err, wantText, wantErr)
	}
}

func TestCompleteStreamTextDirect(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}))
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.Encrypt([]byte("test-key"))
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(apiprovider.NewService(db, cipher))
	for _, tc := range []struct {
		name              string
		streamErr         error
		wantText, wantErr string
	}{
		{"complete", nil, " 第一行\n第二行\" ", ""},
		{"truncated", io.ErrUnexpectedEOF, "", "llm stream interrupted (interrupted)"},
		{"timeout", context.DeadlineExceeded, "", "llm stream interrupted (timeout)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock.ExpectQuery("SELECT .* FROM `api_providers`").WillReturnRows(
				sqlmock.NewRows([]string{"id", "base_url", "api_key_cipher", "model"}).AddRow(1, "https://example.invalid", key, "test-model"))
			svc.newStreamClient = func(baseURL, apiKey, model string) streamClient {
				if baseURL != "https://example.invalid" || apiKey != "test-key" || model != "test-model" {
					t.Fatal("unexpected provider configuration")
				}
				return fakeStreamClient{err: tc.streamErr}
			}
			checkStreamText(t, svc, tc.wantText, tc.wantErr)
		})
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteStreamTextCentral(t *testing.T) {
	const delta = `{"delta":"内容"}`
	for _, tc := range []struct {
		name              string
		payloads          []string
		wantText, wantErr string
	}{
		{"complete", []string{`: ping`, delta, `{"usage":{"total_tokens":3}}`, `{"delta":"\n结束"}`, `{"finish":"stop"}`, `[DONE]`}, "内容\n结束", ""},
		{"partial", []string{delta, `{"finish":"timeout","partial":true}`, `[DONE]`}, "", "llm stream interrupted (timeout)"},
		{"empty", []string{`{"delta":" \n\t"}`, `[DONE]`}, "", "llm stream empty response"},
		{"error event", []string{delta, `{"error":"中心 AI 调用失败"}`}, "", "中心 AI 调用失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(nil)
			svc.SetCentral(&usageTestCentral{payloads: tc.payloads})
			checkStreamText(t, svc, tc.wantText, tc.wantErr)
		})
	}
}

func TestCompleteStreamTextReturnsStreamError(t *testing.T) {
	upstream := errors.New("connection reset")
	svc := NewService(nil)
	svc.SetCentral(&usageTestCentral{payloads: []string{`{"delta":"残缺"}`}, err: upstream})
	if text, err := svc.CompleteStreamText(context.Background(), ChatReq{}); err != upstream || text != "" {
		t.Fatalf("text=%q err=%v, want empty text and original error", text, err)
	}
}

func TestCompleteStreamTextPreservesNonRetryableErrorOverTransportDrop(t *testing.T) {
	svc := NewService(nil)
	svc.SetCentral(&usageTestCentral{
		payloads: []string{`{"error":"中心 AI 调用失败","code":"service_unavailable","retryable":false}`},
		err:      errors.New("unexpected EOF"),
	})
	text, err := svc.CompleteStreamText(context.Background(), ChatReq{})
	var streamErr *StreamError
	if text != "" || !errors.As(err, &streamErr) || !streamErr.NonRetryable || streamErr.Code != "service_unavailable" {
		t.Fatalf("text=%q err=%v, want non-retryable service_unavailable StreamError", text, err)
	}
}
