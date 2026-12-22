package rpc

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/kitex/client/callopt"
)

//go:embed testdata/deployment-observation.json
var fixture string

type sampleReader struct {
	t    *testing.T
	page *ListK8sObjectsResp
	err  error
}

func (r sampleReader) ListK8sObjects(_ context.Context, q *ListK8sObjectsReq, _ ...callopt.Option) (*ListK8sObjectsResp, error) {
	r.t.Helper()
	if q.GetClusterId() != "cluster-1" || q.GetApiGroup() != "apps" || q.GetResource() != "deployments" ||
		q.GetPageNum() != 1 || q.GetPageSize() != 32 || q.Name != nil || q.AliveType != nil || q.OrderBy != nil || q.SortOrder != nil {
		r.t.Fatal("unexpected observer query")
	}
	return r.page, r.err
}

func TestObserveDeployments(t *testing.T) {
	scope := DeploymentScope{ClusterID: "cluster-1", ClusterName: "example", Namespace: "web", Targets: map[string]string{"api": "app"}}
	item := &K8sCacheItem{Id: "sample-cache-id", ClusterId: "cluster-1", ClusterName: "example", PayloadJson: fixture}
	r := sampleReader{t: t, page: &ListK8sObjectsResp{PageNum: 1, PageSize: 32, Total: 1, List: []*K8sCacheItem{item}}}
	views, err := ObserveDeployments(t.Context(), r, scope)
	if err != nil || len(views["api"].Rollout.Pods) != 1 || views["api"].Rollout.Pods[0].Restarts != 2 || !views["api"].Rollout.Pods[0].Ready {
		t.Fatal("expected one ready Pod", err)
	}
	for _, pair := range [][2]string{
		{"sample-cache-id", "wrong"}, {"cluster-1", "other"}, {"example", "foreign"}, {"\"web\"", "\"other\""},
		{"\"app\"", "\"sidecar\""}, {"\"schema\":1", "\"schema\":2"}, {"\"rollout\"", "\"none\""},
		{"\"restarts\":2", "\"restarts\":-1"}, {"\"uid\":\"sample-uid\"", "\"uid\":\"\""},
	} {
		item.PayloadJson = strings.ReplaceAll(fixture, pair[0], pair[1])
		if _, err := ObserveDeployments(t.Context(), r, scope); !errors.Is(err, ErrInvalidObservation) {
			t.Errorf("invalid response accepted for %s", pair[0])
		}
	}
	item.PayloadJson = fixture
	r.page.Total = 2
	if _, err := ObserveDeployments(t.Context(), r, scope); !errors.Is(err, ErrInvalidObservation) {
		t.Fatal("accepted truncated page")
	}
	r.page.Total = 1
	scope.Targets["api2"] = "app"
	if _, err := ObserveDeployments(t.Context(), r, scope); !errors.Is(err, ErrInvalidObservation) {
		t.Fatal("accepted missing deployment")
	}
	r.err = errors.New("forbidden")
	if _, err := ObserveDeployments(t.Context(), r, scope); !errors.Is(err, r.err) {
		t.Fatal("lost RPC status")
	}
}

func TestDeploymentSnapshotMissingAndInvalidRows(t *testing.T) {
	scope := DeploymentScope{
		ClusterID: "cluster-1", ClusterName: "example", Namespace: "web",
		Targets: map[string]string{"worker": "app", "api": "app", "cron": "app"},
	}
	item := &K8sCacheItem{Id: "sample-cache-id", ClusterId: "cluster-1", ClusterName: "example", PayloadJson: fixture}
	page := &ListK8sObjectsResp{PageNum: 1, PageSize: 32}
	r := sampleReader{t: t, page: page}
	got, err := ObserveDeploymentSnapshot(t.Context(), r, scope)
	if err != nil || len(got.Items) != 0 || strings.Join(got.Missing, ",") != "api,cron,worker" {
		t.Fatal("empty cache should mark every target missing")
	}
	page.List, page.Total = []*K8sCacheItem{item}, 1
	got, err = ObserveDeploymentSnapshot(t.Context(), r, scope)
	if err != nil || len(got.Items) != 1 || got.Items["api"].ID != item.Id || strings.Join(got.Missing, ",") != "cron,worker" {
		t.Fatal("valid rows and absent targets must stay distinct")
	}
	page.Total = 2
	invalid := func(name string) {
		t.Helper()
		if res, err := ObserveDeploymentSnapshot(t.Context(), r, scope); res != nil || !errors.Is(err, ErrInvalidObservation) {
			t.Fatalf("accepted %s as a partial snapshot", name)
		}
	}
	invalid("truncated page")
	peer := *item
	peer.Id = "second-cache-id"
	page.List = append(page.List, &peer)
	payload := strings.NewReplacer("sample-cache-id", peer.Id, "api-123-xyz", "worker-123-xyz",
		`"name":"api"`, `"name":"worker"`, "sample-uid", "worker-uid").Replace(fixture)
	for _, change := range [][3]string{
		{"worker-uid", "sample-uid", "duplicate UID"},
		{"worker-123-xyz", "api-123-xyz", "duplicate Pod"},
		{"1800000007", "1800000008", "mixed sample"},
		{`"name":"worker"`, `"name":"api"`, "duplicate name"},
		{`"name":"worker"`, `"name":"foreign"`, "unexpected target"},
		{"worker-123-xyz", "", "malformed Pod"},
	} {
		peer.PayloadJson = strings.ReplaceAll(payload, change[0], change[1])
		invalid(change[2])
	}
	peer.PayloadJson = payload
	got, err = ObserveDeploymentSnapshot(t.Context(), r, scope)
	if err != nil || len(got.Items) != 2 || got.Items["worker"].ID != peer.Id || strings.Join(got.Missing, ",") != "cron" {
		t.Fatal("expected two validated targets and one missing target")
	}
}
