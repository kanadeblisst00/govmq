package govmq

import (
	"bytes"
	"context"
	"errors"
	"html"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type App struct {
	routes           map[string]endpoint
	mcpHandler       http.Handler
	Store            *Store
	Assets           fs.FS
	PayTemplate      *template.Template
	Mail             Mailer
	qrSlots          chan struct{}
	sessionMu        sync.Mutex
	sessionCleanupAt time.Time
}

func (a *App) Cleanup(ctx context.Context) (int64, error) {
	n, err := a.Store.cleanup(ctx)
	if err != nil {
		return n, err
	}
	if err = a.Store.cleanupLogin(ctx); err != nil {
		return n, err
	}
	return n, a.cleanupSessions()
}
func NewWorker(s *Store) *App {
	a := &App{Store: s}
	a.Mail = a.sendMail
	return a
}
func NewApp(s *Store, assets fs.FS) (*App, error) {
	raw, err := fs.ReadFile(assets, "public/payPage/pay.tmpl")
	if err != nil {
		return nil, err
	}
	t, err := template.New("pay").Parse(string(raw))
	if err != nil {
		return nil, err
	}
	a := NewWorker(s)
	a.Assets = assets
	a.PayTemplate = t
	a.qrSlots = make(chan struct{}, 2)
	a.mcpHandler = a.newMCPHandler()
	a.routes, err = a.newRoutes()
	if err != nil {
		return nil, err
	}
	return a, nil
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestID := ensureRequestID(w)
	route := "routing"
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	defer func() {
		if recovered := recover(); recovered != nil {
			err := errors.New("request_panic")
			logDiagnostic(requestID, route, "request_panic", err, true)
			apiError(w, err)
		}
	}()
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	requestPath := r.URL.Path
	if requestPath == "/" {
		http.Error(w, "Bad Gateway", 502)
		return
	}
	ep, ok := a.routes[requestPath]
	if !ok {
		if !a.serveStatic(w, r, requestPath) {
			http.NotFound(w, r)
		}
		return
	}
	route = ep.name
	if ep.name == "mcp" {
		if !a.prepareMCPRequest(w, r) {
			return
		}
	} else if r.Method != "GET" && r.Method != "POST" || ep.method != "" && r.Method != ep.method {
		allow := ep.method
		if allow == "" {
			allow = "GET, POST"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if requestPath == "/healthz" {
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	if err := a.Store.Bootstrap(r.Context(), false); err != nil {
		logDiagnostic(requestID, route, "bootstrap_failed", err, a.Store.Config.ShowError)
		if requestPath == "/readyz" {
			writeJSON(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		if requestPath == "/mcp" {
			writeMCPError(w, 503, -32000, "系统暂未就绪，请检查数据库状态")
			return
		}
		if requestPath == "/admin/qr/decode" {
			writeJSON(w, 503, response(-1, "系统未就绪", ""))
			return
		}
		msg := "数据库初始化或升级失败，请检查连接、配置与历史订单，再执行 govmq init"
		var ue userError
		if errors.As(err, &ue) {
			msg = ue.Error()
		}
		if strings.Contains(r.Header.Get("Accept"), "application/json") || requestIsAjax(r) {
			writeJSON(w, 503, response(-1, msg, nil))
		} else {
			http.Error(w, msg, 503)
		}
		return
	}
	if requestPath == "/readyz" {
		var version int
		err := a.Store.Pool.QueryRow(r.Context(), "SELECT coalesce(max(version),0) FROM schema_version").Scan(&version)
		if err != nil || version != SchemaVersion {
			writeJSON(w, 503, map[string]string{"status": "unavailable"})
		} else {
			writeJSON(w, 200, map[string]string{"status": "ready"})
		}
		return
	}
	if ep.admin {
		if err := a.ensureSessionStorage(); err != nil {
			logDiagnostic(requestID, route, "session_storage_unavailable", err, a.Store.Config.ShowError)
			w.Header().Set("Cache-Control", "no-store")
			msg := "会话目录不可写，请检查 RUNTIME_DIR/sessions 的挂载权限及运行用户，再重启服务"
			if requestIsAjax(r) || strings.Contains(r.Header.Get("Accept"), "application/json") {
				writeJSON(w, 503, response(-1, msg, nil))
			} else {
				http.Error(w, msg, 503)
			}
			return
		}
	}
	err := ep.handle(w, r)
	if err != nil {
		var ue userError
		if !errors.As(err, &ue) {
			logDiagnostic(requestID, route, "request_failed", err, a.Store.Config.ShowError)
		}
		if requestPath == "/mcp" {
			writeMCPError(w, 500, -32603, "服务暂时不可用，请检查服务端日志")
			return
		}
		apiError(w, err)
	}
}

func (a *App) serveStatic(w http.ResponseWriter, r *http.Request, p string) bool {
	ext := strings.ToLower(path.Ext(p))
	if ext != ".html" && ext != ".js" && ext != ".css" && ext != ".png" && ext != ".jpg" && ext != ".gif" && ext != ".ico" && ext != ".woff" && ext != ".woff2" && ext != ".ttf" && ext != ".svg" && ext != ".eot" {
		return false
	}
	if p == "/aaa.html" || p == "/admin/login.html" {
		http.NotFound(w, r)
		return true
	}
	if strings.Contains(p, "..") || path.Clean(p) != p {
		http.NotFound(w, r)
		return true
	}
	raw, err := fs.ReadFile(a.Assets, "public"+p)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return true
	}
	http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(raw))
	return true
}
func (a *App) adminPage(w http.ResponseWriter, r *http.Request, file string, sess *session) error {
	b, err := fs.ReadFile(a.Assets, file)
	if err != nil {
		return err
	}
	csrf := ""
	if sess != nil {
		csrf, err = a.sessionCSRF(r, sess)
		if err != nil {
			return err
		}
	}
	text := strings.NewReplacer("__ADMIN_LOGIN_PATH__", html.EscapeString(a.Store.Config.AdminPath), "__ADMIN_PANEL_PATH__", html.EscapeString(a.Store.Config.AdminPath+"/panel"), "__ADMIN_CSRF_TOKEN__", csrf).Replace(string(b))
	if sess != nil {
		text = strings.Replace(text, "<head>", `<head><base href="/">`, 1)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_, err = io.WriteString(w, text)
	return err
}
func (a *App) submitSupplement(w http.ResponseWriter, r *http.Request) error {
	m, err := parameters(r, "orderId", "email")
	if err != nil {
		writeJSON(w, 200, map[string]any{"code": 0, "msg": "参数格式错误"})
		return nil
	}
	o, created, err := a.Store.supplement(r.Context(), m["orderId"], m["email"], a.clientIP(r))
	if err != nil {
		var ue userError
		if errors.As(err, &ue) {
			writeJSON(w, 200, map[string]any{"code": 0, "msg": ue.Error()})
			return nil
		}
		return err
	}
	if created {
		sent := false
		cfg, e := getSettings(r.Context(), a.Store.Pool, "email", "e_from_name")
		if e == nil {
			to := textSetting(cfg, "email", "")
			if to != "" {
				sent, e = a.auxiliaryMail(r.Context(), []string{to}, "补单通知 - "+textSetting(cfg, "e_from_name", ""), "有一条新的补单申请，实际金额："+html.EscapeString(o.ReallyPrice)+"元，商户订单号："+html.EscapeString(o.PayID))
			}
		}
		if e != nil || !sent {
			log.Printf("[govmq] supplement alert failed order_pk=%d", o.ID)
		}
	}
	msg := "补单申请已保存，请等待商户核对"
	if !created {
		msg = "补单申请已提交，请勿重复提交"
	}
	writeJSON(w, 200, map[string]any{"code": 1, "msg": msg})
	return nil
}

func (a *App) encodeQR(w http.ResponseWriter, r *http.Request) error {
	m, err := parameters(r)
	if err == nil {
		var b []byte
		b, err = qrPNG(m["url"])
		if err == nil {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			_, err = w.Write(b)
		}
	}
	var ue userError
	if errors.As(err, &ue) {
		writeJSON(w, 200, map[string]any{"code": 0, "msg": ue.Error()})
		err = nil
	}
	return err
}
