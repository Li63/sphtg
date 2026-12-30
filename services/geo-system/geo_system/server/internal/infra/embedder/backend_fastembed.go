//go:build cgo

// backend_fastembed.go fastembed-go 真后端实现。
//
// **必须 CGO_ENABLED=1 编译**(go 默认值;Windows 无 gcc 时通常是 0)。
// 原因:依赖链 fastembed-go → sugarme/tokenizer + yalue/onnxruntime_go,
// 后者用 cgo 包装 onnxruntime 的 C API(虽然运行时还是 dlopen 走 .so/.dll,
// 但 build 时仍需要 C 编译器编译几个 stub .c/.h)。
//
// Linux 服务器部署:`dnf install gcc` 或 `apt install gcc` 即可。
// Windows 本地开发要么装 mingw-w64,要么 CGO_ENABLED=0 编译 + 用 backend_stub.go
// 走"未编译进 backend"提示(不影响 admin 端调试其它功能)。
//
// init() 把 NewBackend 注册成本文件的 newFastEmbedBackend,
// Installer 资产就绪后(模型 + onnxruntime 都已下载)就会用它构造 Backend。
//
// fastembed 期望:
//   - opts.CacheDir/<ModelName>/ 目录存在(我们 Installer 已经按这个结构解压模型)
//   - ONNX_PATH 环境变量指向 onnxruntime so/dll(我们传 OnnxRuntimePath)
//
// 上游:github.com/anush008/fastembed-go v1.0.0 (cgo wrapper)
package embedder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	fastembed "github.com/anush008/fastembed-go"
)

func init() {
	NewBackend = newFastEmbedBackend
}

// fastEmbedBackend 包装 fastembed.FlagEmbedding,加 mutex 串行化 Embed 调用。
//
// 原因:fastembed 内部用单 onnxruntime session,并发 Embed 会种族条件;
// 而我们的调用频率(每 query 一次)完全不需要并发,加锁更安全。
type fastEmbedBackend struct {
	model    *fastembed.FlagEmbedding
	mu       sync.Mutex
	modelID  string
	dim      int
	maxChars int // 入 fastembed 之前 sanitize 时的字符上限
}

func newFastEmbedBackend(opts BackendOptions) (Backend, error) {
	if opts.ModelDir == "" {
		return nil, errors.New("model dir required")
	}
	if opts.OnnxRuntimePath == "" {
		return nil, errors.New("onnxruntime path required")
	}
	// fastembed 通过 ONNX_PATH 找 onnxruntime;它在 NewFlagEmbedding 内部
	// 调 ort.SetSharedLibraryPath。这里在 init 之前先 set,确保第一次调用就生效。
	if err := os.Setenv("ONNX_PATH", opts.OnnxRuntimePath); err != nil {
		return nil, fmt.Errorf("set ONNX_PATH: %w", err)
	}

	// fastembed 期望 cacheDir 下能找到 <ModelName>/ 子目录;我们 Installer
	// 解压的结构刚好是 storage/embed/models/<ModelName>/...,所以传 models/ 就行。
	cacheDir := filepath.Dir(opts.ModelDir)
	maxLen := opts.MaxLength
	if maxLen <= 0 {
		maxLen = 512
	}
	showProgress := false
	model, err := fastembed.NewFlagEmbedding(&fastembed.InitOptions{
		Model:                fastembed.EmbeddingModel(ModelName),
		CacheDir:             cacheDir,
		MaxLength:            maxLen,
		ShowDownloadProgress: &showProgress,
	})
	if err != nil {
		return nil, fmt.Errorf("init fastembed: %w", err)
	}
	// maxChars = maxLen * 1.5,给中文 1 字 ≈ 1 token + 英文 BPE 略低留余量。
	// 让输入提前在我们这层截断,fastembed 的 tokenizer truncation 路径碰到 bug 的概率才会降下来。
	return &fastEmbedBackend{
		model:    model,
		modelID:  ModelName,
		dim:      ModelDim,
		maxChars: maxLen * 3 / 2,
	}, nil
}

// isZeroWidthOrBOM 列出常见的零宽 / BOM / 双向控制字符。
//
// 注:常量必须用数字而不是 rune 字面量。Go 解析器禁止源码里出现 U+FEFF / U+200B 等
// 字符,会直接报 "illegal byte order mark"(本文件之前踩过这个坑)。
func isZeroWidthOrBOM(r rune) bool {
	switch r {
	case 0x200B, // ZERO WIDTH SPACE
		0x200C, // ZWNJ
		0x200D, // ZWJ
		0x200E, // LRM
		0x200F, // RLM
		0x2060, // WORD JOINER
		0xFEFF: // BOM / ZWNBSP
		return true
	}
	return false
}

// sanitize 把 raw text 转成"对 sugarme/tokenizer 友好"的形式。
//
// 处理:
//   - 去 BOM / 零宽字符: BertNormalizer 后变空触发上游 nil-Encoding bug
//   - 去控制字符(0x00-0x1F 除 \n \t)
//   - 替换不合法 UTF-8 序列为空格(避免 tokenizer 内部 panic)
//   - 截断到 maxChars(默认 maxLen × 1.5),让输入提前在我们这层截短,
//     不进 fastembed 内部 truncation 路径(那条路径正是触发 nil Encoding 的元凶之一)
//   - trim 后为空 → 返回 ("·", true),调用方据此把该位置向量清零
func (b *fastEmbedBackend) sanitize(in string) (out string, zero bool) {
	if strings.TrimSpace(in) == "" {
		return "·", true
	}
	var sb strings.Builder
	sb.Grow(len(in))
	for _, r := range in {
		if r == utf8.RuneError {
			sb.WriteByte(' ')
			continue
		}
		if isZeroWidthOrBOM(r) {
			continue
		}
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			continue
		}
		sb.WriteRune(r)
	}
	s := strings.TrimSpace(sb.String())
	if s == "" {
		return "·", true
	}
	if b.maxChars > 0 {
		// 按 rune 截而非 byte,避免切断多字节字符
		runes := []rune(s)
		if len(runes) > b.maxChars {
			s = string(runes[:b.maxChars])
		}
	}
	return s, false
}

// Embed 串行化调用 fastembed.Embed,并对每条 text 做激进 sanitize。
//
// 单条调用模式:每条 text 单独喂给 fastembed.Embed([1]string, batchSize=1)。
// 原因:fastembed 内部对 inputs 做 EncodeBatch 并发分片,sugarme/tokenizer v0.2.3
// 在 EncodeBatch.func1 子 goroutine 里 PostProcess 拿到 nil 时直接 panic,
// 整个进程退。单条调用让 fastembed 内部不并发分片,可以最大程度减少 race;
// 同时如果某条触发底层 panic(我们抓不到),至少之前的条目已经成功写盘,
// 重试时只挂在剩余那条。
//
// 性能影响:bge-small-zh CPU 单条 embed 几 ms 到几十 ms;单条调用比 batch
// 慢 10~20%(模型推理本身可以 batch),但换来稳定性绝对值得。
func (b *fastEmbedBackend) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	safe := make([]string, len(texts))
	zeroIdx := make([]bool, len(texts))
	for i, t := range texts {
		safe[i], zeroIdx[i] = b.sanitize(t)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([][]float32, len(safe))
	for i, t := range safe {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vecs, err := b.model.Embed([]string{t}, 1)
		if err != nil {
			return nil, fmt.Errorf("fastembed embed (i=%d): %w", i, err)
		}
		if len(vecs) == 0 {
			return nil, fmt.Errorf("fastembed embed (i=%d): empty result", i)
		}
		out[i] = vecs[0]
		if zeroIdx[i] {
			for j := range out[i] {
				out[i][j] = 0
			}
		}
	}
	return out, nil
}

func (b *fastEmbedBackend) Dim() int        { return b.dim }
func (b *fastEmbedBackend) ModelID() string { return b.modelID }

func (b *fastEmbedBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.model == nil {
		return nil
	}
	err := b.model.Destroy()
	b.model = nil
	return err
}
