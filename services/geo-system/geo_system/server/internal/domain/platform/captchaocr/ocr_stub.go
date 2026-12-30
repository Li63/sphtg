//go:build !cgo

// 非 cgo 构建的占位实现:OCR 不可用,调用方据 ErrNotCompiled 回落人工解码。
// (生产 geo-server 恒 CGO 编译;此 stub 仅让 Windows 无 C 编译器时也能 go build 其它功能。)
package captchaocr

import "errors"

// ErrNotCompiled 表示本二进制未用 CGO 编译,OCR 引擎不可用。
var ErrNotCompiled = errors.New("captchaocr: 未用 CGO 编译,字符验证码 OCR 不可用(回落人工)")

// Engine 占位类型。
type Engine struct{}

// New 非 cgo 构建下恒返回 ErrNotCompiled。
func New(ortLibPath string) (*Engine, error) { return nil, ErrNotCompiled }

// Recognize 非 cgo 构建下恒返回 ErrNotCompiled。
func (e *Engine) Recognize(img []byte) (string, error) { return "", ErrNotCompiled }

// Close 空实现。
func (e *Engine) Close() error { return nil }
