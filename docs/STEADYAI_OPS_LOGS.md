# SteadyAI 用户中心 · Chat 运维日志 API

供用户中心（steadyai_server）后台只读查询 Chat 的失败请求错误日志，并由用户中心按阈值发送告警。Chat 本身不再发送错误告警。接口只供受信任的服务端调用，不得把令牌暴露给网页、移动客户端或用户。

## 1. 启用与认证

- 前缀：`/api/v1/ops`。请求头 `Authorization: Bearer <OPS_LOG_TOKEN>`，返回 Chat 现有的 JSON envelope，响应带 `Cache-Control: no-store`。
- 默认不启用：未设置 `OPS_LOG_TOKEN` 时不注册路由；本地 sidecar 模式（LocalMode）永不注册。不依赖计费开关。
- 令牌是独立的 32 字节随机数，64 位十六进制：`openssl rand -hex 32`。不能与 JWT 密钥、数据加密密钥、MCP 用户上下文密钥或 `BILLING_INTEGRATION_TOKEN` 相同，否则服务拒绝启动。计费集成令牌、用户或管理员 JWT 都不能访问本接口；本令牌也不能访问计费集成或管理员接口。
- 生产 Compose 设置 `OPS_LOG_TOKEN`；独立 staging 使用 `STEADY_STAGING_OPS_LOG_TOKEN`。四种 Compose 模板均已透传。修改后重新创建 Chat 容器。用户中心 `.env` 的 `CHAT_OPS_LOG_TOKEN` 填同一个值。
- 与计费集成接口一样按来源 IP 限流（公共默认档位，每分钟 300 次）。建议反向代理把 `/api/v1/ops/` 限制为只允许用户中心访问。

```bash
export CHAT_BASE='https://chat.steadyllm.com'
# OPS_LOG_TOKEN 从受保护的后端环境加载，不写进脚本。
curl --fail-with-body "$CHAT_BASE/api/v1/ops/error-logs?page_size=20" \
  -H "Authorization: Bearer $OPS_LOG_TOKEN"
```

## 2. GET /error-logs

查询参数与管理员接口 `GET /api/v1/admin/error-logs` 相同：`page`、`page_size`（1-1000）、`request_id`、`query`、`error_code`、`status_class`（`5xx` / `stream`）、`user_id`、`created_from` / `created_to`（RFC3339）、`sort`（`created_desc` / `created_asc` / `id_desc`）。返回 `data.total` 与 `data.results`，每条字段与管理员接口相同（`id`、`requestID`、`traceID`、`userID`、`userUsername`、`userDisplayName`、`userLabel`、`method`、`route`、`path`、`statusCode`、`errorCode`、`cause`、`detail`、`latencyMS`、`clientIP`、`userAgent`、`createdAt`）。`cause`、`detail` 是原始诊断文本，调用方必须按纯文本显示。

增量轮询：

- `after_id=<n>`（n ≥ 0，0 表示从头开始）只返回 `id > n` 的记录，按 `id` 升序，忽略 `sort`。每次取一页，以最后一条的 `id` 作为下一次的游标。
- 首次启用时用 `sort=id_desc&page_size=1` 取当前最新 `id` 作为起点，不补发历史；还没有任何记录时以 0 为起点。
- 不要用 `created_at` 做游标：它是请求开始时间，长时间的流式请求失败时，记录的 `created_at` 可能早于已经读过的记录。
- 错误日志为异步单行写入；ID 由数据库序列分配，极少数情况下并发写入的较小 ID 可能比较大 ID 晚几毫秒可见。告警场景可以接受这种极小概率的漏计；排查以列表查询为准。
