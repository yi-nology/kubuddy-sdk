package kubuddy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

func ExampleNewClient() {
	cli, err := kubuddy.NewClient(
		kubuddy.WithBaseURL("http://kubuddy:9090"),
		kubuddy.WithAccessKey("AK", "SK"),
		kubuddy.WithOpsBaseURL("http://kubuddy:19095"),
		kubuddy.WithTimeout(10*time.Second),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(cli.BaseURL(), cli.OpsBaseURL())
}

func ExampleClient_ListClusters() {
	cli, err := kubuddy.NewClient(
		kubuddy.WithBaseURL("http://kubuddy:9090"),
		kubuddy.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	page, err := cli.ListClusters(ctx, kubuddy.ClusterListQuery{PageNum: 1, PageSize: 20, HealthStatus: "ready"})
	if err != nil {
		if apiErr, ok := errors.AsType[*kubuddy.APIError](err); ok {
			fmt.Println(apiErr.StatusCode, apiErr.Message, apiErr.RequestID)
		}
		return
	}
	for _, cl := range page.List {
		fmt.Println(cl.Metadata.UID, cl.Metadata.Name, cl.Status.Status)
	}
}

func ExampleClient_IterAuditEvents() {
	cli, err := kubuddy.NewClient(
		kubuddy.WithBaseURL("http://kubuddy:9090"),
		kubuddy.WithOpsBaseURL("http://kubuddy:19095"),
		kubuddy.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	_ = cli.IterAuditEvents(ctx, kubuddy.AuditQuery{
		StartTime: "2026-12-01T00:00:00Z",
		EndTime:   "2026-12-02T00:00:00Z",
		Limit:     500,
	}, func(ev kubuddy.AuditEvent) error {
		fmt.Println(ev.EventID, ev.UserName, ev.RequestURI)
		return nil
	})
}

func ExampleClient_Do() {
	cli, err := kubuddy.NewClient(
		kubuddy.WithBaseURL("http://kubuddy:9090"),
		kubuddy.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	resp, err := cli.Do(context.Background(), http.MethodGet, "/api/k8s.kuboard.cn/v4/list-nodes", nil, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	var out map[string]any
	_ = json.Unmarshal(resp.Body, &out)
	fmt.Println(len(out))
}
