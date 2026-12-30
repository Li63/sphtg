package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAllowedHostUsesFreshAuthenticatedWebSocketTunnel(t *testing.T) {
	const sessionID = "session-42"
	var tokenCalls atomic.Int32
	targets := make(chan string, 2)
	upgrader := websocket.Upgrader{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantToken := fmt.Sprintf("ticket-%d", tokenCalls.Load())
		if r.URL.Path != "/api/v1/desktop/egress/"+sessionID+"/ws" || r.Header.Get("X-Geo-Egress-Token") != wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		kind, payload, err := conn.ReadMessage()
		if err != nil || kind != websocket.TextMessage {
			return
		}
		var first struct {
			Target string `json:"target"`
		}
		if json.Unmarshal(payload, &first) != nil {
			return
		}
		targets <- first.Target
		if conn.WriteMessage(websocket.TextMessage, []byte(`{"ready":true}`)) != nil {
			return
		}
		for {
			kind, payload, err = conn.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.BinaryMessage || conn.WriteMessage(websocket.BinaryMessage, payload) != nil {
				return
			}
		}
	}))
	defer server.Close()

	wsURL := "wss" + strings.TrimPrefix(server.URL, "https") + "/api/v1/desktop/egress/" + sessionID + "/ws"
	proxy := startTestProxy(t, Config{
		SessionID: sessionID,
		TokenSource: func(context.Context) (Token, error) {
			sequence := tokenCalls.Add(1)
			return Token{Token: fmt.Sprintf("ticket-%d", sequence), WSURL: wsURL, ExpiresAt: time.Now().Add(time.Minute)}, nil
		},
		ExpiresAt:      time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"},
		websocketDialer: &websocket.Dialer{TLSClientConfig: &tls.Config{ //nolint:gosec -- test server certificate
			InsecureSkipVerify: true,
		}},
		lookupIP: publicLookup,
	})
	defer proxy.Close()

	for sequence := 1; sequence <= 2; sequence++ {
		conn, reader := connectThroughProxy(t, proxy, "sub.platform.test:443", true)
		if status := readStatus(t, reader); status != http.StatusOK {
			t.Fatalf("CONNECT status=%d", status)
		}
		payload := fmt.Sprintf("hello-%d", sequence)
		if _, err := conn.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(reader, got); err != nil {
			t.Fatal(err)
		}
		if string(got) != payload {
			t.Fatalf("echo=%q, want %q", got, payload)
		}
		if target := <-targets; target != "sub.platform.test:443" {
			t.Fatalf("target=%q", target)
		}
		_ = conn.Close()
	}
	if tokenCalls.Load() != 2 {
		t.Fatalf("token source calls=%d, want 2", tokenCalls.Load())
	}
}

func TestProbeWaitsForCloudEgressReady(t *testing.T) {
	const sessionID = "probe-session"
	upgrader := websocket.Upgrader{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"ready":true}`))
	}))
	defer server.Close()
	wsURL := "wss" + strings.TrimPrefix(server.URL, "https") + "/api/v1/desktop/egress/" + sessionID + "/ws"
	proxy := startTestProxy(t, Config{
		SessionID: sessionID, Token: "probe-ticket", WSURL: wsURL,
		ExpiresAt: time.Now().Add(time.Minute), AllowedOrigins: []string{"https://platform.test"},
		websocketDialer: &websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec -- test server certificate
		lookupIP:        publicLookup,
	})
	defer proxy.Close()
	if err := proxy.Probe(context.Background(), "https://platform.test/login"); err != nil {
		t.Fatal(err)
	}
}

func TestProxyRequiresBasicAuthAndRejectsUnsafeTargets(t *testing.T) {
	proxy := startTestProxy(t, Config{
		SessionID: "safe", WSURL: "wss://enterprise.test/api/v1/desktop/egress/safe/ws",
		Token: "one-time-test-token", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"}, lookupIP: publicLookup,
	})
	defer proxy.Close()

	conn, reader := connectThroughProxy(t, proxy, "platform.test:443", false)
	if status := readStatus(t, reader); status != http.StatusProxyAuthRequired {
		t.Fatalf("unauthenticated status=%d", status)
	}
	_ = conn.Close()

	for _, target := range []string{"127.0.0.1:443", "platform.test:22"} {
		conn, reader = connectThroughProxy(t, proxy, target, true)
		if status := readStatus(t, reader); status != http.StatusForbidden {
			t.Fatalf("target %q status=%d", target, status)
		}
		_ = conn.Close()
	}

	private := startTestProxy(t, Config{
		SessionID: "private", WSURL: "wss://enterprise.test/api/v1/desktop/egress/private/ws",
		Token: "one-time-test-token", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"},
		lookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		},
	})
	defer private.Close()
	conn, reader = connectThroughProxy(t, private, "platform.test:443", true)
	if status := readStatus(t, reader); status != http.StatusForbidden {
		t.Fatalf("metadata target status=%d", status)
	}
	_ = conn.Close()
}

func TestNonAllowedPublicHostUsesDirectConnection(t *testing.T) {
	var dialed string
	proxy := startTestProxy(t, Config{
		SessionID: "direct", WSURL: "wss://enterprise.test/api/v1/desktop/egress/direct/ws",
		Token: "one-time-test-token", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"}, lookupIP: publicLookup,
		dialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = address
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = io.Copy(server, server)
			}()
			return client, nil
		},
	})
	defer proxy.Close()
	conn, reader := connectThroughProxy(t, proxy, "cdn.test:443", true)
	if status := readStatus(t, reader); status != http.StatusOK {
		t.Fatalf("CONNECT status=%d", status)
	}
	if dialed != "8.8.8.8:443" {
		t.Fatalf("dialed %q", dialed)
	}
	if _, err := conn.Write([]byte("asset")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("asset"))
	if _, err := io.ReadFull(reader, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "asset" {
		t.Fatalf("echo=%q", got)
	}
	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("active connection remained open after proxy Close")
	}
	_ = conn.Close()
}

func TestAllowedHostFallsBackDirectAndOpensCircuitOnTunnelFailure(t *testing.T) {
	var tokenCalls atomic.Int32
	var directCalls atomic.Int32
	proxy := startTestProxy(t, Config{
		SessionID: "fallback",
		TokenSource: func(context.Context) (Token, error) {
			tokenCalls.Add(1)
			return Token{}, errors.New("temporarily unavailable")
		},
		ExpiresAt:           time.Now().Add(time.Minute),
		AllowedOrigins:      []string{"https://platform.test"},
		AllowDirectFallback: true,
		FallbackPause:       time.Minute,
		lookupIP:            publicLookup,
		dialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			directCalls.Add(1)
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = io.Copy(server, server)
			}()
			return client, nil
		},
	})
	defer proxy.Close()

	for sequence := 0; sequence < 2; sequence++ {
		conn, reader := connectThroughProxy(t, proxy, "platform.test:443", true)
		if status := readStatus(t, reader); status != http.StatusOK {
			t.Fatalf("fallback CONNECT status=%d", status)
		}
		payload := []byte("local")
		if _, err := conn.Write(payload); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(reader, got); err != nil || string(got) != string(payload) {
			t.Fatalf("fallback echo=%q err=%v", got, err)
		}
		_ = conn.Close()
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("circuit breaker token calls=%d, want 1", tokenCalls.Load())
	}
	if directCalls.Load() != 2 {
		t.Fatalf("direct fallback calls=%d, want 2", directCalls.Load())
	}
}

func TestAllowedHostTunnelFailureStillFailsWhenFallbackDisabled(t *testing.T) {
	proxy := startTestProxy(t, Config{
		SessionID: "strict",
		TokenSource: func(context.Context) (Token, error) {
			return Token{}, errors.New("unavailable")
		},
		ExpiresAt:      time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"},
		lookupIP:       publicLookup,
	})
	defer proxy.Close()
	conn, reader := connectThroughProxy(t, proxy, "platform.test:443", true)
	defer conn.Close()
	if status := readStatus(t, reader); status != http.StatusBadGateway {
		t.Fatalf("strict CONNECT status=%d", status)
	}
}

func TestDirectOnlySafetyProxyRejectsPrivateTargetsWithoutTunnelCredentials(t *testing.T) {
	proxy := startTestProxy(t, Config{
		SessionID:       "direct-only",
		ExpiresAt:       time.Now().Add(time.Minute),
		AllowedOrigins:  []string{"https://platform.test"},
		DirectOnly:      true,
		FallbackPause:   time.Minute,
		dialContext:     (&net.Dialer{}).DialContext,
		websocketDialer: nil,
		lookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		},
	})
	defer proxy.Close()
	conn, reader := connectThroughProxy(t, proxy, "platform.test:443", true)
	defer conn.Close()
	if status := readStatus(t, reader); status != http.StatusForbidden {
		t.Fatalf("direct-only private target status=%d", status)
	}
}

func TestDirectOnlySafetyProxyAcceptsLocalFakeIPForPublicHostname(t *testing.T) {
	var dialed string
	proxy := startTestProxy(t, Config{
		SessionID: "local-fake-ip", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"}, DirectOnly: true,
		lookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("198.18.0.40")}}, nil
		},
		dialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = address
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = io.Copy(server, server)
			}()
			return client, nil
		},
	})
	defer proxy.Close()
	conn, reader := connectThroughProxy(t, proxy, "platform.test:443", true)
	defer conn.Close()
	if status := readStatus(t, reader); status != http.StatusOK || dialed != "198.18.0.40:443" {
		t.Fatalf("local fake-IP CONNECT status=%d dialed=%q", status, dialed)
	}
	if _, err := conn.Write([]byte("local")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(reader, got); err != nil || string(got) != "local" {
		t.Fatalf("local fake-IP round trip=%q err=%v", got, err)
	}
}

func TestCloudSafetyProxyStillRejectsLocalFakeIP(t *testing.T) {
	proxy := startTestProxy(t, Config{
		SessionID: "cloud-fake-ip", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"},
		Token:          "token", WSURL: "wss://enterprise.test/api/v1/desktop/egress/cloud-fake-ip/ws",
		lookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("198.18.0.40")}}, nil
		},
	})
	defer proxy.Close()
	conn, reader := connectThroughProxy(t, proxy, "platform.test:443", true)
	defer conn.Close()
	if status := readStatus(t, reader); status != http.StatusForbidden {
		t.Fatalf("cloud fake-IP CONNECT status=%d", status)
	}
}

func TestCloseStopsListenerAndContextCancellationCleansUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	proxy, err := Start(ctx, Config{
		SessionID: "close", WSURL: "wss://enterprise.test/api/v1/desktop/egress/close/ws",
		Token: "one-time-test-token", ExpiresAt: time.Now().Add(time.Minute),
		AllowedOrigins: []string{"https://platform.test"}, lookupIP: publicLookup,
	})
	if err != nil {
		t.Fatal(err)
	}
	address := proxy.listener.Addr().String()
	cancel()
	select {
	case <-proxy.done:
	case <-time.After(time.Second):
		t.Fatal("proxy did not close after context cancellation")
	}
	if conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("listener accepted a connection after Close")
	}
	if err := proxy.Close(); err != nil {
		t.Fatalf("idempotent Close failed: %v", err)
	}
}

func startTestProxy(t *testing.T, cfg Config) *Proxy {
	t.Helper()
	proxy, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(proxy.URL())
	if err != nil || parsed.Hostname() != "127.0.0.1" || parsed.User == nil {
		proxy.Close()
		t.Fatalf("invalid local proxy URL %q", proxy.URL())
	}
	username := parsed.User.Username()
	password, ok := parsed.User.Password()
	if username == "" || !ok || password == "" || (cfg.Token != "" && strings.Contains(proxy.URL(), cfg.Token)) {
		proxy.Close()
		t.Fatalf("local credentials missing or cloud token leaked: %q", proxy.URL())
	}
	return proxy
}

func connectThroughProxy(t *testing.T, proxy *Proxy, target string, authenticated bool) (net.Conn, *bufio.Reader) {
	t.Helper()
	parsed, err := url.Parse(proxy.URL())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	auth := ""
	if authenticated {
		password, _ := parsed.User.Password()
		auth = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(parsed.User.Username()+":"+password)) + "\r\n"
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", target, target, auth); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	return conn, bufio.NewReader(conn)
}

func readStatus(t *testing.T, reader *bufio.Reader) int {
	t.Helper()
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Fields(line)
	if len(parts) < 2 {
		t.Fatalf("invalid response line %q", line)
	}
	status, err := strconv.Atoi(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	for {
		line, err = reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			return status
		}
	}
}

func publicLookup(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
}
