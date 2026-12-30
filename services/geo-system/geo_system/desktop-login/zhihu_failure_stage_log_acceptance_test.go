//go:build desktopacceptance

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestZhihuBodyFailureStageIsFixedAndPrivate(t *testing.T) {
	events := []sidecar.PublishEvent{{EventType: "publish_failed", Payload: map[string]any{
		"failureStage": "readback.zhihu.text_mismatch",
		"message":      "https://example.invalid/?cookie=private",
	}}}
	stage := observeZhihuBodyFailureStage("", "zhihu", events)
	if stage != "readback.zhihu.text_mismatch" || observeZhihuBodyFailureStage("", "baijiahao", events) != "" {
		t.Fatalf("unexpected platform stage: %q", stage)
	}
	if got := observeZhihuBodyFailureStage("", "zhihu", []sidecar.PublishEvent{{EventType: "publish_failed", Payload: map[string]any{"failureStage": "readback.zhihu.private"}}}); got != "" {
		t.Fatalf("unreviewed stage was accepted: %q", got)
	}
	directory := t.TempDir()
	if err := writeZhihuBodyFailureStage(directory, stage); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(directory, zhihuBodyFailureLogName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "example.invalid") || strings.Contains(string(data), "cookie") {
		t.Fatalf("private payload leaked: %s", data)
	}
	var record map[string]string
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if len(record) != 2 || record["event"] != "zhihu_body_failure" || record["stage"] != stage {
		t.Fatalf("unexpected log record: %+v", record)
	}
	if info, err := os.Stat(filepath.Join(directory, zhihuBodyFailureLogName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("diagnostic log permissions: %v %v", info, err)
	}
	if err := writeZhihuBodyFailureStage(directory, "readback.zhihu.private"); err == nil {
		t.Fatal("unreviewed stage was persisted")
	}
}
