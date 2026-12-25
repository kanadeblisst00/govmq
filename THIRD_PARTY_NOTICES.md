# Third-Party Notices

本项目包含或依赖以下第三方开源组件。各组件版权归原作者所有，并遵循其各自的开源许可证。

## 嵌入的前端静态资源（`public/`）

| 组件 | 路径 | 版本 / 来源 | 许可证 |
| --- | --- | --- | --- |
| jQuery | `public/js/jquery.min.js` | v1.11.3 — jQuery Foundation, Inc. | MIT License |
| clipboard.js | `public/js/clipboard.min.js` | v2.0.8 — Zeno Rocha | MIT License |
| Layui | `public/layui/` | v2.4.5 — Layui | MIT License |
| Layer | `public/layer/` | v3.5.1 — Layui | MIT License |
| llqrcode.js (jsqrcode) | `public/js/llqrcode.js` | LazarSoft jsqrcode (port of ZXing) | Apache License 2.0 |

## Go 模块依赖（`go.mod`）

直接依赖如下（完整传递依赖与校验和见 `go.mod` 与 `go.sum`）：

| 模块 | 许可证 |
| --- | --- |
| `github.com/gen2brain/gav1d` | BSD-2-Clause |
| `github.com/jackc/pgx/v5` | MIT License |
| `github.com/makiuchi-d/gozxing` | MIT License |
| `github.com/modelcontextprotocol/go-sdk` | MIT License |
| `github.com/skip2/go-qrcode` | MIT License |
| `golang.org/x/crypto` | BSD-3-Clause |
| `golang.org/x/image` | BSD-3-Clause |
