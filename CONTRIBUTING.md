# 贡献指南（Contributing）

欢迎向 **govmq** 提交问题反馈、文档改进与代码贡献。

## 本地开发环境

- Go（版本见 `go.mod`）
- PostgreSQL 16+（用于数据库集成与迁移测试）
- Node.js（用于运行 `tests/frontend-*.js` 前端回归测试）

## 开发与验证步骤

提交改动前，请至少运行相关验证：

```bash
# 1. 静态检查与单元测试
go vet ./...
go test ./...

# 2. 完整数据库集成与竞态测试（须使用以 _test 结尾的独立空库）
VMQ_TEST_DSN='postgres://postgres:password@127.0.0.1:5432/govmq_test?sslmode=disable' \
  go test -race ./...

# 3. 独立前端脚本回归测试（渲染支付页测试 frontend-rendered-payment.js 由 go test 传入页面调用）
for t in security monitor-security payment payment-actions qrcode qrcode-batch login email navigation settings settings-upload orders mcp; do
  node "tests/frontend-$t.js"
done
VMQ_REQUIRE_JS=1 go test ./internal/govmq -run TestPaymentTemplate
```

如需运行完整容器与隔离环境回归，请参阅 [README.md](README.md#验证) 中的 `scripts/check.sh` 说明。

## 提交与 Pull Request 规范

- **最小且聚焦的改动**：每个 PR 尽量聚焦单一问题或功能，并附带对应的回归测试。
- **兼容性与安全边界**：涉及支付签名、回调校验、金额匹配、数据库迁移或后台鉴权的改动，须补充边界测试并同步更新 `docs/` 下对应文档。
- **严禁提交敏感数据**：切勿在代码、测试样本、文档或提交信息中包含真实域名、内网 IP、生产数据库配置、`.env`、私钥、Token、真实邮箱或真实收款二维码；测试样本请统一使用 RFC 2606 保留域名（如 `example.com`、`example.test`、`merchant.example`）和合成数据。
- **提交信息风格**：推荐使用 Conventional Commits 风格前缀（如 `feat:`、`fix:`、`docs:`、`refactor:`、`test:`、`chore:`）。

## 许可协议

向本仓库提交贡献即表示您同意您的贡献按照本项目的 [MIT License](LICENSE) 进行发布。
