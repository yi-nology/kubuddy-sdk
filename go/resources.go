package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ClusterCacheItem 是集群缓存里的一条 K8s 对象（ClusterCacheItem）。
type ClusterCacheItem struct {
	ID          string `json:"id"`
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	// Data 是 K8s 对象本体（保留服务端原序 JSON；按需再解到具体类型）。
	Data        json.RawMessage `json:"data"`
	DeleteTime  *string         `json:"deleteTime,omitempty"`
	HealthValue int32           `json:"healthValue"`
}

// ClusterCacheQuery 是 GET /api/cluster.kuboard.cn/v4/cluster-cache 的查询参数。
// APIGroup / Resource / Namespaced 为服务端必填项（core 组 APIGroup 传空串）。
// LabelSelector / TaintSelector / NodeStatus 按契约编码为 query 参数发送，但服务端 v0.5.0
// 的 listK8sObjectInCache 尚未接入这些过滤（跟踪 issue #5，服务端修复前会被忽略）。
type ClusterCacheQuery struct {
	PageNum               int64
	PageSize              int64
	APIGroup              string
	Resource              string
	Namespaced            bool
	Name                  string
	ClusterID             string
	ClusterIDNamespaces   []string
	OwnerUID1             string
	OwnerUID2             string
	OwnerUID3             string
	Column1               string
	Column2               string
	Column3               string
	CreateTimeStart       string
	CreateTimeEnd         string
	AliveType             string // alive / dead（空 = 默认）
	DeleteTimeStart       string
	DeleteTimeEnd         string
	OrderBy               string // name / creationTime
	SortOrder             string // asc / desc
	AbnormalWorkloadFirst bool
	OnlyAbnormal          bool
	LabelSelector         string
	TaintSelector         string
	NodeStatus            string
}

func (q ClusterCacheQuery) values() url.Values {
	v := url.Values{}
	setQueryInt64(v, "pageNum", q.PageNum)
	setQueryInt64(v, "pageSize", q.PageSize)
	v.Set("apiGroup", q.APIGroup)
	v.Set("resource", q.Resource)
	v.Set("namespaced", strconv.FormatBool(q.Namespaced))
	setQuery(v, "name", q.Name)
	setQuery(v, "clusterId", q.ClusterID)
	for _, ns := range q.ClusterIDNamespaces {
		if ns != "" {
			v.Add("clusterIdNamespaces", ns)
		}
	}
	setQuery(v, "ownerUid1", q.OwnerUID1)
	setQuery(v, "ownerUid2", q.OwnerUID2)
	setQuery(v, "ownerUid3", q.OwnerUID3)
	setQuery(v, "column1", q.Column1)
	setQuery(v, "column2", q.Column2)
	setQuery(v, "column3", q.Column3)
	setQuery(v, "createTimeStart", q.CreateTimeStart)
	setQuery(v, "createTimeEnd", q.CreateTimeEnd)
	setQuery(v, "aliveType", q.AliveType)
	setQuery(v, "deleteTimeStart", q.DeleteTimeStart)
	setQuery(v, "deleteTimeEnd", q.DeleteTimeEnd)
	setQuery(v, "orderBy", q.OrderBy)
	setQuery(v, "sortOrder", q.SortOrder)
	setQueryBool(v, "abnormalWorkloadFirst", q.AbnormalWorkloadFirst)
	setQueryBool(v, "onlyAbnormal", q.OnlyAbnormal)
	setQuery(v, "labelSelector", q.LabelSelector)
	setQuery(v, "taintSelector", q.TaintSelector)
	setQuery(v, "nodeStatus", q.NodeStatus)
	return v
}

// ListCachedObjects 分页查询集群缓存里的 K8s 对象（GET /api/cluster.kuboard.cn/v4/cluster-cache）。
func (c *Client) ListCachedObjects(ctx context.Context, q ClusterCacheQuery) (*Page[ClusterCacheItem], error) {
	var page Page[ClusterCacheItem]
	if err := c.doEnvelope(ctx, http.MethodGet, PathClusterCache, q.values(), nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// CachedResourceConfig 是集群缓存资源配置条目（GET cluster-cache/cache-resources）。
type CachedResourceConfig struct {
	APIGroup string `json:"apiGroup"`
	Resource string `json:"resource"`
	SyncType string `json:"syncType"`
}

// ListCachedResources 返回集群缓存已配置的资源列表（GET cluster-cache/cache-resources）。
func (c *Client) ListCachedResources(ctx context.Context) ([]CachedResourceConfig, error) {
	var out []CachedResourceConfig
	if err := c.doEnvelope(ctx, http.MethodGet, PathClusterCache+"/cache-resources", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PathCacheDataCount 是集群缓存行数统计路由：GET .../cluster-cache/cache-data-count。
const PathCacheDataCount = PathClusterCache + "/cache-data-count"

// CacheDataCount 是某资源在集群缓存里的行数（ClusterSyncDataCount）。
type CacheDataCount struct {
	APIGroup string `json:"apiGroup"`
	Resource string `json:"resource"`
	Count    int64  `json:"count"`
}

// CacheDataCount 查询集群（可限定命名空间）缓存行数统计（GET cluster-cache/cache-data-count）。
func (c *Client) CacheDataCount(ctx context.Context, clusterID, namespace string) ([]CacheDataCount, error) {
	if strings.TrimSpace(clusterID) == "" {
		return nil, errors.New("kubuddy: cluster id is required")
	}
	q := url.Values{}
	q.Set("clusterId", clusterID)
	setQuery(q, "namespace", namespace)
	var out []CacheDataCount
	if err := c.doEnvelope(ctx, http.MethodGet, PathCacheDataCount, q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
