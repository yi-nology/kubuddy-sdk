# 跨语言测试向量（fixtures）

这些文件是各语言 SDK 的一致性测试素材；Go SDK 已通过 `go/kubuddy_test.go` 与
`go/kubuddy_extra_test.go`（`TestSpecFixtures`）以及 `go/mcp/mcp_extra_test.go`（`TestSpecFixtureSSE`）
读取并断言。

| 文件 | 用途 |
| --- | --- |
| `envelope_success.json` | KuboardResponse 成功信封（`code=200`） |
| `envelope_error_forbidden.json` | 403 错误信封（`message/exception/code/data.required`） |
| `cluster_list_page.json` | 集群列表页（`metadata.resourceVersion` 为数字） |
| `problem_detail_not_found.json` | RFC 7807 ProblemDetail（404，`detail` 文案） |
| `change_plan_list.json` | 变更计划列表原始响应（无信封 Page 壳） |
| `change_plan_detail.json` | 变更计划详情 `{success:true,plan}`（含 `approvalToken`） |
| `change_plan_operation_error.json` | 变更计划业务失败 `{success:false,message}` |
| `change_plan_error_unauthorized.json` | 变更计划 401 无信封错误 `{error:"unauthorized",reason}` |
| `change_plan_error_forbidden.json` | 变更计划 403 无信封错误 `{error:"forbidden",reason,planId}` |
| `login_mfa_required_error.json` | 登录 MFA 挑战 400 信封（`data.mfaRequired=true`） |
| `login_bad_credentials_error.json` | 登录凭据错误 401 信封 |
| `cluster_not_found_envelope.json` | 集群不存在 404 信封（非 ProblemDetail） |
| `audit_events_page.json` | 19095 审计事件游标页（`items/nextCursor/hasMore`） |
| `deployment-observation.json` | 受限观察返回的 Deployment 投影和 Pod 采样，与 Go RPC 测试使用同一份数据 |
| `healthz.json` | 存活探针 |
| `readyz_not_ready.json` | 就绪探针 503 报告 |
| `mcp_sse_tools_list.sse` | MCP `tools/list` 单帧 SSE 响应（`data:` 行） |

约定：断言时对固定字段做精确比较；错误分类按 `spec/conventions.md` 第 4 节映射。
