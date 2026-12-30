// worker_types.go 主进程与 worker 子进程的协议类型。
//
// 拆出来不带 build tag,这样 backend_subprocess.go(无 cgo 也要编译)能用,
// 而真正的 worker 实现(worker.go,需要 cgo 加载 fastembed)只在 CGO_ENABLED=1
// 时存在。
package embedder

// WorkerRequest 主进程发给子进程的请求体(newline-delimited JSON)。
type WorkerRequest struct {
	ID    int      `json:"id"`
	Texts []string `json:"texts"`
}

// WorkerResponse 子进程返回的响应体(newline-delimited JSON)。
type WorkerResponse struct {
	ID         int         `json:"id"`
	Embeddings [][]float32 `json:"embeddings,omitempty"`
	Error      string      `json:"error,omitempty"`
}
