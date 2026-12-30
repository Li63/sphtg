// backend_subprocess.go subprocess 隔离的 Backend 实现。
//
// 设计意图:fastembed 内部的 sugarme/tokenizer 在极端输入下可能在子 goroutine
// 里 panic,主进程 recover 抓不到 → 进程退 → 用户看到 502。把 fastembed 跑在
// 独立子进程里:崩了主进程不挂,watcher 自动重启 worker。
//
// 与 backend_fastembed.go 关系:
//   - backend_fastembed 是"in-process"实现(默认,启动快、无 IPC 开销)
//   - backend_subprocess 是"out-of-process"包装(更稳,首次冷启动多 1~3s 模型加载)
//
// 通过环境变量 GEO_EMBED_BACKEND 切换:
//   - 不设 / "inproc"  → 走 fastembed in-process
//   - "subprocess"     → 子进程隔离(推荐 production)
//
// 注:子进程也是同一个 binary,通过 --embed-worker flag 进入 worker mode
// (见 worker.go RunWorkerIfFlagged)。这样无需额外编译 / 部署单独 binary。
package embedder

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// subprocessBackend 把所有 Embed 请求转发给独立 worker 子进程。
//
// 串行:同时只有一个 inflight 请求(mu 保护)。fastembed CPU 模型本身就单线程,
// 串行不损吞吐;省掉响应路由的复杂度。
type subprocessBackend struct {
	exePath     string
	modelDir    string
	runtimePath string
	maxLength   int
	modelID     string
	dim         int
	logger      *zap.Logger

	mu     sync.Mutex // 保护 cmd / stdin / stdout / nextID
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
	nextID atomic.Int64

	closed atomic.Bool
}

// newSubprocessBackend 构造 subprocess backend 并启动 worker。
//
// 首次启动失败时返回 error;返回后业务调 Embed 时若 worker 已挂会自动重启,
// 重启失败再返回 error。
func newSubprocessBackend(opts BackendOptions, logger *zap.Logger) (Backend, error) {
	if opts.ModelDir == "" || opts.OnnxRuntimePath == "" {
		return nil, errors.New("subprocess backend: model dir + runtime required")
	}
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate executable: %w", err)
	}
	maxLen := opts.MaxLength
	if maxLen <= 0 {
		maxLen = 512
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	b := &subprocessBackend{
		exePath:     exePath,
		modelDir:    opts.ModelDir,
		runtimePath: opts.OnnxRuntimePath,
		maxLength:   maxLen,
		modelID:     ModelName,
		dim:         ModelDim,
		logger:      logger,
	}
	if err := b.spawn(); err != nil {
		return nil, err
	}
	return b, nil
}

// spawn 启动 worker 子进程并接 stdin/stdout。调用前要持有 mu(除了 newSubprocessBackend
// 自己第一次启动时还没有竞争)。
func (b *subprocessBackend) spawn() error {
	cmd := exec.Command(
		b.exePath,
		"--embed-worker",
		"--model-dir="+b.modelDir,
		"--runtime="+b.runtimePath,
		"--max-length="+strconv.Itoa(b.maxLength),
	)
	// 子进程也要 ONNX_PATH;主进程已 setenv,Cmd 默认继承环境,这里显式确保。
	cmd.Env = append(os.Environ(), "ONNX_PATH="+b.runtimePath)
	// 让子进程 stderr 直通父进程,worker 内的 zap log / panic stack 可被运维看到
	cmd.Stderr = os.Stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutPipe.Close()
		return fmt.Errorf("start worker: %w", err)
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	b.cmd = cmd
	b.stdin = stdin
	b.stdout = scanner

	b.logger.Info("embedder.subprocess: worker spawned",
		zap.Int("pid", cmd.Process.Pid))

	// 监控 goroutine:worker 退出后清理引用,下次 Embed 会自动 respawn。
	go func(c *exec.Cmd) {
		_ = c.Wait()
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.cmd == c {
			b.cmd = nil
			b.stdin = nil
			b.stdout = nil
			b.logger.Warn("embedder.subprocess: worker exited; next Embed will respawn",
				zap.Int("pid", c.Process.Pid))
		}
	}(cmd)

	return nil
}

// ensureRunning 持锁场景下确保 worker 在跑;不在就拉起来。
func (b *subprocessBackend) ensureRunning() error {
	if b.cmd != nil && b.stdin != nil && b.stdout != nil {
		return nil
	}
	return b.spawn()
}

// Embed 串行化转发给 worker。
//
// 失败语义:
//   - worker 启动失败:返回 error
//   - JSON 写/读失败(worker 在请求中途死):返回 error;下次自动 respawn
//   - worker 业务 error(返回 {error}):返回 error,worker 仍活,下次请求继续
func (b *subprocessBackend) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if b.closed.Load() {
		return nil, errors.New("subprocess backend: closed")
	}
	if len(texts) == 0 {
		return nil, nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.ensureRunning(); err != nil {
		return nil, err
	}

	id := int(b.nextID.Add(1))
	req := WorkerRequest{ID: id, Texts: texts}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	body = append(body, '\n')

	// 写超时通过 ctx + 读响应那段的 deadline 兜底;此处一次性写完小消息(< 几 MB)。
	if _, err := b.stdin.Write(body); err != nil {
		// 写失败通常意味着 worker 已退,清掉引用让下次重启
		b.resetWorker()
		return nil, fmt.Errorf("write request (worker likely died): %w", err)
	}

	// 等响应。同样串行,只关心当前 id。
	deadline := time.Now().Add(5 * time.Minute)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	// scanner.Scan 不接 ctx,通过 goroutine + select 兜底。
	//
	// 关键:把 b.stdout 捕获到 local var 给 goroutine,避免下面 resetWorker()
	// 把 b.stdout 改成 nil(或下次 Embed spawn 把它改成新 scanner)导致 data race。
	// 本 goroutine 仍持有旧 scanner 的引用,数据/EOF 二选一地 deliver 到 ch 后退出。
	sc := b.stdout
	type scanResult struct {
		line []byte
		ok   bool
	}
	ch := make(chan scanResult, 1)
	go func() {
		ok := sc.Scan()
		if !ok {
			ch <- scanResult{ok: false}
			return
		}
		// Bytes() 在下次 Scan 后会失效,这里 copy 一份
		line := append([]byte(nil), sc.Bytes()...)
		ch <- scanResult{line: line, ok: true}
	}()

	select {
	case <-ctx.Done():
		b.resetWorker()
		return nil, ctx.Err()
	case <-time.After(time.Until(deadline)):
		b.resetWorker()
		return nil, fmt.Errorf("worker response timeout")
	case r := <-ch:
		if !r.ok {
			b.resetWorker()
			return nil, fmt.Errorf("worker stdout closed (likely panicked)")
		}
		var resp WorkerResponse
		if err := json.Unmarshal(r.line, &resp); err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
		if resp.Error != "" {
			return nil, fmt.Errorf("worker: %s", resp.Error)
		}
		if resp.ID != id {
			// 串行模式下不应该有错位;真错位就当协议错误
			return nil, fmt.Errorf("response id mismatch: want %d got %d", id, resp.ID)
		}
		return resp.Embeddings, nil
	}
}

// resetWorker 持锁状态下清掉对死掉 worker 的引用,并 kill 残留进程。
func (b *subprocessBackend) resetWorker() {
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	b.cmd = nil
	if b.stdin != nil {
		_ = b.stdin.Close()
		b.stdin = nil
	}
	b.stdout = nil
}

func (b *subprocessBackend) Dim() int        { return b.dim }
func (b *subprocessBackend) ModelID() string { return b.modelID }

func (b *subprocessBackend) Close() error {
	b.closed.Store(true)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stdin != nil {
		_ = b.stdin.Close()
		b.stdin = nil
	}
	if b.cmd != nil && b.cmd.Process != nil {
		// 给 worker 几秒优雅退出(它读到 EOF 会自己 exit),否则 kill
		done := make(chan struct{})
		go func() {
			_ = b.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = b.cmd.Process.Kill()
		}
		b.cmd = nil
	}
	b.stdout = nil
	return nil
}
