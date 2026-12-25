# 运维与安全

Go 服务直接提供页面、接口与静态资源，默认端口 28019。生产环境通过 HTTPS 代理，并设置 `COOKIE_SECURE=true`。

反向代理部署必须设置 `TRUSTED_PROXY_CIDRS`，例如本机代理用 `127.0.0.1/32,::1/128`。
容器部署应填写代理连接后端时实际使用的来源 IP 的精确网段，不要直接信任整个公网或不必要的内网范围。
未配置时只使用 TCP 对端地址，忽略全部转发头；此时反向代理后的登录、下单和补单会共用代理 IP 限额。
配置后只信任已知代理发来的 `X-Forwarded-For`，从右向左跳过可信代理，使用第一个不可信地址作为客户端。
同时限制业务端口仅供反向代理访问，代理必须覆盖客户端提交的同名头。

```nginx
server {
    listen 443 ssl;
    server_name pay.example.com;
    ssl_certificate /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;
    location / {
        proxy_pass http://127.0.0.1:28019;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $remote_addr;
    }
}
```

后台会话随机生成并在登录时轮换，最长 8 小时、闲置 24 分钟过期；凭据变更即失效。文件仅存于 runtime/sessions，权限 0600。多 HTTP 实例可共享该目录；通知 worker 不依赖会话。写操作要求 POST 和 X-CSRF-Token。后台路由严格区分大小写，具体路径见 [后台配置](admin-settings.md)。

回调只接受公网 HTTPS，支持所有合法 TCP 端口（1–65535，省略时使用 443），不接受用户信息或片段。发送时验证全部 DNS 结果并固定连接 IP，禁用代理与重定向，校验证书、限制超时与 64 KiB 回包。商户仅返回 `success` 才确认通知成功。通知按至少一次语义发送，商户必须按 trade_no 幂等处理。

SMTP 只允许 ssl（隐式 TLS）或 tls（STARTTLS），默认旧配置 ssl。TLS 验证失败或服务器不支持 STARTTLS 时停止认证；IPv6 连接用方括号，证书验证用原 IP。密码不回显，提交空密码保留已有值。

`/mcp` 默认开启并采用无状态 Streamable HTTP JSON 响应（可设 `MCP_ENABLED=false` 关闭）。仅接受后台签发的独立 Bearer 令牌（`Authorization: Bearer mcp_...`），拒绝查询参数、会话 Cookie 与商户密钥，仅在数据库保存令牌 SHA-256 哈希；修改管理员账号或密码会使已有 MCP 令牌立即失效。带 `Origin` 头的浏览器请求须精确命中 `MCP_ALLOWED_ORIGINS`（无 `Origin` 的原生 MCP 客户端默认放行），单 IP 鉴权失败超限返回 `429`。MCP 工具不暴露管理员改密和令牌管理操作，调用元数据记入 `mcp_audit` 且不记录敏感参数。

定期备份 PostgreSQL；升级前停写旧服务。配置不全、迁移失败或权限不足时业务接口返回 503。健康检查用 /healthz，就绪检查用 /readyz。
所有 HTTP 响应包含服务端生成的 `X-Request-ID`，内部错误 JSON 也提供 `request_id`，可与日志关联。
HTTP 永不回显原始内部异常，即使开启 `APP_DEBUG`。调试开关仅增加受保护服务端日志的调用栈。
结构化日志提供操作、错误分类和合法 SQLSTATE，不记录原始错误、SQL、DSN、密码、密钥、Cookie、URL 查询参数或订单内容。
runtime 需持久挂载与正确权限，避免会话在容器重建后丢失。

## 健康检查地址

`govmq healthcheck` 优先使用进程变量 `HEALTHCHECK_ADDR`（主机:端口）。未配置时，按服务相同的 `.env` 优先级读取 `LISTEN_ADDR` 并沿用端口；IPv4/IPv6 通配监听地址分别探测 `127.0.0.1` / `::1`。修改监听端口无需另外维护默认探针端口。若用命令行参数覆盖服务监听地址，须显式配置 `HEALTHCHECK_ADDR`。存活探针不要求数据库在线。
