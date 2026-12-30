package sidecar

import (
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/desktop-login/internal/redact"
)

const (
	errorCodeNotFound       = "not_found"
	errorCodeSidecarStopped = "sidecar_stopped"
	errorCodeSidecarClosed  = "sidecar_closed"
)

// RPCError is a sanitized error returned by the local browser protocol. Code
// is stable for control flow; Message is safe to display to the desktop user.
type RPCError struct {
	Code    string
	Message string
}

func (e *RPCError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "登录浏览器操作失败"
	}
	return e.Message
}

// IsSessionLost reports whether the local browser process or its in-memory
// session no longer exists. It works through wrapped and joined errors.
func IsSessionLost(err error) bool {
	if err == nil {
		return false
	}
	if rpcErr, ok := err.(*RPCError); ok {
		switch rpcErr.Code {
		case errorCodeNotFound, errorCodeSidecarStopped, errorCodeSidecarClosed:
			return true
		}
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if IsSessionLost(child) {
				return true
			}
		}
		return false
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return IsSessionLost(wrapped.Unwrap())
	}
	return false
}

func newRPCError(code, message string) *RPCError {
	code = redact.String(strings.TrimSpace(code))
	message = redact.String(strings.TrimSpace(message))
	switch code {
	case errorCodeNotFound:
		message = "本地登录会话不存在，请重新发起登录"
	case errorCodeSidecarStopped:
		message = "本地登录浏览器已退出，请重新发起登录"
	case errorCodeSidecarClosed:
		message = "本地登录浏览器已关闭，请重新发起登录"
	default:
		if message == "" {
			message = "登录浏览器操作失败"
		}
	}
	return &RPCError{Code: code, Message: message}
}

func errorFromProtocol(item *protocolError) error {
	if item == nil {
		return nil
	}
	code := item.Data.Code
	if strings.TrimSpace(code) == "" {
		code = fmt.Sprintf("rpc_%d", item.Code)
	}
	return newRPCError(code, item.Message)
}
