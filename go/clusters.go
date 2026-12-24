package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// 主端口上 SDK 封装的路由前缀（其余任意路由可用 Do 访问）。
const (
	// PathClusters 是集群列表 / 详情路由前缀：GET /api/cluster.kuboard.cn/v4/cluster[/{uid}]。
	PathClusters = "/api/cluster.kuboard.cn/v4/cluster"
	// PathClusterCache 是集群缓存资源列表 / 资源配置：GET /api/cluster.kuboard.cn/v4/cluster-cache[/cache-resources]。
	PathClusterCache = "/api/cluster.kuboard.cn/v4/cluster-cache"
	// PathChangePlans 是变更计划列表 / 详情 / 审批路由前缀（无信封响应）。
	PathChangePlans = "/api/mcp.kuboard.cn/v4/change-plans"
)

// Cluster 是 KuboardCluster 的常用字段视图（metadata → spec → status → kind → apiVersion）。
// 完整原文可用 Do 取回后自行解析。
type Cluster struct {
	Metadata   ClusterMetadata `json:"metadata"`
	Spec       ClusterSpec     `json:"spec"`
	Status     ClusterStatus   `json:"status"`
	Kind       string          `json:"kind,omitempty"`
	APIVersion string          `json:"apiVersion,omitempty"`
}

// ClusterMetadata 是集群元数据（metadata）。
type ClusterMetadata struct {
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion int64  `json:"resourceVersion,omitempty"`
	CreateTime      string `json:"createTime,omitempty"`
	UpdateTime      string `json:"updateTime,omitempty"`
}

// ClusterSpec 是集群规格（spec）；importSecretInfo 属敏感字段，服务端 GET 不会返回。
type ClusterSpec struct {
	Description                 string `json:"description,omitempty"`
	ImportType                  string `json:"importType"`
	APIServerURL                string `json:"apiServerUrl"`
	APIServerSkipVerifyHostname bool   `json:"apiServerSkipVerifyHostname"`
	ProxyURL                    string `json:"proxyUrl,omitempty"`
	TimeZone                    string `json:"timeZone,omitempty"`
	ServiceNodePortRange        string `json:"serviceNodePortRange,omitempty"`
}

// K8sVersion 是集群缓存的 Kubernetes 版本信息（status.k8sVersion）。
type K8sVersion struct {
	Major        string `json:"major,omitempty"`
	Minor        string `json:"minor,omitempty"`
	GitVersion   string `json:"gitVersion,omitempty"`
	GitCommit    string `json:"gitCommit,omitempty"`
	GitTreeState string `json:"gitTreeState,omitempty"`
	BuildDate    string `json:"buildDate,omitempty"`
	GoVersion    string `json:"goVersion,omitempty"`
	Compiler     string `json:"compiler,omitempty"`
	Platform     string `json:"platform,omitempty"`
}

// ClusterStatus 是集群状态（status）。
type ClusterStatus struct {
	// Status 是集群缓存健康态（ready / error / unknown 等；服务端字段名就是 status）。
	Status                    string            `json:"status"`
	ImportStatus              string            `json:"importStatus"`
	K8sVersion                *K8sVersion       `json:"k8sVersion,omitempty"`
	CacheLastUpdateTime       string            `json:"cacheLastUpdateTime,omitempty"`
	HealthStatusReason        string            `json:"healthStatusReason,omitempty"`
	HealthStatusLastCheckTime string            `json:"healthStatusLastCheckTime,omitempty"`
	CachedRowsTotal           int64             `json:"cachedRowsTotal,omitempty"`
	StaleThresholdMinutes     int32             `json:"staleThresholdMinutes,omitempty"`
	SynchronizeStatus         []json.RawMessage `json:"synchronizeStatus,omitempty"`
	ImportFailureInfo         json.RawMessage   `json:"importFailureInfo,omitempty"`
}

// ClusterListQuery 是 GET /api/cluster.kuboard.cn/v4/cluster 的查询参数（空字段不发送）。
// StartTime / EndTime 按契约编码为 query 参数发送，但服务端 v0.5.0 的 listClusters
// 尚未下传时间范围（跟踪 issue #5，服务端修复前会被忽略）。
type ClusterListQuery struct {
	PageNum      int64
	PageSize     int64
	UID          string
	Name         string
	ImportType   string
	ImportStatus string
	HealthStatus string
	StartTime    string
	EndTime      string
	SortBy       string
	SortOrder    string
}

func (q ClusterListQuery) values() url.Values {
	v := url.Values{}
	setQueryInt64(v, "pageNum", q.PageNum)
	setQueryInt64(v, "pageSize", q.PageSize)
	setQuery(v, "uid", q.UID)
	setQuery(v, "name", q.Name)
	setQuery(v, "importType", q.ImportType)
	setQuery(v, "importStatus", q.ImportStatus)
	setQuery(v, "healthStatus", q.HealthStatus)
	setQuery(v, "startTime", q.StartTime)
	setQuery(v, "endTime", q.EndTime)
	setQuery(v, "sortBy", q.SortBy)
	setQuery(v, "sortOrder", q.SortOrder)
	return v
}

// ListClusters 分页查询集群列表（GET /api/cluster.kuboard.cn/v4/cluster）。
func (c *Client) ListClusters(ctx context.Context, q ClusterListQuery) (*Page[Cluster], error) {
	var page Page[Cluster]
	if err := c.doEnvelope(ctx, http.MethodGet, PathClusters, q.values(), nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// GetCluster 按 uid 查询单个集群（GET /api/cluster.kuboard.cn/v4/cluster/{uid}）。
func (c *Client) GetCluster(ctx context.Context, uid string) (*Cluster, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil, errors.New("sdk: cluster uid is required")
	}
	var cl Cluster
	if err := c.doEnvelope(ctx, http.MethodGet, PathClusters+"/"+url.PathEscape(uid), nil, nil, &cl); err != nil {
		return nil, err
	}
	return &cl, nil
}
