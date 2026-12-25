package rpc

import (
	"testing"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

func deploymentRow(id, cluster, namespace, name, container, image string) *K8sCacheItem {
	payload := `{"id":"` + id + `","clusterId":"` + cluster + `","clusterName":"c","healthValue":1,"data":{"kind":"Deployment","apiVersion":"apps/v1","metadata":{"name":"` + name + `","namespace":"` + namespace + `","uid":"uid-` + name + `","generation":2,"resourceVersion":"7"},"spec":{"replicas":2,"template":{"spec":{"containers":[{"name":"` + container + `","image":"` + image + `"}]}}},"status":{"observedGeneration":2,"replicas":2,"updatedReplicas":2,"readyReplicas":2,"availableReplicas":2}}}`
	return &K8sCacheItem{Id: id, ClusterId: cluster, ClusterName: "c", HealthValue: 1, PayloadJson: payload}
}

func TestListDeploymentsFiltersNamespace(t *testing.T) {
	ctx := t.Context()
	rows := []*K8sCacheItem{
		deploymentRow("obj-a", "c1", "fuxi", "alpha", "app", "harbor/alpha:v1"),
		deploymentRow("obj-b", "c1", "other", "beta", "app", "harbor/beta:v1"),
	}
	mock := &scriptedClient{objects: func(q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		if q.GetClusterId() != "c1" || q.GetApiGroup() != "apps" || q.GetResource() != "deployments" {
			t.Fatalf("unexpected cache query: %+v", q)
		}
		return &ListK8sObjectsResp{List: rows, Total: int64(len(rows)), PageNum: q.GetPageNum(), PageSize: q.GetPageSize()}, nil
	}}
	r, err := WrapReader(mock)
	if err != nil {
		t.Fatal(err)
	}

	states, err := r.ListDeployments(ctx, DeploymentQuery{ClusterID: "c1", Namespace: "fuxi"})
	if err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}
	if len(states) != 1 {
		t.Fatalf("expected one namespace match, got %d", len(states))
	}
	got := states[0]
	if got.Name != "alpha" || got.Container != "app" || got.Image != "harbor/alpha:v1" {
		t.Fatalf("unexpected state: %+v", got)
	}
	if got.Desired == nil || *got.Desired != 2 || got.Ready != 2 {
		t.Fatalf("unexpected replica view: %+v", got)
	}
}

func TestListDeploymentsRequiresCluster(t *testing.T) {
	ctx := t.Context()
	r, err := WrapReader(&scriptedClient{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ListDeployments(ctx, DeploymentQuery{}); err == nil {
		t.Fatal("expected bad request without cluster id")
	}
	_ = kubuddy.Page[DeploymentState]{}
}
