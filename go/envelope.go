package kubuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// Envelope 是 KuboardResponse<T> 的统一响应信封：
//
//	{code, message?, exception?, data?, timestamp, warnings?}
//
// 成功时 code=200；null 字段不出现（Jackson NON_NULL 语义）。
type Envelope struct {
	Message   string          `json:"message,omitempty"`
	Exception string          `json:"exception,omitempty"`
	Code      int             `json:"code"`
	Data      json.RawMessage `json:"data,omitempty"`
	Timestamp string          `json:"timestamp,omitempty"`
	Warnings  []string        `json:"warnings,omitempty"`
}

// Page 是 KuboardPage<T>：列表接口的通用分页壳 {list,pageNum,pageSize,total}。
type Page[T any] struct {
	List     []T   `json:"list"`
	PageNum  int64 `json:"pageNum"`
	PageSize int64 `json:"pageSize"`
	Total    int64 `json:"total"`
}

// decodeEnvelopeResponse 解信封并把 data 解到 out（out 可为 nil）。
func decodeEnvelopeResponse(resp *Response, out any) error {
	var env Envelope
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return fmt.Errorf("sdk: decode envelope: %w", err)
	}
	if env.Code != http.StatusOK {
		msg := env.Message
		if msg == "" {
			msg = truncateText(string(bytes.TrimSpace(resp.Body)), 512)
		}
		statusCode := resp.StatusCode
		if statusCode == http.StatusOK {
			statusCode = env.Code
		}
		var data json.RawMessage
		if trimmed := bytes.TrimSpace(env.Data); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			data = append(json.RawMessage(nil), trimmed...)
		}
		return &APIError{
			StatusCode: statusCode,
			Code:       env.Code,
			Message:    msg,
			Exception:  env.Exception,
			RequestID:  resp.RequestID,
			Data:       data,
			RawBody:    resp.Body,
		}
	}
	if out == nil || len(env.Data) == 0 || bytes.Equal(bytes.TrimSpace(env.Data), []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("sdk: decode envelope data: %w", err)
	}
	return nil
}

// DecodeEnvelope 把一段信封 JSON 的 data 解到 out；信封 code != 200 时返回 *APIError。
func DecodeEnvelope(body []byte, out any) error {
	resp := &Response{StatusCode: http.StatusOK, Body: body}
	return decodeEnvelopeResponse(resp, out)
}

// CollectPages 从第 1 页开始逐页拉取，直到凑齐 Total、某页为空或页内条数不足一页。
//
// 注意：offset 分页在并发写入下可能重复或遗漏；需要严格增量语义时，请使用
// 第 1 页到水位行即停的协议（README §10）。
func CollectPages[T any](
	ctx context.Context,
	pageSize int64,
	fetch func(ctx context.Context, pageNum, pageSize int64) (*Page[T], error),
) ([]T, error) {
	if fetch == nil {
		return nil, errors.New("sdk: CollectPages fetch function is nil")
	}
	if pageSize <= 0 {
		pageSize = 100
	}
	var all []T
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := fetch(ctx, pageNum, pageSize)
		if err != nil {
			return nil, err
		}
		if page == nil || len(page.List) == 0 {
			break
		}
		all = append(all, page.List...)
		if page.Total > 0 && int64(len(all)) >= page.Total {
			break
		}
		effective := page.PageSize
		if effective <= 0 {
			effective = pageSize
		}
		if int64(len(page.List)) < effective {
			break
		}
		if pageNum >= 100000 {
			return nil, errors.New("sdk: too many pages")
		}
	}
	return all, nil
}

func setQuery(q url.Values, key, val string) {
	if val != "" {
		q.Set(key, val)
	}
}

func setQueryInt64(q url.Values, key string, val int64) {
	if val != 0 {
		q.Set(key, strconv.FormatInt(val, 10))
	}
}

func setQueryInt(q url.Values, key string, val int) {
	if val != 0 {
		q.Set(key, strconv.Itoa(val))
	}
}

func setQueryBool(q url.Values, key string, val bool) {
	if val {
		q.Set(key, "true")
	}
}
