//go:build desktopacceptance

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

const zhihuBodyFailureLogName = "zhihu-body-failure.jsonl"

var zhihuBodyFailureStages = map[string]bool{
	"clear.zhihu.blank_probe":                  true,
	"clear.zhihu.draft_clear":                  true,
	"write.zhihu.paste_dispatch.platform_down": true,
	"write.zhihu.paste_dispatch.timeout":       true,
	"write.zhihu.paste_dispatch.other":         true,
	"readback.zhihu.empty":                     true,
	"readback.zhihu.mismatch":                  true,
	"readback.zhihu.text_mismatch":             true,
	"readback.zhihu.structure_mismatch":        true,
	"readback.zhihu.marker_unavailable":        true,
	"readback.zhihu.read_error":                true,
}

func observeZhihuBodyFailureStage(current, platformCode string, events []sidecar.PublishEvent) string {
	if current != "" || platformCode != "zhihu" {
		return current
	}
	for _, event := range events {
		if event.EventType != "publish_failed" || event.Payload == nil {
			continue
		}
		stage, ok := event.Payload["failureStage"].(string)
		if ok && zhihuBodyFailureStages[stage] {
			return stage
		}
	}
	return ""
}

func zhihuBodyFailureRecord(stage string) ([]byte, error) {
	if !zhihuBodyFailureStages[stage] {
		return nil, errors.New("invalid Zhihu body failure stage")
	}
	line, err := json.Marshal(map[string]string{
		"event": "zhihu_body_failure",
		"stage": stage,
	})
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

func persistZhihuBodyFailureStage(stage string) error {
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	return writeZhihuBodyFailureStage(filepath.Join(base, "GeoSystem", "DesktopLogin", "zhihu-acceptance"), stage)
}

func writeZhihuBodyFailureStage(directory, stage string) error {
	line, err := zhihuBodyFailureRecord(stage)
	if err != nil {
		return err
	}
	return appendBaijiahaoDiagnostic(directory, zhihuBodyFailureLogName, line)
}
