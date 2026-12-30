package mcp

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const (
	serverName         = "geo-portal-mcp"
	headerMcpSessionID = "Mcp-Session-Id"
)

// Handler serves the MCP Streamable HTTP (2025-03-26) endpoint (`/mcp/v1`).
type Handler struct {
	dispatcher    *Dispatcher
	registry      *ToolRegistry
	serverVersion string
}

// NewHandler creates an MCP Streamable HTTP handler backed by the in-process Gin engine.
func NewHandler(engine *gin.Engine, serverVersion string) *Handler {
	if strings.TrimSpace(serverVersion) == "" {
		serverVersion = "1.0.0"
	}
	return &Handler{
		dispatcher:    NewDispatcher(engine),
		registry:      NewToolRegistry(),
		serverVersion: serverVersion,
	}
}

// HandlePost processes JSON-RPC 2.0 single requests and batch arrays per MCP Streamable HTTP.
func (h *Handler) HandlePost(c *gin.Context) {
	claims := middleware.MustClaims(c)
	isReadOnly := jwt.Role(claims.Role) == jwt.RoleOrgUser
	modules := parseModulesParam(c.Query("modules"))

	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20)) // 4 MiB guard
	if err != nil {
		c.JSON(http.StatusOK, NewRPCError(nil, CodeParseError, "failed to read request body", err.Error()))
		return
	}
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		c.JSON(http.StatusOK, NewRPCError(nil, CodeInvalidRequest, "empty request body", nil))
		return
	}

	tctx := ToolContext{
		Ctx:        c.Request.Context(),
		SrcReq:     c.Request,
		Dispatcher: h.dispatcher,
		IsReadOnly: isReadOnly,
	}

	// JSON-RPC 2.0 batch array support.
	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			c.JSON(http.StatusOK, NewRPCError(nil, CodeParseError, "invalid JSON batch", err.Error()))
			return
		}
		if len(batch) == 0 {
			c.JSON(http.StatusOK, NewRPCError(nil, CodeInvalidRequest, "empty JSON-RPC batch", nil))
			return
		}
		responses := make([]RPCResponse, 0, len(batch))
		for _, item := range batch {
			resp, isNotif, sessionID := h.dispatchOne(tctx, modules, item)
			if sessionID != "" {
				c.Header(headerMcpSessionID, sessionID)
			}
			if !isNotif {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			c.Status(http.StatusAccepted)
			return
		}
		c.JSON(http.StatusOK, responses)
		return
	}

	// Single JSON-RPC 2.0 request.
	resp, isNotif, sessionID := h.dispatchOne(tctx, modules, trimmed)
	if sessionID != "" {
		c.Header(headerMcpSessionID, sessionID)
	}
	if isNotif {
		c.Status(http.StatusAccepted)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// HandleGet returns 405 Method Not Allowed with Allow: POST, DELETE per MCP Streamable HTTP 2025-03-26
// when the server does not offer unsolicited server-initiated SSE streams.
func (h *Handler) HandleGet(c *gin.Context) {
	c.Header("Allow", "POST, DELETE")
	c.JSON(http.StatusMethodNotAllowed, gin.H{
		"error": "server does not open unsolicited SSE streams on GET; use POST for JSON-RPC requests",
	})
}

// HandleDelete terminates a stateless MCP session cleanly with 204 No Content.
func (h *Handler) HandleDelete(c *gin.Context) {
	c.Status(http.StatusNoContent)
}

func (h *Handler) dispatchOne(tctx ToolContext, modules []string, raw json.RawMessage) (RPCResponse, bool, string) {
	var req RPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return NewRPCError(nil, CodeParseError, "invalid JSON-RPC request", err.Error()), false, ""
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return NewRPCError(req.ID, CodeInvalidRequest, "jsonrpc must be '2.0' and method is required", nil), false, ""
	}

	// Notifications carry no ID and expect 202 Accepted without a JSON-RPC response body.
	if req.IsNotification() {
		return RPCResponse{}, true, ""
	}

	switch req.Method {
	case "initialize":
		sessionID := newSessionID()
		res := InitializeResult{
			ProtocolVersion: ProtocolVersion,
			Capabilities: Capabilities{
				Tools:     &ToolsCapability{ListChanged: false},
				Resources: &ResourcesCapability{Subscribe: false, ListChanged: false},
				Prompts:   &PromptsCapability{ListChanged: false},
			},
			ServerInfo: ServerInfo{
				Name:    serverName,
				Version: h.serverVersion,
			},
			Instructions: "GEO Portal MCP Server: use Layer 1 semantic tools for common tasks, or portal_discover_endpoints + portal_call_api for long-tail Portal APIs. Always check existing records and pass idempotency_key before high-risk publish or order actions.",
		}
		return NewRPCResult(req.ID, res), false, sessionID

	case "ping":
		return NewRPCResult(req.ID, map[string]any{}), false, ""

	case "tools/list":
		tools := h.registry.ListTools(modules, tctx.IsReadOnly)
		return NewRPCResult(req.ID, ListToolsResult{Tools: tools}), false, ""

	case "tools/call":
		var params CallToolParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return NewRPCError(req.ID, CodeInvalidParams, "invalid tools/call params", err.Error()), false, ""
			}
		}
		if strings.TrimSpace(params.Name) == "" {
			return NewRPCError(req.ID, CodeInvalidParams, "tool name is required", nil), false, ""
		}
		result, found := h.registry.ExecuteTool(tctx, params.Name, params.Arguments)
		if !found {
			return NewRPCError(req.ID, CodeInvalidParams, "unknown tool: "+params.Name, nil), false, ""
		}
		return NewRPCResult(req.ID, result), false, ""

	case "resources/list":
		return NewRPCResult(req.ID, ListResourcesResult{Resources: ListResources()}), false, ""

	case "resources/read":
		var params ReadResourceParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return NewRPCError(req.ID, CodeInvalidParams, "invalid resources/read params", err.Error()), false, ""
			}
		}
		if strings.TrimSpace(params.URI) == "" {
			return NewRPCError(req.ID, CodeInvalidParams, "resource uri is required", nil), false, ""
		}
		res, errCode, err := ReadResource(tctx, params.URI)
		if err != nil {
			return NewRPCError(req.ID, errCode, err.Error(), nil), false, ""
		}
		return NewRPCResult(req.ID, res), false, ""

	case "prompts/list":
		return NewRPCResult(req.ID, ListPromptsResult{Prompts: ListPrompts()}), false, ""

	case "prompts/get":
		var params GetPromptParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return NewRPCError(req.ID, CodeInvalidParams, "invalid prompts/get params", err.Error()), false, ""
			}
		}
		if strings.TrimSpace(params.Name) == "" {
			return NewRPCError(req.ID, CodeInvalidParams, "prompt name is required", nil), false, ""
		}
		res, errCode, err := GetPrompt(params.Name, params.Arguments)
		if err != nil {
			return NewRPCError(req.ID, errCode, err.Error(), nil), false, ""
		}
		return NewRPCResult(req.ID, res), false, ""

	default:
		return NewRPCError(req.ID, CodeMethodNotFound, "method not found: "+req.Method, nil), false, ""
	}
}

func parseModulesParam(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.ToLower(strings.TrimSpace(p)); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "mcp-session-fallback"
	}
	return "mcp_" + hex.EncodeToString(b[:])
}
