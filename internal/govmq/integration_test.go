package govmq

import (
	"govmq/internal/merchant"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	assets "govmq"
)

func urlValues(m map[string]string) url.Values {
	v := url.Values{}
	for k, value := range m {
		v.Set(k, value)
	}
	return v
}

func integrationApp(t *testing.T) *App {
	t.Helper()
	raw := os.Getenv("VMQ_TEST_DSN")
	if raw == "" {
		if os.Getenv("VMQ_REQUIRE_DB") == "1" {
			t.Fatal("VMQ_TEST_DSN required")
		}
		t.Skip("set VMQ_TEST_DSN to an isolated empty PostgreSQL *_test database")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if !strings.HasSuffix(name, "_test") {
		t.Fatal("test database name must end with _test")
	}
	password, _ := u.User.Password()
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	c := Config{Host: u.Hostname(), Port: port, Database: name, Username: u.User.Username(), Password: password, Charset: "utf8", SSLMode: "disable", AdminUser: "testadmin", AdminPassword: " test-password ", AdminPath: "/ahtai", RuntimeDir: t.TempDir()}
	s, err := NewStore(c, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.Pool.QueryRow(context.Background(), "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname='public'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		s.Pool.Close()
		t.Fatal("test database must be empty; refusing to modify existing tables")
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(context.Background(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public")
		s.Pool.Close()
	})
	if err = s.Bootstrap(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(s, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	a.Mail = func(context.Context, []string, string, string) (bool, error) { return true, nil }
	return a
}
func sqlTest(t *testing.T, a *App, sql string, args ...any) {
	t.Helper()
	if _, err := a.Store.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
func scalarTest(t *testing.T, a *App, sql string, args ...any) string {
	t.Helper()
	var v string
	if err := a.Store.Pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}
func resetOrders(t *testing.T, a *App) {
	sqlTest(t, a, "TRUNCATE pay_order,notify_job,payment_event,pay_qrcode,admin_login_attempt RESTART IDENTITY CASCADE")
	if err := setSettings(context.Background(), a.Store.Pool, map[string]string{"pid": "1000", "key": "test-key", "wxpay": "wxp://default?a=1&b=2", "close": "5", "pay_num": "0", "time_interval": "0", "bd_num": "0"}); err != nil {
		t.Fatal(err)
	}
}
func testOrder(id, price, ip string) OrderInput {
	name := "商品_with_underscore"
	amount, err := parseOrderAmount(price)
	if err != nil {
		panic(err)
	}
	return OrderInput{PID: 1000, PayID: id, Price: amount, Param: "shop_with_underscore_" + name, ProductName: name, NotifyURL: "https://merchant.example/notify", ReturnURL: "https://merchant.example/return", SignType: "HMAC-SHA256", ClientIP: ip}
}
func makeOrder(t *testing.T, a *App, id, price string) *Order {
	t.Helper()
	o, err := a.Store.createOrder(context.Background(), testOrder(id, price, "127.0.0.1"), "wxp://default", false)
	if err != nil {
		t.Fatal(err)
	}
	return o
}
func requestTest(a *App, method, p string, m map[string]string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	body := ""
	if method == "GET" && m != nil {
		p += "?" + urlValues(m).Encode()
	} else {
		body = urlValues(m).Encode()
	}
	r := httptest.NewRequest(method, p, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:18000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}
func decodeResponse(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("response status=%d body=%s", w.Code, w.Body.String())
	}
	return m
}
func wantCode(t *testing.T, w *httptest.ResponseRecorder, code float64) {
	t.Helper()
	m := decodeResponse(t, w)
	if m["code"] != code {
		t.Fatalf("wanted code %.0f, status=%d response=%s", code, w.Code, w.Body.String())
	}
}
func signedCreate(id string) map[string]string {
	m := map[string]string{"pid": "1000", "out_trade_no": id, "type": "wxpay", "money": "19.99", "name": "name_with_underscore", "sitename": "site_with_underscore", "notify_url": "https://merchant.example/notify", "return_url": "https://merchant.example/return", "isHtml": "0"}
	m["sign"] = merchant.Sign(m, "test-key", "HMAC-SHA256")
	m["sign_type"] = "HMAC-SHA256"
	return m
}

func TestPostgreSQLRegression(t *testing.T) {
	a := integrationApp(t)
	ctx := context.Background()
	t.Run("qr_generation_error_contract", func(t *testing.T) {
		for _, tc := range []struct {
			name, method, path, body, contentType, message string
		}{
			{"array", "GET", "/enQrcode?url[]=wxp://test", "", "", "参数必须为字符串或数字"},
			{"conflict", "POST", "/enQrcode?url=first", "url=second", "application/x-www-form-urlencoded", "GET 与 POST 存在冲突参数"},
			{"json_type", "POST", "/enQrcode", `{"url":true}`, "application/json", "参数必须为字符串或数字"},
			{"invalid_json", "POST", "/enQrcode", "{", "application/json", "参数格式错误"},
			{"invalid_text", "GET", "/enQrcode?url=%ff", "", "", "参数必须为不含空字节的有效 UTF-8 文本"},
			{"empty", "GET", "/enQrcode", "", "", "url参数不能为空"},
			{"control", "GET", "/enQrcode?url=wxp://test%0a", "", "", "二维码内容必须为不含控制字符的有效 UTF-8 文本"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				r.Header.Set("Content-Type", tc.contentType)
				w := httptest.NewRecorder()
				a.ServeHTTP(w, r)
				m := decodeResponse(t, w)
				if w.Code != 200 || m["code"] != float64(0) || m["msg"] != tc.message || len(m) != 2 {
					t.Fatalf("QR error response differs from PHP: status=%d body=%s", w.Code, w.Body.String())
				}
			})
		}
	})
	t.Run("pay_page_error_contract", func(t *testing.T) {
		for _, tc := range []struct {
			query   string
			status  int
			code    float64
			message string
		}{
			{"", 400, 0, "云端订单编号为空或格式错误"},
			{"orderId=0", 400, 0, "云端订单编号为空或格式错误"},
			{"orderId[]=1", 400, 0, "云端订单编号为空或格式错误"},
			{"orderId=abc", 400, 0, "云端订单编号为空或格式错误"},
			{"orderId=" + strings.Repeat("1", 256), 400, 0, "云端订单编号为空或格式错误"},
			{"orderId=00", 404, -1, "云端订单编号不存在"},
			{"orderId=1", 404, -1, "云端订单编号不存在"},
		} {
			w := requestTest(a, "GET", "/payPage/pay?"+tc.query, nil, nil, "")
			m := decodeResponse(t, w)
			if w.Code != tc.status || m["code"] != tc.code || m["msg"] != tc.message || len(m) != 2 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("payment page error differs from PHP", tc.query, w.Code, w.Body.String())
			}
		}
	})
	t.Run("bootstrap_and_atomic_credentials", func(t *testing.T) {
		version := scalarTest(t, a, "SELECT max(version)::text FROM schema_version")
		if version != strconv.Itoa(SchemaVersion) {
			t.Fatal(version)
		}
		before := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'")
		if bcrypt.CompareHashAndPassword([]byte(before), []byte(a.Store.Config.AdminPassword)) != nil {
			t.Fatal("password spaces lost")
		}
		if err := a.Store.Bootstrap(ctx, true); err != nil {
			t.Fatal(err)
		}
		after := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'")
		if after != before {
			t.Fatal("unchanged password hash replaced")
		}
		// Deployment values are ignored once an administrator exists, even on init.
		cfg := a.Store.Config
		defer func() { a.Store.Config = cfg }()
		a.Store.Config.AdminUser, a.Store.Config.AdminPassword = "newadmin", "new-password"
		if err := a.Store.Bootstrap(ctx, true); err != nil {
			t.Fatal(err)
		}
		a.Store.Config.AdminUser, a.Store.Config.AdminPassword = "", ""
		if err := a.Store.Initialize(ctx); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='user'") != cfg.AdminUser || scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'") != before {
			t.Fatal("bootstrap replaced stored credentials")
		}
		// A failed forced initialization must not leave the old success cached.
		sqlTest(t, a, "CREATE FUNCTION reject_key() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.vkey='key' THEN RAISE EXCEPTION 'reject'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_key BEFORE INSERT OR UPDATE ON setting FOR EACH ROW EXECUTE FUNCTION reject_key()")
		if a.Store.Bootstrap(ctx, true) == nil || a.Store.Bootstrap(ctx, false) == nil {
			t.Fatal("failed initialization hidden by cached success")
		}
		sqlTest(t, a, "DROP TRIGGER reject_key ON setting; DROP FUNCTION reject_key()")
		if err := a.Store.Bootstrap(ctx, false); err != nil {
			t.Fatal(err)
		}
		if remaining := time.Until(a.Store.readyUntil); remaining < 299*time.Second || remaining > 300*time.Second {
			t.Fatal("legacy five-minute cache changed", remaining)
		}
	})
	t.Run("atomic_key_initialization", func(t *testing.T) {
		for _, stored := range []string{"NULL", "''", "'0'", "'saved-key'"} {
			sqlTest(t, a, "UPDATE setting SET vvalue="+stored+" WHERE vkey='key'")
			var wg sync.WaitGroup
			out := make(chan string, 12)
			for i := 0; i < 12; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					v, err := initializeSetting(ctx, a.Store.Pool, "key", randomHex(16))
					if err != nil {
						out <- "ERROR"
					} else {
						out <- v
					}
				}()
			}
			wg.Wait()
			close(out)
			actual := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'")
			for v := range out {
				if v != actual || v == "ERROR" {
					t.Fatal("inconsistent initialized key")
				}
			}
			if stored == "'0'" && actual != "0" {
				t.Fatal("text key zero overwritten")
			}
		}
	})
	t.Run("amount_allocation_and_idempotency", func(t *testing.T) {
		resetOrders(t, a)
		sqlTest(t, a, "INSERT INTO pay_qrcode (type,price,pay_url) VALUES (1,19.98,'wxp://fixed')")
		first := makeOrder(t, a, "first", "19.99")
		second := makeOrder(t, a, "second", "19.99")
		if first.ReallyPrice != "19.99" || first.IsAuto != 1 || second.ReallyPrice != "19.98" || second.IsAuto != 0 || second.PayURL != "wxp://fixed" {
			t.Fatal(first, second)
		}
		repeat, err := a.Store.createOrder(ctx, testOrder("first", "19.99", "::1"), "", true)
		if err != nil || repeat.ID != first.ID {
			t.Fatal("same order failed retry", err)
		}
		for _, change := range []func(*OrderInput){func(o *OrderInput) { o.Price, _ = parseOrderAmount("20.00") }, func(o *OrderInput) { o.Param += "x" }, func(o *OrderInput) { name := "different"; o.ProductName = name }, func(o *OrderInput) { o.SignType = "MD5" }, func(o *OrderInput) { o.NotifyURL += "/x" }, func(o *OrderInput) { o.ReturnURL += "/x" }} {
			o := testOrder("first", "19.99", "127.0.0.1")
			change(&o)
			if _, err := a.Store.createOrder(ctx, o, "wxp://default", false); err == nil {
				t.Fatal("same order metadata changed")
			}
		}
		sqlTest(t, a, "UPDATE pay_order SET expires_at=$2 WHERE id=$1", first.ID, time.Now().Unix()-1)
		if _, err = a.Store.createOrder(ctx, testOrder("first", "19.99", "127.0.0.1"), "wxp://default", false); err == nil {
			t.Fatal("expired order reused")
		}
		if _, err = a.Store.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", first.ID) != "-1" {
			t.Fatal("cleanup failed")
		}
		newOrder := makeOrder(t, a, "third", "19.99")
		if newOrder.ReallyPrice != "19.99" {
			t.Fatal("amount not released")
		}
		resetOrders(t, a)
		for i := 0; i < 50; i++ {
			o := makeOrder(t, a, fmt.Sprint(i), "1.00")
			if o.ReallyPrice != money(100-int64(i)) {
				t.Fatal("candidate order changed")
			}
		}
		if _, err := a.Store.createOrder(ctx, testOrder("overflow", "1.00", "::1"), "wxp://default", false); err == nil {
			t.Fatal("51st candidate accepted")
		}
		resetOrders(t, a)
		makeOrder(t, a, "one-cent", "0.01")
		if _, err := a.Store.createOrder(ctx, testOrder("no-positive", "0.01", "::1"), "wxp://default", false); err == nil {
			t.Fatal("nonpositive amount accepted")
		}
	})
	t.Run("concurrent_orders_and_ipv6_limits", func(t *testing.T) {
		resetOrders(t, a)
		var wg sync.WaitGroup
		other, err := NewStore(a.Store.Config, a.Store.Assets)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Pool.Close()
		stores := []*Store{a.Store, other}
		out := make(chan *Order, 30)
		fail := make(chan error, 30)
		for i := 0; i < 30; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				o, err := stores[i%2].createOrder(ctx, testOrder(fmt.Sprint(i), "10.00", "::1"), "wxp://default", false)
				if err != nil {
					fail <- err
				} else {
					out <- o
				}
			}(i)
		}
		wg.Wait()
		close(out)
		close(fail)
		for err := range fail {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for o := range out {
			if seen[o.ReallyPrice] {
				t.Fatal("duplicate concurrent amount")
			}
			seen[o.ReallyPrice] = true
		}
		if len(seen) != 30 {
			t.Fatal(len(seen))
		}
		resetOrders(t, a)
		if err := setSettings(ctx, a.Store.Pool, map[string]string{"pay_num": "1"}); err != nil {
			t.Fatal(err)
		}
		fail = make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := stores[i%2].createOrder(ctx, testOrder(fmt.Sprint(i), "10.00", "::ffff:127.0.0.1"), "wxp://default", true)
				fail <- err
			}(i)
		}
		wg.Wait()
		close(fail)
		success := 0
		for err := range fail {
			if err == nil {
				success++
			}
		}
		if success != 1 {
			t.Fatal("IP cap race", success)
		}
		o, err := a.Store.createOrder(ctx, testOrder("same-ip-other-representation", "10.00", "127.0.0.1"), "wxp://default", true)
		if err == nil || o != nil {
			t.Fatal("mapped IP bypassed limit")
		}
	})
	t.Run("payment_events_and_queue", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "pay", "10.00")
		matched, duplicate, err := a.Store.acceptPayment(ctx, "10", fmt.Sprint(o.ID), "evt-1")
		if err != nil || !matched || duplicate {
			t.Fatal(matched, duplicate, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" {
			t.Fatal("payment not atomically queued")
		}
		next := makeOrder(t, a, "next", "10.00")
		matched, duplicate, err = a.Store.acceptPayment(ctx, "10.00", fmt.Sprint(o.ID), "evt-1")
		if err != nil || !matched || !duplicate {
			t.Fatal("event retry failed", err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", next.ID) != "0" {
			t.Fatal("event paid later order")
		}
		if _, _, err = a.Store.acceptPayment(ctx, "9.99", fmt.Sprint(o.ID), "evt-1"); err == nil {
			t.Fatal("event mutation accepted")
		}
		sqlTest(t, a, "UPDATE pay_order SET email='customer@example.test' WHERE id=$1", o.ID)
		a.Mail = func(context.Context, []string, string, string) (bool, error) {
			return false, errors.New("configuration failure")
		}
		o2 := makeOrder(t, a, "mail-failure-does-not-stop-queue", "9.00")
		if err = a.Store.confirmManually(ctx, o2.ID); err != nil {
			t.Fatal(err)
		}
		var sends int
		n, err := a.RunDue(ctx, 20, func(context.Context, *Order) (string, error) { sends++; return "success", nil })
		if err != nil || n != 2 || sends != 2 {
			t.Fatal("email failure interrupted batch", n, sends, err)
		}
		if scalarTest(t, a, "SELECT count(*)::text FROM pay_order WHERE state=1") != "2" {
			t.Fatal("successful jobs not persisted")
		}
		n, err = a.RunDue(ctx, 20, func(context.Context, *Order) (string, error) { t.Fatal("sent task redelivered"); return "", nil })
		if err != nil || n != 0 {
			t.Fatal(n, err)
		}
		a.Mail = func(context.Context, []string, string, string) (bool, error) { return true, nil }
		if err = a.Store.confirmManually(ctx, next.ID); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 8; i++ {
			n, err = a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "not success", nil })
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
			attempts := scalarTest(t, a, "SELECT attempts::text FROM notify_job WHERE order_pk=$1", next.ID)
			if attempts != fmt.Sprint(i) {
				t.Fatal(attempts)
			}
			var delay int64
			if err = a.Store.Pool.QueryRow(ctx, "SELECT next_attempt-updated_at FROM notify_job WHERE order_pk=$1", next.ID).Scan(&delay); err != nil || delay != int64(min(3600, 30*(1<<min(i-1, 7)))) {
				t.Fatal("database clock retry failed", delay, err)
			}
			sqlTest(t, a, "UPDATE notify_job SET next_attempt=0 WHERE order_pk=$1", next.ID)
		}
		if scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", next.ID) != "failed" {
			t.Fatal("exhausted task not failed")
		}
		if err = a.Store.confirmManually(ctx, next.ID); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT attempts::text FROM notify_job WHERE order_pk=$1", next.ID) != "0" {
			t.Fatal("manual retry failed")
		}
	})
	t.Run("parallel_workers_and_stale_leases", func(t *testing.T) {
		resetOrders(t, a)
		for i := 0; i < 10; i++ {
			o := makeOrder(t, a, fmt.Sprint(i), money(1000+int64(i)))
			if err := a.Store.confirmManually(ctx, o.ID); err != nil {
				t.Fatal(err)
			}
		}
		var count atomic.Int64
		var wg sync.WaitGroup
		fail := make(chan error, 5)
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := a.RunDue(ctx, 10, func(context.Context, *Order) (string, error) {
					count.Add(1)
					time.Sleep(time.Millisecond * 5)
					return "success", nil
				})
				fail <- err
			}()
		}
		wg.Wait()
		close(fail)
		for err := range fail {
			if err != nil {
				t.Fatal(err)
			}
		}
		if count.Load() != 10 {
			t.Fatal("worker duplicate delivery", count.Load())
		}
		o := makeOrder(t, a, "stale", "3.00")
		if err := a.Store.confirmManually(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		n, err := a.RunDue(ctx, 1, func(_ context.Context, order *Order) (string, error) {
			sqlTest(t, a, "UPDATE notify_job SET lock_token='new-owner' WHERE order_pk=$1", order.ID)
			return "success", nil
		})
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" {
			t.Fatal("stale owner finalized order")
		}
		sqlTest(t, a, "UPDATE notify_job SET locked_until=0 WHERE order_pk=$1", o.ID)
		n, err = a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "success", nil })
		if err != nil || n != 1 {
			t.Fatal("expired lease not reclaimed", err)
		}
	})
	t.Run("transaction_failure_and_notification_state_failure", func(t *testing.T) {
		resetOrders(t, a)
		sqlTest(t, a, `CREATE FUNCTION reject_order() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.pay_id='rejected' THEN RAISE EXCEPTION 'rejected'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_order BEFORE INSERT ON pay_order FOR EACH ROW EXECUTE FUNCTION reject_order()`)
		if _, err := a.Store.createOrder(ctx, testOrder("rejected", "1.00", "::1"), "wxp://default", false); err == nil {
			t.Fatal("order failure hidden")
		}
		if scalarTest(t, a, "SELECT count(*)::text FROM pay_order WHERE state=0") != "0" {
			t.Fatal("failed order leaked reservation")
		}
		sqlTest(t, a, "DROP TRIGGER reject_order ON pay_order; DROP FUNCTION reject_order()")
		o := makeOrder(t, a, "core-failure", "1.00")
		if o.ReallyPrice != "1.00" {
			t.Fatal("amount unavailable after rollback")
		}
		if err := a.Store.confirmManually(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		sqlTest(t, a, `CREATE FUNCTION reject_sent() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.state=1 THEN RAISE EXCEPTION 'rejected'; END IF; RETURN NEW; END $$; CREATE TRIGGER reject_sent BEFORE UPDATE ON pay_order FOR EACH ROW EXECUTE FUNCTION reject_sent()`)
		if _, err := a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "success", nil }); err == nil {
			t.Fatal("core queue state failure suppressed")
		}
		if scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID) != "sending" || scalarTest(t, a, "SELECT attempts::text FROM notify_job WHERE order_pk=$1", o.ID) != "0" || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" {
			t.Fatal("failed notification persistence partially committed")
		}
		sqlTest(t, a, "DROP TRIGGER reject_sent ON pay_order; DROP FUNCTION reject_sent(); UPDATE notify_job SET locked_until=0")
		if n, err := a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "success", nil }); err != nil || n != 1 {
			t.Fatal("core failure recovery failed", n, err)
		}
	})
	t.Run("supplement_permissions_and_limits", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "supplement", "1.00")
		if _, _, err := a.Store.supplement(ctx, o.PayID, "test@example.test", "::1"); err == nil {
			t.Fatal("merchant ID permitted supplement")
		}
		if _, _, err := a.Store.supplement(ctx, o.OrderID, "test@example.test", "::1"); err == nil {
			t.Fatal("early supplement accepted")
		}
		sqlTest(t, a, "UPDATE pay_order SET create_date=create_date-61 WHERE id=$1", o.ID)
		_, created, err := a.Store.supplement(ctx, o.OrderID, " first@example.test ", "::ffff:127.0.0.1")
		if err != nil || !created {
			t.Fatal(created, err)
		}
		_, created, err = a.Store.supplement(ctx, o.OrderID, "second@example.test", "127.0.0.1")
		if err != nil || created {
			t.Fatal("duplicate supplement changed", err)
		}
		if scalarTest(t, a, "SELECT email FROM pay_order WHERE id=$1", o.ID) != "first@example.test" {
			t.Fatal("email overwritten")
		}
		setSettings(ctx, a.Store.Pool, map[string]string{"bd_num": "1"})
		next := makeOrder(t, a, "supplement-cap", "2.00")
		sqlTest(t, a, "UPDATE pay_order SET create_date=create_date-61 WHERE id=$1", next.ID)
		if _, _, err = a.Store.supplement(ctx, next.OrderID, "0", "127.0.0.1"); err == nil {
			t.Fatal("supplement cap bypassed")
		}
		if _, _, err = a.Store.supplement(ctx, next.OrderID, "0", "::1"); err != nil {
			t.Fatal("unrelated IPv6 address rejected", err)
		}
		if err = a.Store.confirmManually(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err = a.Store.supplement(ctx, o.OrderID, "test@example.test", "::1"); err == nil {
			t.Fatal("paid supplement accepted")
		}
	})
	t.Run("login_throttle_atomicity", func(t *testing.T) {
		resetOrders(t, a)
		for i := 0; i < 5; i++ {
			if _, err := a.Store.reserveLogin(ctx, "user", "::1"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := a.Store.reserveLogin(ctx, "user", "::1"); err == nil {
			t.Fatal("pair throttle missing")
		}
		if scalarTest(t, a, "SELECT attempts::text FROM admin_login_attempt WHERE bucket_key=$1", sha("address\x00::1")) != "5" {
			t.Fatal("rejected reservation not rolled back")
		}
		sqlTest(t, a, "UPDATE admin_login_attempt SET expires_at=0")
		saved, err := a.Store.reserveLogin(ctx, "user", "::1")
		if err != nil {
			t.Fatal(err)
		}
		newer, err := a.Store.reserveLogin(ctx, "user", "::1")
		if err != nil {
			t.Fatal(err)
		}
		if err = loginSucceeded(ctx, a.Store.Pool, saved); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT attempts::text FROM admin_login_attempt WHERE bucket_key=$1", newer.Key) != "2" {
			t.Fatal("new reservation cleared by stale success")
		}
		if err = loginSucceeded(ctx, a.Store.Pool, newer); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT count(*)::text FROM admin_login_attempt WHERE bucket_key=$1", newer.Key) != "0" {
			t.Fatal("success did not clear pair")
		}
		if scalarTest(t, a, "SELECT attempts::text FROM admin_login_attempt WHERE bucket_key=$1", sha("address\x00::1")) != "2" {
			t.Fatal("success cleared address budget")
		}
	})
	t.Run("http_admin_payment_and_security", func(t *testing.T) {
		resetOrders(t, a)
		w := requestTest(a, "GET", "/healthz", nil, nil, "")
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		if w = requestTest(a, "GET", "/", nil, nil, ""); w.Code != 502 {
			t.Fatal(w.Code)
		}
		if w = requestTest(a, "GET", "/readyz", nil, nil, ""); w.Code != 200 {
			t.Fatal(w.Code)
		}
		for action, ep := range a.routes {
			if !ep.admin || ep.method != "" || ep.name == "admin.login" {
				continue
			}
			if w = requestTest(a, "GET", action, nil, nil, ""); w.Code != 401 {
				t.Fatalf("unprotected action %s: %d", action, w.Code)
			}
		}
		w = requestTest(a, "POST", "/ahtai", map[string]string{"user": "testadmin", "pass": a.Store.Config.AdminPassword}, nil, "")
		wantCode(t, w, 1)
		var cookie *http.Cookie
		for _, c := range w.Result().Cookies() {
			if c.Name == "PHPSESSID" && c.Value != "" {
				cookie = c
			}
		}
		if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 1440 || cookie.Expires.IsZero() {
			t.Fatal("session cookie missing protection")
		}
		r := httptest.NewRequest("GET", "/ahtai/panel", nil)
		r.AddCookie(cookie)
		panel := httptest.NewRecorder()
		a.ServeHTTP(panel, r)
		renewed := false
		for _, c := range panel.Result().Cookies() {
			if c.Name == "PHPSESSID" && c.Value == cookie.Value && c.MaxAge == 1440 {
				renewed = true
			}
		}
		if !renewed {
			t.Fatal("session cookie not renewed")
		}
		match := regexp.MustCompile(`name="csrf-token" content="([a-f0-9]+)"`).FindStringSubmatch(panel.Body.String())
		if len(match) != 2 {
			t.Fatal("CSRF token missing", panel.Body.String()[:min(200, panel.Body.Len())])
		}
		csrf := match[1]
		if w = requestTest(a, "POST", "/admin/index/delOrder", map[string]string{"id": "1"}, cookie, ""); w.Code != 403 {
			t.Fatal("CSRF not enforced")
		}
		for _, path := range []string{"/cron", "/admin/index/saveAdminAccount"} {
			if got := requestTest(a, "POST", path, nil, cookie, csrf); got.Code != http.StatusNotFound {
				t.Fatal("retired action still active", path, got.Code)
			}
		}
		stats := decodeResponse(t, requestTest(a, "GET", "/admin/index/getMain", nil, cookie, ""))["data"].(map[string]any)
		if stats["GO_VERSION"] == nil || stats["OS"] == nil || stats["Framework"] == nil || stats["QR"] == nil {
			t.Fatal("missing runtime info")
		}
		for _, key := range []string{"PHP_VERSION", "PHP_OS", "Thinkphp", "gd"} {
			if _, ok := stats[key]; ok {
				t.Fatal("retired runtime field", key)
			}
		}
		validSettings := map[string]string{"key": "0", "pid": "1000", "close": "5", "wxpay": "wxp://收款?a=1&b=two+words#尾%25'", "email": "owner@example.test", "timeInterval": "0", "payNum": "0", "bdNum": "0"}
		wantCode(t, requestTest(a, "POST", "/admin/index/saveSetting", validSettings, cookie, csrf), 1)
		w = requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, "")
		wantCode(t, w, 1)
		if decodeResponse(t, w)["data"].(map[string]any)["key"] != "0" {
			t.Fatal("key zero lost")
		}
		validSettings["key"] = "test-key"
		wantCode(t, requestTest(a, "POST", "/admin/index/saveSetting", validSettings, cookie, csrf), 1)
		for _, field := range []string{"key", "pid", "close", "wxpay", "email", "timeInterval", "payNum", "bdNum"} {
			bad := map[string]string{}
			for k, v := range validSettings {
				bad[k] = v
			}
			delete(bad, field)
			wantCode(t, requestTest(a, "POST", "/admin/index/saveSetting", bad, cookie, csrf), -1)
		}
		mail := map[string]string{"host": "::1", "port": "587", "from_name": "系统", "user_name": "test@example.test", "password": " smtp-password ", "from": "sender@example.test", "encryption": "tls"}
		wantCode(t, requestTest(a, "POST", "/admin/index/setEmail", mail, cookie, csrf), 1)
		mail["password"] = ""
		delete(mail, "encryption")
		wantCode(t, requestTest(a, "POST", "/admin/index/setEmail", mail, cookie, csrf), 1)
		w = requestTest(a, "GET", "/admin/index/getEmail", nil, cookie, "")
		v := decodeResponse(t, w)
		if v["password"] != "" || v["encryption"] != "tls" || v["passwordConfigured"] != true {
			t.Fatal("SMTP credentials exposed or cleared", v)
		}
		if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='e_password'") != " smtp-password " {
			t.Fatal("SMTP password changed")
		}
		for _, mode := range []string{"", "plain", "TLS"} {
			mail["encryption"] = mode
			wantCode(t, requestTest(a, "POST", "/admin/index/setEmail", mail, cookie, csrf), -1)
		}
		m := signedCreate("http-order")
		w = requestTest(a, "POST", "/createOrder", m, nil, "")
		wantCode(t, w, 1)
		data := decodeResponse(t, w)["data"].(map[string]any)
		id := data["orderId"].(string)
		wantCode(t, requestTest(a, "GET", "/getOrder", map[string]string{"orderId": id}, nil, ""), 1)
		wantCode(t, requestTest(a, "GET", "/checkOrder", map[string]string{"orderId": id}, nil, ""), -1)
		r = httptest.NewRequest("GET", "/payPage/pay?orderId="+id, nil)
		page := httptest.NewRecorder()
		a.ServeHTTP(page, r)
		if page.Code != 200 || strings.Contains(page.Body.String(), "ZgotmplZ") || !strings.Contains(page.Body.String(), "site_with_underscore_name_with_underscore") {
			t.Fatal("payment template invalid", page.Code, page.Body.String()[:min(1000, page.Body.Len())])
		}
		qrSource := regexp.MustCompile(`src="(/enQrcode[^\"]+)"`).FindStringSubmatch(page.Body.String())
		if len(qrSource) != 2 {
			t.Fatal("payment QR source missing")
		}
		r.Header.Set("Accept", "application/vnd.wap.wml, text/html")
		mobilePage := httptest.NewRecorder()
		a.ServeHTTP(mobilePage, r)
		if !strings.Contains(mobilePage.Body.String(), "$('.open_app').show();") {
			t.Fatal("legacy WML mobile detection changed")
		}
		qrURL, e := url.Parse(html.UnescapeString(qrSource[1]))
		if e != nil || qrURL.Query().Get("url") != validSettings["wxpay"] {
			t.Fatal("payment QR contents changed", qrSource, e)
		}
		qr, err := qrPNG("wxp://test?a=1&b=2")
		if err != nil {
			t.Fatal(err)
		}
		w = requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": base64.StdEncoding.EncodeToString(qr)}, cookie, csrf)
		wantCode(t, w, 1)
		if decodeResponse(t, w)["data"] != "wxp://test?a=1&b=2" {
			t.Fatal("QR content corrupted")
		}
		qrFields := map[string]string{"type": "1", "price": "1.00", "pay_url": "wxp://fixed"}
		wantCode(t, requestTest(a, "POST", "/admin/index/addPayQrcode", qrFields, cookie, csrf), 1)
		wantCode(t, requestTest(a, "POST", "/admin/index/addPayQrcode", qrFields, cookie, csrf), -1)
		for _, id := range []string{"1junk", "1.0", "0", "01", "9223372036854775808"} {
			wantCode(t, requestTest(a, "POST", "/admin/index/delPayQrcode", map[string]string{"id": id}, cookie, csrf), -1)
		}
		for _, filter := range []map[string]string{{"page": "0"}, {"limit": "101"}, {"state": "3"}, {"orderId": "bad\ntext"}} {
			wantCode(t, requestTest(a, "GET", "/admin/index/getOrders", filter, cookie, ""), -1)
		}
		sqlTest(t, a, "UPDATE pay_qrcode SET id=9223372036854775807")
		w = requestTest(a, "GET", "/admin/index/getPayQrcodes", nil, cookie, "")
		wantCode(t, w, 0)
		if decodeResponse(t, w)["data"].([]any)[0].(map[string]any)["id"] != "9223372036854775807" {
			t.Fatal("BIGINT lost precision")
		}
		o, err := findOrder(ctx, a.Store.Pool, "order_id=$1", id)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.Store.confirmManually(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		w = requestTest(a, "GET", "/checkOrder", map[string]string{"orderId": id}, nil, "")
		wantCode(t, w, 1)
		callback := decodeResponse(t, w)["data"].(string)
		u, _ := url.Parse(callback)
		if u.Query().Get("name") != "name_with_underscore" || u.Query().Get("money") != "19.99" {
			t.Fatal("callback metadata changed")
		}
		wantCode(t, requestTest(a, "POST", "/admin/index/delOrder", map[string]string{"id": fmt.Sprint(o.ID)}, cookie, csrf), 1)
		if scalarTest(t, a, "SELECT count(*)::text FROM notify_job WHERE order_pk=$1", o.ID) != "0" {
			t.Fatal("deleted order left queue task")
		}
		sqlTest(t, a, "UPDATE setting SET vvalue='otheradmin' WHERE vkey='user'")
		if w = requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, ""); w.Code != 401 {
			t.Fatal("credential change did not revoke session")
		}
		sqlTest(t, a, "UPDATE setting SET vvalue=$1 WHERE vkey='user'", a.Store.Config.AdminUser)
	})
	t.Run("monitor_protocol_and_redirects", func(t *testing.T) {
		resetOrders(t, a)
		for _, route := range []string{"/appHeart", "/getState"} {
			m := signedMonitor(t, route, nil)
			wantCode(t, requestTest(a, "POST", route, m, nil, ""), 1)
			wantCode(t, requestTest(a, "GET", route, m, nil, ""), 1)
			delete(m, "sign_version")
			wantCode(t, requestTest(a, "POST", route, m, nil, ""), -1)
		}
		o := makeOrder(t, a, "monitor", "12.50")
		m := signedMonitor(t, "/appPush", map[string]string{"type": "1", "price": "12.50", "transMemo": fmt.Sprint(o.ID), "event_id": "http-event"})
		wantCode(t, requestTest(a, "POST", "/appPush", m, nil, ""), 1)
		m["price"] = "12.5"
		m["t"] = fmt.Sprint(time.Now().UnixMilli())
		wantCode(t, requestTest(a, "POST", "/appPush", signedMonitor(t, "/appPush", m), nil, ""), 1)
		m["transMemo"] = ""
		wantCode(t, requestTest(a, "POST", "/appPush", signedMonitor(t, "/appPush", m), nil, ""), -1)
		m["sign_type"] = "MD5"
		wantCode(t, requestTest(a, "POST", "/appPush", m, nil, ""), -1)
		if scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "1" || scalarTest(t, a, "SELECT count(*)::text FROM payment_event") != "1" {
			t.Fatal("duplicate payment recorded")
		}
		create := signedCreate("legacy-redirect")
		var w *httptest.ResponseRecorder
		delete(create, "sign")
		delete(create, "sign_type")
		create["isHtml"] = "1"
		create["sign"] = merchant.Sign(create, "test-key", "MD5")
		create["sign_type"] = "MD5"
		w = requestTest(a, "POST", "/createOrder", create, nil, "")
		if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/payPage/pay?orderId=") {
			t.Fatal("hosted payment redirect changed", w.Body.String())
		}
		if w = requestTest(a, "GET", "/submitBd", nil, nil, ""); w.Code != 405 {
			t.Fatal("supplement method changed")
		}
	})
	t.Run("statistics_literal_search_and_fixed_expiry", func(t *testing.T) {
		resetOrders(t, a)
		first := makeOrder(t, a, "stat-one", "10.10")
		second := makeOrder(t, a, "stat-two", "20.20")
		third := makeOrder(t, a, "stat-next-day", "30.30")
		today := time.Now().In(localTimezone)
		start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, localTimezone).Unix()
		sqlTest(t, a, "UPDATE pay_order SET state=1,create_date=$2,param='literal 100%_test' WHERE id=$1", first.ID, start)
		sqlTest(t, a, "UPDATE pay_order SET state=2,create_date=$2 WHERE id=$1", second.ID, start+86399)
		sqlTest(t, a, "UPDATE pay_order SET state=-1,create_date=$2 WHERE id=$1", third.ID, start+86400)
		stats, err := a.stats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v := stats.(map[string]any)["data"].(map[string]any)
		if v["todayOrder"] != int64(2) || v["todaySuccessOrder"] != int64(2) || v["todayCloseOrder"] != int64(0) || fmt.Sprint(v["todayMoney"]) != "30.30" || fmt.Sprint(v["countMoney"]) != "30.30" {
			t.Fatal("daily statistics boundaries/decimals changed", v)
		}
		for _, keyword := range []string{"%", "100%_", "stat-one"} {
			result, err := a.list(ctx, map[string]string{"orderId": keyword}, true)
			if err != nil || result.(map[string]any)["count"] != int64(1) {
				t.Fatal("literal search changed", keyword, result, err)
			}
		}
		if err = setSettings(ctx, a.Store.Pool, map[string]string{"close": "1"}); err != nil {
			t.Fatal(err)
		}
		o := makeOrder(t, a, "fixed-expiry", "2.00")
		if o.ExpiresAt-o.CreateDate != 60 {
			t.Fatal("expiry config ignored")
		}
		if err = setSettings(ctx, a.Store.Pool, map[string]string{"close": "5"}); err != nil {
			t.Fatal(err)
		}
		stored, err := findOrder(ctx, a.Store.Pool, "id=$1", o.ID)
		if err != nil || stored.ExpiresAt != o.ExpiresAt {
			t.Fatal("expiry changed retroactively", err)
		}
	})
	t.Run("signed_amount_and_quota", func(t *testing.T) {
		resetOrders(t, a)
		m := signedCreate("php-raw-price")
		delete(m, "sign")
		delete(m, "sign_type")
		m["money"] = "0019.9"
		m["sign"] = merchant.Sign(m, "test-key", "MD5")
		m["sign_type"] = "MD5"
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for k, v := range m {
			if err := form.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/createOrder", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		wantCode(t, w, 1)
		data := decodeResponse(t, w)["data"].(map[string]any)
		if data["price"] != "0019.9" || data["reallyPrice"] != "19.90" {
			t.Fatal("initial amount text changed", data)
		}
		delete(m, "sign")
		delete(m, "sign_type")
		m["money"] = "19.90"
		m["sign"] = merchant.Sign(m, "test-key", "MD5")
		m["sign_type"] = "MD5"
		w = requestTest(a, "POST", "/createOrder", m, nil, "")
		wantCode(t, w, 1)
		if decodeResponse(t, w)["data"].(map[string]any)["orderId"] != data["orderId"] {
			t.Fatal("equivalent amount retry created new order")
		}

		m = signedCreate("php-json-price")
		delete(m, "sign")
		delete(m, "sign_type")
		m["money"] = "20"
		m["sign"] = merchant.Sign(m, "test-key", "MD5")
		m["sign_type"] = "MD5"
		jsonFields := map[string]any{}
		for k, v := range m {
			jsonFields[k] = v
		}
		jsonFields["pid"] = 1000
		jsonFields["money"] = json.Number("20")
		raw, _ := json.Marshal(jsonFields)
		r = httptest.NewRequest("POST", "/createOrder", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/vnd.govmq+json")
		r.RemoteAddr = "127.0.0.1:1234"
		w = httptest.NewRecorder()
		a.ServeHTTP(w, r)
		wantCode(t, w, 1)
		if decodeResponse(t, w)["data"].(map[string]any)["price"] != "20" {
			t.Fatal("JSON price changed")
		}

		resetOrders(t, a)
		if err := setSettings(ctx, a.Store.Pool, map[string]string{"pay_num": " 1legacy", "close": "+10"}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Store.createOrder(ctx, testOrder("invalid-limit", "10.00", "127.0.0.1"), "wxp://test", true); err == nil {
			t.Fatal("invalid quota accepted")
		}
		if err := setSettings(ctx, a.Store.Pool, map[string]string{"pay_num": "1", "close": "10"}); err != nil {
			t.Fatal(err)
		}
		o, err := a.Store.createOrder(ctx, testOrder("legacy-limit-1", "10.00", "127.0.0.1"), "wxp://legacy", true)
		if err != nil || o.ExpiresAt-o.CreateDate != 600 {
			t.Fatal("legacy timeout changed", err)
		}
		if _, err = a.Store.createOrder(ctx, testOrder("legacy-limit-2", "10.00", "127.0.0.1"), "wxp://legacy", true); err == nil {
			t.Fatal("historical quota became unlimited")
		}
		if err = a.Store.confirmManually(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "\u00a0success\u00a0", nil }); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID) != "pending" {
			t.Fatal("non-PHP whitespace acknowledged payment")
		}
		sqlTest(t, a, "UPDATE notify_job SET next_attempt=0")
		if _, err = a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) { return "\x00 \tsuccess\r\n", nil }); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID) != "sent" {
			t.Fatal("PHP acknowledgement rejected")
		}
	})
	t.Run("php_callback_url_validation", func(t *testing.T) {
		resetOrders(t, a)
		for _, field := range []string{"notify_url", "return_url"} {
			for i, tc := range []struct {
				url   string
				valid bool
			}{
				{"https://merchant.example/中文", false},
				{"https://merchant.example/?name=中文", false},
				{"https://merchant.example/%E4%B8%AD%E6%96%87", true},
				{"https://example.c-/notify", false},
				{"https://example." + strings.Repeat("a", 64) + "/notify", false},
				{"https://merchant.example:000443/notify", false},
				{"https://merchant.example:00443/notify", true},
				{"https://merchant.example:+80/notify", false},
				{"https://merchant.example:80abc/notify", false},
				{"https://shop.example:18443/pay/yipay/notify_url", true},
				{"https://merchant.example:1/notify", true},
				{"https://merchant.example:65535/notify", true},
				{"http://merchant.example/notify", false},
				{"http://merchant.example:18443/notify", false},
				{"https://merchant.example:0/notify", false},
				{"https://merchant.example:65536/notify", false},
			} {
				m := signedCreate(fmt.Sprintf("php-url-%s-%d", field, i))
				delete(m, "sign")
				delete(m, "sign_type")
				m[field] = tc.url
				m["sign"] = merchant.Sign(m, "test-key", "MD5")
				m["sign_type"] = "MD5"
				before := scalarTest(t, a, "SELECT count(*)::text FROM pay_order")
				w := requestTest(a, "POST", "/createOrder", m, nil, "")
				if tc.valid {
					wantCode(t, w, 1)
				} else {
					wantCode(t, w, -1)
					if decodeResponse(t, w)["msg"] != "回调地址必须使用公网 HTTPS 地址，端口范围为 1-65535" || before != scalarTest(t, a, "SELECT count(*)::text FROM pay_order") {
						t.Fatal("invalid callback URL inserted an order or changed rejection", field, tc.url, w.Body.String())
					}
				}
			}
		}
	})
	t.Run("reject_invalid_json", func(t *testing.T) {
		resetOrders(t, a)
		for i, body := range []string{"", "{", "[]", "null", `{"name":"\ud800"}`, `{"name":"one"}{"name":"two"}`, "{\"name\":\"bad\xff\"}", strings.Repeat("[", 512) + "0" + strings.Repeat("]", 512)} {
			m := signedCreate(fmt.Sprintf("php-json-source-%d", i))
			r := httptest.NewRequest("POST", "/createOrder?"+urlValues(m).Encode(), strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			wantCode(t, w, -1)
		}
		if scalarTest(t, a, "SELECT count(*)::text FROM pay_order") != "0" {
			t.Fatal("invalid JSON created orders")
		}
		before := scalarTest(t, a, "SELECT count(*)::text FROM pay_order")
		for _, body := range []string{`{"name":null}`, `{"name":true}`, `{"extra":[]}`, `{"extra":"\u0000"}`} {
			m := signedCreate("invalid-json-values")
			r := httptest.NewRequest("POST", "/createOrder?"+urlValues(m).Encode(), strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			wantCode(t, w, -1)
			if before != scalarTest(t, a, "SELECT count(*)::text FROM pay_order") {
				t.Fatal("invalid JSON business fields inserted an order", body)
			}
		}
	})
	t.Run("form_sources_and_payment_query", func(t *testing.T) {
		resetOrders(t, a)
		m := signedCreate("normalized-form-order")
		body := urlValues(m).Encode()
		r := httptest.NewRequest("POST", "/createOrder", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		wantCode(t, w, 1)
		id := decodeResponse(t, w)["data"].(map[string]any)["orderId"].(string)
		for _, query := range []string{"orderId=invalid&orderId=" + id, "orderId=" + id + "&orderId=invalid", "orderId=" + id + "&orderId[]=" + id} {
			r = httptest.NewRequest("GET", "/payPage/pay?"+query, nil)
			w = httptest.NewRecorder()
			a.ServeHTTP(w, r)
			expected := 400
			if w.Code != expected {
				t.Fatal("payment query used wrong assignment", w.Code, query)
			}
		}
		login := requestTest(a, "POST", "/ahtai", map[string]string{"user": "testadmin", "pass": a.Store.Config.AdminPassword}, nil, "")
		wantCode(t, login, 1)
		var cookie *http.Cookie
		for _, c := range login.Result().Cookies() {
			if c.Name == "PHPSESSID" && c.Value != "" {
				cookie = c
			}
		}
		if cookie == nil {
			t.Fatal("login cookie missing")
		}
		raw, err := os.ReadFile(a.sessionPath(cookie.Value))
		if err != nil {
			t.Fatal(err)
		}
		var sess session
		if err := json.Unmarshal(raw, &sess); err != nil {
			t.Fatal(err)
		}
		qr, err := qrPNG("wxp://post-upload-source")
		if err != nil {
			t.Fatal(err)
		}
		base64Text := base64.StdEncoding.EncodeToString(qr)
		for _, kind := range []string{"query_only", "multipart_field", "multipart_upload", "json"} {
			var input bytes.Buffer
			contentType := "application/x-www-form-urlencoded"
			query := "?base64=invalid-query"
			switch kind {
			case "query_only":
				query = "?base64=" + url.QueryEscape(base64Text)
			case "json":
				input.WriteString(`{"base64":"` + base64Text + `"}`)
				contentType = "application/json"
			case "multipart_field", "multipart_upload":
				writer := multipart.NewWriter(&input)
				if kind == "multipart_field" {
					if err := writer.WriteField("base64", base64Text); err != nil {
						t.Fatal(err)
					}
				} else {
					part, err := writer.CreateFormFile("file", "qr.png")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := part.Write(qr); err != nil {
						t.Fatal(err)
					}
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				contentType = writer.FormDataContentType()
			}
			r = httptest.NewRequest("POST", "/admin/qr/decode"+query, &input)
			r.Header.Set("Content-Type", contentType)
			r.Header.Set("X-CSRF-Token", sess.CSRF)
			r.AddCookie(cookie)
			w = httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if kind == "query_only" || kind == "json" {
				wantCode(t, w, -1)
			} else {
				wantCode(t, w, 1)
				if decodeResponse(t, w)["data"] != "wxp://post-upload-source" {
					t.Fatal("query replaced uploaded QR", kind, w.Body.String())
				}
			}
		}
		r = httptest.NewRequest("GET", "/ahtai?logout=1&logout=0", nil)
		r.AddCookie(cookie)
		w = httptest.NewRecorder()
		a.ServeHTTP(w, r)
		wantCode(t, w, -1)
		r = httptest.NewRequest("POST", "/ahtai", strings.NewReader("logout=1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		w = httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("POST logout failed", w.Code)
		}
		if _, err := os.Stat(a.sessionPath(cookie.Value)); !os.IsNotExist(err) {
			t.Fatal("POST logout left authenticated session", err)
		}
	})
	t.Run("session_storage_failure_is_actionable_and_recoverable", func(t *testing.T) {
		resetOrders(t, a)
		originalDir := a.Store.Config.RuntimeDir
		t.Cleanup(func() { a.Store.Config.RuntimeDir = originalDir })
		broken := t.TempDir() + "/runtime-file"
		if err := os.WriteFile(broken, []byte("not a directory"), 0600); err != nil {
			t.Fatal(err)
		}
		a.Store.Config.RuntimeDir = broken
		for _, path := range []string{"/ahtai", "/ahtai/panel", "/admin/index/getSettings", "/getMenu", "/admin/qr/decode"} {
			for _, ajax := range []bool{false, true} {
				method := "GET"
				if path == "/admin/qr/decode" {
					method = "POST"
				}
				r := httptest.NewRequest(method, path, nil)
				if ajax {
					r.Header.Set("X-Requested-With", "XMLHttpRequest")
				}
				w := httptest.NewRecorder()
				a.ServeHTTP(w, r)
				if w.Code != 503 || !strings.Contains(w.Body.String(), "RUNTIME_DIR/sessions") || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("unwritable session storage produced opaque failure", path, w.Code, w.Body.String())
				}
			}
		}
		wantCode(t, requestTest(a, "GET", "/getState", signedMonitor(t, "/getState", nil), nil, ""), 1)
		if err := os.Remove(broken); err != nil {
			t.Fatal(err)
		}
		login := requestTest(a, "POST", "/ahtai", map[string]string{"user": "testadmin", "pass": a.Store.Config.AdminPassword}, nil, "")
		wantCode(t, login, 1)
		entries, err := os.ReadDir(broken + "/sessions")
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".json") {
			t.Fatal("session probe left temporary files", entries)
		}
		a.Store.Config.RuntimeDir = originalDir
		if err := a.Store.Bootstrap(ctx, true); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("callback_panics_record_failure_and_continue_batch", func(t *testing.T) {
		resetOrders(t, a)
		first, second := makeOrder(t, a, "panic-first", "1.00"), makeOrder(t, a, "panic-second", "2.00")
		for _, order := range []*Order{first, second} {
			if err := a.Store.confirmManually(ctx, order.ID); err != nil {
				t.Fatal(err)
			}
		}
		processed, err := a.RunDue(ctx, 2, func(_ context.Context, order *Order) (string, error) {
			if order.ID == first.ID {
				panic("private merchant callback details")
			}
			return "success", nil
		})
		if err != nil || processed != 2 {
			t.Fatal("callback panic stopped batch", processed, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", first.ID) != "2" || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", second.ID) != "1" {
			t.Fatal("panic affected confirmed receipt or next callback")
		}
		if scalarTest(t, a, "SELECT status||':'||attempts::text||':'||last_error||':'||locked_until::text FROM notify_job WHERE order_pk=$1", first.ID) != "pending:1:callback_delivery_failed:0" {
			t.Fatal("panic failed to release lease and record safe retry reason")
		}
		delay := scalarTest(t, a, "SELECT (next_attempt-updated_at)::text FROM notify_job WHERE order_pk=$1", first.ID)
		if delay != "30" {
			t.Fatal("panic used different retry schedule", delay)
		}
		sqlTest(t, a, "UPDATE notify_job SET next_attempt=0 WHERE order_pk=$1", first.ID)
		if processed, err := a.RunDue(ctx, 2, func(context.Context, *Order) (string, error) { return "success", nil }); err != nil || processed != 1 {
			t.Fatal("failed callback could not retry", processed, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", first.ID) != "1" {
			t.Fatal("retry did not complete first callback")
		}
	})
	t.Run("auxiliary_mail_panics_preserve_saved_state_and_batch", func(t *testing.T) {
		resetOrders(t, a)
		oldMail := a.Mail
		t.Cleanup(func() { a.Mail = oldMail })
		a.Mail = func(context.Context, []string, string, string) (bool, error) { panic("private SMTP configuration") }
		if err := setSettings(ctx, a.Store.Pool, map[string]string{"email": "owner@example.test"}); err != nil {
			t.Fatal(err)
		}
		first := makeOrder(t, a, "mail-panic-supplement", "3.00")
		sqlTest(t, a, "UPDATE pay_order SET create_date=create_date-61 WHERE id=$1", first.ID)
		w := requestTest(a, "POST", "/submitBd", map[string]string{"orderId": first.OrderID, "email": "customer@example.test"}, nil, "")
		wantCode(t, w, 1)
		if strings.Contains(w.Body.String(), "private") || scalarTest(t, a, "SELECT send_mail::text FROM pay_order WHERE id=$1", first.ID) != "1" {
			t.Fatal("mail panic lost saved supplement", w.Body.String())
		}
		second := makeOrder(t, a, "mail-panic-next-job", "4.00")
		for _, o := range []*Order{first, second} {
			if err := a.Store.confirmManually(ctx, o.ID); err != nil {
				t.Fatal(err)
			}
		}
		if count, err := a.RunDue(ctx, 20, func(context.Context, *Order) (string, error) { return "success", nil }); err != nil || count != 2 {
			t.Fatal("mail panic stopped queue", count, err)
		}
		if scalarTest(t, a, "SELECT count(*)::text FROM pay_order WHERE state=1") != "2" {
			t.Fatal("mail panic lost successful notifications")
		}
	})
}

func TestSettingsValidation(t *testing.T) {
	valid := map[string]string{"key": "0", "pid": "9223372036854775807", "close": "5", "wxpay": "wxp://test", "email": "owner@example.test", "timeInterval": "0", "payNum": "0", "bdNum": "0"}
	if _, err := validateSettings(valid); err != nil {
		t.Fatal(err)
	}
	for field, values := range map[string][]string{"key": {"", "bad\nkey", strings.Repeat("a", 1025)}, "pid": {"-1", "01", "9223372036854775808"}, "close": {"0", "525601", "1.0"}, "wxpay": {"bad\rtext", strings.Repeat("界", 256)}, "email": {"not-email", "x\r@example.test"}, "timeInterval": {"86401", "-1"}, "payNum": {"2147483648", "0x10"}, "bdNum": {"2147483648", "+1"}} {
		for _, v := range values {
			m := map[string]string{}
			for k, value := range valid {
				m[k] = value
			}
			m[field] = v
			if _, err := validateSettings(m); err == nil {
				t.Errorf("accepted invalid %s", field)
			}
		}
	}
	for _, s := range []string{"1", "9007199254740993", "9223372036854775807"} {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || fmt.Sprint(n) != s {
			t.Fatal("record id precision")
		}
	}
}
