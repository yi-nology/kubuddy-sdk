package kubuddy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	pkgerrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"
)

// 哨兵错误：用 errors.Is(err, kubuddy.ErrForbidden) 按类别判断（*APIError 实现 Unwrap）。
var (
	ErrBadRequest       = errors.New("kubuddy: bad request")
	ErrUnauthorized     = errors.New("kubuddy: unauthorized")
	ErrForbidden        = errors.New("kubuddy: forbidden")
	ErrNotFound         = errors.New("kubuddy: not found")
	ErrRateLimited      = errors.New("kubuddy: rate limited")
	ErrServer           = errors.New("kubuddy: server error")
	ErrOperationFailed  = errors.New("kubuddy: operation failed")
	ErrResponseTooLarge = errors.New("kubuddy: response body exceeds limit")
	// ErrMFARequired 表示登录需要 MFA 校验码（HTTP 400 且错误信封 data.mfaRequired=true）。
	ErrMFARequired = errors.New("kubuddy: MFA code required")
)

// APIError 是 HTTP 非 2xx（或信封 code != 200）响应。
type APIError struct {
	StatusCode int
	Code       int
	Message    string
	Exception  string
	RequestID  string
	// Data 是错误信封的 data 原样（如登录 MFA 挑战 {"mfaRequired":true}、
	// 401 的 {"accessState":"..."}）；无 data 字段时为 nil。
	Data json.RawMessage
	// RawBody 是原始响应体（排障用；可能含敏感信息，勿直接写入日志）。
	RawBody []byte
}

// Error 实现 error。
func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "kubuddy: API error (http %d", e.StatusCode)
	if e.Code != 0 && e.Code != e.StatusCode {
		fmt.Fprintf(&b, ", code %d", e.Code)
	}
	b.WriteString(")")
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.RequestID != "" {
		b.WriteString(" [request-id ")
		b.WriteString(e.RequestID)
		b.WriteString("]")
	}
	return b.String()
}

// Unwrap 把 HTTP 状态映射为哨兵错误，供 errors.Is 分类判断。
func (e *APIError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return ErrBadRequest
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusTooManyRequests:
		return ErrRateLimited
	default:
		if e.StatusCode >= 500 {
			return ErrServer
		}
		return nil
	}
}

// BizError 把 API 错误转换为 oekit/pkg/errors.BizError（BizCode=Code，HTTPCode=StatusCode，
// Message=Message），便于消费方接入 oekit 生态的统一错误映射；不修改接收者。
func (e *APIError) BizError() *pkgerrors.BizError {
	if e == nil {
		return nil
	}
	return pkgerrors.NewBizErrorWithStatus(e.Code, e.StatusCode, e.Message)
}

// OperationError 表示 HTTP 200 但业务体返回 success=false（如变更计划端点）。
type OperationError struct {
	Message string
	RawBody []byte
}

// Error 实现 error。
func (e *OperationError) Error() string {
	if e.Message == "" {
		return "kubuddy: operation failed"
	}
	return "kubuddy: operation failed: " + e.Message
}

// Unwrap 使 errors.Is(err, ErrOperationFailed) 成立。
func (e *OperationError) Unwrap() error { return ErrOperationFailed }

// newAPIError 从非 2xx 响应体提取可读错误信息。
//
// 兼容三种响应形态：
//   - KuboardResponse 信封 {message?, exception?, code, data?, timestamp}；
//   - RFC 7807 ProblemDetail {type, title, status, detail}；
//   - 变更计划 / MCP 的无信封形态 {error, reason?, message?} 或 JSON-RPC error 对象。
func newAPIError(status int, requestID string, body []byte) *APIError {
	e := &APIError{
		StatusCode: status,
		Code:       status,
		RequestID:  requestID,
		RawBody:    append([]byte(nil), body...),
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return e
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		e.Message = truncateText(string(trimmed), 512)
		return e
	}
	if raw, ok := obj["code"]; ok {
		var code int
		if json.Unmarshal(raw, &code) == nil && code != 0 {
			e.Code = code
		}
	}
	if raw, ok := obj["data"]; ok {
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			e.Data = append(json.RawMessage(nil), trimmed...)
		}
	}
	e.Exception = jsonScalarString(obj["exception"])

	msg := firstNonEmpty(
		jsonScalarString(obj["message"]),
		jsonScalarString(obj["detail"]),
		jsonScalarString(obj["title"]),
		jsonScalarString(obj["localizedMessage"]),
	)
	if msg == "" {
		if s := jsonScalarString(obj["error"]); s != "" {
			msg = s
			if reason := jsonScalarString(obj["reason"]); reason != "" {
				msg = s + ": " + reason
			}
		} else if raw, ok := obj["error"]; ok && len(bytes.TrimSpace(raw)) > 0 && bytes.TrimSpace(raw)[0] == '{' {
			var rpcErr struct {
				Message string          `json:"message"`
				Data    json.RawMessage `json:"data"`
			}
			if json.Unmarshal(raw, &rpcErr) == nil && rpcErr.Message != "" {
				msg = rpcErr.Message
				if d := jsonScalarString(rpcErr.Data); d != "" {
					msg = rpcErr.Message + ": " + d
				}
			}
		}
	}
	if msg == "" {
		msg = truncateText(string(trimmed), 512)
	}
	e.Message = msg
	return e
}

func jsonScalarString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// truncateText 按 rune 截断并追加省略号（oekit/pkg/stringx，不腰斩 UTF-8）。
func truncateText(s string, maxLen int) string {
	return stringx.TruncEllipsis(s, maxLen)
}
