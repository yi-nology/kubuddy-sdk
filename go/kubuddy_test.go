package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, main http.Handler, ops http.Handler) *Client {
	t.Helper()
	if main == nil {
		main = http.NotFoundHandler()
	}
	if ops == nil {
		ops = http.NotFoundHandler()
	}
	mainSrv := httptest.NewServer(main)
	t.Cleanup(mainSrv.Close)
	opsSrv := httptest.NewServer(ops)
	t.Cleanup(opsSrv.Close)
	cli, err := NewClient(
		WithBaseURL(mainSrv.URL),
		WithOpsBaseURL(opsSrv.URL),
		WithAccessKey("ak_test", "sk_test"),
		WithRetry(0, 0),
	)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return cli
}

func respond(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(RequestIDHeader, "rid-test")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestNewClientValidation(t *testing.T) {
	cli, err := NewClient()
	if err != nil {
		t.Fatalf("default client: %v", err)
	}
	if cli.BaseURL() != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", cli.BaseURL(), DefaultBaseURL)
	}
	if cli.OpsBaseURL() != DefaultOpsBaseURL {
		t.Errorf("OpsBaseURL = %q, want %q", cli.OpsBaseURL(), DefaultOpsBaseURL)
	}
	if _, err := NewClient(WithBaseURL("ftp://example")); err == nil {
		t.Error("ftp scheme should fail")
	}
	if _, err := NewClient(WithBaseURL("http://user:pass@example")); err == nil {
		t.Error("userinfo should fail")
	}
	if _, err := NewClient(WithBaseURL("http://example?x=1")); err == nil {
		t.Error("query in base URL should fail")
	}
	if _, err := NewClient(WithAccessKey("ak", "sk"), WithToken("jwt")); err == nil {
		t.Error("WithAccessKey and WithToken should be mutually exclusive")
	}
	if _, err := NewClient(WithAccessKey("a.b", "sk")); err == nil {
		t.Error("dot in access key should fail")
	}
	if _, err := NewClient(WithAccessKey("ak", "")); err == nil {
		t.Error("empty secret should fail")
	}
	if _, err := NewClient(WithTimeout(0)); err == nil {
		t.Error("zero timeout should fail")
	}
	if _, err := NewClient(WithRetry(-1, 0)); err == nil {
		t.Error("negative retries should fail")
	}
	if _, err := NewClient(WithHTTPClient(nil)); err == nil {
		t.Error("nil http client should fail")
	}
}

func TestListClusters(t *testing.T) {
	var got http.Header
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != PathClusters {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			respond(t, w, 404, "{}")
			return
		}
		got = r.Header.Clone()
		q := r.URL.Query()
		want := map[string]string{"pageNum": "2", "pageSize": "10", "name": "prod", "importStatus": "success", "healthStatus": "ready", "sortBy": "name", "sortOrder": "asc"}
		for k, v := range want {
			if q.Get(k) != v {
				t.Errorf("query %s = %q, want %q", k, q.Get(k), v)
			}
		}
		respond(t, w, 200, "{\"code\":200,\"data\":{\"list\":[{\"metadata\":{\"name\":\"prod\",\"uid\":\"c1\",\"resourceVersion\":42,\"createTime\":\"2026-12-20T10:00:00.000+08:00\"},\"spec\":{\"importType\":\"kubeconfig\",\"apiServerUrl\":\"https://10.0.0.1:6443\",\"apiServerSkipVerifyHostname\":true},\"status\":{\"status\":\"ready\",\"importStatus\":\"success\",\"k8sVersion\":{\"major\":\"1\",\"minor\":\"30\",\"gitVersion\":\"v1.30.2\"},\"cachedRowsTotal\":12},\"kind\":\"Cluster\",\"apiVersion\":\"cluster.kuboard.cn/v4\"}],\"pageNum\":2,\"pageSize\":10,\"total\":11},\"timestamp\":\"2026-12-20T10:00:00.000+08:00\"}")
	})
	cli := newTestClient(t, srv, nil)
	page, err := cli.ListClusters(context.Background(), ClusterListQuery{
		PageNum: 2, PageSize: 10, Name: "prod", ImportStatus: "success", HealthStatus: "ready", SortBy: "name", SortOrder: "asc",
	})
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}
	if len(page.List) != 1 || page.Total != 11 || page.PageNum != 2 || page.PageSize != 10 {
		t.Fatalf("page = %+v", page)
	}
	cl := page.List[0]
	if cl.Metadata.Name != "prod" || cl.Metadata.UID != "c1" || cl.Metadata.ResourceVersion != 42 {
		t.Errorf("metadata = %+v", cl.Metadata)
	}
	if cl.Spec.ImportType != "kubeconfig" || cl.Spec.APIServerURL != "https://10.0.0.1:6443" || !cl.Spec.APIServerSkipVerifyHostname {
		t.Errorf("spec = %+v", cl.Spec)
	}
	if cl.Status.Status != "ready" || cl.Status.ImportStatus != "success" || cl.Status.K8sVersion == nil || cl.Status.K8sVersion.GitVersion != "v1.30.2" || cl.Status.CachedRowsTotal != 12 {
		t.Errorf("status = %+v", cl.Status)
	}
	if cl.Kind != "Cluster" || cl.APIVersion != "cluster.kuboard.cn/v4" {
		t.Errorf("kind/apiVersion = %q/%q", cl.Kind, cl.APIVersion)
	}
	if got.Get("Authorization") != "Bearer ak_test.sk_test" {
		t.Errorf("Authorization = %q", got.Get("Authorization"))
	}
	if !strings.Contains(got.Get("Accept"), "application/json") {
		t.Errorf("Accept = %q", got.Get("Accept"))
	}
	if !strings.Contains(got.Get("User-Agent"), "kubuddy-sdk-go/") {
		t.Errorf("User-Agent = %q", got.Get("User-Agent"))
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(t, w, 403, "{\"message\":\"你的账号没有执行此操作的权限\",\"exception\":\"ForbiddenException\",\"code\":403,\"data\":{\"required\":{\"scopeType\":\"kubuddy\"}},\"timestamp\":\"2026-12-20T10:00:00.000+08:00\"}")
	})
	cli := newTestClient(t, srv, nil)
	_, err := cli.GetCluster(context.Background(), "c1")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("errors.Is(err, ErrForbidden) = false, err = %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("errors.As *APIError = false, err = %v", err)
	}
	if apiErr.StatusCode != http.StatusForbidden || apiErr.Code != http.StatusForbidden {
		t.Errorf("status/code = %d/%d", apiErr.StatusCode, apiErr.Code)
	}
	if apiErr.Message != "你的账号没有执行此操作的权限" {
		t.Errorf("message = %q", apiErr.Message)
	}
	if apiErr.Exception != "ForbiddenException" {
		t.Errorf("exception = %q", apiErr.Exception)
	}
	if apiErr.RequestID != "rid-test" {
		t.Errorf("requestID = %q", apiErr.RequestID)
	}
	if !strings.Contains(string(apiErr.RawBody), "required") {
		t.Errorf("rawBody = %s", apiErr.RawBody)
	}
	if !strings.Contains(err.Error(), "request-id rid-test") {
		t.Errorf("error string = %q", err.Error())
	}
}

func TestAPIErrorShapes(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantMsg string
		wantErr error
	}{
		{"problem detail", 404, "{\"type\":\"about:blank\",\"title\":\"Not Found\",\"status\":404,\"detail\":\"No static resource x\"}", "No static resource x", ErrNotFound},
		{"change plan forbidden", 403, "{\"error\":\"forbidden\",\"reason\":\"not owner\"}", "forbidden: not owner", ErrForbidden},
		{"jsonrpc error", 500, "{\"jsonrpc\":\"2.0\",\"error\":{\"code\":-32001,\"message\":\"MCP endpoint is disabled\"}}", "MCP endpoint is disabled", ErrServer},
		{"plain text", 502, "upstream reset", "upstream reset", ErrServer},
		{"bad request", 400, "{\"message\":\"startTime 必填\",\"code\":400}", "startTime 必填", ErrBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				respond(t, w, tc.status, tc.body)
			})
			cli := newTestClient(t, srv, nil)
			_, err := cli.Do(context.Background(), http.MethodGet, "/api/x", nil, nil)
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("errors.Is(%v, %v) = false", err, tc.wantErr)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("not *APIError: %T", err)
			}
			if apiErr.Message != tc.wantMsg {
				t.Errorf("message = %q, want %q", apiErr.Message, tc.wantMsg)
			}
		})
	}
}

func TestEnvelopeNonOKStatus(t *testing.T) {
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(t, w, 200, "{\"code\":500,\"message\":\"业务失败\",\"timestamp\":\"2026-12-20T10:00:00.000+08:00\"}")
	})
	cli := newTestClient(t, srv, nil)
	_, err := cli.GetCluster(context.Background(), "c1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	if apiErr.Code != 500 || apiErr.Message != "业务失败" {
		t.Errorf("apiErr = %+v", apiErr)
	}
	if !errors.Is(err, ErrServer) {
		t.Errorf("errors.Is(err, ErrServer) = false, err = %v", err)
	}
}

func TestClusterCache(t *testing.T) {
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case PathClusterCache:
			q := r.URL.Query()
			if !q.Has("apiGroup") || q.Get("apiGroup") != "" {
				t.Errorf("apiGroup should be present and empty: %v", q)
			}
			if q.Get("resource") != "pods" || q.Get("namespaced") != "true" || q.Get("name") != "nginx" || q.Get("onlyAbnormal") != "true" {
				t.Errorf("query = %v", q)
			}
			if q.Get("pageNum") != "1" || q.Get("pageSize") != "5" {
				t.Errorf("paging = %v", q)
			}
			if ns := q["clusterIdNamespaces"]; len(ns) != 2 || ns[0] != "c1" || ns[1] != "c2" {
				t.Errorf("clusterIdNamespaces = %v", ns)
			}
			respond(t, w, 200, "{\"code\":200,\"data\":{\"list\":[{\"id\":\"row1\",\"clusterId\":\"c1\",\"clusterName\":\"prod\",\"data\":{\"metadata\":{\"name\":\"nginx-0\"}},\"healthValue\":1}],\"pageNum\":1,\"pageSize\":5,\"total\":1},\"timestamp\":\"t\"}")
		case PathClusterCache + "/cache-resources":
			respond(t, w, 200, "{\"code\":200,\"data\":[{\"apiGroup\":\"\",\"resource\":\"pods\",\"syncType\":\"watch\"}],\"timestamp\":\"t\"}")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			respond(t, w, 404, "{}")
		}
	})
	cli := newTestClient(t, srv, nil)
	page, err := cli.ListCachedObjects(context.Background(), ClusterCacheQuery{
		PageNum: 1, PageSize: 5, APIGroup: "", Resource: "pods", Namespaced: true, Name: "nginx",
		ClusterIDNamespaces: []string{"c1", "c2"}, OnlyAbnormal: true,
	})
	if err != nil {
		t.Fatalf("ListCachedObjects: %v", err)
	}
	if len(page.List) != 1 || page.Total != 1 || page.List[0].ID != "row1" {
		t.Fatalf("page = %+v", page)
	}
	if page.List[0].HealthValue != 1 || !strings.Contains(string(page.List[0].Data), "nginx-0") {
		t.Errorf("item = %+v", page.List[0])
	}
	res, err := cli.ListCachedResources(context.Background())
	if err != nil {
		t.Fatalf("ListCachedResources: %v", err)
	}
	if len(res) != 1 || res[0].Resource != "pods" || res[0].SyncType != "watch" {
		t.Errorf("resources = %+v", res)
	}
}

func TestChangePlans(t *testing.T) {
	var approveBody, rejectBody, rollbackBody string
	var deleteCalled bool
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == PathChangePlans:
			q := r.URL.Query()
			if q.Get("pageNum") != "1" || q.Get("pageSize") != "20" || q.Get("status") != "PENDING" {
				t.Errorf("list query = %v", q)
			}
			respond(t, w, 200, "{\"list\":[{\"planId\":\"p1\",\"userId\":\"u1\",\"clientName\":\"agent\",\"description\":\"scale\",\"steps\":[{\"stepId\":\"s1\",\"toolName\":\"patch_k8s\",\"approved\":true,\"dryRunStatusCode\":200,\"applyStatusCode\":0}],\"status\":\"PENDING\",\"dangerLevel\":\"MEDIUM\",\"createdAt\":\"2026-12-20T10:00:00.000+08:00\"}],\"pageNum\":1,\"pageSize\":20,\"total\":1}")
		case r.Method == http.MethodGet && path == PathChangePlans+"/p1":
			respond(t, w, 200, "{\"success\":true,\"plan\":{\"planId\":\"p1\",\"status\":\"APPROVED\",\"approvalToken\":\"tok-1\"}}")
		case r.Method == http.MethodGet && path == PathChangePlans+"/missing":
			respond(t, w, 200, "{\"success\":false,\"message\":\"plan not found: missing\"}")
		case r.Method == http.MethodPost && path == PathChangePlans+"/p1/approve":
			b, _ := io.ReadAll(r.Body)
			approveBody = string(b)
			respond(t, w, 200, "{\"success\":true,\"planId\":\"p1\",\"approvalToken\":\"tok-2\",\"status\":\"APPROVED\",\"plan\":{\"planId\":\"p1\",\"status\":\"APPROVED\",\"approvalToken\":\"tok-2\"}}")
		case r.Method == http.MethodPost && path == PathChangePlans+"/p1/reject":
			b, _ := io.ReadAll(r.Body)
			rejectBody = string(b)
			respond(t, w, 200, "{\"success\":true,\"planId\":\"p1\",\"status\":\"REJECTED\"}")
		case r.Method == http.MethodPost && path == PathChangePlans+"/p1/rollback":
			b, _ := io.ReadAll(r.Body)
			rollbackBody = string(b)
			respond(t, w, 200, "{\"success\":true,\"planId\":\"p1\",\"status\":\"APPLIED\",\"plan\":{\"planId\":\"p1\",\"status\":\"APPLIED\"}}")
		case r.Method == http.MethodDelete && path == PathChangePlans+"/p1":
			deleteCalled = true
			respond(t, w, 200, "{\"success\":true,\"planId\":\"p1\",\"status\":\"DELETED\"}")
		default:
			t.Errorf("unexpected request %s %s", r.Method, path)
			respond(t, w, 404, "{}")
		}
	})
	cli := newTestClient(t, srv, nil)
	ctx := context.Background()

	page, err := cli.ListChangePlans(ctx, ChangePlanQuery{Status: "PENDING"})
	if err != nil {
		t.Fatalf("ListChangePlans: %v", err)
	}
	if page.Total != 1 || len(page.List) != 1 || page.List[0].PlanID != "p1" || len(page.List[0].Steps) != 1 || page.List[0].Steps[0].ToolName != "patch_k8s" || !page.List[0].Steps[0].Approved {
		t.Fatalf("page = %+v", page)
	}

	plan, err := cli.GetChangePlan(ctx, "p1")
	if err != nil {
		t.Fatalf("GetChangePlan: %v", err)
	}
	if plan.ApprovalToken != "tok-1" || plan.Status != "APPROVED" {
		t.Errorf("plan = %+v", plan)
	}

	_, err = cli.GetChangePlan(ctx, "missing")
	if !errors.Is(err, ErrOperationFailed) {
		t.Errorf("errors.Is(err, ErrOperationFailed) = false, err = %v", err)
	}
	var opErr *OperationError
	if !errors.As(err, &opErr) || !strings.Contains(opErr.Message, "plan not found: missing") {
		t.Errorf("opErr = %+v", opErr)
	}

	op, err := cli.ApproveChangePlan(ctx, "p1", "s1", "", "s2")
	if err != nil {
		t.Fatalf("ApproveChangePlan: %v", err)
	}
	if op.ApprovalToken != "tok-2" || op.Status != "APPROVED" || op.PlanID != "p1" || op.Plan == nil {
		t.Errorf("op = %+v", op)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(approveBody), &body); err != nil {
		t.Fatalf("approve body JSON: %v", err)
	}
	ids, _ := body["stepIds"].([]any)
	if len(ids) != 2 || ids[0] != "s1" || ids[1] != "s2" {
		t.Errorf("approve body = %s", approveBody)
	}

	if _, err := cli.RejectChangePlan(ctx, "p1", "   "); err == nil {
		t.Error("empty reject reason should fail")
	}
	op, err = cli.RejectChangePlan(ctx, "p1", "too risky")
	if err != nil {
		t.Fatalf("RejectChangePlan: %v", err)
	}
	if op.Status != "REJECTED" || !strings.Contains(rejectBody, "\"reason\":\"too risky\"") {
		t.Errorf("reject op = %+v, body = %s", op, rejectBody)
	}

	op, err = cli.RollbackChangePlan(ctx, "p1")
	if err != nil {
		t.Fatalf("RollbackChangePlan: %v", err)
	}
	if op.Status != "APPLIED" || op.Plan == nil || rollbackBody != "{}" {
		t.Errorf("rollback op = %+v, body = %q", op, rollbackBody)
	}

	op, err = cli.DeleteChangePlan(ctx, "p1")
	if err != nil {
		t.Fatalf("DeleteChangePlan: %v", err)
	}
	if !deleteCalled || op.Status != "DELETED" {
		t.Errorf("delete op = %+v, called = %v", op, deleteCalled)
	}

	if _, err := cli.GetChangePlan(ctx, "  "); err == nil {
		t.Error("empty plan id should fail")
	}
}

func TestAuditEvents(t *testing.T) {
	var calls int
	ops := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != PathAuditEvents {
			t.Errorf("path = %s", r.URL.Path)
			respond(t, w, 404, "{}")
			return
		}
		calls++
		q := r.URL.Query()
		if q.Get("startTime") != "2026-12-01T00:00:00Z" || q.Get("clusterId") != "c1" || q.Get("limit") != "2" {
			t.Errorf("query = %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		if q.Get("cursor") == "" {
			_, _ = io.WriteString(w, "{\"items\":[{\"eventId\":\"e1\",\"id\":\"1\",\"requestId\":\"r1\",\"reqTime\":\"t1\",\"duration\":5,\"method\":\"GET\",\"verb\":\"list\",\"clusterId\":\"c1\",\"userId\":\"u1\",\"accessKeyId\":\"ak1\"}],\"nextCursor\":\"cur-1\",\"hasMore\":true,\"startTime\":\"s\",\"endTime\":\"e\"}")
			return
		}
		if q.Get("cursor") != "cur-1" {
			t.Errorf("cursor = %q", q.Get("cursor"))
		}
		_, _ = io.WriteString(w, "{\"items\":[{\"eventId\":\"e2\",\"id\":\"2\",\"requestId\":\"r2\",\"reqTime\":\"t2\",\"duration\":7}],\"nextCursor\":\"\",\"hasMore\":false,\"startTime\":\"s\",\"endTime\":\"e\"}")
	})
	cli := newTestClient(t, nil, ops)
	ctx := context.Background()
	q := AuditQuery{StartTime: "2026-12-01T00:00:00Z", Limit: 2, ClusterID: "c1"}

	page, err := cli.ListAuditEvents(ctx, q)
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].EventID != "e1" || page.Items[0].UserID != "u1" || page.Items[0].AccessKeyID != "ak1" || !page.HasMore || page.NextCursor != "cur-1" {
		t.Fatalf("page = %+v", page)
	}

	var events []string
	if err := cli.IterAuditEvents(ctx, q, func(ev AuditEvent) error {
		events = append(events, ev.EventID)
		return nil
	}); err != nil {
		t.Fatalf("IterAuditEvents: %v", err)
	}
	if len(events) != 2 || events[0] != "e1" || events[1] != "e2" {
		t.Errorf("events = %v", events)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}

	if _, err := cli.ListAuditEvents(ctx, AuditQuery{}); err == nil {
		t.Error("missing startTime should fail")
	}
	if err := cli.IterAuditEvents(ctx, q, nil); err == nil {
		t.Error("nil callback should fail")
	}

	stopErr := errors.New("stop")
	err = cli.IterAuditEvents(ctx, q, func(ev AuditEvent) error { return stopErr })
	if !errors.Is(err, stopErr) {
		t.Errorf("callback error not propagated: %v", err)
	}
}

func TestOpsHealthAndMetrics(t *testing.T) {
	ops := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case PathHealthz:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{\"status\":\"ok\"}")
		case PathReadyz:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "{\"status\":\"not_ready\",\"checks\":{\"database\":\"down\"}}")
		case PathMetrics:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "kubuddy_http_requests_total 1\n")
		default:
			respond(t, w, 404, "{}")
		}
	})
	cli := newTestClient(t, nil, ops)
	ctx := context.Background()

	h, err := cli.Health(ctx)
	if err != nil || h.Status != "ok" {
		t.Fatalf("Health = %+v, %v", h, err)
	}
	_, err = cli.Ready(ctx)
	if err == nil {
		t.Fatal("Ready should error on 503")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(apiErr.RawBody), "database") {
		t.Errorf("apiErr = %+v", apiErr)
	}
	m, err := cli.Metrics(ctx)
	if err != nil || !strings.Contains(m, "kubuddy_http_requests_total 1") {
		t.Errorf("Metrics = %q, %v", m, err)
	}
}

func TestRetryOnlyIdempotent(t *testing.T) {
	var getCalls, postCalls atomic.Int32
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/flaky" {
			respond(t, w, 404, "{}")
			return
		}
		if r.Method == http.MethodGet {
			if getCalls.Add(1) < 3 {
				respond(t, w, 500, "{\"code\":500,\"message\":\"transient\"}")
				return
			}
			respond(t, w, 200, "{\"ok\":true}")
			return
		}
		postCalls.Add(1)
		respond(t, w, 500, "{\"code\":500,\"message\":\"boom\"}")
	})
	mainSrv := httptest.NewServer(srv)
	t.Cleanup(mainSrv.Close)
	cli, err := NewClient(WithBaseURL(mainSrv.URL), WithAccessKey("ak", "sk"), WithRetry(2, time.Millisecond))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	resp, err := cli.Do(ctx, http.MethodGet, "/api/flaky", nil, nil)
	if err != nil {
		t.Fatalf("GET should succeed after retries: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(resp.Body) != "{\"ok\":true}" {
		t.Errorf("resp = %+v", resp)
	}
	if getCalls.Load() != 3 {
		t.Errorf("GET calls = %d, want 3", getCalls.Load())
	}

	_, err = cli.Do(ctx, http.MethodPost, "/api/flaky", nil, map[string]string{"a": "b"})
	if !errors.Is(err, ErrServer) {
		t.Errorf("POST error = %v, want ErrServer", err)
	}
	if postCalls.Load() != 1 {
		t.Errorf("POST calls = %d, want 1 (no retry)", postCalls.Load())
	}
}

func TestRequestIDPropagation(t *testing.T) {
	var got string
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(RequestIDHeader)
		w.Header().Set(RequestIDHeader, got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"code\":200,\"data\":{},\"timestamp\":\"t\"}")
	})
	cli := newTestClient(t, srv, nil)
	ctx := WithRequestID(context.Background(), "  rid-123  ")
	if RequestIDFromContext(ctx) != "rid-123" {
		t.Errorf("RequestIDFromContext = %q", RequestIDFromContext(ctx))
	}
	resp, err := cli.Do(ctx, http.MethodGet, "/api/ping", nil, nil)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got != "rid-123" || resp.RequestID != "rid-123" {
		t.Errorf("request id got = %q, resp = %q", got, resp.RequestID)
	}
}

func TestCollectPages(t *testing.T) {
	const total = 5
	var pages []int64
	items, err := CollectPages[int64](context.Background(), 3, func(ctx context.Context, pageNum, pageSize int64) (*Page[int64], error) {
		pages = append(pages, pageNum)
		if pageSize != 3 {
			t.Errorf("pageSize = %d, want 3", pageSize)
		}
		start := (pageNum - 1) * pageSize
		var list []int64
		for i := start; i < start+pageSize && i < total; i++ {
			list = append(list, i+1)
		}
		return &Page[int64]{List: list, PageNum: pageNum, PageSize: pageSize, Total: total}, nil
	})
	if err != nil {
		t.Fatalf("CollectPages: %v", err)
	}
	if len(items) != total || items[0] != 1 || items[total-1] != total {
		t.Errorf("items = %v", items)
	}
	if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
		t.Errorf("pages = %v", pages)
	}
	if _, err := CollectPages[int64](context.Background(), 3, nil); err == nil {
		t.Error("nil fetch should fail")
	}
}

func TestDecodeEnvelopeAndRawDo(t *testing.T) {
	var out map[string]string
	if err := DecodeEnvelope([]byte("{\"code\":200,\"data\":{\"name\":\"x\"}}"), &out); err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if out["name"] != "x" {
		t.Errorf("out = %v", out)
	}
	if err := DecodeEnvelope([]byte("{\"code\":500,\"message\":\"bad\"}"), &out); !errors.Is(err, ErrServer) {
		t.Errorf("errors.Is(err, ErrServer) = false, err = %v", err)
	}

	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content-type = %q", ct)
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != "{\"a\":1}" {
			t.Errorf("body = %q", string(b))
		}
		if r.URL.Query().Get("k") != "v" {
			t.Errorf("query = %v", r.URL.Query())
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "created")
	})
	cli := newTestClient(t, srv, nil)
	resp, err := cli.Do(context.Background(), http.MethodPost, "/api/x", url.Values{"k": []string{"v"}}, map[string]int{"a": 1})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if resp.StatusCode != http.StatusCreated || string(resp.Body) != "created" {
		t.Errorf("resp = %+v", resp)
	}
}

func TestAnonymousRequestHasNoAuthHeader(t *testing.T) {
	var auth string
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		respond(t, w, 200, "{\"code\":200,\"data\":{\"title\":\"KuBuddy\"},\"timestamp\":\"t\"}")
	})
	mainSrv := httptest.NewServer(srv)
	t.Cleanup(mainSrv.Close)
	cli, err := NewClient(WithBaseURL(mainSrv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := cli.Do(context.Background(), http.MethodGet, "/api/anonymous.kuboard.cn/v4/branding", nil, nil)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if auth != "" {
		t.Errorf("unexpected Authorization header %q", auth)
	}
	var out map[string]string
	if err := DecodeEnvelope(resp.Body, &out); err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if out["title"] != "KuBuddy" {
		t.Errorf("out = %v", out)
	}
}

func TestIterAuditEventsBrokenCursor(t *testing.T) {
	ops := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"items\":[],\"nextCursor\":\"\",\"hasMore\":true}")
	})
	cli := newTestClient(t, nil, ops)
	err := cli.IterAuditEvents(context.Background(), AuditQuery{StartTime: "2026-12-01"}, func(AuditEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "nextCursor is empty") {
		t.Fatalf("err = %v, want hasMore-without-cursor error", err)
	}
}
