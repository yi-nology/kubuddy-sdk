# OpenAPI（SDK 已类型化覆盖面）

`kubuddy-sdk.openapi.yaml` 描述 Go SDK 当前**已类型化**的 REST 与 19095 运维面端点，
供未来 Python / Java / Rust SDK 做模型生成或字段对账使用。

- 完整 184 条 REST 路由目录（方法 / 路径 / 注册路径 / 参数位置与线名 / 返回类型）在 `../rest/routes.json`；
  OpenAPI 随各语言 SDK 的类型化覆盖面逐步扩展。
- 变更计划端点的「无信封」响应（`{list,...}` / `{success,true|false,...}`）与无信封错误
  （401/403 `{error, reason?, planId?}`，`ChangePlanError`）已在 schema 中如实表达。
- 错误响应覆盖范围：
  - `/api/**` 常规端点：401/403 使用全局 `Unauthorized`/`Forbidden`（KuboardResponse 信封）；
    集群详情 404 使用 `NotFoundEnvelope`（服务端返回 404 信封，不是 ProblemDetail）。
  - 变更计划端点：401/403 使用 `ChangePlanUnauthorized`/`ChangePlanForbidden`（无信封）。
  - 登录：200、400（参数错误 / MFA 校验码必填 `data.mfaRequired` / MFA 校验码无效）、
    401（凭据或账号状态错误，可选 `data.accessState`）、500（内部错误）。
  - 路由未匹配（静态资源 404）为 RFC 7807 `ProblemDetail`，不属于已类型化端点。
- 错误信封 / ProblemDetail 与 `../conventions.md` 第 4 节的错误分类对应。
- `tools/check-spec.py` 解析本文件：校验全部 `$ref` 可解析，并断言各端点族声明的错误响应引用与上表一致。
