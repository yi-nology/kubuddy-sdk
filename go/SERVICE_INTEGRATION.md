# Go 服务接入 KuBuddy

从发布中心、运维平台或后台任务调用 KuBuddy 时，先确定需要读取的范围。新建客户端时传入进程已有的 `*nnsclient.ServiceClient`，按 `kubuddy-rpc` 发现 Kitex 服务。客户端在服务启动时构造一次，跨请求复用。停机时由创建 NNS 客户端的进程负责关闭它。

| 业务需要 | 入口 | 身份 |
| --- | --- | --- |
| 查询集群、缓存对象和自己的变更计划 | `rpc.NewReader` | 独立机器账号的 `AK.SK` |
| 只核对指定 Deployment 和所属 Pod | `rpc.NewDeploymentObserver` | 独立的观察凭据和固定授权范围 |
| 已有自己的凭据管理、采样和 Kubernetes 客户端 | `rpc.ObserveDeploymentSnapshot`、`rpc.AssessDeployments` | 同上，保留已有连接 |
| 使用原始 Thrift 或对接旧代码 | `rpc.NewServiceClient`、`rpc.WrapReader` | 按方法选用相应身份 |

```bash
go get github.com/yi-nology/kubuddy-sdk/go@v0.7.0
```

Go 1.26 起可用。下文省略标准库导入，SDK 的两个包为 `github.com/yi-nology/kubuddy-sdk/go` 和 `github.com/yi-nology/kubuddy-sdk/go/rpc`。完整适配代码见 [examples/integration/service.go](examples/integration/service.go)。

## 1. 通用只读查询

```go
reader, err := rpc.NewReader(nns, rpc.WithAccessKey(ak, sk))
if err != nil {
    return err
}
for c, err := range reader.IterClusters(ctx, rpc.ClusterQuery{HealthStatus: "ready", PageSize: 50}) {
    if err != nil {
        return err
    }
    handleCluster(c.Metadata.UID, c.Metadata.Name)
}
```

| 方法 | 查询参数 | 结果 |
| --- | --- | --- |
| `ListClusters`、`IterClusters` | `ClusterQuery` | `kubuddy.Cluster` |
| `GetCluster` | 集群 UID | `*kubuddy.Cluster` |
| `ListK8sObjects`、`IterK8sObjects` | `ObjectQuery` | `kubuddy.ClusterCacheItem`，`Data` 是对象 JSON |
| `ListChangePlans`、`IterChangePlans` | `PlanQuery` | `kubuddy.ChangePlan` |
| `GetChangePlan` | 计划 ID | `*kubuddy.ChangePlan` |

- `List` 方法返回 `*kubuddy.Page[T]`。默认第一页，集群和对象每页 10 项，计划每页 20 项。`Iter` 方法从指定页开始，提前 `break` 会停止后续请求。迭代器记住已读 ID，遇到重复、总量变化或截断会报错。偏移分页期间仍可能有并发增删，需要强一致时须从源系统获取一致性快照。
- 缓存查询示例为 `rpc.ObjectQuery{ClusterID: id, APIGroup: "apps", Resource: "deployments"}`。核心组传空字符串，资源用复数。`Deleted: true` 查已删除表。此接口没有命名空间授权参数。需要限制范围的发布中心应使用下文的观察凭据。
- 变更计划仅属于机器凭据对应的用户。`Reader` 校验 Thrift 常用字段与 JSON 载荷是否一致，并移除 `ApprovalToken`。计划参数、对象内容及原始错误仍可能包含敏感信息。只投影界面需要的字段。
- 密钥轮换时可以用 `rpc.WithAccessKeyProvider(func(context.Context) (string, error))` 代替静态身份。提供函数可以并发调用，每次返回完整的 `AK.SK`。读取失败或格式不符时 SDK 会拒绝本次调用，不复用旧密钥。服务进程应使用 `NewReader` 或 `NewServiceClient`，它们在 NNS 缺失时返回 `ErrMissingNNS`。旧 `NewClient` 在没有 NNS 时仍支持本地直连。

## 2. 为每个调用方配置观察授权

服务端需支持 `rollout.schema=1`。**所有副本升级到 v0.5.0 后再切换为数组策略**。每个授权包含一个集群、一个命名空间和最多 32 个目标。查看[服务端策略与挂载说明](https://github.com/yi-nology/kubuddy-service/blob/v0.5.3/docs/deployment-observer.md)。

离线工具只读取本机文件，输出至新的私有目录，不连接 Kubernetes。安装后确保 Go 的可执行文件目录位于 `PATH`。

```bash
go install github.com/yi-nology/kubuddy-sdk/go/cmd/kubuddy-observer@v0.7.0
```

用实际集群信息填写 `scope-a.json`，其中 `targets` 的键为 Deployment 名，值为容器名。

```json
{
  "clusterId": "cluster-1",
  "clusterName": "example",
  "apiServer": "https://cluster.example:6443",
  "namespace": "web",
  "targets": {"api": "app", "gateway": "nginx"},
  "resources": ["replicasets", "pods", "events", "services"]
}
```

`resources` 可省略，缺省只允许 Deployment 核对。需要资源树、历史修订、事件或服务入口时，登记 `replicasets`、`pods`、`events`、`services`（服务端 v0.5.3 起）；服务端只放行目标 Deployment 归属树内的对象，并按单页脱敏视图返回。Service 的选择器必须命中目标 Pod 且不能命中同命名空间的非目标 Pod，避免共享 Service 越界。未登记的资源和旧策略保持一致，一律 40301。

```bash
# 仅在全新环境中初始化。已有单条策略也用下一条命令追加。
kubuddy-observer issue -init -scope scope-a.json -ttl 720h -out first

# 为另一个服务追加授权，使用该服务自己的 scope-b.json。
kubuddy-observer issue -policy first/policy.json -scope scope-b.json -ttl 720h -out both
kubuddy-observer verify -policy both/policy.json -scope scope-a.json -client first/client.json
kubuddy-observer verify -policy both/policy.json -scope scope-b.json -client both/client.json
```

将最新 `policy.json` 单独挂载到 KuBuddy 服务端。第一项服务只挂载 `first/client.json`，第二项服务只挂载 `both/client.json`，容器内统一命名为 `/var/run/secrets/kubuddy-observer/client.json`。通过 Secret 目录只读挂载，避免 `subPath` 固定旧文件。**不要把整个输出目录作为同一份 Secret 分发。** 输出目录权限为 `0700`，文件为 `0600`。不要把凭据放进 Git、日志或前端资源。

```bash
# 先让新旧凭据并存，核对新条目
kubuddy-observer issue -policy both/policy.json -scope scope-a.json -ttl 720h -out overlap
kubuddy-observer verify -policy overlap/policy.json -scope scope-a.json -client overlap/client.json

# 先推送 overlap/policy.json，确认所有服务端副本已加载。再给 A 换成
# overlap/client.json。A 实际核对成功后，才从最新策略删掉旧凭据。
kubuddy-observer revoke -policy overlap/policy.json -client first/client.json -out retired
kubuddy-observer verify -policy retired/policy.json -scope scope-b.json -client both/client.json
```

最后将 `retired/policy.json` 交给服务端，确认旧凭据被拒绝。总数上限为 32 条，轮换期间预留一个空位。撤销最后一条授权时移除服务端策略。`verify` 核对本地文件、范围和到期时间，连通性与集群权限还需通过实际请求验证。多服务共用的策略应由单一流程按最新版本串行更新，避免并发覆盖。原先只会写一个授权对象的脚本需先改为合并策略。

## 3. 在发布中心核对部署

在进程启动时创建观察客户端。`ClusterID` 和 `ClusterName` 可留空，由文件提供。已知目标集群时建议显式固定两者。也可以用 `AllowCluster` 校验本地环境的集群白名单。

```go
observer, err := rpc.NewDeploymentObserver(nns, rpc.ObserverConfig{
    Scope: rpc.DeploymentScope{
        ClusterID: "cluster-1", ClusterName: "example", Namespace: "web",
        Targets: map[string]string{"api": "app", "gateway": "nginx"},
    },
    MaxInFlight: 2,
    RPCTimeout: 6 * time.Second,
})
if err != nil {
    return err
}
```

每次核对从同一份文件读取集群与令牌，最多发一个单页业务查询。拿到有效采样后，`Check` 才调用业务方提供的独立读取函数。该函数应使用调用方已有的本集群只读客户端。SDK 不需要 kubeconfig 或 client-go 依赖。

```go
ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
defer cancel()
report, err := observer.Check(ctx, func(ctx context.Context, scope rpc.DeploymentScope) ([]rpc.DeploymentState, error) {
    // readLocalList 由调用方实现，仅返回授权目标的 DeploymentList JSON。
    raw, err := readLocalList(ctx, scope)
    if err != nil {
        return nil, err
    }
    return rpc.DecodeDeploymentList(raw, scope)
}, rpc.AssessmentPolicy{
    // approved 是发布中心已批准的完整镜像引用，必须包含 @sha256:...。
    AllowImage: func(name, image string) bool { return approved[name] == image },
})
if err != nil {
    return err
}
renderDiagnostics(report)
```

- `DecodeDeploymentList` 拒绝 `metadata.continue` 非空的分页片段、重复对象和越界目标。已有类型化客户端时也可逐个调用 `DecodeDeployment`，或直接投影为 `DeploymentState`。只有成功读完后缺少的目标才能标记为未知。读取失败须返回错误。
- 控制台仅需采样时可调用 `Snapshot`，缺失的目标见 `Missing`。已有采样和独立读取的服务可以直接调用 `AssessDeployments(scope, snapshot, live, now, policy)`。已有 `ObserveDeployments` 调用保持全量要求。
- 默认允许 2 个并发核对，包含独立读取阶段。RPC 默认超时 6 秒，整次核对的截止时间由调用方传入。不要在同一请求里回退到 HTTP、直连或权限更高的机器凭据。

### 读取观察凭据的资源树

服务端 `v0.5.3` 起，运维策略可在 `scope.resources` 登记 `replicasets`、`pods`、`events`、`services`。仍使用同一个 `DeploymentObserver` 调用类型化方法，SDK 会把结果解码并核对 `clusterId`、`clusterName`、UID、本地目标归属和分页窗口。

```go
sets, err := observer.ListReplicaSets(ctx, rpc.ObserverResourceQuery{PageSize: 100})
pods, err := observer.ListPods(ctx, rpc.ObserverResourceQuery{PageSize: 100})
events, err := observer.ListEvents(ctx, rpc.ObserverResourceQuery{Name: "api-1-abc"})
services, err := observer.ListServices(ctx, rpc.ObserverResourceQuery{})
```

`ObserverResourceQuery` 的 `Name` 是精确过滤，Event 按 `involvedObject.name` 匹配。`PageNum` 缺省为 1，`PageSize` 缺省为 100，上限 1000，返回的 `Total` 是过滤后的总数。`ListK8sObjects` 面向机器账号的缓存对象；观察凭据返回的是脱敏资源树载荷，请使用上述方法，避免把它当 `ClusterCacheItem` 解码。

| `State` | 典型 `Reason` | 建议处理 |
| --- | --- | --- |
| `matched` | `consistent` | Deployment 标识、代次、版本、副本、镜像与所属 Pod 均通过检查 |
| `unknown` | `cache_missing`、`live_missing`、`container_missing_or_ambiguous` | 显示缺失或不确定的目标，检查采集与容器映射 |
| `stale` | `sample_time` | 检查时钟、同步任务和采样时间 |
| `pending` | `resource_version`、`deployment_not_ready`、`pods_not_ready` | 等待滚动更新结束或重新同步 |
| `drift` | `uid_changed`、`image_policy`、`template_changed`、`runtime_image` | 检查对象重建、仓库策略与实际镜像摘要 |

默认同步上限 90 秒，Pod 采样上限 15 秒，允许 3 秒时钟偏差。时间按整秒计算。镜像必须固定 SHA-256 摘要，且运行时报告的摘要必须匹配。多架构镜像的索引摘要和实际平台清单摘要可能不同，默认保守返回 `drift`。已有可信发布清单时可传 `PlatformDigests: map[string][]string{indexDigest: {amd64Digest, arm64Digest}}`。只有当前模板固定的索引下明确列出的平台摘要会通过。该映射应由调用方从已验证的发布清单提供，不能用正在核对的 Pod 反推。未提供 `AllowImage` 时只检查一致性，不判断仓库是否获批。**核对结果仅用于诊断，不能替代发布审批、签名校验或回滚决策。**

## 4. 处理故障和升级

| 条件 | 对接方式 |
| --- | --- |
| `40001`、`40101`、`40301`、`40401`、`50001` | 依次对应 `kubuddy.ErrBadRequest`、`ErrUnauthorized`、`ErrForbidden`、`ErrNotFound`、`ErrServer` |
| `rpc.ErrInvalidCredential` | 检查客户端文件、集群固定值、令牌格式和挂载权限 |
| `rpc.ErrInvalidObservation`、`rpc.ErrInvalidResponse` | 丢弃本次采样或查询结果，检查版本、范围和分页 |
| `kubuddy.ErrRateLimited` | 限制同时进行的核对，合并重复刷新 |
| `context.Canceled`、`context.DeadlineExceeded` | 停止本次处理，尊重上游超时预算 |

`Reader` 和 `DeploymentObserver` 可以直接用 `errors.Is` 分类。原始 Kitex 客户端可先用 `rpc.Classify(err)`，用 `rpc.Code(err)` 提取业务码。`errors.As` 可继续获取底层错误。向前端返回固定文案，避免透出底层错误、载荷或文件。

从 `go/v0.3.0` 迁移时可先保留已有 API，再替换凭据缓存与核对逻辑。Go 模块依赖下限保持不变。新版加强了组合凭据、对象标识与分页校验。REST 与 MCP 不再跟随跨源跳转或重放写请求。MCP 遇到会话失效时仅自动重试 `ping` 和 `tools/list`，`tools/call` 返回 `mcp.ErrSessionNotFound`，由业务方确认操作状态后再决定是否重试。
