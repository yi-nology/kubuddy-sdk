package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/kitex/client/callopt"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/rpc"
)

type exampleClient struct{ rpc.Client }

func (exampleClient) ListClusters(_ context.Context, q *rpc.ListClustersReq, _ ...callopt.Option) (*rpc.ListClustersResp, error) {
	if q.GetHealthStatus() != "ready" {
		return nil, kubuddy.ErrBadRequest
	}
	return &rpc.ListClustersResp{Total: 1, PageNum: q.GetPageNum(), PageSize: q.GetPageSize(), List: []*rpc.KubuddyCluster{{
		Uid: "c1", Name: "example", HealthStatus: "ready", PayloadJson: `{"metadata":{"uid":"c1","name":"example"},"status":{"status":"ready"}}`,
	}}}, nil
}

func TestReadyClusters(t *testing.T) {
	reader, err := rpc.WrapReader(exampleClient{})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := ReadyClusters(t.Context(), reader)
	if err != nil || len(ids) != 1 || ids[0] != "c1" {
		t.Fatal("unexpected cluster list", err)
	}
	if _, err := NewCheck(nil, rpc.DeploymentScope{}, nil); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal("expected nil callback error")
	}
}
