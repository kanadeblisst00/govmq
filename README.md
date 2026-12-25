# govmq（V免签 Go 版）

`govmq` 是开源项目 [szvone/vmqphp（V免签 PHP 版）](https://github.com/szvone/vmqphp) 的 **Go + PostgreSQL 重写与深度优化版本**，一套开源免费的个人微信免签约即时到账收款系统。

项目保留了 V免签简单直接的个人收款流程与易支付/码支付风格商户对接协议，同时彻底脱离 PHP 运行环境与 MyISAM 数据表，在**单二进制部署、高并发防撞单、持久化异步回调、全链路安全防护、收银台/后台体验**以及 **AI Agent（MCP）自动化运维**等方面进行了系统性重塑。

> **使用前请注意以下边界（与原版的主要差异）：**
> - **仅支持微信收款**：当前固定使用 `type=wxpay`，不包含支付宝通道。
> - **数据库仅支持 PostgreSQL**：不再支持 MySQL，依赖 PostgreSQL 事务、行锁与部分唯一索引保障并发账务安全。
> - **监控端需使用 v2 协议**：要求 `HMAC-SHA256` 签名与稳定 `event_id`，不兼容旧版无事件编号的 MD5 上报。
> - **商户回调仅允许公网 HTTPS**：`notify_url` 与 `return_url` 必须为公网 HTTPS 地址（支持 `1-65535` 端口），禁止 HTTP、内网地址及重定向。

---

## 目录

- [相对原版 `szvone/vmqphp` 优化了什么](#相对原版-szvonevmqphp-优化了什么)
- [新增了哪些功能](#新增了哪些功能)
- [如何部署](#如何部署)
  - [环境准备](#1-环境准备)
  - [准备 `.env` 配置文件](#2-准备-env-配置文件)
  - [方式一：Docker 部署（推荐）](#3-方式一docker-部署推荐)
  - [方式二：源码编译运行](#4-方式二源码编译运行)
  - [配置 HTTPS 反向代理（Nginx）](#5-配置-https-反向代理nginx)
  - [已有旧版本数据库升级提示](#6-已有旧版本数据库升级提示)
- [如何使用](#如何使用)
  - [1. 登录后台并完成基础配置](#1-登录后台并完成基础配置)
  - [2. 绑定微信收款监控端](#2-绑定微信收款监控端)
  - [3. 商户业务系统对接（下单与收款通知）](#3-商户业务系统对接下单与收款通知)
  - [4. 日常运营：订单管理、补单与清理](#4-日常运营订单管理补单与清理)
  - [5. 接入 AI Agent（MCP 服务）](#5-接入-ai-agentmcp-服务)
- [常用命令与开发验证](#常用命令与开发验证)
- [详细文档索引](#详细文档索引)
- [开源与安全](#开源与安全)

---

## 相对原版 `szvone/vmqphp` 优化了什么

### 一眼看懂核心对比

| 对比维度 | 原版 `szvone/vmqphp` | 本项目 `govmq` |
| --- | --- | --- |
| **运行栈与部署** | PHP + ThinkPHP 5 + MySQL + 宝塔/Nginx/PHP-FPM + 伪静态 + 手动导 SQL | **单一 Go 二进制**（前端静态资源与 SQL 均内置），原生支持非 root 双架构 Docker（AMD64/ARM64），启动自动初始化空库 |
| **数据库与金额精度** | MySQL MyISAM（无事务）+ `double` 浮点金额 + 临时表占金额 | **PostgreSQL 强事务** + `NUMERIC(10,2)` 精确十进制金额 + 待支付部分唯一索引，彻底消除浮点误差与并发撞单 |
| **并发差额分配** | 易受并发竞争和超时清理滞后影响 | 事务内先释放候选区间过期单，再向下步进 `0.01` 元自动分配唯一实付金额（最多 50 个候选，最低 `0.01` 元）；有效期创建即锁定 |
| **收款匹配与去重** | 简单 MD5 校验，重复上报或超时重试可能误核销下一笔同金额订单 | **监控 v2 协议**（`HMAC-SHA256` + 5 分钟时间窗 + 路径绑定 + 稳定 `event_id` 永久去重），未匹配事件同样留痕，绝不误核销新单 |
| **商户异步通知** | 同步直连请求，商户超时或抖动即掉单 | **持久化异步通知队列**（`notify_job`），内置 Worker 自动按指数退避重试（30 秒起，最多 8 次），支持独立多 Worker 水平扩展 |
| **签名与回调安全** | 仅支持 MD5，易出现参数拼接歧义，回调缺少 SSRF 防护 | 兼容 `MD5` 并推荐 **`HMAC-SHA256`**；严格校验参数边界；回调仅放行公网 HTTPS，发送前校验全部 DNS 并固定 IP、禁重定向 |
| **后台安全体系** | 默认弱口令 `admin/admin`，缺少防爆破与反代 IP 治理 | 强制拒绝常见弱口令/占位密码；数据库时钟登录防爆破限流；会话轮换与过期自动回收；全写接口 CSRF 防护；支持 `TRUSTED_PROXY_CIDRS` |
| **收银台与后台界面** | 传统旧版样式 | 全新浅绿色现代金融风格 UI 与移动端适配；一键保存收款码并自动复制实付金额；后台上传码图支持浏览器/服务端自动识别 |
| **自动化与 AI 集成** | 无 | 内置 **Streamable HTTP MCP 服务**，支持多令牌细粒度授权、完整审计与 29 个全业务工具 |

### 重点优化展开

1. **开箱即用的轻量部署与健康运维**
   - 无需配置 PHP、Composer、FastCGI 或 ThinkPHP 伪静态规则，二进制文件直接托管所有页面与 API，反代只需原样转发流量即可。
   - 提供 `/healthz`（进程存活）与 `/readyz`（数据库连接与迁移版本就绪）两个标准探针接口；数据库短暂离线时 HTTP 服务不崩溃，后台任务会在数据库恢复后自动续跑。

2. **更稳健的资金与订单状态一致性**
   - **同单号幂等重试**：相同商户 ID、订单号与业务参数重复下单会返回原订单，不会更换实付金额或延长有效期；若参数篡改则直接拒绝，已支付订单不会重新开放支付。
   - **不丢商品名**：独立存储 `product_name`，即便站点名或商品名包含下划线 `_`，同步跳转与异步通知也会原样准确回传。
   - **锁外网络请求**：通知投递与邮件发送均在数据库事务锁外执行，避免慢商户拖慢新订单创建。

3. **更扎实的安全与隐私保护**
   - **客户端真实 IP 识别**：支持 IPv4 与 IPv6 统一限流；配合 `TRUSTED_PROXY_CIDRS` 仅信任指定反代网段的 `X-Forwarded-For`，伪造请求头无法绕过限流。
   - **敏感信息不泄露**：HTTP 响应永不回显内部异常堆栈，日志脱敏并通过 `X-Request-ID` 关联排错；SMTP 密码永不回显；监控绑定二维码由受会话保护的接口生成，避免通讯密钥进入浏览器历史或访问日志。

4. **更顺手的收款码识别与支付体验**
   - 后台上传默认微信码或定额码时，支持 PNG、JPEG、GIF、WebP、BMP、AVIF、WBMP 等常见格式，先在浏览器尝试解析，失败自动由服务端纯 Go 解码器（支持缩放与中心裁剪）兜底识别。
   - 支付页按服务端剩余秒数精准倒计时，订单过期或被删除立即停止轮询并隐藏码图；已完成支付的订单即便超过原截止时间仍可正常跳回商户页。

---

## 新增了哪些功能

1. **内置公开 Streamable HTTP MCP 服务（AI Agent 接入）**
   - 默认在 `/mcp` 提供无状态 Streamable HTTP MCP 服务端（可用 `MCP_ENABLED=false` 关闭），提供 **29 个全业务工具**，覆盖数据总览、健康检查、订单全生命周期、定额收款码管理与编解码、系统与 SMTP 配置、监控状态/收款推送、通知队列管理等场景。
   - 后台新增「**MCP 服务**」管理页：支持签发独立 Bearer 令牌（最多 20 个有效令牌，数据库仅存 SHA-256 哈希，明文仅展示一次）、按模块与 `read`/`write`/`delete` 细粒度授权、设置有效期（1 天至 365 天或永久）、实时撤销，以及按令牌筛选查看完整的工具调用审计日志。
   - 严格的权限隔离：修改管理员账号密码与管理 MCP 令牌**仅限后台页面操作**，不向 MCP 暴露；一旦修改管理员账号或密码，所有已有 MCP 令牌立即失效。

2. **访客自助补单申请与 SMTP 邮件提醒**
   - 用户在收银台付款后若未及时跳转，可在订单有效期内（创建满 1 分钟后）点击「提交补单核实」并选填联系邮箱；支持按客户端 IP 限制单 IP 待处理补单次数（`bd_num`），防止恶意刷单。
   - 后台「邮箱设置」支持配置外部 SMTP（兼容隐式 TLS / 465 与 STARTTLS / 587，严格校验证书，支持 IPv4/IPv6 地址），管理员补单确认且商户回调成功后尽力向留邮访客发送补单成功通知邮件，邮件投递异常不会影响核心订单与通知状态。

3. **后台在线修改管理员账号和密码**
   - `ADMIN_USERNAME` 与 `ADMIN_PASSWORD` 仅在空库首次创建管理员时读取，此后账号与 bcrypt 密码哈希保存在数据库中，重启服务或重新初始化不会覆盖。
   - 管理员可随时在后台「系统设置 → 管理员账号与密码」验证当前密码后修改账号或密码，修改成功后所有设备的旧登录会话与已有 MCP 令牌立即失效。

4. **多维度风控防占单限流**
   - 支持在后台灵活配置：下单冷却间隔（`timeInterval`，存在待支付订单时按笔数放大）、单 IP 最大待支付订单数（`payNum`）、单 IP 最大补单次数（`bdNum`），填 `0` 表示不限制。
   - 智能区分场景：限流仅作用于托管网页下单（`isHtml=1`），服务端签名调用的 JSON 模式（`isHtml=0`）不按商户服务器出口 IP 聚合限流，避免误伤正常商户。

5. **收银台移动端快捷付款与本地语音播报**
   - 手机端访问收银台时提供「保存收款码并复制实付金额」一键按钮，降低手动输错金额的概率。
   - 内置浏览器本地中文语音播报金额能力（默认关闭，可通过设置项 `pay_voice=1` 或 MCP `settings_save` 开启），仅调用本地语音合成引擎，不向第三方云端泄露交易金额。

6. **独立可扩展的通知 Worker**
   - `govmq serve` 默认已内置通知投递与过期清理循环；高负载或容器编排场景下，也可额外运行 `govmq notify:work`（或单次执行 `govmq notify:work --once`），多实例通过 PostgreSQL 行锁与 60 秒租约令牌安全协同，不重复抢单。

---

## 如何部署

### 1. 环境准备

- **数据库**：PostgreSQL（推荐 16+），提前准备好有建库/建表权限的账号或新建空库（例如 `govmq`）。
- **运行环境**（二选一）：
  - **Docker**（推荐，镜像内自带运行环境与健康检查）；
  - **Go 1.27.5+**（源码编译单二进制直接运行）。
- **域名与 HTTPS**：生产环境强烈建议使用 Nginx / Caddy 等反向代理对外提供 HTTPS 服务。

### 2. 准备 `.env` 配置文件

先复制示例配置：

```bash
cp .env.example .env
```

编辑 `.env`，填写 PostgreSQL 连接信息与首次初始化用的管理员凭据：

```dotenv
# PostgreSQL 连接信息（必填）
DATABASE_HOSTNAME=127.0.0.1
DATABASE_DATABASE=govmq
DATABASE_USERNAME=postgres
DATABASE_PASSWORD=your_db_password
DATABASE_HOSTPORT=5432
DATABASE_CHARSET=utf8
DATABASE_SSLMODE=prefer

# 首次创建管理员时必填，初始化成功后可从配置中移除；后续请在后台修改
# 账号：3-32 位字母或数字；密码：6-72 字节强密码（禁止 123456/admin123/change_me 等弱口令）
ADMIN_USERNAME=admin
ADMIN_PASSWORD=ReplaceWithAStrongRandomPassword!
ADMIN_LOGIN_PATH=/ahtai

# 生产环境通过 HTTPS 访问保持 true；仅本机 HTTP 调试时设为 false
COOKIE_SECURE=true
APP_DEBUG=false

# 反向代理来源网段（容器部署请按实际代理源 IP 网段填写，避免访客共用代理 IP 限流）
TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128

LISTEN_ADDR=0.0.0.0:28019
RUNTIME_DIR=runtime

# MCP 服务开关（默认开启，端点固定为 /mcp）
MCP_ENABLED=true
# 仅浏览器跨域调用 MCP 时填精确来源（逗号分隔，如 https://agent.example.com）；原生客户端留空即可
MCP_ALLOWED_ORIGINS=
```

> **配置注意事项：**
> - `.env` 中显式出现的配置项**优先于**同名系统环境变量；若密码首尾包含空格，请用引号包裹（如 `DATABASE_PASSWORD=" my pass "`）。
> - `ADMIN_LOGIN_PATH` 可自定义为任意不冲突路径（如 `/my-admin-panel`），避免后台入口暴露。

### 3. 方式一：Docker 部署（推荐）

镜像以非 root 用户（UID/GID `1000:1000`）运行，静态资源与建表 SQL 已打入镜像，`.env` 不会进入镜像。

```bash
# 1. 本地构建镜像（国内网络可加 --build-arg GOPROXY=https://goproxy.cn,direct）
docker build -t govmq:latest .

# 2. 创建持久化会话目录并授予容器用户（1000:1000）写权限
mkdir -p runtime
sudo chown -R 1000:1000 runtime

# 3. 启动容器（空库会在启动时自动建表并创建管理员，同时内置通知 Worker）
docker run -d \
  --name govmq \
  --restart unless-stopped \
  --env-file .env \
  -v "$PWD/runtime:/app/runtime" \
  -p 28019:28019 \
  govmq:latest
```

验证服务存活与数据库就绪：

```bash
curl --fail http://127.0.0.1:28019/healthz
curl --fail http://127.0.0.1:28019/readyz
```

> 若宿主机 PostgreSQL 运行在本机且容器无法访问 `127.0.0.1`，请将 `DATABASE_HOSTNAME` 改为数据库容器名（加入同一 Docker 网络）或宿主机内网地址。

### 4. 方式二：源码编译运行

```bash
# 编译单一可执行文件
go build -o bin/govmq ./cmd/govmq

# 首次初始化数据库表结构与管理员账号
./bin/govmq init

# 启动服务（默认监听 0.0.0.0:28019，并内置异步通知与清理 Worker）
./bin/govmq serve
```

如需临时覆盖监听地址或端口，可使用 `./bin/govmq serve -H 127.0.0.1 -p 28019`；如需将通知投递拆分为独立进程，可运行 `./bin/govmq notify:work`。

### 5. 配置 HTTPS 反向代理（Nginx）

生产环境建议仅让 `govmq` 监听本机回环或内网端口，通过 Nginx 暴露 443 端口：

```nginx
server {
    listen 443 ssl;
    server_name pay.example.com;

    ssl_certificate     /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:28019;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $remote_addr;
    }
}
```

请确保 `.env` 中 `COOKIE_SECURE=true` 且 `TRUSTED_PROXY_CIDRS` 包含反向代理连接 `govmq` 时的真实来源 IP/网段（本机 Nginx 为 `127.0.0.1/32,::1/128`）。更多代理与安全细节见 [运维与安全](docs/operations-security.md)。

### 6. 已有旧版本数据库升级提示

- **全新安装**：启动服务或执行 `govmq init` 自动创建最新的 **v9** 表结构。
- **已有 v8 数据库**：启动服务或执行 `govmq init` 会自动平滑增量升级至 v9（新增 `mcp_token` 与 `mcp_audit` 表），不影响已有交易数据与管理员账号。
- **已有 v6 / v7 数据库**：**请先停写并备份数据库**，参考 [数据库转换与回退指南](docs/schema-v8.md) 演练核对后，再单独执行 `govmq init` 完成转换。

---

## 如何使用

### 1. 登录后台并完成基础配置

1. 打开浏览器访问后台登录入口：`https://你的域名/ahtai`（如修改了 `ADMIN_LOGIN_PATH`，请使用对应路径）。
   > **提示**：直接访问站点根路径 `/` 会返回 HTTP `502`，这是系统保留的隐藏入口约定，**并非部署异常**。
2. 使用初始化的管理员账号密码登录，进入左侧「**系统设置**」：
   - **商户 ID（`pid`）**：设置一个数字 ID（例如 `1000`），商户对接下单时需传入相同值。
   - **通讯密钥（`key`）**：空库初始化时已自动生成随机密钥，也可替换为自定义高强度密钥；**修改后需同步更新商户网站与监控端**。
   - **订单有效期（`close`）**：单位分钟，建议 `5`。
   - **默认无金额微信收款码（`wxpay`）**：上传微信「二维码收款」保存的无固定金额收款码，系统会自动识别收款链接并重新渲染标准码图。
   - **风控限流与补单邮箱**（按需配置）：设置下单冷却间隔、单 IP 待付上限、单 IP 补单上限与接收补单通知的邮箱。
   - 点击「保存商户与微信收款配置」。
3. **（可选）上传定额微信收款码**：进入左侧「**微信二维码**」，为常用商品价格（如 `9.90`、`19.90`、`99.00`）预先上传微信定额收款码。下单命中定额码时用户扫码无需手动输金额；未命中时自动回退至无金额码。
4. **（可选）配置补单提醒邮件**：进入左侧「**邮箱设置**」，填写 SMTP 服务器、端口、加密模式（`465` 通常选隐式 TLS，`587` 通常选 STARTTLS）及账号授权码。
5. **（推荐）管理后台凭据**：初始化完成后可从 `.env` 中移除 `ADMIN_USERNAME` 和 `ADMIN_PASSWORD`，后续如需改密直接在「系统设置 → 管理员账号与密码」中操作。

### 2. 绑定微信收款监控端

V免签依赖运行在手机或常驻设备上的微信收款监控端监听到账通知并回传给 `govmq`：

1. 进入后台「**监控端设置**」，可查看实时在线状态（`jkstate`，超过 60 秒无心跳判定离线）、最后心跳时间与最后收款时间。
2. 使用支持 **govmq 监控 v2 协议** 的监控端 App 扫描页面上的「扫码快速绑定」二维码，或复制下方 `host/key` 凭证串手动填入。
3. 请确保监控设备系统时间准确（与服务器时间误差不超过 **5 分钟**），并授予通知读取与后台常驻权限。

如果你正在自行编写或适配监控端，所有监控接口（`/appHeart`、`/getState`、`/appPush`）均须使用 **v2 协议**：
- 必传 `sign_version=2`、`sign_type=HMAC-SHA256`、`t`（10 位秒或 13 位毫秒时间戳）和 `sign`。
- 使用后台通讯密钥对紧凑 JSON 字符串数组（UTF-8、无空格）计算 HMAC-SHA256 小写十六进制摘要：
  - 心跳：`["govmq-monitor","2","/appHeart","时间戳"]`
  - 状态：`["govmq-monitor","2","/getState","时间戳"]`
  - 收款：`["govmq-monitor","2","/appPush","时间戳","1","原始金额","订单备注或空串","event_id"]`
- 每笔真实微信收款必须携带稳定的唯一 `event_id`；网络超时重试时沿用原 `event_id` 即可安全幂等重试。完整说明与 Python 示例见 [监控端 API](docs/monitor-api.md)。

### 3. 商户业务系统对接（下单与收款通知）

#### 支付完整流程

1. 商户服务端按签名规则调用 `/createOrder` 创建微信支付订单；
2. 引导用户进入内置托管收银台（`isHtml=1`）或使用接口返回的 `qrCode` 与 `reallyPrice` 自行展示收款码（`isHtml=0`）；
3. 用户微信扫码按**实付金额（`reallyPrice`）**完成付款；
4. 监控端捕获收款推送到 `/appPush`，服务端核对实付金额并原子入队异步通知；
5. 服务端后台 Worker 向商户 `notify_url` 发起带签名的 GET 回调；商户验签并按 `trade_no` 幂等发货后，返回纯文本 **`success`**；
6. 托管收银台轮询检测到收款确认，自动跳转到带签名的商户 `return_url`。

#### 签名规则（下单与回调验签通用）

1. 剔除 `sign` 与 `sign_type`（**不要剔除空字符串参数**）；
2. 将剩余参数按参数名 ASCII 升序排序，拼接为 `k1=v1&k2=v2`；
3. 计算签名：
   - **`HMAC-SHA256`（推荐）**：`hmac_sha256(拼接串, 通讯密钥)`（小写十六进制）
   - **`MD5`（兼容旧版）**：`md5(拼接串 + 通讯密钥)`（小写十六进制）

#### 创建订单接口：`GET|POST /createOrder`

| 核心参数 | 必填 | 说明 |
| --- | --- | --- |
| `pid` | 是 | 后台配置的商户 ID |
| `type` | 是 | 固定传 `wxpay` |
| `out_trade_no` | 是 | 商户唯一订单号（最长 255 字符） |
| `money` | 是 | 订单金额，范围 `0.01` 至 `99999999.99`，最多两位小数 |
| `notify_url` | 是 | 异步回调地址（必须为公网 HTTPS） |
| `return_url` | 是 | 支付完成同步跳转地址（必须为公网 HTTPS） |
| `name` | 是 | 商品名称 |
| `sitename` | 否 | 站点名称 |
| `isHtml` | 否 | 默认 `1`（302 跳转托管收银台）；传 `0` 返回 JSON（含 `orderId`、`reallyPrice`、`qrCode`、`isAuto`、`timeOut`） |
| `sign_type` | 是 | `HMAC-SHA256`（推荐）或 `MD5` |
| `sign` | 是 | 请求签名 |

#### 异步通知与状态查询要点

- **异步通知（`notify_url`）**：服务端回调参数包含 `pid`、`type`、`out_trade_no`、`notify_url`、`return_url`、`name`、`money`（订单**原始**金额）、`trade_no`（云端订单号）、`trade_status`（固定 `TRADE_SUCCESS`）、`sign`、`sign_type`。商户验签通过后必须原样输出纯文本 `success`；因队列采用**至少一次投递**语义，请务必按 `trade_no` 做幂等处理。
- **主动查单（`/checkOrder?orderId=...`）**：已收款时返回 `code=1` 和带签名的跳转 URL；未完成时返回 `code=-1` 与 `reason`（`pending` / `expired` / `missing`）。

后台左侧「**Api 说明**」页和 [商户支付 API 文档](docs/merchant-api.md) 提供了完整的 PHP / curl 请求与验签示例代码。

### 4. 日常运营：订单管理、补单与清理

- 进入后台「**订单列表**」可按状态或关键字（商户单号、云端单号、订单参数）检索流水，查看原定金额与差额分配后的实付金额：
  - `待支付 (0)`：等待用户扫码，占用当前实付金额；删除后会立即释放金额。
  - `已收款，通知未完成 (2)`：已确认收款但商户回调尚未返回 `success`（会显示通知队列状态 `待通知`/`通知中`/`通知失败`）；若 8 次自动重试耗尽，可点「补单」手动重新推送通知。
  - `完成 (1)`：收款确认且商户异步通知已成功返回 `success`。
  - `已过期 (-1)`：超过有效期未付款，金额已释放。
- 若用户付错金额或漏监听并提交了补单申请，核实微信实际到账后，在订单行点击「**补单**」即可手动确认收款并触发商户通知（若访客留了邮箱且已配 SMTP，回调成功后将发送提醒邮件）。
- 顶部工具栏支持一键分批（每批最多 200 笔）清理「已过期订单」或「7 天前已过期/已完成的历史订单」。

### 5. 接入 AI Agent（MCP 服务）

如果你希望通过 Claude、Cursor、Antigravity 等支持 Streamable HTTP 的 AI 客户端安全地查询营收、排查掉单、核对收款事件或管理收款码：

1. 登录后台进入「**MCP 服务**」，确认服务状态为已启用并复制接入端点（如 `https://pay.example.com/mcp`）。
2. 点击「**签发令牌**」，填写令牌名称、选择有效期，并勾选最小必要权限（例如日常只查数据选「全部只读」，或按模块精确勾选 `stats:read`、`orders:read`、`orders:write` 等）。
3. 立即复制保存仅展示一次的明文令牌（`mcp_...`）。
4. 在你的 MCP 客户端中添加配置（后台「接入配置」弹框也会自动生成对应片段）：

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

5. 随时可在后台「调用审计」查看每个令牌的工具调用记录（仅记录操作元数据，不记录敏感参数），并可一键撤销不再使用的令牌。

全部 29 个工具清单与权限范围见 [MCP 服务说明](docs/mcp.md)。

---

## 常用命令与开发验证

### CLI 命令一览

| 命令 | 说明 |
| --- | --- |
| `govmq serve [-H 主机] [-p 端口]`（别名 `run`） | 启动 HTTP 服务与内置通知/清理 Worker（默认命令） |
| `govmq init`（别名 `app:init`） | 校验配置、初始化或升级数据库结构并在空库首次创建管理员 |
| `govmq notify:work [--once]`（别名 `worker`） | 独立运行异步通知与维护清理 Worker；加 `--once` 处理一轮后退出 |
| `govmq healthcheck` | 探测 `/healthz` 存活状态（自动从 `LISTEN_ADDR` 推导端口，可用 `HEALTHCHECK_ADDR` 覆盖） |

### 测试与本地验证

```bash
# 单元测试与静态检查
go test ./...
go vet ./...

# 真实 PostgreSQL 集成与竞态测试（须使用独立空库，库名以 _test 结尾，不读取项目 .env）
VMQ_TEST_DSN='postgres://postgres:password@127.0.0.1:5432/govmq_test?sslmode=disable' \
  go test -race ./...

# 完整隔离容器、数据库与前端回归检查（需本机 Docker 与 Node.js）
bash scripts/check.sh
```

> 隔离容器检查会复用基础镜像 `golang:1.27.2-alpine`、`alpine:3.23`、`postgres:16-alpine`（构建期通过 `GOTOOLCHAIN=auto` 自动获取并校验 Go 1.27.5 工具链），缺失时可先运行 `bash scripts/prepare-images.sh` 预拉取。版本标签发布工作流（`.gitea/workflows/docker-release.yml`）支持 AMD64 / ARM64 双架构分别验证并合并多架构清单，默认从当前 Gitea 实例地址与仓库名推导镜像路径，也可在仓库 Variables 中通过 `CONTAINER_REGISTRY` 和 `IMAGE_NAME` 覆盖。

---

## 详细文档索引

| 文档 | 内容 |
| --- | --- |
| [系统文档总览](docs/README.md) | 全部文档导航、返回码与接口约定 |
| [项目概览](docs/overview.md) | 目录职责、完整路由表、订单状态与金额分配机制 |
| [安装部署](docs/installation.md) | 环境变量全表、自动初始化、健康探针与会话清理 |
| [后台配置](docs/admin-settings.md) | 后台菜单、凭据修改、系统设置、定额码、订单与 SMTP 接口 |
| [商户支付 API](docs/merchant-api.md) | 下单、查单、异步通知、签名规则、安全约束与示例 |
| [监控端 API](docs/monitor-api.md) | v2 签名协议、心跳、状态查询、收款推送与幂等去重 |
| [MCP 服务说明](docs/mcp.md) | `/mcp` 端点、安全边界、Scopes 权限与 29 个工具详解 |
| [数据库结构](docs/database.md) | v9 全表字段说明、索引设计与事务通知机制 |
| [数据库转换与回退](docs/schema-v8.md) | 从旧版 v6/v7 升级至 v8/v9 的停写演练、核账与回退脚本 |
| [运维与安全](docs/operations-security.md) | Nginx 反向代理、可信网段、回调防护、日志脱敏与探针 |
| [故障排查](docs/troubleshooting.md) | 502/503、登录会话、CSRF、回调失败与二维码识别排查 |
| [Go 重构记录](docs/go-migration.md) | 与原 PHP 版本的兼容说明及历史修复对应关系 |

---

## 开源与安全

- **开源协议**：本项目基于 [MIT License](LICENSE) 开源；嵌入的前端静态资源与第三方依赖许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
- **安全策略**：如发现安全漏洞请通过私密渠道反馈，勿在公开 Issue 中披露，详见 [SECURITY.md](SECURITY.md)。
- **参与贡献**：欢迎提交 Issue 与 Pull Request，开发规范与测试方式见 [CONTRIBUTING.md](CONTRIBUTING.md)。
