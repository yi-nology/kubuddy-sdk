// Package mcp 是 kubuddy MCP 端点（POST /mcp）的 Go 客户端。
//
// 协议对齐服务端的 Spring AI STREAMABLE 实现（协议版本 2025-03-26）：
//   - 鉴权只认机器 API Key（Authorization: Bearer <AK>.<SK>），JWT 一律 401；
//   - initialize 返回 application/json，并在响应头带 Mcp-Session-Id；
//   - 其余 method 必须带 Mcp-Session-Id 与 Accept: text/event-stream 或 application/json，
//     响应体是 SSE 帧（id:<session> / event:message / data:<json>）；
//   - 工具可见性由服务端按用户白名单 → RBAC → capability → 审批门裁剪。
//
// 最小示例：
//
//	cli, err := mcp.NewClient(
//		mcp.WithBaseURL("http://kubuddy:9090"),
//		mcp.WithAccessKey("AK", "SK"),
//	)
//	if err != nil { ... }
//	tools, err := cli.ListTools(ctx)
//	res, err := cli.CallTool(ctx, "list_clusters", map[string]any{})
//	if err != nil { ... }
//	if res.IsError { ... }
//	fmt.Println(res.Text())
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/oekit/pkg/httpjson"
	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/kubuddy-sdk/go/internal/sdkhttp"
)

const (
	// DefaultBaseURL 是 kubuddy 主端口默认地址（MCP 与 REST 同端口）。
	DefaultBaseURL = "http://127.0.0.1:9090"
	// DefaultPath 是 MCP 端点路径。
	DefaultPath = "/mcp"
	// DefaultTimeout 是单次 HTTP 请求默认超时；阻塞型工具（如等待审批）请用 WithTimeout 放大。
	DefaultTimeout = 60 * time.Second
	// DefaultUserAgent 是默认 User-Agent。
	DefaultUserAgent = sdkhttp.UserAgent
	// DefaultMaxResponseBytes 是单个响应体读取上限（超限返回 ErrResponseTooLarge）。
	DefaultMaxResponseBytes int64 = 64 << 20
	// ProtocolVersion 是客户端在 initialize 中声明的 MCP 协议版本。
	ProtocolVersion = "2025-03-26"
	// SessionIDHeader 是承载 MCP 会话 ID 的请求 / 响应头。
	SessionIDHeader = "Mcp-Session-Id"
)

// 哨兵错误（*HTTPError 实现 Unwrap，可用 errors.Is 判断）。
var (
	ErrMissingAccessKey = errors.New("mcp: access key is required (WithAccessKey)")
	ErrUnauthorized     = errors.New("mcp: unauthorized")
	ErrForbidden        = errors.New("mcp: forbidden")
	ErrSessionNotFound  = errors.New("mcp: session not found")
	ErrResponseTooLarge = errors.New("mcp: response body exceeds limit")
)

// ClientInfo 是 initialize 请求里的 clientInfo（服务端用它记录计划的 client_name）。
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ServerInfo 是 initialize 响应里的 serverInfo。
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeResult 是 initialize 的结果。
type InitializeResult struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    json.RawMessage `json:"capabilities,omitempty"`
	ServerInfo      ServerInfo      `json:"serverInfo"`
}

// Tool 是 tools/list 返回的一个工具声明。
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// Content 是 tools/call 结果 content 数组里的一项（常见是 {type:"text",text:"..."}）。
type Content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// CallToolResult 是 tools/call 的结果。
// IsError 是服务端显式声明的工具级错误（isError=true），不是协议错误。
// 注意：服务端多数工具失败（通用工具错误、审批门拦截、能力门隐藏）实际返回
// isError=false + 正文 JSON {"success":false,...}；CallTool/CallToolJSON 会同时识别两种形态
// 并返回 *ToolError（*CallToolResult 仍可读取原始 Content/IsError）。
// 未知工具返回 JSON-RPC error -32602（*RPCError），不是 success:false 信封。
type CallToolResult struct {
	Content           []Content       `json:"content"`
	IsError           bool            `json:"isError,omitempty"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
}

// Text 拼接所有 text content（换行分隔）。
func (r *CallToolResult) Text() string {
	if r == nil {
		return ""
	}
	parts := make([]string, 0, len(r.Content))
	for _, c := range r.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// RPCError 是 JSON-RPC 2.0 错误对象（协议级错误，如 -32602 未知工具、-32001 未认证）。
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error 实现 error。
func (e *RPCError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("mcp: rpc error %d: %s (%s)", e.Code, e.Message, string(e.Data))
	}
	return fmt.Sprintf("mcp: rpc error %d: %s", e.Code, e.Message)
}

// HTTPError 是 MCP 端点的非 2xx 响应（401 / 400 / 404 等）。
type HTTPError struct {
	StatusCode int
	Message    string
	RequestID  string
	Body       []byte
}

// Error 实现 error。
func (e *HTTPError) Error() string {
	msg := fmt.Sprintf("mcp: HTTP %d", e.StatusCode)
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// Unwrap 把常见状态映射为哨兵错误。
func (e *HTTPError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		if strings.Contains(e.Message, "Session not found") {
			return ErrSessionNotFound
		}
	}
	return nil
}

type config struct {
	baseURL          *url.URL
	accessKey        string
	secretKey        string
	httpClient       *http.Client
	timeout          time.Duration
	userAgent        string
	clientInfo       ClientInfo
	maxResponseBytes int64
}

// Option 配置 Client。
type Option func(*config) error

// WithBaseURL 设置 kubuddy 主端口地址（默认 DefaultBaseURL）。
func WithBaseURL(raw string) Option {
	return func(c *config) error {
		u, err := parseBaseURL(raw)
		if err != nil {
			return fmt.Errorf("mcp: invalid base URL: %w", err)
		}
		c.baseURL = u
		return nil
	}
}

// WithAccessKey 设置机器身份凭据（<AK>.<SK>）。服务端 MCP 面只认它，JWT 一律 401。
func WithAccessKey(accessKey, secretKey string) Option {
	return func(c *config) error {
		if err := validateKeyPart("access key", accessKey); err != nil {
			return fmt.Errorf("mcp: %w", err)
		}
		if err := validateKeyPart("secret key", secretKey); err != nil {
			return fmt.Errorf("mcp: %w", err)
		}
		c.accessKey = accessKey
		c.secretKey = secretKey
		return nil
	}
}

// WithHTTPClient 使用自定义 http.Client（设置后 WithTimeout 不再生效）。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) error {
		if hc == nil {
			return errors.New("mcp: http client is nil")
		}
		c.httpClient = hc
		return nil
	}
}

// WithTimeout 设置单次请求超时（默认 DefaultTimeout）。
func WithTimeout(d time.Duration) Option {
	return func(c *config) error {
		if d <= 0 {
			return errors.New("mcp: timeout must be positive")
		}
		c.timeout = d
		return nil
	}
}

// WithMaxResponseBytes 设置单响应体读取上限（默认 DefaultMaxResponseBytes）。
func WithMaxResponseBytes(n int64) Option {
	return func(c *config) error {
		if n <= 0 {
			return errors.New("mcp: max response bytes must be positive")
		}
		c.maxResponseBytes = n
		return nil
	}
}

// WithUserAgent 设置 User-Agent。
func WithUserAgent(ua string) Option {
	return func(c *config) error {
		c.userAgent = strings.TrimSpace(ua)
		return nil
	}
}

// WithClientInfo 设置 initialize 的 clientInfo（服务端用于变更计划的 client_name 与审计）。
func WithClientInfo(name, version string) Option {
	return func(c *config) error {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return errors.New("mcp: client name is required")
		}
		c.clientInfo = ClientInfo{Name: trimmed, Version: strings.TrimSpace(version)}
		return nil
	}
}

// Client 是 kubuddy MCP 客户端；并发安全，内部维护单个 MCP 会话。
type Client struct {
	endpoint         string
	accessKey        string
	httpClient       *http.Client
	userAgent        string
	clientInfo       ClientInfo
	nextID           atomic.Int64
	mu               sync.Mutex
	current          *session
	pending          *handshake
	maxResponseBytes int64
}

// NewClient 构造 MCP 客户端（access key 必填）。
func NewClient(opts ...Option) (*Client, error) {
	base, err := parseBaseURL(DefaultBaseURL)
	if err != nil {
		return nil, err
	}
	cfg := &config{
		baseURL:          base,
		timeout:          DefaultTimeout,
		userAgent:        DefaultUserAgent,
		clientInfo:       ClientInfo{Name: "kubuddy-sdk", Version: sdkhttp.Version},
		maxResponseBytes: DefaultMaxResponseBytes,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(cfg); err != nil {
			return nil, err
		}
	}
	if cfg.accessKey == "" || cfg.secretKey == "" {
		return nil, ErrMissingAccessKey
	}
	hc := cfg.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: cfg.timeout}
	}
	return &Client{
		endpoint:         strings.TrimRight(cfg.baseURL.String(), "/") + DefaultPath,
		accessKey:        cfg.accessKey + "." + cfg.secretKey,
		httpClient:       sdkhttp.SameOrigin(hc),
		userAgent:        cfg.userAgent,
		clientInfo:       cfg.clientInfo,
		maxResponseBytes: cfg.maxResponseBytes,
	}, nil
}

// Initialize 建立 MCP 会话（initialize + notifications/initialized）。
// 已建立会话时直接返回缓存结果；会话失效时由调用路径自动重建（也可手动 ResetSession）。
func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	session, err := c.acquire(ctx)
	if err != nil {
		return nil, err
	}
	result := session.result
	result.Capabilities = bytes.Clone(result.Capabilities)
	return &result, nil
}

// ResetSession 丢弃当前会话和正在建立的会话，下一次调用自动重新 initialize。
func (c *Client) ResetSession() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = nil
	if c.pending != nil {
		close(c.pending.done)
		c.pending = nil
	}
}

// SessionID 返回当前会话 ID（未建立会话时为空串）。
func (c *Client) SessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return ""
	}
	return c.current.id
}

// Ping 调用 MCP ping。
func (c *Client) Ping(ctx context.Context) error {
	return c.call(ctx, "ping", map[string]any{}, nil)
}

// ListTools 返回当前凭据可见的工具清单（服务端按 RBAC / capability / 审批门裁剪后的子集）。
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var res struct {
		Tools []Tool `json:"tools"`
	}
	if err := c.call(ctx, "tools/list", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool 调用一个 MCP 工具。args 为 nil 时发送空对象。
//
// 工具级失败会同时返回非 nil 的 *CallToolResult 与 *ToolError：
//   - result.isError=true（如变更计划工具错误）；或
//   - result.isError=false 但正文 JSON 为 {"success":false,...}（通用工具错误 / 审批门 / 能力门）。
//
// 协议 / 传输 / JSON-RPC 错误（如未知工具 -32602）返回 error 且 result 为 nil。
func (c *Client) CallTool(ctx context.Context, name string, args any) (*CallToolResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("mcp: tool name is required")
	}
	if args == nil {
		args = map[string]any{}
	}
	var res CallToolResult
	if err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &res); err != nil {
		return nil, err
	}
	if toolErr := toolResultError(&res); toolErr != nil {
		return &res, toolErr
	}
	return &res, nil
}

// ToolError 表示工具级失败（CallToolResult.IsError=true，或正文 JSON 的 success=false 信封）。
// Error() 返回工具正文。
type ToolError struct {
	Text string
}

// toolResultError 识别服务端两种工具级失败形态，返回 nil 表示成功。
func toolResultError(res *CallToolResult) *ToolError {
	if res == nil {
		return nil
	}
	if res.IsError {
		return &ToolError{Text: res.Text()}
	}
	text := res.Text()
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var env struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil || env.Success == nil || *env.Success {
		return nil
	}
	return &ToolError{Text: text}
}

// Error 实现 error。
func (e *ToolError) Error() string {
	if e == nil || e.Text == "" {
		return "mcp: tool returned an error"
	}
	return "mcp: tool error: " + e.Text
}

// CallToolJSON 调用工具并把 text content 按 JSON 解到 out。
// 工具级失败（isError=true 或正文 {"success":false,...}）返回 *ToolError，不覆盖 out；
// 协议 / 传输 / JSON-RPC 错误原样返回；空正文不覆盖 out。
func (c *Client) CallToolJSON(ctx context.Context, name string, args, out any) error {
	res, err := c.CallTool(ctx, name, args)
	if err != nil {
		return err
	}
	text := strings.TrimSpace(res.Text())
	if text == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return fmt.Errorf("mcp: decode %s result text: %w", name, err)
	}
	return nil
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func (r *rpcResponse) idInt() int64 {
	var n int64
	if err := json.Unmarshal(r.ID, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(r.ID, &s); err == nil {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
	}
	return -1
}

func (c *Client) nextRequestID() int64 { return c.nextID.Add(1) }

// A session is immutable once published. Comparing pointers also handles
// servers which reuse a session ID after a restart.
type session struct {
	id     string
	result InitializeResult
}

type handshake struct {
	done chan struct{}
	err  error
}

// Never hold the state lock during I/O. Waiters may have a much shorter
// deadline than the caller establishing the session.
func (c *Client) acquire(ctx context.Context) (*session, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if current := c.current; current != nil {
			c.mu.Unlock()
			return current, nil
		}
		if p := c.pending; p != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.done:
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if p.err != nil && !errors.Is(p.err, context.Canceled) && !errors.Is(p.err, context.DeadlineExceeded) {
					return nil, p.err
				}
				continue
			}
		}
		p := &handshake{done: make(chan struct{})}
		c.pending = p
		c.mu.Unlock()
		established, err := c.establish(ctx)
		c.mu.Lock()
		if c.pending != p {
			// ResetSession invalidated this attempt and notified waiters.
			c.mu.Unlock()
			continue
		}
		c.pending = nil
		c.current = established
		p.err = err
		close(p.done)
		c.mu.Unlock()
		return established, err
	}
}

func (c *Client) establish(ctx context.Context) (*session, error) {
	id := c.nextRequestID()
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      c.clientInfo,
		},
	}
	raw, header, err := c.doRaw(ctx, req, "")
	if err != nil {
		return nil, err
	}
	sid := strings.TrimSpace(header.Get(SessionIDHeader))
	if sid == "" {
		return nil, errors.New("mcp: initialize response missing Mcp-Session-Id header")
	}
	var resp rpcResponse
	if err := decodeRPCResponse(raw, header.Get("Content-Type"), id, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	var initRes InitializeResult
	if err := json.Unmarshal(resp.Result, &initRes); err != nil {
		return nil, fmt.Errorf("mcp: decode initialize result: %w", err)
	}
	// JSON-RPC 通知：无 id，服务端回 202 Accepted（无响应体）。
	if _, _, err := c.doRaw(ctx, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}, sid); err != nil {
		return nil, fmt.Errorf("mcp: send initialized notification: %w", err)
	}
	return &session{id: sid, result: initRes}, nil
}

// call 只对 ping 和 tools/list 自动恢复一次。工具调用可能有副作用，由调用方决定是否重试。
func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	for attempt := range 2 {
		active, err := c.acquire(ctx)
		if err != nil {
			return err
		}
		id := c.nextRequestID()
		req := rpcRequest{JSONRPC: "2.0", ID: &id, Method: method, Params: params}
		raw, header, err := c.doRaw(ctx, req, active.id)
		if err != nil {
			if errors.Is(err, ErrSessionNotFound) {
				c.mu.Lock()
				if c.current == active {
					c.current = nil
				}
				c.mu.Unlock()
				if attempt == 0 && (method == "ping" || method == "tools/list") {
					continue
				}
			}
			return err
		}
		var resp rpcResponse
		if err := decodeRPCResponse(raw, header.Get("Content-Type"), id, &resp); err != nil {
			return err
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out == nil {
			return nil
		}
		trimmed := bytes.TrimSpace(resp.Result)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			return nil
		}
		if err := json.Unmarshal(trimmed, out); err != nil {
			return fmt.Errorf("mcp: decode %s result: %w", method, err)
		}
		return nil
	}
	return errors.New("mcp: session re-initialization did not succeed")
}

func (c *Client) doRaw(ctx context.Context, payload any, sessionID string) ([]byte, http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("mcp: encode request: %w", err)
	}
	rawResp, err := httpjson.DoRaw(ctx, c.httpClient, httpjson.Request{
		Method: http.MethodPost,
		URL:    c.endpoint,
		Body:   body,
		Header: func(h http.Header) {
			h.Set("Content-Type", "application/json")
			h.Set("Accept", "application/json, text/event-stream")
			h.Set("Authorization", "Bearer "+c.accessKey)
			if c.userAgent != "" {
				h.Set("User-Agent", c.userAgent)
			}
			if sessionID != "" {
				h.Set(SessionIDHeader, sessionID)
			}
		},
	}, c.maxResponseBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("mcp: post %s: %w", c.endpoint, err)
	}
	if rawResp.Truncated {
		return nil, rawResp.Header, fmt.Errorf("mcp: response body: %w (limit %d bytes)", ErrResponseTooLarge, c.maxResponseBytes)
	}
	if rawResp.StatusCode < 200 || rawResp.StatusCode >= 300 {
		return nil, rawResp.Header, newHTTPError(rawResp.StatusCode, rawResp.Header.Get("Kb-Request-Id"), rawResp.Body)
	}
	return rawResp.Body, rawResp.Header, nil
}

func newHTTPError(status int, requestID string, body []byte) *HTTPError {
	e := &HTTPError{
		StatusCode: status,
		RequestID:  requestID,
		Body:       append([]byte(nil), body...),
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return e
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err == nil && obj != nil {
		var s string
		if raw, ok := obj["message"]; ok && json.Unmarshal(raw, &s) == nil {
			e.Message = s
		}
		if e.Message == "" {
			if raw, ok := obj["localizedMessage"]; ok && json.Unmarshal(raw, &s) == nil {
				e.Message = s
			}
		}
		if e.Message == "" {
			if raw, ok := obj["error"]; ok {
				if json.Unmarshal(raw, &s) == nil {
					e.Message = s
				} else {
					var rpcErr struct {
						Message string          `json:"message"`
						Data    json.RawMessage `json:"data"`
					}
					if json.Unmarshal(raw, &rpcErr) == nil && rpcErr.Message != "" {
						e.Message = rpcErr.Message
						var dataStr string
						if json.Unmarshal(rpcErr.Data, &dataStr) == nil && dataStr != "" {
							e.Message = rpcErr.Message + ": " + dataStr
						}
					}
				}
			}
		}
		if e.Message == "" {
			e.Message = stringx.TruncEllipsis(string(trimmed), 512)
		}
	}
	return e
}

// decodeRPCResponse 解析 JSON-RPC 响应：initialize/ping 为 application/json，
// 其余方法为 text/event-stream 的单帧 SSE（data:<json>）。
func decodeRPCResponse(raw []byte, contentType string, wantID int64, out *rpcResponse) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("mcp: empty response body")
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		// Notifications and responses for other JSON-RPC IDs can share the
		// stream. Never substitute one for the requested tool result.
		var matched *rpcResponse
		for _, data := range sseDataFrames(raw) {
			var resp rpcResponse
			if json.Unmarshal(data, &resp) != nil || resp.idInt() != wantID {
				continue
			}
			if matched != nil {
				return errors.New("mcp: duplicate response ID in SSE stream")
			}
			matched = &resp
		}
		if matched == nil {
			return errors.New("mcp: no matching JSON-RPC response in SSE stream")
		}
		*out = *matched
	} else if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("mcp: decode JSON-RPC response: %w", err)
	}
	hasError, hasResult := out.Error != nil, len(out.Result) != 0
	if out.JSONRPC != "2.0" || out.idInt() != wantID || hasError == hasResult {
		return errors.New("mcp: invalid or mismatched JSON-RPC response")
	}
	return nil
}

// sseDataFrames 从 SSE 响应体提取所有事件的 data 载荷（多行 data 以换行拼接）。
//
// 响应体已由 maxResponseBytes 限长。直接按行遍历，避免 Scanner 的单行上限截断大工具结果。
func sseDataFrames(raw []byte) [][]byte {
	var frames [][]byte
	var dataLines [][]byte
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		frames = append(frames, bytes.Join(dataLines, []byte("\n")))
		dataLines = nil
	}
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			flush()
			continue
		}
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			dataLines = append(dataLines, bytes.TrimPrefix(value, []byte(" ")))
		}
	}
	flush()
	return frames
}

func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("malformed URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("host is required")
	}
	if u.User != nil {
		return nil, errors.New("userinfo in URL is not supported; use WithAccessKey")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("query or fragment is not allowed")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func validateKeyPart(name, v string) error {
	if v == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.Contains(v, ".") || hasSpaceOrControl(v) {
		return fmt.Errorf("%s must not contain '.', whitespace, or control characters", name)
	}
	return nil
}

func hasSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}
