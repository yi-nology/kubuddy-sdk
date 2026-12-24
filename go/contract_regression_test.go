package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDoBodyContentTypeContract(t *testing.T) {
	var gotCT []string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = slices.Clone(r.Header.Values("Content-Type"))
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	newCli := func(t *testing.T, opts ...Option) *Client {
		t.Helper()
		all := append([]Option{WithBaseURL(srv.URL), WithAccessKey("ak", "sk"), WithRetry(0, 0)}, opts...)
		cli, err := NewClient(all...)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		return cli
	}
	yamlBody := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n"
	cases := []struct {
		name     string
		opts     []Option
		body     any
		wantCT   []string
		wantBody string
	}{
		{name: "raw string has no implicit json content-type", body: yamlBody, wantCT: nil, wantBody: yamlBody},
		{name: "raw bytes has no implicit json content-type", body: []byte(yamlBody), wantCT: nil, wantBody: yamlBody},
		{name: "raw reader has no implicit json content-type", body: strings.NewReader(yamlBody), wantCT: nil, wantBody: yamlBody},
		{
			name:     "with header overrides raw content-type",
			opts:     []Option{WithHeader("Content-Type", "application/yaml")},
			body:     yamlBody,
			wantCT:   []string{"application/yaml"},
			wantBody: yamlBody,
		},
		{
			name:     "json body defaults to application/json",
			body:     map[string]string{"a": "b"},
			wantCT:   []string{"application/json"},
			wantBody: `{"a":"b"}`,
		},
		{
			name:     "with header overrides json content-type without duplicates",
			opts:     []Option{WithHeader("Content-Type", "application/merge-patch+json")},
			body:     map[string]int{"n": 1},
			wantCT:   []string{"application/merge-patch+json"},
			wantBody: `{"n":1}`,
		},
		{
			name: "last WithHeader content-type wins",
			opts: []Option{
				WithHeader("Content-Type", "application/json"),
				WithHeader("Content-Type", "application/strategic-merge-patch+json"),
			},
			body:     `{"spec":{}}`,
			wantCT:   []string{"application/strategic-merge-patch+json"},
			wantBody: `{"spec":{}}`,
		},
		{
			name: "injector can set content-type",
			opts: []Option{WithHeaderInjector(func(_ context.Context, h http.Header) {
				h.Set("Content-Type", "application/octet-stream")
			})},
			body:     []byte("bin"),
			wantCT:   []string{"application/octet-stream"},
			wantBody: "bin",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCT = nil
			gotBody = ""
			cli := newCli(t, tc.opts...)
			if _, err := cli.Do(context.Background(), http.MethodPost, "/k8s-api/c1/api/v1/namespaces/default/configmaps", nil, tc.body); err != nil {
				t.Fatalf("Do: %v", err)
			}
			if !slices.Equal(gotCT, tc.wantCT) {
				t.Errorf("Content-Type = %v, want %v", gotCT, tc.wantCT)
			}
			if gotBody != tc.wantBody {
				t.Errorf("body = %q, want %q", gotBody, tc.wantBody)
			}
		})
	}
}

func TestLoginErrorContract(t *testing.T) {
	runLogin := func(t *testing.T, status int, body string) (*LoginResult, error) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != PathLogin || r.Method != http.MethodPost {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
		defer srv.Close()
		cli, err := NewClient(WithBaseURL(srv.URL))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		return cli.Login(context.Background(), LoginRequest{Username: "admin", Password: "wrong"})
	}

	t.Run("bad credentials 401", func(t *testing.T) {
		res, err := runLogin(t, http.StatusUnauthorized, `{"code":401,"message":"用户名或密码错误","timestamp":"t"}`)
		if res != nil {
			t.Fatalf("res = %+v, want nil", res)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("err = %T %v, want *APIError", err, err)
		}
		if apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != http.StatusUnauthorized || apiErr.Message != "用户名或密码错误" {
			t.Errorf("apiErr = %+v", apiErr)
		}
		if !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrBadRequest) || errors.Is(err, ErrMFARequired) {
			t.Errorf("classification: ErrUnauthorized=%v ErrBadRequest=%v ErrMFARequired=%v", errors.Is(err, ErrUnauthorized), errors.Is(err, ErrBadRequest), errors.Is(err, ErrMFARequired))
		}
		if len(apiErr.Data) != 0 {
			t.Errorf("Data = %s, want nil", apiErr.Data)
		}
	})

	t.Run("locked account 401 keeps accessState data", func(t *testing.T) {
		_, err := runLogin(t, http.StatusUnauthorized, `{"code":401,"message":"账号已锁定","data":{"accessState":"locked"},"timestamp":"t"}`)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("err = %v", err)
		}
		var data struct {
			AccessState string `json:"accessState"`
		}
		if err := json.Unmarshal(apiErr.Data, &data); err != nil || data.AccessState != "locked" {
			t.Errorf("Data = %s (err %v), want accessState=locked", apiErr.Data, err)
		}
	})

	t.Run("MFA required 400 returns typed error", func(t *testing.T) {
		_, err := runLogin(t, http.StatusBadRequest, `{"code":400,"message":"MFA 校验码必填","data":{"mfaRequired":true},"timestamp":"t"}`)
		if !errors.Is(err, ErrMFARequired) || !errors.Is(err, ErrBadRequest) {
			t.Fatalf("err = %v, want ErrMFARequired and ErrBadRequest", err)
		}
		var mfaErr *MFARequiredError
		if !errors.As(err, &mfaErr) {
			t.Fatalf("err = %T, want *MFARequiredError", err)
		}
		if mfaErr.StatusCode != http.StatusBadRequest || mfaErr.Message != "MFA 校验码必填" {
			t.Errorf("mfaErr = %+v", mfaErr)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) { // errors.As must traverse the embedded APIError
			t.Fatalf("err does not expose *APIError: %v", err)
		}
		if !isMFARequired(apiErr) || len(apiErr.RawBody) == 0 {
			t.Errorf("apiErr = %+v, want mfaRequired data and RawBody", apiErr)
		}
	})

	t.Run("MFA invalid 400 is plain APIError", func(t *testing.T) {
		_, err := runLogin(t, http.StatusBadRequest, `{"code":400,"message":"MFA 校验码无效","timestamp":"t"}`)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !errors.Is(err, ErrBadRequest) {
			t.Fatalf("err = %v, want *APIError(ErrBadRequest)", err)
		}
		var mfaErr *MFARequiredError
		if errors.As(err, &mfaErr) || errors.Is(err, ErrMFARequired) {
			t.Errorf("err = %v, want non-MFA error", err)
		}
	})

	t.Run("server error 500", func(t *testing.T) {
		_, err := runLogin(t, http.StatusInternalServerError, `{"code":500,"message":"签发令牌失败","timestamp":"t"}`)
		if !errors.Is(err, ErrServer) {
			t.Errorf("err = %v, want ErrServer", err)
		}
	})
}

func TestFilterQueryEncoding(t *testing.T) {
	var gotQuery map[string][]string
	capture := func(t *testing.T, response string) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, response)
		}))
	}
	checkQuery := func(t *testing.T, want map[string]string) {
		t.Helper()
		for key, val := range want {
			if got := gotQuery[key]; len(got) != 1 || got[0] != val {
				t.Errorf("query %s = %v, want [%s] (all=%v)", key, got, val, gotQuery)
			}
		}
	}

	t.Run("change plans filters", func(t *testing.T) {
		srv := capture(t, `{"list":[],"pageNum":2,"pageSize":50,"total":0}`)
		defer srv.Close()
		cli, err := NewClient(WithBaseURL(srv.URL), WithToken("jwt"))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		_, err = cli.ListChangePlans(context.Background(), ChangePlanQuery{
			PageNum: 2, PageSize: 50, Status: "PENDING", PlanID: "plan-1", ClientName: "release-bot",
			TaskID: "task-1", ClusterID: "cluster-1", Namespace: "prod", DangerLevel: "high",
			Keyword: "deploy", ExpiresWithinMinutes: 30, SortBy: "createdAt", SortOrder: "desc",
		})
		if err != nil {
			t.Fatalf("ListChangePlans: %v", err)
		}
		checkQuery(t, map[string]string{
			"pageNum": "2", "pageSize": "50", "status": "PENDING", "planId": "plan-1", "clientName": "release-bot",
			"taskId": "task-1", "clusterId": "cluster-1", "namespace": "prod", "dangerLevel": "high",
			"keyword": "deploy", "expiresWithinMinutes": "30", "sortBy": "createdAt", "sortOrder": "desc",
		})
	})

	t.Run("cluster cache node filters", func(t *testing.T) {
		srv := capture(t, `{"code":200,"data":{"list":[],"pageNum":1,"pageSize":10,"total":0},"timestamp":"t"}`)
		defer srv.Close()
		cli, err := NewClient(WithBaseURL(srv.URL), WithAccessKey("ak", "sk"))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		_, err = cli.ListCachedObjects(context.Background(), ClusterCacheQuery{
			PageNum: 1, PageSize: 10, APIGroup: "", Resource: "nodes", Namespaced: false,
			ClusterID: "cluster-1", LabelSelector: "app=web", TaintSelector: "dedicated=gpu:NoSchedule", NodeStatus: "ready",
		})
		if err != nil {
			t.Fatalf("ListCachedObjects: %v", err)
		}
		checkQuery(t, map[string]string{
			"resource": "nodes", "clusterId": "cluster-1",
			"labelSelector": "app=web", "taintSelector": "dedicated=gpu:NoSchedule", "nodeStatus": "ready",
		})
	})

	t.Run("cluster time range filters", func(t *testing.T) {
		srv := capture(t, `{"code":200,"data":{"list":[],"pageNum":1,"pageSize":10,"total":0},"timestamp":"t"}`)
		defer srv.Close()
		cli, err := NewClient(WithBaseURL(srv.URL), WithAccessKey("ak", "sk"))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		_, err = cli.ListClusters(context.Background(), ClusterListQuery{
			PageNum: 1, PageSize: 10, StartTime: "2026-12-01T00:00:00Z", EndTime: "2026-12-02T00:00:00Z",
		})
		if err != nil {
			t.Fatalf("ListClusters: %v", err)
		}
		checkQuery(t, map[string]string{
			"startTime": "2026-12-01T00:00:00Z", "endTime": "2026-12-02T00:00:00Z",
		})
	})
}

func TestSpecErrorFixtures(t *testing.T) {
	dir := filepath.Join("..", "spec", "fixtures")
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Skipf("fixture %s not available: %v", name, err)
		}
		return data
	}

	unauth := newAPIError(http.StatusUnauthorized, "rid", read("change_plan_error_unauthorized.json"))
	if unauth.Message != "unauthorized: change-plan operations require an authenticated user" || !errors.Is(unauth, ErrUnauthorized) || len(unauth.Data) != 0 {
		t.Errorf("change_plan_error_unauthorized -> %+v", unauth)
	}
	forbid := newAPIError(http.StatusForbidden, "rid", read("change_plan_error_forbidden.json"))
	if forbid.Message != "forbidden: only the plan owner can operate on this plan" || !errors.Is(forbid, ErrForbidden) || len(forbid.Data) != 0 {
		t.Errorf("change_plan_error_forbidden -> %+v", forbid)
	}
	mfaBytes := read("login_mfa_required_error.json")
	mfa := newAPIError(http.StatusBadRequest, "", mfaBytes)
	if mfa.StatusCode != http.StatusBadRequest || mfa.Code != http.StatusBadRequest || !errors.Is(mfa, ErrBadRequest) || !isMFARequired(mfa) {
		t.Errorf("login_mfa_required_error -> %+v", mfa)
	}
	// decodeEnvelopeResponse must also retain envelope data on error.
	var out LoginResult
	err := DecodeEnvelope(mfaBytes, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !isMFARequired(apiErr) {
		t.Errorf("DecodeEnvelope(login_mfa_required_error) err = %v", err)
	}
	bad := newAPIError(http.StatusUnauthorized, "", read("login_bad_credentials_error.json"))
	if bad.StatusCode != http.StatusUnauthorized || bad.Message != "用户名或密码错误" || !errors.Is(bad, ErrUnauthorized) {
		t.Errorf("login_bad_credentials_error -> %+v", bad)
	}
	nf := newAPIError(http.StatusNotFound, "", read("cluster_not_found_envelope.json"))
	if nf.Code != http.StatusNotFound || nf.Message != "cluster.kuboard.cn/v4/Cluster/cluster-fixture is not found." || !errors.Is(nf, ErrNotFound) {
		t.Errorf("cluster_not_found_envelope -> %+v", nf)
	}
}
