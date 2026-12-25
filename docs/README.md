# 系统文档

本目录维护安装、配置、接口与运维说明，内容与当前代码保持一致。生产部署以 `cmd/govmq` 与 `internal/govmq/server.go` 为准；历史审查文档保留 PHP 版的审查背景。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [Go 重构记录](./go-migration.md) | 行为兼容、历史修复映射与验证 |
| [Go 兼容性复核（2026-10-11）](./go-compatibility-review.md) | PHP 与历史提交对照、发现的差异与回归验证 |
| [项目概览](./overview.md) | 架构、目录、订单状态、配置项 |
| [安装部署](./installation.md) | 环境、`.env`、自动初始化、Docker / 开发服务 |
| [后台配置](./admin-settings.md) | 登录、菜单、设置与管理接口 |
| [MCP 服务](./mcp.md) | Streamable HTTP `/mcp` 端点、令牌权限、全部工具与审计说明 |
| [商户支付 API](./merchant-api.md) | 下单、查询、异步通知与签名 |
| [监控端 API](./monitor-api.md) | 心跳、收款推送、状态查询 |
| [数据库](./database.md) | v9 表结构、金额约束、通知任务与 MCP 令牌审计表 |
| [数据库转换与回退](./schema-v8.md) | v7 停写、对账、升级和保留增量的回退 |
| [运维与安全](./operations-security.md) | Nginx、密钥、备份、安全建议 |
| [故障排查](./troubleshooting.md) | 常见错误与排查步骤 |
| [代码审查与优化（2026-10-09）](./code-review-2026-10-09.md) | 本轮问题、修复、验证及后续建议 |
| [继续审查与优化（2026-10-09）](./code-review-2026-10-09-followup.md) | 公开接口输入、登录限流、二维码内容及验证 |
| [订单与通知审查（2026-10-09）](./code-review-2026-10-09-orders.md) | 补单输入边界、金额分配与通知数据 |
| [后台操作与列表审查（2026-10-09）](./code-review-2026-10-09-admin.md) | 记录 ID 校验、分页筛选、字面搜索与大整数精度 |
| [初始化与通知时钟审查（2026-10-09）](./code-review-2026-10-09-bootstrap.md) | 管理员凭据、断连清理、队列计时及测试失败退出码 |
| [环境配置与后台入口审查（2026-10-09）](./code-review-2026-10-09-environment.md) | 环境文本与密码、错误详情开关、后台入口及真实密码认证 |
| [邮件传输与 IPv6 审查（2026-10-10）](./code-review-2026-10-10-mail.md) | SMTP 加密模式、IPv6 证书校验、本地协议测试及兼容约定 |
| [后台密钥与通知邮件审查（2026-10-10）](./code-review-2026-10-10-settings-notify.md) | 密钥原子初始化、邮件异常隔离及真实数据库故障回归 |

## 快速入口

| 用途 | 路径 |
| --- | --- |
| 后台登录 | `/ahtai` |
| MCP 服务 | `/mcp` |
| 创建订单 | `/createOrder` |
| 监控心跳 | `/appHeart` |
| 收款推送 | `/appPush` |

完整路由表见 [项目概览 · 路由一览](./overview.md#路由一览)。

## 生产约定

- Go 二进制直接提供全部页面与接口，反向代理转发到服务端口。
- 数据库为 PostgreSQL；通过 `.env` 配置，无浏览器安装向导。
- 文档优先描述接口与行为，不把后台 HTML 文件名当作外部契约。

## curl 示例约定

```bash
BASE_URL="https://pay.example.com"
KEY="后台系统设置中的通讯密钥"
PID="后台系统设置中的商户 ID"
COOKIE_JAR="./admin-cookie.txt"
```

后台接口示例需先登录并带 `-b "$COOKIE_JAR"`。

## 返回码约定

### 业务 JSON（商户 / 监控 / 多数后台动作）

```json
{
  "code": 1,
  "msg": "成功",
  "data": null
}
```

| code | 含义 |
| --- | --- |
| `1` | 成功 |
| `< 0` | 业务或校验失败 |
| `0` | 少数接口中的普通失败（如部分支付页相关提示） |

### Layui 表格接口

`getOrders`、`getPayQrcodes` 等列表接口沿用 Layui 约定：**`code = 0` 表示成功**，并返回 `count`、`data`。与上面的业务 JSON 不要混用。

### 引导失败

配置或数据库未就绪时，中间件返回 HTTP `503`，正文为纯文本或 JSON（`code: -1`）错误说明。
