package kubuddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/oekit/pkg/httpjson"
	"github.com/oekit/pkg/mathx"
	"github.com/oekit/pkg/timex"

	"github.com/yi-nology/kubuddy-sdk/go/internal/sdkhttp"
)

const (
	// DefaultBaseURL 是主端口默认地址（REST /api/** 与 MCP /mcp）。
	DefaultBaseURL = "http://127.0.0.1:9090"
	// DefaultOpsBaseURL 是 19095 运维查询端口默认地址（/healthz /readyz /metrics /audit/events）。
	DefaultOpsBaseURL = "http://127.0.0.1:19095"
	// DefaultTimeout 是单次请求默认超时。
	DefaultTimeout = 30 * time.Second
	// DefaultMaxRetries 是只读请求（GET/HEAD/OPTIONS）默认最大重试次数。
	DefaultMaxRetries = 2
	// DefaultRetryBaseDelay 是默认重试退避基数（指数退避：base、2*base、...，上限 5s）。
	DefaultRetryBaseDelay = 200 * time.Millisecond
	// DefaultRetryJitter 是默认退避抖动比例（单边向上抖动 [d, d*(1+0.2)]，防惊群）。
	DefaultRetryJitter = 0.2
	// DefaultMaxResponseBytes 是单个响应体读取上限（防异常服务端撑爆内存）；超限返回 ErrResponseTooLarge。
	DefaultMaxResponseBytes int64 = 64 << 20
	// DefaultUserAgent 是默认 User-Agent。
	DefaultUserAgent = sdkhttp.UserAgent
	// RequestIDHeader 是请求 / 响应链路 ID 头（客户端携带则服务端原样回显）。
	RequestIDHeader = "Kb-Request-Id"

	maxRetryDelay = 5 * time.Second
)

type skipAuthKey struct{}

// config 是 NewClient 的可变配置。
type config struct {
	baseURL          *url.URL
	opsBaseURL       *url.URL
	accessKey        string
	secretKey        string
	token            string
	httpClient       *http.Client
	timeout          time.Duration
	userAgent        string
	extraHeaders     [][2]string
	headerInjector   func(context.Context, http.Header)
	maxRetries       int
	retryBaseDelay   time.Duration
	retryJitter      float64
	maxResponseBytes int64
}

// Option 配置 Client。
type Option func(*config) error

// WithBaseURL 设置主端口地址（默认 DefaultBaseURL），如 http://kubuddy:9090。
//
// 地址经 oekit/pkg/httpjson.NormalizeBaseURL 规范化：可省略 scheme（补 http://）、
// 去首尾空白与尾斜杠。不得携带 query / fragment 或 userinfo（凭据走 WithAccessKey / WithToken）。
func WithBaseURL(raw string) Option {
	return func(c *config) error {
		u, err := parseBaseURL(raw)
		if err != nil {
			return fmt.Errorf("kubuddy: invalid base URL: %w", err)
		}
		c.baseURL = u
		return nil
	}
}

// WithOpsBaseURL 设置 19095 运维查询端口地址（默认 DefaultOpsBaseURL）。
func WithOpsBaseURL(raw string) Option {
	return func(c *config) error {
		u, err := parseBaseURL(raw)
		if err != nil {
			return fmt.Errorf("kubuddy: invalid ops base URL: %w", err)
		}
		c.opsBaseURL = u
		return nil
	}
}

// WithAccessKey 设置机器身份凭据（<AK>.<SK>）。
//
// 服务端口径：需要 AUTH_ACCEPT_ACCESS_KEY=1 才放行；只放行 GET/HEAD 只读 REST 面，
// 写操作 / 变更计划审批仍需人类 JWT（WithToken）或走 MCP 变更计划审批流。
func WithAccessKey(accessKey, secretKey string) Option {
	return func(c *config) error {
		if err := validateKeyPart("access key", accessKey); err != nil {
			return fmt.Errorf("kubuddy: %w", err)
		}
		if err := validateKeyPart("secret key", secretKey); err != nil {
			return fmt.Errorf("kubuddy: %w", err)
		}
		c.accessKey = accessKey
		c.secretKey = secretKey
		return nil
	}
}

// WithToken 设置人类会话 JWT（Authorization: Bearer <JWT>）。
// 与 WithAccessKey 互斥；未设置凭据时客户端也能调用匿名端点（如 /api/anonymous.*）。
func WithToken(token string) Option {
	return func(c *config) error {
		t := strings.TrimSpace(token)
		if t == "" {
			return errors.New("kubuddy: token is required")
		}
		if hasSpaceOrControl(t) {
			return errors.New("kubuddy: token must not contain whitespace")
		}
		c.token = t
		return nil
	}
}

// WithHTTPClient 使用自定义 http.Client（设置后 WithTimeout 不再生效，超时由该客户端决定）。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) error {
		if hc == nil {
			return errors.New("kubuddy: http client is nil")
		}
		c.httpClient = hc
		return nil
	}
}

// WithTimeout 设置单次请求超时（默认 DefaultTimeout）；对未设置 WithHTTPClient 的客户端生效。
func WithTimeout(d time.Duration) Option {
	return func(c *config) error {
		if d <= 0 {
			return errors.New("kubuddy: timeout must be positive")
		}
		c.timeout = d
		return nil
	}
}

// WithUserAgent 设置 User-Agent（默认 DefaultUserAgent）。
func WithUserAgent(ua string) Option {
	return func(c *config) error {
		c.userAgent = strings.TrimSpace(ua)
		return nil
	}
}

// WithHeader 追加一个静态请求头（同名头可多次设置，按 Add 语义追加）。
// 例外：Content-Type 采用覆盖语义（最后一次设置生效，不追加重复值），优先级高于
// SDK 为 JSON 请求体自动设置的 application/json；WithHeaderInjector 仍在其后执行。
// 典型用途：网关路由头、租户标识；鉴权头仍由 WithAccessKey / WithToken 管理。
func WithHeader(key, value string) Option {
	return func(c *config) error {
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t\r\n:") {
			return fmt.Errorf("kubuddy: invalid header name %q", key)
		}
		if strings.ContainsAny(value, "\r\n") {
			return errors.New("kubuddy: header value must not contain CR or LF")
		}
		c.extraHeaders = append(c.extraHeaders, [2]string{http.CanonicalHeaderKey(key), value})
		return nil
	}
}

// WithHeaderInjector 设置动态请求头注入钩子（每请求调用；在鉴权、静态头之后执行，匿名请求最终移除 Authorization）。
// 典型用途：注入 traceparent / 动态签发的凭据——SDK 本身不引入 OTel 依赖。
func WithHeaderInjector(fn func(ctx context.Context, h http.Header)) Option {
	return func(c *config) error {
		if fn == nil {
			return errors.New("kubuddy: header injector is nil")
		}
		c.headerInjector = fn
		return nil
	}
}

// WithRetry 设置只读请求（GET/HEAD/OPTIONS）的重试策略：maxRetries 为额外重试次数，
// baseDelay 为指数退避基数（0 表示不等待）。写请求（POST/PUT/PATCH/DELETE）永不自动重试。
func WithRetry(maxRetries int, baseDelay time.Duration) Option {
	return func(c *config) error {
		if maxRetries < 0 {
			return errors.New("kubuddy: maxRetries must not be negative")
		}
		if baseDelay < 0 {
			return errors.New("kubuddy: retry base delay must not be negative")
		}
		c.maxRetries = maxRetries
		c.retryBaseDelay = baseDelay
		return nil
	}
}

// WithRetryJitter 设置指数退避的单边向上抖动比例（0~1，默认 DefaultRetryJitter）。
// 0 关闭抖动；由 oekit/pkg/mathx.Unstable 实现 [d, d*(1+deviation)]。
func WithRetryJitter(deviation float64) Option {
	return func(c *config) error {
		if deviation < 0 || deviation > 1 {
			return errors.New("kubuddy: retry jitter must be within [0, 1]")
		}
		c.retryJitter = deviation
		return nil
	}
}

// WithMaxResponseBytes 设置单响应体读取上限（默认 DefaultMaxResponseBytes）。
// 超过上限的响应返回 ErrResponseTooLarge，不会把半截报文交给解码层。
func WithMaxResponseBytes(n int64) Option {
	return func(c *config) error {
		if n <= 0 {
			return errors.New("kubuddy: max response bytes must be positive")
		}
		c.maxResponseBytes = n
		return nil
	}
}

// Client 是 kubuddy-service 的 HTTP 客户端（REST 主端口 + 19095 运维查询端口）。
// 构造后并发安全。
type Client struct {
	baseURL          *url.URL
	opsBaseURL       *url.URL
	httpClient       *http.Client
	accessKeyToken   string
	token            string
	userAgent        string
	extraHeaders     [][2]string
	headerInjector   func(context.Context, http.Header)
	maxRetries       int
	retryBaseDelay   time.Duration
	retryJitter      float64
	maxResponseBytes int64
}

// NewClient 构造客户端。
func NewClient(opts ...Option) (*Client, error) {
	base, err := parseBaseURL(DefaultBaseURL)
	if err != nil {
		return nil, err
	}
	opsBase, err := parseBaseURL(DefaultOpsBaseURL)
	if err != nil {
		return nil, err
	}
	cfg := &config{
		baseURL:          base,
		opsBaseURL:       opsBase,
		timeout:          DefaultTimeout,
		userAgent:        DefaultUserAgent,
		maxRetries:       DefaultMaxRetries,
		retryBaseDelay:   DefaultRetryBaseDelay,
		retryJitter:      DefaultRetryJitter,
		maxResponseBytes: DefaultMaxResponseBytes,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(cfg); err != nil {
			return nil, err
		}
	}
	if cfg.accessKey != "" && cfg.token != "" {
		return nil, errors.New("kubuddy: WithAccessKey and WithToken are mutually exclusive")
	}
	hc := cfg.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: cfg.timeout}
	}
	c := &Client{
		baseURL:          cfg.baseURL,
		opsBaseURL:       cfg.opsBaseURL,
		httpClient:       sdkhttp.SameOrigin(hc),
		token:            cfg.token,
		userAgent:        cfg.userAgent,
		extraHeaders:     cfg.extraHeaders,
		headerInjector:   cfg.headerInjector,
		maxRetries:       cfg.maxRetries,
		retryBaseDelay:   cfg.retryBaseDelay,
		retryJitter:      cfg.retryJitter,
		maxResponseBytes: cfg.maxResponseBytes,
	}
	if cfg.accessKey != "" {
		c.accessKeyToken = cfg.accessKey + "." + cfg.secretKey
	}
	return c, nil
}

// BaseURL 返回主端口基地址（不含尾部斜杠）。
func (c *Client) BaseURL() string { return strings.TrimRight(c.baseURL.String(), "/") }

// OpsBaseURL 返回 19095 运维查询端口基地址（不含尾部斜杠）。
func (c *Client) OpsBaseURL() string { return strings.TrimRight(c.opsBaseURL.String(), "/") }

// Response 是原始 HTTP 响应。
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	// RequestID 取自响应头 Kb-Request-Id（服务端为请求生成或回显的链路 ID）。
	RequestID string
}

// Do 向主端口发起任意 REST 请求。
//
// path 形如 /api/cluster.kuboard.cn/v4/cluster（已转义的路径段原样保留）；
// query 可为 nil；body 为 nil、[]byte、string、io.Reader 或可 JSON 序列化的值。
// 只有可 JSON 序列化的 body 才自动带 Content-Type: application/json；[]byte / string /
// io.Reader 原始 body 不自动设置 Content-Type（由调用方通过 WithHeader("Content-Type", ...)
// 指定，例如 /k8s-api 的 YAML 或 strategic-merge-patch）。
// 2xx 返回 Response；非 2xx 返回 *APIError（原始响应体在 RawBody）。
// 只有 GET/HEAD/OPTIONS 会在网络错误、429、5xx 时按 WithRetry 重试。
// 传输层由 oekit/pkg/httpjson.DoRaw 承担（限容读体 / 连接复用排空 / 响应头快照）。
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) (*Response, error) {
	return c.do(ctx, c.baseURL, method, path, query, body)
}

// DoOps 向 19095 运维查询端口发起请求（健康探针 / 审计查询 / 指标）。
func (c *Client) DoOps(ctx context.Context, method, path string, query url.Values, body any) (*Response, error) {
	return c.do(ctx, c.opsBaseURL, method, path, query, body)
}

// DoEnvelope 向主端口发起请求并按 KuboardResponse 信封解码 data 到 out（out 可为 nil）。
// 用于访问未提供类型化方法的路由；非 2xx 或信封 code != 200 返回 *APIError。
func (c *Client) DoEnvelope(ctx context.Context, method, path string, query url.Values, body, out any) error {
	resp, err := c.Do(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	return decodeEnvelopeResponse(resp, out)
}

type requestIDKey struct{}

// WithRequestID 把链路 ID 放进 context：请求会带上 Kb-Request-Id，服务端原样回显。
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, strings.TrimSpace(requestID))
}

// RequestIDFromContext 读取 WithRequestID 注入的链路 ID。
func RequestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

// skipAuth 标记「本次请求不携带鉴权头」（登录等匿名端点用，避免透出已有机器凭据）。
func skipAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipAuthKey{}, true)
}

// requestHeaderSetter 构造每请求头注入函数。
// contentType 只对 JSON 序列化的请求体非空；原始 body 的 Content-Type 由调用方显式指定。
func (c *Client) requestHeaderSetter(ctx context.Context, contentType string) func(http.Header) {
	return func(h http.Header) {
		h.Set("Accept", "application/json")
		if c.userAgent != "" {
			h.Set("User-Agent", c.userAgent)
		}
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		if !skipAuthFromContext(ctx) {
			if c.accessKeyToken != "" {
				h.Set("Authorization", "Bearer "+c.accessKeyToken)
			} else if c.token != "" {
				h.Set("Authorization", "Bearer "+c.token)
			}
		}
		if rid := RequestIDFromContext(ctx); rid != "" {
			h.Set(RequestIDHeader, rid)
		}
		for _, kv := range c.extraHeaders {
			if kv[0] == "Content-Type" {
				// Content-Type 覆盖自动设置（最后一次 WithHeader 生效），避免重复头。
				h.Set("Content-Type", kv[1])
			} else {
				h.Add(kv[0], kv[1])
			}
		}
		if c.headerInjector != nil {
			c.headerInjector(ctx, h)
		}
		// Static headers and injectors must not accidentally re-add the
		// service credential to an anonymous login or operational probe.
		if skipAuthFromContext(ctx) {
			for k := range h {
				if strings.EqualFold(k, "Authorization") {
					delete(h, k)
				}
			}
		}
	}
}

func skipAuthFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(skipAuthKey{}).(bool)
	return v
}

func (c *Client) do(ctx context.Context, base *url.URL, method, path string, query url.Values, body any) (*Response, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		return nil, errors.New("kubuddy: HTTP method is required")
	}
	target, err := buildURL(base, path, query)
	if err != nil {
		return nil, err
	}
	payload, contentType, err := encodeBody(body)
	if err != nil {
		return nil, fmt.Errorf("kubuddy: encode request body: %w", err)
	}
	idempotent := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	attempts := 1
	if idempotent {
		attempts += c.maxRetries
	}
	var lastErr error
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("kubuddy: %s %s: %w", method, path, err)
		}
		raw, doErr := httpjson.DoRaw(ctx, c.httpClient, httpjson.Request{
			Method: method,
			URL:    target,
			Body:   payload,
			Header: c.requestHeaderSetter(ctx, contentType),
		}, c.maxResponseBytes)
		if doErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("kubuddy: %s %s: %w", method, path, ctxErr)
			}
			lastErr = fmt.Errorf("kubuddy: %s %s: %w", method, path, doErr)
			if attempt+1 < attempts {
				if werr := c.waitRetry(ctx, nil, attempt); werr != nil {
					return nil, werr
				}
				continue
			}
			return nil, lastErr
		}
		if raw.Truncated {
			return nil, fmt.Errorf("kubuddy: %s %s: %w (limit %d bytes)", method, path, ErrResponseTooLarge, c.maxResponseBytes)
		}
		requestID := raw.Header.Get(RequestIDHeader)
		httpResp := &Response{
			StatusCode: raw.StatusCode,
			Header:     raw.Header,
			Body:       raw.Body,
			RequestID:  requestID,
		}
		if raw.StatusCode >= 200 && raw.StatusCode < 300 {
			return httpResp, nil
		}
		apiErr := newAPIError(raw.StatusCode, requestID, raw.Body)
		if idempotent && attempt+1 < attempts && retryableStatus(raw.StatusCode) {
			lastErr = apiErr
			if werr := c.waitRetry(ctx, raw.Header, attempt); werr != nil {
				return nil, werr
			}
			continue
		}
		return nil, apiErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("kubuddy: request failed")
}

func (c *Client) doEnvelope(ctx context.Context, method, path string, query url.Values, body, out any) error {
	return c.DoEnvelope(ctx, method, path, query, body, out)
}

func (c *Client) waitRetry(ctx context.Context, header http.Header, attempt int) error {
	if err := timex.SleepContext(ctx, c.retryDelay(header, attempt)); err != nil {
		return fmt.Errorf("kubuddy: retry wait: %w", err)
	}
	return nil
}

// retryDelay 计算第 attempt 次失败后的退避时长（attempt 从 0 起）：
// 指数退避（上限 maxRetryDelay）→ 单边向上抖动（防惊群）→ 采信服务端 Retry-After
// 建议（秒数或 HTTP-date，由 oekit/pkg/httpjson 解析并按 ≤5min 规则钳制）。
func (c *Client) retryDelay(header http.Header, attempt int) time.Duration {
	local := time.Duration(0)
	if c.retryBaseDelay > 0 {
		delay := c.retryBaseDelay
		for range attempt {
			if delay > maxRetryDelay/2 {
				delay = maxRetryDelay
				break
			}
			delay *= 2
		}
		if delay > maxRetryDelay {
			delay = maxRetryDelay
		}
		if c.retryJitter > 0 {
			delay = mathx.NewUnstable(c.retryJitter).UpwardDuration(delay)
		}
		local = delay
	}
	if header != nil {
		if hint, ok := httpjson.ParseRetryAfter(header.Get("Retry-After"), time.Now()); ok {
			local = httpjson.SelectRetryDelay(local, hint)
		}
	}
	return local
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// encodeBody 编码请求体并返回默认 Content-Type。
// 仅 JSON 序列化分支返回 application/json；原始 body（[]byte/string/io.Reader）返回空，
// 由调用方通过 WithHeader("Content-Type", ...) 或 WithHeaderInjector 指定。
func encodeBody(body any) ([]byte, string, error) {
	switch v := body.(type) {
	case nil:
		return nil, "", nil
	case []byte:
		return v, "", nil
	case string:
		return []byte(v), "", nil
	case io.Reader:
		b, err := io.ReadAll(v)
		return b, "", err
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, "", err
		}
		return b, "application/json", nil
	}
}

func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	if i := strings.Index(raw, "://"); i > 0 {
		scheme := strings.ToLower(raw[:i])
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("scheme must be http or https, got %q", raw[:i])
		}
	}
	u, err := url.Parse(httpjson.NormalizeBaseURL(raw))
	if err != nil {
		return nil, errors.New("malformed URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("host is required")
	}
	if u.User != nil {
		return nil, errors.New("userinfo in URL is not supported; use WithAccessKey or WithToken")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("query or fragment is not allowed")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func hasSpaceOrControl(v string) bool {
	return strings.ContainsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func validateKeyPart(name, v string) error {
	if v == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.Contains(v, ".") || hasSpaceOrControl(v) {
		return fmt.Errorf("%s must not contain '.', whitespace, or control characters", name)
	}
	return nil
}

func buildURL(base *url.URL, path string, query url.Values) (string, error) {
	raw := strings.TrimRight(base.String(), "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u, err := url.Parse(raw + path)
	if err != nil {
		return "", fmt.Errorf("kubuddy: build URL: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}
