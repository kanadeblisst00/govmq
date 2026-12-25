package govmq

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Keep PHP's distinction for missing/NULL settings, but never suggest that
// restarting with deployment credentials can recover an existing account.
func TestPHPLoginMissingCredentialDiagnostics(t *testing.T) {
	a := integrationApp(t)
	raw, err := os.ReadFile("testdata/php-login-credentials.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name     string
		Settings map[string]*string
		Response struct {
			Code int
			Msg  string
			Data any
		}
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			sqlTest(t, a, "DELETE FROM setting WHERE vkey IN ('user','pass'); TRUNCATE admin_login_attempt")
			for key, value := range f.Settings {
				sqlTest(t, a, "INSERT INTO setting (vkey,vvalue) VALUES ($1,$2)", key, value)
			}
			before := scalarTest(t, a, "SELECT coalesce(jsonb_object_agg(vkey,vvalue)::text,'{}') FROM setting")
			w := requestTest(a, "POST", "/ahtai", map[string]string{"user": "testadmin", "pass": "synthetic-wrong-password"}, nil, "")
			if f.Settings["user"] == nil || f.Settings["pass"] == nil {
				f.Response.Msg = "后台管理员凭据缺失，请联系部署人员检查数据库"
			}
			got := decodeResponse(t, w)
			if w.Code != http.StatusOK || got["code"] != float64(f.Response.Code) || got["msg"] != f.Response.Msg || got["data"] != f.Response.Data || len(got) != 3 {
				t.Fatal("missing account response differs from PHP", w.Code, w.Body.String(), f.Response)
			}
			if err := a.Store.Bootstrap(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			if len(w.Result().Cookies()) != 0 || scalarTest(t, a, "SELECT coalesce(jsonb_object_agg(vkey,vvalue)::text,'{}') FROM setting") != before {
				t.Fatal("failed login changed credentials or issued a session")
			}
			if scalarTest(t, a, "SELECT count(*)::text FROM admin_login_attempt WHERE attempts=1") != "2" {
				t.Fatal("missing credentials bypassed login throttling")
			}
		})
	}
}

const changePath = "/admin/index/changeCredentials"

func TestFirstAdminRequiresValidCredentials(t *testing.T) {
	a := integrationApp(t)
	cfg := a.Store.Config
	sqlTest(t, a, "DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	for _, input := range [][2]string{{"", cfg.AdminPassword}, {"bad name", cfg.AdminPassword}, {cfg.AdminUser, ""}, {cfg.AdminUser, "change_me"}} {
		a.Store.Config.AdminUser, a.Store.Config.AdminPassword = input[0], input[1]
		if a.Store.Bootstrap(t.Context(), true) == nil || scalarTest(t, a, "SELECT (to_regclass('setting') IS NULL)::text") != "true" {
			t.Fatal("invalid initial credentials accepted or schema left partially installed")
		}
	}
	a.Store.Config = cfg
	if err := a.Store.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	sessionBoundaryLogin(t, a)
}

func TestChangeAdminCredentials(t *testing.T) {
	a := integrationApp(t)
	ctx := t.Context()
	cfg := a.Store.Config
	cookie, sess := sessionBoundaryLogin(t, a)
	other, _ := sessionBoundaryLogin(t, a)
	before := scalarTest(t, a, "SELECT jsonb_object_agg(vkey,vvalue)::text FROM setting")
	change := func(user, current, next, confirm string) *httptest.ResponseRecorder {
		return requestTest(a, "POST", changePath, map[string]string{
			"user": user, "currentPassword": current, "newPassword": next, "confirmPassword": confirm,
		}, cookie, sess.CSRF)
	}
	const user, next = "operator7", " 新密码 with spaces "
	if requestTest(a, "GET", changePath, nil, cookie, sess.CSRF).Code != 405 ||
		requestTest(a, "POST", changePath, nil, nil, "").Code != 401 ||
		requestTest(a, "POST", changePath, nil, cookie, "").Code != 403 {
		t.Fatal("credential change must require POST, authentication and CSRF")
	}
	wantCode(t, requestTest(a, "POST", changePath+"?"+urlValues(map[string]string{"user": user, "currentPassword": cfg.AdminPassword}).Encode(), nil, cookie, sess.CSRF), -1)
	for _, input := range [][4]string{
		{"a!", cfg.AdminPassword, next, next}, {user, "", next, next}, {user, "wrong-password", next, next},
		{user, cfg.AdminPassword, next, ""}, {user, cfg.AdminPassword, "", next},
		{user, cfg.AdminPassword, "admin123", "admin123"}, {user, cfg.AdminPassword, strings.Repeat("密", 25), strings.Repeat("密", 25)},
		{cfg.AdminUser, cfg.AdminPassword, "", ""},
	} {
		wantCode(t, change(input[0], input[1], input[2], input[3]), -1)
	}
	sqlTest(t, a, "CREATE FUNCTION reject_admin() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.vkey='pass' THEN RAISE EXCEPTION 'reject'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_admin BEFORE INSERT OR UPDATE ON setting FOR EACH ROW EXECUTE FUNCTION reject_admin()")
	if w := change(user, cfg.AdminPassword, next, next); w.Code != 500 {
		t.Fatal("write failure hidden", w.Code)
	}
	sqlTest(t, a, "DROP TRIGGER reject_admin ON setting; DROP FUNCTION reject_admin()")
	if scalarTest(t, a, "SELECT jsonb_object_agg(vkey,vvalue)::text FROM setting") != before {
		t.Fatal("rejected change modified settings")
	}
	w := change(user, cfg.AdminPassword, next, next)
	wantCode(t, w, 1)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != "PHPSESSID" || cookies[0].MaxAge >= 0 {
		t.Fatal("successful change did not expire the session cookie")
	}
	if _, err := os.Stat(a.sessionPath(cookie.Value)); !os.IsNotExist(err) {
		t.Fatal("current session file not removed")
	}
	for _, old := range []*http.Cookie{cookie, other} {
		if requestTest(a, "GET", "/admin/index/getSettings", nil, old, "").Code != 401 {
			t.Fatal("old session still authenticated")
		}
	}
	// A new process still has the original deployment configuration.
	restarted, err := NewStore(cfg, a.Assets)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Pool.Close()
	if err = restarted.Bootstrap(ctx, true); err != nil {
		t.Fatal(err)
	}
	restarted.Config.AdminPassword, restarted.Config.AdminUser = "", ""
	if err = restarted.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(restarted, a.Assets)
	if err != nil {
		t.Fatal(err)
	}
	login := func(name, password string) *httptest.ResponseRecorder {
		return requestTest(app, "POST", cfg.AdminPath, map[string]string{"user": name, "pass": password}, nil, "")
	}
	wantCode(t, login(cfg.AdminUser, cfg.AdminPassword), -1)
	wantCode(t, login(user, cfg.AdminPassword), -1)
	fresh, _ := loginSession(t, app, user, next)
	settings := requestTest(app, "GET", "/admin/index/getSettings", nil, fresh, "")
	wantCode(t, settings, 1)
	hash := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'")
	if !strings.Contains(settings.Body.String(), user) || strings.Contains(settings.Body.String(), hash) || strings.Contains(settings.Body.String(), next) {
		t.Fatal("settings missing new user or exposing password")
	}
}

func TestChangeAdminRenameAndPasswordOnly(t *testing.T) {
	a := integrationApp(t)
	cfg := a.Store.Config
	dormant, _ := sessionBoundaryLogin(t, a)
	cookie, sess := sessionBoundaryLogin(t, a)
	wantCode(t, requestTest(a, "POST", changePath, map[string]string{"user": "renamed", "currentPassword": cfg.AdminPassword}, cookie, sess.CSRF), 1)
	cookie, sess = loginSession(t, a, "renamed", cfg.AdminPassword)
	wantCode(t, requestTest(a, "POST", changePath, map[string]string{"user": cfg.AdminUser, "currentPassword": cfg.AdminPassword}, cookie, sess.CSRF), 1)
	if requestTest(a, "GET", "/admin/index/getSettings", nil, dormant, "").Code != 401 {
		t.Fatal("renaming back revived a dormant session")
	}
	cookie, sess = sessionBoundaryLogin(t, a)
	next := strings.Repeat("密", 24)
	wantCode(t, requestTest(a, "POST", changePath, map[string]string{"user": cfg.AdminUser, "currentPassword": cfg.AdminPassword, "newPassword": next, "confirmPassword": next}, cookie, sess.CSRF), 1)
	wantCode(t, requestTest(a, "POST", cfg.AdminPath, map[string]string{"user": cfg.AdminUser, "pass": next}, nil, ""), 1)
}

func TestChangeAdminThrottlesCurrentPassword(t *testing.T) {
	a := integrationApp(t)
	cookie, sess := sessionBoundaryLogin(t, a)
	for i := 0; i < 5; i++ {
		wantCode(t, requestTest(a, "POST", changePath, map[string]string{"user": "renamed", "currentPassword": "incorrect"}, cookie, sess.CSRF), -1)
	}
	w := requestTest(a, "POST", changePath, map[string]string{"user": "second", "currentPassword": a.Store.Config.AdminPassword}, cookie, sess.CSRF)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("old password verification was not throttled")
	}
}

func TestConcurrentAdminChanges(t *testing.T) {
	a := integrationApp(t)
	cookie, sess := sessionBoundaryLogin(t, a)
	other, second := sessionBoundaryLogin(t, a)
	results := make(chan *httptest.ResponseRecorder, 2)
	change := func(cookie *http.Cookie, token, user string) {
		results <- requestTest(a, "POST", changePath, map[string]string{"user": user, "currentPassword": a.Store.Config.AdminPassword}, cookie, token)
	}
	go change(cookie, sess.CSRF, "firstadmin")
	go change(other, second.CSRF, "secondadmin")
	success := 0
	for range 2 {
		w := <-results
		if w.Code == 200 && decodeResponse(t, w)["code"] == float64(1) {
			success++
		} else if w.Code != 401 && (w.Code != 200 || decodeResponse(t, w)["msg"] != "管理员凭据已变更，请重新登录") {
			t.Fatalf("unexpected concurrent change result: %d", w.Code)
		}
	}
	if success != 1 {
		t.Fatalf("expected one successful admin change, got %d", success)
	}
}
