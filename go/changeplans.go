package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 变更计划常用状态值（服务端是字符串枚举，SDK 用 string 保留对新值的兼容）。
const (
	ChangePlanStatusCreated        = "CREATED"
	ChangePlanStatusPending        = "PENDING"
	ChangePlanStatusApproved       = "APPROVED"
	ChangePlanStatusRejected       = "REJECTED"
	ChangePlanStatusApplied        = "APPLIED"
	ChangePlanStatusPartialApplied = "PARTIAL_APPLIED"
)

// ChangePlanQuery 是变更计划列表（GET /api/mcp.kuboard.cn/v4/change-plans）的查询参数。
// 所有非零字段都按契约编码为 query 参数发送。注意：服务端 v0.5.0 只落实了
// status/planId/clientName/pageNum/pageSize，taskId/clusterId/namespace/dangerLevel/keyword/
// expiresWithinMinutes/sortBy/sortOrder 目前会被忽略（跟踪 issue #5）；在服务端修复前
// 不能依赖这些过滤条件收窄结果集。
type ChangePlanQuery struct {
	PageNum              int64
	PageSize             int64
	Status               string
	PlanID               string
	ClientName           string
	TaskID               string
	ClusterID            string
	Namespace            string
	DangerLevel          string
	Keyword              string
	ExpiresWithinMinutes int
	SortBy               string
	SortOrder            string
}

func (q ChangePlanQuery) values() url.Values {
	pageNum, pageSize := q.PageNum, q.PageSize
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	v := url.Values{}
	v.Set("pageNum", strconv.FormatInt(pageNum, 10))
	v.Set("pageSize", strconv.FormatInt(pageSize, 10))
	setQuery(v, "status", q.Status)
	setQuery(v, "planId", q.PlanID)
	setQuery(v, "clientName", q.ClientName)
	setQuery(v, "taskId", q.TaskID)
	setQuery(v, "clusterId", q.ClusterID)
	setQuery(v, "namespace", q.Namespace)
	setQuery(v, "dangerLevel", q.DangerLevel)
	setQuery(v, "keyword", q.Keyword)
	setQueryInt(v, "expiresWithinMinutes", q.ExpiresWithinMinutes)
	setQuery(v, "sortBy", q.SortBy)
	setQuery(v, "sortOrder", q.SortOrder)
	return v
}

// ChangePlan 是变更计划视图（列表与详情共用；approvalToken 仅详情 / 审批响应返回）。
type ChangePlan struct {
	PlanID        string           `json:"planId"`
	UserID        string           `json:"userId"`
	ClientName    string           `json:"clientName"`
	Description   string           `json:"description"`
	Steps         []ChangePlanStep `json:"steps"`
	Status        string           `json:"status"`
	DangerLevel   string           `json:"dangerLevel"`
	CreatedAt     string           `json:"createdAt"`
	ExpiresAt     *string          `json:"expiresAt,omitempty"`
	ApprovedAt    *string          `json:"approvedAt,omitempty"`
	ApprovalToken string           `json:"approvalToken,omitempty"`
}

// ChangePlanStep 是变更计划里的一个步骤。
type ChangePlanStep struct {
	StepID            string         `json:"stepId"`
	ToolName          string         `json:"toolName"`
	Description       string         `json:"description"`
	Args              map[string]any `json:"args"`
	BeforeObj         string         `json:"beforeObj"`
	AfterObj          string         `json:"afterObj"`
	ClusterID         string         `json:"clusterId"`
	Namespace         string         `json:"namespace"`
	Resource          string         `json:"resource"`
	DangerLevel       string         `json:"dangerLevel"`
	Approved          bool           `json:"approved"`
	Status            string         `json:"status"`
	DryRunStatusCode  int32          `json:"dryRunStatusCode"`
	DryRunRespBody    string         `json:"dryRunRespBody"`
	DryRunUnsupported bool           `json:"dryRunUnsupported"`
	ApplyStatusCode   int32          `json:"applyStatusCode"`
	ApplyRespBody     string         `json:"applyRespBody"`
	ErrorMessage      string         `json:"errorMessage"`
}

// ChangePlanOperation 是审批 / 拒绝 / 回滚 / 删除的响应。
type ChangePlanOperation struct {
	Success       bool
	PlanID        string
	ApprovalToken string
	Status        string
	Plan          *ChangePlan
}

type planResponse struct {
	Success       bool        `json:"success"`
	Message       string      `json:"message"`
	Error         string      `json:"error"`
	Reason        string      `json:"reason"`
	PlanID        string      `json:"planId"`
	ApprovalToken string      `json:"approvalToken"`
	Status        string      `json:"status"`
	Plan          *ChangePlan `json:"plan"`
}

// decodePlanResponse 解析变更计划端点响应（无 KuboardResponse 信封，HTTP 200 + success 字段）。
func decodePlanResponse(resp *Response) (*planResponse, error) {
	var p planResponse
	if err := json.Unmarshal(resp.Body, &p); err != nil {
		return nil, fmt.Errorf("sdk: decode change plan response: %w", err)
	}
	if !p.Success {
		msg := firstNonEmpty(p.Message, p.Error)
		if p.Error != "" && p.Reason != "" && msg == p.Error {
			msg = p.Error + ": " + p.Reason
		}
		return nil, &OperationError{Message: msg, RawBody: resp.Body}
	}
	return &p, nil
}

// ListChangePlans 分页查询当前凭据归属用户的变更计划。
// 注意：该端点响应无 KuboardResponse 信封；写操作（审批/拒绝/回滚/删除）在 REST 面
// 需要人类 JWT（WithToken），机器 AK.SK 只被允许 GET/HEAD。
func (c *Client) ListChangePlans(ctx context.Context, q ChangePlanQuery) (*Page[ChangePlan], error) {
	resp, err := c.Do(ctx, http.MethodGet, PathChangePlans, q.values(), nil)
	if err != nil {
		return nil, err
	}
	var page Page[ChangePlan]
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		return nil, fmt.Errorf("sdk: decode change plan page: %w", err)
	}
	return &page, nil
}

// GetChangePlan 查询单个变更计划（详情比列表多 approvalToken 字段）。
func (c *Client) GetChangePlan(ctx context.Context, planID string) (*ChangePlan, error) {
	planID, err := requirePlanID(planID)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(ctx, http.MethodGet, PathChangePlans+"/"+url.PathEscape(planID), nil, nil)
	if err != nil {
		return nil, err
	}
	p, err := decodePlanResponse(resp)
	if err != nil {
		return nil, err
	}
	if p.Plan == nil {
		return nil, &OperationError{Message: "response missing plan", RawBody: resp.Body}
	}
	return p.Plan, nil
}

// ApproveChangePlan 审批变更计划（POST .../{planId}/approve，body {stepIds}）。
// stepIDs 为空表示全量审批；部分审批时未选中的步骤被置为 SKIPPED。
// 该写操作需要人类 JWT（WithToken）；机器凭据请走 MCP 变更计划工具流。
func (c *Client) ApproveChangePlan(ctx context.Context, planID string, stepIDs ...string) (*ChangePlanOperation, error) {
	planID, err := requirePlanID(planID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if len(stepIDs) > 0 {
		ids := make([]string, 0, len(stepIDs))
		for _, id := range stepIDs {
			if id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			body["stepIds"] = ids
		}
	}
	resp, err := c.Do(ctx, http.MethodPost, PathChangePlans+"/"+url.PathEscape(planID)+"/approve", nil, body)
	if err != nil {
		return nil, err
	}
	return decodePlanOperation(resp)
}

// RejectChangePlan 拒绝变更计划（POST .../{planId}/reject，body {reason}）；reason 必填。
// 该写操作需要人类 JWT（WithToken）。
func (c *Client) RejectChangePlan(ctx context.Context, planID, reason string) (*ChangePlanOperation, error) {
	planID, err := requirePlanID(planID)
	if err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("sdk: reject reason is required")
	}
	resp, err := c.Do(ctx, http.MethodPost, PathChangePlans+"/"+url.PathEscape(planID)+"/reject", nil, map[string]any{"reason": reason})
	if err != nil {
		return nil, err
	}
	return decodePlanOperation(resp)
}

// RollbackChangePlan 回滚变更计划（POST .../{planId}/rollback），返回回滚后的计划视图。
// 该写操作需要人类 JWT（WithToken）。
func (c *Client) RollbackChangePlan(ctx context.Context, planID string) (*ChangePlanOperation, error) {
	planID, err := requirePlanID(planID)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(ctx, http.MethodPost, PathChangePlans+"/"+url.PathEscape(planID)+"/rollback", nil, map[string]any{})
	if err != nil {
		return nil, err
	}
	return decodePlanOperation(resp)
}

// DeleteChangePlan 删除已过期 / 未执行的变更计划（DELETE .../{planId}）。
// 该写操作需要人类 JWT（WithToken）。
func (c *Client) DeleteChangePlan(ctx context.Context, planID string) (*ChangePlanOperation, error) {
	planID, err := requirePlanID(planID)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(ctx, http.MethodDelete, PathChangePlans+"/"+url.PathEscape(planID), nil, nil)
	if err != nil {
		return nil, err
	}
	return decodePlanOperation(resp)
}

func decodePlanOperation(resp *Response) (*ChangePlanOperation, error) {
	p, err := decodePlanResponse(resp)
	if err != nil {
		return nil, err
	}
	return &ChangePlanOperation{
		Success:       p.Success,
		PlanID:        p.PlanID,
		ApprovalToken: p.ApprovalToken,
		Status:        p.Status,
		Plan:          p.Plan,
	}, nil
}

func requirePlanID(planID string) (string, error) {
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return "", errors.New("sdk: plan id is required")
	}
	return planID, nil
}
