# 后台配置

## 入口与账号

后台登录路径由 `.env` 的 `ADMIN_LOGIN_PATH` 决定，默认：

```text
/ahtai
```

登录成功后进入 `{ADMIN_LOGIN_PATH}/panel`（默认 `/ahtai/panel`）。

首次创建管理员时，在部署配置里设置 `ADMIN_USERNAME` 和 `ADMIN_PASSWORD`。初始化成功后可移除这两个变量。账号和密码哈希由数据库保存，重启服务、启动通知消费者或重复执行 `govmq init` 都不会重置登录信息。`ADMIN_LOGIN_PATH` 仍由部署配置控制。

账号由 3–32 位英文字母或数字组成。密码为 6–72 字节的有效 UTF-8 文本，保留首尾空格，禁止空字节、示例占位值与常见默认密码。24 个常见汉字通常占 72 字节。

登录验证前按数据库时间预占尝试名额：同一账号与客户端地址每 5 分钟最多 5 次，同一地址的全部账号合计最多 30 次。登录成功清除该账号与地址的计数，地址总计数保留到窗口结束；并发的新尝试不会被较早的成功请求清除。超限返回 HTTP `429`、`code=-1` 和 `Retry-After` 等待秒数，拒绝请求不会延长窗口。账号或密码错误统一提示，不披露账号是否存在。

限流使用实际 `REMOTE_ADDR`，多个实例共用 PostgreSQL 计数；更换会话或伪造转发头不能绕过。经反向代理部署时，请先按 [客户端 IP](./operations-security.md#客户端-ip) 正确配置地址，否则共用代理地址的管理员会共享限额。

- 访问 `/` → `502`
- 未匹配路由 → `404`
- 未登录调用后台接口 → `{"code":-1,"msg":"未登录"}`

后台 API 路径区分大小写，格式为 `/admin/index/<action>`。后台 HTML 文件名为实现细节，不作为外部契约。

## 菜单（前端）

| 菜单 | 用途 |
| --- | --- |
| 系统设置 | 管理员账号与密码、商户 ID、密钥、微信码与限流 |
| 监控端设置 | 查看监控在线与时间 |
| 邮箱设置 | SMTP / 补单邮件 |
| MCP 服务 | 签发与撤销 MCP Bearer 令牌、配置权限范围与查看工具调用审计 |
| 订单列表 | 查询、删除、补单、清理 |
| 微信二维码 | 定额收款码 CRUD |
| Api 说明 | 对接说明页 |

## curl 登录

```bash
BASE_URL="https://pay.example.com"
COOKIE_JAR="./admin-cookie.txt"

curl -c "$COOKIE_JAR" \
  -H "X-Requested-With: XMLHttpRequest" \
  -d "user=admin" \
  -d "pass=your_admin_password" \
  "$BASE_URL/ahtai"
```

登录后先从面板读取当前会话的 CSRF 令牌。后台 POST 请求需同时提交 Cookie 和令牌。

```bash
CSRF=$(curl -fsS -b "$COOKIE_JAR" "$BASE_URL/ahtai/panel" | sed -n 's/.*name="csrf-token" content="\([^"]*\)".*/\1/p')
test -n "$CSRF"
```

## 系统设置字段

| 界面含义 | 后端键 / 请求字段 | 说明 |
| --- | --- | --- |
| 后台账号/密码 | `user` / `pass` | 独立保存，读取设置只返回账号 |
| 补单邮箱 | `email` | 收件人 |
| 支付间隔 | `time_interval` ← `timeInterval` | 秒 |
| 最大待支付数 | `pay_num` ← `payNum` | 同 IP |
| 最大补单次数 | `bd_num` ← `bdNum` | 同 IP |
| 订单有效期 | `close` | 分钟 |
| 商户 ID | `pid` | 下单必填 |
| 通讯密钥 | `key` | 不可为空 |
| 微信码 | `wxpay` | 无金额收款内容 |

### 读取设置

```text
POST /admin/index/getSettings
```

（需登录；前端系统设置页使用。）

读取设置不写库。空库初始化时生成随机通讯密钥，启动时保留已配置的非空值。

### 管理员账号与密码

在「系统设置 → 管理员账号与密码」中输入当前密码。只改账号时将两个新密码框留空，只改密码时保留原账号。也可以同时修改。请先保存其他设置，再点「保存并重新登录」。保存后所有设备的旧会话立即失效。

`POST /admin/index/changeCredentials` 要求已登录并携带 CSRF 令牌。请求正文提交 `user`、`currentPassword`、`newPassword`、`confirmPassword`。后两项须一致。验证当前密码时与登录共用尝试次数限制。账号和密码哈希在同一事务中更新，修改失败会保留原凭据。

### 保存系统设置

```text
POST /admin/index/saveSetting
```

不修改账号密码。修改 `key` 后商户与监控端必须同步更新。

保存须提交以下全部字段，验证失败时原设置保持不变：

| 字段 | 服务端校验 |
| --- | --- |
| `key` | 非空有效 UTF-8 文本，最多 1024 字节，无控制字符 |
| `pid` | `0`–`9223372036854775807` 的整数，无多余前导零 |
| `close` | `1`–`525600` 分钟的整数 |
| `timeInterval` | `0`–`86400` 秒的整数 |
| `payNum` / `bdNum` | `0`–`2147483647` 的整数，`0` 取消相应限额 |
| `wxpay` | 有效 UTF-8 文本，最多 255 字符，无控制字符；空值清除微信码 |
| `email` | 完整有效邮箱，最多 254 字节；空值清除补单提醒收件人 |

```bash
curl -b "$COOKIE_JAR" -H "X-CSRF-Token: $CSRF" \
  -d "key=your_new_communication_key" \
  -d "close=5" \
  -d "wxpay=weixin://wxpay/bizpayurl?example" \
  -d "pid=1000" \
  -d "email=admin@example.com" \
  -d "timeInterval=10" \
  -d "payNum=5" \
  -d "bdNum=3" \
  "$BASE_URL/admin/index/saveSetting"
```

### 首页汇总

```text
POST /admin/index/getMain
```

返回今日/累计订单统计与运行环境信息（Go 及 PostgreSQL 版本等）。

## 微信定额二维码

| 接口 | 说明 |
| --- | --- |
| `POST /admin/index/addPayQrcode` | `type=1`，`pay_url`，`price` |
| `GET\|POST /admin/index/getPayQrcodes` | 分页列表；**Layui：`code=0` 成功** |
| `POST /admin/index/delPayQrcode` | 按 `id` 删除 |

`delPayQrcode`、`delOrder`、`setBd` 的 `id` 必须是 `1`–`9223372036854775807` 的十进制整数，不含前导零或首尾空白。数组、小数、尾随字符、溢出以及 GET/POST 同名冲突会返回 `code=-1`，不会访问业务数据或执行操作。

上传识别二维码使用 `POST /admin/qr/decode`与 `/enQrcode` 展示，属后台前端行为。

`GET|POST /enQrcode` 的 `url` 接收原始二维码文本，客户端须将其作为一个完整参数编码；服务端不再次改写内部 URL。生成内容最多 2048 字节，须为不含控制字符的有效 UTF-8 文本，数组参数或 GET/POST 同名冲突会返回 `code=0` 的错误提示。长内容自动增加原图尺寸；该生成上限覆盖监控绑定的站点地址与密钥，不改变下列收款内容的数据库上限。

定额码金额范围为 `0.01`–`99999999.99`，最多两位小数；二维码内容须为有效 UTF-8 文本，最多 255 个字符。同金额并发保存仅一条成功，其余请求返回重复金额提示；内容超过存储上限时拒绝保存，不截断收款内容。

## 订单管理

| 接口 | 说明 |
| --- | --- |
| `GET\|POST /admin/index/getOrders` | 分页；筛选 `state`/`orderId`；**Layui：`code=0` 成功** |
| `POST /admin/index/delOrder` | 按 `id` 删除；待支付订单删除后释放金额 |
| `POST /admin/index/setBd` | 手动确认收款并将异步通知入队 |
| `POST /admin/index/delGqOrder` | 清理过期相关数据 |
| `POST /admin/index/delLastOrder` | 清理较早历史订单（约 7 天前） |

两个列表接口使用相同分页规则：`page` 默认 `1`，范围 `1`–`2147483647`；`limit` 默认 `10`，范围 `1`–`100`。仅接受无前导零、无首尾空白的十进制整数，超出范围会明确拒绝，越过末页则返回成功及空列表。

列表记录的 `id` 统一以 JSON 字符串返回，客户端操作记录时应原样传回，不要转换成 JavaScript `Number`；这样可精确支持整个 PostgreSQL BIGINT 范围。其他记录字段类型保持原有行为。

订单 `state` 可为空（全部）或 `-1`、`0`、`1`、`2`。`orderId` 最多 255 个 UTF-8 字符，无控制字符；首尾空格会去除。查询精确匹配平台或商户订单号，或按字面内容搜索订单描述，`%`、`_`、反斜杠不会作为通配符。系统仅支持微信，订单列表保留忽略旧 `type` 参数的行为。

二维码列表 `type` 默认 `1`，仅允许 `1`；`sort` 默认 `asc`，支持 `asc` / `desc`，不区分大小写。非法分页、筛选、数组或 GET/POST 同名冲突返回 `code=-1`、空 `data` 和 `count=0`，不会查询业务表。

示例：

```bash
curl -b "$COOKIE_JAR" -H "X-CSRF-Token: $CSRF" -d "page=1" -d "limit=20" -d "type=1" -d "state=0" \
  "$BASE_URL/admin/index/getOrders"

curl -b "$COOKIE_JAR" -H "X-CSRF-Token: $CSRF" -d "id=1" "$BASE_URL/admin/index/setBd"
```

## 邮箱

| 接口 | 说明 |
| --- | --- |
| `POST /admin/index/setEmail` | 保存 SMTP |
| `GET\|POST /admin/index/getEmail` | 读取 |

读取结果中的 `password` 始终为空，`passwordConfigured` 表示是否已配置凭据。保存时 `password` 留空或省略会保留原密码；传入非空值才更新。后台不会回显已保存的 SMTP 密码或授权码，端口、主机名及发件人邮箱验证通过后才一次性写入。

| 请求参数 | setting 键 |
| --- | --- |
| `host` | `e_host` |
| `port` | `e_port` |
| `encryption` | `e_encryption`：`ssl` 为隐式 TLS，`tls` 为 STARTTLS |
| `from_name` | `e_from_name` |
| `user_name` | `e_user_name` |
| `password` | `e_password` |
| `from` | `e_from` |

用于支付页补单 `/submitBd` 等邮件通知场景。

补单成功邮件在商户回调成功状态提交后尽力发送。邮件未配置、投递失败或配置读取异常时，记录通用失败日志并继续处理队列中的后续订单；邮件不会自动补发。核心通知任务状态写入失败仍向 worker 报错，以便恢复处理。

按服务商要求同时选择端口和加密方式：隐式 TLS 通常使用 465，STARTTLS 通常使用 587，实际以服务商配置为准。两种模式均验证服务器证书；STARTTLS 握手失败会停止发送，不会降级为明文认证。未设置 `e_encryption` 时继续使用原隐式 TLS；请求省略 `encryption` 时保留已保存的模式。显式空值或其他模式会被拒绝，全部字段通过验证后再原子保存。

`host` 接受主机名、IPv4 或原始 IPv6 地址，例如 `2001:db8::1`。IPv6 的方括号由发送服务在连接时添加，后台保存和读取的地址保持原文，端口仍通过 `port` 单独配置。

## MCP 令牌与审计

| 接口 | 说明 |
| --- | --- |
| `GET\|POST /admin/index/getMcpTokens` | 查看 MCP 状态、端点、允许来源、权限目录和分页令牌列表。可选 `page`（默认 1）和 `limit`（默认 100，最大 100）。有效令牌排在前面，`count` 和 `active_count` 分别为全部和有效令牌数 |
| `POST /admin/index/createMcpToken` | 签发独立 Bearer 令牌（`name`、`scopes`、`expiresIn`），明文仅返回一次 |
| `POST /admin/index/revokeMcpToken` | 按 `id` 立即撤销有效令牌 |
| `POST /admin/index/deleteMcpToken` | 按 `id` 删除已撤销/过期/失效的令牌及审计记录 |
| `GET\|POST /admin/index/getMcpAudit` | 分页查看工具调用审计（可选 `tokenId`、`page`、`limit`） |

所有 MCP 令牌管理接口均受后台登录会话与 CSRF 令牌保护，不通过 MCP 工具开放。详细协议与全部 MCP 工具见 [MCP 服务说明](./mcp.md)。
