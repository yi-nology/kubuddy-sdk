package kubuddy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHeaderOptionsAndInjector(t *testing.T) {
	var got http.Header
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{},\"timestamp\":\"t\"}")
	})
	mainSrv := httptest.NewServer(srv)
	t.Cleanup(mainSrv.Close)
	cli, err := NewClient(
		WithBaseURL(mainSrv.URL),
		WithAccessKey("ak", "sk"),
		WithHeader("X-Tenant", "team-a"),
		WithHeaderInjector(func(ctx context.Context, h http.Header) {
			h.Set("traceparent", "00-abc-def-01")
			h.Set("X-Tenant", "override")
		}),
		WithRetry(0, 0),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := cli.Do(context.Background(), http.MethodGet, "/api/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got.Get("X-Tenant") != "override" {
		t.Errorf("X-Tenant = %q, want override", got.Get("X-Tenant"))
	}
	if got.Get("traceparent") != "00-abc-def-01" {
		t.Errorf("traceparent = %q", got.Get("traceparent"))
	}
	invalid := []Option{
		WithHeader("", "v"),
		WithHeader("bad name", "v"),
		WithHeader("X-Test", "bad\r\nvalue"),
		WithHeaderInjector(nil),
		WithRetryJitter(-0.1),
		WithRetryJitter(1.1),
		WithMaxResponseBytes(0),
	}
	for i, opt := range invalid {
		if _, err := NewClient(opt); err == nil {
			t.Errorf("invalid option #%d should fail", i)
		}
	}
}

func TestBaseURLNormalization(t *testing.T) {
	cli, err := NewClient(WithBaseURL("  kubuddy:9090/  "), WithOpsBaseURL("127.0.0.1:19095/"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if cli.BaseURL() != "http://kubuddy:9090" {
		t.Errorf("BaseURL = %q, want http://kubuddy:9090", cli.BaseURL())
	}
	if cli.OpsBaseURL() != "http://127.0.0.1:19095" {
		t.Errorf("OpsBaseURL = %q, want http://127.0.0.1:19095", cli.OpsBaseURL())
	}
}

func TestMaxResponseBytes(t *testing.T) {
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"code\":200,\"data\":{\"padding\":\""+strings.Repeat("x", 200)+"\"},\"timestamp\":\"t\"}")
	})
	mainSrv := httptest.NewServer(srv)
	t.Cleanup(mainSrv.Close)
	cli, err := NewClient(WithBaseURL(mainSrv.URL), WithAccessKey("ak", "sk"), WithRetry(0, 0), WithMaxResponseBytes(64))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = cli.Do(context.Background(), http.MethodGet, "/api/x", nil, nil)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}
}

func TestRetryDelay(t *testing.T) {
	cli, err := NewClient(WithRetry(3, 100*time.Millisecond), WithRetryJitter(0))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if got := cli.retryDelay(nil, 0); got != 100*time.Millisecond {
		t.Errorf("attempt0 = %v, want 100ms", got)
	}
	if got := cli.retryDelay(nil, 1); got != 200*time.Millisecond {
		t.Errorf("attempt1 = %v, want 200ms", got)
	}
	if got := cli.retryDelay(nil, 2); got != 400*time.Millisecond {
		t.Errorf("attempt2 = %v, want 400ms", got)
	}
	if got := cli.retryDelay(nil, 10); got != 5*time.Second {
		t.Errorf("attempt10 = %v, want 5s cap", got)
	}

	h := http.Header{}
	h.Set("Retry-After", "1")
	if got := cli.retryDelay(h, 0); got != time.Second {
		t.Errorf("Retry-After 1s = %v, want 1s", got)
	}
	h.Set("Retry-After", "999999")
	if got := cli.retryDelay(h, 0); got != 100*time.Millisecond {
		t.Errorf("absurd Retry-After = %v, want local 100ms", got)
	}

	jittered, err := NewClient(WithRetry(1, 100*time.Millisecond), WithRetryJitter(0.2))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	got := jittered.retryDelay(nil, 0)
	if got < 100*time.Millisecond || got > 120*time.Millisecond {
		t.Errorf("jittered delay = %v, want within [100ms, 120ms]", got)
	}
}

func TestDoEnvelopeAndBizError(t *testing.T) {
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/fail" {
			respond(t, w, http.StatusForbidden, "{\"message\":\"nope\",\"code\":403,\"timestamp\":\"t\"}")
			return
		}
		respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"v\":\"ok\"},\"timestamp\":\"t\"}")
	})
	cli := newTestClient(t, srv, nil)
	ctx := context.Background()
	var out map[string]string
	if err := cli.DoEnvelope(ctx, http.MethodGet, "/api/hi", nil, nil, &out); err != nil {
		t.Fatalf("DoEnvelope: %v", err)
	}
	if out["v"] != "ok" {
		t.Errorf("out = %v", out)
	}
	err := cli.DoEnvelope(ctx, http.MethodGet, "/api/fail", nil, nil, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	biz := apiErr.BizError()
	if biz == nil || biz.BizCode != http.StatusForbidden || biz.HTTPCode != http.StatusForbidden || biz.Message != "nope" {
		t.Errorf("biz = %+v", biz)
	}
	var nilErr *APIError
	if nilErr.BizError() != nil {
		t.Error("nil APIError.BizError should be nil")
	}
}

func TestSelectors(t *testing.T) {
	var selectQuery, nsQuery url.Values
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case PathSelectCluster:
			selectQuery = r.URL.Query()
			respond(t, w, http.StatusOK, "{\"code\":200,\"data\":[{\"id\":\"c1\",\"name\":\"prod\",\"version\":\"v1.30.2\",\"timeZone\":\"Asia/Shanghai\",\"importStatus\":\"success\",\"healthStatus\":\"ready\"}],\"timestamp\":\"t\"}")
		case PathSelectNamespace:
			nsQuery = r.URL.Query()
			respond(t, w, http.StatusOK, "{\"code\":200,\"data\":[{\"name\":\"default\"},{\"name\":\"kube-system\"}],\"timestamp\":\"t\"}")
		default:
			respond(t, w, http.StatusNotFound, "{}")
		}
	})
	cli := newTestClient(t, srv, nil)
	ctx := context.Background()

	clusters, err := cli.SelectClusters(ctx, SelectClusterQuery{
		AuthScopeType: "namespace", AuthAPIGroup: "apps", AuthResource: "deployments", AuthVerb: "list",
		ReadyStatusOnly: true, IncludeAllImportStatus: true,
	})
	if err != nil {
		t.Fatalf("SelectClusters: %v", err)
	}
	if len(clusters) != 1 || clusters[0].ID != "c1" || clusters[0].Name != "prod" || clusters[0].Version != "v1.30.2" || clusters[0].HealthStatus != "ready" {
		t.Errorf("clusters = %+v", clusters)
	}
	for k, want := range map[string]string{"authScopeType": "namespace", "authApiGroup": "apps", "authResource": "deployments", "authVerb": "list", "readyStatusOnly": "true", "includeAllImportStatus": "true"} {
		if selectQuery.Get(k) != want {
			t.Errorf("select-cluster query %s = %q, want %q", k, selectQuery.Get(k), want)
		}
	}

	namespaces, err := cli.SelectNamespaces(ctx, SelectNamespaceQuery{ClusterID: "c1", AuthResource: "pods", AuthVerb: "list"})
	if err != nil {
		t.Fatalf("SelectNamespaces: %v", err)
	}
	if len(namespaces) != 2 || namespaces[0].Name != "default" || namespaces[1].Name != "kube-system" {
		t.Errorf("namespaces = %+v", namespaces)
	}
	if nsQuery.Get("clusterId") != "c1" || nsQuery.Get("authResource") != "pods" || nsQuery.Get("authVerb") != "list" {
		t.Errorf("select-namespace query = %v", nsQuery)
	}
	if _, err := cli.SelectNamespaces(ctx, SelectNamespaceQuery{}); err == nil {
		t.Error("empty cluster id should fail")
	}
}

func TestCacheStatusNodeSummaryCount(t *testing.T) {
	var statusQuery, summaryQuery, countQuery url.Values
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case PathClusterCacheStatus:
			statusQuery = r.URL.Query()
			respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"type\":\"watch\",\"pollingIntervalInMinutes\":5,\"staleThresholdMinutes\":10,\"items\":[{\"id\":\"i1\",\"clusterId\":\"c1\",\"k8sKind\":\"Pod\",\"objectCount\":7,\"fullSyncStatus\":\"success\",\"stale\":true}]},\"timestamp\":\"t\"}")
		case PathNodeSummary:
			summaryQuery = r.URL.Query()
			if summaryQuery.Get("includeNodes") == "true" {
				respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"cached\":true,\"summary\":{\"nodeCount\":2,\"readyCount\":1},\"nodes\":[{\"name\":\"n1\",\"ready\":true,\"allocatableCpuMilli\":4000}],\"nodePoolGroupId\":\"g1\",\"nodePoolGroupName\":\"pool-a\"},\"timestamp\":\"t\"}")
				return
			}
			respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"cached\":false,\"summary\":{\"nodeCount\":0,\"readyCount\":0}},\"timestamp\":\"t\"}")
		case PathCacheDataCount:
			countQuery = r.URL.Query()
			respond(t, w, http.StatusOK, "{\"code\":200,\"data\":[{\"apiGroup\":\"apps\",\"resource\":\"deployments\",\"count\":12}],\"timestamp\":\"t\"}")
		default:
			respond(t, w, http.StatusNotFound, "{}")
		}
	})
	cli := newTestClient(t, srv, nil)
	ctx := context.Background()

	st, err := cli.ClusterCacheStatus(ctx, "", "pods")
	if err != nil {
		t.Fatalf("ClusterCacheStatus: %v", err)
	}
	if !statusQuery.Has("apiGroup") || statusQuery.Get("resource") != "pods" {
		t.Errorf("cache-status query = %v", statusQuery)
	}
	if st.Type != "watch" || len(st.Items) != 1 || st.Items[0].ObjectCount != 7 || !st.Items[0].Stale {
		t.Errorf("status = %+v", st)
	}
	if _, err := cli.ClusterCacheStatus(ctx, "", "  "); err == nil {
		t.Error("empty resource should fail")
	}

	withNodes, err := cli.NodeSummary(ctx, "c1", true)
	if err != nil {
		t.Fatalf("NodeSummary(includeNodes): %v", err)
	}
	if summaryQuery.Get("clusterId") != "c1" || summaryQuery.Get("includeNodes") != "true" {
		t.Errorf("node-summary query = %v", summaryQuery)
	}
	if !withNodes.Cached || withNodes.Summary == nil || withNodes.Summary.NodeCount != 2 || withNodes.Nodes == nil || len(*withNodes.Nodes) != 1 || (*withNodes.Nodes)[0].Name != "n1" {
		t.Errorf("withNodes = %+v", withNodes)
	}
	if withNodes.NodePoolGroupID == nil || *withNodes.NodePoolGroupID != "g1" {
		t.Errorf("nodePoolGroupId = %v", withNodes.NodePoolGroupID)
	}
	withoutNodes, err := cli.NodeSummary(ctx, "c1", false)
	if err != nil {
		t.Fatalf("NodeSummary: %v", err)
	}
	if withoutNodes.Nodes != nil || withoutNodes.Summary == nil || withoutNodes.Summary.NodeCount != 0 {
		t.Errorf("withoutNodes = %+v", withoutNodes)
	}
	if _, err := cli.NodeSummary(ctx, " ", false); err == nil {
		t.Error("empty cluster id should fail")
	}

	counts, err := cli.CacheDataCount(ctx, "c1", "default")
	if err != nil {
		t.Fatalf("CacheDataCount: %v", err)
	}
	if countQuery.Get("clusterId") != "c1" || countQuery.Get("namespace") != "default" {
		t.Errorf("cache-data-count query = %v", countQuery)
	}
	if len(counts) != 1 || counts[0].Resource != "deployments" || counts[0].Count != 12 {
		t.Errorf("counts = %+v", counts)
	}
	if _, err := cli.CacheDataCount(ctx, "", ""); err == nil {
		t.Error("empty cluster id should fail")
	}
}

func TestSearch(t *testing.T) {
	var got url.Values
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != PathSearch {
			respond(t, w, http.StatusNotFound, "{}")
			return
		}
		got = r.URL.Query()
		respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"groups\":[{\"apiGroup\":\"apps\",\"resource\":\"deployments\",\"kind\":\"Deployment\",\"namespaced\":true,\"total\":9,\"hits\":[{\"clusterId\":\"c1\",\"clusterName\":\"prod\",\"apiGroup\":\"apps\",\"resource\":\"deployments\",\"kind\":\"Deployment\",\"apiVersion\":\"apps/v1\",\"namespaced\":true,\"namespace\":\"default\",\"name\":\"nginx\",\"uid\":\"u1\"}]}],\"searchedTypes\":2,\"truncated\":false,\"tookMs\":8},\"timestamp\":\"t\"}")
	})
	cli := newTestClient(t, srv, nil)
	ctx := context.Background()
	res, err := cli.Search(ctx, SearchQuery{
		Keyword: "nginx", ClusterIDs: []string{"c1", "c2"}, APIGroups: []string{"apps"}, Resources: []string{"deployments"},
		Limit: 3, GlobalLimit: 9,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got.Get("keyword") != "nginx" || got.Get("limit") != "3" || got.Get("globalLimit") != "9" {
		t.Errorf("search query = %v", got)
	}
	if ids := got["clusterIds"]; len(ids) != 2 || ids[0] != "c1" || ids[1] != "c2" {
		t.Errorf("clusterIds = %v", ids)
	}
	if len(res.Groups) != 1 || res.Groups[0].Total != 9 || len(res.Groups[0].Hits) != 1 || res.Groups[0].Hits[0].Name != "nginx" || res.Groups[0].Hits[0].APIVersion != "apps/v1" {
		t.Errorf("res = %+v", res)
	}
	if res.SearchedTypes != 2 || res.TookMs != 8 || res.Truncated {
		t.Errorf("res meta = %+v", res)
	}
	if _, err := cli.Search(ctx, SearchQuery{Keyword: "   "}); err == nil {
		t.Error("blank keyword should fail")
	}
}

func TestLogin(t *testing.T) {
	var authHeader, gotPath, gotMethod string
	var body map[string]any
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		gotPath, gotMethod = r.URL.Path, r.Method
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		respond(t, w, http.StatusOK, "{\"code\":200,\"data\":{\"accessToken\":\"jwt-token\",\"tokenId\":\"tid\",\"mfaRecoveryCodesRemaining\":3,\"mfaVerified\":true},\"timestamp\":\"t\"}")
	})
	cli := newTestClient(t, srv, nil) // configured with AK.SK: login must not leak it
	res, err := cli.Login(context.Background(), LoginRequest{Username: "admin", Password: "secret", TOTPCode: "123456"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != PathLogin {
		t.Errorf("login request = %s %s", gotMethod, gotPath)
	}
	if authHeader != "" {
		t.Errorf("login must not send configured credentials, got %q", authHeader)
	}
	if body["username"] != "admin" || body["userSource"] != "dao" || body["totpCode"] != "123456" {
		t.Errorf("login body = %v", body)
	}
	if body["password"] != base64.StdEncoding.EncodeToString([]byte("secret")) {
		t.Errorf("login password not base64 encoded: %v", body["password"])
	}
	if res.AccessToken != "jwt-token" || res.TokenID != "tid" || res.MFARecoveryCodesRemaining != 3 || !res.MFAVerified {
		t.Errorf("login result = %+v", res)
	}
	if _, err := cli.Login(context.Background(), LoginRequest{Username: "admin"}); err == nil {
		t.Error("empty password should fail")
	}
	if _, err := cli.Login(context.Background(), LoginRequest{Password: "x"}); err == nil {
		t.Error("empty username should fail")
	}
}

func TestSpecFixtures(t *testing.T) {
	dir := filepath.Join("..", "spec", "fixtures")
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Skipf("fixture %s not available: %v", name, err)
		}
		return data
	}

	var out map[string]any
	if err := DecodeEnvelope(read("envelope_success.json"), &out); err != nil {
		t.Fatalf("DecodeEnvelope(envelope_success): %v", err)
	}
	if out["name"] == nil {
		t.Errorf("envelope_success data = %v", out)
	}

	apiErr := newAPIError(http.StatusForbidden, "rid-fixture", read("envelope_error_forbidden.json"))
	if apiErr.StatusCode != http.StatusForbidden || apiErr.Code != http.StatusForbidden || apiErr.Message == "" || !errors.Is(apiErr, ErrForbidden) {
		t.Errorf("envelope_error_forbidden -> %+v", apiErr)
	}

	pd := newAPIError(http.StatusNotFound, "", read("problem_detail_not_found.json"))
	if pd.Message != "No static resource api/not-exist" || !errors.Is(pd, ErrNotFound) {
		t.Errorf("problem_detail_not_found -> %+v", pd)
	}

	var clusterPage Page[Cluster]
	if err := json.Unmarshal(read("cluster_list_page.json"), &clusterPage); err != nil {
		t.Fatalf("cluster_list_page: %v", err)
	}
	if clusterPage.Total != 1 || len(clusterPage.List) != 1 || clusterPage.List[0].Metadata.ResourceVersion != 42 {
		t.Errorf("cluster_list_page = %+v", clusterPage)
	}

	var plans Page[ChangePlan]
	if err := json.Unmarshal(read("change_plan_list.json"), &plans); err != nil {
		t.Fatalf("change_plan_list: %v", err)
	}
	if plans.Total != 1 || len(plans.List) != 1 || plans.List[0].PlanID != "plan-fixture" || len(plans.List[0].Steps) != 1 {
		t.Errorf("change_plan_list = %+v", plans)
	}

	detail, err := decodePlanResponse(&Response{StatusCode: http.StatusOK, Body: read("change_plan_detail.json")})
	if err != nil {
		t.Fatalf("change_plan_detail: %v", err)
	}
	if detail.Plan == nil || detail.Plan.ApprovalToken != "approval-token-fixture" {
		t.Errorf("change_plan_detail = %+v", detail.Plan)
	}

	if _, err := decodePlanResponse(&Response{StatusCode: http.StatusOK, Body: read("change_plan_operation_error.json")}); !errors.Is(err, ErrOperationFailed) {
		t.Errorf("change_plan_operation_error err = %v, want ErrOperationFailed", err)
	}

	var auditPage AuditPage
	if err := json.Unmarshal(read("audit_events_page.json"), &auditPage); err != nil {
		t.Fatalf("audit_events_page: %v", err)
	}
	if len(auditPage.Items) != 1 || auditPage.Items[0].EventID != "event-fixture" || !auditPage.HasMore || auditPage.NextCursor != "cursor-fixture" {
		t.Errorf("audit_events_page = %+v", auditPage)
	}

	var health Health
	if err := json.Unmarshal(read("healthz.json"), &health); err != nil || health.Status != "ok" {
		t.Errorf("healthz = %+v, %v", health, err)
	}
	var notReady Health
	if err := json.Unmarshal(read("readyz_not_ready.json"), &notReady); err != nil || notReady.Status != "not_ready" || notReady.Checks["database"] != "down" {
		t.Errorf("readyz_not_ready = %+v, %v", notReady, err)
	}
}
