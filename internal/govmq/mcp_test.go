package govmq

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpBearerTransport struct {
	token  string
	host   string
	origin string
}

func (tr mcpBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header = r.Header.Clone()
	if tr.token != "" {
		clone.Header.Set("Authorization", "Bearer "+tr.token)
	}
	if tr.origin != "" {
		clone.Header.Set("Origin", tr.origin)
	}
	if tr.host != "" {
		clone.Host = tr.host
	}
	return http.DefaultTransport.RoundTrip(clone)
}

func mcpIntegrationApp(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	a := integrationApp(t)
	a.Store.Config.MCPEnabled = true
	resetOrders(t, a)
	server := httptest.NewServer(a)
	t.Cleanup(server.Close)
	return a, server
}

func adminLoginAndCSRF(t *testing.T, a *App) (*http.Cookie, string) {
	t.Helper()
	w := requestTest(a, "POST", a.Store.Config.AdminPath, map[string]string{
		"user": a.Store.Config.AdminUser,
		"pass": a.Store.Config.AdminPassword,
	}, nil, "")
	wantCode(t, w, 1)
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "PHPSESSID" && c.Value != "" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("missing session cookie")
	}
	panel := requestTest(a, "GET", a.Store.Config.AdminPath+"/panel", nil, cookie, "")
	if panel.Code != http.StatusOK {
		t.Fatalf("panel status=%d", panel.Code)
	}
	body := panel.Body.String()
	const marker = `name="csrf-token" content="`
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatal("missing csrf meta tag")
	}
	rest := body[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		t.Fatal("invalid csrf meta tag")
	}
	return cookie, rest[:end]
}

func mintMCPTokenAdmin(t *testing.T, a *App, cookie *http.Cookie, csrf, name, scopes, expiresIn string) (string, string) {
	t.Helper()
	w := requestTest(a, "POST", "/admin/index/createMcpToken", map[string]string{
		"name":      name,
		"scopes":    scopes,
		"expiresIn": expiresIn,
	}, cookie, csrf)
	m := decodeResponse(t, w)
	if w.Code != 200 || m["code"] != float64(1) {
		t.Fatalf("createMcpToken failed: status=%d body=%s", w.Code, w.Body.String())
	}
	data := m["data"].(map[string]any)
	token := data["token"].(string)
	id := data["id"].(string)
	return token, id
}

func connectMCPClient(t *testing.T, server *httptest.Server, tr mcpBearerTransport) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "govmq-tests", Version: "1.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             server.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: tr},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callMCPTool(t *testing.T, session *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s) transport error: %v", name, err)
	}
	if res.IsError {
		return res, nil
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("CallTool(%s) invalid structured output: %v raw=%s", name, err, string(raw))
	}
	return res, out
}

func TestMCPSecurityBoundariesAndTokenLifecycle(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	cookie, csrf := adminLoginAndCSRF(t, a)

	// Unauthenticated admin MCP API calls are rejected.
	if w := requestTest(a, "POST", "/admin/index/getMcpTokens", nil, nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated getMcpTokens status=%d", w.Code)
	}
	// Missing CSRF on createMcpToken is rejected.
	if w := requestTest(a, "POST", "/admin/index/createMcpToken", map[string]string{"name": "x", "scopes": "stats:read"}, cookie, ""); w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF createMcpToken status=%d", w.Code)
	}

	token, tokenID := mintMCPTokenAdmin(t, a, cookie, csrf, "全权助手", "*:read,*:write,*:delete", "3600")
	if !mcpTokenFormatPattern.MatchString(token) {
		t.Fatalf("unexpected token format: %q", token)
	}
	// Only SHA-256 hash is stored in DB, never plaintext.
	storedHash := scalarTest(t, a, "SELECT token_hash FROM mcp_token WHERE id=$1", tokenID)
	if storedHash != sha(token) || storedHash == token {
		t.Fatal("raw token was not hashed in database")
	}

	// Query params rejected even with valid Bearer token.
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp?token="+token, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query param should be rejected with 400, got %d", resp.StatusCode)
	}

	// Origin rejected when not configured.
	req, _ = http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed origin should return 403, got %d", resp.StatusCode)
	}

	// Allowed Origin and local reverse-proxy Host header (127.0.0.1 -> pay.example.com) succeed.
	a.Store.Config.MCPAllowedOrigins = "https://console.example.com"
	session := connectMCPClient(t, server, mcpBearerTransport{
		token:  token,
		host:   "pay.example.com",
		origin: "https://console.example.com",
	})
	res, info := callMCPTool(t, session, "mcp_token_info", nil)
	if res.IsError || info["token_id"] != tokenID {
		t.Fatalf("mcp_token_info failed: isError=%v info=%v", res.IsError, info)
	}

	// Cookie auth and merchant key must never authenticate /mcp.
	for _, tc := range []struct {
		name  string
		setup func(*http.Request)
	}{
		{"cookie_only", func(r *http.Request) { r.AddCookie(cookie) }},
		{"merchant_key", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-key") }},
		{"unknown_mcp_token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer mcp_"+strings.Repeat("0", 64)) }},
	} {
		r, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		r.Header.Set("Content-Type", "application/json")
		tc.setup(r)
		out, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		out.Body.Close()
		if out.StatusCode != http.StatusUnauthorized || out.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%s expected 401 with WWW-Authenticate, got %d", tc.name, out.StatusCode)
		}
	}

	// MCP_ENABLED=false disables /mcp with 404.
	a.Store.Config.MCPEnabled = false
	r, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	out, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	out.Body.Close()
	if out.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled MCP expected 404, got %d", out.StatusCode)
	}
	a.Store.Config.MCPEnabled = true

	// Active token cannot be deleted before revocation.
	w := requestTest(a, "POST", "/admin/index/deleteMcpToken", map[string]string{"id": tokenID}, cookie, csrf)
	wantCode(t, w, -1)

	// Revoking token immediately blocks MCP calls.
	w = requestTest(a, "POST", "/admin/index/revokeMcpToken", map[string]string{"id": tokenID}, cookie, csrf)
	wantCode(t, w, 1)
	r, _ = http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	out, err = http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	out.Body.Close()
	if out.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token expected 401, got %d", out.StatusCode)
	}

	// Revoked token can be deleted.
	w = requestTest(a, "POST", "/admin/index/deleteMcpToken", map[string]string{"id": tokenID}, cookie, csrf)
	wantCode(t, w, 1)

	// Changing admin credentials invalidates all existing active MCP tokens.
	token2, token2ID := mintMCPTokenAdmin(t, a, cookie, csrf, "改密测试令牌", "stats:read", "0")
	w = requestTest(a, "POST", "/admin/index/changeCredentials", map[string]string{
		"user":            a.Store.Config.AdminUser,
		"currentPassword": a.Store.Config.AdminPassword,
		"newPassword":     "rotated-strong-password",
		"confirmPassword": "rotated-strong-password",
	}, cookie, csrf)
	wantCode(t, w, 1)

	r, _ = http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Authorization", "Bearer "+token2)
	r.Header.Set("Content-Type", "application/json")
	out, err = http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	out.Body.Close()
	if out.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token after credential change expected 401, got %d", out.StatusCode)
	}

	// Re-login with new password and confirm token2 is reported as "invalidated".
	a.Store.Config.AdminPassword = "rotated-strong-password"
	cookie, csrf = adminLoginAndCSRF(t, a)
	listResp := decodeResponse(t, requestTest(a, "GET", "/admin/index/getMcpTokens", nil, cookie, ""))
	items := listResp["data"].(map[string]any)["items"].([]any)
	foundInvalidated := false
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["id"] == token2ID && item["status"] == "invalidated" && item["active"] == false {
			foundInvalidated = true
		}
	}
	if !foundInvalidated {
		t.Fatalf("expected token2 status=invalidated, got %v", items)
	}

	// Brute-force failed auth throttling (30 failures -> 429).
	sqlTest(t, a, "DELETE FROM admin_login_attempt")
	for i := range mcpAuthFailLimit {
		reqFail, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{}`))
		reqFail.Header.Set("Authorization", "Bearer mcp_"+strings.Repeat("f", 64))
		resFail, err := http.DefaultClient.Do(reqFail)
		if err != nil {
			t.Fatal(err)
		}
		resFail.Body.Close()
		if resFail.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, resFail.StatusCode)
		}
	}
	reqThrottled, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{}`))
	reqThrottled.Header.Set("Authorization", "Bearer mcp_"+strings.Repeat("f", 64))
	resThrottled, err := http.DefaultClient.Do(reqThrottled)
	if err != nil {
		t.Fatal(err)
	}
	resThrottled.Body.Close()
	if resThrottled.StatusCode != http.StatusTooManyRequests || resThrottled.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got status=%d retry=%q", resThrottled.StatusCode, resThrottled.Header.Get("Retry-After"))
	}
}

func TestMCPScopeIsolation(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	cookie, csrf := adminLoginAndCSRF(t, a)

	// Token with only monitor:read cannot see monitor_qrcode (needs settings:read too) or write tools.
	monitorOnlyToken, _ := mintMCPTokenAdmin(t, a, cookie, csrf, "仅监控只读", "monitor:read", "3600")
	session := connectMCPClient(t, server, mcpBearerTransport{token: monitorOnlyToken})
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"mcp_token_info", "monitor_status", "payment_events_list"} {
		if !names[want] {
			t.Fatalf("expected tool %s in %v", want, names)
		}
	}
	for _, forbid := range []string{"monitor_qrcode", "monitor_heartbeat", "orders_list", "settings_get", "settings_save", "orders_delete"} {
		if names[forbid] {
			t.Fatalf("tool %s should not be exposed to monitor:read token", forbid)
		}
	}
	if len(names) != 3 {
		t.Fatalf("unexpected tool count: %v", names)
	}

	// Ensure admin credential change and MCP token management tools are never exposed even with full wildcard scopes.
	fullToken, _ := mintMCPTokenAdmin(t, a, cookie, csrf, "完全控制", "*:read,*:write,*:delete", "3600")
	fullSession := connectMCPClient(t, server, mcpBearerTransport{token: fullToken})
	allTools, err := fullSession.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(allTools.Tools) != 29 {
		t.Fatalf("expected 29 tools for full token, got %d", len(allTools.Tools))
	}
	for _, tool := range allTools.Tools {
		if strings.Contains(tool.Name, "credential") || strings.Contains(tool.Name, "password") || (strings.Contains(tool.Name, "token") && tool.Name != "mcp_token_info") {
			t.Fatalf("forbidden high-risk tool exposed: %s", tool.Name)
		}
	}
}

func TestMCPAllSystemOperationsEndToEnd(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	var sentMailTo, sentMailSubject string
	a.Mail = func(_ context.Context, to []string, subject, _ string) (bool, error) {
		sentMailTo = strings.Join(to, ",")
		sentMailSubject = subject
		return true, nil
	}

	cookie, csrf := adminLoginAndCSRF(t, a)
	token, tokenID := mintMCPTokenAdmin(t, a, cookie, csrf, "全量运维测试", "*:read,*:write,*:delete", "3600")
	session := connectMCPClient(t, server, mcpBearerTransport{token: token, host: "pay.example.com"})

	// 1. Settings: read & partial update (preserving untouched fields + pay_voice).
	res, settings := callMCPTool(t, session, "settings_get", nil)
	if res.IsError || settings["pid"] != "1000" || settings["key"] != "test-key" {
		t.Fatalf("settings_get unexpected: %v %v", res.IsError, settings)
	}
	if _, hasPass := settings["pass"]; hasPass {
		t.Fatal("settings_get must never return admin password hash")
	}
	res, updatedSettings := callMCPTool(t, session, "settings_save", map[string]any{
		"close":     "12",
		"email":     "ops@example.com",
		"pay_voice": "1",
	})
	if res.IsError || updatedSettings["close"] != "12" || updatedSettings["pid"] != "1000" || updatedSettings["key"] != "test-key" || updatedSettings["pay_voice"] != "1" || updatedSettings["email"] != "ops@example.com" {
		t.Fatalf("settings_save partial update failed: %v %v", res.IsError, updatedSettings)
	}

	// 2. Email: save, preserve password on partial update, never echo password, send test email.
	res, emailCfg := callMCPTool(t, session, "email_save", map[string]any{
		"host":       "smtp.example.com",
		"port":       "465",
		"encryption": "ssl",
		"from_name":  "govmq Ops",
		"user_name":  "mailer@example.com",
		"password":   "super-secret-smtp-auth",
		"from":       "mailer@example.com",
	})
	if res.IsError || emailCfg["password_configured"] != true {
		t.Fatalf("email_save failed: %v %v", res.IsError, emailCfg)
	}
	if _, leaked := emailCfg["password"]; leaked {
		t.Fatal("email_save must never echo password")
	}
	// Partial update omitting password keeps stored password intact.
	res, emailCfg = callMCPTool(t, session, "email_save", map[string]any{"from_name": "govmq Renamed"})
	if res.IsError || emailCfg["from_name"] != "govmq Renamed" || emailCfg["password_configured"] != true {
		t.Fatalf("email_save partial update failed: %v %v", res.IsError, emailCfg)
	}
	if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='e_password'") != "super-secret-smtp-auth" {
		t.Fatal("partial email_save erased existing password")
	}
	res, emailGet := callMCPTool(t, session, "email_get", nil)
	if res.IsError || emailGet["host"] != "smtp.example.com" || emailGet["password_configured"] != true {
		t.Fatalf("email_get failed: %v %v", res.IsError, emailGet)
	}
	res, mailTest := callMCPTool(t, session, "email_send_test", map[string]any{"subject": "MCP 邮件自检"})
	if res.IsError || mailTest["sent"] != true || sentMailTo != "ops@example.com" || sentMailSubject != "MCP 邮件自检" {
		t.Fatalf("email_send_test failed: %v %v to=%q subj=%q", res.IsError, mailTest, sentMailTo, sentMailSubject)
	}

	// 3. QR Codes: encode -> decode (with data URI prefix) -> add -> duplicate reject -> list -> delete.
	res, encoded := callMCPTool(t, session, "qrcodes_encode", map[string]any{"url": "wxp://f2f0Fixed1999"})
	if res.IsError || encoded["content_type"] != "image/png" || encoded["base64"] == "" {
		t.Fatalf("qrcodes_encode failed: %v %v", res.IsError, encoded)
	}
	res, decoded := callMCPTool(t, session, "qrcodes_decode", map[string]any{"image_base64": "data:image/png;base64," + encoded["base64"].(string)})
	if res.IsError || decoded["pay_url"] != "wxp://f2f0Fixed1999" {
		t.Fatalf("qrcodes_decode failed: %v %v", res.IsError, decoded)
	}
	res, addedQR := callMCPTool(t, session, "qrcodes_add", map[string]any{"pay_url": "wxp://f2f0Fixed1999", "price": "19.99"})
	if res.IsError || addedQR["price"] != "19.99" {
		t.Fatalf("qrcodes_add failed: %v %v", res.IsError, addedQR)
	}
	qrID := addedQR["id"].(string)
	// Duplicate price rejected.
	if dupRes, _ := callMCPTool(t, session, "qrcodes_add", map[string]any{"pay_url": "wxp://other", "price": "19.99"}); !dupRes.IsError {
		t.Fatal("duplicate QR price should return tool error")
	}
	res, qrList := callMCPTool(t, session, "qrcodes_list", map[string]any{"sort": "desc"})
	if res.IsError || qrList["total"].(float64) != 1 {
		t.Fatalf("qrcodes_list failed: %v %v", res.IsError, qrList)
	}

	// 4. Orders: create (matches fixed QR!) -> get -> list -> supplement -> monitor heartbeat/qrcode/push -> payment_events -> notify_jobs -> confirm -> cleanup -> delete.
	res, createdOrder := callMCPTool(t, session, "orders_create", map[string]any{
		"out_trade_no": "MCP-ORD-001",
		"money":        "19.99",
		"name":         "年卡会员",
		"sitename":     "演示站点",
		"notify_url":   "https://merchant.example/notify",
		"return_url":   "https://merchant.example/return",
	})
	if res.IsError || createdOrder["pay_url"] != "wxp://f2f0Fixed1999" || createdOrder["is_auto"].(float64) != 0 {
		t.Fatalf("orders_create did not allocate fixed QR: %v %v", res.IsError, createdOrder)
	}
	orderID := createdOrder["order_id"].(string)
	orderPK := createdOrder["id"].(string)

	// Delete the QR code now that we verified matching.
	res, delQR := callMCPTool(t, session, "qrcodes_delete", map[string]any{"id": qrID})
	if res.IsError || delQR["deleted"] != true {
		t.Fatalf("qrcodes_delete failed: %v %v", res.IsError, delQR)
	}

	// Make order eligible for supplement (>60s old).
	sqlTest(t, a, "UPDATE pay_order SET create_date=create_date-120 WHERE id=$1", orderPK)
	res, supp := callMCPTool(t, session, "orders_submit_supplement", map[string]any{
		"order_id": orderID,
		"email":    "buyer@example.com",
	})
	if res.IsError || supp["created"] != true {
		t.Fatalf("orders_submit_supplement failed: %v %v", res.IsError, supp)
	}

	res, ordList := callMCPTool(t, session, "orders_list", map[string]any{"keyword": "MCP-ORD-001", "supplement_only": true})
	if res.IsError || ordList["total"].(float64) != 1 {
		t.Fatalf("orders_list supplement filter failed: %v %v", res.IsError, ordList)
	}

	// 5. Monitor: heartbeat -> status -> qrcode -> push payment (matched + idempotent + unmatched) -> payment_events_list.
	res, hb := callMCPTool(t, session, "monitor_heartbeat", nil)
	if res.IsError || hb["jkstate"] != "1" {
		t.Fatalf("monitor_heartbeat failed: %v %v", res.IsError, hb)
	}
	res, ms := callMCPTool(t, session, "monitor_status", nil)
	if res.IsError || ms["jkstate"] != "1" {
		t.Fatalf("monitor_status failed: %v %v", res.IsError, ms)
	}
	res, mqr := callMCPTool(t, session, "monitor_qrcode", nil)
	if res.IsError || mqr["binding_text"] != "pay.example.com/test-key" || mqr["qrcode_png_base64"] == "" {
		t.Fatalf("monitor_qrcode failed: %v %v", res.IsError, mqr)
	}
	res, push1 := callMCPTool(t, session, "monitor_push_payment", map[string]any{"price": "19.99", "event_id": "evt-mcp-1"})
	if res.IsError || push1["matched"] != true || push1["duplicate"] != false {
		t.Fatalf("monitor_push_payment failed: %v %v", res.IsError, push1)
	}
	res, pushDup := callMCPTool(t, session, "monitor_push_payment", map[string]any{"price": "19.99", "event_id": "evt-mcp-1"})
	if res.IsError || pushDup["matched"] != true || pushDup["duplicate"] != true {
		t.Fatalf("monitor_push_payment duplicate failed: %v %v", res.IsError, pushDup)
	}
	res, pushUnmatched := callMCPTool(t, session, "monitor_push_payment", map[string]any{"price": "88.88", "event_id": "evt-mcp-unmatched"})
	if res.IsError || pushUnmatched["matched"] != false {
		t.Fatalf("monitor_push_payment unmatched failed: %v %v", res.IsError, pushUnmatched)
	}
	res, events := callMCPTool(t, session, "payment_events_list", map[string]any{"unmatched_only": true})
	if res.IsError || events["total"].(float64) != 1 {
		t.Fatalf("payment_events_list unmatched failed: %v %v", res.IsError, events)
	}

	// 6. Order detail includes notify_job & payment_events; notify_jobs_list sees pending job.
	res, ordDetail := callMCPTool(t, session, "orders_get", map[string]any{"pay_id": "MCP-ORD-001"})
	if res.IsError || ordDetail["state"].(float64) != 2 || ordDetail["notify_job"] == nil || len(ordDetail["payment_events"].([]any)) != 1 {
		t.Fatalf("orders_get detail incomplete: %v %v", res.IsError, ordDetail)
	}
	res, jobs := callMCPTool(t, session, "notify_jobs_list", map[string]any{"status": "pending", "order_id": orderID})
	if res.IsError || jobs["total"].(float64) != 1 {
		t.Fatalf("notify_jobs_list failed: %v %v", res.IsError, jobs)
	}

	// 7. Create second order, manually confirm, create expired & old orders, test cleanup + delete + maintenance + stats + health.
	ord2 := makeOrder(t, a, "MCP-ORD-002", "5.00")
	res, confirmed := callMCPTool(t, session, "orders_confirm", map[string]any{"order_id": ord2.OrderID})
	if res.IsError || confirmed["state"].(float64) != 2 {
		t.Fatalf("orders_confirm failed: %v %v", res.IsError, confirmed)
	}
	ordExp := makeOrder(t, a, "MCP-ORD-EXP", "6.00")
	sqlTest(t, a, "UPDATE pay_order SET expires_at=$2 WHERE id=$1", ordExp.ID, time.Now().Unix()-10)
	res, maint := callMCPTool(t, session, "maintenance_cleanup", nil)
	if res.IsError || maint["expired_orders"].(float64) != 1 {
		t.Fatalf("maintenance_cleanup failed: %v %v", res.IsError, maint)
	}
	res, cleanedExp := callMCPTool(t, session, "orders_cleanup_expired", nil)
	if res.IsError || cleanedExp["deleted_count"].(float64) != 1 {
		t.Fatalf("orders_cleanup_expired failed: %v %v", res.IsError, cleanedExp)
	}
	ordOld := makeOrder(t, a, "MCP-ORD-OLD", "7.00")
	sqlTest(t, a, "UPDATE pay_order SET state=1,create_date=$2 WHERE id=$1", ordOld.ID, time.Now().Unix()-8*86400)
	res, cleanedOld := callMCPTool(t, session, "orders_cleanup_old", nil)
	if res.IsError || cleanedOld["deleted_count"].(float64) != 1 {
		t.Fatalf("orders_cleanup_old failed: %v %v", res.IsError, cleanedOld)
	}
	res, deletedOrd := callMCPTool(t, session, "orders_delete", map[string]any{"id": fmt.Sprint(ord2.ID)})
	if res.IsError || deletedOrd["deleted"] != true {
		t.Fatalf("orders_delete failed: %v %v", res.IsError, deletedOrd)
	}
	// Mark remaining notify job far in future so notify_run_due runs cleanly with 0 outbound calls.
	sqlTest(t, a, "UPDATE notify_job SET next_attempt=$1", time.Now().Unix()+3600)
	res, runDue := callMCPTool(t, session, "notify_run_due", map[string]any{"limit": 10})
	if res.IsError || runDue["processed"].(float64) != 0 {
		t.Fatalf("notify_run_due failed: %v %v", res.IsError, runDue)
	}

	// 8. Stats & health.
	res, stats := callMCPTool(t, session, "stats_get", nil)
	if res.IsError || stats["count_order"].(float64) < 1 || stats["monitor_state"] != "1" {
		t.Fatalf("stats_get failed: %v %v", res.IsError, stats)
	}
	res, health := callMCPTool(t, session, "system_health", nil)
	if res.IsError || health["status"] != "ready" || health["schema_version"].(float64) != float64(SchemaVersion) {
		t.Fatalf("system_health failed: %v %v", res.IsError, health)
	}

	// 9. Verify audit trail recorded both successes and rejected calls, with no secrets stored.
	auditResp := decodeResponse(t, requestTest(a, "GET", "/admin/index/getMcpAudit", map[string]string{
		"tokenId": tokenID,
		"limit":   "100",
	}, cookie, ""))
	if auditResp["code"] != float64(1) {
		t.Fatalf("getMcpAudit failed: %v", auditResp)
	}
	auditData := auditResp["data"].(map[string]any)
	if auditData["count"].(float64) < 20 {
		t.Fatalf("expected >=20 audit entries, got %v", auditData["count"])
	}
	rawAudit, _ := json.Marshal(auditData)
	for _, secret := range []string{"super-secret-smtp-auth", token, "test-key"} {
		if strings.Contains(string(rawAudit), secret) {
			t.Fatalf("audit response leaked sensitive value %q", secret)
		}
	}
}

func TestMCPWriteOnlySettingsAndAudit(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	cookie, csrf := adminLoginAndCSRF(t, a)
	token, id := mintMCPTokenAdmin(t, a, cookie, csrf, "仅写配置", "settings:write,email:write", "3600")
	session := connectMCPClient(t, server, mcpBearerTransport{token: token})

	// A new database has no PID until merchant setup is complete.
	sqlTest(t, a, "UPDATE setting SET vvalue='' WHERE vkey='pid'")
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"settings_save", map[string]any{"close": "12", "email": "ops@example.test"}},
		{"email_save", map[string]any{"from_name": "发件人"}},
	} {
		res, out := callMCPTool(t, session, tc.name, tc.args)
		if res.IsError || len(out) != 1 || out["saved"] != true {
			t.Fatalf("%s should only acknowledge the write", tc.name)
		}
	}
	if got := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='close'"); got != "12" {
		t.Fatalf("close=%q", got)
	}
	if got := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pid'"); got != "" {
		t.Fatal("unspecified PID changed")
	}
	if got := scalarTest(t, a, "SELECT (vvalue IS NULL)::text FROM setting WHERE vkey='e_host'"); got != "true" {
		t.Fatal("unspecified SMTP field changed")
	}
	res, out := callMCPTool(t, session, "email_send_test", nil)
	if _, ok := out["to"]; res.IsError || ok {
		t.Fatal("unexpected default recipient in response")
	}

	if res, _ := callMCPTool(t, session, "settings_save", map[string]any{"close": 12}); !res.IsError {
		t.Fatal("invalid SDK argument accepted")
	}
	if res, _ := callMCPTool(t, session, "settings_save", map[string]any{"close": "0"}); !res.IsError {
		t.Fatal("invalid close accepted")
	}
	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "settings_get", Arguments: map[string]any{}}); err == nil {
		t.Fatal("unavailable tool should return a protocol error")
	}
	items, total, err := a.Store.listMCPAudit(context.Background(), 0, 1, 20)
	if err != nil || total != 6 || len(items) != 6 {
		t.Fatalf("audit count=%d rows=%d err=%v", total, len(items), err)
	}
	for i, code := range []string{"unavailable_tool", "rejected", "invalid_arguments", "", "", ""} {
		want := "success"
		if code != "" {
			want = "rejected"
		}
		if items[i].TokenID != id || items[i].Outcome != want || items[i].ErrorCode != code {
			t.Fatalf("audit entry %d: %+v", i, items[i])
		}
	}
}

func TestMCPTokenHistoryAndSuccessfulAuth(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	cookie, csrf := adminLoginAndCSRF(t, a)
	token, id := mintMCPTokenAdmin(t, a, cookie, csrf, "长期使用", "stats:read", "0")
	sqlTest(t, a, `INSERT INTO mcp_token(name,token_hash,credentials_hash,scopes,created_at,revoked_at)
		SELECT '历史记录', 'revoked-'||n,credentials_hash,scopes,created_at,created_at
		FROM mcp_token CROSS JOIN generate_series(1,101) n WHERE id=$1`, id)
	for _, page := range []string{"1", "2"} {
		res := decodeResponse(t, requestTest(a, "GET", "/admin/index/getMcpTokens", map[string]string{"page": page}, cookie, ""))
		data := res["data"].(map[string]any)
		items := data["items"].([]any)
		if data["count"] != float64(102) || data["active_count"] != float64(1) ||
			(page == "1" && (len(items) != 100 || items[0].(map[string]any)["id"] != id)) ||
			(page == "2" && len(items) != 2) {
			t.Fatalf("token history page %s, size %d", page, len(items))
		}
	}

	if err := a.Store.recordMCPAuthFailure(context.Background(), "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	session := connectMCPClient(t, server, mcpBearerTransport{token: token})
	if res, _ := callMCPTool(t, session, "stats_get", nil); res.IsError {
		t.Fatal("valid token rejected")
	}
	if got := scalarTest(t, a, "SELECT count(*)::text FROM admin_login_attempt WHERE bucket_key=$1", sha("mcp-fail\x00127.0.0.1")); got != "0" {
		t.Fatal("successful authentication did not clear earlier failures")
	}
}

func TestMCPMerchantIDRoundTrip(t *testing.T) {
	a, server := mcpIntegrationApp(t)
	cookie, csrf := adminLoginAndCSRF(t, a)
	token, _ := mintMCPTokenAdmin(t, a, cookie, csrf, "订单管理", "orders:read,orders:write", "3600")
	session := connectMCPClient(t, server, mcpBearerTransport{token: token})
	const large = "9223372036854775807"
	args := map[string]any{"out_trade_no": "MCP-PID", "money": "2.50", "name": "服务", "notify_url": "https://merchant.example/notify", "return_url": "https://merchant.example/return"}
	for _, pid := range []any{float64(1000), large} {
		args["pid"] = pid
		res, created := callMCPTool(t, session, "orders_create", args)
		if res.IsError || created["pid"] != pid {
			t.Fatalf("create pid=%v: %v", pid, created["pid"])
		}
		res, found := callMCPTool(t, session, "orders_get", map[string]any{"pid": pid, "pay_id": "MCP-PID"})
		if res.IsError || found["pid"] != pid || found["id"] != created["id"] {
			t.Fatalf("lookup pid=%v: %v", pid, found["pid"])
		}
	}
	args["pid"] = int64(9007199254740993)
	if res, _ := callMCPTool(t, session, "orders_create", args); !res.IsError {
		t.Fatal("unsafe numeric PID accepted")
	}
	res, list := callMCPTool(t, session, "orders_list", nil)
	if res.IsError || list["total"] != float64(2) || list["items"].([]any)[0].(map[string]any)["pid"] != large {
		t.Fatal("merchant ID changed in list")
	}
}
