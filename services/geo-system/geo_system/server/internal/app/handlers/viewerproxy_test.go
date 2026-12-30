package handlers

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func viewerTestSupervisor(serverURL string) *pybrowser.Supervisor {
	return pybrowser.New(pybrowser.Options{ExternalURL: serverURL, ExternalToken: "viewer-test-token"})
}

type viewerPipeWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (writer viewerPipeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return writer.conn, bufio.NewReadWriter(bufio.NewReader(writer.conn), bufio.NewWriter(writer.conn)), nil
}

func viewerSocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	ready := make(chan *websocket.Conn, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			server.Close()
			return
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(viewerPipeWriter{httptest.NewRecorder(), server}, req, nil)
		if err != nil {
			server.Close()
			return
		}
		ready <- conn
	}()
	dialer := websocket.Dialer{HandshakeTimeout: time.Second, NetDial: func(string, string) (net.Conn, error) { return client, nil }}
	conn, _, err := dialer.Dial("ws://viewer.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn, <-ready
}

func TestProxyViewerDynamicSwitchesOnSameConnection(t *testing.T) {
	client, front := viewerSocketPair(t)
	upstream, python := viewerSocketPair(t)
	var readonly atomic.Bool
	checked := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ProxyViewerDynamic(t.Context(), front, &ViewerUpstream{conn: upstream}, func() bool {
			block := readonly.Load()
			checked <- struct{}{}
			return block
		}, nil)
	}()
	deadline := time.Now().Add(3 * time.Second)
	_ = client.SetWriteDeadline(deadline)
	_ = python.SetReadDeadline(deadline)
	for _, frame := range []struct {
		blocked bool
		kind    int
		data    string
	}{
		{true, websocket.TextMessage, `{"type":"mouse","x":1}`},
		{false, websocket.TextMessage, `{"type":"mouse","x":2}`},
		{false, websocket.BinaryMessage, `{"type":"key","key":"a"}`},
		{true, websocket.TextMessage, `{"type":"key","key":"b"}`},
		{false, websocket.TextMessage, `{"type":"key","key":"c"}`},
	} {
		readonly.Store(frame.blocked)
		if err := client.WriteMessage(frame.kind, []byte(frame.data)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-checked:
		case <-time.After(time.Second):
			t.Fatal("missing per-frame permission check")
		}
		if !frame.blocked {
			kind, data, err := python.ReadMessage()
			if err != nil || kind != frame.kind || string(data) != frame.data {
				t.Fatalf("unexpected forwarded frame %d %s: %v", kind, data, err)
			}
		}
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("proxy failed to close")
	}
}

func viewerTestServer(t *testing.T, handler func(*websocket.Conn)) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer viewer-test-token" {
			t.Errorf("Authorization = %q", got)
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		handler(conn)
	}))
}

func TestDialViewerReadyHandshake(t *testing.T) {
	server := viewerTestServer(t, func(conn *websocket.Conn) {
		_ = conn.WriteJSON(map[string]string{"type": "status", "status": "viewer_ready"})
		_, _, _ = conn.ReadMessage()
	})
	defer server.Close()

	upstream, ready, err := DialViewer(viewerTestSupervisor(server.URL), "42")
	if err != nil || !ready || upstream == nil {
		t.Fatalf("DialViewer() = upstream=%v ready=%v err=%v", upstream, ready, err)
	}
	defer upstream.Close()
	if upstream.prefetched != nil {
		t.Fatal("viewer_ready must be consumed, not forwarded")
	}
}

func TestDialViewerPreservesLegacyFirstFrame(t *testing.T) {
	want := `{"type":"frame","data":"first"}`
	server := viewerTestServer(t, func(conn *websocket.Conn) {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(want))
		_, _, _ = conn.ReadMessage()
	})
	defer server.Close()

	upstream, ready, err := DialViewer(viewerTestSupervisor(server.URL), "43")
	if err != nil || !ready || upstream == nil || upstream.prefetched == nil {
		t.Fatalf("legacy DialViewer() = upstream=%v ready=%v err=%v", upstream, ready, err)
	}
	defer upstream.Close()
	if got := string(upstream.prefetched.data); got != want {
		t.Fatalf("prefetched = %q, want %q", got, want)
	}
}

func TestDialViewerNotReadyAndTimeoutAreDiscarded(t *testing.T) {
	t.Run("close 1013", func(t *testing.T) {
		server := viewerTestServer(t, func(conn *websocket.Conn) {
			_ = conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(1013, "not ready"), time.Now().Add(time.Second))
		})
		defer server.Close()
		upstream, ready, err := DialViewer(viewerTestSupervisor(server.URL), "44")
		if err != nil || ready || upstream != nil {
			t.Fatalf("DialViewer() = upstream=%v ready=%v err=%v", upstream, ready, err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		oldTimeout := viewerReadyTimeout
		viewerReadyTimeout = 30 * time.Millisecond
		defer func() { viewerReadyTimeout = oldTimeout }()
		server := viewerTestServer(t, func(conn *websocket.Conn) {
			_, _, _ = conn.ReadMessage()
		})
		defer server.Close()
		upstream, ready, err := DialViewer(viewerTestSupervisor(server.URL), "45")
		if err == nil || ready || upstream != nil {
			t.Fatalf("DialViewer() = upstream=%v ready=%v err=%v", upstream, ready, err)
		}
	})
}

func TestProxyViewerForwardsPrefetchedFrameAndInput(t *testing.T) {
	inputCh := make(chan string, 1)
	pyServer := viewerTestServer(t, func(conn *websocket.Conn) {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"frame","data":"first"}`))
		_, data, err := conn.ReadMessage()
		if err == nil {
			inputCh <- string(data)
		}
	})
	defer pyServer.Close()
	upstream, ready, err := DialViewer(viewerTestSupervisor(pyServer.URL), "46")
	if err != nil || !ready {
		t.Fatalf("DialViewer: ready=%v err=%v", ready, err)
	}

	frontConnCh := make(chan *websocket.Conn, 1)
	releaseFront := make(chan struct{})
	frontServer := viewerTestServer(t, func(conn *websocket.Conn) {
		frontConnCh <- conn
		<-releaseFront
	})
	defer func() {
		close(releaseFront)
		frontServer.Close()
	}()
	frontURL := "ws" + strings.TrimPrefix(frontServer.URL, "http")
	requestHeader := http.Header{"Authorization": []string{"Bearer viewer-test-token"}}
	frontClient, _, err := websocket.DefaultDialer.Dial(frontURL, requestHeader)
	if err != nil {
		t.Fatalf("front dial: %v", err)
	}
	defer frontClient.Close()
	frontServerConn := <-frontConnCh
	done := make(chan struct{})
	go func() {
		_ = ProxyViewer(t.Context(), frontServerConn, upstream, false, nil)
		close(done)
	}()

	_, first, err := frontClient.ReadMessage()
	if err != nil || !strings.Contains(string(first), `"data":"first"`) {
		t.Fatalf("first frame = %q err=%v", first, err)
	}
	if err := frontClient.WriteMessage(websocket.TextMessage, []byte(`{"type":"mouse"}`)); err != nil {
		t.Fatalf("write input: %v", err)
	}
	select {
	case got := <-inputCh:
		if got != `{"type":"mouse"}` {
			t.Fatalf("input = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("input was not forwarded")
	}
	_ = frontClient.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ProxyViewer did not stop")
	}
}
