package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// PathClusterCacheStatus 是集群缓存状态路由：GET .../cluster-cache/cache-status。
const PathClusterCacheStatus = PathClusterCache + "/cache-status"

// CacheStatus 是集群缓存状态（CacheStatus）。
type CacheStatus struct {
	Items                    []CacheStatusItem `json:"items"`
	Type                     string            `json:"type"`
	PollingIntervalInMinutes int32             `json:"pollingIntervalInMinutes"`
	CachedRowsUpdatedAt      string            `json:"cachedRowsUpdatedAt"`
	StaleThresholdMinutes    int32             `json:"staleThresholdMinutes"`
}

// CacheStatusItem 是单个集群 × 资源的缓存同步状态（CacheStatusItem）。
type CacheStatusItem struct {
	ID                        string          `json:"id"`
	ClusterID                 string          `json:"clusterId"`
	APIGroup                  string          `json:"k8sApiGroup"`
	APIVersion                string          `json:"k8sApiVersion"`
	Kind                      string          `json:"k8sKind"`
	Resource                  string          `json:"k8sResourceName"`
	ResourceVersion           string          `json:"k8sResourceVersion"`
	ObjectCount               int64           `json:"objectCount"`
	FullSyncStatus            string          `json:"fullSyncStatus"`
	FullSyncStartTime         string          `json:"fullSyncStartTime"`
	FullSyncEndTime           string          `json:"fullSyncEndTime"`
	IncrementalSyncStatus     string          `json:"incrementalSyncStatus"`
	IncrementalSyncStartTime  string          `json:"incrementalSyncStartTime"`
	IncrementalSyncEndTime    string          `json:"incrementalSyncEndTime"`
	IncrementalSyncCycleCount int64           `json:"incrementalSyncCycleCount"`
	CreateTime                string          `json:"createTime"`
	ResourceVersionNumber     int64           `json:"resourceVersion"`
	ClusterName               string          `json:"clusterName"`
	HealthStatus              string          `json:"healthStatus"`
	HealthStatusReason        string          `json:"healthStatusReason"`
	HealthStatusLastCheckTime string          `json:"healthStatusLastCheckTime"`
	ProgressObjectCount       int64           `json:"progressObjectCount"`
	ProgressPageCount         int64           `json:"progressPageCount"`
	ProgressUpdatedAt         string          `json:"progressUpdatedAt"`
	DegradedInfo              json.RawMessage `json:"degradedInfo,omitempty"`
	FailureInfo               json.RawMessage `json:"failureInfo,omitempty"`
	CachedRows                int64           `json:"cachedRows"`
	LastSuccessEndTime        string          `json:"lastSuccessEndTime"`
	LastDataUpdateTime        string          `json:"lastDataUpdateTime"`
	Stale                     bool            `json:"stale"`
}

// ClusterCacheStatus 查询某资源的集群缓存同步状态（GET cluster-cache/cache-status）。
// resource 必填；core 组 apiGroup 传空串。
func (c *Client) ClusterCacheStatus(ctx context.Context, apiGroup, resource string) (*CacheStatus, error) {
	resource = strings.TrimSpace(resource)
	if resource == "" {
		return nil, errors.New("kubuddy: resource is required")
	}
	q := url.Values{}
	q.Set("apiGroup", apiGroup)
	q.Set("resource", resource)
	var out CacheStatus
	if err := c.doEnvelope(ctx, http.MethodGet, PathClusterCacheStatus, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
