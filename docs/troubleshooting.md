# 故障排查

- 根路径返回 502 是原有约定；访问配置的后台路径（默认 /ahtai）。未知地址返回 404，检查反向代理是否把完整路径转发到 Go 服务。
- 业务返回 503：检查 DATABASE_*，首次安装还要检查 ADMIN_USERNAME 和 ADMIN_PASSWORD，已有 v7 库先按 [切换说明](schema-v8.md) 停写和备份，再执行 `govmq init`。核对 PostgreSQL 可达性和建库/建表权限。不要输出环境中的密码。若已有部分表或重复历史订单，备份后人工核对，勿清空业务库。
- 已初始化的管理员账号和密码以数据库为准。在「系统设置 → 管理员账号与密码」中验证当前密码后修改。忘记密码时请联系部署人员核对备份，修改环境变量或重复初始化无法重置密码。
- 登录后无法保留会话：确保 runtime/sessions 对服务用户可写，HTTPS 下设置 COOKIE_SECURE=true；修改密码后重新登录。连续失败会触发账号与地址限流，遵循 Retry-After。
- 后台操作 403：重新打开后台面板获取 CSRF token，再发送 X-CSRF-Token。列表返回 code=0 是成功。
- 已收款未通知：state=2 表示已确认收款。serve 已内置 worker，独立部署可运行 `govmq notify:work`。查询 notify_job.status、attempts、next_attempt、last_error；8 次失败后管理员补单确认可重新入队。
- 补单已保存但邮件未收到：申请保存优先，邮件尽力提醒且不自动重试。检查主机、端口、ssl/tls、认证和证书；空密码提交保留旧值，接口不回显密码。
- 二维码识别失败：限制 5 MiB、最长边 6000、1200 万像素，支持整图缩放与中心裁剪。确认上传有效图片；接口需要后台会话与 CSRF。
- 容器健康但服务不可用：/healthz 仅代表 HTTP 存活，另查 /readyz。修改 LISTEN_ADDR 后同步健康探针端口，查看 `docker logs govmq`。

本地验证使用 `go test ./...` 与 `go vet ./...`；数据库回归使用独立空 *_test 数据库。完整隔离检查运行 `bash scripts/check.sh`，不加载项目 .env，不访问商户或外部邮箱。
