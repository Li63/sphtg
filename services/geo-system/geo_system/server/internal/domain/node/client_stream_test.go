package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFedClientLLMStreamUnexpectedEOF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"正文写到一半。\"}\n\n")
	}))
	defer srv.Close()

	c := NewFedClient("lic")
	c.base = srv.URL
	var payloads []string
	err := c.LLMStream(context.Background(), map[string]any{}, func(p string) {
		payloads = append(payloads, p)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err=%v want io.ErrUnexpectedEOF", err)
	}
	if len(payloads) != 1 {
		t.Fatalf("payloads=%v", payloads)
	}
}

func TestFedClientLLMStreamNormalDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"完整正文。\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"finish\":\"stop\"}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := NewFedClient("lic")
	c.base = srv.URL
	err := c.LLMStream(context.Background(), map[string]any{}, func(string) {})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
}
