// assets.go 定义 embedder 需要下载的"资产"(模型权重 + onnxruntime 共享库)
// 以及它们在不同平台 / 网络环境下的镜像 URL。
//
// 设计思路:
//   - 每个 asset 是一个 (Name, Filename, Sources[]) 三元组
//   - Sources 按"探测得分"排序,优先用响应最快的;每个 source 单独超时
//   - 镜像 URL 都是 https 直链,不依赖任何 GitHub API / HuggingFace API
//   - 运维可通过 env 覆盖单个 source URL,见 sourceFromEnv
//
// 模型选用 BAAI/bge-small-zh-v1.5(fastembed 名 "fast-bge-small-zh-v1.5"):
//   - 中文场景质量明显好于纯英文模型
//   - 384 维与多数本地 hash trick / OpenAI text-embedding-3-small(也用 384)一致
//   - 体积 ~100MB(tar.gz),内含 model.onnx + tokenizer.json + config 等
//
// onnxruntime 版本固定 1.20.0(2026 年最新稳定 LTS 之一),GitHub release 直链可达。
package embedder

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// ModelName 当前选用的 fastembed 模型 ID。
// 改这里同时会:
//   - 改下载的 tar.gz 文件名
//   - 改 BackendOptions.ModelDir(fastembed 用同名子目录)
const ModelName = "fast-bge-small-zh-v1.5"

// ModelDim 模型输出维度。
// 改 ModelName 必须同步改这个,且要触发"重置所有租户向量库"(chromem collection
// 维度锁死,见 knowledge.assertVectorDim)。
const ModelDim = 384

// OnnxRuntimeVersion onnxruntime 版本号,镜像 URL 模板用到。
const OnnxRuntimeVersion = "1.20.0"

// Asset 待下载的一个资产。
type Asset struct {
	// ID 内部标识,如 "model" / "runtime"
	ID string
	// DisplayName UI 展示,如 "bge-small-zh 模型权重"
	DisplayName string
	// Filename 下载后的文件名(临时,解压前)
	Filename string
	// Sources 候选下载源(按建议顺序),实际下载会选可达的第一个
	Sources []Source
	// IsArchive 是否需要解压(tar.gz / tgz / zip)
	IsArchive bool
}

// Source 一个下载源。
type Source struct {
	// Label 展示名,如 "国外 GCS 官方源" / "国内阿里 OSS 镜像"
	Label string
	// URL 实际下载 URL,模板已替换变量
	URL string
	// Region "global" / "cn",用于探测时按地区偏好排序
	Region string
	// Headers 下载该源时附带的 HTTP 头(可空)。如节点从中心拉模型需带 X-Node-License 鉴权。
	Headers map[string]string
}

// ModelAsset 模型权重资产(tar.gz 解压后是 <cacheDir>/<ModelName>/ 目录)。
//
// 默认下载源:Qdrant 官方放在 GCS 的 tar.gz(海外可用,国内通常被 reset/超时)。
//
// 国内 server 必须在 admin "内置 Embedding 模型"卡片填"自定义模型 URL",
// 持久化到 system_settings.embedder.model_url。运维操作:
//  1. 从可访问 GCS 的网络下载 fast-bge-small-zh-v1.5.tar.gz
//  2. 上传到自家 OSS / 内网镜像
//  3. 在 admin UI 填完整 URL → 立即生效
//
// 不强制走 ModelScope / HF 镜像,因为它们提供的是 HF 原始格式,跟 fastembed
// 期望的 ONNX 打包结构不一样,直接换会装不上。
func ModelAsset() Asset {
	a := Asset{
		ID:          "model",
		DisplayName: "bge-small-zh 模型权重",
		Filename:    ModelName + ".tar.gz",
		IsArchive:   true,
		Sources: []Source{
			{
				Label:  "Qdrant 官方源(GCS)",
				URL:    fmt.Sprintf("https://storage.googleapis.com/qdrant-fastembed/%s.tar.gz", ModelName),
				Region: "global",
			},
		},
	}
	// 源优先级(后 prepend 的更靠前):官方 GCS → 中心源(node 模式)→ admin 自定义 URL。
	// 即 admin 显式配的镜像最高优先,其次从中心拉,最后才是常超时的官方 GCS。
	if center := nodeCenterSource("model"); center != nil {
		a.Sources = append([]Source{*center}, a.Sources...)
	}
	if custom := customSourceFromHook("model_url", "GEO_EMBED_MODEL_URL"); custom != nil {
		a.Sources = append([]Source{*custom}, a.Sources...)
	}
	return a
}

// ── 节点从中心拉取下载源(node 模式) ──────────────────────────────────────────

// nodeCenterSourceProvider 由 app 启动期在 node 模式注入:按 assetID("model")返回一个指向
// 中心 /api/v1/node/embedder/* 的下载源(URL + X-Node-License 头)。中心模式不注入(provider 为 nil)。
var nodeCenterSourceProvider func(assetID string) *Source

// SetNodeCenterSourceProvider 注入节点中心源提供器(线程安全:仅 app 启动期调一次)。
func SetNodeCenterSourceProvider(f func(assetID string) *Source) { nodeCenterSourceProvider = f }

// nodeCenterSource 取某资产的中心下载源;未注入或该资产无中心源时返回 nil。
func nodeCenterSource(assetID string) *Source {
	if nodeCenterSourceProvider == nil {
		return nil
	}
	return nodeCenterSourceProvider(assetID)
}

// DefaultGHProxyHost 默认 GitHub 加速器 host。
//
// 历史上用过 https://ghproxy.com,2025 起该域名 DNS 解析到死 IP / 已停服,
// 现切换到 https://cdn.gh-proxy.org(gh-proxy 项目官方 CDN 域名)。
// 运维要换成内网镜像 / 其它 ghproxy fork,**在 admin 端的"内置 Embedding 模型"
// 卡片直接改**(持久化到 system_settings 表的 embedder.gh_proxy_host),改完即时生效,
// 不需要重启 server。
const DefaultGHProxyHost = "https://cdn.gh-proxy.org"

// ghProxyHostProvider 由 app 启动期注入,返回 system_settings 里当前配置的 host。
// 未注入或返回空时,GHProxyHost 退回 DefaultGHProxyHost。
var ghProxyHostProvider func() string

// SetGHProxyHostProvider 注入 host 提供器(线程安全:仅 app 启动期调一次)。
//
// 典型用法(app.go):
//
//	embedder.SetGHProxyHostProvider(func() string {
//	    return settingsSvc.String(systemsettings.CatEmbedder, systemsettings.KeyEmbedderGHProxyHost)
//	})
func SetGHProxyHostProvider(f func() string) { ghProxyHostProvider = f }

// GHProxyHost 当前生效的 GitHub 加速器 host。
//
// 拼接规则:`<host>/<原始 github raw URL>`,与主流 ghproxy fork 兼容。
// provider 未注入 / 返回空 / 非 http(s) 前缀 → 退回 DefaultGHProxyHost。
//
// 每次调用都重新走 provider — 改完 system_settings 后下一个下载请求就用新 host。
func GHProxyHost() string {
	if ghProxyHostProvider == nil {
		return DefaultGHProxyHost
	}
	v := strings.TrimRight(strings.TrimSpace(ghProxyHostProvider()), "/")
	if v == "" {
		return DefaultGHProxyHost
	}
	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		return DefaultGHProxyHost
	}
	return v
}

// OnnxRuntimeAsset onnxruntime 共享库资产。
//
// 按平台拉不同的 release 文件:
//   - linux/amd64:   onnxruntime-linux-x64-${V}.tgz       ↓ 解 → lib/libonnxruntime.so
//   - linux/arm64:   onnxruntime-linux-aarch64-${V}.tgz
//   - windows/amd64: onnxruntime-win-x64-${V}.zip         ↓ 解 → lib/onnxruntime.dll
//   - darwin/amd64:  onnxruntime-osx-x86_64-${V}.tgz
//   - darwin/arm64:  onnxruntime-osx-arm64-${V}.tgz
//
// 镜像顺序:
//  1. 运维自定义直链(env GEO_ONNXRUNTIME_URL,如自家 OSS)
//  2. GitHub 加速器(env GEO_GH_PROXY_HOST,默认 https://cdn.gh-proxy.org)
//  3. GitHub 官方 release(国外服务器可用,国内多数 timeout)
//
// 国内服务器把 (2) 放 (3) 前面;海外服务器 (3) 通常最快,(2) 也兜底。
// installer.go 的 downloadWithSourcePick 会再按 TCP 可达性二次排序,
// 优先用 2s 内能握手的源。
func OnnxRuntimeAsset() Asset {
	fname, exists := runtimeArchiveName()
	if !exists {
		return Asset{
			ID:          "runtime",
			DisplayName: fmt.Sprintf("onnxruntime(%s/%s 暂不支持自动下载)", runtime.GOOS, runtime.GOARCH),
		}
	}
	rawURL := fmt.Sprintf("https://github.com/microsoft/onnxruntime/releases/download/v%s/%s", OnnxRuntimeVersion, fname)
	proxyHost := GHProxyHost()
	a := Asset{
		ID:          "runtime",
		DisplayName: fmt.Sprintf("onnxruntime %s", OnnxRuntimeVersion),
		Filename:    fname,
		IsArchive:   true,
		Sources: []Source{
			{
				Label:  fmt.Sprintf("GitHub 加速器 (%s)", trimProto(proxyHost)),
				URL:    proxyHost + "/" + rawURL,
				Region: "cn",
			},
			{
				Label:  "GitHub 官方 release",
				URL:    rawURL,
				Region: "global",
			},
		},
	}
	if custom := customSourceFromHook("onnxruntime_url", "GEO_ONNXRUNTIME_URL"); custom != nil {
		a.Sources = append([]Source{*custom}, a.Sources...)
	}
	return a
}

// trimProto 把 https:// / http:// 去掉,给 Label 用,避免 UI 上太长。
func trimProto(u string) string {
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	return u
}

// runtimeArchiveName 按当前平台返回 onnxruntime release 的归档文件名 + 是否被支持。
func runtimeArchiveName() (string, bool) {
	v := OnnxRuntimeVersion
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return fmt.Sprintf("onnxruntime-linux-x64-%s.tgz", v), true
	case "linux/arm64":
		return fmt.Sprintf("onnxruntime-linux-aarch64-%s.tgz", v), true
	case "windows/amd64":
		return fmt.Sprintf("onnxruntime-win-x64-%s.zip", v), true
	case "darwin/amd64":
		return fmt.Sprintf("onnxruntime-osx-x86_64-%s.tgz", v), true
	case "darwin/arm64":
		return fmt.Sprintf("onnxruntime-osx-arm64-%s.tgz", v), true
	}
	return "", false
}

// runtimeBinaryCandidates 返回归档内可能命中的共享库文件名,按优先级排列。
//
// 官方 onnxruntime release 归档结构:
//
//	onnxruntime-<plat>-<ver>/
//	  ├── include/
//	  ├── lib/
//	  │   ├── libonnxruntime.so.<ver>   (Linux 真文件)
//	  │   ├── libonnxruntime.so         (软链 → 上面)
//	  │   ├── libonnxruntime.<ver>.dylib(macOS 真文件)
//	  │   ├── libonnxruntime.dylib      (macOS 软链)
//	  │   ├── onnxruntime.dll           (Windows 真文件,无软链)
//	  └── ...
//
// 我们的 extractTarGzFile 只识别 tar.TypeReg 普通文件,跳过 tar.TypeSymlink 软链。
// 所以 Linux/macOS 上必须先匹配带版本号的真文件;Windows 直接用 dll。
// 抽到后改名落到 runtimeBinaryOutputName(),给上层 ort.SetSharedLibraryPath。
func runtimeBinaryCandidates() []string {
	v := OnnxRuntimeVersion
	switch runtime.GOOS {
	case "windows":
		return []string{"onnxruntime.dll"}
	case "darwin":
		return []string{"libonnxruntime." + v + ".dylib", "libonnxruntime.dylib"}
	}
	// linux
	return []string{"libonnxruntime.so." + v, "libonnxruntime.so"}
}

// runtimeBinaryOutputName 返回安装到 storage/embed/runtime/ 后的文件名(给 fastembed 用)。
//
// fastembed-go 调 ort.SetSharedLibraryPath 时接受任意文件名,我们统一改名为
// 不带版本号的标准名,方便日志/UI 展示。
func runtimeBinaryOutputName() string {
	switch runtime.GOOS {
	case "windows":
		return "onnxruntime.dll"
	case "darwin":
		return "libonnxruntime.dylib"
	}
	return "libonnxruntime.so"
}

// customURLProvider 由 app 启动期注入,根据 settings key 返回 admin 在 UI 填的 URL。
// 未注入 / 返回空 → 回退到 env 兜底。
var customURLProvider func(settingsKey string) string

// SetCustomURLProvider 注入自定义 URL 提供器。
//
// 典型用法(app.go):
//
//	embedder.SetCustomURLProvider(func(key string) string {
//	    return settingsSvc.String(systemsettings.CatEmbedder, key)
//	})
func SetCustomURLProvider(f func(string) string) { customURLProvider = f }

// customSourceFromHook 先查 admin UI 配置(system_settings),再查 env(向后兼容)。
// 都没有返回 nil。Label 反映来源,UI 上能直接看出是哪条配置生效。
func customSourceFromHook(settingsKey, envName string) *Source {
	// 1. admin UI 配置(system_settings)
	if customURLProvider != nil {
		if v := normalizeURL(customURLProvider(settingsKey)); v != "" {
			return &Source{Label: "自定义 URL(admin 配置)", URL: v, Region: "custom"}
		}
	}
	// 2. env 兜底(给运维不想登 admin 的场景)
	if v := normalizeURL(os.Getenv(envName)); v != "" {
		return &Source{Label: fmt.Sprintf("自定义 URL(env %s)", envName), URL: v, Region: "custom"}
	}
	return nil
}

// IsModelURLConfigured 判断模型是否有"可用的非官方下载源":admin 自定义 URL(UI 或 env),
// 或 node 模式下的中心源。
//
// 国内服务器访问 Qdrant GCS 默认源几乎一定失败,所以 installer 启动期会先看
// 这个值:都没有 → 跳过模型下载,标 state=needs_config,避免反复刷 WARN 报错。
// 有任一可用源 → 正常走下载流程(node 默认即可从中心拉,无需 admin 手填 URL)。
func IsModelURLConfigured() bool {
	return customSourceFromHook("model_url", "GEO_EMBED_MODEL_URL") != nil || nodeCenterSource("model") != nil
}

// normalizeURL 校验 + 清空。非 http(s) 视为空,防 admin 误填 "cdn.gh-proxy.org" 这种不带协议的。
func normalizeURL(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		return ""
	}
	return v
}
