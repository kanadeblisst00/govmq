# 隔离支付自动回跳验收

本夹具验证浏览器真实下单、未支付查询、模拟签名收款、异步通知、失败重试，以及支付页面自然跳回商户并验签。全部账号、密钥、订单和收款事件都是合成数据，不发生真实付款。

## 远端隔离环境

将本目录的 Python 源码放在同一目录，在具有既有 Docker 环境的测试机器执行：

```sh
VMQ_PAYMENT_LAB_ROOT=/tmp/govmq-payment-return-run \
VMQ_PAYMENT_IMAGE=govmq:76d6827 python3 setup.py
```

应用镜像由调用者明确指定；另外需已缓存 `postgres:16`、`python:3.12-slim-bookworm`，脚本不下载或安装环境。每轮使用新的 `VMQ_PAYMENT_LAB_ROOT`，避免覆盖保留的测试证据。

脚本创建固定名称 `govmq-dns-return-1012-{app,db,merchant}`、标签 `govmq.dns-return=1012` 和 `--internal` 网络 `govmq-dns-return-1012-net`；发现同名资源会停止。专用子网为 `8.254.252.0/29`，只用于内部网络中的回调校验测试，不对外路由。应用为 `8.254.252.4:28019`，商户为 `8.254.252.2:80`，数据库独立且使用匿名卷。没有发布远端宿主机端口，也没有连接正式数据库。

## 浏览器访问与测试域名路由

通过 SSH 本地端口转发创建两个仅监听 `127.0.0.1` 的通道：

| 本地端口 | 隔离容器目标 |
| --- | --- |
| 28151 | `8.254.252.4:28019` |
| 28152 | `8.254.252.2:80` |

商户返回地址使用 `http://govmq-return-1012.127.0.0.1.nip.io/return/{success,retry}`。它必须通过本机 80 端口到达隔离商户。已有默认代理规则可能将回环域名发送到代理服务器的回环地址；如果本机启用了 TUN / fake-IP 规则代理，可在测试期间于规则最前面临时添加**这一条精确直连规则**：

```yaml
- DOMAIN,govmq-return-1012.127.0.0.1.nip.io,DIRECT
```

fake-IP 解析结果本身不代表故障。先比较普通请求和 `curl --resolve govmq-return-1012.127.0.0.1.nip.io:80:127.0.0.1` 的 `/health` 响应，再核验精确直连后的结果；均应返回 `isolated-merchant`。保留 TUN、DNS 接管、其他代理规则和节点选择；测试结束移除临时规则。应用的回调安全检查不作修改。

`proxy/main.go` 提供固定上游、限定 Host 和返回路径的反向代理，完整保留签名查询串；它不会重定向到另一个浏览器地址。可复用本机缓存的 Go 镜像构建和运行：

```sh
fixture_dir="$PWD"
mkdir -p /tmp/govmq-return-build
docker run --rm --pull=never --network=none \
  -e GO111MODULE=off -e GOCACHE=/tmp/gocache \
  -v "$fixture_dir/proxy:/src:ro" -v /tmp/govmq-return-build:/out \
  golang:1.27.2-alpine go build -o /out/router /src/main.go
docker run -d --pull=never --name govmq-dns-return-router-1012 \
  --label govmq.dns-return=1012 --read-only --cap-drop=ALL \
  --security-opt no-new-privileges --user 1000:1000 \
  -p 127.0.0.1:80:8080 \
  -e MERCHANT_HOST=govmq-return-1012.127.0.0.1.nip.io \
  -e MERCHANT_UPSTREAM=http://host.docker.internal:28152 \
  -v /tmp/govmq-return-build/router:/router:ro golang:1.27.2-alpine /router
```

上述本机代理运行方式适用于 Docker Desktop，要求本机 80 端口空闲。它仅用于连接本机 SSH 转发，支付应用、数据库和商户仍位于远端内部网络。

## 真实浏览器验收

1. 打开 `http://127.0.0.1:28152/`，点击“下单：MD5”，确认自然进入支付页、金额为 10.00。
2. 在隔离机器执行 `VMQ_PAYMENT_LAB_ROOT=/tmp/govmq-payment-return-run python3 push.py success`。它先确认未支付，再发送一次签名收款和同一事件的重复请求。
3. 保持浏览器在支付页等待轮询，**不要手工访问或修改返回 URL**。验收必须自然进入上述测试域名的 `/return/success`，商户显示“支付成功；同步跳转签名：通过”。
4. 另开商户页面，点击“下单：HMAC 通知重试”，用 `push.py retry` 模拟 20.00 的 HMAC 收款，按同样方式自然进入 `/return/retry`。商户第一次异步通知返回 503，第二次返回 200，需等待约 30 秒。
5. 检查专用数据库：两笔订单最终均为状态 1，`notify_job` 均为 `sent`、尝试次数分别为 1/2；`payment_event` 为 2 条，待支付订单为零。检查 `dns-return-lab-1012/data` 中的 JSONL：3 次异步通知和 2 次同步返回均验签通过，商品名 `测试商品_A+B & 中文~` 完整保留。

`push.py` 只接受上述两个固定用例，固定访问隔离 IP，禁用环境 HTTP 代理；输出为合成证据。商户对伪造返回签名返回 400；本机代理拒绝错误 Host 和非返回路径。`proxy/main_test.go` 使用真实 HTTP 上下游验证 Host、路径及签名查询串原样到达。

## 清理

关闭本轮浏览器标签页，移除临时精确直连规则、SSH 转发以及本机 `govmq-dns-return-router-1012` 容器。在远端运行 `python3 cleanup.py`，该脚本先逐一确认专用标签和内部网络，再删除本轮三个容器、匿名数据库卷及网络。合成证据目录保留，脚本不删除应用镜像或操作正式服务。若初始化中途失败，应先检查已创建资源的专用标签，再清理对应资源。
