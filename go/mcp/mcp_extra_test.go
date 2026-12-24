package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCallToolJSON(t *testing.T) {
	_, srv := newFakeMCP(t)
	cli := newMCPTestClient(t, srv)
	ctx := context.Background()

	var out map[string]any
	if err := cli.CallToolJSON(ctx, "list_clusters", map[string]any{"namespace": "default"}, &out); err != nil {
		t.Fatalf("CallToolJSON: %v", err)
	}
	if out["success"] != true {
		t.Errorf("out = %v", out)
	}

	err := cli.CallToolJSON(ctx, "fail_tool", nil, &out)
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || toolErr.Text != "boom" {
		t.Fatalf("err = %v, want *ToolError with boom", err)
	}

	var hiddenOut map[string]any
	err = cli.CallToolJSON(ctx, "hidden_tool", nil, &hiddenOut)
	var hiddenErr *ToolError
	if !errors.As(err, &hiddenErr) || !strings.Contains(hiddenErr.Text, `"success":false`) || !strings.Contains(hiddenErr.Text, "capability gate") {
		t.Fatalf("hidden_tool err = %v, want *ToolError with success:false payload", err)
	}
	if hiddenOut != nil {
		t.Errorf("hidden_tool out = %v, want untouched nil", hiddenOut)
	}

	if err := cli.CallToolJSON(ctx, "no_such", nil, &out); err == nil {
		t.Error("unknown tool should fail")
	}
}

func TestToolResultError(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		isError bool
		want    bool
	}{
		{"success envelope", `{"success":true,"summary":"ok"}`, false, false},
		{"failure envelope", `{"success":false,"summary":"hidden","data":null}`, false, true},
		{"isError true wins", `{"success":true}`, true, true},
		{"plain text isError true", "boom", true, true},
		{"plain text no flag", "boom", false, false},
		{"empty text", "", false, false},
		{"invalid json", "{not json", false, false},
		{"non-object json", "[1,2]", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolResultError(&CallToolResult{Content: []Content{{Type: "text", Text: tc.text}}, IsError: tc.isError})
			if (got != nil) != tc.want {
				t.Fatalf("toolResultError = %v, want error=%v", got, tc.want)
			}
			if got != nil && got.Text != tc.text {
				t.Errorf("ToolError.Text = %q, want %q", got.Text, tc.text)
			}
		})
	}
	if toolResultError(nil) != nil {
		t.Error("nil result should not be an error")
	}
}

func TestMaxResponseBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(SessionIDHeader, "sess-1")
		_, _ = io.WriteString(w, "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-03-26\",\"serverInfo\":{\"name\":\"kubuddy\",\"version\":\"1.0.0\"},\"padding\":\""+strings.Repeat("x", 400)+"\"}}")
	}))
	defer srv.Close()

	cli, err := NewClient(WithBaseURL(srv.URL), WithAccessKey("ak", "sk"), WithMaxResponseBytes(64))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = cli.Initialize(context.Background())
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}
	if _, err := NewClient(WithBaseURL(srv.URL), WithAccessKey("ak", "sk"), WithMaxResponseBytes(0)); err == nil {
		t.Error("zero max response bytes should fail")
	}
}

func TestSpecFixtureSSE(t *testing.T) {
	path := filepath.Join("..", "..", "spec", "fixtures", "mcp_sse_tools_list.sse")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("fixture not available: %v", err)
	}
	var resp rpcResponse
	if err := decodeRPCResponse(raw, "text/event-stream", 2, &resp); err != nil {
		t.Fatalf("decodeRPCResponse: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected rpc error: %v", resp.Error)
	}
	var result struct {
		Tools []map[string]any
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(result.Tools) == 0 || result.Tools[0]["name"] != "list_clusters" {
		t.Errorf("tools = %v", result.Tools)
	}
}
