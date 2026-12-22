# OpenAPI（SDK 已类型化覆盖面）

`kubuddy-sdk.openapi.yaml` 描述 Go SDK 当前**已类型化**的 REST 与 19095 运维面端点，
供未来 Python / Java / Rust SDK 做模型生成或字段对账使用。

- 完整 185 条 REST 路由目录（方法 / 路径 / 参数 / 返回类型）在 `../rest/routes.json`；
  OpenAPI 随各语言 SDK 的类型化覆盖面逐步扩展。
- 变更计划端点的「无信封」响应（`{list,...}` / `{success,true|false,...}`）已在 schema 中如实表达。
- 错误信封 / ProblemDetail 与 `../conventions.md` 第 4 节的错误分类对应。
