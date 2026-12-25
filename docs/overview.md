# 项目概览

Go 免签收款系统，仅支持微信收款和 PostgreSQL。商户下单后，监控端按实际金额上报收款；服务确认订单并持久化通知任务，worker 发送商户回调。

| 目录 | 职责 |
| --- | --- |
| cmd/govmq | HTTP、初始化、通知 worker 和健康检查命令 |
| internal/merchant | 商户签名原文及签名算法 |
| internal/web | 标量参数、冲突检查和请求体解析 |
| internal/govmq | 订单、设置、鉴权、SMTP、二维码、路由和回归测试 |
| public | 保留的后台页面、支付 Go 模板、CSS 与 JS，嵌入二进制 |
| database | v8 空库安装和一次性 v7 转换，参见 [切换说明](schema-v8.md) |
| scripts | 隔离数据库、前端、容器验证 |
| .gitea | 检查与双架构标签发布 |

## 路由一览

| 路径 | 方法与用途 |
| --- | --- |
| / | 502，保留原首页约定 |
| /healthz /readyz | GET，进程存活 / 数据库就绪 |
| /ahtai /ahtai/panel | 可配置的登录与后台面板 |
| /createOrder | GET/POST，验签并创建或重试订单 |
| /getOrder /checkOrder | GET/POST，查询订单 / 已收款跳转 |
| /getState /appHeart /appPush | GET/POST，监控状态、心跳、收款事件 |
| /enQrcode | GET/POST，原内容二维码 PNG |
| /submitBd | POST，支付页补单申请 |
| /payPage/pay | 动态支付页 |
| /admin/qr/decode | POST，后台鉴权与 CSRF 后识别上传图 |
| /admin/index/* /getMenu | 原后台接口，读 GET/POST，写 POST；POST 需 CSRF |

订单状态：0 待支付，-1 已过期，2 已收款待通知，1 通知成功。有效期创建时固定；已收款订单仍可跳转。单通道订单事务使用相同 advisory lock；网络发送在锁外。

金额以分计算。在订单事务中，先关闭候选区间内的到期单，再从原金额向下查找最多 50 个正数候选，部分唯一索引保证同类型的待支付订单不能共用一个金额。重试按商户订单号、金额、商品名、回调地址和签名模式核对，不延长有效期。订单单独存储商品名。

设置批量读写、密钥原子初始化、数据库时钟通知租约与重试、登录限流及历史修复详见 [Go 重构记录](./go-migration.md)。商户与监控签名协议见各 API 文档。
