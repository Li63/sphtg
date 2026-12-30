// Package egress provides the short-lived loopback proxy used by desktop
// Chrome. Platform traffic is transported through a server-issued websocket
// tunnel while public, non-platform resources may connect directly.
package egress

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/net/idna"
)

const (
	defaultMaxConnections = 64
	defaultIdleTimeout    = 60 * time.Second
	defaultMaxBytes       = int64(256 << 20)
	defaultFallbackPause  = 5 * time.Second
)

// Config is the server-authorized route for one desktop login session. Token
// and the generated local credentials are deliberately kept out of logs and UI.
type Config struct {
	SessionID   string
	TokenSource func(context.Context) (Token, error)
	// WSURL and Token are a static compatibility path for isolated tests. The
	// desktop application must use TokenSource so every upstream connection gets
	// a server-issued one-time token.
	WSURL          string
	Token          string
	ExpiresAt      time.Time
	AllowedOrigins []string
	MaxConnections int
	IdleTimeout    time.Duration
	MaxBytes       int64
	// AllowDirectFallback keeps the authenticated loopback proxy alive when the
	// cloud tunnel is temporarily unavailable. The same public-target and traffic
	// limits apply to fallback connections.
	AllowDirectFallback bool
	FallbackPause       time.Duration
	// DirectOnly keeps Chrome behind the authenticated loopback safety proxy
	// while routing every public target through the local Windows connection.
	DirectOnly bool

	// Test seams stay private so production callers cannot weaken routing or TLS.
	websocketDialer *websocket.Dialer
	lookupIP        func(context.Context, string) ([]net.IPAddr, error)
	dialContext     func(context.Context, string, string) (net.Conn, error)
}

// Token authorizes exactly one websocket transport. It is requested only when
// an allowlisted platform connection is opened and is never persisted.
type Token struct {
	Token     string
	WSURL     string
	ExpiresAt time.Time
}

// Proxy is a process-local, authenticated HTTP proxy. Close is idempotent and
// immediately tears down the listener plus every active direct/tunnel stream.
type Proxy struct {
	cfg           Config
	server        *http.Server
	listener      net.Listener
	username      string
	password      string
	proxyURL      string
	allowed       []string
	sem           chan struct{}
	bytesUsed     atomic.Int64
	fallbackUntil atomic.Int64
	closed        atomic.Bool

	mu     sync.Mutex
	active map[io.Closer]struct{}
	done   chan struct{}
	once   sync.Once
}

// Start validates the signed server route and starts a random-port listener on
// 127.0.0.1. It never exposes the upstream token in URL(), errors, or logs.
func Start(ctx context.Context, cfg Config) (*Proxy, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(cfg.SessionID) == "" {
		return nil, errors.New("egress session ID is required")
	}
	if cfg.ExpiresAt.IsZero() || !cfg.ExpiresAt.After(time.Now()) {
		return nil, errors.New("egress session is expired")
	}
	if !cfg.DirectOnly && cfg.TokenSource == nil {
		if strings.TrimSpace(cfg.Token) == "" {
			return nil, errors.New("egress token source is required")
		}
		if err := validateWSURL(cfg.WSURL, cfg.SessionID); err != nil {
			return nil, err
		}
	}
	allowed, err := normalizeAllowedOrigins(cfg.AllowedOrigins)
	if err != nil {
		return nil, err
	}
	if len(allowed) == 0 {
		return nil, errors.New("at least one allowed origin is required")
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = defaultMaxConnections
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = defaultMaxBytes
	}
	if cfg.FallbackPause <= 0 {
		cfg.FallbackPause = defaultFallbackPause
	}
	if cfg.websocketDialer == nil {
		// Never inherit HTTP_PROXY/HTTPS_PROXY for the authenticated enterprise
		// tunnel: an ambient proxy must not receive the one-time egress header.
		dialer := *websocket.DefaultDialer
		dialer.Proxy = nil
		cfg.websocketDialer = &dialer
	}
	if cfg.lookupIP == nil {
		cfg.lookupIP = net.DefaultResolver.LookupIPAddr
	}
	if cfg.dialContext == nil {
		dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		cfg.dialContext = dialer.DialContext
	}
	username, err := randomCredential()
	if err != nil {
		return nil, fmt.Errorf("generate local proxy credentials: %w", err)
	}
	password, err := randomCredential()
	if err != nil {
		return nil, fmt.Errorf("generate local proxy credentials: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start local egress proxy: %w", err)
	}
	p := &Proxy{
		cfg: cfg, listener: listener, username: username, password: password,
		allowed: allowed, sem: make(chan struct{}, cfg.MaxConnections),
		active: make(map[io.Closer]struct{}), done: make(chan struct{}),
	}
	hostPort := listener.Addr().String()
	proxyURL := &url.URL{Scheme: "http", Host: hostPort, User: url.UserPassword(username, password)}
	p.proxyURL = proxyURL.String()
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    32 << 10,
	}
	go func() {
		_ = p.server.Serve(listener)
		_ = p.Close()
	}()
	go p.watchLifetime(ctx)
	return p, nil
}

// URL is safe to pass only to the native sidecar. It contains short-lived local
// Basic credentials, but never the cloud egress token or provider credentials.
func (p *Proxy) URL() string {
	if p == nil {
		return ""
	}
	return p.proxyURL
}

// UsingDirectFallback reports whether the tunnel circuit is currently open.
// It exposes no route, token, or provider details.
func (p *Proxy) UsingDirectFallback() bool {
	return p != nil && p.directFallbackActive()
}

// Close tears down every active connection and invalidates the local endpoint.
func (p *Proxy) Close() error {
	if p == nil {
		return nil
	}
	var closeErr error
	p.once.Do(func() {
		p.closed.Store(true)
		// Close the listener before Server.Close. Serve starts in a goroutine and
		// may not have attached the listener yet; publishing done first would leave
		// a window where a late Serve can still accept connections.
		if p.listener != nil {
			if err := p.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				closeErr = err
			}
		}
		if p.server != nil {
			if err := p.server.Close(); err != nil && !errors.Is(err, http.ErrServerClosed) && closeErr == nil {
				closeErr = err
			}
		}
		p.mu.Lock()
		for closer := range p.active {
			_ = closer.Close()
		}
		p.active = make(map[io.Closer]struct{})
		p.mu.Unlock()
		// done is the completion signal, not merely a shutdown request.
		close(p.done)
	})
	return closeErr
}

func (p *Proxy) watchLifetime(ctx context.Context) {
	timer := time.NewTimer(time.Until(p.cfg.ExpiresAt))
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-p.done:
		return
	}
	_ = p.Close()
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.closed.Load() {
		http.Error(w, "local proxy closed", http.StatusServiceUnavailable)
		return
	}
	if !p.authorized(r) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="Media Matrix"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	default:
		http.Error(w, "too many proxy connections", http.StatusServiceUnavailable)
		return
	}

	host, port, err := requestTarget(r)
	if err != nil {
		http.Error(w, "invalid proxy target", http.StatusBadRequest)
		return
	}
	if err := p.validatePublicTarget(r.Context(), host, port); err != nil {
		http.Error(w, "proxy target is not allowed", http.StatusForbidden)
		return
	}
	if p.cfg.DirectOnly {
		p.serveDirect(w, r, host, port)
		return
	}
	if p.isAllowedHost(host) {
		if p.directFallbackActive() {
			p.serveDirect(w, r, host, port)
			return
		}
		if p.serveTunnel(w, r, net.JoinHostPort(host, port)) {
			return
		}
		p.serveDirect(w, r, host, port)
		return
	}
	p.serveDirect(w, r, host, port)
}

func (p *Proxy) authorized(r *http.Request) bool {
	value := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	if len(value) < 6 || !strings.EqualFold(value[:6], "Basic ") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value[6:]))
	if err != nil {
		return false
	}
	want := []byte(p.username + ":" + p.password)
	return len(raw) == len(want) && subtle.ConstantTimeCompare(raw, want) == 1
}

// serveTunnel returns false only when setup failed before the client response
// began and direct fallback is enabled. Established streams are never migrated.
func (p *Proxy) serveTunnel(w http.ResponseWriter, r *http.Request, target string) bool {
	token, err := p.nextToken(r.Context())
	if err != nil {
		return p.handleTunnelSetupFailure(w)
	}
	headers := http.Header{"X-Geo-Egress-Token": []string{token.Token}}
	ws, response, err := p.cfg.websocketDialer.DialContext(r.Context(), token.WSURL, headers)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return p.handleTunnelSetupFailure(w)
	}
	p.track(ws, true)
	defer p.track(ws, false)
	defer ws.Close()
	first, _ := json.Marshal(struct {
		Target string `json:"target"`
	}{Target: target})
	if err := ws.WriteMessage(websocket.TextMessage, first); err != nil {
		return p.handleTunnelSetupFailure(w)
	}
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	kind, ready, err := ws.ReadMessage()
	if err != nil || kind != websocket.TextMessage || string(ready) != `{"ready":true}` {
		return p.handleTunnelSetupFailure(w)
	}
	_ = ws.SetReadDeadline(time.Time{})
	if r.Method != http.MethodConnect {
		stream := &websocketStream{conn: ws, proxy: p, idle: p.cfg.IdleTimeout}
		p.relayHTTP(w, r, stream, stream)
		return true
	}
	client, buffered, err := hijack(w)
	if err != nil {
		return true
	}
	p.track(client, true)
	defer p.track(client, false)
	defer client.Close()
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return true
	}
	if err := buffered.Flush(); err != nil {
		return true
	}
	p.bridgeWebSocket(client, buffered.Reader, ws)
	return true
}

func (p *Proxy) handleTunnelSetupFailure(w http.ResponseWriter) bool {
	if p.cfg.AllowDirectFallback {
		p.fallbackUntil.Store(time.Now().Add(p.cfg.FallbackPause).UnixNano())
		return false
	}
	http.Error(w, "cloud egress unavailable", http.StatusBadGateway)
	return true
}

func (p *Proxy) directFallbackActive() bool {
	return p.cfg.AllowDirectFallback && time.Now().UnixNano() < p.fallbackUntil.Load()
}

// Probe verifies that the complete local-proxy -> websocket -> locked cloud
// egress -> platform TCP path is usable before Chrome is launched. It sends no
// HTTP request to the platform and closes immediately after CONNECT succeeds.
func (p *Proxy) Probe(ctx context.Context, rawOrigin string) error {
	if p == nil || p.closed.Load() {
		return errors.New("egress proxy is closed")
	}
	origin, err := url.Parse(strings.TrimSpace(rawOrigin))
	if err != nil || origin.User != nil || origin.Hostname() == "" ||
		(origin.Scheme != "https" && origin.Scheme != "http") {
		return errors.New("invalid egress probe origin")
	}
	host := normalizeHost(origin.Hostname())
	if host == "" || !p.isAllowedHost(host) {
		return errors.New("egress probe origin is not allowed")
	}
	port := origin.Port()
	if port == "" {
		if origin.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if port != "80" && port != "443" {
		return errors.New("egress probe port is not allowed")
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", p.listener.Addr().String())
	if err != nil {
		return errors.New("connect local egress proxy failed")
	}
	defer conn.Close()
	deadline := time.Now().Add(20 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	_ = conn.SetDeadline(deadline)
	target := net.JoinHostPort(host, port)
	auth := base64.StdEncoding.EncodeToString([]byte(p.username + ":" + p.password))
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", target, target, auth); err != nil {
		return errors.New("write egress probe failed")
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return errors.New("read egress probe failed")
	}
	if response.StatusCode != http.StatusOK {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		return fmt.Errorf("egress probe status %d", response.StatusCode)
	}
	return nil
}

func (p *Proxy) nextToken(ctx context.Context) (Token, error) {
	var (
		token Token
		err   error
	)
	if p.cfg.TokenSource != nil {
		token, err = p.cfg.TokenSource(ctx)
		if err != nil {
			return Token{}, errors.New("cloud egress authorization failed")
		}
	} else {
		token = Token{Token: p.cfg.Token, WSURL: p.cfg.WSURL, ExpiresAt: p.cfg.ExpiresAt}
	}
	if strings.TrimSpace(token.Token) == "" || token.ExpiresAt.IsZero() || !token.ExpiresAt.After(time.Now()) {
		return Token{}, errors.New("cloud egress authorization expired")
	}
	if err := validateWSURL(token.WSURL, p.cfg.SessionID); err != nil {
		return Token{}, err
	}
	return token, nil
}

func (p *Proxy) serveDirect(w http.ResponseWriter, r *http.Request, host, port string) {
	upstream, err := p.dialPublic(r.Context(), host, port)
	if err != nil {
		http.Error(w, "public resource unavailable", http.StatusBadGateway)
		return
	}
	p.track(upstream, true)
	defer p.track(upstream, false)
	defer upstream.Close()
	upstream = &deadlineConn{Conn: upstream, idle: p.cfg.IdleTimeout}
	if r.Method != http.MethodConnect {
		p.relayHTTP(
			w,
			r,
			&limitedWriter{dst: upstream, proxy: p},
			&limitedReader{src: upstream, proxy: p},
		)
		return
	}
	client, buffered, err := hijack(w)
	if err != nil {
		return
	}
	p.track(client, true)
	defer p.track(client, false)
	defer client.Close()
	client = &deadlineConn{Conn: client, idle: p.cfg.IdleTimeout}
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	p.bridgeTCP(client, buffered.Reader, upstream)
}

func (p *Proxy) relayHTTP(w http.ResponseWriter, r *http.Request, upstreamWriter io.Writer, upstreamReader io.Reader) {
	stripProxyHeaders(r.Header)
	r.RequestURI = ""
	r.Close = true
	if err := r.Write(upstreamWriter); err != nil {
		http.Error(w, "proxy request failed", http.StatusBadGateway)
		return
	}
	response, err := http.ReadResponse(bufio.NewReader(upstreamReader), r)
	if err != nil {
		http.Error(w, "proxy response failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	stripHopHeaders(response.Header)
	for key, values := range response.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (p *Proxy) bridgeTCP(client net.Conn, clientReader io.Reader, upstream net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(&limitedWriter{dst: upstream, proxy: p}, &deadlineReader{src: clientReader, conn: client, idle: p.cfg.IdleTimeout})
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(&limitedWriter{dst: client, proxy: p}, upstream)
		done <- struct{}{}
	}()
	<-done
}

func (p *Proxy) bridgeWebSocket(client net.Conn, clientReader io.Reader, ws *websocket.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		buffer := make([]byte, 32<<10)
		for {
			_ = client.SetReadDeadline(time.Now().Add(p.cfg.IdleTimeout))
			n, err := clientReader.Read(buffer)
			if n > 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(p.cfg.IdleTimeout))
				if p.consume(int64(n)) != nil || ws.WriteMessage(websocket.BinaryMessage, buffer[:n]) != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	go func() {
		for {
			_ = ws.SetReadDeadline(time.Now().Add(p.cfg.IdleTimeout))
			kind, reader, err := ws.NextReader()
			if err != nil {
				break
			}
			if kind != websocket.BinaryMessage {
				break
			}
			if _, err := io.Copy(&limitedWriter{dst: client, proxy: p}, reader); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done
}

func (p *Proxy) validatePublicTarget(ctx context.Context, host, port string) error {
	if port != "80" && port != "443" {
		return errors.New("port is not allowed")
	}
	if net.ParseIP(host) != nil {
		return errors.New("IP literal is not allowed")
	}
	addresses, err := p.cfg.lookupIP(ctx, host)
	if err != nil || len(addresses) == 0 {
		return errors.New("target DNS lookup failed")
	}
	for _, item := range addresses {
		address, ok := netip.AddrFromSlice(item.IP)
		if !ok || !p.allowedAddress(address.Unmap()) {
			return errors.New("target resolved to a non-public address")
		}
	}
	return nil
}

func (p *Proxy) dialPublic(ctx context.Context, host, port string) (net.Conn, error) {
	addresses, err := p.cfg.lookupIP(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("target DNS lookup failed")
	}
	var lastErr error
	for _, item := range addresses {
		address, ok := netip.AddrFromSlice(item.IP)
		if !ok {
			return nil, errors.New("target resolved to an invalid address")
		}
		address = address.Unmap()
		if !p.allowedAddress(address) {
			return nil, errors.New("target resolved to a non-public address")
		}
		conn, err := p.cfg.dialContext(ctx, "tcp", net.JoinHostPort(address.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Local DNS proxies such as Clash return RFC 2544 benchmarking addresses for
// public hostnames and intercept the subsequent local TCP connection. Accept
// only that narrow fake-IP range in direct-only desktop mode; cloud tunnels
// and all private, loopback, and link-local targets remain blocked.
func (p *Proxy) allowedAddress(address netip.Addr) bool {
	return isPublicAddress(address) ||
		(p.cfg.DirectOnly && netip.MustParsePrefix("198.18.0.0/15").Contains(address))
}

func (p *Proxy) isAllowedHost(host string) bool {
	host = normalizeHost(host)
	for _, allowed := range p.allowed {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func (p *Proxy) consume(count int64) error {
	if count <= 0 {
		return nil
	}
	if p.bytesUsed.Add(count) > p.cfg.MaxBytes {
		return errors.New("egress traffic limit exceeded")
	}
	return nil
}

func (p *Proxy) track(closer io.Closer, add bool) {
	if closer == nil {
		return
	}
	p.mu.Lock()
	if add {
		p.active[closer] = struct{}{}
	} else {
		delete(p.active, closer)
	}
	p.mu.Unlock()
}

func requestTarget(r *http.Request) (string, string, error) {
	value := r.Host
	if r.Method != http.MethodConnect && r.URL != nil && r.URL.Host != "" {
		value = r.URL.Host
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		host = value
		if r.Method == http.MethodConnect {
			return "", "", err
		}
		if r.URL != nil && strings.EqualFold(r.URL.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	host = normalizeHost(host)
	if host == "" || strings.ContainsAny(host, " /\\\t\r\n") {
		return "", "", errors.New("invalid host")
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || parsedPort < 1 || parsedPort > 65535 {
		return "", "", errors.New("invalid port")
	}
	return host, strconv.Itoa(parsedPort), nil
}

func normalizeAllowedOrigins(origins []string) ([]string, error) {
	seen := make(map[string]struct{}, len(origins))
	result := make([]string, 0, len(origins))
	for _, raw := range origins {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
			return nil, errors.New("allowed origins contain an invalid origin")
		}
		if parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, errors.New("allowed origins must not contain paths or queries")
		}
		host := normalizeHost(parsed.Hostname())
		if host == "" || net.ParseIP(host) != nil {
			return nil, errors.New("allowed origins must use DNS hostnames")
		}
		if _, ok := seen[host]; !ok {
			seen[host] = struct{}{}
			result = append(result, host)
		}
	}
	return result, nil
}

func normalizeHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return ""
	}
	return ascii
}

func validateWSURL(raw, sessionID string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "wss" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("invalid secure egress websocket URL")
	}
	wantPath := "/api/v1/desktop/egress/" + url.PathEscape(sessionID) + "/ws"
	if parsed.EscapedPath() != wantPath || parsed.RawQuery != "" {
		return errors.New("egress websocket URL does not match the session")
	}
	return nil
}

func randomCredential() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func isPublicAddress(address netip.Addr) bool {
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	for _, prefix := range blocked {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func hijack(w http.ResponseWriter) (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("proxy connection cannot be hijacked")
	}
	return hijacker.Hijack()
}

func stripProxyHeaders(header http.Header) {
	stripHopHeaders(header)
	header.Del("Proxy-Authorization")
	header.Del("Proxy-Connection")
}

func stripHopHeaders(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, key := range strings.Split(value, ",") {
			header.Del(strings.TrimSpace(key))
		}
	}
	for _, key := range []string{
		"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		header.Del(key)
	}
}

type deadlineConn struct {
	net.Conn
	idle time.Duration
}

func (c *deadlineConn) Read(buffer []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(buffer)
}

func (c *deadlineConn) Write(buffer []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idle))
	return c.Conn.Write(buffer)
}

type deadlineReader struct {
	src  io.Reader
	conn net.Conn
	idle time.Duration
}

func (r *deadlineReader) Read(buffer []byte) (int, error) {
	_ = r.conn.SetReadDeadline(time.Now().Add(r.idle))
	return r.src.Read(buffer)
}

type limitedWriter struct {
	dst   io.Writer
	proxy *Proxy
}

type limitedReader struct {
	src   io.Reader
	proxy *Proxy
}

func (r *limitedReader) Read(buffer []byte) (int, error) {
	n, err := r.src.Read(buffer)
	if n > 0 {
		if limitErr := r.proxy.consume(int64(n)); limitErr != nil {
			return 0, limitErr
		}
	}
	return n, err
}

func (w *limitedWriter) Write(buffer []byte) (int, error) {
	if err := w.proxy.consume(int64(len(buffer))); err != nil {
		return 0, err
	}
	return w.dst.Write(buffer)
}

type websocketStream struct {
	conn  *websocket.Conn
	proxy *Proxy
	idle  time.Duration
	frame io.Reader
}

func (s *websocketStream) Write(buffer []byte) (int, error) {
	if err := s.proxy.consume(int64(len(buffer))); err != nil {
		return 0, err
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(s.idle))
	if err := s.conn.WriteMessage(websocket.BinaryMessage, buffer); err != nil {
		return 0, err
	}
	return len(buffer), nil
}

func (s *websocketStream) Read(buffer []byte) (int, error) {
	for {
		for s.frame == nil {
			_ = s.conn.SetReadDeadline(time.Now().Add(s.idle))
			kind, reader, err := s.conn.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("cloud egress sent a non-binary stream frame")
			}
			s.frame = reader
		}
		n, err := s.frame.Read(buffer)
		if errors.Is(err, io.EOF) {
			s.frame = nil
		}
		if n > 0 {
			if limitErr := s.proxy.consume(int64(n)); limitErr != nil {
				return 0, limitErr
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return n, err
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
	}
}
