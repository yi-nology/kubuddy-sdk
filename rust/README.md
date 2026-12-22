# Rust SDK（规划中）

状态：**尚未实现**。本目录是预留的语言目录，契约以 `../spec/` 为准。

## 规划结构

```
rust/
├── Cargo.toml            # workspace 或单 crate: kubuddy-sdk
├── src/
│   ├── lib.rs            # Client / config / auth
│   ├── error.rs          # Error category + ApiError / OperationError
│   ├── models.rs         # serde 模型（可由 spec/openapi 生成）
│   ├── mcp.rs            # MCP JSON-RPC + SSE（异步流）
│   └── rpc.rs            # Thrift / Kitex 兼容客户端（视平台需要）
└── tests/                # 读取 ../spec/fixtures
```

## 技术选型（建议）

- `reqwest` + `tokio`（异步）+ `serde/serde_json`；SSE 手写解析或 `eventsource-stream`
  （注意不设 1 MiB 单行上限，或支持多行 `data:`）。
- 类型区分 `Option<T>` 与字段缺席：`#[serde(default, skip_serializing_if = "Option::is_none")]`。
- crate 名建议 `kubuddy-sdk`；MSRV 与依赖对齐（go 侧 RPC 依赖需要对应 thrift/kitex 方案再评估）；
  发版 tag `rust/vX.Y.Z`。

## 首版完成判据

1. 通过 `spec/fixtures` 全部测试向量；2. 错误分类 / 重试 / 鉴权语义与 Go 版一致；
3. 覆盖 `spec/openapi` 的全部端点；4. `cargo clippy -- -D warnings` 与 `cargo test` 全绿。
