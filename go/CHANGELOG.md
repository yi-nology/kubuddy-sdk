# Go SDK 更新记录

## go/v0.8.0

适用于 KuBuddy Server v0.5.3。

- 观察凭据：`rpc.DeploymentObserver` 新增 `ListReplicaSets`、`ListPods`、`ListEvents`、`ListServices`，按页返回带身份、归属与分页校验的脱敏资源树视图。
- 默认 User-Agent 与 MCP `clientInfo` 版本更新为 `0.8.0`。

## go/v0.7.0

适用于 KuBuddy Server v0.5.3。

- 观察凭据：`scope` 文件与离线工具支持 `resources`，可登记 `replicasets`、`pods`、`events`、`services`（服务端 v0.5.3 起）。服务端按 ownerReference / involvedObject 与 Pod 选择器归属收敛到目标 Deployment，并按单页脱敏视图返回。
- 默认 User-Agent 与 MCP `clientInfo` 版本更新为 `0.7.0`。

## go/v0.6.0

- `rpc`：新增 `ListDeployments` 按集群列出 Deployment。

## go/v0.5.1

- 登录契约：修正 400/401/500 状态说明；`APIError` 增加 `Data` 保留错误信封 data；MFA 校验码必填返回
  `*MFARequiredError`（`errors.Is(err, ErrMFARequired)`，仍可 errors.As 回 `*APIError`）；
  `LoginResult.MFARequired` 标记 Deprecated（服务端成功响应从不设置）。
- `Client.Do`：仅 JSON 序列化 body 自动带 `Content-Type: application/json`；`[]byte`/`string`/`io.Reader`
  原始 body 不再强制 JSON 头；`WithHeader("Content-Type", ...)` 改为覆盖语义（最后设置生效，不再追加重复头）。
- MCP：`CallTool`/`CallToolJSON` 同时识别 `isError=true` 与服务端 `isError=false` + 正文
  `{"success":false,...}` 两种工具级失败并返回 `*ToolError`（原始 `*CallToolResult` 仍可读取）。
- 契约：`sync-spec.py` 按 api-map 的 `ann`/`wire` 投影参数位置与线名并输出 `registeredPath`，
  重生成 `spec/rest/routes.json`；`check-spec.py` 校验参数投影、OpenAPI 错误响应引用与 fixture；
  新增 `tools/test_sync_spec.py` 投影单测。
- 文档：OpenAPI 补变更计划无信封错误（`ChangePlanError`）、集群 404 信封、登录 400/401；
  明确列表过滤参数契约与 v0.5.0 服务端未落实范围（issue #5）。

## go/v0.5.0

适用于 KuBuddy Server v0.5.0。Go 最低版本为 1.26，保留 v0.3.0 的模块路径和依赖下限。

```bash
go get github.com/yi-nology/kubuddy-sdk/go@v0.5.0
go install github.com/yi-nology/kubuddy-sdk/go/cmd/kubuddy-observer@v0.5.0
```

### 服务间读取

- 新增 `rpc.NewReader` 和 `rpc.WrapReader`，覆盖五个只读查询和三个分页迭代器。返回类型与 REST 共用，自动核对身份和分页，省去手动解析 `PayloadJson`。计划详情省略审批令牌。
- `rpc.NewServiceClient` 强制使用 NNS。`WithAccessKeyProvider` 支持每次调用读取新凭据。`rpc.Classify` 和 `rpc.Code` 支持按错误类别与业务码处理。
- `rpc.NewDeploymentObserver` 支持独立的观察凭据、目录挂载轮换、集群白名单和并发上限。`Check` 或 `AssessDeployments` 能区分匹配、缺失、过期、滚动中和漂移。支持业务自有仓库规则和可信多架构摘要映射。
- `kubuddy-observer` 在本机追加、核对或撤销独立授权，保留其余服务的授权和原输入文件。全体服务端副本升级至 v0.5.0 后再使用数组策略。

### 升级时注意

- `NewClient`、原始 Kitex 方法、`ObserveDeployments` 和 `ObserveDeploymentSnapshot` 保留。无效组合凭据、删除标记、错误对象标识与重复数据会被拒绝。观察凭据与通用机器凭据应分开配置。
- 默认 User-Agent 更新为 `kubuddy-sdk-go/0.5.0`。登录、探针和指标移除认证头。REST 和 MCP 不跟随跨源跳转，写请求不自动重放。审计遍历检测循环游标。
- MCP 并发调用共享会话初始化，等待方可取消。响应 ID 错误或重复会报错。会话失效时只对 `ping` 和 `tools/list` 自动恢复一次，工具调用不会自动重放。
- 契约目录与服务端 184 条路由、41 个 MCP 工具和五个 RPC 方法对齐。OIDC 登出使用认证路由。

[服务接入与迁移指南](https://github.com/yi-nology/kubuddy-sdk/blob/go/v0.5.0/go/SERVICE_INTEGRATION.md) · [Go 适配示例](https://github.com/yi-nology/kubuddy-sdk/blob/go/v0.5.0/go/examples/integration/service.go) · [服务端发布](https://github.com/yi-nology/kubuddy-service/releases/tag/v0.5.0)
