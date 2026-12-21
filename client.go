package kubuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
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
	// DefaultRetryBaseDelay 是默认重试退避基数（指数退避：base、2*base、...）。
	DefaultRetryBaseDelay = 200 * time.Millisecond
	// DefaultUserAgent 是默认 User-Agent。
	DefaultUserAgent = "kubuddy-sdk/0.1.0"
	// RequestIDHeader 是请求 / 响应链路 ID 头（客户端携带则服务端原样回显）。
	RequestIDHeader = "Kb-Request-Id"
)

// config 是 NewClient 的可变配置。
type config struct {
	baseURL        *url.URL
	opsBaseURL     *url.URL
	accessKey      string
	secretKey      string
	token          string
	httpClient     *http.Client
	timeout        time.Duration
	userAgent      string
	maxRetries     int
	retryBaseDelay time.Duration
}

// Option 配置 Client。
type Option func(*config) error

// WithBaseURL 设置主端口地址（默认 DefaultBaseURL），如 http://kubuddy:9090。
// 地址不得携带 query / fragment 或 userinfo（凭据走 WithAccessKey / WithToken）。
func WithBaseURL(raw string) Option {
	return func(c *config) error {
		u, err := parseBaseURL(raw)
		if err != nil {
			return fmt.Errorf("sdk: invalid base URL %q: %w", raw, err)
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
			return fmt.Errorf("sdk: invalid ops base URL %q: %w", raw, err)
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
			return fmt.Errorf("sdk: %w", err)
		}
		if err := validateKeyPart("secret key", secretKey); err != nil {
			return fmt.Errorf("sdk: %w", err)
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
			return errors.New("sdk: token is required")
		}
		if strings.ContainsAny(t, " \t\r\n") {
			return errors.New("sdk: token must not contain whitespace")
		}
		c.token = t
		return nil
	}
}

// WithHTTPClient 使用自定义 http.Client（设置后 WithTimeout 不再生效，超时由该客户端决定）。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) error {
		if hc == nil {
			return errors.New("sdk: http client is nil")
		}
		c.httpClient = hc
		return nil
	}
}

// WithTimeout 设置单次请求超时（默认 DefaultTimeout）；对未设置 WithHTTPClient 的客户端生效。
func WithTimeout(d time.Duration) Option {
	return func(c *config) error {
		if d <= 0 {
			return errors.New("sdk: timeout must be positive")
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

// WithRetry 设置只读请求（GET/HEAD/OPTIONS）的重试策略：maxRetries 为额外重试次数，
// baseDelay 为指数退避基数（0 表示不等待）。写请求（POST/PUT/PATCH/DELETE）永不自动重试。
func WithRetry(maxRetries int, baseDelay time.Duration) Option {
	return func(c *config) error {
		if maxRetries < 0 {
			return errors.New("sdk: maxRetries must not be negative")
		}
		if baseDelay < 0 {
			return errors.New("sdk: retry base delay must not be negative")
		}
		c.maxRetries = maxRetries
		c.retryBaseDelay = baseDelay
		return nil
	}
}

// Client 是 kubuddy-service 的 HTTP 客户端（REST 主端口 + 19095 运维查询端口）。
// 构造后并发安全。
type Client struct {
	baseURL        *url.URL
	opsBaseURL     *url.URL
	httpClient     *http.Client
	accessKeyToken string
	token          string
	userAgent      string
	maxRetries     int
	retryBaseDelay time.Duration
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
		baseURL:        base,
		opsBaseURL:     opsBase,
		timeout:        DefaultTimeout,
		userAgent:      DefaultUserAgent,
		maxRetries:     DefaultMaxRetries,
		retryBaseDelay: DefaultRetryBaseDelay,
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
		return nil, errors.New("sdk: WithAccessKey and WithToken are mutually exclusive")
	}
	hc := cfg.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: cfg.timeout}
	}
	c := &Client{
		baseURL:        cfg.baseURL,
		opsBaseURL:     cfg.opsBaseURL,
		httpClient:     hc,
		token:          cfg.token,
		userAgent:      cfg.userAgent,
		maxRetries:     cfg.maxRetries,
		retryBaseDelay: cfg.retryBaseDelay,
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
// 2xx 返回 Response；非 2xx 返回 *APIError（原始响应体在 RawBody）。
// 只有 GET/HEAD/OPTIONS 会在网络错误、429、5xx 时按 WithRetry 重试。
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) (*Response, error) {
	return c.do(ctx, c.baseURL, method, path, query, body)
}

// DoOps 向 19095 运维查询端口发起请求（健康探针 / 审计查询 / 指标）。
func (c *Client) DoOps(ctx context.Context, method, path string, query url.Values, body any) (*Response, error) {
	return c.do(ctx, c.opsBaseURL, method, path, query, body)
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

func (c *Client) applyAuth(req *http.Request) {
	if c.accessKeyToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessKeyToken)
		return
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

func (c *Client) do(ctx context.Context, base *url.URL, method, path string, query url.Values, body any) (*Response, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		return nil, errors.New("sdk: HTTP method is required")
	}
	target, err := buildURL(base, path, query)
	if err != nil {
		return nil, err
	}
	payload, err := encodeBody(body)
	if err != nil {
		return nil, fmt.Errorf("sdk: encode request body: %w", err)
	}
	idempotent := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	attempts := 1
	if idempotent {
		attempts += c.maxRetries
	}
	var lastErr error
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("sdk: %s %s: %w", method, path, err)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("sdk: build request: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		if c.userAgent != "" {
			req.Header.Set("User-Agent", c.userAgent)
		}
		if len(payload) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		c.applyAuth(req)
		if rid := RequestIDFromContext(ctx); rid != "" {
			req.Header.Set(RequestIDHeader, rid)
		}

		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("sdk: %s %s: %w", method, path, ctxErr)
			}
			lastErr = fmt.Errorf("sdk: %s %s: %w", method, path, doErr)
			if attempt+1 < attempts {
				if werr := sleepContext(ctx, c.retryDelay(nil, attempt)); werr != nil {
					return nil, werr
				}
				continue
			}
			return nil, lastErr
		}
		raw, readErr := io.ReadAll(resp.Body)
		httpResp := &Response{
			StatusCode: resp.StatusCode,
			Header:     resp.Header,
			Body:       raw,
			RequestID:  resp.Header.Get(RequestIDHeader),
		}
		_ = resp.Body.Close()
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("sdk: %s %s: %w", method, path, ctxErr)
			}
			lastErr = fmt.Errorf("sdk: read response body: %w", readErr)
			if attempt+1 < attempts {
				if werr := sleepContext(ctx, c.retryDelay(nil, attempt)); werr != nil {
					return nil, werr
				}
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return httpResp, nil
		}
		apiErr := newAPIError(resp.StatusCode, httpResp.RequestID, raw)
		if idempotent && attempt+1 < attempts && retryableStatus(resp.StatusCode) {
			lastErr = apiErr
			if werr := sleepContext(ctx, c.retryDelay(resp.Header, attempt)); werr != nil {
				return nil, werr
			}
			continue
		}
		return nil, apiErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("sdk: request failed")
}

func (c *Client) doEnvelope(ctx context.Context, method, path string, query url.Values, body, out any) error {
	resp, err := c.Do(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	return decodeEnvelopeResponse(resp, out)
}

func (c *Client) retryDelay(header http.Header, attempt int) time.Duration {
	if header != nil {
		if ra := strings.TrimSpace(header.Get("Retry-After")); ra != "" {
			if sec, err := strconv.Atoi(ra); err == nil && sec > 0 {
				return time.Duration(sec) * time.Second
			}
		}
	}
	if c.retryBaseDelay <= 0 {
		return 0
	}
	delay := c.retryBaseDelay << attempt
	const maxDelay = 5 * time.Second
	if delay > maxDelay {
		delay = maxDelay
	}
	return delay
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

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("sdk: retry wait: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

func encodeBody(body any) ([]byte, error) {
	switch v := body.(type) {
	case nil:
		return nil, nil
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	case io.Reader:
		return io.ReadAll(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
}

func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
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

func validateKeyPart(name, v string) error {
	if v == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.ContainsAny(v, ". \t\r\n") {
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
		return "", fmt.Errorf("sdk: build URL: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}
