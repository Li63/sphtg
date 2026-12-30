package wecombot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPostValidatesReceiptsAndHidesSecrets(t *testing.T) {
	for _, tc := range []struct {
		reply    string
		success  bool
		rejected bool
	}{
		{"{\"errcode\":0}", true, false},
		{"{\"errcode\":45009,\"errmsg\":\"secret-value\"}", false, true},
		{"{}", false, false},
		{"{\"errcode\":null}", false, false},
		{"{\"errcode\":0}invalid", false, false},
		{strings.Repeat(" ", 4096) + "{\"errcode\":0}", false, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload struct {
				Msgtype  string
				Markdown struct{ Content string }
			}
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Msgtype != "markdown" || payload.Markdown.Content != "提醒" {
				t.Error("invalid payload")
			}
			_, _ = w.Write([]byte(tc.reply))
		}))
		err := Post(context.Background(), server.Client(), server.URL+"?key=secret-value", "markdown", "提醒")
		server.Close()
		var code Rejection
		if (err == nil) != tc.success || errors.As(err, &code) != tc.rejected || tc.rejected && code != 45009 {
			t.Fatalf("unexpected result %v", err)
		}
		if err != nil && strings.Contains(err.Error(), "secret-value") {
			t.Fatal("leaked bot key")
		}
	}
}

func TestPostDoesNotFollowRedirectsOrLeakNetworkErrors(t *testing.T) {
	client := NewClient()
	if client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("redirects enabled")
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	err := Post(context.Background(), server.Client(), server.URL+"?key=secret-value", "markdown", "提醒")
	if err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("network error: %v", err)
	}
}
