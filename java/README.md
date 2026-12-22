# Java SDK（规划中）

状态：**尚未实现**。本目录是预留的语言目录，契约以 `../spec/` 为准。

## 规划结构

```
java/
├── pom.xml               # 或 gradle build（二选一，首版拍板）
├── src/main/java/cn/kubuddy/sdk/
│   ├── KuBuddyClient.java
│   ├── sdk/errors/…      # APIException / ErrorCategory
│   ├── sdk/model/…       # 可用 openapi-generator 生成后收敛
│   ├── sdk/mcp/…         # MCP JSON-RPC + SSE
│   └── sdk/rpc/…         # Kitex/Thrift 客户端（或沿用平台侧 RPC 方案）
└── src/test/java/…       # JUnit 5；读取 ../spec/fixtures
```

## 技术选型（建议）

- Java 17+；HTTP 用 `java.net.http.HttpClient`（零额外依赖）或 `OkHttp`；JSON 用 `Jackson`。
- 字段缺席 / null 区分需配 `JsonInclude.Include.NON_NULL` 与 `Optional` / `JsonNullable` 语义。
- Maven 坐标建议 `cn.kubuddy:kubuddy-sdk`（发布前确认 groupId）；发版 tag `java/vX.Y.Z`。

## 首版完成判据

1. 通过 `spec/fixtures` 全部测试向量；2. SSE 解析不设 1 MiB 行上限（大工具结果）；
3. 错误分类、重试、鉴权互斥与 Go 版一致；4. 覆盖 `spec/openapi` 的全部端点。
