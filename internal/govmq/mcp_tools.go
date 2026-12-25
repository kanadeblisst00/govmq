package govmq

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"log"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"govmq/internal/merchant"
)

type mcpEmptyInput struct{}

type mcpOrdersListInput struct {
	Page           *int64 `json:"page,omitempty" jsonschema:"页码，默认 1，范围 1-2147483647"`
	Limit          *int64 `json:"limit,omitempty" jsonschema:"每页条数，默认 20，范围 1-100"`
	State          *int   `json:"state,omitempty" jsonschema:"订单状态筛选：-1 已过期，0 待支付，1 已完成，2 已收款待通知；不传表示全部"`
	Keyword        string `json:"keyword,omitempty" jsonschema:"搜索关键词，精确匹配云端订单号/商户订单号，或字面子串匹配参数，最多 255 字符"`
	SupplementOnly bool   `json:"supplement_only,omitempty" jsonschema:"为 true 时仅返回已提交补单申请（send_mail=1）的订单"`
}

type mcpOrderLookupInput struct {
	ID      string `json:"id,omitempty" jsonschema:"订单数据库主键 ID（BIGINT 字符串），与 order_id、pay_id 三选一"`
	OrderID string `json:"order_id,omitempty" jsonschema:"云端订单编号，与 id、pay_id 三选一"`
	PayID   string `json:"pay_id,omitempty" jsonschema:"商户订单号，与 id、order_id 三选一"`
	PID     any    `json:"pid,omitempty" jsonschema:"按 pay_id 查询时可选指定商户 ID，使用十进制字符串或 JSON 安全整数"`
}

type mcpOrderTargetInput struct {
	ID      string `json:"id,omitempty" jsonschema:"订单数据库主键 ID（BIGINT 字符串），与 order_id 二选一"`
	OrderID string `json:"order_id,omitempty" jsonschema:"云端订单编号，与 id 二选一"`
}

type mcpOrderCreateInput struct {
	OutTradeNo    string `json:"out_trade_no" jsonschema:"商户订单号，最多 255 字符"`
	Money         string `json:"money" jsonschema:"订单金额，0.01 至 99999999.99 的最多两位小数字符串"`
	Name          string `json:"name" jsonschema:"商品名称"`
	NotifyURL     string `json:"notify_url" jsonschema:"异步回调公网 HTTPS 地址"`
	ReturnURL     string `json:"return_url" jsonschema:"同步跳转公网 HTTPS 地址"`
	SiteName      string `json:"sitename,omitempty" jsonschema:"站点名称，用于拼接 param（sitename_name）"`
	Param         string `json:"param,omitempty" jsonschema:"自定义描述参数；留空时按 sitename_name 自动拼接"`
	SignType      string `json:"sign_type,omitempty" jsonschema:"回签算法，HMAC-SHA256（默认）或 MD5"`
	PID           any    `json:"pid,omitempty" jsonschema:"商户 ID，使用十进制字符串或 JSON 安全整数，留空时使用系统设置中的 pid"`
	ClientIP      string `json:"client_ip,omitempty" jsonschema:"客户端 IP；留空时使用本次请求来源 IP"`
	EnforceLimits bool   `json:"enforce_limits,omitempty" jsonschema:"为 true 时按系统限流规则校验单 IP 待支付上限与冷却间隔"`
}

type mcpSupplementInput struct {
	OrderID  string `json:"order_id" jsonschema:"待支付状态的云端订单编号"`
	Email    string `json:"email,omitempty" jsonschema:"可选，补单成功后的收件邮箱"`
	ClientIP string `json:"client_ip,omitempty" jsonschema:"可选，补单提交者 IP，默认使用当前请求来源 IP"`
}

type mcpQRCodesListInput struct {
	Page  *int64 `json:"page,omitempty" jsonschema:"页码，默认 1，范围 1-2147483647"`
	Limit *int64 `json:"limit,omitempty" jsonschema:"每页条数，默认 20，范围 1-100"`
	Sort  string `json:"sort,omitempty" jsonschema:"按金额排序：asc（默认）或 desc"`
}

type mcpQRCodeAddInput struct {
	PayURL string `json:"pay_url" jsonschema:"微信定额收款码内容文本，最多 255 字符"`
	Price  string `json:"price" jsonschema:"绑定固定金额，0.01 至 99999999.99 的最多两位小数"`
}

type mcpQRCodeDeleteInput struct {
	ID string `json:"id" jsonschema:"定额二维码主键 ID（BIGINT 字符串）"`
}

type mcpQRCodeDecodeInput struct {
	ImageBase64 string `json:"image_base64" jsonschema:"二维码图片的 Base64 编码内容（支持可选 data:image/...;base64, 前缀，原图不超过 5 MiB）"`
}

type mcpQRCodeEncodeInput struct {
	URL string `json:"url" jsonschema:"要生成二维码的文本内容，不超过 2048 字节"`
}

type mcpSettingsSaveInput struct {
	PID          *string `json:"pid,omitempty" jsonschema:"商户 ID（0 至 9223372036854775807 整数字符串）"`
	Key          *string `json:"key,omitempty" jsonschema:"商户与监控端共用的通讯密钥，非空且不超过 1024 字节"`
	Close        *string `json:"close,omitempty" jsonschema:"订单有效期（分钟），1 至 525600"`
	WxPay        *string `json:"wxpay,omitempty" jsonschema:"默认无金额微信收款码内容，传空字符串可清除"`
	Email        *string `json:"email,omitempty" jsonschema:"补单提醒接收邮箱，传空字符串可清除"`
	TimeInterval *string `json:"time_interval,omitempty" jsonschema:"同 IP 下单冷却间隔（秒），0 至 86400"`
	PayNum       *string `json:"pay_num,omitempty" jsonschema:"同 IP 最大待支付订单数，0 表示不限制"`
	BdNum        *string `json:"bd_num,omitempty" jsonschema:"同 IP 最大待处理补单数，0 表示不限制"`
	PayVoice     *string `json:"pay_voice,omitempty" jsonschema:"收银台语音播报开关：0 关闭，1 开启"`
}

type mcpEmailSaveInput struct {
	Host       *string `json:"host,omitempty" jsonschema:"SMTP 服务器主机名或 IP"`
	Port       *string `json:"port,omitempty" jsonschema:"SMTP 端口，1 至 65535"`
	Encryption *string `json:"encryption,omitempty" jsonschema:"传输加密模式：ssl（隐式 TLS）或 tls（STARTTLS）"`
	FromName   *string `json:"from_name,omitempty" jsonschema:"发件人展示名称"`
	UserName   *string `json:"user_name,omitempty" jsonschema:"SMTP 登录账号"`
	Password   *string `json:"password,omitempty" jsonschema:"SMTP 密码或授权码；省略或传空字符串则保留原密码"`
	From       *string `json:"from,omitempty" jsonschema:"发件人邮箱地址"`
}

type mcpEmailTestInput struct {
	To      string `json:"to,omitempty" jsonschema:"收件人邮箱；留空时默认使用系统设置中的补单通知邮箱"`
	Subject string `json:"subject,omitempty" jsonschema:"可选，测试邮件标题"`
	Content string `json:"content,omitempty" jsonschema:"可选，测试邮件正文（纯文本）"`
}

type mcpMonitorQRInput struct {
	Host string `json:"host,omitempty" jsonschema:"监控端连接的站点主机名（可选带端口），留空时使用当前请求 Host"`
}

type mcpMonitorPushInput struct {
	Price     string `json:"price" jsonschema:"收款金额，0.01 至 99999999.99"`
	EventID   string `json:"event_id" jsonschema:"稳定唯一的收款事件编号（1-128 位字母数字及 _ . : -），用于幂等防重"`
	TransMemo string `json:"trans_memo,omitempty" jsonschema:"可选，精确匹配的订单数字主键 ID"`
}

type mcpPaymentEventsListInput struct {
	Page          *int64 `json:"page,omitempty" jsonschema:"页码，默认 1"`
	Limit         *int64 `json:"limit,omitempty" jsonschema:"每页条数，默认 20，范围 1-100"`
	OrderID       string `json:"order_id,omitempty" jsonschema:"可选，按云端订单号精确筛选"`
	UnmatchedOnly bool   `json:"unmatched_only,omitempty" jsonschema:"为 true 时仅返回未匹配到订单的收款事件"`
}

type mcpNotifyJobsListInput struct {
	Page    *int64 `json:"page,omitempty" jsonschema:"页码，默认 1"`
	Limit   *int64 `json:"limit,omitempty" jsonschema:"每页条数，默认 20，范围 1-100"`
	Status  string `json:"status,omitempty" jsonschema:"通知状态筛选：pending、sending、failed、sent；留空表示全部"`
	OrderID string `json:"order_id,omitempty" jsonschema:"可选，按云端订单号或商户订单号精确筛选"`
}

type mcpNotifyRunDueInput struct {
	Limit *int64 `json:"limit,omitempty" jsonschema:"本次最多处理的到期通知任务数量，默认 20，范围 1-100"`
}

func (a *App) registerAllMCPTools(server *mcp.Server, rc *mcpRequestContext, available *[]string) {
	// 1. Stats & Health
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "stats_get",
		Description: "获取收款数据总览统计（今日与历史订单笔数及金额、待支付与失败通知概况、运行环境版本）。需要 stats:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"stats:read"}, a.mcpToolStatsGet)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "system_health",
		Description: "检查系统就绪状态、数据库结构版本、监控端在线状态、通知队列各状态计数及定额码数量。需要 stats:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"stats:read"}, a.mcpToolSystemHealth)

	// 2. Orders
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_list",
		Description: "分页检索交易订单列表，支持按状态（-1/0/1/2）、单号/参数关键词及补单申请筛选。需要 orders:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"orders:read"}, a.mcpToolOrdersList)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_get",
		Description: "按数据库 id、云端 order_id 或商户 pay_id 查询单笔订单完整详情，含关联的异步通知任务与收款事件记录。需要 orders:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"orders:read"}, a.mcpToolOrdersGet)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_create",
		Description: "创建一笔微信收款订单并自动分配唯一实付金额和收款码；同一 (pid, out_trade_no) 与相同参数保持幂等。需要 orders:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"orders:write"}, a.mcpToolOrdersCreate)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_confirm",
		Description: "手动确认订单收款并入队异步商户通知（同后台补单 setBd）；已收款且通知失败的订单将重新入队投递。需要 orders:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"orders:write"}, a.mcpToolOrdersConfirm)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_submit_supplement",
		Description: "为有效期内未付款订单提交补单申请并记录补单邮箱（同 /submitBd），已配置补单接收邮箱时触发提醒邮件。需要 orders:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"orders:write"}, a.mcpToolOrdersSubmitSupplement)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_delete",
		Description: "按数据库 id 或云端 order_id 永久删除单笔订单（待支付订单删除后释放实付金额占用，关联通知任务级联删除）。需要 orders:delete。",
		Annotations: mcpAnnDestructive,
	}, []string{"orders:delete"}, a.mcpToolOrdersDelete)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_cleanup_expired",
		Description: "批量删除已过期订单，每次最多删除 200 笔（同 delGqOrder），可重复调用直至清空。需要 orders:delete。",
		Annotations: mcpAnnDestructive,
	}, []string{"orders:delete"}, a.mcpToolOrdersCleanupExpired)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "orders_cleanup_old",
		Description: "批量删除 7 天前创建且已完成或已过期的历史订单，每次最多删除 200 笔（同 delLastOrder）。需要 orders:delete。",
		Annotations: mcpAnnDestructive,
	}, []string{"orders:delete"}, a.mcpToolOrdersCleanupOld)

	// 3. QR Codes
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "qrcodes_list",
		Description: "分页查询已配置的微信定额收款码列表，支持按金额升序或降序排列。需要 qrcodes:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"qrcodes:read"}, a.mcpToolQRCodesList)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "qrcodes_add",
		Description: "新增一张指定固定金额的微信定额收款码（同一金额不可重复）。需要 qrcodes:write。",
		Annotations: mcpAnnWriteAdditive,
	}, []string{"qrcodes:write"}, a.mcpToolQRCodesAdd)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "qrcodes_delete",
		Description: "按主键 ID 永久删除一张微信定额收款码。需要 qrcodes:delete。",
		Annotations: mcpAnnDestructive,
	}, []string{"qrcodes:delete"}, a.mcpToolQRCodesDelete)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "qrcodes_decode",
		Description: "使用服务端 Go ZXing 解码 Base64 编码的二维码图片，提取收款链接文本。需要 qrcodes:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"qrcodes:read"}, a.mcpToolQRCodesDecode)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "qrcodes_encode",
		Description: "将收款链接或任意合规文本编码为 PNG 格式二维码（返回 Base64）。需要 qrcodes:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"qrcodes:read"}, a.mcpToolQRCodesEncode)

	// 4. Settings
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "settings_get",
		Description: "读取系统与商户参数（pid、key、默认微信码、有效期、风控限流、补单邮箱、语音开关及监控状态；不含管理员密码）。需要 settings:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"settings:read"}, a.mcpToolSettingsGet)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "settings_save",
		Description: "局部或全量更新系统与商户参数（未传入字段保持原值，传入空字符串可清除 wxpay/email；不可修改管理员账号密码）。需要 settings:write，具有 settings:read 时返回更新后的配置，否则仅返回 saved。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"settings:write"}, a.mcpToolSettingsSave)

	// 5. Email
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "email_get",
		Description: "读取 SMTP 邮箱配置（返回 password_configured 标识，永不回显密码明文）。需要 email:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"email:read"}, a.mcpToolEmailGet)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "email_save",
		Description: "局部或全量更新 SMTP 邮箱配置（省略或空字符串 password 保留原密码；全部字段校验通过后原子保存）。需要 email:write，具有 email:read 时返回更新后的配置，否则仅返回 saved。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"email:write"}, a.mcpToolEmailSave)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "email_send_test",
		Description: "使用当前已保存的 SMTP 配置发送一封测试邮件，验证发信通道可用性。需要 email:write。",
		Annotations: mcpAnnWriteOpenWorld,
	}, []string{"email:write"}, a.mcpToolEmailSendTest)

	// 6. Monitor & Payment Events
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "monitor_status",
		Description: "查看微信收款监控端实时在线状态、最后心跳时间与最后收款推送时间。需要 monitor:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"monitor:read"}, a.mcpToolMonitorStatus)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "monitor_qrcode",
		Description: "生成监控端扫码绑定凭证（host/key 及 PNG 二维码 Base64）。因包含通讯密钥，需同时具备 monitor:read 与 settings:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"monitor:read", "settings:read"}, a.mcpToolMonitorQRCode)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "monitor_heartbeat",
		Description: "上报一次监控端心跳，刷新 lastheart 并将监控状态标记为在线（同 /appHeart）。需要 monitor:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"monitor:write"}, a.mcpToolMonitorHeartbeat)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "monitor_push_payment",
		Description: "上报一笔带唯一 event_id 的微信收款事件并按实付金额自动匹配待支付订单与入队回调（同 /appPush 幂等语义）。需要 monitor:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"monitor:write"}, a.mcpToolMonitorPushPayment)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "payment_events_list",
		Description: "分页查询已接收的监控端收款事件记录（payment_event），支持按云端订单号或仅查未匹配事件筛选。需要 monitor:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"monitor:read"}, a.mcpToolPaymentEventsList)

	// 7. Notifications & Maintenance
	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "notify_jobs_list",
		Description: "分页查询商户异步通知队列（notify_job）及其关联订单信息，支持按状态（pending/sending/failed/sent）和订单号筛选。需要 notifications:read。",
		Annotations: mcpAnnReadOnly,
	}, []string{"notifications:read"}, a.mcpToolNotifyJobsList)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "notify_run_due",
		Description: "立即执行一批到期商户异步通知投递（同 govmq notify:work --once），返回本次处理的任务数量。需要 notifications:write。",
		Annotations: mcpAnnWriteOpenWorld,
	}, []string{"notifications:write"}, a.mcpToolNotifyRunDue)

	registerMCPTool(a, server, rc, available, &mcp.Tool{
		Name:        "maintenance_cleanup",
		Description: "立即执行一次后台维护清理：标记超时待支付订单为已过期、清理过期登录限流桶与过期后台会话。需要 notifications:write。",
		Annotations: mcpAnnWriteIdempotent,
	}, []string{"notifications:write"}, a.mcpToolMaintenanceCleanup)
}

// The SDK validates arguments and results through map[string]any. Keep
// existing numeric PIDs compatible, but never round a BIGINT via float64.
const maxSafeJSONInteger = 1<<53 - 1

func parseMCPMerchantID(raw any) (int64, error) {
	switch v := raw.(type) {
	case string:
		if pid, err := boundedInt(v, 0, 9223372036854775807); err == nil {
			return pid, nil
		}
	case float64:
		if v >= 0 && v <= maxSafeJSONInteger && float64(int64(v)) == v {
			return int64(v), nil
		}
	}
	return 0, userError("商户 ID 必须为非负整数，超过 9007199254740991 时请使用十进制字符串")
}

func mcpMerchantID(pid int64) any {
	if pid > maxSafeJSONInteger {
		return strconv.FormatInt(pid, 10)
	}
	return pid
}

func parseMCPRecordID(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if !recordPattern.MatchString(raw) || err != nil {
		return 0, userError("记录 ID 必须为 1 至 9223372036854775807 的整数")
	}
	return n, nil
}

func parseMCPPageLimit(pagePtr, limitPtr *int64, defaultLimit int64) (int64, int64, error) {
	page := int64(1)
	if pagePtr != nil {
		page = *pagePtr
	}
	if page < 1 || page > 2147483647 {
		return 0, 0, userError("page 必须为 1 至 2147483647 的整数")
	}
	limit := defaultLimit
	if limitPtr != nil {
		limit = *limitPtr
	}
	if limit < 1 || limit > 100 {
		return 0, 0, userError("limit 必须为 1 至 100 的整数")
	}
	return page, limit, nil
}

func orderStateLabel(state int) string {
	switch state {
	case orderExpired:
		return "已过期"
	case orderPending:
		return "待支付"
	case orderNotified:
		return "已完成"
	case orderPaid:
		return "已收款待通知"
	default:
		return "未知"
	}
}

func monitorStateLabel(state string) string {
	switch state {
	case "-1":
		return "未绑定"
	case "0":
		return "已离线"
	case "1":
		return "运行正常"
	default:
		return "未知"
	}
}

func validateBindHost(host string) error {
	parsed, err := url.Parse("//" + host)
	if err != nil || len(host) > 320 || !cleanText(host) || parsed.User != nil || parsed.Host != host || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || !validSMTPHost(parsed.Hostname()) || strings.HasSuffix(host, ":") {
		return userError("绑定地址格式错误")
	}
	if port := parsed.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return userError("绑定地址端口格式错误")
		}
	}
	return nil
}

func (a *App) resolveMCPOrder(ctx context.Context, idStr, orderIDStr string) (*Order, error) {
	hasID := idStr != ""
	hasOrderID := orderIDStr != ""
	if hasID == hasOrderID {
		return nil, userError("请提供 id 或 order_id 中的一项")
	}
	if hasID {
		id, err := parseMCPRecordID(idStr)
		if err != nil {
			return nil, err
		}
		o, err := findOrder(ctx, a.Store.Pool, "id=$1", id)
		if err != nil {
			return nil, err
		}
		if o == nil {
			return nil, userError("订单不存在")
		}
		return o, nil
	}
	if utf8.RuneCountInString(orderIDStr) > 255 || !cleanText(orderIDStr) {
		return nil, userError("云端订单编号格式错误")
	}
	o, err := findOrder(ctx, a.Store.Pool, "order_id=$1", orderIDStr)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, userError("订单不存在")
	}
	return o, nil
}

func (a *App) mcpToolStatsGet(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	today := time.Now().In(localTimezone)
	now := today.Unix()
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, localTimezone).Unix()
	end := start + 86400

	var todayOrder, todaySuccess, todayClose, countOrder, pendingOrders, paidUnnotified, failedJobs, activeQRCodes int64
	var todayMoney, countMoney, pgVersion string
	if err := a.Store.Pool.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE state IN (1,2)),
		count(*) FILTER (WHERE `+expiredCondition+`),
		coalesce(sum(price) FILTER (WHERE state IN (1,2)),0)::text
		FROM pay_order WHERE create_date>=$2 AND create_date<$3`, now, start, end).
		Scan(&todayOrder, &todaySuccess, &todayClose, &todayMoney); err != nil {
		return nil, err
	}
	if err := a.Store.Pool.QueryRow(ctx, `SELECT count(*),
		coalesce(sum(price) FILTER (WHERE state IN (1,2)),0)::text,
		count(*) FILTER (WHERE state=0 AND expires_at>$1),
		count(*) FILTER (WHERE state=2)
		FROM pay_order`, now).
		Scan(&countOrder, &countMoney, &pendingOrders, &paidUnnotified); err != nil {
		return nil, err
	}
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM notify_job WHERE status='failed'").Scan(&failedJobs); err != nil {
		return nil, err
	}
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM pay_qrcode WHERE type=1").Scan(&activeQRCodes); err != nil {
		return nil, err
	}
	if err := a.Store.Pool.QueryRow(ctx, "SELECT version()").Scan(&pgVersion); err != nil {
		return nil, err
	}
	cfg, err := getSettings(ctx, a.Store.Pool, "lastheart", "jkstate")
	if err != nil {
		return nil, err
	}
	jk := monitorState(cfg, now)
	jkVal := ""
	if jk != nil {
		jkVal = *jk
	}
	return map[string]any{
		"today_order":            todayOrder,
		"today_success_order":    todaySuccess,
		"today_close_order":      todayClose,
		"today_money":            todayMoney,
		"count_order":            countOrder,
		"count_money":            countMoney,
		"pending_orders":         pendingOrders,
		"paid_unnotified_orders": paidUnnotified,
		"failed_notify_jobs":     failedJobs,
		"active_qrcodes":         activeQRCodes,
		"monitor_state":          jkVal,
		"monitor_state_label":    monitorStateLabel(jkVal),
		"runtime": map[string]any{
			"ver":        "V2.7-Go",
			"go_version": runtime.Version(),
			"os":         runtime.GOOS,
			"server":     "Go net/http",
			"postgresql": pgVersion,
			"qr":         "Go ZXing",
			"uptime":     uptime(),
		},
	}, nil
}

func (a *App) mcpToolSystemHealth(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	now := time.Now().Unix()
	var version int
	if err := a.Store.Pool.QueryRow(ctx, "SELECT coalesce(max(version),0) FROM schema_version").Scan(&version); err != nil {
		return nil, err
	}
	var pendingOrders, qrCount int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM pay_order WHERE state=0 AND expires_at>$1", now).Scan(&pendingOrders); err != nil {
		return nil, err
	}
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM pay_qrcode WHERE type=1").Scan(&qrCount); err != nil {
		return nil, err
	}
	var jPending, jSending, jFailed, jSent int64
	if err := a.Store.Pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE status='pending'),
		count(*) FILTER (WHERE status='sending'),
		count(*) FILTER (WHERE status='failed'),
		count(*) FILTER (WHERE status='sent')
		FROM notify_job`).Scan(&jPending, &jSending, &jFailed, &jSent); err != nil {
		return nil, err
	}
	cfg, err := getSettings(ctx, a.Store.Pool, "lastheart", "lastpay", "jkstate")
	if err != nil {
		return nil, err
	}
	jk := monitorState(cfg, now)
	jkVal := ""
	if jk != nil {
		jkVal = *jk
	}
	lastHeart, _ := strconv.ParseInt(textSetting(cfg, "lastheart", "0"), 10, 64)
	lastPay, _ := strconv.ParseInt(textSetting(cfg, "lastpay", "0"), 10, 64)
	status := "ready"
	if version != SchemaVersion {
		status = "schema_mismatch"
	}
	return map[string]any{
		"status":              status,
		"schema_version":      version,
		"expected_schema":     SchemaVersion,
		"server_time":         now,
		"monitor_state":       jkVal,
		"monitor_state_label": monitorStateLabel(jkVal),
		"last_heart":          lastHeart,
		"last_pay":            lastPay,
		"pending_orders":      pendingOrders,
		"qrcode_count":        qrCount,
		"mcp_enabled":         a.Store.Config.MCPEnabled,
		"notify_jobs": map[string]int64{
			"pending": jPending,
			"sending": jSending,
			"failed":  jFailed,
			"sent":    jSent,
		},
	}, nil
}

func (a *App) mcpToolOrdersList(ctx context.Context, _ *mcpRequestContext, in mcpOrdersListInput) (map[string]any, error) {
	page, limit, err := parseMCPPageLimit(in.Page, in.Limit, 20)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(in.Keyword) > 255 || !cleanText(in.Keyword) {
		return nil, userError("搜索内容最多 255 个字符且不能包含控制字符")
	}
	now := time.Now().Unix()
	args := []any{now}
	where := "TRUE"
	if in.State != nil {
		s := *in.State
		if s != orderExpired && s != orderPending && s != orderNotified && s != orderPaid {
			return nil, userError("订单状态必须为 -1、0、1 或 2")
		}
		args = append(args, s)
		where += fmt.Sprintf(" AND state=$%d", len(args))
	}
	if in.SupplementOnly {
		where += " AND send_mail=1"
	}
	keyword := trimASCII(in.Keyword)
	if keyword != "" {
		idx := len(args) + 1
		args = append(args, keyword)
		where += fmt.Sprintf(" AND (order_id=$%d OR pay_id=$%d OR strpos(param,$%d)>0)", idx, idx, idx)
	}
	table := `(SELECT id,pid,order_id,pay_id,product_name,param,price,really_price,is_auto,create_date,expires_at,pay_date,close_date,email,send_mail,
		CASE WHEN ` + expiredCondition + ` THEN -1 ELSE state END AS state FROM pay_order)`
	var total int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" o WHERE "+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	limitIdx := len(args) + 1
	args = append(args, limit, (page-1)*limit)
	rows, err := a.Store.Pool.Query(ctx, fmt.Sprintf(`SELECT id::text,pid,order_id,pay_id,product_name,param,price::text,really_price::text,is_auto,create_date,expires_at,pay_date,close_date,state,email,send_mail,
		CASE WHEN state=2 THEN COALESCE((SELECT status FROM notify_job WHERE order_pk=o.id),'') ELSE '' END
		FROM %s o WHERE %s ORDER BY o.id DESC LIMIT $%d OFFSET $%d`, table, where, limitIdx, limitIdx+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, oid, payID, productName, param, price, reallyPrice, notifyStatus string
		var pid, created, expiresAt, paid, closed int64
		var isAuto, state, sendMail int
		var email *string
		if err := rows.Scan(&id, &pid, &oid, &payID, &productName, &param, &price, &reallyPrice, &isAuto, &created, &expiresAt, &paid, &closed, &state, &email, &sendMail, &notifyStatus); err != nil {
			return nil, err
		}
		item := map[string]any{
			"id":            id,
			"pid":           mcpMerchantID(pid),
			"order_id":      oid,
			"pay_id":        payID,
			"product_name":  productName,
			"param":         param,
			"price":         price,
			"really_price":  reallyPrice,
			"is_auto":       isAuto,
			"create_date":   created,
			"expires_at":    expiresAt,
			"pay_date":      paid,
			"close_date":    closed,
			"state":         state,
			"state_label":   orderStateLabel(state),
			"email":         email,
			"send_mail":     sendMail,
			"notify_status": notifyStatus,
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total,
		"page":  page,
		"limit": limit,
		"items": items,
	}, nil
}

func (a *App) mcpToolOrdersGet(ctx context.Context, _ *mcpRequestContext, in mcpOrderLookupInput) (map[string]any, error) {
	selectors := 0
	if in.ID != "" {
		selectors++
	}
	if in.OrderID != "" {
		selectors++
	}
	if in.PayID != "" {
		selectors++
	}
	if selectors != 1 {
		return nil, userError("请提供 id、order_id 或 pay_id 中的恰好一项")
	}
	var o *Order
	var err error
	switch {
	case in.ID != "":
		id, parseErr := parseMCPRecordID(in.ID)
		if parseErr != nil {
			return nil, parseErr
		}
		o, err = findOrder(ctx, a.Store.Pool, "id=$1", id)
	case in.OrderID != "":
		if utf8.RuneCountInString(in.OrderID) > 255 || !cleanText(in.OrderID) {
			return nil, userError("云端订单编号格式错误")
		}
		o, err = findOrder(ctx, a.Store.Pool, "order_id=$1", in.OrderID)
	case in.PayID != "":
		if utf8.RuneCountInString(in.PayID) > 255 || !cleanText(in.PayID) {
			return nil, userError("商户订单号格式错误")
		}
		if in.PID != nil {
			pid, parseErr := parseMCPMerchantID(in.PID)
			if parseErr != nil {
				return nil, parseErr
			}
			o, err = findOrder(ctx, a.Store.Pool, "pid=$1 AND pay_id=$2", pid, in.PayID)
		} else {
			var matches int64
			if err = a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM pay_order WHERE pay_id=$1", in.PayID).Scan(&matches); err != nil {
				return nil, err
			}
			if matches == 1 {
				o, err = findOrder(ctx, a.Store.Pool, "pay_id=$1", in.PayID)
			} else if matches > 1 {
				cfg, cfgErr := getSettings(ctx, a.Store.Pool, "pid")
				if cfgErr != nil {
					return nil, cfgErr
				}
				if pidText := textSetting(cfg, "pid", ""); pidText != "" {
					if pidVal, pErr := strconv.ParseInt(pidText, 10, 64); pErr == nil {
						o, err = findOrder(ctx, a.Store.Pool, "pid=$1 AND pay_id=$2", pidVal, in.PayID)
					}
				}
				if err == nil && o == nil {
					return nil, userError("多个商户存在相同 pay_id，请补充 pid 参数")
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, userError("订单不存在")
	}

	var job map[string]any
	var status, lastError string
	var attempts int
	var nextAttempt, lockedUntil, updatedAt int64
	err = a.Store.Pool.QueryRow(ctx, `SELECT status,attempts,next_attempt,locked_until,last_error,updated_at
		FROM notify_job WHERE order_pk=$1`, o.ID).
		Scan(&status, &attempts, &nextAttempt, &lockedUntil, &lastError, &updatedAt)
	if err == nil {
		job = map[string]any{
			"status":       status,
			"attempts":     attempts,
			"next_attempt": nextAttempt,
			"locked_until": lockedUntil,
			"last_error":   lastError,
			"updated_at":   updatedAt,
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	events := []map[string]any{}
	rows, err := a.Store.Pool.Query(ctx, `SELECT event_key,payload_hash,received_at
		FROM payment_event WHERE order_id=$1 ORDER BY received_at DESC LIMIT 20`, o.OrderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var eventKey, payloadHash string
		var receivedAt int64
		if err := rows.Scan(&eventKey, &payloadHash, &receivedAt); err != nil {
			return nil, err
		}
		events = append(events, map[string]any{
			"event_key":    eventKey,
			"payload_hash": payloadHash,
			"received_at":  receivedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	effState := o.effectiveState(now)
	remaining := int64(0)
	if effState == orderPending {
		remaining = max(0, o.ExpiresAt-now)
	}
	return map[string]any{
		"id":                strconv.FormatInt(o.ID, 10),
		"pid":               mcpMerchantID(o.PID),
		"order_id":          o.OrderID,
		"pay_id":            o.PayID,
		"type":              o.Type,
		"product_name":      o.ProductName,
		"param":             o.Param,
		"price":             o.Price,
		"really_price":      o.ReallyPrice,
		"pay_url":           o.PayURL,
		"is_auto":           o.IsAuto,
		"notify_url":        o.NotifyURL,
		"return_url":        o.ReturnURL,
		"sign_type":         o.SignType,
		"stored_state":      o.State,
		"state":             effState,
		"state_label":       orderStateLabel(effState),
		"expired":           effState == orderExpired,
		"remaining_seconds": remaining,
		"create_date":       o.CreateDate,
		"expires_at":        o.ExpiresAt,
		"pay_date":          o.PayDate,
		"close_date":        o.CloseDate,
		"email":             o.Email,
		"send_mail":         o.SendMail,
		"client_ip":         o.ClientIP,
		"supplement_ip":     o.SupplementIP,
		"pay_page_path":     "/payPage/pay?orderId=" + o.OrderID,
		"notify_job":        job,
		"payment_events":    events,
	}, nil
}

func (a *App) mcpToolOrdersCreate(ctx context.Context, rc *mcpRequestContext, in mcpOrderCreateInput) (map[string]any, error) {
	if in.OutTradeNo == "" || !cleanText(in.OutTradeNo) {
		return nil, userError("请传入有效的商户订单号 out_trade_no")
	}
	if in.Name == "" || !cleanText(in.Name) {
		return nil, userError("请传入有效的商品名称 name")
	}
	if !cleanText(in.SiteName) || !cleanText(in.Param) {
		return nil, userError("订单参数不能包含控制字符")
	}
	price, err := parseOrderAmount(trimASCII(in.Money))
	if err != nil {
		return nil, err
	}
	signType := trimASCII(in.SignType)
	if signType == "" {
		signType = "HMAC-SHA256"
	}
	if !merchant.Supported(signType) {
		return nil, userError("签名类型不受支持，仅支持 HMAC-SHA256 或 MD5")
	}
	mode := merchant.Mode(signType)
	if !validURL(in.NotifyURL) || !validURL(in.ReturnURL) {
		return nil, userError("回调地址必须使用公网 HTTPS 地址，端口范围为 1-65535")
	}
	param := in.Param
	if param == "" {
		param = in.SiteName + "_" + in.Name
	}
	for _, value := range []string{in.OutTradeNo, in.Name, param, in.NotifyURL, in.ReturnURL} {
		if utf8.RuneCountInString(value) > 255 {
			return nil, userError("订单参数不能超过 255 个字符")
		}
	}
	cfg, err := readMerchant(ctx, a.Store.Pool)
	if err != nil {
		return nil, err
	}
	var pid int64
	if in.PID != nil {
		pid, err = parseMCPMerchantID(in.PID)
		if err != nil {
			return nil, err
		}
	} else {
		if cfg.PID == "" {
			return nil, userError("请先在系统设置中配置商户 ID 或显式传入 pid")
		}
		pid, err = strconv.ParseInt(cfg.PID, 10, 64)
		if err != nil {
			return nil, userError("系统商户 ID 配置无效")
		}
	}
	clientIP := rc.ClientIP
	if trimASCII(in.ClientIP) != "" {
		clientIP, err = canonicalIP(trimASCII(in.ClientIP))
		if err != nil {
			return nil, err
		}
	}
	o, err := a.Store.createOrder(ctx, OrderInput{
		PID:         pid,
		PayID:       in.OutTradeNo,
		Price:       price,
		Param:       param,
		ProductName: in.Name,
		NotifyURL:   in.NotifyURL,
		ReturnURL:   in.ReturnURL,
		SignType:    mode,
		ClientIP:    clientIP,
	}, cfg.DefaultQR, in.EnforceLimits)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":            strconv.FormatInt(o.ID, 10),
		"pid":           mcpMerchantID(o.PID),
		"order_id":      o.OrderID,
		"pay_id":        o.PayID,
		"pay_type":      o.Type,
		"price":         o.Price,
		"really_price":  o.ReallyPrice,
		"pay_url":       o.PayURL,
		"is_auto":       o.IsAuto,
		"state":         o.State,
		"state_label":   orderStateLabel(o.State),
		"create_date":   o.CreateDate,
		"expires_at":    o.ExpiresAt,
		"pay_page_path": "/payPage/pay?orderId=" + o.OrderID,
	}, nil
}

func (a *App) mcpToolOrdersConfirm(ctx context.Context, _ *mcpRequestContext, in mcpOrderTargetInput) (map[string]any, error) {
	o, err := a.resolveMCPOrder(ctx, in.ID, in.OrderID)
	if err != nil {
		return nil, err
	}
	if err := a.Store.confirmManually(ctx, o.ID); err != nil {
		return nil, err
	}
	updated, err := findOrder(ctx, a.Store.Pool, "id=$1", o.ID)
	if err != nil {
		return nil, err
	}
	var notifyStatus string
	_ = a.Store.Pool.QueryRow(ctx, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID).Scan(&notifyStatus)
	state := o.State
	if updated != nil {
		state = updated.State
	}
	msg := "收款已确认，通知已入队"
	if state == orderNotified {
		msg = "订单通知已完成，无需重复入队"
	}
	return map[string]any{
		"id":            strconv.FormatInt(o.ID, 10),
		"order_id":      o.OrderID,
		"pay_id":        o.PayID,
		"state":         state,
		"state_label":   orderStateLabel(state),
		"notify_status": notifyStatus,
		"message":       msg,
	}, nil
}

func (a *App) mcpToolOrdersSubmitSupplement(ctx context.Context, rc *mcpRequestContext, in mcpSupplementInput) (map[string]any, error) {
	clientIP := rc.ClientIP
	if trimASCII(in.ClientIP) != "" {
		var err error
		clientIP, err = canonicalIP(trimASCII(in.ClientIP))
		if err != nil {
			return nil, err
		}
	}
	o, created, err := a.Store.supplement(ctx, in.OrderID, in.Email, clientIP)
	if err != nil {
		return nil, err
	}
	mailSent := false
	if created {
		cfg, e := getSettings(ctx, a.Store.Pool, "email", "e_from_name")
		if e == nil {
			if to := textSetting(cfg, "email", ""); to != "" {
				mailSent, e = a.auxiliaryMail(ctx, []string{to},
					"补单通知 - "+textSetting(cfg, "e_from_name", ""),
					"有一条新的补单申请，实际金额："+html.EscapeString(o.ReallyPrice)+"元，商户订单号："+html.EscapeString(o.PayID))
			}
		}
		if e != nil || !mailSent {
			log.Printf("[govmq] supplement alert failed order_pk=%d", o.ID)
		}
	}
	msg := "补单申请已保存，请等待商户核对"
	if !created {
		msg = "补单申请已提交，请勿重复提交"
	}
	return map[string]any{
		"created":      created,
		"id":           strconv.FormatInt(o.ID, 10),
		"order_id":     o.OrderID,
		"pay_id":       o.PayID,
		"really_price": o.ReallyPrice,
		"alert_sent":   mailSent,
		"message":      msg,
	}, nil
}

func (a *App) mcpToolOrdersDelete(ctx context.Context, _ *mcpRequestContext, in mcpOrderTargetInput) (map[string]any, error) {
	o, err := a.resolveMCPOrder(ctx, in.ID, in.OrderID)
	if err != nil {
		return nil, err
	}
	count, err := a.Store.deleteOrders(ctx, "id=$1", 1, o.ID)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, userError("订单不存在")
	}
	return map[string]any{
		"deleted":  true,
		"id":       strconv.FormatInt(o.ID, 10),
		"order_id": o.OrderID,
		"pay_id":   o.PayID,
	}, nil
}

func (a *App) mcpToolOrdersCleanupExpired(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	now := time.Now().Unix()
	count, err := a.Store.deleteOrders(ctx, expiredCondition, 200, now)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"deleted_count": count,
		"batch_limit":   200,
		"message":       fmt.Sprintf("已删除%d笔过期订单；每批最多200笔，可继续执行", count),
	}, nil
}

func (a *App) mcpToolOrdersCleanupOld(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	now := time.Now().Unix()
	count, err := a.Store.deleteOrders(ctx, "create_date<$2 AND (state=1 OR "+expiredCondition+")", 200, now, now-604800)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"deleted_count": count,
		"batch_limit":   200,
		"message":       fmt.Sprintf("已删除%d笔七天前历史订单；每批最多200笔，可继续执行", count),
	}, nil
}

func (a *App) mcpToolQRCodesList(ctx context.Context, _ *mcpRequestContext, in mcpQRCodesListInput) (map[string]any, error) {
	page, limit, err := parseMCPPageLimit(in.Page, in.Limit, 20)
	if err != nil {
		return nil, err
	}
	direction := "asc"
	if in.Sort != "" {
		direction = strings.ToLower(trimASCII(in.Sort))
	}
	if direction != "asc" && direction != "desc" {
		return nil, userError("排序必须为 asc 或 desc")
	}
	var total int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM pay_qrcode WHERE type=1").Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.Store.Pool.Query(ctx, fmt.Sprintf(`SELECT id::text,pay_url,price::text,type
		FROM pay_qrcode WHERE type=1 ORDER BY price %s LIMIT $1 OFFSET $2`, direction), limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []qrRow{}
	for rows.Next() {
		var row qrRow
		if err := rows.Scan(&row.ID, &row.PayURL, &row.Price, &row.Type); err != nil {
			return nil, err
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total,
		"page":  page,
		"limit": limit,
		"items": items,
	}, nil
}

func (a *App) mcpToolQRCodesAdd(ctx context.Context, _ *mcpRequestContext, in mcpQRCodeAddInput) (map[string]any, error) {
	raw := trimASCII(in.PayURL)
	if raw == "" {
		return nil, userError("二维码内容不能为空")
	}
	if !cleanText(raw) || utf8.RuneCountInString(raw) > 255 {
		return nil, userError("二维码内容必须为有效文本且不能超过 255 个字符")
	}
	amount, err := cents(trimASCII(in.Price))
	if err != nil {
		return nil, userError("金额必须为 0.01 至 99999999.99 的两位小数")
	}
	formatted := money(amount)
	var id int64
	err = a.Store.Pool.QueryRow(ctx, `INSERT INTO pay_qrcode (type,pay_url,price)
		VALUES (1,$1,$2) ON CONFLICT (type,price) DO NOTHING RETURNING id`, raw, formatted).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, userError("金额 " + formatted + " 元的二维码已存在，保存失败")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":      strconv.FormatInt(id, 10),
		"pay_url": raw,
		"price":   formatted,
		"type":    1,
	}, nil
}

func (a *App) mcpToolQRCodesDelete(ctx context.Context, _ *mcpRequestContext, in mcpQRCodeDeleteInput) (map[string]any, error) {
	id, err := parseMCPRecordID(in.ID)
	if err != nil {
		return nil, err
	}
	tag, err := a.Store.Pool.Exec(ctx, "DELETE FROM pay_qrcode WHERE id=$1", id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, userError("定额二维码不存在")
	}
	return map[string]any{
		"deleted": true,
		"id":      strconv.FormatInt(id, 10),
	}, nil
}

func (a *App) mcpToolQRCodesDecode(ctx context.Context, _ *mcpRequestContext, in mcpQRCodeDecodeInput) (map[string]any, error) {
	raw := trimASCII(in.ImageBase64)
	if raw == "" {
		return nil, userError("请提供二维码图片 Base64 数据")
	}
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		_, payload, ok := strings.Cut(raw, ",")
		if !ok {
			return nil, userError("图片编码无效")
		}
		raw = payload
	}
	select {
	case a.qrSlots <- struct{}{}:
		defer func() { <-a.qrSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	text, err := decodeBase64(raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"pay_url": text}, nil
}

func (a *App) mcpToolQRCodesEncode(_ context.Context, _ *mcpRequestContext, in mcpQRCodeEncodeInput) (map[string]any, error) {
	png, err := qrPNG(in.URL)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content_type": "image/png",
		"size_bytes":   len(png),
		"base64":       base64.StdEncoding.EncodeToString(png),
	}, nil
}

func (a *App) readMCPSettingsMap(ctx context.Context, q queryer) (map[string]any, error) {
	cfg, err := getSettings(ctx, q, "user", "key", "lastheart", "lastpay", "jkstate", "close", "wxpay", "pid", "email", "time_interval", "pay_num", "bd_num", "pay_voice")
	if err != nil {
		return nil, err
	}
	if textSetting(cfg, "key", "") == "" {
		return nil, userError("通讯密钥缺失，请检查配置并重新初始化")
	}
	now := time.Now().Unix()
	jk := monitorState(cfg, now)
	jkVal := ""
	if jk != nil {
		jkVal = *jk
	}
	lastHeart, _ := strconv.ParseInt(textSetting(cfg, "lastheart", "0"), 10, 64)
	lastPay, _ := strconv.ParseInt(textSetting(cfg, "lastpay", "0"), 10, 64)
	return map[string]any{
		"user":                textSetting(cfg, "user", ""),
		"pid":                 textSetting(cfg, "pid", ""),
		"key":                 textSetting(cfg, "key", ""),
		"wxpay":               textSetting(cfg, "wxpay", ""),
		"email":               textSetting(cfg, "email", ""),
		"close":               textSetting(cfg, "close", "5"),
		"time_interval":       textSetting(cfg, "time_interval", "0"),
		"pay_num":             textSetting(cfg, "pay_num", "0"),
		"bd_num":              textSetting(cfg, "bd_num", "0"),
		"pay_voice":           textSetting(cfg, "pay_voice", "0"),
		"last_heart":          lastHeart,
		"last_pay":            lastPay,
		"jkstate":             jkVal,
		"monitor_state_label": monitorStateLabel(jkVal),
	}, nil
}

func (a *App) mcpToolSettingsGet(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	return a.readMCPSettingsMap(ctx, a.Store.Pool)
}

func (a *App) mcpToolSettingsSave(ctx context.Context, rc *mcpRequestContext, in mcpSettingsSaveInput) (map[string]any, error) {
	patch := map[string]string{}
	for name, field := range map[string]*string{
		"key": in.Key, "pid": in.PID, "close": in.Close, "wxpay": in.WxPay,
		"email": in.Email, "timeInterval": in.TimeInterval, "payNum": in.PayNum, "bdNum": in.BdNum,
	} {
		if field != nil {
			patch[name] = *field
		}
	}
	values, err := validateSettingsPatch(patch)
	if err != nil {
		return nil, err
	}
	if in.PayVoice != nil {
		v := trimASCII(*in.PayVoice)
		if v != "0" && v != "1" {
			return nil, userError("pay_voice 必须为 0 或 1")
		}
		values["pay_voice"] = v
	}
	if len(values) == 0 {
		return nil, userError("请至少提供一个需要更新的系统设置字段")
	}
	var snapshot map[string]any
	err = pgx.BeginFunc(ctx, a.Store.Pool, func(tx pgx.Tx) error {
		if err := setSettings(ctx, tx, values); err != nil {
			return err
		}
		if !rc.Identity.allows("settings", "read") {
			snapshot = map[string]any{"saved": true}
			return nil
		}
		var err error
		snapshot, err = a.readMCPSettingsMap(ctx, tx)
		return err
	})
	return snapshot, err
}

func (a *App) readMCPEmailMap(ctx context.Context, q queryer) (map[string]any, error) {
	cfg, err := getSettings(ctx, q, "e_host", "e_port", "e_from_name", "e_user_name", "e_password", "e_from", "e_encryption")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"host":                textSetting(cfg, "e_host", ""),
		"port":                textSetting(cfg, "e_port", ""),
		"encryption":          textSetting(cfg, "e_encryption", "ssl"),
		"from_name":           textSetting(cfg, "e_from_name", ""),
		"user_name":           textSetting(cfg, "e_user_name", ""),
		"from":                textSetting(cfg, "e_from", ""),
		"password_configured": textSetting(cfg, "e_password", "") != "",
	}, nil
}

func (a *App) mcpToolEmailGet(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	return a.readMCPEmailMap(ctx, a.Store.Pool)
}

func (a *App) mcpToolEmailSave(ctx context.Context, rc *mcpRequestContext, in mcpEmailSaveInput) (map[string]any, error) {
	if in.Host == nil && in.Port == nil && in.Encryption == nil && in.FromName == nil && in.UserName == nil && in.Password == nil && in.From == nil {
		return nil, userError("请至少提供一个需要更新的邮箱配置字段")
	}
	var snapshot map[string]any
	err := pgx.BeginFunc(ctx, a.Store.Pool, func(tx pgx.Tx) error {
		keys := []string{"e_host", "e_port", "e_from_name", "e_user_name", "e_from", "e_encryption"}
		current := map[string]*string{}
		rows, err := tx.Query(ctx, "SELECT vkey,vvalue FROM setting WHERE vkey=ANY($1) FOR UPDATE", keys)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			var v *string
			if err := rows.Scan(&k, &v); err != nil {
				rows.Close()
				return err
			}
			current[k] = v
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		merged := map[string]string{
			"host":       textSetting(current, "e_host", ""),
			"port":       textSetting(current, "e_port", ""),
			"from_name":  textSetting(current, "e_from_name", ""),
			"user_name":  textSetting(current, "e_user_name", ""),
			"from":       textSetting(current, "e_from", ""),
			"encryption": textSetting(current, "e_encryption", "ssl"),
		}
		fields := map[string]*string{
			"host": in.Host, "port": in.Port, "from_name": in.FromName, "user_name": in.UserName,
			"from": in.From, "encryption": in.Encryption, "password": in.Password,
		}
		for name, field := range fields {
			if field != nil {
				merged[name] = *field
			}
		}
		values, err := validateMail(merged)
		if err != nil {
			return err
		}
		// Validate host/port together, but leave omitted fields (including
		// unconfigured NULL columns) untouched.
		for name, field := range fields {
			if field == nil {
				delete(values, "e_"+name)
			}
		}
		if err := setSettings(ctx, tx, values); err != nil {
			return err
		}
		if !rc.Identity.allows("email", "read") {
			snapshot = map[string]any{"saved": true}
			return nil
		}
		snapshot, err = a.readMCPEmailMap(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (a *App) mcpToolEmailSendTest(ctx context.Context, rc *mcpRequestContext, in mcpEmailTestInput) (map[string]any, error) {
	to := trimASCII(in.To)
	if to == "" {
		cfg, err := getSettings(ctx, a.Store.Pool, "email")
		if err != nil {
			return nil, err
		}
		to = trimASCII(textSetting(cfg, "email", ""))
		if to == "" {
			return nil, userError("请传入收件人邮箱 to，或先在系统设置中配置补单通知邮箱")
		}
	}
	if !validEmail(to) {
		return nil, userError("收件人邮箱格式错误")
	}
	subject := trimASCII(in.Subject)
	if subject == "" {
		subject = "V免签 SMTP 测试邮件"
	}
	if !cleanText(subject) || utf8.RuneCountInString(subject) > 200 {
		return nil, userError("邮件标题格式错误或超过 200 字符")
	}
	content := in.Content
	if content == "" {
		content = "这是一封由 V免签 MCP 服务触发的 SMTP 配置测试邮件。"
	}
	if !validText(content) || len(content) > 4096 {
		return nil, userError("邮件正文无效或超过 4096 字节")
	}
	sent, err := a.auxiliaryMail(ctx, []string{to}, subject, html.EscapeString(content))
	if err != nil {
		return nil, mcpToolAuditError{code: "smtp_failed", message: "测试邮件发送失败，请检查 SMTP 配置与服务状态"}
	}
	if !sent {
		return nil, userError("SMTP 尚未完整配置，请先配置服务器主机与登录账号")
	}
	result := map[string]any{"sent": true, "subject": subject}
	if trimASCII(in.To) != "" || rc.Identity.allows("settings", "read") {
		result["to"] = to
	}
	return result, nil
}

func (a *App) mcpToolMonitorStatus(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	cfg, err := getSettings(ctx, a.Store.Pool, "lastheart", "lastpay", "jkstate")
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	jk := monitorState(cfg, now)
	jkVal := ""
	if jk != nil {
		jkVal = *jk
	}
	lastHeart, _ := strconv.ParseInt(textSetting(cfg, "lastheart", "0"), 10, 64)
	lastPay, _ := strconv.ParseInt(textSetting(cfg, "lastpay", "0"), 10, 64)
	return map[string]any{
		"jkstate":     jkVal,
		"state_label": monitorStateLabel(jkVal),
		"last_heart":  lastHeart,
		"last_pay":    lastPay,
		"server_time": now,
	}, nil
}

func (a *App) mcpToolMonitorQRCode(ctx context.Context, rc *mcpRequestContext, in mcpMonitorQRInput) (map[string]any, error) {
	cfg, err := getSettings(ctx, a.Store.Pool, "key")
	if err != nil {
		return nil, err
	}
	key := textSetting(cfg, "key", "")
	if key == "" {
		return nil, userError("请先配置通讯密钥")
	}
	host := rc.Host
	if in.Host != "" {
		host = in.Host
	}
	if err := validateBindHost(host); err != nil {
		return nil, err
	}
	binding := host + "/" + key
	png, err := qrPNG(binding)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"host":              host,
		"binding_text":      binding,
		"content_type":      "image/png",
		"qrcode_png_base64": base64.StdEncoding.EncodeToString(png),
	}, nil
}

func (a *App) mcpToolMonitorHeartbeat(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	now := time.Now().Unix()
	if err := setSettings(ctx, a.Store.Pool, map[string]string{
		"lastheart": strconv.FormatInt(now, 10),
		"jkstate":   "1",
	}); err != nil {
		return nil, err
	}
	return map[string]any{
		"jkstate":     "1",
		"state_label": monitorStateLabel("1"),
		"last_heart":  now,
	}, nil
}

func (a *App) mcpToolMonitorPushPayment(ctx context.Context, _ *mcpRequestContext, in mcpMonitorPushInput) (map[string]any, error) {
	price := trimASCII(in.Price)
	if _, err := cents(price); err != nil {
		return nil, userError("支付金额格式错误")
	}
	if in.TransMemo != "" && !monitorMemoPattern.MatchString(in.TransMemo) {
		return nil, userError("订单备注格式错误，必须为正整数订单主键 ID")
	}
	if !eventPattern.MatchString(in.EventID) {
		return nil, userError("请提供稳定的收款事件编号 event_id")
	}
	matched, duplicate, err := a.Store.acceptPayment(ctx, price, in.TransMemo, in.EventID)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if err := setSettings(ctx, a.Store.Pool, map[string]string{"lastpay": strconv.FormatInt(now, 10)}); err != nil {
		return nil, err
	}
	msg := "收款已确认，通知已入队"
	if duplicate && matched {
		msg = "收款事件已处理（幂等重复）"
	} else if duplicate && !matched {
		msg = "未匹配的收款事件已记录（幂等重复）"
	} else if !matched {
		msg = "收款事件已记录，但未匹配到待支付订单"
	}
	return map[string]any{
		"matched":   matched,
		"duplicate": duplicate,
		"price":     price,
		"event_id":  in.EventID,
		"last_pay":  now,
		"message":   msg,
	}, nil
}

func (a *App) mcpToolPaymentEventsList(ctx context.Context, _ *mcpRequestContext, in mcpPaymentEventsListInput) (map[string]any, error) {
	page, limit, err := parseMCPPageLimit(in.Page, in.Limit, 20)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(in.OrderID) > 255 || !cleanText(in.OrderID) {
		return nil, userError("云端订单编号格式错误")
	}
	where := "TRUE"
	args := []any{}
	if oid := trimASCII(in.OrderID); oid != "" {
		args = append(args, oid)
		where += fmt.Sprintf(" AND order_id=$%d", len(args))
	}
	if in.UnmatchedOnly {
		where += " AND order_id IS NULL"
	}
	var total int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM payment_event WHERE "+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	limitIdx := len(args) + 1
	args = append(args, limit, (page-1)*limit)
	rows, err := a.Store.Pool.Query(ctx, fmt.Sprintf(`SELECT event_key,payload_hash,order_id,received_at
		FROM payment_event WHERE %s ORDER BY received_at DESC, event_key DESC LIMIT $%d OFFSET $%d`, where, limitIdx, limitIdx+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var eventKey, payloadHash string
		var orderID *string
		var receivedAt int64
		if err := rows.Scan(&eventKey, &payloadHash, &orderID, &receivedAt); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"event_key":    eventKey,
			"payload_hash": payloadHash,
			"order_id":     orderID,
			"matched":      orderID != nil,
			"received_at":  receivedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total,
		"page":  page,
		"limit": limit,
		"items": items,
	}, nil
}

func (a *App) mcpToolNotifyJobsList(ctx context.Context, _ *mcpRequestContext, in mcpNotifyJobsListInput) (map[string]any, error) {
	page, limit, err := parseMCPPageLimit(in.Page, in.Limit, 20)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(in.OrderID) > 255 || !cleanText(in.OrderID) {
		return nil, userError("订单编号格式错误")
	}
	where := "TRUE"
	args := []any{}
	if status := trimASCII(in.Status); status != "" {
		switch status {
		case "pending", "sending", "failed", "sent":
		default:
			return nil, userError("通知状态必须为 pending、sending、failed 或 sent")
		}
		args = append(args, status)
		where += fmt.Sprintf(" AND j.status=$%d", len(args))
	}
	if oid := trimASCII(in.OrderID); oid != "" {
		idx := len(args) + 1
		args = append(args, oid)
		where += fmt.Sprintf(" AND (o.order_id=$%d OR o.pay_id=$%d)", idx, idx)
	}
	var total int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM notify_job j JOIN pay_order o ON o.id=j.order_pk WHERE "+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	limitIdx := len(args) + 1
	args = append(args, limit, (page-1)*limit)
	rows, err := a.Store.Pool.Query(ctx, fmt.Sprintf(`SELECT j.order_pk::text,o.order_id,o.pay_id,o.price::text,o.really_price::text,o.state,o.notify_url,
		j.status,j.attempts,j.next_attempt,j.locked_until,j.last_error,j.updated_at
		FROM notify_job j JOIN pay_order o ON o.id=j.order_pk
		WHERE %s ORDER BY j.updated_at DESC, j.order_pk DESC LIMIT $%d OFFSET $%d`, where, limitIdx, limitIdx+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var orderPK, oid, payID, price, reallyPrice, notifyURL, status, lastError string
		var orderState, attempts int
		var nextAttempt, lockedUntil, updatedAt int64
		if err := rows.Scan(&orderPK, &oid, &payID, &price, &reallyPrice, &orderState, &notifyURL, &status, &attempts, &nextAttempt, &lockedUntil, &lastError, &updatedAt); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"order_pk":          orderPK,
			"order_id":          oid,
			"pay_id":            payID,
			"price":             price,
			"really_price":      reallyPrice,
			"order_state":       orderState,
			"order_state_label": orderStateLabel(orderState),
			"notify_url":        notifyURL,
			"status":            status,
			"attempts":          attempts,
			"next_attempt":      nextAttempt,
			"locked_until":      lockedUntil,
			"last_error":        lastError,
			"updated_at":        updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total,
		"page":  page,
		"limit": limit,
		"items": items,
	}, nil
}

func (a *App) mcpToolNotifyRunDue(ctx context.Context, _ *mcpRequestContext, in mcpNotifyRunDueInput) (map[string]any, error) {
	limit := int64(20)
	if in.Limit != nil {
		limit = *in.Limit
	}
	if limit < 1 || limit > 100 {
		return nil, userError("limit 必须为 1 至 100 的整数")
	}
	processed, err := a.RunDue(ctx, int(limit), nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"processed": processed,
		"limit":     limit,
	}, nil
}

func (a *App) mcpToolMaintenanceCleanup(ctx context.Context, _ *mcpRequestContext, _ mcpEmptyInput) (map[string]any, error) {
	expired, err := a.Cleanup(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"expired_orders": expired,
		"message":        fmt.Sprintf("维护清理完成，本次标记过期订单 %d 笔", expired),
	}, nil
}
