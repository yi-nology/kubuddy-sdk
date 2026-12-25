# KuBuddy SDK

其他服务对接 **kubuddy-service**（Kubernetes 多集群管控平台）的多语言 SDK 单体仓库：
语言无关契约集中在 `spec/`，各语言实现放在独立目录、独立版本演进。

**服务间接入**请从 [Go 接入指南](go/SERVICE_INTEGRATION.md) 开始。普通服务使用 `rpc.NewReader` 查询集群、缓存对象和变更计划。发布中心使用 `rpc.NewDeploymentObserver` 在授权范围内核对 Deployment 和 Pod。两者复用调用方的 NNS 客户端。

## 语言矩阵

| 语言 | 目录 | 模块 / 包 | 当前版本 | 状态 |
| --- | --- | --- | --- | --- |
| Go | [`go/`](go/README.md) | `github.com/yi-nology/kubuddy-sdk/go` | `go/v0.7.0` | ✅ 可用：REST + MCP + RPC + 19095 运维面，支持受限的 Deployment 和 Pod 核对 |
| Python | [`python/`](python/README.md) | `kubuddy-sdk`（规划） | — | 📋 规划中（目录与选型已定） |
| Java | [`java/`](java/README.md) | `cn.kubuddy:kubuddy-sdk`（规划） | — | 📋 规划中 |
| Rust | [`rust/`](rust/README.md) | `kubuddy-sdk`（规划） | — | 📋 规划中 |

各语言 SDK 必须通过 `spec/fixtures/` 的共享测试向量，并遵守 `spec/conventions.md` 的行为约定
（鉴权、信封、错误分类、只读重试、MCP 会话、审计游标等）。

## 仓库结构

```
kubuddy-sdk/
├── spec/                       语言无关契约（单一真相源快照）
│   ├── conventions.md          跨语言行为约定
│   ├── rest/routes.json        184 条 REST 路由目录 + 41 个 MCP 工具名
│   ├── openapi/                kubuddy-sdk.openapi.yaml（SDK 已类型化覆盖面）
│   ├── mcp/tools.json          MCP 全量工具清单（tools[] + inputSchema）
│   ├── rpc/kubuddy.thrift      Kitex RPC 契约（5 个只读方法）
│   └── fixtures/               跨语言一致性测试向量
├── go/                         Go SDK（module github.com/yi-nology/kubuddy-sdk/go）
│   ├── go.mod / go.sum
│   ├── *.go                    根包 kubuddy：REST + 19095 运维面
│   ├── mcp/                    MCP 客户端（JSON-RPC 2.0 + SSE）
│   ├── rpc/                    Kitex RPC 客户端（rpc/internal/kubuddyrpc 为生成代码）
│   ├── cmd/kubuddy-observer/   离线生成、核对和撤销授权
│   ├── examples/integration/   可编译的服务端适配示例
│   ├── SERVICE_INTEGRATION.md  凭据轮换、类型化查询与部署核对
│   ├── README.md               Go SDK 详细文档
│   └── .golangci.yml
├── python/                     Python SDK（规划中，见目录内 README）
├── java/                       Java SDK（规划中）
├── rust/                       Rust SDK（规划中）
├── tools/
│   ├── sync-spec.py            从 kubuddy-service 同步契约 / 生成代码
│   └── check-spec.py           校验 spec 内部一致性（CI 运行）
├── .github/workflows/ci.yml    CI：go job（gofmt/vet/test/lint）+ spec job
└── LICENSE                     MIT
```

## Go SDK 快速开始

```bash
go get github.com/yi-nology/kubuddy-sdk/go@v0.7.0
```

复用服务进程已有的 `*nnsclient.ServiceClient`，传入独立机器凭据。以下片段使用 `github.com/yi-nology/kubuddy-sdk/go/rpc`。

```go
reader, err := rpc.NewReader(nns, rpc.WithAccessKey(ak, sk))
if err != nil {
    return err
}
page, err := reader.ListClusters(ctx, rpc.ClusterQuery{HealthStatus: "ready"})
if err != nil {
    return err
}
for _, cluster := range page.List {
    handleCluster(cluster.Metadata.UID, cluster.Metadata.Name)
}
```

查看[可编译示例](go/examples/integration/service.go)和[凭据轮换步骤](go/SERVICE_INTEGRATION.md)。

三个对接面：REST（主端口 9090，机器 `<AK>.<SK>` 只读 / 人类 JWT）、MCP（`POST /mcp`，
JSON-RPC 2.0 + SSE）、Kitex RPC（9091，NNS `kubuddy-rpc`，只读 5 方法）；另有 19095
运维查询面（审计游标翻页 / 探针 / 指标）。细节见 [`go/README.md`](go/README.md)。

## 契约同步与校验

```bash
# 从 kubuddy-service 同步 thrift / MCP 清单 / 路由目录 / Kitex 生成代码（默认同级 ../kubuddy-service）
python3 tools/sync-spec.py --service ../kubuddy-service

# 校验 spec 内部一致性（CI 的 spec job 会跑）
python3 tools/check-spec.py
```

契约的最终来源是 `kubuddy-service`：`idl/rpc/kubuddy.thrift`、`docs/mcp-tools.json`、
`analysis/api-map.json`、`kitex_gen/kubuddyrpc`。本仓 `spec/` 是随 SDK 发布的规范化快照。

## 版本与发版

- 各语言独立 semver，tag 使用语言前缀：`go/vX.Y.Z`、`python/vX.Y.Z`、`java/vX.Y.Z`、`rust/vX.Y.Z`。
- Go 模块位于子目录 `go/`、模块路径 `github.com/yi-nology/kubuddy-sdk/go` ⇒ 按 Go modules 规则
  使用 `go/vX.Y.Z` tag；消费方写法：`go get github.com/yi-nology/kubuddy-sdk/go@vX.Y.Z`。
- 破坏性变更前升对应语言的 minor（0.x 阶段）或 major，并在该语言 README / Release Notes 写迁移说明。
- `v0.1.0`（根模块 `github.com/yi-nology/kubuddy-sdk`）是拆分多语言布局前的初始版本，已被
  `go/v0.3.0`（`github.com/yi-nology/kubuddy-sdk/go`）取代。

## 许可

MIT，见 [LICENSE](./LICENSE)。
