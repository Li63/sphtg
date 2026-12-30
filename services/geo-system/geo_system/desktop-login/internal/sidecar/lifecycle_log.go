package sidecar

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
)

const (
	lifecycleLogName     = "desktop-login.log"
	lifecycleLogMaxBytes = int64(2 << 20)
	lifecycleLogBackups  = 3
	eventSidecarStart    = "sidecar_start"
	eventSidecarRPC      = "sidecar_rpc"
	eventSidecarStatus   = "sidecar_status_result"
	eventSidecarConfirm  = "sidecar_confirm_result"
	eventSidecarCollect  = "sidecar_collect_result"
	eventSidecarClose    = "sidecar_close_session"
	eventSidecarExit     = "sidecar_exit"
)

// NewLifecycleLogger creates the desktop sidecar lifecycle logger. Its handler
// accepts only the fixed lifecycle events and fields declared below, so browser
// stderr, URLs, session identifiers and credentials cannot reach the file even
// if a future caller accidentally attaches them.
func NewLifecycleLogger() *slog.Logger {
	directory, err := lifecycleLogDirectory()
	if err != nil {
		return slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	writer, err := newRotatingLogWriter(
		directory, lifecycleLogName, lifecycleLogMaxBytes, lifecycleLogBackups,
	)
	if err != nil {
		return slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	jsonHandler := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(&lifecycleHandler{next: jsonHandler})
}

func lifecycleLogDirectory() (string, error) {
	base := ""
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if base == "" {
		var err error
		base, err = os.UserCacheDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "GeoSystem", "DesktopLogin", "logs"), nil
}

type lifecycleHandler struct {
	next slog.Handler
}

func (h *lifecycleHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo && h.next.Enabled(ctx, level)
}

func (h *lifecycleHandler) Handle(ctx context.Context, record slog.Record) error {
	if !knownLifecycleEvent(record.Message) {
		return nil
	}
	filtered := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(attribute slog.Attr) bool {
		if safe, ok := safeLifecycleAttribute(record.Message, attribute); ok {
			filtered.AddAttrs(safe)
		}
		return true
	})
	return h.next.Handle(ctx, filtered)
}

func (h *lifecycleHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *lifecycleHandler) WithGroup(string) slog.Handler      { return h }

func knownLifecycleEvent(event string) bool {
	switch event {
	case eventSidecarStart, eventSidecarRPC, eventSidecarStatus, eventSidecarConfirm,
		eventSidecarCollect, eventSidecarClose, eventSidecarExit:
		return true
	default:
		return false
	}
}

func safeLifecycleAttribute(event string, attribute slog.Attr) (slog.Attr, bool) {
	value := attribute.Value.Resolve()
	switch event {
	case eventSidecarStart:
		if attribute.Key == "pid" && value.Kind() == slog.KindInt64 {
			return slog.Int64("pid", value.Int64()), true
		}
	case eventSidecarRPC:
		if attribute.Key == "method" && value.Kind() == slog.KindString {
			return slog.String("method", safeRPCMethod(value.String())), true
		}
	case eventSidecarStatus, eventSidecarConfirm:
		switch attribute.Key {
		case "logged_in", "manual_confirm", "page_ready":
			if value.Kind() == slog.KindBool {
				return slog.Bool(attribute.Key, value.Bool()), true
			}
		}
	case eventSidecarCollect:
		switch attribute.Key {
		case "complete":
			if value.Kind() == slog.KindBool {
				return slog.Bool("complete", value.Bool()), true
			}
		case "missing_count":
			if value.Kind() == slog.KindInt64 {
				return slog.Int64("missing_count", value.Int64()), true
			}
		}
	case eventSidecarExit:
		switch attribute.Key {
		case "exit_code":
			if value.Kind() == slog.KindInt64 {
				return slog.Int64("exit_code", value.Int64()), true
			}
		case "expected":
			if value.Kind() == slog.KindBool {
				return slog.Bool("expected", value.Bool()), true
			}
		}
	}
	return slog.Attr{}, false
}

type rotatingLogWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	backups  int
	file     *os.File
	size     int64
}

func newRotatingLogWriter(directory, name string, maxBytes int64, backups int) (*rotatingLogWriter, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	writer := &rotatingLogWriter{
		path:     filepath.Join(directory, name),
		maxBytes: maxBytes,
		backups:  backups,
	}
	if err := writer.open(); err != nil {
		return nil, err
	}
	return writer, nil
}

func (w *rotatingLogWriter) Write(payload []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if w.maxBytes > 0 && w.size > 0 && w.size+int64(len(payload)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	written, err := w.file.Write(payload)
	w.size += int64(written)
	return written, err
}

func (w *rotatingLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *rotatingLogWriter) open() error {
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	w.file = file
	w.size = info.Size()
	return nil
}

func (w *rotatingLogWriter) rotate() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}
	if w.backups <= 0 {
		if err := os.Truncate(w.path, 0); err != nil && !os.IsNotExist(err) {
			return err
		}
		return w.open()
	}
	for index := w.backups; index >= 1; index-- {
		destination := w.path + "." + strconv.Itoa(index)
		_ = os.Remove(destination)
		source := w.path
		if index > 1 {
			source = w.path + "." + strconv.Itoa(index-1)
		}
		if err := os.Rename(source, destination); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return w.open()
}
