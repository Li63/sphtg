package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLifecycleHandlerAllowsOnlySafeEventsAndFields(t *testing.T) {
	var output bytes.Buffer
	handler := &lifecycleHandler{next: slog.NewJSONHandler(&output, nil)}
	logger := slog.New(handler)
	logger.Info(eventSidecarStart,
		"pid", 42,
		"session", "secret-session",
		"url", "https://example.test/login?token=secret",
		"cookie", "sid=secret",
	)
	logger.Info(eventSidecarRPC, "method", "status", "token", "secret-token")
	logger.Info(eventSidecarStatus, "logged_in", true, "manual_confirm", false, "page_ready", true, "session", "secret-session")
	logger.Info(eventSidecarConfirm, "logged_in", true, "manual_confirm", true, "page_ready", true, "cookie", "sid=secret")
	logger.Info(eventSidecarCollect, "complete", false, "missing_count", 2, "missing", "secret-cookie-name")
	logger.Info(eventSidecarClose, "session", "secret-session")
	logger.Info(eventSidecarExit, "exit_code", 1, "expected", false, "stderr", "secret-stderr")
	logger.Warn("unapproved_event", "password", "secret-password")

	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("logged %d lines, want 7: %q", len(lines), output.String())
	}
	joined := output.String()
	for _, forbidden := range []string{
		"secret-session", "example.test", "secret-token", "sid=secret",
		"secret-cookie-name", "secret-stderr", "secret-password", "unapproved_event",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("forbidden value %q reached lifecycle log: %s", forbidden, joined)
		}
	}

	var start map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
		t.Fatal(err)
	}
	if start["msg"] != eventSidecarStart || start["pid"] != float64(42) {
		t.Fatalf("unexpected start event: %#v", start)
	}
}

func TestRotatingLogWriterBoundsFilesAndBackups(t *testing.T) {
	directory := t.TempDir()
	writer, err := newRotatingLogWriter(directory, "lifecycle.log", 12, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{"first\n", "second\n", "third\n", "fourth\n"} {
		if _, err := writer.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"lifecycle.log", "lifecycle.log.1", "lifecycle.log.2"} {
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil {
			t.Fatalf("missing rotated file %s: %v", name, err)
		}
		if info.Size() > 12 {
			t.Fatalf("rotated file %s exceeds limit: %d", name, info.Size())
		}
	}
	if _, err := os.Stat(filepath.Join(directory, "lifecycle.log.3")); !os.IsNotExist(err) {
		t.Fatalf("unexpected backup beyond retention limit: %v", err)
	}
}

func TestLifecycleHandlerDropsAttachedAttrsAndGroups(t *testing.T) {
	var output bytes.Buffer
	handler := &lifecycleHandler{next: slog.NewJSONHandler(&output, nil)}
	record := slog.NewRecord(time.Now(), slog.LevelInfo, eventSidecarRPC, 0)
	record.AddAttrs(
		slog.String("method", "confirm"),
		slog.String("session", "must-not-log"),
		slog.Group("request", slog.String("url", "https://secret.test")),
	)
	if err := handler.Handle(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if value := output.String(); !strings.Contains(value, `"method":"confirm"`) || strings.Contains(value, "must-not-log") || strings.Contains(value, "secret.test") {
		t.Fatalf("unexpected filtered record: %s", value)
	}
}

func TestLifecycleHandlerSanitizesValuesInAllowedFields(t *testing.T) {
	var output bytes.Buffer
	handler := &lifecycleHandler{next: slog.NewJSONHandler(&output, nil)}
	logger := slog.New(handler)
	logger.Info(eventSidecarRPC, "method", "https://secret.test/?token=must-not-log")
	logger.Info(eventSidecarStart, "pid", "must-not-log")
	logger.Info(eventSidecarExit, "exit_code", "must-not-log", "expected", "must-not-log")

	logged := output.String()
	if strings.Contains(logged, "secret.test") || strings.Contains(logged, "must-not-log") {
		t.Fatalf("unsafe allowed-field value reached lifecycle log: %s", logged)
	}
	if !strings.Contains(logged, `"method":"unknown"`) {
		t.Fatalf("unknown RPC method was not normalized: %s", logged)
	}
}

func TestSafeRPCMethodKeepsOnlyFixedPublishProtocolNames(t *testing.T) {
	for _, method := range []string{
		"publishStart", "publishStatus", "publishPause", "publishResume", "toutiaoPreflightAck",
		"publishCancel", "checkpointAck", "publishClose",
	} {
		if got := safeRPCMethod(method); got != method {
			t.Fatalf("fixed publish RPC %q was hidden as %q", method, got)
		}
	}
	if got := safeRPCMethod("publishDynamicSelector"); got != "unknown" {
		t.Fatalf("unapproved RPC method reached lifecycle log: %q", got)
	}
}
