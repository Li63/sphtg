// handlers/viewerproxy.go geo-pybrowser viewer WS 反代边缘。
//
// 定位(详见 docs viewer_spec §三「Go WS 反代边缘」):engine=python 时,登录 viewer 的
// screencast 桥在 Python(app/viewer + app/api/viewer.py)。Go 边缘只做哑字节双向反代:
//
//	前端 <WS> Go 边缘(portal JWT + TenantGate + phase/归属校验,在各 handler 完成)
//	        <WS,Bearer,127.0.0.1> Python /internal/viewer/{id} <裸 CDP> chromium
//
// 鉴权链全部在 Go 边缘(各 ViewerWS handler),不通则不反代;page 就绪判定由 Python 持有:
// Go 先拨 Python 内部 WS,Python 若因 page 未就绪 close(1013) → DialViewer 回 ready=false,
// 调用方在 upgrade 前端【之前】回 HTTP 409(与现有 go 路径逐字一致,前端静默重连)。
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// viewerDialer 拨 Python 内部 viewer WS 的 gorilla 拨号器(回环、短握手超时)。
var viewerDialer = websocket.Dialer{
	HandshakeTimeout: 10 * time.Second,
	ReadBufferSize:   4 * 1024,
	WriteBufferSize:  64 * 1024,
}

var viewerReadyTimeout = 5 * time.Second

type viewerMessage struct {
	messageType int
	data        []byte
}

// ViewerUpstream 是已经完成 Python ready 握手的上游连接。
// prefetched 仅用于滚动升级：旧版 Python 没有 viewer_ready，会直接发送首个画面帧；
// Go 必须保留并转发该帧，不能用它做探测后丢弃。
type ViewerUpstream struct {
	conn       *websocket.Conn
	prefetched *viewerMessage
}

func (u *ViewerUpstream) Close() error {
	if u == nil || u.conn == nil {
		return nil
	}
	return u.conn.Close()
}

// DialViewer 拨 Python /internal/viewer/{id} 并判 page 就绪。
//
// 返回:
//   - (conn, true, nil)  page 就绪,conn 已握手就绪,调用方 upgrade 前端后交给 ProxyViewer;
//   - (nil, false, nil)  Python close(1013) 报 page 未就绪 → 调用方在 upgrade 前回 HTTP 409;
//   - (nil, false, err)  握手失败(Python 不健康/鉴权失败)→ 调用方回 409 让前端重连。
//
// 新版 Python 显式发送 viewer_ready；滚动升级期间若旧版 Python 直接发送首帧，则缓存该帧，
// 由 ProxyViewer 原样转发。任何超时连接都会关闭丢弃，不再复用。
func DialViewer(sup *pybrowser.Supervisor, sessionID string) (*ViewerUpstream, bool, error) {
	if sup == nil {
		return nil, false, &pybrowser.APIError{Code: pybrowser.CodePlatformDown, Message: "pybrowser supervisor nil"}
	}
	// http://127.0.0.1:port → ws://127.0.0.1:port(仅替换 scheme 前缀)。
	wsURL := strings.Replace(sup.BaseURL(), "http", "ws", 1) + "/internal/viewer/" + sessionID
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+sup.Token())

	conn, resp, err := viewerDialer.Dial(wsURL, hdr)
	if err != nil {
		// 握手失败(含鉴权失败 Python close-before-accept → ErrBadHandshake)。
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, false, err
	}

	// 必须等到显式 ready 或旧版 Python 的首个业务帧。gorilla 连接一旦读超时便不可再读，
	// 因此超时/close/其它读错都关闭并丢弃，绝不把已损坏连接交给 ProxyViewer。
	_ = conn.SetReadDeadline(time.Now().Add(viewerReadyTimeout))
	messageType, data, rerr := conn.ReadMessage()
	if rerr != nil {
		_ = conn.Close()
		if websocket.IsCloseError(rerr, 1013) {
			return nil, false, nil
		}
		return nil, false, rerr
	}
	_ = conn.SetReadDeadline(time.Time{})
	var status struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	}
	if messageType == websocket.TextMessage && json.Unmarshal(data, &status) == nil &&
		status.Type == "status" && status.Status == "viewer_ready" {
		return &ViewerUpstream{conn: conn}, true, nil
	}
	return &ViewerUpstream{
		conn:       conn,
		prefetched: &viewerMessage{messageType: messageType, data: data},
	}, true, nil
}

// ProxyViewer 在已 upgrade 的前端 conn 与已拨通的 Python conn 之间做哑字节双向反代。
//
// 两个 goroutine 互拷文本/二进制帧(Python→前端始终反代;前端→Python 在 readonly 时只读取
// 并丢弃上行输入——发布旁观二保险,前端本身也不发)。任一端读/写出错即收两端(关 conn 让对侧
// goroutine 的阻塞读返回)。ping/pong/close 控制帧由 gorilla 默认 handler 处理(pong 走
// WriteControl 与 WriteMessage 并发安全),close 经两端 Close 传播。Go 不解析 JSON、不持 page。
func ProxyViewer(ctx context.Context, front *websocket.Conn, py *ViewerUpstream, readonly bool, log *zap.Logger) error {
	return ProxyViewerDynamic(ctx, front, py, func() bool { return readonly }, log)
}

func ProxyViewerDynamic(ctx context.Context, front *websocket.Conn, py *ViewerUpstream, isReadonly func() bool, log *zap.Logger) error {
	if front == nil || py == nil || py.conn == nil {
		return nil
	}
	done := make(chan struct{}, 2)

	// Python → 前端(screencast 帧;单写者=本 goroutine,对 front 无并发写)。
	go func() {
		defer func() { done <- struct{}{} }()
		if py.prefetched != nil {
			if err := front.WriteMessage(py.prefetched.messageType, py.prefetched.data); err != nil {
				return
			}
		}
		for {
			mt, data, err := py.conn.ReadMessage()
			if err != nil {
				return
			}
			if err := front.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}()

	// 前端 → Python(鼠标/键盘/剪贴板;单写者=本 goroutine,对 py 无并发写)。
	// readonly 时仍持续读前端(以感知前端断开/ping),但丢弃所有上行帧不转发。
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			mt, data, err := front.ReadMessage()
			if err != nil {
				return
			}
			if isReadonly == nil || isReadonly() {
				continue
			}
			if err := py.conn.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}()

	// 任一方向结束 / ctx 取消 → 关两端,叫醒另一腿的阻塞读后收尾。
	select {
	case <-ctx.Done():
	case <-done:
	}
	_ = py.Close()
	_ = front.Close()
	<-done // 等另一腿退出,避免 goroutine 泄漏
	if log != nil {
		log.Debug("pybrowser viewer proxy closed")
	}
	return nil
}
