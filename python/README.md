# Python SDK（规划中）

状态：**尚未实现**。本目录是预留的语言目录，契约以 `../spec/` 为准。

## 规划结构

```
python/
├── pyproject.toml
├── src/kubuddy_sdk/
│   ├── __init__.py
│   ├── client.py        # REST + 19095 运维面（同步 / 异步）
│   ├── errors.py        # APIError / OperationError / 错误分类
│   ├── models.py        # 类型化模型（可由 spec/openapi 生成后收敛）
│   ├── mcp.py           # MCP JSON-RPC + SSE 会话
│   └── rpc.py           # Kitex RPC（thrift 客户端生成）
└── tests/               # pytest；必须消费 ../spec/fixtures 做一致性测试
```

## 技术选型（建议）

- 传输：`httpx`（同步 + 异步），超时 / 连接池 / 流式 SSE 一体；错误映射按 `../spec/conventions.md`。
- 模型：`pydantic v2` 或标准库 `dataclass`（区分字段缺席与 null，对齐 Jackson NON_NULL）。
- 包名 `kubuddy-sdk`，import 名 `kubuddy_sdk`；Python ≥ 3.11。
- 发版 tag：`python/vX.Y.Z`（包管理器发布前先在 README 标注状态）。

## 首版完成判据

1. 通过 `spec/fixtures` 全部测试向量；2. 鉴权 / 错误分类 / 只读重试语义与 Go 版一致；
3. MCP 会话自动初始化与 404 重建；4. 覆盖 `spec/openapi` 的全部端点。
