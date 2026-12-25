# 商户支付 API

用于创建支付订单、查询状态与接收异步通知。统一使用 /createOrder。

当前没有对外的关闭订单接口。超过创建时确定的截止时间，待支付订单立即按过期处理，无法再由监控上报自动确认。通知消费者每轮最多关闭 200 笔到期订单。分配实付金额前，服务还会在同一事务内关闭候选金额区间中的到期订单。

## 签名

支持：

| sign_type | 算法 |
| --- | --- |
| `MD5` | `md5(签名字符串 . 通讯密钥)` |
| `HMAC-SHA256` | `hash_hmac('sha256', 签名字符串, 通讯密钥)` |

下单必须显式传入 `sign_type`，推荐使用 `HMAC-SHA256`。

### 参数签名规则（下单 / 通知验签）

1. 参与签名的参数中**不要包含** `sign`、`sign_type`。
2. **不要剔除空字符串参数**（服务端验签不会自动排除空值）。
3. 按参数名升序（`ksort`）。
4. 拼接为 `key=value&key=value`（与 `urldecode(http_build_query($params))` 一致）。
5. 再按 `sign_type` 计算签名。

PHP 示例：

```php
function build_sign(array $params, string $key, string $signType = 'MD5'): string
{
    unset($params['sign'], $params['sign_type']);
    ksort($params);
    $plain = urldecode(http_build_query($params));
    return strtoupper($signType) === 'HMAC-SHA256'
        ? hash_hmac('sha256', $plain, $key)
        : md5($plain . $key);
}
```

### 请求参数来源

`/createOrder` 支持纯 GET、纯 POST 和无冲突的混合参数。验签与业务处理使用同一份合并参数；同名 GET/POST 值不同直接拒绝，数组参数也会被拒绝。每个来源内的字段名必须唯一。JSON 数字按原文验签，金额建议传字符串。除 `sign`、`sign_type` 外，所有实际提交的字段都参与签名。


所有参数必须为有效 UTF-8 文本，不能包含空字节。订单查询同样仅接受 GET/POST 和无冲突的标量参数；`orderId` 必须非空、最多 255 个字符且不含控制字符。畸形输入返回 `code=-1`，不会进入订单查询或数据库写入。

## 创建订单

```text
GET|POST /createOrder
```

### 请求参数

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `pid` | 是 | 商户 ID（后台「商户 ID」） |
| `type` | 是 | 固定 `wxpay` |
| `out_trade_no` | 是 | 商户订单号 |
| `money` | 是 | 金额范围为 `0.01` 至 `99999999.99`，最多两位小数 |
| `notify_url` | 是 | 异步通知 URL（公网 HTTPS，支持 1–65535 端口） |
| `return_url` | 是 | 同步跳转 URL（公网 HTTPS，支持 1–65535 端口） |
| `name` | 是 | 商品名称 |
| `sitename` | 否 | 站点名，写入订单描述 |
| `sign_type` | 是 | `MD5` 或 `HMAC-SHA256` |
| `sign` | 是 | 请求签名 |
| `isHtml` | 否 | 省略时默认为 `1`（跳转托管支付页）；`0` 返回 JSON；显式空值或其他值会被拒绝 |

### 服务端行为摘要

- 托管网页模式（`isHtml=1`）下，同一 IP 待支付订单数受 `pay_num` 限制；下单间隔受 `time_interval` 限制（有待支付单时按数量放大）。签名的服务端 JSON 模式（`isHtml=0`）不按商户服务器出口 IP 聚合限流。
- 相同标价冲突时，实际支付金额会按 0.01 递减寻找空位，最多尝试 50 个候选值，最低 0.01 元。待支付订单的 `really_price` 唯一占用金额。
- 命中定额二维码时 `isAuto=0`，否则使用 `wxpay` 无金额码且 `isAuto=1`。

### JSON 成功示例（`isHtml=0`）

```json
{
  "code": 1,
  "msg": "成功",
  "data": {
    "payId": "M202605290001",
    "orderId": "2026052912304512345",
    "payType": 1,
    "price": "10.00",
    "reallyPrice": "9.99",
    "payUrl": "weixin://...",
    "qrCode": "weixin://...",
    "isAuto": 1,
    "state": 0,
    "timeOut": "5",
    "date": 1780048245
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `payId` | 商户订单号 |
| `orderId` | 系统云端订单号 |
| `reallyPrice` | 用户应支付金额（可能已做过金额区分） |
| `qrCode` | 可直接生成微信支付二维码的内容；与兼容字段 `payUrl` 相同 |
| `isAuto` | `1` 无金额码，`0` 定额码 |
| `timeOut` | 创建时固定的超时分钟数；修改后台 `close` 只影响新订单 |

### curl 示例（GET + MD5）

```bash
BASE_URL="https://pay.example.com"
KEY="your_communication_key"
PID="1000"
OUT_TRADE_NO="M$(date +%Y%m%d%H%M%S)"

SIGN=$(php -r '
$key = $argv[1];
$params = [
    "pid" => $argv[2],
    "type" => "wxpay",
    "out_trade_no" => $argv[3],
    "money" => "10.00",
    "notify_url" => "https://merchant.example.com/pay/notify",
    "return_url" => "https://merchant.example.com/pay/return",
    "name" => "VIP会员",
    "sitename" => "测试商城",
    "isHtml" => "0",
];
ksort($params);
echo md5(urldecode(http_build_query($params)) . $key);
' "$KEY" "$PID" "$OUT_TRADE_NO")

curl -G "$BASE_URL/createOrder" \
  --data-urlencode "pid=$PID" \
  --data-urlencode "type=wxpay" \
  --data-urlencode "out_trade_no=$OUT_TRADE_NO" \
  --data-urlencode "money=10.00" \
  --data-urlencode "notify_url=https://merchant.example.com/pay/notify" \
  --data-urlencode "return_url=https://merchant.example.com/pay/return" \
  --data-urlencode "name=VIP会员" \
  --data-urlencode "sitename=测试商城" \
  --data-urlencode "isHtml=0" \
  --data-urlencode "sign_type=MD5" \
  --data-urlencode "sign=$SIGN"
```


## 查询支付状态

```text
GET|POST /checkOrder
```

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `orderId` | 是 | 云端订单号 |

收款已确认时返回 `code=1`，`data` 为带签名参数的商户 `return_url`，可直接跳转。异步通知仍由后台独立投递。

有效查询返回 `code=-1` 时，客户端根据 `reason` 判断是否继续轮询。

| `reason` | 含义 | 页面动作 |
| --- | --- | --- |
| `pending` | 订单待支付 | 在有效期内继续查询 |
| `expired` | 订单已过期 | 停止轮询并隐藏收款内容 |
| `missing` | 订单不存在或已删除 | 停止轮询并隐藏收款内容 |

输入错误或服务异常可能没有 `reason`，请单独处理。

```bash
curl -G "$BASE_URL/checkOrder" --data-urlencode "orderId=$ORDER_ID"
```

## 支付页订单信息

```text
GET|POST /getOrder
```

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `orderId` | 是 | 云端订单号 |

供系统托管支付页查询，一般商户无需直接调用；响应中的 `qrCode` 与 `payUrl` 均为二维码内容。

托管页面 `GET /payPage/pay?orderId=...` 以服务端剩余有效期启动倒计时，订单过期或被删除后停止状态轮询并隐藏收款内容；已确认收款的订单仍会查询并返回商户，即使当前时间已经超过原支付截止时间。订单号缺失或格式错误返回 HTTP 400，不存在的订单返回 HTTP 404。

## 异步通知

匹配成功后，服务端请求商户 `notify_url`（通常为带查询参数的 GET）。

| 参数 | 说明 |
| --- | --- |
| `pid` | 商户 ID |
| `type` | `wxpay` |
| `out_trade_no` | 商户订单号 |
| `notify_url` / `return_url` | 下单时传入的地址 |
| `name` | 商品名称 |
| `money` | **原始**订单金额（`price`） |
| `trade_no` | 云端订单号 |
| `trade_status` | 固定 `TRADE_SUCCESS` |
| `sign` / `sign_type` | 通知签名 |

订单的同步与异步通知 `name` 原样使用下单商品名，站点名或商品名含下划线时同样保留完整内容。相同订单号不能通过调整站点与商品名的下划线位置来改变商品名，即使组合描述不变也会拒绝。

商户处理成功后必须原样返回：

```text
success
```

未返回 `success` 时订单记为 `state=2`，可在后台手动补单。通知验签规则与上文「参数签名」相同（参与字段为通知参数表中除 `sign`/`sign_type` 外的业务字段）。

### 模拟通知 curl

```bash
MERCHANT_NOTIFY_URL="https://merchant.example.com/pay/notify"
KEY="your_communication_key"

SIGN=$(php -r '
$key = $argv[1];
$params = [
    "pid" => "1000",
    "type" => "wxpay",
    "out_trade_no" => "M202605290001",
    "notify_url" => "https://merchant.example.com/pay/notify",
    "return_url" => "https://merchant.example.com/pay/return",
    "name" => "VIP会员",
    "money" => "10.00",
    "trade_no" => "2026052912304512345",
    "trade_status" => "TRADE_SUCCESS",
];
ksort($params);
echo md5(urldecode(http_build_query($params)) . $key);
' "$KEY")

curl -G "$MERCHANT_NOTIFY_URL" \
  --data-urlencode "pid=1000" \
  --data-urlencode "type=wxpay" \
  --data-urlencode "out_trade_no=M202605290001" \
  --data-urlencode "notify_url=https://merchant.example.com/pay/notify" \
  --data-urlencode "return_url=https://merchant.example.com/pay/return" \
  --data-urlencode "name=VIP会员" \
  --data-urlencode "money=10.00" \
  --data-urlencode "trade_no=2026052912304512345" \
  --data-urlencode "trade_status=TRADE_SUCCESS" \
  --data-urlencode "sign_type=MD5" \
  --data-urlencode "sign=$SIGN"
```

## 下单与回调安全更新

补单接口 `/submitBd` 只接受 POST，参数改为支付页的云端 `orderId` 和可选 `email`（空值或 `0` 表示不填写），不再接受商户 `payId` 作为访问凭据。仅有效期内、创建至少一分钟、尚未确认收款的订单可申请；重复请求不修改邮箱、不重复发邮件。申请在事务中保存，提醒邮件采用尽力发送，SMTP 失败不撤销申请；后台依据 `send_mail=1` 核对。请保护包含云端订单号的支付链接。

- 商户接口使用未编码的 `key=value&key=value` 签名串。为避免同一签名被重新拆分为不同业务参数，参数值不能包含 `&money=`、`&notify_url=` 等业务字段边界，也不能嵌入本次请求其他顶层参数的 `&字段名=`；参数名只允许字母、数字和下划线且不能以数字开头。普通商品文本中的 `&` 及不与顶层字段重名的 URL 查询参数仍兼容。

- 相同商户 ID、订单号和业务参数重试返回原订单，不更换金额、不延长有效期。金额、商品、回调地址等冲突会被拒绝；过期订单须使用新订单号。已收款订单不会重新开放支付。
- 差额最低为 `0.01` 元，可用金额不足时返回失败。
- 回调 URL 仅允许公网 HTTPS，支持所有合法 TCP 端口（1–65535，省略时使用 443），不支持用户信息、片段、内网主机或跳转。回调发送时重新验证 DNS 并固定目标 IP。
- 商户通知由持久化队列投递，要求响应 HTTP 2xx 且正文为 `success`。失败从 30 秒开始指数退避，最多自动尝试 8 次；后台补单可重试耗尽的通知任务。
- 通知任务的到期判断、60 秒领取租约、退避期限和更新时间统一使用 PostgreSQL 时钟，多个 worker 共用同一计时依据。有效租约不会被较快的 worker 提前抢走，过期租约可由其他 worker 恢复。
- 通知采用至少一次投递，商户必须按 `trade_no` 幂等处理，避免超时或 worker 恢复时重复发货。
