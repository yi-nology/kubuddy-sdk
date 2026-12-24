package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMCP struct {
	t           *testing.T
	mu          sync.Mutex
	sessions    map[string]bool
	seq         int
	initialized int
	expireOnce  bool
	expired     bool
	authHeader  string
	lastAccept  string
	lastSession string
}

func newFakeMCP(t *testing.T) (*fakeMCP, *httptest.Server) {
	t.Helper()
	f := &fakeMCP{t: t, sessions: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeMCP) initCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initialized
}

func (f *fakeMCP) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != DefaultPath {
		f.t.Errorf("path = %q, want %q", r.URL.Path, DefaultPath)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	auth := r.Header.Get("Authorization")
	accept := r.Header.Get("Accept")
	sid := r.Header.Get(SessionIDHeader)
	f.mu.Lock()
	f.authHeader = auth
	f.lastAccept = accept
	f.mu.Unlock()

	if auth != "Bearer ak_mcp.sk_mcp" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "{\"jsonrpc\":\"2.0\",\"error\":{\"code\":-32001,\"message\":\"Authentication failed\"}}")
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage
		Method string
		Params map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		f.t.Errorf("bad request JSON: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	idStr := strings.TrimSpace(string(req.ID))
	if idStr == "" {
		idStr = "null"
	}

	lowerAccept := strings.ToLower(accept)
	if !strings.Contains(lowerAccept, "text/event-stream") && !strings.Contains(lowerAccept, "application/json") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "{\"message\":\"Invalid Accept headers. Expected TEXT_EVENT_STREAM and APPLICATION_JSON\"}")
		return
	}

	switch req.Method {
	case "initialize":
		f.mu.Lock()
		f.seq++
		newSID := fmt.Sprintf("sess-%d", f.seq)
		f.sessions[newSID] = true
		f.initialized++
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(SessionIDHeader, newSID)
		_, _ = fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-03-26\",\"capabilities\":{},\"serverInfo\":{\"name\":\"kubuddy\",\"version\":\"1.0.0\"}}}", idStr)
		return
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if sid == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "{\"message\":\"Session ID missing\"}")
		return
	}
	f.mu.Lock()
	exists := f.sessions[sid]
	if req.Method == "tools/list" && f.expireOnce && !f.expired {
		f.expired = true
		delete(f.sessions, sid)
		exists = false
	}
	f.lastSession = sid
	f.mu.Unlock()
	if !exists {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "{\"message\":\"Session not found: %s\",\"localizedMessage\":\"Session not found: %s\"}", sid, sid)
		return
	}

	writeSSE := func(payload string) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "id:%s\nevent:message\ndata:%s\n\n", sid, payload)
	}
	switch req.Method {
	case "ping":
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}", idStr)
	case "tools/list":
		writeSSE(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"list_clusters\",\"description\":\"list clusters\",\"inputSchema\":{\"type\":\"object\"}},{\"name\":\"apply_plan\",\"description\":\"apply plan\",\"inputSchema\":{\"type\":\"object\"}}]}}", idStr))
	case "tools/call":
		var name string
		if rawName, ok := req.Params["name"]; ok {
			_ = json.Unmarshal(rawName, &name)
		}
		switch name {
		case "list_clusters":
			args := string(req.Params["arguments"])
			if !strings.Contains(args, "namespace") {
				f.t.Errorf("arguments not forwarded: %s", args)
			}
			writeSSE(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"{\\\"success\\\":true}\"}],\"isError\":false}}", idStr))
		case "fail_tool":
			writeSSE(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"boom\"}],\"isError\":true}}", idStr))
		case "hidden_tool":
			writeSSE(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"{\\\"success\\\":false,\\\"summary\\\":\\\"tool hidden by capability gate\\\",\\\"data\\\":null}\"}],\"isError\":false}}", idStr))
		default:
			writeSSE(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32602,\"message\":\"Unknown tool: invalid_tool_name\",\"data\":\"Tool not found: %s\"}}", idStr, name))
		}
	default:
		w.Header().Set("Content-Type", "text/event-stream")
	}
}

func newMCPTestClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	cli, err := NewClient(
		WithBaseURL(srv.URL),
		WithAccessKey("ak_mcp", "sk_mcp"),
		WithClientInfo("test-agent", "0.1"),
		WithTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return cli
}

func TestNewClientValidation(t *testing.T) {
	if _, err := NewClient(); !errors.Is(err, ErrMissingAccessKey) {
		t.Fatalf("missing access key err = %v, want ErrMissingAccessKey", err)
	}
	if _, err := NewClient(WithBaseURL("ftp://example"), WithAccessKey("ak", "sk")); err == nil {
		t.Error("ftp scheme should fail")
	}
	if _, err := NewClient(WithAccessKey("a.b", "sk")); err == nil {
		t.Error("dot in access key should fail")
	}
	if _, err := NewClient(WithAccessKey("ak", "sk"), WithTimeout(0)); err == nil {
		t.Error("zero timeout should fail")
	}
	if _, err := NewClient(WithAccessKey("ak", "sk"), WithClientInfo("  ", "1")); err == nil {
		t.Error("empty client name should fail")
	}
}

func TestListToolsAndInitialize(t *testing.T) {
	f, srv := newFakeMCP(t)
	cli := newMCPTestClient(t, srv)
	ctx := context.Background()

	initRes, err := cli.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initRes.ServerInfo.Name != "kubuddy" || initRes.ServerInfo.Version != "1.0.0" || initRes.ProtocolVersion != ProtocolVersion {
		t.Errorf("initRes = %+v", initRes)
	}
	if _, err := cli.Initialize(ctx); err != nil {
		t.Fatalf("second Initialize: %v", err)
	}
	if f.initCount() != 1 {
		t.Errorf("initialized = %d, want 1 (cached session)", f.initCount())
	}

	tools, err := cli.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "list_clusters" || tools[1].Name != "apply_plan" {
		t.Fatalf("tools = %+v", tools)
	}
	if !strings.Contains(string(tools[0].InputSchema), "object") || tools[0].Description != "list clusters" {
		t.Errorf("tools[0] = %+v", tools[0])
	}
	if err := cli.Ping(ctx); err != nil {
		t.Errorf("Ping: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authHeader != "Bearer ak_mcp.sk_mcp" {
		t.Errorf("Authorization = %q", f.authHeader)
	}
	if !strings.Contains(f.lastAccept, "text/event-stream") || !strings.Contains(f.lastAccept, "application/json") {
		t.Errorf("Accept = %q", f.lastAccept)
	}
	if !strings.HasPrefix(f.lastSession, "sess-") {
		t.Errorf("session header = %q", f.lastSession)
	}
	if cli.SessionID() != f.lastSession {
		t.Errorf("SessionID = %q, server last = %q", cli.SessionID(), f.lastSession)
	}
}

func TestCallTool(t *testing.T) {
	_, srv := newFakeMCP(t)
	cli := newMCPTestClient(t, srv)
	ctx := context.Background()

	res, err := cli.CallTool(ctx, "list_clusters", map[string]any{"namespace": "default"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError || res.Text() != "{\"success\":true}" {
		t.Errorf("res = %+v text = %q", res, res.Text())
	}

	res, err = cli.CallTool(ctx, "fail_tool", nil)
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || toolErr.Text != "boom" {
		t.Fatalf("fail_tool err = %v, want *ToolError(boom)", err)
	}
	if res == nil || !res.IsError || res.Text() != "boom" {
		t.Errorf("fail_tool res = %+v text = %q", res, res.Text())
	}

	res, err = cli.CallTool(ctx, "hidden_tool", nil)
	var hiddenErr *ToolError
	if !errors.As(err, &hiddenErr) || !strings.Contains(hiddenErr.Text, `"success":false`) || !strings.Contains(hiddenErr.Text, "capability gate") {
		t.Fatalf("hidden_tool err = %v, want *ToolError with success:false payload", err)
	}
	if res == nil || res.IsError || !strings.Contains(res.Text(), `"success":false`) {
		t.Errorf("hidden_tool res = %+v text = %q", res, res.Text())
	}

	_, err = cli.CallTool(ctx, "no_such", nil)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("want *RPCError, got %T: %v", err, err)
	}
	if rpcErr.Code != -32602 || !strings.Contains(rpcErr.Error(), "Unknown tool") || !strings.Contains(rpcErr.Error(), "Tool not found: no_such") {
		t.Errorf("rpcErr = %+v", rpcErr)
	}

	if _, err := cli.CallTool(ctx, "  ", nil); err == nil {
		t.Error("empty tool name should fail")
	}
}

func TestSessionRecovery(t *testing.T) {
	f, srv := newFakeMCP(t)
	f.expireOnce = true
	cli := newMCPTestClient(t, srv)

	tools, err := cli.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools after session expiry: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %+v", tools)
	}
	if f.initCount() != 2 {
		t.Errorf("initialized = %d, want 2 (re-init after 404)", f.initCount())
	}
	if cli.SessionID() != "sess-2" {
		t.Errorf("SessionID = %q, want sess-2", cli.SessionID())
	}
}

func TestUnauthorized(t *testing.T) {
	_, srv := newFakeMCP(t)
	cli, err := NewClient(WithBaseURL(srv.URL), WithAccessKey("wrong", "key"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = cli.ListTools(context.Background())
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("errors.Is(err, ErrUnauthorized) = false, err = %v", err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusUnauthorized || !strings.Contains(httpErr.Message, "Authentication failed") {
		t.Errorf("httpErr = %+v", httpErr)
	}
}

func TestSSEDataFrames(t *testing.T) {
	raw := []byte(": comment\nid:sess-1\nevent:message\ndata:{\"a\":\ndata:1}\n\nid:sess-1\nevent:message\ndata:{\"b\":2}\n\n")
	frames := sseDataFrames(raw)
	if len(frames) != 2 {
		t.Fatalf("frames = %d (%q)", len(frames), frames)
	}
	if string(frames[0]) != "{\"a\":\n1}" {
		t.Errorf("frame0 = %q", frames[0])
	}
	if string(frames[1]) != "{\"b\":2}" {
		t.Errorf("frame1 = %q", frames[1])
	}
}
