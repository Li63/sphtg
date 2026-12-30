// viewer.go 把 chromium 一个 page 通过 WebSocket 双向桥到前端,
// 让客户能"看到 + 操作"服务端的浏览器,完成人机验证。
//
// 架构(关键决策见 调研结论):
//
//	前端 <WebSocket> Go 服务 <CDP 复用 rod 的 Page WS> chromium
//	─────────────────       ─────────────────────────────
//
// 为什么不让前端直接连 chromium 调试端口?
//   - 端口对外暴露 = 完全控制浏览器的入口,任何 token 泄漏都灾难性
//   - 多租户隔离要做 token + 端口路由,复杂且脆弱
//   - chromium 端口换了/进程重启了,前端要重连定位新端口
//
// Go 服务作为中转后:
//   - chromium 端口始终 127.0.0.1 only,前端从来不知道它存在
//   - Go 服务持有 sessionID → *rod.Page 的 map,鉴权走现有 JWT,天然多租户隔离
//   - rod 内部已经是单 WS 多路复用,我们再在同一个 page 上跑 screencast 监听,
//     业务调用(detectCaptcha 轮询)和帧推送共存,见 调研:rod 同 page 业务+screencast 不冲突
//
// 性能:
//   - JPEG q=60、1280×720、everyNthFrame=2 实测 8-12fps,端到端延迟 200-400ms
//   - 拖滑块够用;点选/旋转图边界(灰度后通过率 <90% 再考虑切 WebRTC)
//   - 每帧必须立刻 ack,否则 chromium 内存涨(见 chromium issue 40934921)
package prober

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

// ViewerOpts screencast 行为参数。零值走推荐默认。
type ViewerOpts struct {
	Format        string // "jpeg" | "png",默认 jpeg(png 文件大 5-10x,带宽撑不住)
	Quality       int    // 1-100,默认 60(70 以上人眼基本无差,但带宽 +30%)
	MaxWidth      int    // 默认 1280;chromium 会按 viewport 比例缩到这个上限
	MaxHeight     int    // 默认 720
	EveryNthFrame int    // 默认 2;1 在快速场景内存涨,3 卡顿明显
}

// ViewerStopReason 退出原因,用于日志与上游决定后续处理。
type ViewerStopReason string

const (
	ViewerStopByClient ViewerStopReason = "client_closed" // 前端主动断开
	ViewerStopByCtx    ViewerStopReason = "context_done"  // ctx canceled(session 终止/超时)
	ViewerStopByError  ViewerStopReason = "error"         // 帧推送/输入派发出错
)

// frameMsg 服务端 → 前端的帧消息。
type frameMsg struct {
	Type      string  `json:"type"` // 固定 "frame"
	Data      string  `json:"data"` // base64 jpeg/png
	DeviceW   int     `json:"device_width"`
	DeviceH   int     `json:"device_height"`
	Scale     float64 `json:"scale"`      // PageScaleFactor
	OffsetTop float64 `json:"offset_top"` // 用于"页面在 viewport 中的 Y 偏移"渲染对齐
}

// statusMsg 服务端 → 前端的状态消息(captcha 自动通过/错误等)。
type statusMsg struct {
	Type    string `json:"type"`   // "status"
	Status  string `json:"status"` // "captcha_cleared"|"error"|"closing"
	Message string `json:"message,omitempty"`
}

// clipboardMsg 服务端 → 前端的剪贴板回程:远端浏览器的当前选区文本,
// 前端收到后写入本地剪贴板(navigator.clipboard),实现"远端复制 → 本地粘贴"。
type clipboardMsg struct {
	Type string `json:"type"` // "clipboard"
	Text string `json:"text"`
}

// inputMsg 前端 → 服务端的输入事件。type 字段决定其它字段语义,
// 一个 struct 装全部是为了 ws.ReadJSON 一把解析,不再二次类型分发。
type inputMsg struct {
	Type       string  `json:"type"`        // "mouse"|"wheel"|"key"
	Action     string  `json:"action"`      // mouse:down/up/move; key:down/up
	X          float64 `json:"x,omitempty"` // 鼠标坐标(已按设备分辨率换算,服务端不再缩放)
	Y          float64 `json:"y,omitempty"`
	Button     string  `json:"button,omitempty"`      // "left"|"right"|"middle"
	ClickCount int     `json:"click_count,omitempty"` // 鼠标 down 时的连击次数,默认 1
	DeltaX     float64 `json:"delta_x,omitempty"`     // wheel
	DeltaY     float64 `json:"delta_y,omitempty"`
	Key        string  `json:"key,omitempty"`       // 键盘事件 KeyboardEvent.key
	Code       string  `json:"code,omitempty"`      // 键盘事件 KeyboardEvent.code
	KeyCode    int     `json:"key_code,omitempty"`  // 键盘事件 KeyboardEvent.keyCode(= Windows 虚拟键码),功能键/快捷键必需
	Text       string  `json:"text,omitempty"`      // 输入字符(用于 key:char)
	Modifiers  int     `json:"modifiers,omitempty"` // CDP modifier bitmask: 1=Alt 2=Ctrl 4=Meta 8=Shift
}

// RunViewer 在 page 上跑双向 CDP 中转。阻塞直到 ctx.Done 或任一方向出错。
//
// 注意:**必须由调用方持有 page 引用的 goroutine 调**,
// 退出后调用方应判断业务状态:captcha 是否已通过,该走 Phase 3 还是失败。
// 本函数不负责改 DB,只做"数据搬运 + screencast 控制"。
func RunViewer(ctx context.Context, page *rod.Page, conn *websocket.Conn, opts ViewerOpts, log *zap.Logger) (ViewerStopReason, error) {
	if log == nil {
		log = zap.NewNop()
	}
	// 默认值——零值打包成"推荐参数",免调用方记一长串
	if opts.Format == "" {
		opts.Format = "jpeg"
	}
	if opts.Quality == 0 {
		opts.Quality = 60
	}
	if opts.MaxWidth == 0 {
		opts.MaxWidth = 1280
	}
	if opts.MaxHeight == 0 {
		opts.MaxHeight = 720
	}
	if opts.EveryNthFrame == 0 {
		opts.EveryNthFrame = 2
	}

	// ws 不是线程安全的:推帧 goroutine 和"主动通知 captcha cleared"goroutine 都会写,
	// 必须串行化。读侧只有 readLoop 一个 goroutine 不冲突。
	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}

	// 启 screencast。
	// Format 用 typed 常量,Quality 等是基础 int 字段。
	var fmtVal proto.PageStartScreencastFormat
	switch opts.Format {
	case "png":
		fmtVal = proto.PageStartScreencastFormatPng
	default:
		fmtVal = proto.PageStartScreencastFormatJpeg
	}
	// cdp 给单次 CDP 调用配时间盒:页面处于「导航黑洞挂起」状态时(目标站 TCP 被丢包,
	// provisional load 永不结束),bringToFront / startScreencast / captureScreenshot 可能
	// 长时间不返回。RunViewer 主流程绝不允许被单次 CDP 调用卡死 —— 2026-06-12 CSDN 生产
	// 黑屏的二号根因正是主 goroutine 卡在启动期无超时调用上,watchdog 根本没机会启动,
	// 连 capture_error 状态都推不出去。rod 的 Timeout 从派生时刻起算 deadline,
	// 不能复用克隆,每次调用都现派生。
	cdp := func() *rod.Page { return page.Timeout(3 * time.Second) }
	// rod 的 PageStartScreencast 用 *int 表达 optional 字段(CDP 协议层 omitempty 语义),
	// 取局部变量地址传过去。startCast 封装成可重入:黑屏自愈(watchdog)要反复调。
	q, mw, mh, en := opts.Quality, opts.MaxWidth, opts.MaxHeight, opts.EveryNthFrame
	startCast := func() error {
		return proto.PageStartScreencast{
			Format:        fmtVal,
			Quality:       &q,
			MaxWidth:      &mw,
			MaxHeight:     &mh,
			EveryNthFrame: &en,
		}.Call(cdp())
	}
	// screencast 只对前台 target 产帧:共享 headless chromium 多 tab 共存时(多条发文并发、
	// 登录会话、健康检测都会新开 tab),目标 page 一旦退到后台,合成器停跑 → 永远无帧 →
	// 前端只剩黑底。另外 about:blank → 站点首跳这类跨进程导航也会让已启动的 screencast
	// 静默死亡。所以:启动前先 bringToFront 抢回前台,运行中由 watchdog 检测无帧自愈。
	_ = proto.PageBringToFront{}.Call(cdp())
	// startCast 首次失败**绝不 return**(2026-06-12 CSDN 登录零帧黑屏的真根因):CSDN
	// passport 登录页导航期长、page 的 CDP 通道忙,PageStartScreencast 很可能首调即失败;
	// 旧逻辑直接 return ViewerStopByError → WS 1006 断开 → 前端无限重连、每次又 startCast
	// 失败 → 永远黑屏零帧,下面的截图兜底 watchdog 根本没机会启动。改为:首调失败只记日志、
	// 继续往下,由 watchdog 持续重试 startCast + 推 captureScreenshot 兜底帧接管。
	if err := startCast(); err != nil {
		log.Debug("viewer initial startCast failed, fallback watchdog will retry + screenshot", zap.Error(err))
	}
	// 确保任何退出路径都停掉 screencast,否则 chromium 会继续生成帧浪费 CPU
	defer func() {
		_ = proto.PageStopScreencast{}.Call(cdp())
	}()

	// 立即推一帧截图作首帧:即便 screencast 启动失败/首帧未到,前端也立刻有画面(不用干等
	// watchdog 5s)。本地实测 CSDN 登录页 captureScreenshot 184KB 正常出帧,这帧能让用户
	// 马上看到登录页并操作。此刻还没启动任何收帧/写帧 goroutine,主 goroutine 独占 conn,
	// 直接 writeJSON 无并发。
	if shot := captureFallbackFrame(page, opts); shot != nil {
		_ = writeJSON(shot)
	}

	// 双向退出协调:
	//   - frameLoop 收 chromium 帧 → 写 ws (失败 → errCh)
	//   - readLoop  收 ws 消息 → 派发 CDP Input (失败 → errCh)
	//   - ctx done 任一退出
	errCh := make(chan error, 2)
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopCh) }) }
	defer stop()

	// 帧推送 goroutine。用 EachEvent 订阅 PageScreencastFrame,
	// 收到帧 → 立刻 ack(防止 chromium 内存涨)+ 转发到 ws。
	var lastFrameNano atomic.Int64
	lastFrameNano.Store(time.Now().UnixNano())
	go func() {
		// rod 的 EachEvent 用 callback 不返回 bool 时持续监听;
		// 返回 wait 函数同步阻塞,我们在 goroutine 里跑。
		// stopCh 关闭时通过 PageStopScreencast 让 chromium 停发,wait 自然返回。
		wait := page.EachEvent(func(e *proto.PageScreencastFrame) {
			// 即时 ack——必须先 ack 再处理写 ws,顺序错了 chromium 会卡 30+ 秒后扔 OOM。
			// ack 也走时间盒:回调在 rod 事件循环里同步执行,挂死一次会永久停掉后续帧处理。
			_ = proto.PageScreencastFrameAck{SessionID: e.SessionID}.Call(cdp())
			lastFrameNano.Store(time.Now().UnixNano())
			// rod 的 PageScreencastFrame.Data 是 []byte,WS 协议层走 JSON 必须转 base64 字符串
			msg := frameMsg{Type: "frame", Data: base64.StdEncoding.EncodeToString(e.Data)}
			if e.Metadata != nil {
				msg.DeviceW = int(e.Metadata.DeviceWidth)
				msg.DeviceH = int(e.Metadata.DeviceHeight)
				msg.Scale = e.Metadata.PageScaleFactor
				msg.OffsetTop = e.Metadata.OffsetTop
			}
			if err := writeJSON(msg); err != nil {
				select {
				case errCh <- fmt.Errorf("write frame: %w", err):
				default:
				}
				stop()
			}
		})
		// stopCh 触发时调一次 PageStopScreencast,让 chromium 不再回调,EachEvent 自然结束
		go func() {
			<-stopCh
			_ = proto.PageStopScreencast{}.Call(cdp())
		}()
		wait()
	}()

	// 截图保活 + 节流重启 watchdog(2026-06-12 CSDN 零帧黑屏三修:不再依赖 screencast 先
	// 成功)。生产实测 CSDN viewer WS 能连上但 30s frames=0——screencast 在共享 headless 多
	// tab / 长导航场景对该 target 始终不产帧,旧"5s 无帧才截图"等于永远黑。改为**无条件截图
	// 保活**:只要最近 ~1.2s 没有 screencast 真帧,就每 800ms 主动 captureScreenshot 推一帧
	// (本地实测 CSDN 页 captureScreenshot 184KB 正常),保证 ~1.25fps 画面、彻底不依赖
	// screencast 能否启动;screencast 一旦产帧(<1.2s 内有帧)就跳过截图、用高帧率真帧。
	// 另每 8s 尝试重启 screencast 升回流畅。截图连续失败推一条 capture_error 状态便于远程
	// 诊断(区分"截图成功没推"与"截图本身失败")。
	go func() {
		t := time.NewTicker(800 * time.Millisecond)
		defer t.Stop()
		var lastRestart time.Time
		captureFails := 0
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				// screencast 最近 1.2s 有真帧 → 画面流畅,跳过截图省 CPU。
				if time.Since(time.Unix(0, lastFrameNano.Load())) < 1200*time.Millisecond {
					continue
				}
				// 截图保活帧(不更新 lastFrameNano:它只统计 screencast 真帧)。
				if shot := captureFallbackFrame(page, opts); shot != nil {
					captureFails = 0
					if err := writeJSON(shot); err != nil {
						select {
						case errCh <- fmt.Errorf("write fallback frame: %w", err):
						default:
						}
						stop()
						return
					}
				} else {
					// 截图失败(page 不可截/CDP 忙):连续 3 次才推一次状态,避免刷屏。
					if captureFails++; captureFails == 3 {
						_ = writeJSON(statusMsg{Type: "status", Status: "capture_error", Message: "实时画面截图失败,正在重试"})
					}
				}
				// 每 8s 尝试重启 screencast 升回高帧率(抢前台是全局副作用,克制使用)。
				if time.Since(lastRestart) >= 8*time.Second {
					lastRestart = time.Now()
					_ = proto.PageBringToFront{}.Call(cdp())
					_ = proto.PageStopScreencast{}.Call(cdp())
					if err := startCast(); err != nil {
						log.Debug("viewer screencast restart failed", zap.Error(err))
					}
				}
			}
		}
	}()

	// 输入派发 goroutine。读 ws → 解 JSON → 调 CDP。
	go func() {
		// 设置读超时——防止前端挂死(网络断、tab 关) chromium 永远在跑
		// 60s 比 ping 周期足够长,websocket 默认 PingHandler 会自动回 pong 重置 deadline
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		conn.SetPongHandler(func(string) error {
			_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
			return nil
		})
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			var m inputMsg
			if err := conn.ReadJSON(&m); err != nil {
				// 客户端正常关闭不算 error
				if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
					select {
					case errCh <- nil: // 前端主动关
					default:
					}
				} else {
					select {
					case errCh <- fmt.Errorf("read input: %w", err):
					default:
					}
				}
				stop()
				return
			}
			// 剪贴板回程(远端选区 → 本地剪贴板):copy/cut 需要读远端选区并写回 ws,
			// 故在 readLoop 内单独处理(dispatchInput 拿不到 writeJSON 句柄)。
			if m.Type == "copy" || m.Type == "cut" {
				sel, serr := readSelection(page)
				if serr != nil {
					log.Debug("viewer read selection failed", zap.Error(serr))
				} else if sel != "" {
					_ = writeJSON(clipboardMsg{Type: "clipboard", Text: sel})
				}
				// 剪切 = 复制 + 删除选区:仅在【确有非空选区】时才补发 Delete,
				// 对齐浏览器原生 Ctrl+X 无选区为 no-op(否则会误删光标后一个字符)。
				if m.Type == "cut" && serr == nil && sel != "" {
					_ = dispatchKey(page.Timeout(3*time.Second), &inputMsg{Type: "key", Action: "down", Key: "Delete", Code: "Delete"})
					_ = dispatchKey(page.Timeout(3*time.Second), &inputMsg{Type: "key", Action: "up", Key: "Delete", Code: "Delete"})
				}
				continue
			}
			// 输入派发同样时间盒:派发在读循环里同步执行,页面挂死时一次无超时调用
			// 会永久阻塞后续所有输入。
			if err := dispatchInput(page.Timeout(3*time.Second), &m); err != nil {
				log.Warn("viewer dispatch input failed",
					zap.String("type", m.Type),
					zap.String("action", m.Action),
					zap.Error(err))
				// 单次派发失败不退出 — 前端可能发送了不规范字段,
				// 让用户继续操作,不影响整体会话
			}
		}
	}()

	// ping 心跳:每 25s 主动发一次 ping,防止反代/CDN 把"长时间无数据"的连接掐断
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				writeMu.Lock()
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				writeMu.Unlock()
			}
		}
	}()

	// 阻塞主路径,等任一退出信号
	select {
	case <-ctx.Done():
		return ViewerStopByCtx, ctx.Err()
	case err := <-errCh:
		if err == nil {
			return ViewerStopByClient, nil
		}
		return ViewerStopByError, err
	}
}

// captureFallbackFrame 用 Page.captureScreenshot 抓一帧当前画面,打包成与 screencast 同构的
// frameMsg。screencast 只对前台 target 产帧、后台 tab 永远无帧;captureScreenshot 不受前后台
// 限制,是多 tab 并发观看时的保底画面来源。失败返回 nil(导航瞬间/页面已关,下个 tick 再试)。
//
// 分辨率命门:截图默认按**整个视口原始尺寸**出图,大视口(≥2K)下单帧体积暴涨且与 screencast
// 的 MaxWidth/MaxHeight 上限不一致(前端画面忽大忽小)。这里用 Clip.Scale 把兜底帧等比缩到
// 与 screencast 相同的上限内,带宽与观感都与正常帧一致。
func captureFallbackFrame(page *rod.Page, opts ViewerOpts) *frameMsg {
	// 整函数共用一个 4s 时间盒(两次 CDP 调用):导航黑洞挂起的页面上 captureScreenshot
	// 可能永不返回,无超时会把调用方(启动期主流程 / watchdog tick)整个卡死。
	page = page.Timeout(4 * time.Second)
	// 出帧第一优先:截图请求**不依赖** GetLayoutMetrics 成功(那是导航中最易失败的调用,
	// 旧版一失败就 return nil → 永远零帧黑屏,正是 CSDN 登录页症状)。先尽力拿视口尺寸算
	// clip+scale(限分辨率、给鼠标坐标换算用);拿不到就退化为不带 clip 的整窗截图——
	// 哪怕分辨率不受控,有画面也远胜纯黑。
	deviceW, deviceH := opts.MaxWidth, opts.MaxHeight
	scaleOut := 1.0
	req := proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatJpeg}
	if opts.Format == "png" {
		req.Format = proto.PageCaptureScreenshotFormatPng
	} else {
		q := opts.Quality
		req.Quality = &q // quality 仅对 jpeg 生效
	}
	if m, err := (proto.PageGetLayoutMetrics{}).Call(page); err == nil && m != nil &&
		m.CSSVisualViewport != nil && m.CSSVisualViewport.ClientWidth > 0 && m.CSSVisualViewport.ClientHeight > 0 {
		vv := m.CSSVisualViewport
		scale := 1.0
		if s := float64(opts.MaxWidth) / vv.ClientWidth; s < scale {
			scale = s
		}
		if s := float64(opts.MaxHeight) / vv.ClientHeight; s < scale {
			scale = s
		}
		req.Clip = &proto.PageViewport{X: 0, Y: 0, Width: vv.ClientWidth, Height: vv.ClientHeight, Scale: scale}
		deviceW, deviceH = int(vv.ClientWidth), int(vv.ClientHeight)
		if vv.Scale > 0 {
			scaleOut = vv.Scale
		}
	}
	shot, err := req.Call(page)
	if err != nil || shot == nil || len(shot.Data) == 0 {
		return nil
	}
	return &frameMsg{
		Type:    "frame",
		Data:    base64.StdEncoding.EncodeToString(shot.Data),
		DeviceW: deviceW,
		DeviceH: deviceH,
		Scale:   scaleOut,
	}
}

// dispatchInput 把前端的 inputMsg 转成 CDP Input.dispatch* 调用。
//
// 协议:
//
//	mouse:  action=down/up/move/wheel(wheel 也走 mouse 复用 Type 字段更简单)
//	key:    action=down/up
//	wheel:  Type="wheel"(独立 type),走 CDP InputDispatchMouseEvent.Type=mouseWheel
//
// 容错:无效 type/action 返回错误但不导致 ws 退出。
func dispatchInput(page *rod.Page, m *inputMsg) error {
	switch m.Type {
	case "mouse":
		return dispatchMouse(page, m)
	case "wheel":
		return dispatchWheel(page, m)
	case "key":
		return dispatchKey(page, m)
	case "text":
		return dispatchText(page, m)
	default:
		return fmt.Errorf("unknown input type: %q", m.Type)
	}
}

// dispatchText 通过 CDP Input.insertText 把一段文本整体插入当前聚焦的输入框。
//
// 比逐字 dispatchKey 更可靠:不依赖 key/code 映射,直接送字符 —
// 用于交互式登录里用户【粘贴】密码/验证码,以及中文输入法 compositionend 后的整段中文
// (dispatchKey 只处理可打印 ASCII,中文/IME 合成无法逐字派发)。
func dispatchText(page *rod.Page, m *inputMsg) error {
	if m.Text == "" {
		return nil
	}
	return proto.InputInsertText{Text: m.Text}.Call(page)
}

func dispatchMouse(page *rod.Page, m *inputMsg) error {
	var evType proto.InputDispatchMouseEventType
	switch m.Action {
	case "down":
		evType = proto.InputDispatchMouseEventTypeMousePressed
	case "up":
		evType = proto.InputDispatchMouseEventTypeMouseReleased
	case "move":
		evType = proto.InputDispatchMouseEventTypeMouseMoved
	default:
		return fmt.Errorf("unknown mouse action: %q", m.Action)
	}
	btn := mouseButton(m.Button)
	clicks := m.ClickCount
	if clicks == 0 && evType == proto.InputDispatchMouseEventTypeMousePressed {
		clicks = 1
	}
	return proto.InputDispatchMouseEvent{
		Type:       evType,
		X:          m.X,
		Y:          m.Y,
		Button:     btn,
		ClickCount: clicks,
		Modifiers:  m.Modifiers,
	}.Call(page)
}

func dispatchWheel(page *rod.Page, m *inputMsg) error {
	return proto.InputDispatchMouseEvent{
		Type:      proto.InputDispatchMouseEventTypeMouseWheel,
		X:         m.X,
		Y:         m.Y,
		DeltaX:    m.DeltaX,
		DeltaY:    m.DeltaY,
		Button:    proto.InputMouseButtonNone,
		Modifiers: m.Modifiers,
	}.Call(page)
}

func dispatchKey(page *rod.Page, m *inputMsg) error {
	var evType proto.InputDispatchKeyEventType
	switch m.Action {
	case "down":
		// 关键修复(退格/回车/方向键/Ctrl 组合等"无 Text"的功能键失效根因):
		// 这类键必须用 rawKeyDown 且带 WindowsVirtualKeyCode —— Chromium 的编辑命令
		// (DeleteBackward 等)与快捷键匹配都依赖虚拟键码;只设 Key/Code、用 keyDown 时
		// 这些键在远端完全不生效。可打印字符仍用 keyDown + Text 才能把字符写入输入框。
		if m.Text == "" {
			evType = proto.InputDispatchKeyEventTypeRawKeyDown
		} else {
			evType = proto.InputDispatchKeyEventTypeKeyDown
		}
	case "up":
		evType = proto.InputDispatchKeyEventTypeKeyUp
	default:
		return fmt.Errorf("unknown key action: %q", m.Action)
	}
	// 虚拟键码:优先用前端透传的 e.keyCode(浏览器旧值即等于 Windows 虚拟键码),
	// 缺失时用 code/key 反查内置表兜底。
	vk := m.KeyCode
	if vk == 0 {
		vk = virtualKeyCode(m.Code, m.Key)
	}
	return proto.InputDispatchKeyEvent{
		Type:                  evType,
		Key:                   m.Key,
		Code:                  m.Code,
		Text:                  m.Text,
		WindowsVirtualKeyCode: vk,
		NativeVirtualKeyCode:  vk,
		Modifiers:             m.Modifiers,
	}.Call(page)
}

// keyCodeByCode 是 KeyboardEvent.code → Windows 虚拟键码表,覆盖编辑常用功能键 +
// 字母/数字(Ctrl+A/C/V 等快捷键需要)。前端透传 e.keyCode 时优先用之,本表仅作兜底。
var keyCodeByCode = map[string]int{
	"Backspace": 8, "Tab": 9, "Enter": 13, "NumpadEnter": 13,
	"ShiftLeft": 16, "ShiftRight": 16, "ControlLeft": 17, "ControlRight": 17,
	"AltLeft": 18, "AltRight": 18, "Pause": 19, "CapsLock": 20, "Escape": 27, "Space": 32,
	"PageUp": 33, "PageDown": 34, "End": 35, "Home": 36,
	"ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40,
	"Insert": 45, "Delete": 46,
	"MetaLeft": 91, "MetaRight": 92, "ContextMenu": 93,
	"Semicolon": 186, "Equal": 187, "Comma": 188, "Minus": 189, "Period": 190,
	"Slash": 191, "Backquote": 192, "BracketLeft": 219, "Backslash": 220,
	"BracketRight": 221, "Quote": 222,
}

// virtualKeyCode 反查某键的 Windows 虚拟键码:先查功能键表,再按 KeyA-KeyZ / Digit0-9 /
// Numpad0-9 / F1-F12 规律计算。查不到返回 0(由前端 e.keyCode 兜底)。
func virtualKeyCode(code, key string) int {
	if vk, ok := keyCodeByCode[code]; ok {
		return vk
	}
	switch {
	case strings.HasPrefix(code, "Key") && len(code) == 4: // KeyA..KeyZ → 65..90
		c := code[3]
		if c >= 'A' && c <= 'Z' {
			return int(c)
		}
	case strings.HasPrefix(code, "Digit") && len(code) == 6: // Digit0..Digit9 → 48..57
		d := code[5]
		if d >= '0' && d <= '9' {
			return int(d)
		}
	case strings.HasPrefix(code, "Numpad") && len(code) == 7: // Numpad0..Numpad9 → 96..105
		d := code[6]
		if d >= '0' && d <= '9' {
			return 96 + int(d-'0')
		}
	case strings.HasPrefix(code, "F"): // F1..F12 → 112..123
		if n, err := strconv.Atoi(code[1:]); err == nil && n >= 1 && n <= 12 {
			return 111 + n
		}
	}
	// 单字符 key 的兜底(如 IME 之外的纯字母,大写化后取 ASCII)
	if len(key) == 1 {
		c := key[0]
		if c >= 'a' && c <= 'z' {
			return int(c - 32)
		}
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return int(c)
		}
	}
	return 0
}

// readSelection 读远端浏览器当前选区文本(复制回程用),3s 时间盒(遵循 viewer.go CDP 时间盒不变量)。
func readSelection(page *rod.Page) (string, error) {
	obj, err := page.Timeout(3 * time.Second).Eval(`() => (window.getSelection ? window.getSelection().toString() : '')`)
	if err != nil {
		return "", err
	}
	return obj.Value.Str(), nil
}

func mouseButton(s string) proto.InputMouseButton {
	switch s {
	case "right":
		return proto.InputMouseButtonRight
	case "middle":
		return proto.InputMouseButtonMiddle
	case "back":
		return proto.InputMouseButtonBack
	case "forward":
		return proto.InputMouseButtonForward
	case "left":
		return proto.InputMouseButtonLeft
	default:
		return proto.InputMouseButtonNone
	}
}

// NotifyStatus 给上层(service 的 watchCaptcha)用,在 captcha 已通过/即将关闭时
// 主动给前端推一条状态,避免前端只能靠帧画面"猜"。
//
// ws 写并发安全:**调用方需要持锁**,本函数不加锁(避免一个连接两套锁层叠)。
// 真实场景里 service 是通过 channel 通知 viewer,本函数留给未来扩展用 — MVP 阶段不调。
func NotifyStatus(conn *websocket.Conn, status, msg string) error {
	return conn.WriteJSON(statusMsg{Type: "status", Status: status, Message: msg})
}
