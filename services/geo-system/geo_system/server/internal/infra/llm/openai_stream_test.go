package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChatStreamDetectsUnexpectedEOFWithoutFinishOrDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"正文写到一半。\"}}]}\n\n")
	}))
	defer srv.Close()

	client := New(srv.URL, "k", "m")
	var got string
	err := client.ChatStream(context.Background(), ChatRequest{}, func(c StreamChunk) {
		got += c.Delta
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err=%v want io.ErrUnexpectedEOF", err)
	}
	if got != "正文写到一半。" {
		t.Fatalf("got=%q", got)
	}
}

func TestChatStreamAcceptsFinishReasonWithoutDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"完整正文。\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()

	client := New(srv.URL, "k", "m")
	err := client.ChatStream(context.Background(), ChatRequest{}, func(StreamChunk) {})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
}
