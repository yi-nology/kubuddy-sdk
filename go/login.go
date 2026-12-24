package kubuddy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// PathLogin 是人类账号登录路由（匿名端点）。
const PathLogin = "/api/login.kuboard.cn/v4/login"

// LoginRequest 是登录请求。Password 为明文口令，SDK 按服务端契约做 Base64 编码后提交；
// UserSource 为空时默认 "dao"。
type LoginRequest struct {
	Username   string
	Password   string
	UserSource string
	TOTPCode   string
}

// LoginResult 是登录结果（accessToken 可直接传给 WithToken）。
type LoginResult struct {
	AccessToken string `json:"accessToken"`
	TokenID     string `json:"tokenId"`
	// Deprecated: 服务端成功响应从不设置 mfaRequired；MFA 挑战通过 400 错误信封表达，
	// 请用 *MFARequiredError / APIError.Data 判断。
	MFARequired               bool `json:"mfaRequired,omitempty"`
	MFABindRequired           bool `json:"mfaBindRequired,omitempty"`
	MFARecoveryCodesRemaining int  `json:"mfaRecoveryCodesRemaining"`
	MFAVerified               bool `json:"mfaVerified,omitempty"`
}

// MFARequiredError 表示登录需要 MFA 校验码（HTTP 400 且错误信封 data.mfaRequired=true）。
// 错误链保留 *APIError：errors.As(err, &apiErr) 可读取 StatusCode/Data/RawBody，
// errors.Is(err, ErrMFARequired) 与 errors.Is(err, ErrBadRequest) 均成立。
type MFARequiredError struct {
	APIError
}

// Error 实现 error。
func (e *MFARequiredError) Error() string { return e.APIError.Error() }

// Unwrap 同时暴露 *APIError 与 ErrMFARequired。
func (e *MFARequiredError) Unwrap() []error {
	return []error{&e.APIError, ErrMFARequired}
}

// Login 以人类账号口令换取 JWT（POST /api/login.kuboard.cn/v4/login）。
// 该请求不携带客户端已配置的机器凭据（避免在匿名端点上透出 AK.SK）。
//
// 服务端响应契约：
//   - 用户名或密码错误、账号锁定/过期/禁用：HTTP 401 错误信封（开启详细失败提示时 data.accessState 有值）；
//   - 参数错误、userSource 非法、MFA 校验码无效：HTTP 400 错误信封；
//   - MFA 校验码必填：HTTP 400 + data.mfaRequired=true，返回 *MFARequiredError；
//   - 服务端内部错误：HTTP 500 错误信封。
func (c *Client) Login(ctx context.Context, req LoginRequest) (*LoginResult, error) {
	if strings.TrimSpace(req.Username) == "" {
		return nil, errors.New("kubuddy: username is required")
	}
	if req.Password == "" {
		return nil, errors.New("kubuddy: password is required")
	}
	userSource := strings.TrimSpace(req.UserSource)
	if userSource == "" {
		userSource = "dao"
	}
	body := map[string]any{
		"username":   req.Username,
		"password":   base64.StdEncoding.EncodeToString([]byte(req.Password)),
		"userSource": userSource,
	}
	if req.TOTPCode != "" {
		body["totpCode"] = req.TOTPCode
	}
	var out LoginResult
	if err := c.doEnvelope(skipAuth(ctx), http.MethodPost, PathLogin, nil, body, &out); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && isMFARequired(apiErr) {
			return nil, &MFARequiredError{APIError: *apiErr}
		}
		return nil, err
	}
	return &out, nil
}

// isMFARequired 判断 400 错误信封是否带 data.mfaRequired=true。
func isMFARequired(apiErr *APIError) bool {
	if apiErr == nil || apiErr.StatusCode != http.StatusBadRequest || len(apiErr.Data) == 0 {
		return false
	}
	var data struct {
		MFARequired bool `json:"mfaRequired"`
	}
	return json.Unmarshal(apiErr.Data, &data) == nil && data.MFARequired
}
