# KuBuddy SDK 跨语言契约约定

本文件是 Go / Python / Java / Rust SDK 共同遵守的行为契约。任何语言实现都必须满足
`spec/fixtures/` 中的测试向量，并保持错误分类、重试语义、鉴权方式一致。

## 1. 端口与端点

| 面 | 地址 | 说明 |
| --- | --- | --- |
| REST 主端口 | `:9090`，`/api/**`、`/k8s-api/**` | 184 条路由（目录见 `rest/routes.json`） |
| MCP | `:9090 POST /mcp` | JSON-RPC 2.0 over Streamable HTTP（SSE） |
| Kitex RPC | `:9091`（NNS 名 `kubuddy-rpc`） | 只读 5 方法（`rpc/kubuddy.thrift`） |
| 运维查询端口 | `:19095`，`/audit/events` `/healthz` `/readyz` `/metrics` | 不在主端口对拍契约面内 |

## 2. 身份与鉴权

- **机器凭据** `<AK>.<SK>`（恰好一个 `.` 分隔两段；AK/SK 内不得含 `.` 或空白）：
  - REST：`Authorization: Bearer <AK>.<SK>`。服务端默认关闭（`AUTH_ACCEPT_ACCESS_KEY=1` 才开启），
    且**只放行 GET/HEAD** 与 `/api/**`（登录域除外）、`/k8s-api/**`；身份仍受 RBAC 约束。
  - MCP：`Authorization: Bearer <AK>.<SK>`（只认它，JWT 一律 401）。
  - RPC：RPC metadata persistent value `x-kubuddy-access-key: <AK>.<SK>`。
  - 19095 审计查询：`Bearer JWT` 或 `Bearer <AK>.<SK>`（同一开关）+ 审计读权限。
- **人类 JWT**：`Authorization: Bearer <JWT>`；REST 写操作（含变更计划审批/拒绝/回滚/删除）必须人类 JWT。
- **登录端点** `POST /api/login.kuboard.cn/v4/login`（匿名）：
  - body `{"username","password","userSource","totpCode"?}`，其中 `password` 必须 **Base64(明文口令)**；
  - `userSource` 缺省 `"dao"`；成功 `data` 含 `accessToken` / `tokenId` / `mfaRecoveryCodesRemaining`
    及可选的 `mfaBindRequired` / `mfaVerified`（`mfaRequired` 仅历史兼容字段，服务端成功响应从不设置）；
  - 参数缺失 / 密码非 Base64 / `userSource` 非法 / MFA 校验码无效：**HTTP 400** 错误信封；
    MFA 校验码必填：**HTTP 400** 错误信封且 `data.mfaRequired=true`；
  - 用户名或密码错误 / 账号锁定、过期、禁用：**HTTP 401** 错误信封（开启详细失败提示时
    `data.accessState` 为 `locked` / `expired` / `disabled` / `passwordExpired`）；
  - 请求体为空或非法 JSON、查询用户失败、签发令牌失败：**HTTP 500** 错误信封；
  - 调用登录时不得携带已配置的机器凭据（避免透出 AK.SK）。
- 任意语言 SDK 必须支持「AK.SK」与「JWT」两种凭据，且二者互斥；匿名请求不得发 `Authorization`。

## 3. 响应形态

### 3.1 KuboardResponse 信封（大多数 REST 路由）

```json
{"code": 200, "data": T, "timestamp": "2026-12-20T10:00:00.000+08:00"}
{"message": "错误文案", "exception": "可选异常名", "code": 403, "data": {...}?, "timestamp": "..."}
```

- 成功 `code = 200`；失败时 HTTP 状态码与 `code` 一致（等价）。
- 字段遵循 Jackson `NON_NULL` 语义：值为 `null` 的字段**不出现**（空串 / `false` / `0` 仍出现）。
  Go 用指针 + `omitempty` 表达可空；Python/Java/Rust 需区分「缺席」与「null/默认值」。
- `warnings` 字段只在显式设置的端点出现（如 `authority-option`），类型为字符串数组。
- 字段顺序属对拍契约（Go 服务端保序），SDK 解析不应依赖顺序，但序列化请求体时应保持字段名一致。

### 3.2 无信封端点（例外，必须按端点特殊处理）

- **变更计划** `/api/mcp.kuboard.cn/v4/change-plans**`：
  - 列表：`{"list":[...],"pageNum":1,"pageSize":20,"total":N}`（即 Page 壳，无 `code/data`）；
  - 详情 `GET /{planId}`：成功 `{"success":true,"plan":{...}}`；失败 HTTP 200 `{"success":false,"message":"plan not found: ..."}`；
  - 审批 `POST /{planId}/approve` body `{"stepIds":[...]}`（缺省/空 = 全量审批）→
    `{"success":true,"planId","approvalToken","status","plan"}`；
  - 拒绝 `POST /{planId}/reject` body `{"reason":"必填"}` → `{"success":true,"planId","status":"REJECTED"}`；
  - 回滚 `POST /{planId}/rollback` → `{"success":true,"planId","status","plan"}`；
  - 删除 `DELETE /{planId}` → `{"success":true,"planId","status":"DELETED"}`；
  - 未认证 401 / 越权 403：`{"error":"unauthorized","reason":"..."}` /
    `{"error":"forbidden","reason":"...","planId":"..."}`（六个变更计划端点同款，均无信封）。
- **19095 运维面**：`/audit/events` 返回 `{items,nextCursor,hasMore,startTime,endTime}` 原始 JSON；
  `/healthz` `{"status":"ok"}`；`/readyz` `{"status":"ready"|"not_ready","checks":{"database":..,"redis":..}}`（503 表未就绪）；
  `/metrics` 为 Prometheus 文本。

## 4. 错误模型

所有语言 SDK 都要提供「可分类错误」：

| 类别 | 触发 | Go 哨兵 |
| --- | --- | --- |
| BadRequest | HTTP 400 / 422 | `ErrBadRequest` |
| Unauthorized | HTTP 401 | `ErrUnauthorized` |
| Forbidden | HTTP 403 | `ErrForbidden` |
| NotFound | HTTP 404 | `ErrNotFound` |
| RateLimited | HTTP 429 | `ErrRateLimited` |
| Server | HTTP 5xx | `ErrServer` |
| OperationFailed | HTTP 200 且 `success=false` | `ErrOperationFailed` |
| ResponseTooLarge | 响应体超过读取上限 | `ErrResponseTooLarge` |

错误信息提取优先级（与服务端契约对齐）：
`message` → `detail` → `title` → `localizedMessage` → `error`（字符串；附 `reason`）
→ `error.message`（JSON-RPC 对象，附 `data`）→ 原始响应体截断（按 rune 截断到 512 字符并加 `…`）。
原始响应体保留供排障（可能含敏感信息，禁止直接写日志）。
错误信封的 `data` 必须保留（Go：`APIError.Data`），如登录 MFA 挑战的 `{"mfaRequired":true}`
与 401 的 `data.accessState`。Go SDK 对 MFA 挑战另返回 `*MFARequiredError`
（`errors.Is(err, ErrMFARequired)` 成立，且可 `errors.As` 回 `*APIError`）。

## 5. 重试、超时与响应体上限

- 默认单请求超时 30s（可配）；MCP 默认 60s（阻塞型工具需显式放大）。
- 自动重试**只对幂等方法**（GET / HEAD / OPTIONS）：默认最多额外重试 2 次，指数退避基数 200ms、
  上限 5s、单边向上抖动 20%（`[d, 1.2d]`）。可重试条件：网络错误、429、500/502/503/504。
  写请求（POST/PUT/PATCH/DELETE）**永不自动重试**。
- `Retry-After`：支持秒数与 HTTP-date；超过 5 分钟的建议不直接采信（除非小于本地退避值）。
- 响应体读取上限默认 64 MiB；超限必须 fail-closed 报 `ResponseTooLarge`，不得把半截报文交给解码层。
- 请求可携带 `Kb-Request-Id`；服务端原样回显，错误对象应带上 `requestId` 便于排障。

## 6. 分页与增量

- 列表通用参数 `pageNum` / `pageSize`（服务端默认 1/10 或接口自身默认；`pageSize ≤ 100`）。
- Page 壳：`{"list":[...],"pageNum","pageSize","total"}`。
- 所有列表排序追加主键 `id` 作为唯一 tiebreaker；offset 翻页在并发写入下仍可能重复/遗漏。
- 需要严格增量的消费方按服务端 README `10 的「水位 `(create_time, id)` 遇到水位行即停」协议自行实现。
- 自动翻页工具（如 Go `CollectPages`）以 `total` 与短页判定终止；必须处理服务端 clamp `pageSize` 的情况。
- **列表过滤参数（契约声明，SDK 必须编码到 query 发送）**：
  - `GET /api/mcp.kuboard.cn/v4/change-plans`：`status/planId/clientName/taskId/clusterId/namespace/dangerLevel/keyword/expiresWithinMinutes/sortBy/sortOrder`；
  - `GET /api/cluster.kuboard.cn/v4/cluster-cache`：`labelSelector/taintSelector/nodeStatus`；
  - `GET /api/cluster.kuboard.cn/v4/cluster`：`startTime/endTime`。
  v0.5.0 服务端尚未把这些条件下传查询核（有效过滤仅部分字段），修复跟踪见 issue #5；
  在服务端补齐前调用方不得假定过滤已生效。

## 7. 审计事件游标（19095 `/audit/events`）

- 参数：`startTime`（必填，RFC3339 / RFC3339Nano / `yyyy-MM-dd`）、`endTime`、`limit`（1-1000，默认 100）、
  `cursor`（不透明串，原样回传）、过滤项 `userId clientKind clientName accessKeyId clusterId namespace verb`。
- 响应：`{items:[AuditEvent...],nextCursor,hasMore,startTime,endTime}`。
- 翻页期间 `startTime/endTime` 与过滤条件必须保持不变（只更新 `cursor`）；否则 400。
- `eventId` 跨月唯一，作为消费方幂等键；`hasMore=true` 但 `nextCursor` 为空属协议违例，迭代器必须报错；
  重复游标（包括 A → B → A）应立即报错。

## 8. MCP 协议（`POST /mcp`）

- JSON-RPC 2.0；请求头：`Content-Type: application/json`、`Accept: application/json, text/event-stream`、
  `Authorization: Bearer <AK>.<SK>`、除 `initialize` 外必须带 `Mcp-Session-Id`。
- `initialize` 响应为 `application/json` 且响应头带 `Mcp-Session-Id`；随后发送无 `id` 的
  `notifications/initialized`（202）。其余请求响应为单帧 SSE：`id:<session>\nevent:message\ndata:<json>\n\n`。
- `tools/list` 是逐用户裁剪后的可见子集（白名单 → RBAC → capability → 审批门）；全量清单见 `mcp/tools.json`。
- `tools/call` 结果：`{"content":[{"type":"text","text":"..."}],"isError":false}`。
  **工具级失败**有两种线上形态（都不是协议错误）：
  1. `isError=true`（如变更计划工具错误）；
  2. `isError=false` 但正文 JSON 文本为 `{"success":false,...}`（服务端通用工具错误、审批门拦截、能力门隐藏）。
  各语言 SDK 必须把两者都判定为工具级错误（Go：`CallTool` 返回非 nil `*CallToolResult` 与
  `*mcp.ToolError`；`CallToolJSON` 返回 `*mcp.ToolError`）。未知工具返回 JSON-RPC error
  `-32602`，不是 `success:false` 信封。
- 404 `Session not found: <id>` 只能清除本次请求所用的会话。`ping` 和 `tools/list` 可重建后重试一次，`tools/call` 需要由调用方决定是否重试。
- 响应使用 JSON-RPC 2.0，`id` 必须与请求相符，`result` 和 `error` 仅有一个有效。不要把其他请求的 SSE 帧用作本次结果。
- 解析 SSE 时注意：服务端把整帧 JSON 写在**单个 `data:` 行**，大对象可超过 1 MiB，不要用有 1 MiB 行上限的解析器。

## 9. RPC 面（Kitex，`rpc/kubuddy.thrift`）

- 只读 5 方法：`ListClusters` / `GetCluster` / `ListK8sObjects` / `ListChangePlans` / `GetChangePlan`。
- 发现名 `kubuddy-rpc`（与 HTTP 名 `kubuddy-service` 分名注册）；直连兜底 `127.0.0.1:9091` 仅本地/联调。
- 视图对象带 `payloadJson`（REST 原文），可按字段消费或解全量。
- 类型化业务错误码：40101 未认证、40301 越权、40401 不存在、40001 参数非法、50001 内部错误。

### 9.1 限定范围的部署核对

- 观察身份使用独立的 `obs-` 令牌。服务端策略决定集群、命名空间和目标，客户端在请求和响应两端复核。文件格式和轮换顺序见[服务端说明](https://github.com/yi-nology/kubuddy-service/blob/v0.5.0/docs/deployment-observer.md)。
- `ListK8sObjects` 只传 `clusterId`、`apiGroup=apps`、`resource=deployments`、`pageNum=1`、`pageSize=32`。不得通过更宽泛的查询或其他凭据重试。响应形态见[测试向量](fixtures/deployment-observation.json)。
- 验证页头、总数、身份、UID、对象唯一性、`rollout.schema=1` 及同批次时间。缺失目标记录为 `unknown`，非法页或越界数据导致整批失败。
- 独立读取发生在采样之后。同步年龄默认最多 90 秒，采样年龄最多 15 秒，时钟偏差最多 3 秒。状态和原因见[对接指南](../go/SERVICE_INTEGRATION.md)。不得仅凭采样结果批准写操作。

## 10. 跨语言一致性要求

1. 每语言 SDK 必须能跑 `spec/fixtures/` 的测试向量（解析成功/失败与字段断言）。
2. 错误分类、重试条件、幂等边界、鉴权互斥、`NON_NULL` 解析语义必须与 `conventions.md` 一致；
   命名可按语言惯例，但公开 API 文档必须映射到这里的类别。
3. 禁止在非幂等请求上自动重试；禁止把截断的响应体交给解码器；禁止吞掉 `Kb-Request-Id`。
4. 新增/变更公共能力时，先更新 `spec/`（或同步上游），再更新各语言 SDK 与 fixtures。

## 11. 版本与发版

- 各语言独立 semver，使用路径前缀 tag：`go/vX.Y.Z`、`python/vX.Y.Z`、`java/vX.Y.Z`、`rust/vX.Y.Z`；
  包管理器发布名建议：Go 模块 `github.com/yi-nology/kubuddy-sdk/go`、Python `kubuddy-sdk`、Rust crate `kubuddy-sdk`。
- `spec/` 随仓库主干演进；破坏性契约变更需在各语言 CHANGELOG 标注并给出迁移说明。
