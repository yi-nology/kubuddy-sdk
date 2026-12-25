package rpc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

const (
	observerReplicaSetJSON = `{"kind":"ReplicaSet","clusterId":"cluster-1","clusterName":"example","name":"api-1","uid":"rs1","deploymentName":"api","deploymentUID":"dep1","replicas":2,"readyReplicas":1,"availableReplicas":1,"createdAt":"2026-12-24T01:00:00Z","deleting":false}`
	observerPodJSON        = `{"kind":"Pod","clusterId":"cluster-1","clusterName":"example","name":"api-1-abc","uid":"p1","deploymentName":"api","replicaSetName":"api-1","phase":"Running","nodeName":"node-a","image":"demo:v1","ready":true,"restarts":2,"deleting":false,"createdAt":"2026-12-24T02:00:00Z"}`
	observerEventJSON      = `{"kind":"Event","clusterId":"cluster-1","clusterName":"example","name":"api-1-abc.backoff","uid":"e1","type":"Warning","reason":"BackOff","message":"restarting","count":3,"lastTimestamp":"2026-12-24T03:00:00Z","involvedKind":"Pod","involvedName":"api-1-abc","deploymentName":"api"}`
	observerServiceJSON    = `{"kind":"Service","clusterId":"cluster-1","clusterName":"example","name":"api","uid":"svc1","deploymentNames":["api"],"type":"ClusterIP","ports":[{"name":"http","port":80,"protocol":"TCP"}],"createdAt":"2026-12-24T00:00:00Z","deleting":false}`
)

func observerItem(uid, payload string) *K8sCacheItem {
	return &K8sCacheItem{Id: uid, ClusterId: "cluster-1", ClusterName: "example", PayloadJson: payload}
}

func observerPageFor(item *K8sCacheItem) *ListK8sObjectsResp {
	return &ListK8sObjectsResp{PageNum: 1, PageSize: DefaultObserverResourcePageSize, Total: 1, List: []*K8sCacheItem{item}}
}

func newResourceObserver(t *testing.T, fn readerFunc) *DeploymentObserver {
	t.Helper()
	file := filepath.Join(t.TempDir(), "client.json")
	replaceFile(t, file, testCredential("a"))
	o := &DeploymentObserver{file: file, scope: exampleScope(), slots: make(chan struct{}, 1)}
	o.reader = fn
	return o
}

func TestObserverResourceTree(t *testing.T) {
	var calls int
	o := newResourceObserver(t, func(ctx context.Context, q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		calls++
		if key, err := observerCredential(ctx); err != nil || key != testToken("a") || q.GetClusterId() != "cluster-1" ||
			q.GetPageNum() != 1 || q.GetPageSize() != DefaultObserverResourcePageSize {
			t.Fatalf("unexpected observer request or credential: %v", q)
		}
		switch q.GetResource() {
		case "replicasets":
			if q.GetApiGroup() != "apps" {
				t.Fatal("replicasets must use apps group")
			}
			return observerPageFor(observerItem("rs1", observerReplicaSetJSON)), nil
		case "pods":
			if q.GetApiGroup() != "" {
				t.Fatal("pods must use core group")
			}
			return observerPageFor(observerItem("p1", observerPodJSON)), nil
		case "events":
			if q.GetApiGroup() != "" {
				t.Fatal("events must use core group")
			}
			return observerPageFor(observerItem("e1", observerEventJSON)), nil
		case "services":
			if q.GetApiGroup() != "" {
				t.Fatal("services must use core group")
			}
			return observerPageFor(observerItem("svc1", observerServiceJSON)), nil
		default:
			t.Fatalf("unexpected resource %s", q.GetResource())
			return nil, nil
		}
	})

	sets, err := o.ListReplicaSets(t.Context(), ObserverResourceQuery{})
	if err != nil || len(sets.List) != 1 || sets.List[0].UID != "rs1" || sets.List[0].DeploymentName != "api" ||
		sets.List[0].Replicas != 2 || sets.List[0].ReadyReplicas != 1 || sets.List[0].CreatedAt == nil {
		t.Fatalf("unexpected ReplicaSet page: %+v err=%v", sets, err)
	}
	pods, err := o.ListPods(t.Context(), ObserverResourceQuery{})
	if err != nil || len(pods.List) != 1 || pods.List[0].UID != "p1" || pods.List[0].Image != "demo:v1" ||
		!pods.List[0].Ready || pods.List[0].Restarts != 2 {
		t.Fatalf("unexpected Pod page: %+v err=%v", pods, err)
	}
	events, err := o.ListEvents(t.Context(), ObserverResourceQuery{})
	if err != nil || len(events.List) != 1 || events.List[0].UID != "e1" || events.List[0].InvolvedName != "api-1-abc" ||
		events.List[0].Message != "restarting" {
		t.Fatalf("unexpected Event page: %+v err=%v", events, err)
	}
	services, err := o.ListServices(t.Context(), ObserverResourceQuery{})
	if err != nil || len(services.List) != 1 || services.List[0].UID != "svc1" ||
		len(services.List[0].DeploymentNames) != 1 || services.List[0].DeploymentNames[0] != "api" ||
		len(services.List[0].Ports) != 1 || services.List[0].Ports[0].Port != 80 {
		t.Fatalf("unexpected Service page: %+v err=%v", services, err)
	}
	if calls != 4 {
		t.Fatalf("calls=%d", calls)
	}

	// The exact name filter is forwarded and checked against the row identity.
	o.reader = readerFunc(func(_ context.Context, q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		if q.GetName() != "api-1-abc" || q.GetResource() != "pods" {
			t.Fatalf("name filter not forwarded: %v", q)
		}
		return observerPageFor(observerItem("p1", observerPodJSON)), nil
	})
	if page, err := o.ListPods(t.Context(), ObserverResourceQuery{Name: "api-1-abc"}); err != nil || len(page.List) != 1 {
		t.Fatalf("named Pod page: %+v err=%v", page, err)
	}
	o.reader = readerFunc(func(_ context.Context, _ *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		return observerPageFor(observerItem("e1", observerEventJSON)), nil
	})
	if page, err := o.ListEvents(t.Context(), ObserverResourceQuery{Name: "api-1-abc"}); err != nil || len(page.List) != 1 {
		t.Fatalf("named Event page: %+v err=%v", page, err)
	}
	if _, err := o.ListPods(t.Context(), ObserverResourceQuery{Name: "foreign"}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal("name filter mismatch accepted")
	}
}

func TestObserverResourceTreeRejectsInconsistentRows(t *testing.T) {
	o := newResourceObserver(t, nil)
	for _, tc := range []struct {
		name    string
		payload string
		item    *K8sCacheItem
		total   int64
		page    int64
		size    int64
	}{
		{"cluster mismatch", observerPodJSON, &K8sCacheItem{Id: "p1", ClusterId: "other", ClusterName: "example", PayloadJson: observerPodJSON}, 1, 1, DefaultObserverResourcePageSize},
		{"cluster name mismatch", observerPodJSON, &K8sCacheItem{Id: "p1", ClusterId: "cluster-1", ClusterName: "other", PayloadJson: observerPodJSON}, 1, 1, DefaultObserverResourcePageSize},
		{"uid mismatch", observerPodJSON, observerItem("other", observerPodJSON), 1, 1, DefaultObserverResourcePageSize},
		{"wrong kind", `{"kind":"Service","clusterId":"cluster-1","clusterName":"example","name":"api","uid":"rs1","deploymentName":"api","deploymentUID":"dep1"}`, observerItem("rs1", ""), 1, 1, DefaultObserverResourcePageSize},
		{"foreign deployment", `{"kind":"Pod","clusterId":"cluster-1","clusterName":"example","name":"other-1","uid":"p2","deploymentName":"other","replicaSetName":"other-1"}`, observerItem("p2", ""), 1, 1, DefaultObserverResourcePageSize},
		{"truncated total", observerPodJSON, observerItem("p1", observerPodJSON), 2, 1, DefaultObserverResourcePageSize},
		{"oversized total", observerPodJSON, observerItem("p1", observerPodJSON), MaxObserverResourceItems + 1, 1, DefaultObserverResourcePageSize},
		{"wrong page size", observerPodJSON, observerItem("p1", observerPodJSON), 1, 1, DefaultObserverResourcePageSize + 1},
		{"duplicate uid", observerPodJSON, observerItem("p1", observerPodJSON), 2, 1, DefaultObserverResourcePageSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := tc.item
			if item.PayloadJson == "" {
				item.PayloadJson = tc.payload
			}
			list := []*K8sCacheItem{item}
			if tc.name == "duplicate uid" {
				list = append(list, observerItem("p1", observerPodJSON))
			}
			o.reader = readerFunc(func(_ context.Context, _ *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
				return &ListK8sObjectsResp{PageNum: tc.page, PageSize: tc.size, Total: tc.total, List: list}, nil
			})
			if _, err := o.ListPods(t.Context(), ObserverResourceQuery{}); err == nil {
				t.Fatal("inconsistent observer page accepted")
			}
		})
	}

	// Invalid request bounds fail before RPC I/O.
	o.reader = readerFunc(func(context.Context, *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		t.Fatal("invalid query reached RPC")
		return nil, nil
	})
	for _, q := range []ObserverResourceQuery{{PageSize: MaxObserverResourcePageSize + 1}, {PageNum: -1}, {PageSize: -1}, {Name: string(make([]byte, 254))}} {
		if _, err := o.ListPods(t.Context(), q); err == nil {
			t.Fatalf("invalid query accepted: %+v", q)
		}
	}
}

func TestObserverResourceTreeUsesMountedCredentialAndLimit(t *testing.T) {
	file := filepath.Join(t.TempDir(), "client.json")
	replaceFile(t, file, testCredential("a"))
	o := &DeploymentObserver{file: file, scope: exampleScope(), slots: make(chan struct{}, 1)}
	var calls int
	o.reader = readerFunc(func(ctx context.Context, _ *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		calls++
		key, err := observerCredential(ctx)
		if calls == 1 && (err != nil || key != testToken("a")) {
			t.Fatal("first call did not use the mounted credential")
		}
		if calls == 2 && (err != nil || key != testToken("b")) {
			t.Fatal("rotation was not picked up")
		}
		return observerPageFor(observerItem("p1", observerPodJSON)), nil
	})
	if _, err := o.ListPods(t.Context(), ObserverResourceQuery{}); err != nil {
		t.Fatal(err)
	}
	replaceFile(t, file, testCredential("b"))
	if _, err := o.ListPods(t.Context(), ObserverResourceQuery{}); err != nil {
		t.Fatal(err)
	}
	o.slots <- struct{}{}
	if _, err := o.ListPods(t.Context(), ObserverResourceQuery{}); !errors.Is(err, kubuddy.ErrRateLimited) {
		t.Fatal("resource query bypassed the in-flight limit")
	}
	<-o.slots
	replaceFile(t, file, "{}")
	if _, err := o.ListPods(t.Context(), ObserverResourceQuery{}); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("invalid credential accepted")
	}
}

func TestObserverResourceTreePropagatesRPCError(t *testing.T) {
	rpcErr := errors.New("rpc denied")
	o := newResourceObserver(t, func(context.Context, *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		return nil, rpcErr
	})
	if _, err := o.ListServices(t.Context(), ObserverResourceQuery{}); !errors.Is(err, rpcErr) {
		t.Fatalf("RPC error was not classified: %v", err)
	}
}
