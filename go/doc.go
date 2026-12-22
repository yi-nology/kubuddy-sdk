// Package kubuddy 是 kubuddy-service 的 Go 客户端 SDK。
//
// 服务间对接共有三个面，本 SDK 按面拆成三个包：
//
//   - REST（本包，import "github.com/yi-nology/kubuddy-sdk/go"）：主端口 9090 上的
//     /api/** 与 /k8s-api/**。机器身份用 <AK>.<SK>（WithAccessKey；服务端需
//     AUTH_ACCEPT_ACCESS_KEY=1，且只放行 GET/HEAD 只读请求），人类身份用 JWT（WithToken）。
//     统一信封 {code,message?,exception?,data?,timestamp}；变更计划类端点例外（无信封）。
//   - MCP（mcp 包，import "github.com/yi-nology/kubuddy-sdk/go/mcp"）：POST /mcp，
//     JSON-RPC 2.0 over Streamable HTTP（SSE），41 个工具（含变更计划审批流），只认机器 API Key。
//   - RPC（rpc 包，import "github.com/yi-nology/kubuddy-sdk/go/rpc"）：Kitex 只读面，经 oekit NNS
//     发现 kubuddy-rpc（默认端口 9091），契约源自 kubuddy-service 的 idl/rpc/kubuddy.thrift；
//     直连兜底仅用于本地 / 联调。
//
// 另有 19095 运维查询端口（OpsBaseURL）：审计事件游标翻页（/audit/events）、
// 存活 / 就绪探针（/healthz、/readyz）与 Prometheus 文本指标（/metrics）。
//
// 最小示例：
//
//	cli, err := kubuddy.NewClient(
//		kubuddy.WithBaseURL("http://kubuddy:9090"),
//		kubuddy.WithAccessKey("AK", "SK"),
//	)
//	if err != nil { ... }
//	page, err := cli.ListClusters(ctx, kubuddy.ClusterListQuery{PageNum: 1, PageSize: 20})
package kubuddy
