package govmq

import (
	"net/http"
	"strconv"
	"time"
	"govmq/internal/merchant"
)

func (a *App) create(w http.ResponseWriter, r *http.Request) error {
	m, err := parameters(r)
	if err != nil {
		return err
	}
	if err = assertUnambiguous(m); err != nil {
		return err
	}
	required := [][2]string{{"pid", "商户ID"}, {"out_trade_no", "商户订单号"}, {"money", "订单金额"}, {"notify_url", "异步回调地址"}, {"return_url", "同步回调地址"}, {"name", "商品名称"}, {"sign", "签名"}, {"sign_type", "签名类型"}}
	for _, f := range required {
		if m[f[0]] == "" {
			return userError("请传入" + f[1])
		}
	}
	cfg, err := readMerchant(r.Context(), a.Store.Pool)
	if err != nil {
		return err
	}
	if m["pid"] != cfg.PID {
		return userError("商户ID错误")
	}
	if m["type"] != "wxpay" {
		return userError("当前仅支持微信支付，请传入 wxpay")
	}
	price, err := parseOrderAmount(m["money"])
	if err != nil {
		return err
	}
	if !merchant.Supported(m["sign_type"]) {
		return userError("签名类型不受支持")
	}
	signed := map[string]string{}
	for k, v := range m {
		if k != "sign" && k != "sign_type" {
			signed[k] = v
		}
	}
	mode := merchant.Mode(m["sign_type"])
	if !equal(merchant.Sign(signed, cfg.Key, mode), m["sign"]) {
		return userError("签名错误")
	}
	isHTML := "1"
	if v, ok := m["isHtml"]; ok {
		isHTML = v
	}
	if isHTML != "0" && isHTML != "1" {
		return userError("isHtml 仅支持 0 或 1")
	}
	if !validURL(m["notify_url"]) || !validURL(m["return_url"]) {
		return userError("回调地址必须使用公网 HTTPS 地址，端口范围为 1-65535")
	}
	param := m["sitename"] + "_" + m["name"]
	for _, v := range []string{m["out_trade_no"], param, m["notify_url"], m["return_url"]} {
		if len([]rune(v)) > 255 {
			return userError("订单参数不能超过 255 个字符")
		}
	}
	pid, err := strconv.ParseInt(m["pid"], 10, 64)
	if err != nil {
		return userError("商户ID错误")
	}
	name := m["name"]
	o, err := a.Store.createOrder(r.Context(), OrderInput{PID: pid, PayID: m["out_trade_no"], Price: price, Param: param, ProductName: name, NotifyURL: m["notify_url"], ReturnURL: m["return_url"], SignType: mode, ClientIP: a.clientIP(r)}, cfg.DefaultQR, isHTML == "1")
	if err != nil {
		return err
	}
	if isHTML == "1" {
		http.Redirect(w, r, "/payPage/pay?orderId="+o.OrderID, 302)
	} else {
		writeJSON(w, 200, response(1, "成功", o.data(false)))
	}
	return nil
}
func orderStatus(reason, message string) map[string]any {
	return map[string]any{"code": -1, "reason": reason, "msg": message, "data": nil}
}
func (a *App) getOrder(w http.ResponseWriter, r *http.Request, check bool) error {
	m, err := parameters(r)
	if err != nil {
		return err
	}
	id, err := orderID(m)
	if err != nil {
		return err
	}
	o, err := findOrder(r.Context(), a.Store.Pool, "order_id=$1", id)
	if err != nil {
		return err
	}
	if o == nil {
		if !check {
			writeJSON(w, 200, map[string]any{"code": -1, "msg": "云端订单编号不存在"})
			return nil
		}
		writeJSON(w, 200, orderStatus("missing", "云端订单编号不存在"))
		return nil
	}
	if !check {
		writeJSON(w, 200, response(1, "成功", o.data(true)))
		return nil
	}
	if o.expired(time.Now().Unix()) {
		writeJSON(w, 200, orderStatus("expired", "订单已过期"))
		return nil
	}
	if o.State == 0 {
		writeJSON(w, 200, orderStatus("pending", "订单未支付"))
		return nil
	}
	if o.State != orderPaid && o.State != orderNotified {
		return userError("订单状态异常，请核对收款记录")
	}
	cfg, err := readMerchant(r.Context(), a.Store.Pool)
	if err != nil {
		return err
	}
	if !validURL(o.ReturnURL) {
		return userError("回调地址必须使用公网 HTTPS 地址，端口范围为 1-65535")
	}
	writeJSON(w, 200, response(1, "成功", notifyURL(o, cfg.Key, o.ReturnURL)))
	return nil
}
