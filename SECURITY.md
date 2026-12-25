# 安全策略（Security Policy）

## 漏洞报告

如果您在本项目中发现安全漏洞（尤其是涉及签名校验、支付回调、SSRF、认证绕过、CSRF、MCP 权限隔离或敏感信息泄露的问题），请**不要**在公开 Issue 或 Pull Request 中直接披露细节。

请通过以下方式私下反馈：

- 前往本仓库的 GitHub **Security** 标签页，点击 **Report a vulnerability**（GitHub Private Vulnerability Reporting）提交加密报告。

报告时建议包含：

- 受影响的版本、提交或部署方式
- 复现步骤、触发条件与最小验证用例（请务必脱敏真实密钥与生产数据）
- 潜在影响评估及修复建议（如有）

我们会在收到报告后尽快核实并安排修复与发布。

## 生产部署安全建议

上线前请务必核对以下基线配置（更多细节见 [运维与安全文档](docs/operations-security.md)）：

1. **修改默认管理配置**：生产环境请设置高强度 `ADMIN_PASSWORD`，建议通过 `ADMIN_LOGIN_PATH` 修改默认的后台入口路径（`/ahtai`）。
2. **启用 HTTPS 与安全 Cookie**：通过反向代理启用 HTTPS，保持 `COOKIE_SECURE=true` 与 `APP_DEBUG=false`。
3. **精确配置可信代理网段**：`TRUSTED_PROXY_CIDRS` 仅填写实际反向代理进入服务时的源网段，避免客户端伪造 `X-Forwarded-For` 绕过登录或下单限流。
4. **最小权限使用 MCP 服务**：如不需要 `/mcp` 接口请设置 `MCP_ENABLED=false`；开启时请按需签发最小权限范围与有限有效期的 Bearer 令牌，非浏览器场景保持 `MCP_ALLOWED_ORIGINS` 为空。
5. **妥善保管凭据与备份**：切勿将 `.env`、数据库备份、私钥、监控绑定二维码或真实收款码提交到任何代码仓库。
