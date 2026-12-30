//go:build desktopacceptance

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	baijiahaoFirstRejectionLogName  = "baijiahao-first-rejection.jsonl"
	baijiahaoFirstRejectionMaxBytes = int64(32 << 10)
	baijiahaoFirstRejectionMaxLine  = 2 << 10
	baijiahaoFirstRejectionBackups  = 2
)

var baijiahaoFirstRejectionLogMu sync.Mutex

type targetDryRunSessionCloser interface {
	PublishCancel(context.Context, string) error
	PublishClose(context.Context, string) error
}

func closeTargetDryRunSession(closer targetDryRunSessionCloser, runID string, runErr error, out *TargetArticleDryRunResult, persist func(*BootstrapNavigationDiagnostic) error, persistTrace func(*baijiahaoNavigationTrace) error) {
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if runErr != nil {
		_ = closer.PublishCancel(closeCtx, runID)
	}
	if runErr != nil && out != nil && out.PlatformCode == "baijiahao" {
		// Failure and cancellation are both useful evidence. Never serialize
		// the raw sidecar payload, even when the session is about to close.
		if out.BootstrapFirstRejectedNavigation != nil {
			_ = persist(out.BootstrapFirstRejectedNavigation)
		}
		if out.navigationTrace != nil {
			_ = persistTrace(out.navigationTrace)
		}
	}
	_ = closer.PublishClose(closeCtx, runID)
}

// This file exists only in acceptance binaries. It stores one bounded record
// for a cancelled Baijiahao dry-run, without task, article or session IDs.
func persistBaijiahaoFirstRejection(d *BootstrapNavigationDiagnostic) error {
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	return writeBaijiahaoFirstRejection(filepath.Join(base, "GeoSystem", "DesktopLogin", "baijiahao-acceptance"), d)
}

func baijiahaoFirstRejectionRecord(d *BootstrapNavigationDiagnostic) ([]byte, error) {
	if d == nil {
		return nil, nil
	}
	gate, gateOK := bootstrapRejectedGate(d.FirstRejectedGate)
	reason, reasonOK := bootstrapDiagnosticEnum(d.RequestReason, "none", "scriptInitiated", "httpHeaderRefresh", "metaTagRefresh", "reload")
	navigation, navigationOK := bootstrapDiagnosticEnum(d.NavigationType, "none", "differentDocument", "reload", "reloadBypassingCache", "other")
	initiator, initiatorOK := bootstrapDiagnosticEnum(d.NetworkInitiator, "none", "script", "other", "parser", "preload")
	ordinal, ordinalOK := bootstrapDiagnosticEnum(d.NavigationOrdinal, "none", "first", "second", "third_or_later")
	outcome, outcomeOK := bootstrapDiagnosticEnum(d.AgentNavigationOutcome, "not_started", "pending", "allowed", "denied")
	rendererGate, rendererOK := bootstrapDiagnosticEnum(d.RendererRequestGate, "none", "agent_overlap", "reason", "disposition", "url", "conflict", "overlap", "accepted")
	if !gateOK || gate == "none" || !reasonOK || !navigationOK || !initiatorOK || !ordinalOK || !outcomeOK || !rendererOK || d.RedirectCount > 3 {
		return nil, errors.New("invalid Baijiahao first-rejection classification")
	}
	// Construct a fresh fixed-key map. Never serialize the sidecar payload or
	// the diagnostic struct, which may gain fields in a future change.
	record := map[string]any{
		"event":               "baijiahao_first_rejected_navigation",
		"first_rejected_gate": gate, "request_reason": reason,
		"navigation_type": navigation, "network_initiator": initiator,
		"navigation_ordinal": ordinal, "agent_navigation_outcome": outcome,
		"renderer_request_gate": rendererGate, "redirect_count": d.RedirectCount,
		"cdp_attached": d.CDPAttached, "same_editor_path": d.SameEditorPath,
		"allowed": d.Allowed, "limit_hit": d.LimitHit,
		"unbound_start_seen": d.UnboundStartSeen, "unbound_document_seen": d.UnboundDocumentSeen,
		"unbound_commit_seen": d.UnboundCommitSeen,
		"bootstrap_active":    d.BootstrapActive, "baseline_pending": d.BaselinePending,
		"human_clear": d.HumanClear, "checkpoint_clear": d.CheckpointClear,
		"final_phase_clear": d.FinalPhaseClear, "bootstrap_generation_match": d.BootstrapGenerationMatch,
		"request_present": d.RequestPresent, "request_url_match": d.RequestURLMatch,
		"request_generation_match": d.RequestGenerationMatch, "start_seen": d.StartSeen,
		"document_request_seen": d.DocumentRequestSeen, "document_loader_match": d.DocumentLoaderMatch,
		"document_request_id_present": d.DocumentRequestIDPresent,
		"request_id_equals_loader":    d.RequestIDEqualsLoader, "document_url_match": d.DocumentURLMatch,
		"document_script_initiated": d.DocumentScriptInitiated,
		"document_before_start":     d.DocumentBeforeStart, "request_fresh": d.RequestFresh,
		"within_bootstrap_window": d.WithinBootstrapWindow, "under_redirect_limit": d.UnderRedirectLimit,
	}
	line, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	if len(line)+1 > baijiahaoFirstRejectionMaxLine {
		return nil, errors.New("Baijiahao first-rejection record exceeds size limit")
	}
	return append(line, '\n'), nil
}

func writeBaijiahaoFirstRejection(directory string, d *BootstrapNavigationDiagnostic) error {
	line, err := baijiahaoFirstRejectionRecord(d)
	if err != nil || line == nil {
		return err
	}
	return appendBaijiahaoDiagnostic(directory, baijiahaoFirstRejectionLogName, line)
}

func appendBaijiahaoDiagnostic(directory, name string, line []byte) error {
	baijiahaoFirstRejectionLogMu.Lock()
	defer baijiahaoFirstRejectionLogMu.Unlock()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if err := requirePrivateLogDirectory(directory); err != nil {
		return err
	}
	path := filepath.Join(directory, name)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("Baijiahao diagnostic log is not a regular file")
		}
		if info.Size() > baijiahaoFirstRejectionMaxBytes {
			return errors.New("Baijiahao diagnostic log already exceeds size limit")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
		if info.Size()+int64(len(line)) > baijiahaoFirstRejectionMaxBytes {
			if err := rotateBaijiahaoFirstRejection(path); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("Baijiahao diagnostic log is not a regular file")
	}
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	if _, err := file.Write(line); err != nil {
		return err
	}
	return file.Sync()
}

func requirePrivateLogDirectory(directory string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("Baijiahao diagnostic directory is not a directory")
	}
	return os.Chmod(directory, 0o700)
}

func rotateBaijiahaoFirstRejection(path string) error {
	for index := baijiahaoFirstRejectionBackups; index >= 1; index-- {
		destination := fmt.Sprintf("%s.%d", path, index)
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		source := path
		if index > 1 {
			source = fmt.Sprintf("%s.%d", path, index-1)
		}
		if info, err := os.Lstat(source); err == nil {
			if !info.Mode().IsRegular() || info.Size() > baijiahaoFirstRejectionMaxBytes {
				return errors.New("Baijiahao diagnostic backup is not a bounded regular file")
			}
			if err := os.Chmod(source, 0o600); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(source, destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
