package mcp_test

import (
	"context"
	"fmt"
	"time"

	"github.com/yi-nology/kubuddy-sdk/go/mcp"
)

func ExampleNewClient() {
	cli, err := mcp.NewClient(
		mcp.WithBaseURL("http://kubuddy:9090"),
		mcp.WithAccessKey("AK", "SK"),
		mcp.WithClientInfo("my-service", "1.2.3"),
		mcp.WithTimeout(2*time.Minute),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	tools, err := cli.ListTools(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, tool := range tools {
		fmt.Println(tool.Name)
	}
	res, err := cli.CallTool(ctx, "list_clusters", map[string]any{})
	if err != nil {
		fmt.Println(err)
		return
	}
	if res.IsError {
		fmt.Println("tool error:", res.Text())
		return
	}
	fmt.Println(res.Text())
}
