package govmq

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"govmq/internal/merchant"
)

// Version 2 signs a JSON array of ASCII fields in a fixed order, including the
// route and protocol version. A field boundary can never change its meaning.
const monitorMode = "HMAC-SHA256"

func monitorSignature(m map[string]string, route string) (string, error) {
	if m["sign_version"] != "2" || m["sign_type"] != monitorMode {
		return "", userError("请使用 v2 HMAC-SHA256 监控协议")
	}
	if !freshTimestamp(m["t"]) {
		return "", userError("客户端时间错误")
	}
	fields := []string{"govmq-monitor", "2", route, m["t"]}
	if route == "/appPush" {
		if m["type"] != "1" {
			return "", userError("当前仅支持微信支付回调")
		}
		if _, err := cents(m["price"]); err != nil {
			return "", userError("支付金额格式错误")
		}
		if memo := m["transMemo"]; memo != "" && !monitorMemoPattern.MatchString(memo) {
			return "", userError("订单备注格式错误")
		}
		if !eventPattern.MatchString(m["event_id"]) {
			return "", userError("请提供稳定的收款事件编号")
		}
		fields = append(fields, m["type"], m["price"], m["transMemo"], m["event_id"])
	}
	raw, err := json.Marshal(fields)
	return string(raw), err
}
func (a *App) monitor(w http.ResponseWriter, r *http.Request, p string) error {
	m, err := parameters(r)
	if err != nil {
		return err
	}
	payload, err := monitorSignature(m, p)
	if err != nil {
		return err
	}
	cfg, err := getSettings(r.Context(), a.Store.Pool, "key", "lastheart", "lastpay", "jkstate")
	if err != nil {
		return err
	}
	key := textSetting(cfg, "key", "")
	if key == "" || !equal(merchant.SignPayload(payload, key, monitorMode), m["sign"]) {
		return userError("签名校验不通过")
	}
	if p == "/getState" {
		cfg["jkstate"] = monitorState(cfg, time.Now().Unix())
		writeJSON(w, 200, response(1, "成功", map[string]any{"lastheart": cfg["lastheart"], "lastpay": cfg["lastpay"], "jkstate": cfg["jkstate"]}))
		return nil
	}
	if p == "/appHeart" {
		err = setSettings(r.Context(), a.Store.Pool, map[string]string{"lastheart": fmt.Sprint(time.Now().Unix()), "jkstate": "1"})
		if err == nil {
			writeJSON(w, 200, ok())
		}
		return err
	}
	matched, duplicate, err := a.Store.acceptPayment(r.Context(), m["price"], m["transMemo"], m["event_id"])
	if err != nil {
		return err
	}
	if err = setSettings(r.Context(), a.Store.Pool, map[string]string{"lastpay": fmt.Sprint(time.Now().Unix())}); err != nil {
		return err
	}
	if !matched {
		return userError("未匹配到待支付订单")
	}
	msg := "收款已确认，通知已入队"
	if duplicate {
		msg = "收款事件已处理"
	}
	writeJSON(w, 200, response(1, msg, nil))
	return nil
}

// Online status is a read-time projection. An unbound monitor remains unbound.
func monitorState(cfg map[string]*string, now int64) *string {
	state := cfg["jkstate"]
	if state == nil || *state != "1" {
		return state
	}
	last, err := strconv.ParseInt(textSetting(cfg, "lastheart", ""), 10, 64)
	if err != nil || last < now-60 {
		offline := "0"
		return &offline
	}
	return state
}
