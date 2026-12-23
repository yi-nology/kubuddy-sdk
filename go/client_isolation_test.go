package kubuddy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAnonymousHeadersAndAuditIdentity(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("User-Agent") != "kubuddy-sdk-go/0.5.0" || r.Header.Get("X-Team") != "demo" {
			t.Error("missing common headers")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == PathAuditEvents {
			if r.Header.Get("Authorization") != "Bearer ak.sk" {
				t.Error("missing audit authentication")
			}
			_, _ = io.WriteString(w, `{"items":[],"hasMore":false}`)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("authenticated an anonymous request")
		}
		if r.URL.Path == PathLogin {
			_, _ = io.WriteString(w, `{"code":200,"data":{"accessToken":"test"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer srv.Close()
	cli, err := NewClient(WithBaseURL(srv.URL), WithOpsBaseURL(srv.URL), WithAccessKey("ak", "sk"), WithHeader("X-Team", "demo"), WithHeaderInjector(func(ctx context.Context, h http.Header) {
		if skipAuthFromContext(ctx) {
			h["authorization"] = []string{"injected"}
			h.Set("Authorization", "injected")
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Metrics(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Login(t.Context(), LoginRequest{Username: "example", Password: "example"}); err != nil {
		t.Fatal(err)
	}
	if _, err = cli.ListAuditEvents(t.Context(), AuditQuery{StartTime: "now"}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 5 {
		t.Fatal("unexpected requests")
	}
}

func TestNoCrossOriginRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("forwarded request to another origin") }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/local" {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		if r.URL.Path == "/ok" {
			_, _ = io.WriteString(w, "ok")
			return
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	var redirects atomic.Int32
	hc := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { redirects.Add(1); return nil }}
	cli, err := NewClient(WithHTTPClient(hc), WithBaseURL(origin.URL), WithToken("token"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Login(t.Context(), LoginRequest{Username: "sample", Password: "sample"}); err == nil {
		t.Fatal("cross-origin login redirect accepted")
	}
	if _, err = cli.Do(t.Context(), http.MethodGet, "/local", nil, nil); err != nil || redirects.Load() != 1 {
		t.Fatal("same-origin policy broken", err)
	}
	if _, err = NewClient(WithBaseURL("https://user:private@example.org")); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("URL details leaked")
	}
}

func TestAuditCursorCycleAndPageCancellation(t *testing.T) {
	var requests atomic.Int32
	ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if n > 4 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		next := "a"
		if r.URL.Query().Get("cursor") == "a" {
			next = "b"
		}
		_, _ = fmt.Fprintf(w, `{"items":[{},{}],"hasMore":true,"nextCursor":%q}`, next)
	}))
	defer ops.Close()
	cli, err := NewClient(WithOpsBaseURL(ops.URL))
	if err != nil {
		t.Fatal(err)
	}
	q := AuditQuery{StartTime: "t"}
	if err := cli.IterAuditEvents(t.Context(), q, func(AuditEvent) error { return nil }); err == nil || !strings.Contains(err.Error(), "cursor") || requests.Load() != 3 {
		t.Fatal("cycle was not stopped", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	count := 0
	err = cli.IterAuditEvents(ctx, q, func(AuditEvent) error { count++; cancel(); return nil })
	if count != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal("continued after cancellation", err)
	}
}
