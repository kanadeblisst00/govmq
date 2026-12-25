# 数据库

项目仅支持 **PostgreSQL**。连接配置见 `.env` 中 `DATABASE_*`，Go 使用 pgx 连接，当前结构版本为 9。`DATABASE_CHARSET` 必须使用 PostgreSQL 支持的编码名称，建议使用 `utf8`。

## 核心表

| 表 | 说明 |
| --- | --- |
| `pay_order` | 订单 |
| `pay_qrcode` | 定额二维码 |
| `setting` | 键值配置 |
| `payment_event` | 监控事件编号与事实摘要，未匹配时 `order_id` 允许为空 |
| `notify_job` | 每笔订单一条通知任务，含重试次数、下次执行时间、租约和领取令牌 |
| `schema_version` | 结构版本和应用时间 |
| `admin_login_attempt` | 后台登录与 MCP 鉴权失败尝试窗口 |
| `mcp_token` | 后台签发的 MCP Bearer 令牌哈希、绑定凭据摘要、权限范围与过期/撤销状态 |
| `mcp_audit` | MCP 工具调用审计日志（仅保存操作元数据，不保存敏感参数或密钥） |

空库由程序在同一事务中执行 [schema.sql](../database/schema.sql)、登记版本、初始化通讯密钥和创建管理员。管理员账号与 bcrypt 密码哈希存放在 `setting` 的 `user` 和 `pass` 中，后续启动保留这些值。已有 v8 库会在启动或 `govmq init` 时自动平滑增量升级至 v9（补建 `mcp_token`、`mcp_audit`）；已有 v6 / v7 库须按 [转换与回退](schema-v8.md) 停写后执行 `govmq init`。HTTP 服务和通知消费者不会自行转换 v6 / v7 旧库。版本超前、残缺库以及关键唯一索引缺失会阻止就绪。

## `pay_order`

| 字段 | 说明 |
| --- | --- |
| `id` | `BIGSERIAL` 主键 |
| `pid` | 商户 ID |
| `order_id` | 云端订单号 |
| `pay_id` | 商户订单号 |
| `price` | 原始金额 `NUMERIC(10,2)` |
| `really_price` | 实际应付金额 |
| `pay_url` | 收款码内容 |
| `notify_url` / `return_url` | 异步 / 同步地址 |
| `sign_type` | 下单签名类型 |
| `state` | 订单状态，见 [概览](./overview.md) |
| `type` | 支付类型，微信为 `1` |
| `is_auto` | 是否无金额码 |
| `create_date` / `pay_date` / `close_date` | Unix 时间戳 |
| `email` / `send_mail` | 补单邮箱与是否已保存补单申请（不代表提醒邮件送达） |
| `supplement_ip` | 实际补单提交者地址，支持 IPv4/IPv6，用于限制待处理申请 |
| `expires_at` | 创建时固定的截止时间；不随 `close` 配置变更 |
| `client_ip` | 规范化的 IPv4/IPv6 下单地址，用于原子限流 |
| `param` | 描述（站点名_商品名等） |
| `product_name` | 原始商品名，回签时直接使用，支持下划线 |

订单号全局唯一，商户单号在同一 `pid` 下唯一。部分唯一索引 `uq_pending_amount` 约束 `state=0` 的 `(type,really_price)`。过期扫描使用 `idx_pending_expiry`，新订单分配前先关闭候选区间内到期的订单。支付、关闭和删除会释放金额。客户端与补单地址分别有待支付状态下的限流索引。

## `pay_qrcode`

| 字段 | 说明 |
| --- | --- |
| `id` | 主键 |
| `pay_url` | 二维码内容 |
| `price` | 金额 |
| `type` | 微信为 `1` |

唯一索引 `uq_qrcode_type_price` 保证同一类型和金额只能保存一张定额码。

## `setting`

| 字段 | 说明 |
| --- | --- |
| `vkey` | 主键 |
| `vvalue` | 文本值 |

配置项见 [后台配置](admin-settings.md)。心跳、收款上报时间和监控绑定状态也保存在此表，离线状态由最近心跳时间计算。

## 交易与通知

收款确认、事件关联与任务入队在同一事务内完成。重复上报沿用首次处理结果，未匹配的事件不会因后续金额复用关联新订单。通知任务按数据库时钟领取，用令牌核对写回，HTTP 和邮件调用在事务外执行。删除订单会级联删除对应任务。清理已支付订单前先核对未完成投递。
