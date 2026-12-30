//go:build !cgo

// backend_stub.go 当 CGO_ENABLED=0 编译时使用的占位 backend。
//
// 触发场景:
//   - Windows 本地开发未装 mingw-w64 时(Go 默认 CGO_ENABLED=0)
//   - 严格无 C 工具链的 CI 环境
//
// 行为:NewBackend 保持 nil,Installer.Resolve 在资产下载完后会标
// state=failed,message="未编译进 embedding 后端"。UI 上 admin 能看到提示,
// 知道这个 binary 没启用真模型(其它功能照常工作)。
//
// 解决:Linux 服务器装 gcc 后用 CGO_ENABLED=1 重新构建(deploy.ps1 已默认开启)。
package embedder

// 故意空。NewBackend 维持为 nil。
