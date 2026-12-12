# 模型请求归账：账号 ID 与 7d 额度周期

下游可以用 **`(account_id, seven_day_window_id)`** 汇总同一账号、同一周额度周期的用量。以下以 OpenAI Responses 为例。调用模型时不需要新增请求参数，也不需要在客户端保存管理员密钥。

| 读取位置 | 账号 ID | 7d 周期 ID |
| --- | --- | --- |
| HTTP / SSE 响应头 | `X-Sub2API-Account-ID` | `X-Sub2API-7d-Window-ID` |
| WebSocket 事件顶层 | `sub2api.account_id` | `sub2api.seven_day_window_id` |
| `POST /api/v1/admin/accounts/usage/batch` | `data.usage` 的键 | `data.usage["123"].seven_day.window_id` |

- 账号 ID 是本实例实际转发请求的账号编号，不是下游用户 ID、API Key ID 或上游 ChatGPT 账号标识。HTTP 头和批量查询的键是字符串，WebSocket 字段是整数。
- 周期 ID 是网关生成的不透明字符串。只比较是否相等，不解析时间，也不要按自然周、连接时长或本地时间推算。它与客户端 `window_id`、`response.id`、会话 ID 无关。
- 没有可用的周额度快照时，周期字段会省略，例如普通 API Key 账号、首次观测前或旧周期已过期时。**缺少标识不表示发生了重置**，也不要沿用上一轮的值。

## HTTP / SSE

从模型响应头读取，包括网关通过 WebSocket 访问上游、再以 HTTP / SSE 返回的情况。HTTP 头名不区分大小写。

```http
X-Sub2API-Account-ID: 123
X-Sub2API-7d-Window-ID: 7d_0123456789abcdef0123456789abcdef
```

HTTP 响应头一旦发送就无法补写。如果新的额度信息在 SSE 已开始输出后才到达，已发送的头不会变化；后续请求可以使用更新后的快照。

## WebSocket：按每轮响应读取

连接 `GET /v1/responses` 并发送 `response.create`。握手发生在模型和账号选择之前，因此不要从 `101 Switching Protocols` 读取账号或周期。连接池、透传和 HTTP 桥接模式都在下游 **JSON 文本事件顶层** 返回 `sub2api`，不额外发送新事件。

`response.created` 提供当时已知的标识。以下示例中，首次请求还没有周额度信息：

```json
{
  "type": "response.created",
  "response": { "id": "resp_abc" },
  "sub2api": { "account_id": 123 }
}
```

如果此后收到了上游的额度事件，`response.completed`（兼容 `response.done`）可以补齐或更新周期 ID：

```json
{
  "type": "response.completed",
  "response": {
    "id": "resp_abc",
    "usage": { "input_tokens": 120, "output_tokens": 32 }
  },
  "sub2api": {
    "account_id": 123,
    "seven_day_window_id": "7d_0123456789abcdef0123456789abcdef"
  }
}
```

**按完成事件归账，每轮只记一次。** `response.created` 可用于预览，但它和完成事件可能不同。不要按 WebSocket 连接缓存账号或周期。增量、错误、`codex.rate_limits` 等其他事件不由网关注入这两个字段。若 SDK 过滤未知字段，请从原始 JSON 文本帧读取。

```js
function onResponseEvent(event) {
  if (event.type !== "response.completed" && event.type !== "response.done") return;
  const { account_id, seven_day_window_id } = event.sub2api ?? {};
  const { id, usage } = event.response ?? {};
  if (account_id == null || !id || !usage) return;
  // 以账号和响应 ID 去重。周期未知时单独记录，不归入上一周期。
  saveUsageOnce(String(account_id), id, seven_day_window_id ?? null, usage);
}
```

`saveUsageOnce` 由接入方实现。周期 ID 是聚合键，不是请求去重键。

## 管理端批量核对

在受信任的服务端使用有 `accounts.usage.read` 权限且覆盖目标账号的[管理员密钥](admin-api-keys.md)。不要将该密钥下发给模型客户端。

```bash
curl -sS "$BASE_URL/api/v1/admin/accounts/usage/batch" \
  -H "x-api-key: $ADMIN_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"account_ids":[123],"force":false}'
```

响应节选：

```json
{
  "data": {
    "usage": {
      "123": {
        "seven_day": {
          "window_id": "7d_0123456789abcdef0123456789abcdef",
          "utilization": 42
        }
      }
    },
    "errors": {}
  }
}
```

批量接口返回**查询时的当前周期**，不是历史请求的归属记录。可用 `force: true` 请求刷新，但上游未提供有效快照时仍可能没有周期 ID。检查 `data.errors` 和每个账号的返回值。`utilization_unknown: true` 表示使用率暂时未知，不应解读为已用 0%。

## 周期何时切换

| 情况 | OpenAI / Codex 处理方式 |
| --- | --- |
| 自然到期或官方提前调整周期 | 新快照显示有效的下一周期，或重置时间与旧值相差超过 60 秒时，重新确定标识。小幅倒计时抖动不单独触发切换。 |
| 到期时间不变，但官方提前重置 | 观察到周使用率从正数归零，或比此前下降至少 5 个百分点时，按新周期处理。这是推断，上游修正用量也可能触发。 |
| 管理员或自动流程使用重置卡 | 确认重置至少两个窗口时立即更新周标识。后续完整快照确认时沿用该标识。只重置一个窗口可能仅涉及 5h，须等待周额度变化证据。 |
| 长连接复用或重试换号 | 不重复使用旧握手倒计时。后续轮次读取账号快照，并根据新的 `codex.rate_limits` 事件更新。换号后使用新账号的标识。 |

上游未提供可识别的变化、快照刷新失败或事件尚未到达时，不能保证立即识别外部重置。Spark 影子账号使用自己的额度快照，不将母账号的全局额度当成影子账号的周额度。
