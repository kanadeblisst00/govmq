# MCP 服务说明

V免签 Go 版内置公开的 **Streamable HTTP MCP**（Model Context Protocol）服务端，允许 AI Agent 在细粒度权限与完整审计约束下操作系统的全部业务与运维功能。

## 端点与配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MCP_ENABLED` | `true` | 是否对外暴露 `/mcp` 端点；设为 `false` 时 `/mcp` 直接返回 `404` |
| `MCP_ALLOWED_ORIGINS` | 空 | 允许带 `Origin` 头的浏览器客户端精确来源（逗号分隔，不含路径与通配符）。无 `Origin` 的原生 MCP 客户端默认放行 |

MCP 固定路径为 `/mcp`（`ADMIN_LOGIN_PATH` 不能与 `/mcp` 冲突），采用无状态 Streamable HTTP JSON 响应模式（`Stateless: true, JSONResponse: true`），兼容经本机或容器反向代理（如 Nginx 转发至 `127.0.0.1:28019`）部署。

## 鉴权与安全边界

1. 调用 `/mcp` 需要**独立 Bearer 令牌**，请求中必须有且只有一个 `Authorization: Bearer mcp_<64位十六进制>` 请求头。后台登录 Cookie、管理员账号密码及商户通讯密钥均不能用于访问 `/mcp`。允许来源的浏览器在发送 `POST` 前可以先发起无需令牌的 `OPTIONS` 预检，预检成功返回 `204`。
2. **禁止查询参数传参**：`/mcp` 拒绝任何 URL 查询参数（返回 `400`），防止令牌进入访问日志。
3. 服务端对带 `Origin` 的请求执行**来源检查**，只有精确匹配 `MCP_ALLOWED_ORIGINS` 才能通过，否则返回 `403`。同一客户端 IP 在 5 分钟内连续鉴权失败 30 次后，后续请求返回 `429 Too Many Requests` 和 `Retry-After`。触发限流前，成功鉴权会清除之前的连续失败计数。
4. **仅存储哈希与单次展示**：数据库 `mcp_token` 表仅保存令牌的 SHA-256 哈希，明文仅在后台签发时返回一次；最多允许同时存在 20 个有效令牌。
5. **改密自动失效**：每次在后台修改管理员账号或密码时，所有已有 MCP 令牌会立即失效（后台状态变为「已因改密失效」）。
6. **高敏边界隔离**：管理员账号密码修改与 MCP 令牌签发/撤销/删除**仅限后台登录会话 + CSRF 执行**，不通过任何 MCP 工具暴露；SMTP 密码与管理员密码哈希永不通过 MCP 回显。
7. 服务端在分发工具调用时将**审计记录**写入 `mcp_audit` 表，包含令牌 ID、工具名、结果状态（`success` / `rejected` / `error`）、错误码、客户端 IP 与时间戳。SDK 拒绝的参数记为 `invalid_arguments`。当前令牌不可用的工具统一记为 `unavailable_tool`，避免保存客户端随意传入的名称。审计不记录调用参数或密钥。

## 后台签发与接入示例

登录后台进入「**MCP 服务**」页面：

1. 查看当前 MCP 接入地址（如 `https://pay.example.com/mcp`）与开启状态。
2. 输入令牌名称、选择有效期（1 天至 365 天或永久）并勾选需要的权限范围（或使用「全部权限（完全控制）」「全部只读」等快捷预设）。
3. 点击「签发令牌」并立即复制保存一次性明文令牌。
4. 在支持 Streamable HTTP 的 MCP 客户端中配置：

```json
{
  "mcpServers": {
    "govmq": {
      "url": "https://pay.example.com/mcp",
      "headers": {
        "Authorization": "Bearer mcp_你的64位十六进制令牌"
      }
    }
  }
}
```

## 权限范围（Scopes）

令牌权限按模块与操作划分，同时支持通配符 `*:read`、`*:write`、`*:delete`。`/mcp` 的 `tools/list` 仅向客户端展示当前令牌有权限调用的工具。

只有写权限时，`settings_save` 和 `email_save` 成功后只返回 `{"saved":true}`。拥有相应模块的读权限时，才返回更新后的配置。使用默认收件人调用 `email_send_test` 时，只有具备 `settings:read` 才会返回该地址。

| 模块 | 可选 Scope | 说明 |
| --- | --- | --- |
| 数据总览与健康 | `stats:read` | 数据统计总览、系统就绪与队列健康检查 |
| 交易订单 | `orders:read`, `orders:write`, `orders:delete` | 订单查询、创建、补单确认、补单申请、删除与批量清理 |
| 微信二维码 | `qrcodes:read`, `qrcodes:write`, `qrcodes:delete` | 定额收款码列表、增删、二维码图片解码与生成 |
| 系统与商户设置 | `settings:read`, `settings:write` | 读取与局部更新商户参数、密钥、默认码、限流与语音播报 |
| 邮箱 SMTP | `email:read`, `email:write` | 读取与局部更新 SMTP 配置、发送测试邮件 |
| 监控端与收款事件 | `monitor:read`, `monitor:write` | 监控在线状态、绑定码、心跳上报、收款推送与事件记录查询 |
| 通知队列与维护 | `notifications:read`, `notifications:write` | 异步通知任务查询、手动触发到期投递与维护清理 |

## 全部 MCP 工具清单

订单工具的商户 ID（`pid`）可传十进制字符串或 JSON 安全整数。超过 `9007199254740991` 的 ID 必须传字符串，订单工具也会将这种 ID 作为字符串返回，避免精度损失。订单和二维码的数据库主键 `id` 始终使用字符串。

| 工具名称 | 所需 Scope | 说明 |
| --- | --- | --- |
| `mcp_token_info` | 任意有效令牌 | 查看当前令牌元信息、权限范围与可用工具列表 |
| `stats_get` | `stats:read` | 获取今日/累计交易统计、待支付与失败通知概况及运行环境信息 |
| `system_health` | `stats:read` | 获取数据库结构版本、监控在线状态、通知队列分状态计数及定额码数 |
| `orders_list` | `orders:read` | 分页筛选订单（状态、关键词、仅看补单申请） |
| `orders_get` | `orders:read` | 按 `id` / `order_id` / `pay_id` 查询订单完整详情、通知任务与收款事件 |
| `orders_create` | `orders:write` | 创建微信订单并自动分配实付金额与定额/默认收款码（同单号幂等） |
| `orders_confirm` | `orders:write` | 手动确认收款并将异步通知入队（同 `setBd`，失败通知可重推） |
| `orders_submit_supplement` | `orders:write` | 为有效期内待支付订单提交补单申请（同 `/submitBd`） |
| `orders_delete` | `orders:delete` | 按 `id` 或 `order_id` 删除单笔订单（释放待支付金额占用） |
| `orders_cleanup_expired` | `orders:delete` | 批量删除已过期订单（每批最多 200 笔） |
| `orders_cleanup_old` | `orders:delete` | 批量删除 7 天前已完成或已过期订单（每批最多 200 笔） |
| `qrcodes_list` | `qrcodes:read` | 分页查询定额微信收款码列表（支持按金额升降序） |
| `qrcodes_add` | `qrcodes:write` | 新增固定金额微信收款码（同金额自动去重） |
| `qrcodes_delete` | `qrcodes:delete` | 按主键 ID 删除定额微信收款码 |
| `qrcodes_decode` | `qrcodes:read` | 解码 Base64 二维码图片并提取收款链接文本 |
| `qrcodes_encode` | `qrcodes:read` | 将文本编码为 PNG 二维码（返回 Base64） |
| `settings_get` | `settings:read` | 读取商户参数、通讯密钥、默认微信码、限流、语音播报及监控状态 |
| `settings_save` | `settings:write` | 局部或全量更新系统与商户设置（未传字段保持原值，传空串清除 `wxpay`/`email`） |
| `email_get` | `email:read` | 读取 SMTP 邮箱配置（返回 `password_configured`，永不回显密码） |
| `email_save` | `email:write` | 局部或全量更新 SMTP 配置（留空 `password` 保留原密码） |
| `email_send_test` | `email:write` | 使用已保存的 SMTP 配置发送测试邮件 |
| `monitor_status` | `monitor:read` | 读取监控端在线状态、最后心跳与最后收款时间 |
| `monitor_qrcode` | `monitor:read` + `settings:read` | 生成监控端绑定凭证（`host/key`）及 PNG 二维码 Base64 |
| `monitor_heartbeat` | `monitor:write` | 上报一次监控心跳并标记监控端在线 |
| `monitor_push_payment` | `monitor:write` | 按稳定 `event_id` 幂等上报微信收款事件并匹配订单入队通知 |
| `payment_events_list` | `monitor:read` | 分页查询收款事件流水（可筛选订单号或仅查未匹配事件） |
| `notify_jobs_list` | `notifications:read` | 分页查询异步通知任务队列及重试/错误状态 |
| `notify_run_due` | `notifications:write` | 立即投递一批到期商户异步通知任务 |
| `maintenance_cleanup` | `notifications:write` | 立即执行过期订单标记、过期登录限流桶与过期会话清理 |

## 数据库升级（v8 → v9）

MCP 引入 `mcp_token` 与 `mcp_audit` 两张增量表，数据库结构版本升级为 **9**：

- **新装空库**：自动创建完整的 v9 表结构。
- **已有 v8 库**：服务启动或执行 `govmq init` 时在同一事务中自动平滑补建 `mcp_token` 与 `mcp_audit` 并写入版本 `9`，不修改或锁定任何已有交易表与管理员凭据。
- **已有 v6 / v7 库**：仍须停写后执行 `govmq init`，程序将在同一事务中依次升级至 v8 与 v9。
