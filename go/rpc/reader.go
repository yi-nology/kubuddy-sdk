package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"math"
	"strings"

	nnsclient "github.com/oekit/nns/client"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

// ErrInvalidResponse means a page, row or JSON payload did not match the
// contract or requested identity. No upstream data is included in this error.
var ErrInvalidResponse = errors.New("rpc: invalid or inconsistent response")

// Reader is the typed read-only facade for a machine account. It reuses the
// REST models without making HTTP requests. Use DeploymentObserver for a
// restricted observation credential.
type Reader struct{ client Client }

// NewReader creates a reusable, discovery-only reader. Supply WithAccessKey,
// WithAccessKeyToken or WithAccessKeyProvider. No static address is required.
func NewReader(svc *nnsclient.ServiceClient, opts ...Option) (*Reader, error) {
	client, err := NewServiceClient(svc, opts...)
	if err != nil {
		return nil, err
	}
	return WrapReader(client)
}

// WrapReader adapts an existing Kitex client without opening another pool.
func WrapReader(cli Client) (*Reader, error) {
	if cli == nil {
		return nil, kubuddy.ErrBadRequest
	}
	return &Reader{client: cli}, nil
}

// ClusterQuery exposes only filters supported over RPC. Name is a substring.
type ClusterQuery struct {
	UID, Name, ImportType, ImportStatus, HealthStatus string
	SortBy, SortOrder                                 string
	PageNum, PageSize                                 int64
}

// ObjectQuery selects the cache by API group and plural resource name.
// APIGroup="" is the Kubernetes core group. By default all visible clusters
// participate. Deleted selects the deleted table instead of the active one.
type ObjectQuery struct {
	ClusterID, APIGroup, Resource, Name string
	Deleted                             bool
	OrderBy, SortOrder                  string
	PageNum, PageSize                   int64
}

// PlanQuery is always restricted to the owner of the caller's key.
type PlanQuery struct {
	PlanID, ClientName, Status string
	PageNum, PageSize          int64
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func textOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (r *Reader) validate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || r.client == nil {
		return kubuddy.ErrBadRequest
	}
	return nil
}

type window struct{ number, size int64 }

func (r *Reader) page(ctx context.Context, n, size, defaultSize int64) (window, error) {
	if err := r.validate(ctx); err != nil {
		return window{}, err
	}
	if size == 0 {
		size = defaultSize
	}
	if n == 0 {
		n = 1
	}
	if n < 1 || size < 1 || n-1 > math.MaxInt64/size {
		return window{}, kubuddy.ErrBadRequest
	}
	return window{n, size}, nil
}

func decodePage[W, T any](ctx context.Context, want window, n, size, total int64, rows []*W, decode func(*W) (T, string, error)) (*kubuddy.Page[T], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	offset := (want.number - 1) * want.size
	if n != want.number || size != want.size || total < 0 || int64(len(rows)) != min(size, max(int64(0), total-offset)) {
		return nil, ErrInvalidResponse
	}
	page := &kubuddy.Page[T]{List: make([]T, 0, len(rows)), Total: total, PageNum: n, PageSize: size}
	seen := make(map[string]bool, len(rows))
	for _, raw := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row, key, err := decode(raw)
		if err != nil || key == "" || seen[key] {
			return nil, ErrInvalidResponse
		}
		seen[key] = true
		page.List = append(page.List, row)
	}
	return page, nil
}

func decodeCluster(v *KubuddyCluster, uid string) (kubuddy.Cluster, string, error) {
	var c kubuddy.Cluster
	if v == nil || v.Uid == "" || (uid != "" && v.Uid != uid) || json.Unmarshal([]byte(v.PayloadJson), &c) != nil ||
		c.Metadata.UID != v.Uid || c.Metadata.Name != v.Name || c.Spec.ImportType != v.ImportType ||
		c.Status.ImportStatus != v.ImportStatus || c.Status.Status != v.HealthStatus ||
		c.Metadata.CreateTime != v.CreateTime || c.Metadata.UpdateTime != v.UpdateTime {
		return kubuddy.Cluster{}, "", ErrInvalidResponse
	}
	return c, v.Uid, nil
}

// GetCluster retrieves one cluster by exact UID.
func (r *Reader) GetCluster(ctx context.Context, uid string) (*kubuddy.Cluster, error) {
	if err := r.validate(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(uid) == "" {
		return nil, kubuddy.ErrBadRequest
	}
	resp, err := r.client.GetCluster(ctx, &GetClusterReq{Uid: uid})
	if err != nil {
		return nil, Classify(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, ErrInvalidResponse
	}
	c, _, err := decodeCluster(resp.Cluster, uid)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ListClusters returns a single page. The default is page 1, size 10.
func (r *Reader) ListClusters(ctx context.Context, q ClusterQuery) (*kubuddy.Page[kubuddy.Cluster], error) {
	w, err := r.page(ctx, q.PageNum, q.PageSize, 10)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.ListClusters(ctx, &ListClustersReq{
		Uid: optional(q.UID), Name: optional(q.Name), ImportType: optional(q.ImportType),
		ImportStatus: optional(q.ImportStatus), HealthStatus: optional(q.HealthStatus), SortBy: optional(q.SortBy), SortOrder: optional(q.SortOrder),
		PageNum: &w.number, PageSize: &w.size,
	})
	if err != nil {
		return nil, Classify(err)
	}
	if resp == nil {
		return nil, ErrInvalidResponse
	}
	return decodePage(ctx, w, resp.PageNum, resp.PageSize, resp.Total, resp.List, func(v *KubuddyCluster) (kubuddy.Cluster, string, error) { return decodeCluster(v, q.UID) })
}

// ListK8sObjects returns cached Kubernetes JSON, never a live API call.
// The default is page 1, size 10.
func (r *Reader) ListK8sObjects(ctx context.Context, q ObjectQuery) (*kubuddy.Page[kubuddy.ClusterCacheItem], error) {
	w, err := r.page(ctx, q.PageNum, q.PageSize, 10)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(q.Resource) == "" {
		return nil, kubuddy.ErrBadRequest
	}
	var alive string
	if q.Deleted {
		alive = "dead"
	}
	resp, err := r.client.ListK8sObjects(ctx, &ListK8sObjectsReq{
		ClusterId: optional(q.ClusterID), ApiGroup: &q.APIGroup, Resource: &q.Resource, Name: optional(q.Name),
		AliveType: optional(alive), OrderBy: optional(q.OrderBy), SortOrder: optional(q.SortOrder),
		PageNum: &w.number, PageSize: &w.size,
	})
	if err != nil {
		return nil, Classify(err)
	}
	if resp == nil {
		return nil, ErrInvalidResponse
	}
	return decodePage(ctx, w, resp.PageNum, resp.PageSize, resp.Total, resp.List, func(v *K8sCacheItem) (kubuddy.ClusterCacheItem, string, error) {
		var c kubuddy.ClusterCacheItem
		if v == nil || v.ClusterId == "" || (q.ClusterID != "" && v.ClusterId != q.ClusterID) || json.Unmarshal([]byte(v.PayloadJson), &c) != nil ||
			c.ID != v.Id || c.ClusterID != v.ClusterId || c.ClusterName != v.ClusterName || c.HealthValue != v.HealthValue ||
			textOrEmpty(c.DeleteTime) != v.DeleteTime || (!q.Deleted && v.DeleteTime != "") || len(c.Data) == 0 || c.Data[0] != '{' {
			return kubuddy.ClusterCacheItem{}, "", ErrInvalidResponse
		}
		return c, c.ID, nil
	})
}

func decodePlan(v *ChangePlan, id string) (kubuddy.ChangePlan, string, error) {
	var p kubuddy.ChangePlan
	if v == nil || v.PlanId == "" || (id != "" && v.PlanId != id) || json.Unmarshal([]byte(v.PayloadJson), &p) != nil ||
		p.PlanID != v.PlanId || p.UserID != v.UserId || p.ClientName != v.ClientName || p.Status != v.Status || p.DangerLevel != v.DangerLevel ||
		p.CreatedAt != v.CreatedAt || textOrEmpty(p.ExpiresAt) != v.ExpiresAt || textOrEmpty(p.ApprovedAt) != v.ApprovedAt {
		return kubuddy.ChangePlan{}, "", ErrInvalidResponse
	}
	// Read-side dashboards should never accidentally export an approval token.
	p.ApprovalToken = ""
	return p, p.PlanID, nil
}

// GetChangePlan reads an owned plan. Reader always omits approvalToken.
// Step arguments and object diffs can still be sensitive.
func (r *Reader) GetChangePlan(ctx context.Context, id string) (*kubuddy.ChangePlan, error) {
	if err := r.validate(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(id) == "" {
		return nil, kubuddy.ErrBadRequest
	}
	resp, err := r.client.GetChangePlan(ctx, &GetChangePlanReq{PlanId: id})
	if err != nil {
		return nil, Classify(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, ErrInvalidResponse
	}
	p, _, err := decodePlan(resp.Plan, id)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ListChangePlans returns a single owner-scoped page. The default size is 20.
func (r *Reader) ListChangePlans(ctx context.Context, q PlanQuery) (*kubuddy.Page[kubuddy.ChangePlan], error) {
	w, err := r.page(ctx, q.PageNum, q.PageSize, 20)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.ListChangePlans(ctx, &ListChangePlansReq{
		PlanId: optional(q.PlanID), Status: optional(q.Status), ClientName: optional(q.ClientName),
		PageNum: &w.number, PageSize: &w.size,
	})
	if err != nil {
		return nil, Classify(err)
	}
	if resp == nil {
		return nil, ErrInvalidResponse
	}
	return decodePage(ctx, w, resp.PageNum, resp.PageSize, resp.Total, resp.List, func(v *ChangePlan) (kubuddy.ChangePlan, string, error) { return decodePlan(v, q.PlanID) })
}

// Iterate lazily from the requested page. Offset pagination cannot guarantee
// isolation from concurrent writes. Reject visible shifts (duplicates, changed
// totals or truncated pages) instead of silently emitting misleading data.
func iterate[T any](ctx context.Context, first int64, fetch func(int64) (*kubuddy.Page[T], error), id func(T) string) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		seen := map[string]bool{}
		total := int64(-1)
		var zero T
		for n := first; ; {
			if err := ctx.Err(); err != nil {
				yield(zero, err)
				return
			}
			page, err := fetch(n)
			if err != nil {
				yield(zero, err)
				return
			}
			if total >= 0 && page.Total != total {
				yield(zero, ErrInvalidResponse)
				return
			}
			total = page.Total
			for _, v := range page.List {
				if err := ctx.Err(); err != nil {
					yield(zero, err)
					return
				}
				key := id(v)
				if seen[key] {
					yield(zero, ErrInvalidResponse)
					return
				}
				seen[key] = true
				if !yield(v, nil) {
					return
				}
			}
			if len(page.List) == 0 || int64(len(page.List)) >= total-(page.PageNum-1)*page.PageSize {
				return
			}
			n = page.PageNum + 1
		}
	}
}

// IterClusters streams from q.PageNum. Breaking the loop stops further RPCs.
func (r *Reader) IterClusters(ctx context.Context, q ClusterQuery) iter.Seq2[kubuddy.Cluster, error] {
	return iterate(ctx, q.PageNum, func(n int64) (*kubuddy.Page[kubuddy.Cluster], error) {
		query := q
		query.PageNum = n
		return r.ListClusters(ctx, query)
	}, func(c kubuddy.Cluster) string { return c.Metadata.UID })
}

// IterK8sObjects streams cache rows and detects repeated IDs across pages.
func (r *Reader) IterK8sObjects(ctx context.Context, q ObjectQuery) iter.Seq2[kubuddy.ClusterCacheItem, error] {
	return iterate(ctx, q.PageNum, func(n int64) (*kubuddy.Page[kubuddy.ClusterCacheItem], error) {
		query := q
		query.PageNum = n
		return r.ListK8sObjects(ctx, query)
	}, func(c kubuddy.ClusterCacheItem) string { return c.ID })
}

// IterChangePlans streams the caller's plans and detects changes in total.
func (r *Reader) IterChangePlans(ctx context.Context, q PlanQuery) iter.Seq2[kubuddy.ChangePlan, error] {
	return iterate(ctx, q.PageNum, func(n int64) (*kubuddy.Page[kubuddy.ChangePlan], error) {
		query := q
		query.PageNum = n
		return r.ListChangePlans(ctx, query)
	}, func(p kubuddy.ChangePlan) string { return p.PlanID })
}
