package kubuddy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Health 是 19095 端口探针响应（/healthz 为 {status:"ok"}；/readyz 带 checks）。
type Health struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

// Health 调用存活探针 GET /healthz（19095 端口，无需认证）。
func (c *Client) Health(ctx context.Context) (*Health, error) {
	resp, err := c.DoOps(skipAuth(ctx), http.MethodGet, PathHealthz, nil, nil)
	if err != nil {
		return nil, err
	}
	var out Health
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("sdk: decode healthz: %w", err)
	}
	return &out, nil
}

// Ready 调用就绪探针 GET /readyz（19095 端口，无需认证）。
// 依赖不可用时服务端返回 503，本方法返回 *APIError（RawBody 即 {status,checks} 报告）。
func (c *Client) Ready(ctx context.Context) (*Health, error) {
	resp, err := c.DoOps(skipAuth(ctx), http.MethodGet, PathReadyz, nil, nil)
	if err != nil {
		return nil, err
	}
	var out Health
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("sdk: decode readyz: %w", err)
	}
	return &out, nil
}

// Metrics 抓取 Prometheus 文本指标（GET /metrics，19095 端口，无需认证）。
func (c *Client) Metrics(ctx context.Context) (string, error) {
	resp, err := c.DoOps(skipAuth(ctx), http.MethodGet, PathMetrics, nil, nil)
	if err != nil {
		return "", err
	}
	return string(resp.Body), nil
}
