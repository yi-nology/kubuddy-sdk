package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandshakeCancellationAndCopies(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad request")
			return
		}
		if req.Method == "initialize" {
			if count.Add(1) == 1 {
				close(entered)
				<-release
			}
			w.Header().Set(SessionIDHeader, "session")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"capabilities":{"tools":{}},"protocolVersion":"2025-03-26"}}`, *req.ID)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	defer unblock()
	client := newMCPTestClient(t, srv)
	result := make(chan error, 1)
	go func() { _, err := client.Initialize(t.Context()); result <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no handshake")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	waiter := make(chan error, 1)
	go func() { _, err := client.Initialize(ctx); waiter <- err }()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting caller blocked on an unrelated HTTP request")
	}
	if client.SessionID() != "" {
		t.Fatal("handshake not complete")
	}
	unblock()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			init, err := client.Initialize(t.Context())
			if err != nil || string(init.Capabilities) != `{"tools":{}}` {
				t.Error("mutated cached result", err)
				return
			}
			init.Capabilities[0] = 'x'
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("redundant initializations")
	}
}

func TestLateSessionNotFoundCannotDiscardReplacement(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var initCount, oldPings atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		switch q.Method {
		case "initialize":
			w.Header().Set(SessionIDHeader, fmt.Sprintf("session-%d", initCount.Add(1)))
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-03-26"}}`, *q.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "ping":
			if r.Header.Get(SessionIDHeader) == "session-1" {
				if oldPings.Add(1) == 1 {
					close(entered)
					<-release
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"message":"Session not found: session-1"}`)
				return
			}
			if r.Header.Get(SessionIDHeader) != "session-2" {
				t.Error("empty or redundant session")
			}
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{}}`, *q.ID)
		}
	}))
	defer srv.Close()
	defer unblock()
	c := newMCPTestClient(t, srv)
	result := make(chan error, 1)
	go func() { result <- c.Ping(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing first ping")
	}
	if err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if c.SessionID() != "session-2" || initCount.Load() != 2 {
		t.Fatal("stale response reset new session")
	}
}

func TestResponseCorrelation(t *testing.T) {
	const want = `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`
	const wrong = `{"jsonrpc":"2.0","id":3,"result":{}}`
	for _, tc := range []struct {
		mime, body string
		valid      bool
	}{
		{"application/json", want, true}, {"application/json", wrong, false},
		{"application/json", `{"id":2,"result":{}}`, false},
		{"application/json", `{"jsonrpc":"2.0","id":2,"error":{"message":"x"},"result":{}}`, false},
		{"text/event-stream", "data:" + wrong + "\n\n", false},
		{"text/event-stream", "data:" + wrong + "\n\ndata:" + want + "\n\n", true},
		{"text/event-stream", "data:" + want + "\n\ndata:" + want + "\n\n", false},
	} {
		var resp rpcResponse
		if err := decodeRPCResponse([]byte(tc.body), tc.mime, 2, &resp); (err == nil) != tc.valid {
			t.Fatalf("unexpected correlation for %s: %v", tc.body, err)
		}
	}
}

func TestMCPRedirectIsolation(t *testing.T) {
	sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected redirect") }))
	defer sink.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "kubuddy-sdk-go/0.5.0" {
			t.Error("unexpected user agent")
		}
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	client := newMCPTestClient(t, srv)
	if _, err := client.Initialize(t.Context()); err == nil {
		t.Fatal("successful cross-origin redirect")
	}
}

func TestNeverReplayToolOnSessionFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad request")
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set(SessionIDHeader, "sid")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-03-26"}}`, *req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			calls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Session not found: sid"}`)
		}
	}))
	defer srv.Close()
	c := newMCPTestClient(t, srv)
	_, err := c.CallTool(t.Context(), "example", nil)
	if !errors.Is(err, ErrSessionNotFound) || calls.Load() != 1 || c.SessionID() != "" {
		t.Fatal("replayed tool or retained expired session", err)
	}
}
