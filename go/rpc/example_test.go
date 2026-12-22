package rpc_test

import (
	"context"
	"fmt"

	"github.com/yi-nology/kubuddy-sdk/go/rpc"
)

func ExampleNewClient() {
	cli, err := rpc.NewClient(
		rpc.WithFallbackAddr("127.0.0.1:9091"),
		rpc.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	pageNum, pageSize := int64(1), int64(20)
	resp, err := cli.ListClusters(context.Background(), &rpc.ListClustersReq{
		PageNum:  &pageNum,
		PageSize: &pageSize,
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(resp.Total)
}
