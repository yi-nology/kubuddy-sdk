# 契约规格（`spec/`）

本目录是 **语言无关的对接契约**，是各语言 SDK（Go / Python / Java / Rust）的共享真相源。
契约的最终来源是 `kubuddy-service` 仓库；本目录是随 SDK 发布的快照与规范化产物。

| 路径 | 内容 | 来源 / 生成方式 |
| --- | --- | --- |
| `conventions.md` | 跨语言行为约定（鉴权 / 信封 / 错误 / 重试 / 分页 / MCP / RPC / 审计 / 版本） | 人工维护 |
| `rest/routes.json` | 184 条 REST 路由目录（方法 / 路径 / Hertz 注册路径 / 参数位置与线名 / 返回类型）+ 41 个 MCP 工具名 | 以 `router/routes.golden.txt` 为准，按 `analysis/api-map.json` 的 `ann`/`wire` 投影参数 |
| `openapi/kubuddy-sdk.openapi.yaml` | OpenAPI 3.0.3：SDK 已类型化覆盖的 REST + 19095 运维面 | 人工维护（随 SDK 覆盖面扩展） |
| `mcp/tools.json` | MCP 全量工具清单（`tools[]` + `inputSchema` + `kubuddy.visibility.*` 标注） | 复制自 `kubuddy-service/docs/mcp-tools.json` |
| `rpc/kubuddy.thrift` | Kitex RPC 契约（5 个只读方法） | 复制自 `kubuddy-service/idl/rpc/kubuddy.thrift` |
| `fixtures/` | 跨语言一致性测试向量（信封 / 错误 / 变更计划 / 审计 / 健康 / MCP SSE 帧） | 人工维护（与 `go/` 测试联动） |

## 同步上游契约

```bash
# 需要先有 kubuddy-service 检出（默认取本仓同级的 ../kubuddy-service）
python3 tools/sync-spec.py --service ../kubuddy-service

# 只校验是否漂移（不改文件）
python3 tools/sync-spec.py --service ../kubuddy-service --check
```

同步范围：`spec/rpc/kubuddy.thrift`、`spec/mcp/tools.json`、`spec/rest/routes.json` 以及
`go/rpc/internal/kubuddyrpc/**`（Kitex 生成代码，import 前缀自动改写为本仓模块路径）。

## 内部一致性校验

```bash
python3 tools/check-spec.py
```

校验 JSON、路由唯一性、OIDC 登出入口、MCP 工具集合、跨语言测试向量、`routes.json` 参数投影
（path 占位符必须有 in=path 参数、无容器注入伪参数、无 RequestBody 误标为 query）、OpenAPI 全部
`$ref` 与端点族错误响应声明，以及相关最小 fixture 断言。

```bash
python3 tools/test_sync_spec.py   # sync-spec.py 参数投影单测（login/Helm/OIDC/k8s-proxy 等）
```

CI 还会与 v0.5.0 的已注册路由、工具和 Kitex 生成代码逐项比对。
