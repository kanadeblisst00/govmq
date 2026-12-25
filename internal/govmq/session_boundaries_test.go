package govmq

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func sessionBoundaryLogin(t *testing.T, a *App) (*http.Cookie, session) {
	t.Helper()
	return loginSession(t, a, a.Store.Config.AdminUser, a.Store.Config.AdminPassword)
}

func loginSession(t *testing.T, a *App, user, password string) (*http.Cookie, session) {
	t.Helper()
	w := requestTest(a, "POST", a.Store.Config.AdminPath, map[string]string{"user": user, "pass": password}, nil, "")
	wantCode(t, w, 1)
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name != "PHPSESSID" || cookie.Value == "" {
			continue
		}
		raw, err := os.ReadFile(a.sessionPath(cookie.Value))
		if err != nil {
			t.Fatal(err)
		}
		var s session
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return cookie, s
	}
	t.Fatal("login did not create a session")
	return nil, session{}
}

// Original CsrfService::valid requires a nonempty stored token; token() creates
// and stores one only when the authenticated panel is rendered.
func TestSessionMissingCSRFRecovery(t *testing.T) {
	a := integrationApp(t)
	qr, err := qrPNG("wxp://session-boundary")
	if err != nil {
		t.Fatal(err)
	}
	for _, shape := range []string{"missing", "null", "empty"} {
		t.Run(shape, func(t *testing.T) {
			resetOrders(t, a)
			cookie, before := sessionBoundaryLogin(t, a)
			row := map[string]any{"User": before.User, "Credentials": before.Credentials, "Since": before.Since}
			if shape == "null" {
				row["CSRF"] = nil
			} else if shape == "empty" {
				row["CSRF"] = ""
			}
			raw, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(a.sessionPath(cookie.Value), raw, 0600); err != nil {
				t.Fatal(err)
			}
			params := map[string]string{"type": "1", "price": "1", "pay_url": "wxp://fixed"}
			for _, endpoint := range []string{"/admin/index/addPayQrcode", "/admin/index/getSettings", "/admin/qr/decode"} {
				fields := params
				if endpoint == "/admin/qr/decode" {
					fields = map[string]string{"base64": base64.StdEncoding.EncodeToString(qr)}
				}
				w := requestTest(a, "POST", endpoint, fields, cookie, "")
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "页面会话已失效，请刷新后重试") {
					t.Fatal("empty session token authorized a POST", endpoint, w.Code, w.Body.String())
				}
			}
			if scalarTest(t, a, "SELECT count(*)::text FROM pay_qrcode") != "0" {
				t.Fatal("rejected request changed database")
			}
			if w := requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, ""); w.Code != http.StatusOK {
				t.Fatal("missing CSRF invalidated authenticated reads", w.Code)
			}
			panel := requestTest(a, "GET", "/ahtai/panel", nil, cookie, "")
			token := regexp.MustCompile(`name="csrf-token" content="([a-f0-9]{64})"`).FindStringSubmatch(panel.Body.String())
			if panel.Code != http.StatusOK || len(token) != 2 {
				t.Fatal("panel did not recover CSRF token", panel.Code)
			}
			raw, err = os.ReadFile(a.sessionPath(cookie.Value))
			if err != nil {
				t.Fatal(err)
			}
			var after session
			if err := json.Unmarshal(raw, &after); err != nil {
				t.Fatal(err)
			}
			if after.CSRF != token[1] || after.User != before.User || after.Credentials != before.Credentials || after.Since != before.Since {
				t.Fatal("CSRF recovery changed authentication or did not persist token")
			}
			info, err := os.Stat(a.sessionPath(cookie.Value))
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("recovered session did not keep private permissions", err)
			}
			if w := requestTest(a, "POST", "/admin/index/addPayQrcode", params, cookie, ""); w.Code != http.StatusForbidden {
				t.Fatal("recovered session accepted a missing header", w.Code)
			}
			wantCode(t, requestTest(a, "POST", "/admin/index/addPayQrcode", params, cookie, token[1]), 1)
			wantCode(t, requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": base64.StdEncoding.EncodeToString(qr)}, cookie, token[1]), 1)
		})
	}
	t.Run("concurrent_panel_refresh", func(t *testing.T) {
		resetOrders(t, a)
		cookie, s := sessionBoundaryLogin(t, a)
		s.CSRF = ""
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.sessionPath(cookie.Value), raw, 0600); err != nil {
			t.Fatal(err)
		}
		results := make(chan string, 8)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				w := requestTest(a, "GET", "/ahtai/panel", nil, cookie, "")
				token := regexp.MustCompile(`name="csrf-token" content="([a-f0-9]{64})"`).FindStringSubmatch(w.Body.String())
				if w.Code != http.StatusOK || len(token) != 2 {
					results <- ""
					return
				}
				results <- token[1]
			})
		}
		wg.Wait()
		close(results)
		var want string
		for token := range results {
			if token == "" || want != "" && token != want {
				t.Fatal("concurrent panel recovery returned inconsistent tokens")
			}
			want = token
		}
		wantCode(t, requestTest(a, "POST", "/admin/index/getSettings", nil, cookie, want), 1)
	})
}

func TestSessionCSRFRecoveryPreservesCurrentStorage(t *testing.T) {
	for _, shape := range []string{"logout", "changed_authentication", "invalid_json", "already_recovered"} {
		t.Run(shape, func(t *testing.T) {
			a := &App{Store: &Store{Config: Config{RuntimeDir: t.TempDir()}}}
			if err := a.ensureSessionStorage(); err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("a", 64)
			r := httptest.NewRequest("GET", "/ahtai/panel", nil)
			r.AddCookie(&http.Cookie{Name: "PHPSESSID", Value: id})
			s := session{User: "admin", Credentials: "fingerprint", Since: 1234}
			latest := s
			if shape == "changed_authentication" {
				latest.Credentials = "new fingerprint"
			}
			if shape == "already_recovered" {
				// PHP accepts any nonempty string, including "0".
				latest.CSRF = "0"
			}
			raw, err := json.Marshal(latest)
			if err != nil {
				t.Fatal(err)
			}
			if shape == "invalid_json" {
				raw = []byte("{")
			}
			if shape != "logout" {
				if err := os.WriteFile(a.sessionPath(id), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			token, err := a.sessionCSRF(r, &s)
			if shape == "already_recovered" {
				if err != nil || token != "0" || !validCSRF(token, "0") || validCSRF(token, "") {
					t.Fatal("existing nonempty token was rotated or rejected", err)
				}
			} else if err == nil || token != "" || s.CSRF != "" {
				t.Fatal("failed recovery exposed a token", err)
			}
			stored, err := os.ReadFile(a.sessionPath(id))
			if shape == "logout" {
				if !os.IsNotExist(err) {
					t.Fatal("CSRF recovery recreated a logged-out session", err)
				}
			} else if err != nil || string(stored) != string(raw) {
				t.Fatal("CSRF recovery overwrote newer or invalid session data", err)
			}
			temporary, err := filepath.Glob(filepath.Join(a.Store.Config.RuntimeDir, "sessions", ".session-*"))
			if err != nil || len(temporary) != 0 {
				t.Fatal("CSRF recovery left temporary files", err)
			}
		})
	}
}
