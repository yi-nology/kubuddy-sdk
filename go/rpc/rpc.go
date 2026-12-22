// Package rpc 是 kubuddy 对内 Kitex RPC 面的客户端入口（契约 idl/rpc/kubuddy.thrift，
// 源自 kubuddy-service 仓库；生成代码内嵌于 rpc/internal/kubuddyrpc）。
//
// 与根包 kubuddy（REST）/ mcp（MCP）同属一套 SDK，是平台服务间只读调用的标准路径：
//   - 发现：经 oekit NNS 解析 DiscoveryName（"kubuddy-rpc"，端口随实例元数据下发）；
//     WithFallbackAddr 直连仅用于本地 / port-forward / 联调冒烟；
//   - 身份：机器 API Key（<AK>.<SK>），经 RPC metadata（x-kubuddy-access-key）透传；
//     变更计划类接口按凭据归属用户做 owner 校验；
//   - 错误：服务端类型化业务错误随 TTHeader biz-status 返回（40101/40301/40401/40001/50001）。
//
// 五个只读方法：ListClusters / GetCluster / ListK8sObjects / ListChangePlans / GetChangePlan。
// 写操作（导入/删除集群、审批/回滚计划）不在 RPC 契约内，请走 MCP 工具或 REST。
//
// 最小示例：
//
//	cli, err := rpc.NewClient(
//		rpc.WithNNS(nnsClient),
//		rpc.WithAccessKey("AK", "SK"),
//	)
//	if err != nil { ... }
//	pageNum, pageSize := int64(1), int64(20)
//	resp, err := cli.ListClusters(ctx, &rpc.ListClustersReq{PageNum: &pageNum, PageSize: &pageSize})
package rpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/pkg/endpoint"
	ekitkitex "github.com/oekit/kitex"
	nnskitex "github.com/oekit/kitex/nns/kitex"
	kitexotel "github.com/oekit/kitex/observability/tracing/instrumentation/kitexotel"
	nnsclient "github.com/oekit/nns/client"

	gen "github.com/yi-nology/kubuddy-sdk/go/rpc/internal/kubuddyrpc"
	kubuddyrpcservice "github.com/yi-nology/kubuddy-sdk/go/rpc/internal/kubuddyrpc/kubuddyrpcservice"
)

const (
	// DiscoveryName 是 kubuddy RPC 端点在 NNS 的注册 / 发现名。
	// 与 HTTP 短名 "kubuddy-service" 分名注册（NNS Instance 是单端口模型）。
	DiscoveryName = "kubuddy-rpc"
	// DefaultFallbackAddr 是直连兜底地址（仅本地 / port-forward / 联调冒烟）。
	DefaultFallbackAddr = "127.0.0.1:9091"
	// AccessKeyMetaKey 是承载服务身份（机器 API Key）的 RPC metadata 键。
	// 载体是 kitex metainfo persistent value（随 TTHeader 传输上报，逐字节区分大小写）。
	AccessKeyMetaKey = "x-kubuddy-access-key"

	defaultRPCTimeout     = 3 * time.Second
	defaultConnectTimeout = time.Second
)

// ErrMissingAccessKey 表示未配置服务身份凭据。
var ErrMissingAccessKey = errors.New("rpc: access key is required (WithAccessKey)")

// Client 是生成的 Kitex 客户端接口。
type Client = kubuddyrpcservice.Client

// 生成的请求 / 响应与视图类型（类型别名，消费方无需直接引 internal 包）。
type (
	KubuddyCluster      = gen.KubuddyCluster
	ListClustersReq     = gen.ListClustersReq
	ListClustersResp    = gen.ListClustersResp
	GetClusterReq       = gen.GetClusterReq
	GetClusterResp      = gen.GetClusterResp
	K8sCacheItem        = gen.K8sCacheItem
	ListK8sObjectsReq   = gen.ListK8sObjectsReq
	ListK8sObjectsResp  = gen.ListK8sObjectsResp
	ChangePlan          = gen.ChangePlan
	ListChangePlansReq  = gen.ListChangePlansReq
	ListChangePlansResp = gen.ListChangePlansResp
	GetChangePlanReq    = gen.GetChangePlanReq
	GetChangePlanResp   = gen.GetChangePlanResp
)

// CallerCredentialFromContext 读取 RPC metadata 里的服务身份凭据。
// 服务端与客户端共用本函数 ⇒ 键名只有一处定义（大小写敏感，错了会静默断链）。
func CallerCredentialFromContext(ctx context.Context) string {
	v, _ := metainfo.GetPersistentValue(ctx, AccessKeyMetaKey)
	return v
}

type options struct {
	svcClient      *nnsclient.ServiceClient
	fallbackAddr   string
	rpcTimeout     time.Duration
	connectTimeout time.Duration
	accessKey      string
}

// Option 配置 RPC 客户端。
type Option func(*options) error

// WithNNS 传入调用方进程的 NNS 客户端，按 DiscoveryName 解析实例。
// svcClient 为 nil 时退回 WithFallbackAddr 的直连形态。
func WithNNS(svcClient *nnsclient.ServiceClient) Option {
	return func(o *options) error {
		o.svcClient = svcClient
		return nil
	}
}

// WithFallbackAddr 设置直连兜底地址（不经服务发现，仅测试回环 / 本地 / 联调冒烟）。
func WithFallbackAddr(addr string) Option {
	return func(o *options) error {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return errors.New("rpc: fallback address is empty")
		}
		o.fallbackAddr = addr
		return nil
	}
}

// WithRPCTimeout 设置 RPC 超时（默认 3s）。
func WithRPCTimeout(d time.Duration) Option {
	return func(o *options) error {
		if d <= 0 {
			return errors.New("rpc: rpc timeout must be positive")
		}
		o.rpcTimeout = d
		return nil
	}
}

// WithConnectTimeout 设置连接超时（默认 1s）。
func WithConnectTimeout(d time.Duration) Option {
	return func(o *options) error {
		if d <= 0 {
			return errors.New("rpc: connect timeout must be positive")
		}
		o.connectTimeout = d
		return nil
	}
}

// WithAccessKey 设置机器身份凭据（<AK>.<SK>，SDK 负责用 "." 拼接）。
func WithAccessKey(accessKey, secretKey string) Option {
	return func(o *options) error {
		if err := validateKeyPart("access key", accessKey); err != nil {
			return fmt.Errorf("rpc: %w", err)
		}
		if err := validateKeyPart("secret key", secretKey); err != nil {
			return fmt.Errorf("rpc: %w", err)
		}
		o.accessKey = accessKey + "." + secretKey
		return nil
	}
}

// WithAccessKeyToken 直接设置已拼接好的 <AK>.<SK> 凭据串。
func WithAccessKeyToken(token string) Option {
	return func(o *options) error {
		token = strings.TrimSpace(token)
		if token == "" {
			return ErrMissingAccessKey
		}
		if hasSpaceOrControl(token) {
			return errors.New("rpc: access key token must not contain whitespace")
		}
		o.accessKey = token
		return nil
	}
}

// NewClient 构造 kubuddy RPC 客户端（服务发现经 oekit NNS；无 NNS 时走直连兜底地址）。
//
// 业务错误通路由 ekitkitex.WithBizErrorBridge 一站解决（自动附加 TTHeaderFramed +
// ClientTTHeaderHandler，类型化业务错误随 biz-status 头返回，调用方 errors.As 到
// eKit BizError）。OTel 链路透传与 ClientTTHeaderHandler 是 append 语义共存；
// 调用方进程未 tracing.Init 时零开销跳过。
func NewClient(opts ...Option) (Client, error) {
	o := &options{
		fallbackAddr:   DefaultFallbackAddr,
		rpcTimeout:     defaultRPCTimeout,
		connectTimeout: defaultConnectTimeout,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(o); err != nil {
			return nil, err
		}
	}
	if o.accessKey == "" {
		return nil, ErrMissingAccessKey
	}

	var dial client.Option
	if o.svcClient != nil {
		dial = client.WithResolver(nnskitex.NewResolver(o.svcClient))
	} else {
		dial = client.WithHostPorts(o.fallbackAddr)
	}
	clientOpts := []client.Option{
		dial,
		client.WithRPCTimeout(o.rpcTimeout),
		client.WithConnectTimeout(o.connectTimeout),
		ekitkitex.WithBizErrorBridge(),
		client.WithMiddlewareBuilder(accessKeyMiddlewareBuilder(o.accessKey)),
	}
	clientOpts = append(clientOpts, kitexotel.NewTracingClientOptions()...)
	return kubuddyrpcservice.NewClient(DiscoveryName, clientOpts...)
}

// accessKeyMiddlewareBuilder 把服务身份凭据注入 outgoing metainfo。
func accessKeyMiddlewareBuilder(accessKey string) endpoint.MiddlewareBuilder {
	return func(ctx context.Context) endpoint.Middleware {
		return func(next endpoint.Endpoint) endpoint.Endpoint {
			return func(ctx context.Context, req, resp any) error {
				ctx = metainfo.WithPersistentValue(ctx, AccessKeyMetaKey, accessKey)
				return next(ctx, req, resp)
			}
		}
	}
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

func hasSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}
