# KuBuddy Go SDK

给其他 Go 服务（平台侧）对接 **kubuddy-service** 的客户端 SDK。三个包对应三个对接面，
另有 19095 运维查询面（审计事件 / 探针 / 指标）：

| 包 | 导入路径 | 对接面 | 鉴权 |
| --- | --- | --- | --- |
| `kubuddy` | `github.com/yi-nology/kubuddy-sdk` | REST 主端口（9090）`/api/**`、`/k8s-api/**` | `<AK>.<SK>` 只读（需服务端 `AUTH_ACCEPT_ACCESS_KEY=1`）或人类 JWT |
| `mcp` | `github.com/yi-nology/kubuddy-sdk/mcp` | MCP `POST /mcp`（同 9090） | 只认 `<AK>.<SK>`（JWT 一律 401） |
| `rpc` | `github.com/yi-nology/kubuddy-sdk/rpc` | Kitex 只读 RPC（9091，NNS 发现名 `kubuddy-rpc`） | RPC metadata `x-kubuddy-access-key` = `<AK>.<SK>` |
| `kubuddy`（Ops） | 同上（`WithOpsBaseURL`） | 19095 `/audit/events` `/healthz` `/readyz` `/metrics` | 审计同 Bearer；探针 / 指标匿名 |

已封装：集群列表 / 详情、集群缓存对象列表与缓存资源配置、变更计划列表 / 详情 / 审批 /
拒绝 / 回滚 / 删除、审计事件游标翻页（`IterAuditEvents`）、探针与指标、MCP 工具调用、
RPC 五个只读方法；其余 185 条路由可用 `Do` / `DoOps` 直调。

## 安装

```bash
go get github.com/yi-nology/kubuddy-sdk@v0.1.0
```

要求 Go ≥ `go.mod` 的 go 指令（当前 1.26.0）。根包 `kubuddy` 与 `mcp` 包只用标准库，
不引入第三方依赖；只有 `rpc` 包需要 Kitex / oekit NNS 依赖（版本与 kubuddy-service 对齐）。

## 仓库结构

```
kubuddy-sdk/
├── client.go / errors.go / envelope.go   客户端核心：配置、鉴权、信封、错误、重试
├── clusters.go / resources.go            集群 / 集群缓存资源
├── changeplans.go                        变更计划（无信封响应端点）
├── audit.go / health.go                  19095 运维查询面（审计 / 探针 / 指标）
├── mcp/                                  MCP 客户端（JSON-RPC 2.0 + SSE 会话）
└── rpc/                                  Kitex RPC 客户端
    ├── rpc.go                            客户端构造 / 选项 / 类型别名
    └── internal/kubuddyrpc/              生成的 thrift 客户端代码（契约见 kubuddy-service）
```

## REST 快速开始

```go
import "github.com/yi-nology/kubuddy-sdk"

cli, err := kubuddy.NewClient(
    kubuddy.WithBaseURL("http://kubuddy.kuboard.svc:9090"),
    kubuddy.WithAccessKey(os.Getenv("KUBUDDY_AK"), os.Getenv("KUBUDDY_SK")),
    kubuddy.WithOpsBaseURL("http://kubuddy.kuboard.svc:19095"),
)
if err != nil {
    return err
}
ctx := kubuddy.WithRequestID(ctx, "req-123") // 可选：请求带 Kb-Request-Id，服务端原样回显

page, err := cli.ListClusters(ctx, kubuddy.ClusterListQuery{
    PageNum: 1, PageSize: 50, HealthStatus: "ready",
})
cl, err := cli.GetCluster(ctx, uid)
objects, err := cli.ListCachedObjects(ctx, kubuddy.ClusterCacheQuery{
    APIGroup: "apps", Resource: "deployments", Namespaced: true,
    ClusterID: uid, PageNum: 1, PageSize: 50,
})
resources, err := cli.ListCachedResources(ctx)
```

### 鉴权口径

- `WithAccessKey(ak, sk)` → `Authorization: Bearer <AK>.<SK>`。服务端需显式开启
  `AUTH_ACCEPT_ACCESS_KEY=1`（默认关闭以保住 819 例黄金对拍契约），且**只放行 GET/HEAD**
  与 `/api/**`（登录域除外）、`/k8s-api/**`；机器凭据不获得额外权限（RBAC 照常生效）。
- `WithToken(jwt)` → 人类会话 JWT；与 `WithAccessKey` **互斥**（NewClient 直接报错）。
- 都不设时可调匿名端点（如 `/api/anonymous.kuboard.cn/v4/branding`）。

### 错误模型

HTTP 非 2xx 或信封 `code != 200` 返回 `*kubuddy.APIError`；HTTP 200 但 `success=false`（变更计划）
返回 `*kubuddy.OperationError`。`*APIError.Unwrap` 映射哨兵错误，可直接 `errors.Is` 分类：

```go
var apiErr *kubuddy.APIError
if errors.As(err, &apiErr) {
    log.Printf("http=%d code=%d msg=%s requestID=%s",
        apiErr.StatusCode, apiErr.Code, apiErr.Message, apiErr.RequestID)
}
switch {
case errors.Is(err, kubuddy.ErrUnauthorized): // 401
case errors.Is(err, kubuddy.ErrForbidden):    // 403
case errors.Is(err, kubuddy.ErrNotFound):     // 404
case errors.Is(err, kubuddy.ErrBadRequest):   // 400 / 422
case errors.Is(err, kubuddy.ErrRateLimited):  // 429
case errors.Is(err, kubuddy.ErrServer):       // 5xx
case errors.Is(err, kubuddy.ErrOperationFailed): // 200 + success=false
}
```

错误信息提取兼容：KuboardResponse 信封、RFC 7807 ProblemDetail（`detail` / `title`）、
变更计划 `{error, reason}`、JSON-RPC `error.message`、纯文本。`APIError.RawBody` 保留原始响应体
（排障用，可能含敏感信息，勿直接写日志）。

### 重试

默认只对 **GET / HEAD / OPTIONS** 重试 2 次（指数退避基数 200ms，上限 5s；覆盖网络错误、
429、500/502/503/504，支持 `Retry-After` 秒数）。**POST / PUT / PATCH / DELETE 永不自动重试**。
调整：`kubuddy.WithRetry(maxRetries, baseDelay)`（`baseDelay=0` 表示不等待）。

## 变更计划（REST）

```go
plans, err := cli.ListChangePlans(ctx, kubuddy.ChangePlanQuery{
    Status: kubuddy.ChangePlanStatusPending, PageNum: 1, PageSize: 20,
})
plan, err := cli.GetChangePlan(ctx, planID)                // 详情比列表多 approvalToken
op, err := cli.ApproveChangePlan(ctx, planID, stepIDs...)  // stepIDs 为空 = 全量审批
_, err = cli.RejectChangePlan(ctx, planID, "too risky")
_, err = cli.RollbackChangePlan(ctx, planID)
_, err = cli.DeleteChangePlan(ctx, planID)
```

- 变更计划端点**不走 KuboardResponse 信封**（列表 `{list,...}`、详情/审批 `{success:true,plan}`、
  失败 `{success:false,message}`、未认证 401 `{error,reason}`）——SDK 按端点正确解码。
- 审批 / 拒绝 / 回滚 / 删除在 REST 面需要**人类 JWT**（`WithToken`）；机器身份请走下面
  MCP 的变更计划工具流（`create_plan → append_step_to_plan → finalize_plan → 用户审批 → apply_plan`）。

## 审计事件与探针（19095 端口）

```go
page, err := cli.ListAuditEvents(ctx, kubuddy.AuditQuery{
    StartTime: "2026-12-01T00:00:00Z", EndTime: "2026-12-02T00:00:00Z",
    ClusterID: uid, Limit: 500,
})
err = cli.IterAuditEvents(ctx, q, func(ev kubuddy.AuditEvent) error {
    return sink.Upsert(ev.EventID, ev) // eventId 跨月唯一，按它幂等入库
})
h, err := cli.Health(ctx)  // GET /healthz（静态存活）
r, err := cli.Ready(ctx)   // GET /readyz；依赖不可用返回 *APIError(503)，RawBody 为 {status,checks}
m, err := cli.Metrics(ctx) // GET /metrics（Prometheus 文本）
```

`StartTime` 必填（RFC3339 / RFC3339Nano / `2006-01-02`）。翻页期间 `StartTime` / `EndTime` /
过滤条件必须保持不变，`IterAuditEvents` 只更新 `Cursor`，并对「游标不前进 / hasMore 但无游标」做保护。

## MCP 客户端（`mcp` 包）

```go
import "github.com/yi-nology/kubuddy-sdk/mcp"

mcpCli, err := mcp.NewClient(
    mcp.WithBaseURL("http://kubuddy.kuboard.svc:9090"),
    mcp.WithAccessKey(ak, sk),
    mcp.WithClientInfo("my-service", "1.2.3"), // 写入变更计划 client_name 与审计
    mcp.WithTimeout(2*time.Minute),            // 阻塞型工具（等待审批等）放大超时
)
tools, err := mcpCli.ListTools(ctx)
res, err := mcpCli.CallTool(ctx, "list_clusters", map[string]any{})
if err != nil {
    // 协议 / 传输错误：*mcp.RPCError（JSON-RPC error）或 *mcp.HTTPError（401/400/404）
    return err
}
if res.IsError {
    // 工具级错误（审批门拦截 / 未知工具等）：正文在 res.Text()
    return errors.New(res.Text())
}
fmt.Println(res.Text())
```

- 首次调用自动完成 `initialize`（JSON 响应 + `Mcp-Session-Id` 头）与 `notifications/initialized`；
  其余方法走 SSE 帧响应（`data:<json>`）。
- 会话在服务端进程内存储：服务重启 / 会话过期时返回 `404 Session not found`，客户端自动
  `ResetSession` 重建会话并重试一次；也可显式 `ResetSession()` / `SessionID()`。
- 鉴权只认 `<AK>.<SK>`（JWT 一律 401）。`tools/list` 是逐用户裁剪后的可见子集；全量 41 个工具
  的机器可读清单见 kubuddy-service 仓库 `docs/mcp-tools.json`。
- 写工具受审批门约束：`apply_plan` 需要用户审批后下发的 `approvalToken`。

## RPC 客户端（`rpc` 包，Kitex + NNS）

```go
import "github.com/yi-nology/kubuddy-sdk/rpc"

rpcCli, err := rpc.NewClient(
    rpc.WithNNS(nnsClient),
    rpc.WithAccessKey(ak, sk),
)
pageNum, pageSize := int64(1), int64(20)
resp, err := rpcCli.ListClusters(ctx, &rpc.ListClustersReq{
    PageNum: &pageNum, PageSize: &pageSize,
})
```

- 只读 5 方法：`ListClusters` / `GetCluster` / `ListK8sObjects` / `ListChangePlans` / `GetChangePlan`。
- 发现名 `kubuddy-rpc`（与 HTTP 服务名 `kubuddy-service` 分名注册），端口随实例元数据下发；
  `WithFallbackAddr("127.0.0.1:9091")` 仅本地 / port-forward / 联调。
- 视图对象带 `PayloadJson`（REST 原文），可字段消费或自行解全量。
- 生成的请求 / 响应类型以别名 re-export（`rpc.ListClustersReq` 等），无需直接引 internal 包。
- 业务错误走 Kitex 类型化 biz-status（eKit 桥），调用方可 `errors.As` 到 eKit BizError。

### RPC 契约同步

RPC 契约的单一真相源在 kubuddy-service 仓库：`idl/rpc/kubuddy.thrift`。本仓库内嵌生成产物
`rpc/internal/kubuddyrpc/`（与 `kubuddy-service v0.3.16` 契约一致，依赖版本也与该仓对齐：
kitex `v0.16.4`、oekit/kitex `v0.12.0`、oekit/nns `v0.14.2`）。

契约变更时的同步步骤：在 kubuddy-service 用 `kitex -module github.com/yi-nology/kubuddy-service
idl/rpc/kubuddy.thrift` 重生成后，把 `kitex_gen/kubuddyrpc` 拷到 `rpc/internal/kubuddyrpc`，
并将其中 import 前缀 `github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc` 替换为
`github.com/yi-nology/kubuddy-sdk/rpc/internal/kubuddyrpc`；新增/变更的请求响应类型在
`rpc/rpc.go` 补类型别名；若 `rpcx` 的客户端构造逻辑有变化一并同步。

## 任意路由（`Do` / `DoOps`）

未做类型封装的路由可直接调用（返回原始 `*kubuddy.Response`，非 2xx 仍返回 `*kubuddy.APIError`）：

```go
resp, err := cli.Do(ctx, http.MethodGet, "/api/k8s.kuboard.cn/v4/list-nodes", query, nil)
if err != nil {
    return err
}
var raw map[string]any
_ = json.Unmarshal(resp.Body, &raw)

var out kubuddy.Page[kubuddy.Cluster]
if err := kubuddy.DecodeEnvelope(resp.Body, &out); err != nil { // 信封 code != 200 -> *APIError
    return err
}
```

`body` 支持 `nil` / `[]byte` / `string` / `io.Reader` / 可 JSON 序列化的值（非上述类型按 JSON 发送并带
`Content-Type: application/json`）。路径段自行 `url.PathEscape`。

## 边界与注意事项

- 三个端口：9090（REST + MCP）、9091（Kitex RPC）、19095（审计 / 探针 / 指标）。
- 主端口路径集合是 819 例黄金对拍契约面，SDK 只消费不改动；新增能力只落 19095 或 SDK 侧。
- 信封遵循 Jackson `NON_NULL`（null 字段不出现）；SDK 结构体建模常用字段，未覆盖字段用 `Do` 取原文。
- 列表接口用 offset 分页且有唯一 tiebreaker；需要严格增量不重不漏时按 kubuddy-service README `10 的水位协议。
- `APIError.RawBody` 与变更计划 `beforeObj/afterObj` 可能含集群对象原文，注意脱敏后再落日志。

## 开发与测试

```bash
go vet ./...
go test ./... -count=1
golangci-lint run
```

测试全部基于 `httptest` 假服务端，断言请求方法 / 路径 / 查询参数 / 鉴权头 / 请求体与响应解析
（含 SSE 帧、会话重建、错误形态、只读重试）。CI 在每次 push / PR 跑 gofmt、vet、test、lint。

## 许可

MIT，见 [LICENSE](./LICENSE)。
