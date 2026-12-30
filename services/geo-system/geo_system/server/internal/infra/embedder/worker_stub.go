//go:build !cgo

// worker_stub.go non-cgo 构建下的 RunWorkerIfFlagged 占位实现。
//
// 没有 fastembed 可调,worker 启动不起来。
//
// 关键:若命令行带了 --embed-worker 标志,**必须 os.Exit 而不是 return**——
// 否则子进程会沿着 main() 继续跑,变成"另一个 server 实例",绑同一端口冲突。
// 这种场景只会在"non-cgo 构建 + GEO_EMBED_BACKEND=subprocess"组合错误下发生,
// 但拒绝它能避免最难定位的次生故障。
//
// 真实部署需要 CGO_ENABLED=1 + gcc(Linux 装 gcc 即可),subprocess 模式才会生效。
package embedder

import (
	"fmt"
	"os"
	"strings"

	"go.uber.org/zap"
)

// RunWorkerIfFlagged stub:CGO 未启用 worker 模式不可用。
// 命令行带 --embed-worker 时直接 os.Exit 防止子进程跑成第二个 server。
func RunWorkerIfFlagged(_ *zap.Logger) {
	for _, arg := range os.Args[1:] {
		if arg == "--embed-worker" || arg == "-embed-worker" ||
			strings.HasPrefix(arg, "--embed-worker=") ||
			strings.HasPrefix(arg, "-embed-worker=") {
			fmt.Fprintln(os.Stderr,
				"embed-worker: this binary was built without CGO; subprocess worker mode requires CGO_ENABLED=1")
			os.Exit(2)
		}
	}
}
