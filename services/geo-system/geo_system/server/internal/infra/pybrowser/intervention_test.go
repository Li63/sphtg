package pybrowser

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type interventionTransport func(*http.Request) (*http.Response, error)

func (send interventionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return send(req)
}

func interventionTestClient(t *testing.T, budget time.Duration, status int, body string, check func(*http.Request)) *Client {
	t.Helper()
	client := NewClient(New(Options{ExternalURL: "http://executor.test", ExternalToken: "internal-token"}))
	client.http.Transport = interventionTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		deadline, ok := req.Context().Deadline()
		if remaining := time.Until(deadline); !ok || remaining > budget || remaining < budget-time.Second {
			t.Fatalf("request budget = %v, want %v", remaining, budget)
		}
		if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer internal-token" || req.Header.Get("Content-Type") != "application/json" {
			t.Fatal("incorrect method or headers")
		}
		check(req)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return client
}

func TestSetPublishIntervention(t *testing.T) {
	for _, test := range []struct {
		status     int
		body, code string
	}{
		{200, `{"ok":true,"control_mode":"manual","readonly":false,"remaining_intervention_seconds":527}`, ""},
		{404, `{"detail":"publish_session_not_found"}`, CodePublishSessionNotFound},
		{409, `{"detail":{"code":"intervention_not_allowed"}}`, CodeInterventionNotAllowed},
		{409, `{"detail":{"detail":"final_submit_locked"}}`, CodeFinalSubmitLocked},
		{409, `{"detail":{"code":"attempt_mismatch","detail":"sensitive"}}`, CodeAttemptMismatch},
		{409, `{"detail":"intervention_timeout"}`, CodeInterventionTimeout},
		{409, `{"detail":"sensitive"}`, CodeUnknown},
	} {
		t.Run(http.StatusText(test.status)+"/"+test.code, func(t *testing.T) {
			client := interventionTestClient(t, 10*time.Second, test.status, test.body, func(req *http.Request) {
				var payload map[string]string
				if req.URL.Path != "/v1/publish/42/intervention" || json.NewDecoder(req.Body).Decode(&payload) != nil ||
					len(payload) != 2 || payload["action"] != "pause" || payload["attempt_id"] != "attempt-1" {
					t.Fatalf("unexpected request: %s %+v", req.URL, payload)
				}
			})
			result, err := client.SetPublishIntervention(t.Context(), "42", "attempt-1", "pause")
			if test.code != "" {
				if apiErr, ok := AsAPIError(err); !ok || apiErr.Status != test.status || apiErr.Code != test.code || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("API error = %+v, want %s", err, test.code)
				}
			} else if err != nil || !result.OK || result.ControlMode != "manual" || result.Readonly || result.RemainingInterventionSeconds != 527 {
				t.Fatalf("result = %+v, err = %v", result, err)
			}
		})
	}
}

func TestPublishInterventionBudget(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		budget := 6*time.Minute + 30*time.Second
		if allowed {
			budget = 16*time.Minute + 30*time.Second
		}
		client := interventionTestClient(t, budget, 200, `{}`, func(req *http.Request) {
			var payload struct {
				Opts map[string]any `json:"opts"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if flag, present := payload.Opts["allow_manual_intervention"]; present != allowed || present && flag != true {
				t.Fatalf("unexpected flag: %+v", payload.Opts)
			}
		})
		if _, err := client.Publish(t.Context(), PublishRequestDTO{Opts: PublishOptsDTO{AllowManualIntervention: allowed}}); err != nil {
			t.Fatal(err)
		}
	}
}
