package govmq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (a *App) admin(w http.ResponseWriter, r *http.Request, action string) error {
	sess, err := a.validSession(r.Context(), w, r)
	if err != nil {
		return err
	}
	if sess == nil {
		writeJSON(w, 401, response(-1, "未登录", nil))
		return nil
	}
	if r.Method != "GET" && !validCSRF(sess.CSRF, r.Header.Get("X-CSRF-Token")) {
		writeJSON(w, 403, response(-1, "页面会话已失效，请刷新后重试", nil))
		return nil
	}
	w.Header().Set("Cache-Control", "no-store")
	if action == "changecredentials" {
		return a.changeCredentials(w, r, sess)
	}
	m, err := parameters(r)
	if err != nil {
		return a.adminValidationError(w, action, err)
	}
	var data any = ok()
	switch action {
	case "getmenu":
		data = menu()
	case "getmain":
		data, err = a.stats(r.Context())
	case "getsettings":
		data, err = a.settings(r.Context())
	case "getmonitorqrcode":
		var cfg map[string]*string
		cfg, err = getSettings(r.Context(), a.Store.Pool, "key")
		if err != nil {
			return err
		}
		key := textSetting(cfg, "key", "")
		if key == "" {
			return userError("请先配置通讯密钥")
		}
		host := r.Host
		if supplied, ok := m["host"]; ok {
			host = supplied
		}
		if err = validateBindHost(host); err != nil {
			return err
		}
		var png []byte
		png, err = qrPNG(host + "/" + key)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(len(png)))
		_, err = w.Write(png)
		return err
	case "savesetting":
		var values map[string]string
		values, err = validateSettings(m)
		if err == nil {
			err = setSettings(r.Context(), a.Store.Pool, values)
		}
	case "setemail":
		var values map[string]string
		values, err = validateMail(m)
		if err == nil {
			err = setSettings(r.Context(), a.Store.Pool, values)
		}
	case "getemail":
		data, err = a.emailSettings(r.Context())
	case "addpayqrcode":
		if m["type"] != "1" {
			err = userError("当前仅支持微信二维码")
			break
		}
		raw := trimASCII(m["pay_url"])
		if raw == "" {
			err = userError("二维码内容不能为空")
			break
		}
		if !cleanText(raw) || len([]rune(raw)) > 255 {
			err = userError("二维码内容必须为有效文本且不能超过 255 个字符")
			break
		}
		var amount int64
		amount, err = cents(trimASCII(m["price"]))
		if err != nil {
			err = userError("金额必须为 0.01 至 99999999.99 的两位小数")
			break
		}
		tag, e := a.Store.Pool.Exec(r.Context(), "INSERT INTO pay_qrcode (type,pay_url,price) VALUES (1,$1,$2) ON CONFLICT (type,price) DO NOTHING", raw, money(amount))
		err = e
		if err == nil && tag.RowsAffected() == 0 {
			err = userError("金额 " + money(amount) + " 元的二维码已存在，保存失败")
		}
	case "getpayqrcodes", "getorders":
		data, err = a.list(r.Context(), m, action == "getorders")
	case "delpayqrcode", "delorder", "setbd":
		var id int64
		id, err = recordID(m)
		if err != nil {
			break
		}
		switch action {
		case "delpayqrcode":
			_, err = a.Store.Pool.Exec(r.Context(), "DELETE FROM pay_qrcode WHERE id=$1", id)
		case "delorder":
			var count int64
			count, err = a.Store.deleteOrders(r.Context(), "id=$1", 1, id)
			if err == nil && count == 0 {
				err = userError("订单不存在")
			}
		case "setbd":
			err = a.Store.confirmManually(r.Context(), id)
			data = response(1, "收款已确认，请在订单列表查看通知状态", nil)
		}
	case "delgqorder", "dellastorder":
		var count int64
		now := time.Now().Unix()
		if action == "delgqorder" {
			count, err = a.Store.deleteOrders(r.Context(), expiredCondition, 200, now)
		} else {
			count, err = a.Store.deleteOrders(r.Context(), "create_date<$2 AND (state=1 OR "+expiredCondition+")", 200, now, now-604800)
		}
		data = response(1, fmt.Sprintf("已删除%d笔；每批最多200笔，可继续执行", count), nil)
	case "getmcptokens":
		page, limit, pageErr := adminMCPPage(m, 100)
		if pageErr != nil {
			return a.adminValidationError(w, action, pageErr)
		}
		var items []mcpTokenView
		var count, active int64
		items, count, active, err = a.Store.listMCPTokens(r.Context(), page, limit)
		if err == nil {
			origins := []string{}
			if allowed, oErr := a.Store.Config.mcpAllowedOrigins(); oErr == nil {
				for origin := range allowed {
					origins = append(origins, origin)
				}
				sort.Strings(origins)
			}
			data = response(1, "成功", map[string]any{
				"enabled":         a.Store.Config.MCPEnabled,
				"endpoint":        "/mcp",
				"allowed_origins": origins,
				"scope_catalog":   mcpScopeCatalog,
				"count":           count,
				"active_count":    active,
				"page":            page,
				"limit":           limit,
				"items":           items,
			})
		}
	case "createmcptoken":
		var scopes []string
		var expiresIn int64
		scopes, err = parseMCPScopes(m["scopes"])
		if err == nil {
			expiresIn, err = parseMCPExpiresIn(m["expiresIn"])
		}
		if err == nil {
			var created mcpCreatedToken
			created, err = a.Store.createMCPToken(r.Context(), sess, m["name"], scopes, expiresIn)
			if err == nil {
				data = response(1, "MCP 令牌已创建，请立即保存明文令牌", created)
			}
		}
	case "revokemcptoken", "deletemcptoken":
		var id int64
		id, err = recordID(m)
		if err == nil {
			if action == "revokemcptoken" {
				err = a.Store.revokeMCPToken(r.Context(), id)
				if err == nil {
					data = response(1, "MCP 令牌已撤销", nil)
				}
			} else {
				err = a.Store.deleteMCPToken(r.Context(), id)
				if err == nil {
					data = response(1, "MCP 令牌已删除", nil)
				}
			}
		}
	case "getmcpaudit":
		page, limit, pageErr := adminMCPPage(m, 20)
		if pageErr != nil {
			return a.adminValidationError(w, action, pageErr)
		}
		var tokenID int64
		if m["tokenId"] != "" {
			tokenID, err = parseMCPRecordID(m["tokenId"])
		}
		if err == nil {
			var items []mcpAuditView
			var count int64
			items, count, err = a.Store.listMCPAudit(r.Context(), tokenID, page, limit)
			if err == nil {
				data = response(1, "成功", map[string]any{
					"items": items,
					"count": count,
					"page":  page,
					"limit": limit,
				})
			}
		}
	}
	if err != nil {
		return a.adminValidationError(w, action, err)
	}
	writeJSON(w, 200, data)
	return nil
}
func (a *App) adminValidationError(w http.ResponseWriter, action string, err error) error {
	if action == "getorders" || action == "getpayqrcodes" {
		if ue, ok := err.(userError); ok {
			writeJSON(w, 200, map[string]any{"code": -1, "msg": ue.Error(), "data": []any{}, "count": 0})
			return nil
		}
	}
	return err
}
func adminMCPPage(m map[string]string, defaultLimit int64) (int64, int64, error) {
	page, limit := int64(1), defaultLimit
	for _, f := range []struct {
		name string
		max  int64
		dest *int64
	}{{"page", 2147483647, &page}, {"limit", 100, &limit}} {
		if v := m[f.name]; v != "" {
			n, err := boundedInt(v, 1, f.max)
			if err != nil {
				return 0, 0, userError(fmt.Sprintf("%s 必须为 1 至 %d 的整数", f.name, f.max))
			}
			*f.dest = n
		}
	}
	return page, limit, nil
}

func menu() []map[string]any {
	item := func(name, link string) map[string]any {
		return map[string]any{"name": name, "type": "url", "url": link + "?t=" + fmt.Sprint(time.Now().Unix())}
	}
	return []map[string]any{item("系统设置", "admin/setting.html"), item("监控端设置", "admin/jk.html"), item("邮箱设置", "admin/email.html"), item("MCP 服务", "admin/mcp.html"), item("订单列表", "admin/orderlist.html"), {"name": "微信二维码", "type": "menu", "node": []map[string]any{item("添加", "admin/addwxqrcode.html"), item("管理", "admin/wxqrcodelist.html")}}, item("Api说明", "api.html")}
}
func (a *App) stats(ctx context.Context) (any, error) {
	today := time.Now().In(localTimezone)
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, localTimezone).Unix()
	end := start + 86400
	var count, success, closed, total int64
	var dailyMoney, totalMoney string
	err := a.Store.Pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE state IN (1,2)),count(*) FILTER (WHERE `+expiredCondition+`),coalesce(sum(price) FILTER (WHERE state IN (1,2)),0)::text FROM pay_order WHERE create_date>=$2 AND create_date<$3`, today.Unix(), start, end).Scan(&count, &success, &closed, &dailyMoney)
	if err != nil {
		return nil, err
	}
	err = a.Store.Pool.QueryRow(ctx, "SELECT count(*),coalesce(sum(price) FILTER (WHERE state IN (1,2)),0)::text FROM pay_order").Scan(&total, &totalMoney)
	if err != nil {
		return nil, err
	}
	var version string
	if err = a.Store.Pool.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		return nil, err
	}
	return response(1, "成功", map[string]any{"todayOrder": count, "todaySuccessOrder": success, "todayCloseOrder": closed, "todayMoney": json.Number(dailyMoney), "countOrder": total, "countMoney": json.Number(totalMoney), "GO_VERSION": runtime.Version(), "OS": runtime.GOOS, "SERVER": "Go net/http", "PostgreSQL": version, "Framework": "net/http", "RunTime": uptime(), "ver": "V2.7-Go", "QR": "Go ZXing"}), nil
}

func uptime() any {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return false
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return false
	}
	minutes := int64(seconds) / 60
	days, hours, mins := minutes/1440, (minutes%1440)/60, minutes%60
	text := ""
	if days != 0 {
		text += fmt.Sprint(days) + "天"
	}
	if hours != 0 {
		text += fmt.Sprint(hours) + "小时"
	}
	if mins != 0 {
		text += fmt.Sprint(mins) + "分钟"
	}
	return text
}
func (a *App) decode(w http.ResponseWriter, r *http.Request) error {
	sess, err := a.validSession(r.Context(), w, r)
	if err != nil {
		return err
	}
	if sess == nil {
		writeJSON(w, 403, response(-1, "未登录或会话已失效", ""))
		return nil
	}
	if !validCSRF(sess.CSRF, r.Header.Get("X-CSRF-Token")) {
		writeJSON(w, 403, response(-1, "页面会话已失效，请刷新后重试", ""))
		return nil
	}
	select {
	case a.qrSlots <- struct{}{}:
		defer func() { <-a.qrSlots }()
	case <-r.Context().Done():
		return r.Context().Err()
	}
	text, err := decodeUpload(r)
	if err != nil {
		if ue, ok := err.(userError); ok {
			writeJSON(w, 200, response(-1, ue.Error(), ""))
			return nil
		}
		return err
	}
	writeJSON(w, 200, response(1, "识别成功", text))
	return nil
}
func (a *App) payPage(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	m, parseErr := parameters(r)
	id := m["orderId"]
	if parseErr != nil || id == "0" || !regexp.MustCompile(`^[0-9]{1,255}$`).MatchString(id) {
		writeJSON(w, 400, map[string]any{"code": 0, "msg": "云端订单编号为空或格式错误"})
		return nil
	}
	o, err := findOrder(r.Context(), a.Store.Pool, "order_id=$1", id)
	if err != nil {
		return err
	}
	if o == nil {
		writeJSON(w, 404, map[string]any{"code": -1, "msg": "云端订单编号不存在"})
		return nil
	}
	now := time.Now().Unix()
	state := o.effectiveState(now)
	expired := state == orderExpired
	ua := strings.ToLower(r.UserAgent())
	mobile := regexp.MustCompile(`(?i)nokia|sony|ericsson|mot|samsung|htc|sgh|lg|sharp|sie-|philips|panasonic|alcatel|lenovo|iphone|ipod|blackberry|meizu|android|netfront|symbian|ucweb|windowsce|palm|operamini|operamobi|openwave|nexusone|cldc|midp|wap|mobile`).MatchString(ua) || r.Header.Get("X-Wap-Profile") != "" || strings.Contains(strings.ToLower(r.Header.Get("Via")), "wap")
	if _, present := r.Header["X-Wap-Profile"]; present {
		mobile = true
	}
	accept := r.Header.Get("Accept")
	wml, htmlIndex := strings.Index(accept, "vnd.wap.wml"), strings.Index(accept, "text/html")
	if wml >= 0 && (htmlIndex < 0 || wml < htmlIndex) {
		mobile = true
	}
	cfg, err := getSettings(r.Context(), a.Store.Pool, "pay_voice")
	if err != nil {
		return err
	}
	data := map[string]any{"Order": o, "Expired": expired, "IsWechat": o.Type == 1, "QRContent": o.PayURL, "Created": time.Unix(o.CreateDate, 0).In(localTimezone).Format("2006-01-02 15:04:05"), "Pending": state == 0, "Mobile": mobile, "Voice": state == 0 && !strings.Contains(ua, "alipay") && textSetting(cfg, "pay_voice", "0") == "1", "Payment": map[string]any{"orderId": o.OrderID, "state": state, "remainingSeconds": max(0, o.ExpiresAt-now)}}
	var b strings.Builder
	if err = a.PayTemplate.Execute(&b, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_, err = io.WriteString(w, b.String())
	return err
}
