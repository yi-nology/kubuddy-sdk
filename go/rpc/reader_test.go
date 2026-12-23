package rpc

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/kitex/client/callopt"
	pkgerrors "github.com/oekit/pkg/errors"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

type scriptedClient struct {
	clusters func(*ListClustersReq) (*ListClustersResp, error)
	cluster  func(*GetClusterReq) (*GetClusterResp, error)
	objects  func(*ListK8sObjectsReq) (*ListK8sObjectsResp, error)
	plans    func(*ListChangePlansReq) (*ListChangePlansResp, error)
	plan     func(*GetChangePlanReq) (*GetChangePlanResp, error)
}

func (s *scriptedClient) ListClusters(_ context.Context, q *ListClustersReq, _ ...callopt.Option) (*ListClustersResp, error) {
	return s.clusters(q)
}
func (s *scriptedClient) GetCluster(_ context.Context, q *GetClusterReq, _ ...callopt.Option) (*GetClusterResp, error) {
	return s.cluster(q)
}
func (s *scriptedClient) ListK8sObjects(_ context.Context, q *ListK8sObjectsReq, _ ...callopt.Option) (*ListK8sObjectsResp, error) {
	return s.objects(q)
}
func (s *scriptedClient) ListChangePlans(_ context.Context, q *ListChangePlansReq, _ ...callopt.Option) (*ListChangePlansResp, error) {
	return s.plans(q)
}
func (s *scriptedClient) GetChangePlan(_ context.Context, q *GetChangePlanReq, _ ...callopt.Option) (*GetChangePlanResp, error) {
	return s.plan(q)
}

func wireCluster(uid string) *KubuddyCluster {
	return &KubuddyCluster{Uid: uid, Name: "test", HealthStatus: "ready", PayloadJson: `{"metadata":{"uid":"` + uid + `","name":"test"},"spec":{"description":"demo"},"status":{"status":"ready"}}`}
}

func TestReaderQueries(t *testing.T) {
	ctx := t.Context()
	c := wireCluster("c1")
	p := &ChangePlan{PlanId: "p1", UserId: "owner", ClientName: "worker", Status: "PENDING", PayloadJson: `{"planId":"p1","userId":"owner","clientName":"worker","status":"PENDING","steps":[{"stepId":"step","args":{"field":true}}],"approvalToken":"do-not-forward"}`}
	mock := &scriptedClient{
		clusters: func(q *ListClustersReq) (*ListClustersResp, error) {
			if q.GetUid() != "c1" || q.GetName() != "test" || q.GetHealthStatus() != "ready" || q.GetImportType() != "kubeconfig" || q.GetImportStatus() != "success" || q.GetSortBy() != "name" || q.GetSortOrder() != "asc" || q.GetPageNum() != 1 || q.GetPageSize() != 10 {
				t.Fatal("incorrect cluster request")
			}
			return &ListClustersResp{List: []*KubuddyCluster{c}, Total: 1, PageNum: 1, PageSize: 10}, nil
		},
		cluster: func(q *GetClusterReq) (*GetClusterResp, error) {
			if q.Uid != "c1" {
				t.Fatal("wrong uid")
			}
			return &GetClusterResp{Cluster: c}, nil
		},
		objects: func(q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
			if q.GetClusterId() != "c1" || q.ApiGroup == nil || q.GetApiGroup() != "" || q.GetResource() != "pods" || q.GetName() != "api" || q.GetAliveType() != "dead" || q.GetOrderBy() != "name" || q.GetSortOrder() != "desc" || q.GetPageNum() != 1 || q.GetPageSize() != 10 {
				t.Fatal("incorrect cache request")
			}
			item := &K8sCacheItem{Id: "obj", ClusterId: "c1", DeleteTime: "then", PayloadJson: `{"id":"obj","clusterId":"c1","data":{"kind":"Pod"},"deleteTime":"then"}`}
			return &ListK8sObjectsResp{List: []*K8sCacheItem{item}, Total: 1, PageNum: 1, PageSize: 10}, nil
		},
		plans: func(q *ListChangePlansReq) (*ListChangePlansResp, error) {
			if q.GetClientName() != "worker" || q.GetPlanId() != "p1" || q.GetStatus() != "PENDING" || q.GetPageNum() != 1 || q.GetPageSize() != 20 {
				t.Fatal("incorrect plan request")
			}
			return &ListChangePlansResp{List: []*ChangePlan{p}, Total: 1, PageNum: 1, PageSize: 20}, nil
		},
		plan: func(q *GetChangePlanReq) (*GetChangePlanResp, error) {
			if q.PlanId != "p1" {
				t.Fatal("wrong plan id")
			}
			return &GetChangePlanResp{Plan: p}, nil
		},
	}
	r, err := WrapReader(mock)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := r.GetCluster(ctx, "c1")
	if err != nil || cluster.Spec.Description != "demo" {
		t.Fatal(err)
	}
	q := ClusterQuery{UID: "c1", Name: "test", HealthStatus: "ready", ImportType: "kubeconfig", ImportStatus: "success", SortBy: "name", SortOrder: "asc"}
	page, err := r.ListClusters(ctx, q)
	if err != nil || page.List[0].Status.Status != "ready" || q.PageSize != 0 {
		t.Fatal(err)
	}
	objects := 0
	for o, err := range r.IterK8sObjects(ctx, ObjectQuery{ClusterID: "c1", Resource: "pods", Name: "api", Deleted: true, OrderBy: "name", SortOrder: "desc"}) {
		if err != nil || o.ID != "obj" || o.DeleteTime == nil || string(o.Data) != `{"kind":"Pod"}` {
			t.Fatal("wrong cache row", err)
		}
		objects++
	}
	plan, err := r.GetChangePlan(ctx, "p1")
	if err != nil || plan.ApprovalToken != "" || plan.Steps[0].Args["field"] != true {
		t.Fatal("expected typed plan with no approval token", err)
	}
	plans := 0
	for plan, err := range r.IterChangePlans(ctx, PlanQuery{ClientName: "worker", PlanID: "p1", Status: "PENDING"}) {
		if err != nil || plan.ApprovalToken != "" || plan.PlanID != "p1" {
			t.Fatal(err)
		}
		plans++
	}
	if objects != 1 || plans != 1 {
		t.Fatal("missing typed results")
	}
}

func TestReaderRejectsBadInputAndWireDrift(t *testing.T) {
	ctx := t.Context()
	if _, err := NewReader(nil); !errors.Is(err, ErrMissingNNS) {
		t.Fatal(err)
	}
	if _, err := WrapReader(nil); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal(err)
	}
	mock := new(scriptedClient)
	r, err := WrapReader(mock)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []ClusterQuery{{PageSize: -1}, {PageNum: -1}, {PageSize: 2, PageNum: math.MaxInt64}} {
		if _, err := r.ListClusters(ctx, q); !errors.Is(err, kubuddy.ErrBadRequest) {
			t.Fatal("invalid offset accepted")
		}
	}
	if _, err := r.GetCluster(ctx, " "); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal(err)
	}
	if _, err := r.GetChangePlan(ctx, ""); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal(err)
	}
	if _, err := r.ListK8sObjects(ctx, ObjectQuery{}); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.ListChangePlans(stopped, PlanQuery{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c := wireCluster("c1")
	for _, page := range []*ListClustersResp{nil, {}, {PageNum: 1, PageSize: 10, Total: -1}, {PageNum: 1, PageSize: 10, Total: 2, List: []*KubuddyCluster{c}},
		{PageNum: 2, PageSize: 10, Total: 11, List: []*KubuddyCluster{c}}, {PageNum: 1, PageSize: 10, Total: 1, List: []*KubuddyCluster{nil}},
		{PageNum: 1, PageSize: 10, Total: 2, List: []*KubuddyCluster{c, c}}, {PageNum: 1, PageSize: 10, Total: 1, List: []*KubuddyCluster{{Uid: "c1", PayloadJson: "null"}}}} {
		mock.clusters = func(*ListClustersReq) (*ListClustersResp, error) { return page, nil }
		if result, err := r.ListClusters(ctx, ClusterQuery{}); result != nil || !errors.Is(err, ErrInvalidResponse) {
			t.Fatal("bad page accepted")
		}
	}
	mock.cluster = func(*GetClusterReq) (*GetClusterResp, error) { return &GetClusterResp{Cluster: c}, nil }
	if _, err := r.GetCluster(ctx, "another"); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal("wrong uid accepted")
	}
	c.PayloadJson = strings.Replace(c.PayloadJson, "ready", "stale", 1)
	if _, err := r.GetCluster(ctx, "c1"); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal("inconsistent health accepted")
	}
	mock.plan = func(*GetChangePlanReq) (*GetChangePlanResp, error) {
		return &GetChangePlanResp{Plan: &ChangePlan{PlanId: "p", UserId: "user", PayloadJson: `{"planId":"p","userId":"other"}`}}, nil
	}
	if _, err := r.GetChangePlan(ctx, "p"); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal("wrong owner accepted")
	}
	mock.objects = func(*ListK8sObjectsReq) (*ListK8sObjectsResp, error) { return examplePage(), nil }
	if _, err := r.ListK8sObjects(ctx, ObjectQuery{ClusterID: "other", Resource: "deployments", PageSize: 32}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal("unexpected cluster accepted")
	}
	mock.plans = func(*ListChangePlansReq) (*ListChangePlansResp, error) {
		return nil, pkgerrors.NewBizError(CodeForbidden, "hidden")
	}
	if _, err := r.ListChangePlans(ctx, PlanQuery{}); !errors.Is(err, kubuddy.ErrForbidden) || Code(err) != CodeForbidden {
		t.Fatal("business error lost")
	}
}

func TestReaderIteratesLazily(t *testing.T) {
	for _, mode := range []string{"normal", "break", "cancel", "duplicate", "total changed"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			mock := &scriptedClient{clusters: func(q *ListClustersReq) (*ListClustersResp, error) {
				calls++
				if q.GetPageNum() != int64(calls) || q.GetPageSize() != 2 || q.GetName() != "test" {
					t.Fatal("unexpected request")
				}
				p := &ListClustersResp{PageNum: int64(calls), PageSize: 2, Total: 3, List: []*KubuddyCluster{wireCluster("a"), wireCluster("b")}}
				if calls == 2 {
					p.List = []*KubuddyCluster{wireCluster("c")}
					if mode == "duplicate" {
						p.List[0] = wireCluster("a")
					}
					if mode == "total changed" {
						p.Total = 4
						p.List = append(p.List, wireCluster("d"))
					}
				}
				return p, nil
			}}
			r, err := WrapReader(mock)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			var failure error
			for c, err := range r.IterClusters(ctx, ClusterQuery{Name: "test", PageSize: 2}) {
				if err != nil {
					failure = err
					break
				}
				ids = append(ids, c.Metadata.UID)
				if mode == "break" {
					break
				}
				if mode == "cancel" {
					cancel()
				}
			}
			switch mode {
			case "normal":
				if calls != 2 || failure != nil || !slices.Equal(ids, []string{"a", "b", "c"}) {
					t.Fatal("incomplete results")
				}
			case "break":
				if calls != 1 || len(ids) != 1 || failure != nil {
					t.Fatal("prefetched after break")
				}
			case "cancel":
				if calls != 1 || len(ids) != 1 || !errors.Is(failure, context.Canceled) {
					t.Fatal("did not cancel within page")
				}
			default:
				if calls != 2 || len(ids) != 2 || !errors.Is(failure, ErrInvalidResponse) {
					t.Fatal("pagination change went unnoticed")
				}
			}
		})
	}
}
