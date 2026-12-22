package kubuddy

import (
	"context"
	"encoding/base64"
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
	AccessToken               string `json:"accessToken"`
	TokenID                   string `json:"tokenId"`
	MFARequired               bool   `json:"mfaRequired,omitempty"`
	MFABindRequired           bool   `json:"mfaBindRequired,omitempty"`
	MFARecoveryCodesRemaining int    `json:"mfaRecoveryCodesRemaining"`
	MFAVerified               bool   `json:"mfaVerified,omitempty"`
}

// Login 以人类账号口令换取 JWT（POST /api/login.kuboard.cn/v4/login）。
// 该请求不携带客户端已配置的机器凭据（避免在匿名端点上透出 AK.SK）。
// 口令错误时服务端返回 HTTP 500（上游契约），错误体经 *APIError 透出。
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
		return nil, err
	}
	return &out, nil
}
