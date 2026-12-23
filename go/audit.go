package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// 19095 运维查询端口的路由。
const (
	// PathAuditEvents 是审计事件对外查询接口（时间范围 + 游标翻页）。
	PathAuditEvents = "/audit/events"
	// PathHealthz 是存活探针（静态 status=ok）。
	PathHealthz = "/healthz"
	// PathReadyz 是就绪探针（依赖不可用时 503）。
	PathReadyz = "/readyz"
	// PathMetrics 是 Prometheus 文本指标。
	PathMetrics = "/metrics"
)

// AuditQuery 是 GET /audit/events（19095 端口）的查询参数。
//
// StartTime 必填，接受 RFC3339 / RFC3339Nano / "2006-01-02"；
// 翻页期间 StartTime / EndTime / 过滤条件必须保持不变，只更新 Cursor。
type AuditQuery struct {
	StartTime   string
	EndTime     string
	Limit       int // 1-1000，默认 100
	Cursor      string
	UserID      string
	ClientKind  string
	ClientName  string
	AccessKeyID string
	ClusterID   string
	Namespace   string
	Verb        string
}

func (q AuditQuery) values() url.Values {
	v := url.Values{}
	v.Set("startTime", q.StartTime)
	setQuery(v, "endTime", q.EndTime)
	setQueryInt(v, "limit", q.Limit)
	setQuery(v, "cursor", q.Cursor)
	setQuery(v, "userId", q.UserID)
	setQuery(v, "clientKind", q.ClientKind)
	setQuery(v, "clientName", q.ClientName)
	setQuery(v, "accessKeyId", q.AccessKeyID)
	setQuery(v, "clusterId", q.ClusterID)
	setQuery(v, "namespace", q.Namespace)
	setQuery(v, "verb", q.Verb)
	return v
}

// AuditEvent 是审计查询接口返回的一条扁平事件（跨月唯一标识是 EventID）。
type AuditEvent struct {
	EventID       string `json:"eventId"`
	ID            string `json:"id"`
	RequestID     string `json:"requestId"`
	ReqTime       string `json:"reqTime"`
	RespTime      string `json:"respTime,omitempty"`
	Duration      int64  `json:"duration"`
	Status        int    `json:"status,omitempty"`
	Method        string `json:"method,omitempty"`
	Verb          string `json:"verb,omitempty"`
	ScopeType     string `json:"scopeType,omitempty"`
	APIGroup      string `json:"apiGroup,omitempty"`
	Resource      string `json:"resource,omitempty"`
	ClusterID     string `json:"clusterId,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	Instance      string `json:"instance,omitempty"`
	UID           string `json:"uid,omitempty"`
	UserID        string `json:"userId,omitempty"`
	UserName      string `json:"userName,omitempty"`
	UserSource    string `json:"userSource,omitempty"`
	RemoteIP      string `json:"remoteIp,omitempty"`
	UserAgent     string `json:"userAgent,omitempty"`
	RequestURI    string `json:"requestUri,omitempty"`
	ClientKind    string `json:"clientKind,omitempty"`
	ClientName    string `json:"clientName,omitempty"`
	ClientVersion string `json:"clientVersion,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	AccessKeyID   string `json:"accessKeyId,omitempty"`
	PlanID        string `json:"planId,omitempty"`
	PlanStepID    string `json:"planStepId,omitempty"`
}

// AuditPage 是审计事件查询的一页。
type AuditPage struct {
	Items      []AuditEvent `json:"items"`
	NextCursor string       `json:"nextCursor"`
	HasMore    bool         `json:"hasMore"`
	StartTime  string       `json:"startTime"`
	EndTime    string       `json:"endTime"`
}

// ListAuditEvents 查询一页审计事件（GET /audit/events，19095 端口，游标翻页）。
// 鉴权：Bearer JWT 或 Bearer <AK>.<SK>（需服务端 AUTH_ACCEPT_ACCESS_KEY=1）+ 审计读权限。
func (c *Client) ListAuditEvents(ctx context.Context, q AuditQuery) (*AuditPage, error) {
	if q.StartTime == "" {
		return nil, errors.New("sdk: audit query startTime is required")
	}
	resp, err := c.DoOps(ctx, http.MethodGet, PathAuditEvents, q.values(), nil)
	if err != nil {
		return nil, err
	}
	var page AuditPage
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		return nil, fmt.Errorf("sdk: decode audit events: %w", err)
	}
	return &page, nil
}

// IterAuditEvents 自动按 nextCursor 翻页并逐条回调 fn，直到 hasMore=false。
// fn 返回非 nil 错误时立即停止并原样返回该错误。
func (c *Client) IterAuditEvents(ctx context.Context, q AuditQuery, fn func(AuditEvent) error) error {
	if fn == nil {
		return errors.New("sdk: IterAuditEvents callback is nil")
	}
	if q.StartTime == "" {
		return errors.New("sdk: audit query startTime is required")
	}
	cur := q
	seen := map[string]bool{cur.Cursor: true}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := c.ListAuditEvents(ctx, cur)
		if err != nil {
			return err
		}
		for _, ev := range page.Items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(ev); err != nil {
				return err
			}
		}
		if !page.HasMore {
			return nil
		}
		if page.NextCursor == "" {
			return errors.New("sdk: audit page hasMore=true but nextCursor is empty")
		}
		if seen[page.NextCursor] {
			return errors.New("sdk: audit cursor did not advance")
		}
		seen[page.NextCursor] = true
		cur.Cursor = page.NextCursor
	}
}
