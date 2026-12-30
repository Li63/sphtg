package sidecar

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
)

type failedWriteCloser struct{}

func (failedWriteCloser) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (failedWriteCloser) Close() error              { return nil }

func TestSessionMethodsDoNotStartMissingSidecar(t *testing.T) {
	client := New("definitely-missing-sidecar-"+t.Name(), nil)
	tests := []struct {
		name string
		call func() error
	}{
		{"status", func() error { _, err := client.Status(context.Background(), "session"); return err }},
		{"confirm", func() error { _, err := client.Confirm(context.Background(), "session"); return err }},
		{"collect", func() error { _, err := client.Collect(context.Background(), "session"); return err }},
		{"close", func() error { return client.CloseSession(context.Background(), "session") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.call()
			assertRPCCode(t, err, errorCodeSidecarStopped)
		})
	}

	// Open is the one session operation allowed to launch the executable. A
	// missing executable therefore returns a startup failure, not session loss.
	_, err := client.Open(context.Background(), OpenParams{SessionID: "new"})
	if err == nil || IsSessionLost(err) || !strings.Contains(err.Error(), "启动登录浏览器失败") {
		t.Fatalf("open did not attempt a fresh start: %v", err)
	}
}

func TestCloseSessionLifecycleLogContainsNoSessionIdentifier(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(&lifecycleHandler{next: slog.NewJSONHandler(&output, nil)})
	client := New("ignored", logger)
	secretSession := "session-with-secret-token"

	err := client.CloseSession(context.Background(), secretSession)
	assertRPCCode(t, err, errorCodeSidecarStopped)

	logged := output.String()
	if !strings.Contains(logged, `"msg":"`+eventSidecarClose+`"`) {
		t.Fatalf("close event was not logged: %s", logged)
	}
	if !strings.Contains(logged, `"msg":"`+eventSidecarRPC+`"`) || !strings.Contains(logged, `"method":"close"`) {
		t.Fatalf("close RPC event was not logged: %s", logged)
	}
	if strings.Contains(logged, secretSession) {
		t.Fatalf("session identifier reached lifecycle log: %s", logged)
	}
}

func TestBrokenCommandPipeReturnsLocalizedStoppedError(t *testing.T) {
	client := New("ignored", nil)
	client.cmd = &exec.Cmd{}
	client.stdin = failedWriteCloser{}

	_, err := client.Confirm(context.Background(), "session")
	assertRPCCode(t, err, errorCodeSidecarStopped)
	if !strings.Contains(err.Error(), "已退出") || strings.Contains(err.Error(), "closed pipe") {
		t.Fatalf("pipe error was not localized: %q", err)
	}
	if len(client.pending) != 0 {
		t.Fatalf("failed write left pending calls: %#v", client.pending)
	}
}

func TestWaitMarksPendingCallsAsStopped(t *testing.T) {
	if os.Getenv("GO_SIDECAR_EXIT_HELPER") == "1" {
		os.Exit(0)
	}
	command := exec.Command(os.Args[0], "-test.run=TestWaitMarksPendingCallsAsStopped")
	command.Env = append(os.Environ(), "GO_SIDECAR_EXIT_HELPER=1")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	logger := slog.New(&lifecycleHandler{next: slog.NewJSONHandler(&output, nil)})
	client := New("ignored", logger)
	responseCh := make(chan response, 1)
	client.cmd = command
	client.pending[7] = responseCh
	client.wait(command)

	item := <-responseCh
	assertRPCCode(t, errorFromProtocol(item.Error), errorCodeSidecarStopped)
	if client.cmd != nil || client.stdin != nil {
		t.Fatal("exited process remained available")
	}
	logged := output.String()
	if !strings.Contains(logged, `"msg":"`+eventSidecarExit+`"`) ||
		!strings.Contains(logged, `"exit_code":0`) ||
		!strings.Contains(logged, `"expected":false`) {
		t.Fatalf("unexpected sidecar exit lifecycle event: %s", logged)
	}
}

func TestCloseMarksPendingCallsAsClosed(t *testing.T) {
	client := New("ignored", nil)
	responseCh := make(chan response, 1)
	client.pending[9] = responseCh

	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	item := <-responseCh
	assertRPCCode(t, errorFromProtocol(item.Error), errorCodeSidecarClosed)
	_, err := client.Status(context.Background(), "session")
	assertRPCCode(t, err, errorCodeSidecarClosed)
}

func assertRPCCode(t *testing.T, err error, want string) {
	t.Helper()
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error %v (%T) is not RPCError", err, err)
	}
	if rpcErr.Code != want {
		t.Fatalf("code=%q, want %q", rpcErr.Code, want)
	}
}
