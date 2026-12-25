# Go 重构记录

基线为原 PHP 版本，重构为独立 Go 服务。PHP、ThinkPHP、Composer、旧 vendor、PHP 入口及 PHP 测试运行代码已移除，Go 二进制提供 HTTP、初始化、通知消费、SMTP 与二维码服务。保留 HTML/CSS/JS，支付页改用 Go html/template，页面视觉与前端行为沿用现有实现。

## 兼容约定

仅微信、PostgreSQL、数据库版本 6 保持不变，沿用所有原始导入与迁移 SQL。订单状态、金额匹配、接口路径、签名拼接和回签字段保持一致。原 `.php` 地址是 Go 路由，不再需要 PHP。旧商户与监控客户端仍可使用 MD5 / HMAC-SHA256；旧请求省略 SMTP 加密模式保留原值，旧数据库没有该项时使用 ssl。

HTTP 服务与 worker 默认在同一进程，独立 worker 命令仍可用。静态文件和 SQL 嵌入二进制，Go HTTP 服务替代 PHP-FPM / Nginx FastCGI。初始化短缓存为进程内 300 秒，数据库全局锁继续保护跨实例初始化；配置变化和失败会使缓存失效。Session 文件格式不同，升级需重新登录；保留 1440 秒闲置续期与 8 小时绝对有效期，密码哈希、交易与商户密钥不转换。运行时端口默认 28019，Docker 80 部署可映射 80:28019。PHP 运行环境统计字段保留兼容键，同时新增 Go 运行环境键，后台展示改为 Go 信息。

升级前备份并停止旧服务与消费者，再运行 `vmq init`。非正金额、重复历史订单号、重复定额码不会自动删除或合并；迁移错误回滚后需人工核对。

## 历史修复与优化对应

| 原提交 / 主题 | Go 实现与保留行为 | 回归依据 |
| --- | --- | --- |
| 42f136c 收款幂等与可靠通知 | 订单与金额占用同事务；持久化事件与 notify_job；重复事件不支付下一笔订单 | payment_events_and_queue |
| d8cb6ee 有效期、并发、IPv6 | expires_at 固定；统一事务锁；IPv4 映射地址共用预算；限额与插入原子执行 | concurrent_orders_and_ipv6_limits |
| 0c6379f 金额查询优化 | 单条 INSERT + generate_series，正数候选最多 50 个，金额降序分配 | amount_allocation_and_idempotency |
| f34cd67 商品名元数据 | product_name 独立保存，重试不能更改；历史 NULL 保留提取行为 | HTTP 回签与重试检查 |
| 03836bf 通知数据库时钟 | 领取、60 秒租约、延迟重试使用数据库时间快照；领取令牌防旧 worker 写回 | payment_events_and_queue、parallel_workers_and_stale_leases |
| cd017be 补单邮件异常隔离 | 配置/SMTP 附加邮件失败继续处理下一笔；核心状态写入错误仍上抛 | payment_events_and_queue、transaction_failure_and_notification_state_failure |
| 799f66d 原子密钥初始化 | NULL/空串才初始化，保留文本 0；RETURNING 实际保留值 | atomic_key_initialization、后台 HTTP |
| 6b298d1 补单权限与锁顺序 | 云端订单号作为凭据；有效期、等待一分钟、提交地址限额；幂等申请不更新邮箱 | supplement_permissions_and_limits |
| 00202cf 签名歧义与会话撤销 | 参数名/分隔符校验，同份参数验签和业务处理；凭据指纹、会话轮换、8 小时上限 | TestInputBoundaries、HTTP 鉴权 |
| dae452d 登录限流 | 数据库时钟、账号地址 5 次、地址 30 次、300 秒窗口；先预占后验密；失败回滚另一桶 | login_throttle_atomicity |
| ef4f24c 凭据边界与原子同步 | 密码 6–72 字节有效 UTF-8、无 NUL，首次创建后由后台验证当前密码并原子更新 | bootstrap_and_atomic_credentials、TestChangeAdminCredentials |
| 53a338c 初始化断连清理 | 事务拥有锁，回滚错误不覆盖原始异常；失败不写就绪缓存 | 初始化与迁移失败检查 |
| 364b25b、14e8b0a 环境文本 | 密码空格、true/false/on/off 凭据与后台路径按文本；Docker 引号兼容 | TestConfigurationPreservesText |
| 8f9985f 显式关闭开关 | APP_DEBUG 显式 false 不回退 APP_SHOW_ERROR；日志不输出敏感内容 | TestConfigurationPreservesText |
| be4c6de、04af879、124e128 后台列表 | 严格 BIGINT ID、分页状态排序校验；字面搜索；列表 ID 字符串避免 JS 精度损失 | TestInputBoundaries、后台 HTTP |
| 3a962ad、13d1cbd 设置与二维码 | 完整字段验证后批量保存；定额码唯一索引仲裁重复金额 | TestSettingsValidation、后台 HTTP |
| e716201、b30e533、52eaa7c 邮件 | 密码不回显、空密码保留；ssl/tls；IPv6 原地址验证；TLS 失败停止认证 | TestSMTPProtocols、后台 HTTP |
| bd51a1e、3a6afb0、4a70fc4 二维码 | 原文保留；2048 字节内容、长码模块至少 3 像素；5 MiB / 6000 边长 / 1200 万像素与解压前内存预算；逐候选缩放与中心裁剪 | TestQRContentAndLimits、frontend-qrcode |
| ce02900、f3f2954 支付页 | 模板转义；完整收款链接；剩余秒倒计时；失效停止轮询，已收款仍跳转 | 支付页 HTTP、frontend-payment |
| 17fabf6、ac65237 每日统计 | 创建时间半开区间；state>=1 计入成功；NUMERIC 累计小数；两次聚合查询 | stats 实现与统计回归 |
| d4f6f6f 后台安全 | 显式动作表、会话鉴权、POST + CSRF；页面无缓存；XSS 转义 | HTTP 鉴权、frontend-security |
| 88e8dca 设置查询优化 | 批量读写设置、减少锁内往返；网络请求在订单锁外 | Store / worker 集成检查 |
| Docker 发布修复 | 保留宿主镜像缓存检查、临时 Registry、按 digest 推送及双架构合并 | shell 语法检查与容器构建 |
| c846dc4、5331466 运行故障提示 | 会话目录创建/写入失败返回可操作的 503；初始化命令回显安全的配置/版本诊断，隐藏底层敏感数据 | session_storage_failure_is_actionable_and_recoverable、TestSafeCommandDiagnostics |
| f4acf0e、RunServer 命令 | 保留 28019 默认端口及 run 别名，恢复 -H/--host、-p/--port，检查无效选项 | TestLegacyCommandOptions、指定端口实际启动 |

框架专属修复（控制器桥接、全局中间件、伪静态、PHP 8.2 解码警告、扩展驱动等）由对应 Go 路由、HTTP 会话、纯 Go 二维码与 PostgreSQL 驱动替代。保留其最终业务行为。历史审查文档仅记录原 PHP 版，不作为当前部署步骤。

2026-10-11 再次对照 PHP 源码、锁定框架依赖及提交历史，补齐参数类型转换、multipart、旧路由、环境配置优先级、二维码格式、SMTP 与会话续期差异，详见 [Go 兼容性复核](./go-compatibility-review.md)。

后续复核修复了实际渲染支付页中的 PHP 结束标记残留、原生表单字段归一化/覆盖顺序、二维码 POST 输入来源、支付页重复查询参数、POST 退出登录、回调 panic 隔离，以及会话存储故障提示和服务命令参数。`submit.php` 恢复含有效 `pid` 的 GET 优先，否则读取原生 POST 表单的选择规则。新增渲染后 JavaScript 执行检查；测试镜像安装 Node 并在容器检查中强制执行。PHP 内置服务器的自定义 `--root` 属于被替换的运行方式：Go 使用嵌入资源，传入该选项会明确报错。

再次完整复核补齐二维码生成的错误结构、二维码识别的未就绪 JSON、支付页零编号错误，以及回调 URL 和 JSON 输入来源边界。PHP JSON 解码失败按空 POST 处理，保持签名查询参数原有行为，不将解码器的替换字符用于业务值。新增 185 条 PHP 实测对照样本，修复提交与最终检查结果见 [兼容性复核](./go-compatibility-review.md#再次全面复核请求与错误边界)。

## 验证范围

Go 测试包含原 PHP 函数生成的 12 组 MD5/HMAC 签名对照样本；输入、金额、二维码、SMTP 和真实 PostgreSQL 集成回归。集成测试只接受独立空 *_test 数据库，不读取项目 .env。SMTP 使用本地 IPv4 / IPv6 服务器和临时 CA，验证隐式 TLS、STARTTLS、两个收件人、UTF-8 正文、可信但地址不符证书、不可信证书及认证/收件人失败。商户回调通过本地注入发送器验证队列状态，不访问真实商户。

五组原 Node 前端回归继续执行，保留支付、登录、邮箱、二维码和后台安全检查。Go 构建固定 1.27.2；初次漏洞检查发现本机 1.27.1 标准库公告后升级，依据 [Go 官方发布记录](https://go.dev/doc/devel/release#go1.27.2)。

漏洞扫描未发现导入包或调用路径漏洞；仅在所依赖的 x/crypto 模块中报告未导入的 openpgp 弃用公告，实际仅使用 bcrypt。

没有发布镜像或连接业务数据库。通知保持至少一次投递，邮件仍为尽力提醒，无新增自动重发语义。AMD64 / ARM64 发布由原 Gitea 标签流程分别运行检查，当前本地运行架构为 ARM64。

## 最终验证结果

- Go 1.27.2：本机与 Linux ARM64 的完整测试、竞态检测、go vet、模块校验通过。
- 真实空 PostgreSQL 16：并发订单、队列、多 worker、限流、补单、升级与失败回滚通过。
- 本地 IPv4/IPv6 SMTP 和原五组 Node 前端回归通过。
- 完整隔离 Docker 检查通过，包含启动、worker、存活/就绪与数据库离线探针；最终源码运行镜像重新构建通过。
- Linux AMD64 与 ARM64 交叉编译通过；实际容器运行验证在 ARM64，发布流程的远端双 Runner 尚未触发。
- govulncheck 未发现实际调用路径或导入包漏洞。
