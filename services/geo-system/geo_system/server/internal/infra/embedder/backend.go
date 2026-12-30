// Package embedder 提供"内置 embedding 小模型"能力。
//
// 产品定位:让租户开箱即用,不需要配 OpenAI 兼容 provider 即可有真正的语义向量检索。
// 跟 infra/browser(chromium 自动安装)完全同构:
//
//   - 状态机:idle → probing → downloading → ready / failed
//   - 智能镜像:国内 npmmirror/ModelScope ↔ 国外 GitHub/GCS,网络探测后选源
//   - 失败不阻塞 server 启动;后台异步 Resolve,首个 embed 请求触发时也会重试
//   - 强制重试:admin "立即安装" 按钮调 Reinstall
//   - 依赖检测:Linux 上 ldd onnxruntime so / Windows 上检查 VC++ 运行库
//
// 模型选用 BAAI/bge-small-zh-v1.5(中文优化、384 维、~100MB),依赖 onnxruntime
// 运行时(~6MB Linux / ~10MB Windows)。所有资产首启动按平台从镜像下载到
// storage/embed/(runtime/ + models/),无需运维干预。
//
// 真正的推理后端由 Backend 接口抽象,目前提供 fastembed-go 实现;后续可平替
// hugot / ollama / 自实现 onnxruntime_go 而不影响调用方代码。
package embedder

import "context"

// Backend 实际推理后端的最小接口。
//
// 由 Installer 在资产就绪后通过 NewBackend 构造,持有 onnxruntime session +
// tokenizer。线程安全:fastembed-go 内部用单 goroutine session,我们外层串行化即可。
//
// Embed:
//   - 输入 N 段文本 → 输出 N×Dim 向量
//   - 长度超过 model.MaxLength 应当被截断而不是报错(fastembed 默认行为)
//   - 失败必须返回 error,调用方决定是否 fallback 到 LLM provider
type Backend interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Dim() int
	ModelID() string
	Close() error
}

// NewBackend 由具体实现注册到这里(目前是 fastembed.go 的 newFastEmbedBackend)。
// 没有任何后端编译进二进制时为 nil — 此时 Installer.Resolve 会标记 state=failed
// 并提示 "未编译进 embedding 后端"。
var NewBackend func(opts BackendOptions) (Backend, error)

// BackendOptions Backend 构造时需要的资产路径。
//
// 由 Installer 在 onnxruntime + model 资产都下载完成后填充。
type BackendOptions struct {
	// ModelDir 模型权重目录,内含 model.onnx / tokenizer.json / config.json 等
	// (fastembed-go 期望的目录结构,通常是 <CacheDir>/<ModelName>/)
	ModelDir string

	// OnnxRuntimePath onnxruntime 共享库绝对路径
	// Linux: libonnxruntime.so / Windows: onnxruntime.dll
	OnnxRuntimePath string

	// MaxLength tokenizer 最大序列长度(超出截断),默认 512
	MaxLength int
}
