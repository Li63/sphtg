//go:build desktopacceptance

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func firstRejectionForLog(t *testing.T) *BootstrapNavigationDiagnostic {
	t.Helper()
	payload := validBootstrapPayload()
	delete(payload, "firstHumanEventType")
	parsed := parseBootstrapFirstRejectedNavigation(payload)
	if parsed == nil {
		t.Fatal("valid first rejection was not parsed")
	}
	return parsed
}

func TestBaijiahaoFirstRejectionLogWhitelistsAdversarialFields(t *testing.T) {
	d := firstRejectionForLog(t)
	d.FirstHumanEventType = "https://private.invalid/?cookie=secret"
	line, err := baijiahaoFirstRejectionRecord(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(line) > baijiahaoFirstRejectionMaxLine {
		t.Fatalf("record exceeds line limit: %d", len(line))
	}
	for _, unsafe := range []string{"private.invalid", "secret", "cookie", "run_id", "article_id", "session_id"} {
		if strings.Contains(string(line), unsafe) {
			t.Fatalf("record leaked %q: %s", unsafe, line)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(line, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 36 || decoded["first_rejected_gate"] != "navigationOverlap" || decoded["redirect_count"] != float64(2) {
		t.Fatalf("unexpected fixed fields: count=%d record=%v", len(decoded), decoded)
	}
	for _, mutator := range []func(*BootstrapNavigationDiagnostic){
		func(d *BootstrapNavigationDiagnostic) { d.FirstRejectedGate = "https://private.invalid/" },
		func(d *BootstrapNavigationDiagnostic) { d.RequestReason = "token=secret" },
		func(d *BootstrapNavigationDiagnostic) { d.NavigationOrdinal = "fourth" },
		func(d *BootstrapNavigationDiagnostic) { d.RedirectCount = 4 },
	} {
		candidate := *d
		mutator(&candidate)
		if _, err := baijiahaoFirstRejectionRecord(&candidate); err == nil {
			t.Fatalf("invalid classification was accepted: %+v", candidate)
		}
	}
	if line, err := baijiahaoFirstRejectionRecord(nil); err != nil || line != nil {
		t.Fatalf("missing first rejection should not create a record: %q %v", line, err)
	}
}

type firstRejectionCloser struct{ actions *[]string }

func (c firstRejectionCloser) PublishCancel(context.Context, string) error {
	*c.actions = append(*c.actions, "cancel")
	return nil
}
func (c firstRejectionCloser) PublishClose(context.Context, string) error {
	*c.actions = append(*c.actions, "close")
	return nil
}

func TestBaijiahaoFirstRejectionCapturedOnceBeforeClose(t *testing.T) {
	first := validBootstrapPayload()
	delete(first, "firstHumanEventType")
	second := validBootstrapPayload()
	delete(second, "firstHumanEventType")
	second["firstRejectedGate"] = "sameEditorPath"
	out := &TargetArticleDryRunResult{PlatformCode: "baijiahao"}
	captureCancelledTargetDryRunDiagnostic(context.Background(), targetStatusReaderFunc(func(context.Context, string, uint64) (*sidecar.PublishStatus, error) {
		return &sidecar.PublishStatus{Events: []sidecar.PublishEvent{
			{EventType: "bootstrap_first_rejected_navigation", Payload: first},
			{EventType: "bootstrap_first_rejected_navigation", Payload: second},
		}}, nil
	}), "run-private", 0, out)
	actions := []string{"capture"}
	directory := t.TempDir()
	closeTargetDryRunSession(firstRejectionCloser{&actions}, "run-private", context.Canceled, out, func(d *BootstrapNavigationDiagnostic) error {
		actions = append(actions, "persist")
		return writeBaijiahaoFirstRejection(directory, d)
	}, func(*baijiahaoNavigationTrace) error { return nil })
	if !reflect.DeepEqual(actions, []string{"capture", "cancel", "persist", "close"}) {
		t.Fatalf("wrong cancellation order: %v", actions)
	}
	data, err := os.ReadFile(filepath.Join(directory, baijiahaoFirstRejectionLogName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 1 || !strings.Contains(string(data), `"first_rejected_gate":"navigationOverlap"`) || strings.Contains(string(data), "sameEditorPath") || strings.Contains(string(data), "run-private") {
		t.Fatalf("first rejection was not persisted exactly once: %s", data)
	}
	// A different platform must never log. Failures can retain evidence too.
	for _, tc := range []struct {
		err      error
		platform string
	}{{context.Canceled, "zhihu"}} {
		count := 0
		closeTargetDryRunSession(firstRejectionCloser{&actions}, "run-private", tc.err, &TargetArticleDryRunResult{PlatformCode: tc.platform, BootstrapFirstRejectedNavigation: out.BootstrapFirstRejectedNavigation}, func(*BootstrapNavigationDiagnostic) error {
			count++
			return nil
		}, func(*baijiahaoNavigationTrace) error { return nil })
		if count != 0 {
			t.Fatalf("unexpected persist for %s: %v", tc.platform, tc.err)
		}
	}
	closeTargetDryRunSession(firstRejectionCloser{&actions}, "run-private", context.Canceled, out, func(*BootstrapNavigationDiagnostic) error {
		actions = append(actions, "persist-error")
		return errors.New("disk unavailable")
	}, func(*baijiahaoNavigationTrace) error { return nil })
	if !reflect.DeepEqual(actions[len(actions)-3:], []string{"cancel", "persist-error", "close"}) {
		t.Fatalf("log failure delayed cleanup: %v", actions)
	}
}

func TestBaijiahaoFirstRejectionLogPrivateAndRotates(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "diagnostics")
	d := firstRejectionForLog(t)
	line, err := baijiahaoFirstRejectionRecord(d)
	if err != nil {
		t.Fatal(err)
	}
	count := int(baijiahaoFirstRejectionMaxBytes/int64(len(line)))*4 + 2
	for range count {
		if err := writeBaijiahaoFirstRejection(directory, d); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(directory)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory permissions: %v %v", info, err)
	}
	for suffix := 0; suffix <= baijiahaoFirstRejectionBackups; suffix++ {
		path := filepath.Join(directory, baijiahaoFirstRejectionLogName)
		if suffix > 0 {
			path += "." + string(rune('0'+suffix))
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > baijiahaoFirstRejectionMaxBytes {
			t.Fatalf("log %d permissions/bound: %v %v", suffix, info, err)
		}
	}
	if _, err := os.Stat(filepath.Join(directory, baijiahaoFirstRejectionLogName+".3")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("third backup exists: %v", err)
	}
}

func TestBaijiahaoFirstRejectionLogRejectsSymlink(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(target, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(directory, baijiahaoFirstRejectionLogName)); err != nil {
		t.Fatal(err)
	}
	if err := writeBaijiahaoFirstRejection(directory, firstRejectionForLog(t)); err == nil {
		t.Fatal("symlink log was followed")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "untouched" {
		t.Fatalf("victim modified: %q %v", data, err)
	}
}
