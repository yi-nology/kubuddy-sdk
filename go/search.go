package kubuddy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// PathSearch 是全局搜索路由：GET .../cluster-cache/search。
const PathSearch = PathClusterCache + "/search"

// SearchQuery 是全局搜索查询参数。Keyword 必填（trim 后为空直接报错）。
type SearchQuery struct {
	Keyword             string
	ClusterIDs          []string
	ClusterIDNamespaces []string
	APIGroups           []string
	Resources           []string
	Limit               int // 每类型条数上限（服务端夹到 1-20，默认 5）
	GlobalLimit         int // 全局条数上限（服务端夹到 1-100，默认 30）
}

func (q SearchQuery) values() url.Values {
	v := url.Values{}
	v.Set("keyword", q.Keyword)
	addRepeated(v, "clusterIds", q.ClusterIDs)
	addRepeated(v, "clusterIdNamespaces", q.ClusterIDNamespaces)
	addRepeated(v, "apiGroups", q.APIGroups)
	addRepeated(v, "resources", q.Resources)
	setQueryInt(v, "limit", q.Limit)
	setQueryInt(v, "globalLimit", q.GlobalLimit)
	return v
}

// SearchHit 是一条搜索命中。
type SearchHit struct {
	ClusterID   string  `json:"clusterId"`
	ClusterName string  `json:"clusterName"`
	APIGroup    string  `json:"apiGroup"`
	Resource    string  `json:"resource"`
	Kind        string  `json:"kind"`
	APIVersion  string  `json:"apiVersion"`
	Namespaced  bool    `json:"namespaced"`
	Namespace   string  `json:"namespace"`
	Name        string  `json:"name"`
	UID         string  `json:"uid"`
	HealthValue int32   `json:"healthValue"`
	CreateTime  *string `json:"createTime,omitempty"`
}

// SearchGroup 是按资源类型分组的命中集合。
type SearchGroup struct {
	APIGroup   string      `json:"apiGroup"`
	Resource   string      `json:"resource"`
	Kind       string      `json:"kind"`
	Namespaced bool        `json:"namespaced"`
	Total      int64       `json:"total"`
	Hits       []SearchHit `json:"hits"`
}

// SearchResult 是全局搜索结果（KuboardSearchResult）。
type SearchResult struct {
	Groups        []SearchGroup `json:"groups"`
	SearchedTypes int           `json:"searchedTypes"`
	Truncated     bool          `json:"truncated"`
	TookMs        int64         `json:"tookMs"`
}

// Search 在集群缓存里按名称关键字搜索 K8s 对象（GET cluster-cache/search）。
func (c *Client) Search(ctx context.Context, q SearchQuery) (*SearchResult, error) {
	if strings.TrimSpace(q.Keyword) == "" {
		return nil, errors.New("kubuddy: search keyword is required")
	}
	var out SearchResult
	if err := c.doEnvelope(ctx, http.MethodGet, PathSearch, q.values(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func addRepeated(v url.Values, key string, vals []string) {
	for _, val := range vals {
		if val != "" {
			v.Add(key, val)
		}
	}
}
