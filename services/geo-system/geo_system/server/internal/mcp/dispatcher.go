package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

const portalAPIPrefix = "/api/v1/portal"

// Dispatcher invokes portal HTTP endpoints in-process against the existing Gin engine
// so every MCP tool call passes through the exact same Auth, PortalReadOnlyGuard,
// TenantGate, StorefrontGate, and CertVerifiedGate middlewares.
type Dispatcher struct {
	engine *gin.Engine
}

// NewDispatcher creates a Dispatcher bound to a Gin engine.
func NewDispatcher(engine *gin.Engine) *Dispatcher {
	return &Dispatcher{engine: engine}
}

// CallPortal dispatches an HTTP request to `/api/v1/portal<portalPath>` through the Gin engine.
// It enforces strict path sanitization, blocks forbidden self-bootstrap and interactive WebSocket
// viewer routes, copies caller auth headers, attaches `X-Request-Source: mcp`, and forwards
// `Idempotency-Key` when provided.
func (d *Dispatcher) CallPortal(
	ctx context.Context,
	srcReq *http.Request,
	method string,
	portalPath string,
	query map[string]string,
	body any,
	idempotencyKey string,
) (int, []byte, error) {
	if d == nil || d.engine == nil {
		return 0, nil, errors.New("mcp dispatcher is not initialized")
	}

	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	switch upperMethod {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return 0, nil, fmt.Errorf("unsupported HTTP method %q: must be GET, POST, PUT, PATCH, or DELETE", method)
	}

	fullPath, err := sanitizePortalPath(portalPath)
	if err != nil {
		return 0, nil, err
	}

	targetURL := fullPath
	if len(query) > 0 {
		q := url.Values{}
		for k, v := range query {
			if strings.TrimSpace(k) == "" {
				continue
			}
			q.Set(k, v)
		}
		if encoded := q.Encode(); encoded != "" {
			targetURL = fullPath + "?" + encoded
		}
	}

	var bodyReader io.Reader
	hasBody := false
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
		hasBody = true
	}

	req, err := http.NewRequestWithContext(ctx, upperMethod, targetURL, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("build internal portal request: %w", err)
	}

	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-Source", "mcp")

	if srcReq != nil {
		for _, h := range []string{"Authorization", "X-API-Key", "Cookie"} {
			if v := srcReq.Header.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		if req.Header.Get("Authorization") == "" && req.Header.Get("X-API-Key") == "" && srcReq.URL != nil {
			if qKey := strings.TrimSpace(srcReq.URL.Query().Get("api_key")); qKey != "" {
				req.Header.Set("X-API-Key", qKey)
			}
		}
		if srcReq.Host != "" {
			req.Host = srcReq.Host
		}
		if srcReq.RemoteAddr != "" {
			req.RemoteAddr = srcReq.RemoteAddr
		}
	}

	if key := strings.TrimSpace(idempotencyKey); key != "" {
		req.Header.Set("Idempotency-Key", key)
	}

	rec := httptest.NewRecorder()
	d.engine.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes(), nil
}

// sanitizePortalPath validates and normalizes a portal path into `/api/v1/portal/<clean>`.
func sanitizePortalPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("portal path is required")
	}

	// Reject control characters and backslashes.
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "", errors.New("invalid characters in portal path")
		}
	}

	// Reject query smuggling or fragment injection in path.
	if strings.ContainsAny(p, "?#") {
		return "", errors.New("portal path must not contain query string '?' or fragment '#'")
	}

	// Reject raw or percent-encoded path traversal / double slashes.
	lower := strings.ToLower(p)
	if strings.Contains(p, "..") ||
		strings.Contains(p, "//") ||
		strings.Contains(lower, "%2e") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%5c") ||
		strings.Contains(lower, "%00") {
		return "", errors.New("path traversal or double slash is forbidden in portal path")
	}

	// Strip optional `/api/v1/portal` prefix if caller passed it.
	if p == portalAPIPrefix {
		return "", errors.New("portal path must specify a resource under /api/v1/portal")
	}
	if strings.HasPrefix(p, portalAPIPrefix+"/") {
		p = strings.TrimPrefix(p, portalAPIPrefix)
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}

	// Re-check after normalization in case prefix stripping exposed traversal or empty segments.
	if strings.Contains(p, "..") || strings.Contains(p, "//") {
		return "", errors.New("invalid normalized portal path")
	}

	// Trim trailing slash (except root, which is disallowed anyway).
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" {
		return "", errors.New("portal path cannot be empty")
	}

	// Check every path segment for "." or "..".
	for _, seg := range strings.Split(trimmed[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid path segment in portal path")
		}
	}

	fullPath := portalAPIPrefix + trimmed

	// Block self-bootstrap API key management endpoints from MCP.
	if trimmed == "/api-keys" || strings.HasPrefix(trimmed, "/api-keys/") {
		return "", errors.New("forbidden portal path: /api-keys management is not accessible via MCP")
	}

	// Block WebSocket / interactive browser viewer endpoints.
	if strings.HasSuffix(trimmed, "/viewer") {
		return "", errors.New("forbidden portal path: interactive WebSocket viewer endpoints are not accessible via MCP")
	}

	return fullPath, nil
}
