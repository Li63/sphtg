package handlers

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"testing"
	"time"
)

func TestIsPublicTunnelAddressRejectsSpecialNetworks(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1",
		"0.1.2.3", "192.0.2.1", "198.18.0.1", "198.51.100.1",
		"203.0.113.1", "240.0.0.1", "::1", "fe80::1", "2001:db8::1",
	}
	for _, raw := range blocked {
		if isPublicTunnelAddress(netip.MustParseAddr(raw)) {
			t.Errorf("special address %s was accepted", raw)
		}
	}
	for _, raw := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !isPublicTunnelAddress(netip.MustParseAddr(raw)) {
			t.Errorf("public address %s was rejected", raw)
		}
	}
}

func TestDesktopEgressFrameLimitAcceptsClientBinaryChunk(t *testing.T) {
	const clientBinaryChunk = 32 << 10
	if desktopEgressControlFrameLimit >= clientBinaryChunk {
		t.Fatal("control-frame limit should remain narrow")
	}
	if desktopEgressDataFrameLimit < clientBinaryChunk {
		t.Fatalf("data-frame limit %d is smaller than client chunk %d", desktopEgressDataFrameLimit, clientBinaryChunk)
	}
}

func TestDesktopEgressBudgetAggregatesAcrossConnections(t *testing.T) {
	const sessionID = "budget-test"
	desktopEgressConnections.Lock()
	delete(desktopEgressConnections.sessions, sessionID)
	desktopEgressConnections.Unlock()
	t.Cleanup(func() {
		desktopEgressConnections.Lock()
		delete(desktopEgressConnections.sessions, sessionID)
		desktopEgressConnections.Unlock()
	})
	if !acquireDesktopEgressConnection(sessionID, time.Now().Add(time.Minute)) ||
		!acquireDesktopEgressConnection(sessionID, time.Now().Add(time.Minute)) {
		t.Fatal("parallel session connections were rejected")
	}
	if !consumeDesktopEgressBudget(sessionID, desktopEgressSessionBudget-1) {
		t.Fatal("valid aggregate budget was rejected")
	}
	if consumeDesktopEgressBudget(sessionID, 2) {
		t.Fatal("aggregate session budget was exceeded")
	}
	releaseDesktopEgressConnection(sessionID)
	releaseDesktopEgressConnection(sessionID)
}

func TestDesktopEgressIODeadlineUsesRollingIdleBound(t *testing.T) {
	now := time.Unix(100, 0)
	far := now.Add(10 * time.Minute)
	if got := desktopEgressIODeadline(now, far); !got.Equal(now.Add(desktopEgressIdleTimeout)) {
		t.Fatalf("idle deadline=%v", got)
	}
	near := now.Add(10 * time.Second)
	if got := desktopEgressIODeadline(now, near); !got.Equal(near) {
		t.Fatalf("absolute deadline=%v", got)
	}
}

func TestDesktopProxyURLSupported(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8080", "https://proxy.example:443", "socks5://user:pass@proxy.example:1080"} {
		if !desktopProxyURLSupported(raw) {
			t.Errorf("supported proxy URL rejected: %s", raw)
		}
	}
	for _, raw := range []string{"", "ftp://proxy.example:21", "socks5h://proxy.example:1080", "://bad"} {
		if desktopProxyURLSupported(raw) {
			t.Errorf("unsupported proxy URL accepted: %s", raw)
		}
	}
}

func TestDialHTTPProxyTunnelKeepsSuccessfulConnectOpen(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	serverDone := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverDone <- acceptErr
			return
		}
		defer conn.Close()
		request, readErr := http.ReadRequest(bufio.NewReader(conn))
		if readErr != nil {
			serverDone <- readErr
			return
		}
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:password"))
		if request.Method != http.MethodConnect || request.Host != "platform.example:443" || request.Header.Get("Proxy-Authorization") != wantAuth {
			serverDone <- fmt.Errorf("unexpected CONNECT request: method=%s host=%s auth=%q", request.Method, request.Host, request.Header.Get("Proxy-Authorization"))
			return
		}
		if _, writeErr := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\nhello"); writeErr != nil {
			serverDone <- writeErr
			return
		}
		buffer := make([]byte, 4)
		if _, readErr = io.ReadFull(conn, buffer); readErr != nil {
			serverDone <- readErr
			return
		}
		if string(buffer) != "ping" {
			serverDone <- fmt.Errorf("tunnel payload=%q", buffer)
			return
		}
		serverDone <- nil
	}()

	proxyURL := (&url.URL{Scheme: "http", Host: listener.Addr().String(), User: url.UserPassword("user", "password")}).String()
	conn, err := dialHTTPProxyTunnel(context.Background(), proxyURL, "platform.example:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buffer := make([]byte, len("hello"))
	if _, err := io.ReadFull(conn, buffer); err != nil {
		t.Fatal(err)
	}
	if string(buffer) != "hello" {
		t.Fatalf("buffered tunnel payload=%q", buffer)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}
