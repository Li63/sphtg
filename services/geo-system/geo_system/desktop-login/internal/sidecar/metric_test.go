package sidecar

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMetricAskIsolatedRPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX shell")
	}
	script := `#!/bin/sh
IFS= read -r line
case "$line" in
  *'"method":"metricAsk"'*'"queryId":37'*'"platformCode":"demo"'*) ;;
  *) exit 1 ;;
esac
printf '%s\n' '{"jsonrpc":"2.0","method":"metricProgress","params":{"status":"waiting_human"}}'
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"responseText":"answer","shareUrl":"https://demo.org","citations":[{"url":"https://source.org"}],"screenshotPath":"test.png"}}'
read -r ignored
`
	path := filepath.Join(t.TempDir(), "metric-helper")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	client := New(path, nil)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	progress := make(chan string, 1)
	result, err := client.MetricAsk(ctx, MetricAskParams{QueryID: 37, PlatformCode: "demo", OnProgress: func(status string) { progress <- status }})
	if err != nil || result.ResponseText != "answer" || result.ScreenshotPath != "test.png" || result.Citations[0].URL != "https://source.org" {
		t.Fatalf("result: %+v %v", result, err)
	}
	if len(progress) != 1 || <-progress != "waiting_human" || client.cmd != nil {
		t.Fatal("invalid progress or shared process")
	}
	cancel()
	if _, err := client.MetricAsk(ctx, MetricAskParams{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled RPC started")
	}
}
