package sidecar

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRPCErrorExposesSanitizedCodeAndSessionLoss(t *testing.T) {
	for _, code := range []string{
		errorCodeNotFound,
		errorCodeSidecarStopped,
		errorCodeSidecarClosed,
	} {
		item := &protocolError{Code: -32000, Message: "password=hunter2"}
		item.Data.Code = code
		err := errorFromProtocol(item)

		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("code %q did not return RPCError: %T", code, err)
		}
		if rpcErr.Code != code {
			t.Fatalf("code=%q, want %q", rpcErr.Code, code)
		}
		if !IsSessionLost(fmt.Errorf("wrapped: %w", err)) {
			t.Fatalf("code %q was not recognized as session loss", code)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), code) {
			t.Fatalf("error was not localized/redacted: %q", err)
		}
	}
}

func TestRPCErrorKeepsSanitizedNonLifecycleMessage(t *testing.T) {
	item := &protocolError{Code: -32000, Message: "invalid password=hunter2"}
	item.Data.Code = "invalid_state"
	err := errorFromProtocol(item)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_state" {
		t.Fatalf("unexpected error: %#v", err)
	}
	if IsSessionLost(err) {
		t.Fatal("ordinary RPC error treated as session loss")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("secret leaked in error: %q", err)
	}
}

func TestIsSessionLostFindsLifecycleErrorAnywhereInJoin(t *testing.T) {
	err := errors.Join(
		newRPCError("invalid_state", "普通错误"),
		fmt.Errorf("wrapped: %w", newRPCError(errorCodeSidecarStopped, "")),
	)
	if !IsSessionLost(err) {
		t.Fatal("joined lifecycle error was not recognized")
	}
}

func TestProtocolErrorWithoutApplicationCodeHasStableFallback(t *testing.T) {
	err := errorFromProtocol(&protocolError{Code: -32602, Message: "请求无效"})
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "rpc_-32602" {
		t.Fatalf("unexpected fallback error: %#v", err)
	}
}
