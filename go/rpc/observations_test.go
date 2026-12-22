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
