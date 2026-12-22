package kubuddy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// 集群 / 命名空间选择器路由。
const (
	// PathSelectCluster 是集群选择器：GET /api/cluster.kuboard.cn/v4/cluster-cache/select-cluster。
	PathSelectCluster = PathClusterCache + "/select-cluster"
	// PathSelectNamespace 是命名空间选择器：GET /api/cluster.kuboard.cn/v4/cluster-cache/select-namespace。
	PathSelectNamespace = PathClusterCache + "/select-namespace"
)

// SelectClusterItem 是集群选择器条目（SelectClusterItem）。
type SelectClusterItem struct {
	ID                        string `json:"id"`
	Name                      string `json:"name"`
	Version                   string `json:"version,omitempty"`
	TimeZone                  string `json:"timeZone,omitempty"`
	ImportStatus              string `json:"importStatus,omitempty"`
	HealthStatus              string `json:"healthStatus,omitempty"`
	HealthStatusReason        string `json:"healthStatusReason,omitempty"`
	HealthStatusLastCheckTime string `json:"healthStatusLastCheckTime,omitempty"`
}

// SelectClusterQuery 是集群选择器查询参数（空字段不发送）。
// AuthScopeType: kuboard / cluster / namespace；AuthVerb: get / list / create / update / delete。
type SelectClusterQuery struct {
	AuthScopeType          string
	AuthAPIGroup           string
	AuthResource           string
	AuthVerb               string
	ReadyStatusOnly        bool
	IncludeAllImportStatus bool
}

func (q SelectClusterQuery) values() url.Values {
	v := url.Values{}
	setQuery(v, "authScopeType", q.AuthScopeType)
	setQuery(v, "authApiGroup", q.AuthAPIGroup)
	setQuery(v, "authResource", q.AuthResource)
	setQuery(v, "authVerb", q.AuthVerb)
	setQueryBool(v, "readyStatusOnly", q.ReadyStatusOnly)
	setQueryBool(v, "includeAllImportStatus", q.IncludeAllImportStatus)
	return v
}

// SelectClusters 返回当前凭据可见的集群选择器列表（可按资源权限 / 就绪态过滤）。
func (c *Client) SelectClusters(ctx context.Context, q SelectClusterQuery) ([]SelectClusterItem, error) {
	var out []SelectClusterItem
	if err := c.doEnvelope(ctx, http.MethodGet, PathSelectCluster, q.values(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SelectNamespaceItem 是命名空间选择器条目（SelectNamespaceItem）。
type SelectNamespaceItem struct {
	Name string `json:"name"`
}

// SelectNamespaceQuery 是命名空间选择器查询参数（空字段不发送）。
type SelectNamespaceQuery struct {
	ClusterID    string
	AuthAPIGroup string
	AuthResource string
	AuthVerb     string
}

func (q SelectNamespaceQuery) values() url.Values {
	v := url.Values{}
	v.Set("clusterId", q.ClusterID)
	setQuery(v, "authApiGroup", q.AuthAPIGroup)
	setQuery(v, "authResource", q.AuthResource)
	setQuery(v, "authVerb", q.AuthVerb)
	return v
}

// SelectNamespaces 返回指定集群的命名空间选择器列表（可按资源权限过滤）。
func (c *Client) SelectNamespaces(ctx context.Context, q SelectNamespaceQuery) ([]SelectNamespaceItem, error) {
	if strings.TrimSpace(q.ClusterID) == "" {
		return nil, errors.New("kubuddy: cluster id is required")
	}
	var out []SelectNamespaceItem
	if err := c.doEnvelope(ctx, http.MethodGet, PathSelectNamespace, q.values(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
