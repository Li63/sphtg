package handlers

import (
	"errors"
	"strings"
	"testing"
)

func TestCentralStreamErrorPayloadClassification(t *testing.T) {
	for _, tc := range []struct {
		err       error
		wantCode  string
		retryable bool
	}{
		{errors.New("llm http 401: invalid_api_key sk-secret"), "service_unavailable", false},
		{errors.New("llm http 403: forbidden"), "service_unavailable", false},
		{errors.New("select llm provider: 未配置"), "service_unavailable", false},
		{errors.New("decrypt api key failed"), "service_unavailable", false},
		{errors.New("gcm open: cipher: message authentication failed"), "service_unavailable", false},
		{errors.New("base64 decode: illegal base64 data"), "service_unavailable", false},
		{errors.New("ciphertext too short"), "service_unavailable", false},
		{errors.New("llm http 409: conflict"), "bad_request", false},
		{errors.New("llm http 410: gone"), "bad_request", false},
		{errors.New("llm http 415: unsupported media type"), "bad_request", false},
		{errors.New("llm http 422: invalid model"), "bad_request", false},
		{errors.New("dial tcp 10.0.0.1:443: i/o timeout"), "", true},
		{errors.New("llm http 408: request timeout"), "", true},
		{errors.New("llm http 429: rate limit"), "", true},
		{errors.New("llm http 502: bad gateway"), "", true},
		{errors.New("unexpected EOF"), "", true},
	} {
		payload := centralStreamErrorPayload(tc.err)
		if strings.Contains(payload, "sk-secret") {
			t.Fatalf("payload leaked secret: %s", payload)
		}
		if tc.wantCode != "" && !strings.Contains(payload, `"code":"`+tc.wantCode+`"`) {
			t.Errorf("err=%v payload=%s want code %s", tc.err, payload, tc.wantCode)
		}
		wantRetry := `"retryable":true`
		if !tc.retryable {
			wantRetry = `"retryable":false`
		}
		if !strings.Contains(payload, wantRetry) {
			t.Errorf("err=%v payload=%s want %s", tc.err, payload, wantRetry)
		}
	}
}
