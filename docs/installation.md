# 安装部署

使用 Go 1.27.5+ 或 Docker，数据库仅支持 PostgreSQL。二进制已包含网页与迁移 SQL，无需 PHP、Composer、Nginx FastCGI 或外部静态文件目录。

```bash
cp .env.example .env
go build -o bin/govmq ./cmd/govmq
./bin/govmq init
./bin/govmq serve
```

`govmq init` 验证配置、按权限创建缺失数据库、安装 v8 结构并在首次安装时创建管理员。已经初始化的数据库不需要 `ADMIN_USERNAME` 或 `ADMIN_PASSWORD`。重启服务、启动独立消费者或再次运行 `govmq init` 都会保留已有凭据。账号和密码请在[系统设置](admin-settings.md#管理员账号与密码)中修改。已有 v6 / v7 数据需要先停写、备份和核对，详见 [转换与回退](schema-v8.md)。`serve` 默认同时消费通知队列。

| 配置 | 含义 |
| --- | --- |
| `DATABASE_HOSTNAME` / `DATABASE_HOSTPORT` | 主机与端口，默认 127.0.0.1 / 5432 |
| `DATABASE_DATABASE` / `DATABASE_USERNAME` / `DATABASE_PASSWORD` | 数据库名与账号 |
| `DATABASE_CHARSET` | 客户端编码，默认 utf8 |
| `DATABASE_SSLMODE` | PostgreSQL TLS，默认 prefer，可用 require / verify-full |
| `ADMIN_USERNAME` | 首次创建管理员时必填，3–32 位英文字母或数字 |
| `ADMIN_PASSWORD` | 首次创建管理员时必填，6–72 字节 UTF-8 密码，无空字节，保留首尾空格；拒绝示例占位值和常见默认密码，建议使用随机长密码 |
| `ADMIN_LOGIN_PATH` | 后台入口，默认 /ahtai；布尔样式值按原文使用 |
| `COOKIE_SECURE` | 默认 true；仅本机 HTTP 开发时显式设 false，生产使用 HTTPS |
| `APP_DEBUG` | 控制服务端脱敏诊断栈，HTTP 始终隐藏内部异常 |
| `LISTEN_ADDR` | 默认 0.0.0.0:28019 |
| `RUNTIME_DIR` | 会话文件目录，默认 runtime；需服务用户可写 |

使用扁平的 `KEY=value` 配置。`.env` 显式值优先于同名环境变量，空值也会生效。密码含首尾空格时需用引号包裹。二维码上传支持 PNG、JPEG、GIF、WebP、BMP、AVIF、WBMP；解压前按 512 MiB 与 Go 的 GOMEMLIMIT 中较小预算检查可用内存。修改配置后重启进程。错误日志使用通用原因，避免输出密码、回调地址、签名或商户回包。

Docker 使用非 root 用户（1000:1000），运行示例见 [README](../README.md)。旧端口 80 部署可用 `-p 80:28019`；后端仍监听 28019。健康探针默认从 `LISTEN_ADDR` 推导端口。如需单独指定探针地址，使用进程变量 `HEALTHCHECK_ADDR`。

```bash
curl --fail http://127.0.0.1:28019/healthz
curl --fail http://127.0.0.1:28019/readyz
./bin/govmq notify:work --once
```

初始化缓存为进程内 300 秒；配置变化或强制初始化失败会使已有缓存失效。`readyz` 每次查询真实数据库。数据库中断不会令存活检查失败。通知消费者失败后按两秒间隔重试，发送网络请求期间不持有订单事务锁。

登录 Cookie 与会话的闲置有效期为 1440 秒，后台访问续期；会话绝对有效期仍为 8 小时，凭据变化后撤销。消费者每五分钟检查 Go 会话目录，每次最多清理 200 个闲置过期文件。
