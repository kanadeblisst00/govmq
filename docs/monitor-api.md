# 监控端 API

监控端向服务端上报在线状态与实际收款金额，供订单匹配使用。通讯密钥为后台「通讯密钥」`key`。

## 监控协议 v2

所有监控接口必须传入 `sign_version=2`，使用 `sign_type=HMAC-SHA256`。
签名载荷是紧凑 JSON 字符串数组，字段顺序固定，UTF-8 编码，不带空格或换行：

```text
心跳：["govmq-monitor","2","/appHeart","时间戳"]
状态：["govmq-monitor","2","/getState","时间戳"]
收款：["govmq-monitor","2","/appPush","时间戳","1","原始金额","订单备注或空串","event_id"]
```

以上所有字段都是字符串。收款 `event_id` 必填，须为真实交易的稳定唯一编号；重试沿用同一编号。
所有 v2 接口校验五分钟时间窗，支持 10 位秒或 13 位毫秒时间戳。接口路径也在签名内，心跳签名不能用于状态查询。
例如 Python 客户端：

```python
import hashlib, hmac, json, time

params = {"sign_version": "2", "sign_type": "HMAC-SHA256", "type": "1",
          "price": "10.01", "t": str(int(time.time())),
          "transMemo": "", "event_id": "stable-wechat-transaction-id"}
fields = ["govmq-monitor", "2", "/appPush", params["t"], params["type"],
          params["price"], params["transMemo"], params["event_id"]]
payload = json.dumps(fields, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
params["sign"] = hmac.new(key.encode("utf-8"), payload, hashlib.sha256).hexdigest()
# 用 HTTPS POST 表单或 JSON 发送 params；不要把密钥或签名请求写入访问日志。
```

## 接口与重试

三条接口均支持 GET 和 POST，建议使用 HTTPS POST。签名为小写十六进制。响应字段为 code、msg 和 data，成功时 code 为 1，业务错误为 -1。

- /appHeart 记录最近心跳并标记在线。/getState 返回 lastheart、lastpay 和 jkstate。超过 60 秒未收到心跳则显示离线。
- /appPush 只接受 type=1。price 必须为 0.01 至 99999999.99 的十进制金额，最多两位小数。transMemo 为空或 1 至 18 位正整数订单主键。event_id 长 1 至 128 个字符，可使用英文字母、数字、下划线、点、冒号和连字符。
- 按 event_id 永久去重，按分核对实收金额并核对备注。重试可更新 t 并重新签名，10 和 10.00 等价。事件编号相同但金额或备注不同会被拒绝。首次未匹配也保存回执，重试不会匹配新订单。
- 首次匹配时确认订单并原子入队，通知最多自动投递 8 次。网络超时后重试必须沿用原 event_id。部署前确认所有上报端均使用 v2。
