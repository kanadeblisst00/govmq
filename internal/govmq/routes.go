package govmq

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

type endpoint struct {
	name   string // Fixed diagnostic label, never include a configured login path.
	method string // Empty allows both GET and POST.
	admin  bool
	handle func(http.ResponseWriter, *http.Request) error
}

func (a *App) newRoutes() (map[string]endpoint, error) {
	routes := map[string]endpoint{
		"/healthz":         {"health", "GET", false, nil},
		"/readyz":          {"ready", "GET", false, nil},
		"/mcp":             {"mcp", "", false, a.serveMCP},
		"/enQrcode":        {"qr.encode", "", false, a.encodeQR},
		"/createOrder":     {"order.create", "", false, a.create},
		"/getOrder":        {"order.get", "", false, func(w http.ResponseWriter, r *http.Request) error { return a.getOrder(w, r, false) }},
		"/checkOrder":      {"order.check", "", false, func(w http.ResponseWriter, r *http.Request) error { return a.getOrder(w, r, true) }},
		"/submitBd":        {"order.supplement", "POST", false, a.submitSupplement},
		"/payPage/pay":     {"checkout", "GET", false, a.payPage},
		"/admin/qr/decode": {"admin.decode", "POST", true, a.decode},
	}
	for _, p := range []string{"/appHeart", "/getState", "/appPush"} {
		routes[p] = endpoint{p, "", false, func(w http.ResponseWriter, r *http.Request) error { return a.monitor(w, r, p) }}
	}
	for p, method := range map[string]string{
		"/getMenu": "", "/admin/index/getMain": "", "/admin/index/getSettings": "", "/admin/index/getPayQrcodes": "", "/admin/index/getOrders": "", "/admin/index/getEmail": "", "/admin/index/getMcpTokens": "", "/admin/index/getMcpAudit": "",
		"/admin/index/saveSetting": "POST", "/admin/index/changeCredentials": "POST", "/admin/index/addPayQrcode": "POST", "/admin/index/delPayQrcode": "POST", "/admin/index/delOrder": "POST", "/admin/index/setBd": "POST", "/admin/index/delGqOrder": "POST", "/admin/index/delLastOrder": "POST", "/admin/index/setEmail": "POST", "/admin/index/getmonitorqrcode": "POST",
		"/admin/index/createMcpToken": "POST", "/admin/index/revokeMcpToken": "POST", "/admin/index/deleteMcpToken": "POST",
	} {
		action := strings.ToLower(path.Base(p))
		routes[p] = endpoint{"admin." + action, method, true, func(w http.ResponseWriter, r *http.Request) error { return a.admin(w, r, action) }}
	}
	login := a.Store.Config.AdminPath
	if login == "" {
		login = "/ahtai"
	}
	for _, p := range []string{login, login + "/panel"} {
		_, used := routes[p]
		_, err := fs.Stat(a.Assets, "public"+p)
		if used || err == nil || p == "/" || !strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, "?#") {
			return nil, userError("后台路径无效或与现有路由冲突")
		}
	}
	routes[login] = endpoint{"admin.login", "", true, a.login}
	routes[login+"/panel"] = endpoint{"admin.panel", "GET", true, a.panel}
	return routes, nil
}
func (a *App) panel(w http.ResponseWriter, r *http.Request) error {
	s, err := a.validSession(r.Context(), w, r)
	if err != nil {
		return err
	}
	if s == nil {
		http.Redirect(w, r, a.Store.Config.AdminPath, http.StatusFound)
		return nil
	}
	return a.adminPage(w, r, "public/aaa.html", s)
}
