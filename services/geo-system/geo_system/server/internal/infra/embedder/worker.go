//go:build cgo

// worker.go 在子进程模式下实际跑 fastembed,主进程通过 stdin/stdout JSON 通信。
//
// 启动方式:`geo-server --embed-worker --model-dir=... --runtime=... [--max-length=512]`
// 协议:
//
//	stdin  <- { "id": <int>, "texts": ["...","..."] }\n  (newline-delimited JSON)
//	stdout -> { "id": <int>, "embeddings": [[...],[...]] }\n
//	         { "id": <int>, "error": "..." }\n
//	stderr 接 zap log,不参与协议
//
// 子进程崩了主进程不受影响(那才是这整套隔离的全部价值)。主进程检测到 worker
// 退出后会重启它,期间排队的请求 fail-fast,调用方按重试逻辑处理。
//
// 安全性:子进程不接受任何路径写入,只从 stdin 读 texts 算向量。即使 fastembed
// 触发底层 panic 也只挂掉子进程。
package embedder

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"go.uber.org/zap"
)

// WorkerRequest / WorkerResponse 定义在 worker_types.go(无 build tag),
// 让 subprocess backend 在 non-cgo 构建下也能引用类型。

// RunWorkerIfFlagged 在 main.go 入口尽早调:若 os.Args 包含 --embed-worker,
// 进入子进程模式不返回(直接 os.Exit)。否则原样返回让主流程继续。
//
// 抽成一个函数是为了让 cmd/geo-server/main.go 主入口只需一行集成。
//
// 设计要点:
//   - 先用 os.Args 字符串匹配判断是否 worker 模式,不依赖 FlagSet。
//     原因:FlagSet.Parse 遇到未知 flag 会停止解析,而主进程命令行可能含
//     `--config` 等 worker 不认识的 flag;若用 FlagSet 检测 --embed-worker,
//     当 --config 在 --embed-worker 前面就会被卡住,行为脆弱。
//   - 确认是 worker 模式后,只解析 worker 关心的 flag(model-dir / runtime / max-length)。
//     主进程拉起 worker 时只传这几个,不会传 --config,所以 FlagSet 一定能解析全。
func RunWorkerIfFlagged(log *zap.Logger) {
	isWorker := false
	for _, arg := range os.Args[1:] {
		if arg == "--embed-worker" || arg == "-embed-worker" {
			isWorker = true
			break
		}
		// 也支持 --embed-worker=true / --embed-worker=false 形式
		if strings.HasPrefix(arg, "--embed-worker=") || strings.HasPrefix(arg, "-embed-worker=") {
			eq := strings.SplitN(arg, "=", 2)
			if len(eq) == 2 && (eq[1] == "true" || eq[1] == "1") {
				isWorker = true
			}
			break
		}
	}
	if !isWorker {
		return
	}

	fs := flag.NewFlagSet("embed-worker", flag.ContinueOnError)
	fs.Bool("embed-worker", false, "internal: worker mode marker (consumed by os.Args scan above)")
	modelDir := fs.String("model-dir", "", "model dir (worker only)")
	runtimePath := fs.String("runtime", "", "onnxruntime so/dll path (worker only)")
	maxLen := fs.Int("max-length", 512, "tokenizer max length (worker only)")
	fs.SetOutput(io.Discard)
	if err := fs.Parse(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "embed-worker: parse args: %v\n", err)
		os.Exit(2)
	}

	if *modelDir == "" || *runtimePath == "" {
		fmt.Fprintln(os.Stderr, "embed-worker: --model-dir and --runtime required")
		os.Exit(2)
	}

	be, err := newFastEmbedBackend(BackendOptions{
		ModelDir:        *modelDir,
		OnnxRuntimePath: *runtimePath,
		MaxLength:       *maxLen,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "embed-worker: init backend: %v\n", err)
		os.Exit(3)
	}
	defer be.Close()

	log.Info("embed-worker: ready",
		zap.String("model_dir", *modelDir),
		zap.String("runtime", *runtimePath),
		zap.Int("max_length", *maxLen))

	// 主循环:逐行读 stdin、写 stdout。bufio scanner 默认 token 大小 64KB,
	// 大文档单条 chunk 也不会超(已截断到 maxLen*1.5 字符);保险起见调大到 4MB。
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req WorkerRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(WorkerResponse{ID: 0, Error: fmt.Sprintf("decode request: %v", err)})
			continue
		}
		vecs, err := be.Embed(context.Background(), req.Texts)
		if err != nil {
			_ = enc.Encode(WorkerResponse{ID: req.ID, Error: err.Error()})
			continue
		}
		_ = enc.Encode(WorkerResponse{ID: req.ID, Embeddings: vecs})
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		log.Warn("embed-worker: stdin scan error", zap.Error(err))
	}
	os.Exit(0)
}
