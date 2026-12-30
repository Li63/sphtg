package api

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type metricTransport func(*http.Request) (*http.Response, error)

func (transport metricTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestMetricSignedEndpoints(t *testing.T) {
	base, _ := url.Parse("https://enterprise.example")
	client := New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	client.SetClientVersion("1.2.3")
	steps := []string{"claim", "queries/37/renew", "queries/37/screenshot", "queries/37/complete", "queries/37/release", "claim"}
	client.http.Transport = metricTransport(func(request *http.Request) (*http.Response, error) {
		if len(steps) == 0 || request.URL.RequestURI() != "/api/v1/desktop/metric/"+steps[0] || request.Method != "POST" {
			t.Fatalf("unexpected request: %s %s", request.Method, request.URL)
		}
		if request.Header.Get("Authorization") != "Bearer access" || request.Header.Get("X-Geo-Device-Id") != "device" || request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("X-Geo-Client-Version") != "1.2.3" {
			t.Fatal("missing signed device headers")
		}
		var input map[string]any
		if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		step := steps[0]
		steps = steps[1:]
		if step != "claim" && input["lease_id"] != "lease" {
			t.Fatal("missing lease_id")
		}
		payload := `{"ok":true}`
		switch step {
		case "claim":
			if input["executor_revision"] != "1.2.3" {
				t.Fatal("missing revision")
			}
			payload = `{"query":{"query_id":37,"lease_id":"lease","cookie_bundle":{"cookies":[{"name":"test","http_only":true}]},"rule":{"home_url":"https://example.org"}}}`
			if len(steps) == 0 {
				payload = `{"query":null}`
			}
		case "queries/37/renew":
			payload = `{"cancelled":true}`
		case "queries/37/screenshot":
			if input["png_base64"] != "iVBORw0KGgo=" {
				t.Fatal("wrong PNG data")
			}
			payload = `{"screenshot_path":"task-3/37.png"}`
		case "queries/37/complete":
			if input["status"] != "done" || input["response_text"] != "answer" || input["screenshot_path"] != "task-3/37.png" {
				t.Fatal("wrong completion")
			}
		case "queries/37/release":
			if input["reason"] != "monitor_stopped" {
				t.Fatal("wrong reason")
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	ctx := context.Background()
	query, err := client.ClaimMetricQuery(ctx, "1.2.3")
	if err != nil || query.QueryID != 37 || !query.CookieBundle.Cookies[0].HTTPOnly {
		t.Fatalf("claim: %v", err)
	}
	lease, err := client.RenewMetricLease(ctx, 37, query.LeaseID)
	if err != nil || !lease.Cancelled {
		t.Fatalf("renew: %v", err)
	}
	path, err := client.UploadMetricScreenshot(ctx, 37, query.LeaseID, []byte("\x89PNG\r\n\x1a\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CompleteMetricQuery(ctx, 37, MetricCompleteRequest{LeaseID: query.LeaseID, Status: "done", ResponseText: "answer", ScreenshotPath: path}); err != nil {
		t.Fatal(err)
	}
	if err := client.ReleaseMetricQuery(ctx, 37, query.LeaseID, "monitor_stopped"); err != nil {
		t.Fatal(err)
	}
	if query, err := client.ClaimMetricQuery(ctx, "1.2.3"); err != nil || query != nil || len(steps) != 0 {
		t.Fatalf("empty claim: %v", err)
	}
}
