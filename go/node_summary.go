package kubuddy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// PathNodeSummary 是节点聚合摘要路由：GET .../cluster-cache/node-summary。
const PathNodeSummary = PathClusterCache + "/node-summary"

// NodeSummary 是节点聚合摘要（KuboardNodeSummary）。
// Nodes 为 nil 表示请求未带 includeNodes（字段缺席）；非 nil 且为空切片表示无节点。
type NodeSummary struct {
	Cached            bool               `json:"cached"`
	Summary           *NodeSummaryTotals `json:"summary"`
	Nodes             *[]NodeSummaryNode `json:"nodes,omitempty"`
	NodePoolGroupID   *string            `json:"nodePoolGroupId,omitempty"`
	NodePoolGroupName *string            `json:"nodePoolGroupName,omitempty"`
}

// NodeSummaryTotals 是节点汇总计数。
type NodeSummaryTotals struct {
	NodeCount             int64 `json:"nodeCount"`
	ReadyCount            int64 `json:"readyCount"`
	CordonedCount         int64 `json:"cordonedCount"`
	AllocatableCPUMilli   int64 `json:"allocatableCpuMilli"`
	AllocatableMemoryByte int64 `json:"allocatableMemoryByte"`
	AllocatablePods       int64 `json:"allocatablePods"`
}

// NodeSummaryNode 是节点摘要里的单节点视图（KuboardNodeSlim）。
type NodeSummaryNode struct {
	Name                  string            `json:"name"`
	RoleLabels            map[string]string `json:"roleLabels"`
	Taints                []map[string]any  `json:"taints"`
	Unschedulable         bool              `json:"unschedulable"`
	Ready                 bool              `json:"ready"`
	Cordoned              bool              `json:"cordoned"`
	AllocatableCPUMilli   int64             `json:"allocatableCpuMilli"`
	AllocatableMemoryByte int64             `json:"allocatableMemoryByte"`
	AllocatablePods       int64             `json:"allocatablePods"`
	InternalIP            *string           `json:"internalIp,omitempty"`
	InstanceType          *string           `json:"instanceType,omitempty"`
	CreationTimestamp     *string           `json:"creationTimestamp,omitempty"`
	DeletionTimestamp     *string           `json:"deletionTimestamp,omitempty"`
	PoolID                *string           `json:"poolId,omitempty"`
	PoolName              *string           `json:"poolName,omitempty"`
}

// NodeSummary 查询集群节点聚合摘要（GET cluster-cache/node-summary）。
// includeNodes=true 时返回 nodes 列表（无节点为空数组），否则 nodes 字段缺席。
func (c *Client) NodeSummary(ctx context.Context, clusterID string, includeNodes bool) (*NodeSummary, error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return nil, errors.New("kubuddy: cluster id is required")
	}
	q := url.Values{}
	q.Set("clusterId", clusterID)
	setQueryBool(q, "includeNodes", includeNodes)
	var out NodeSummary
	if err := c.doEnvelope(ctx, http.MethodGet, PathNodeSummary, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
