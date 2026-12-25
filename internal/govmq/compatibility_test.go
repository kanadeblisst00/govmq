package govmq

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	assets "govmq"
)

// These expectations were produced by PHP 8.2 and the original application's
// validator functions, rather than copied from the Go implementation.
func TestPHPBehaviorCompatibility(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-behavior.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures struct {
		Emails, URLs []struct {
			Text  string
			Valid bool
		}
	}
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, c := range fixtures.Emails {
		if got := validEmail(c.Text); got != c.Valid {
			t.Errorf("email %q: Go=%v PHP=%v", c.Text, got, c.Valid)
		}
	}
	for _, c := range fixtures.URLs {
		want := callbackPolicyExpectation(c.Text, c.Valid)
		if got := validURL(c.Text); got != want {
			t.Errorf("URL %q: Go=%v policy=%v PHP=%v", c.Text, got, want, c.Valid)
		}
	}

}

func callbackPolicyExpectation(raw string, previous bool) bool {
	if strings.HasPrefix(strings.ToLower(raw), "http://") {
		return false
	}
	if raw == "https://merchant.example:81/notify" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if _, err = url.QueryUnescape(u.RawQuery); err != nil {
		return false
	}
	return previous
}
func TestPHPCallbackURLBoundaries(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-url-boundaries.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Text  string
		Valid bool
	}
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		want := callbackPolicyExpectation(fixture.Text, fixture.Valid)
		if got := validURL(fixture.Text); got != want {
			t.Errorf("URL %q: Go=%v policy=%v PHP=%v", fixture.Text, got, want, fixture.Valid)
		}
	}
}

func TestPHPValidatedMalformedPortDelivery(t *testing.T) {
	for _, port := range []string{"+80", "+0080", "80abc", "443.0", "443e0", "80]"} {
		raw := "https://merchant.example:" + port + "/notify"
		if validURL(raw) {
			t.Fatal("malformed port accepted", port)
		}
		called := false
		_, err := safeGet(context.Background(), raw, func(context.Context, string) ([]string, error) {
			called = true
			return []string{"8.8.8.8"}, nil
		})
		if err == nil || err.Error() != "callback_url_rejected" || called {
			t.Fatal("PHP cURL malformed URL must fail without dialing", port, err, called)
		}
	}
}

func TestQRUnavailableResponse(t *testing.T) {
	a, err := NewApp(&Store{Config: Config{AdminPath: "/ahtai"}}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for _, accept := range []string{"", "application/json"} {
		r := httptest.NewRequest("POST", "/admin/qr/decode", nil)
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		m := decodeResponse(t, w)
		if w.Code != 503 || m["code"] != float64(-1) || m["msg"] != "系统未就绪" || m["data"] != "" || len(m) != 3 {
			t.Fatal("QR bootstrap error contract changed", accept, w.Code, w.Body.String())
		}
	}
}

func TestJSONSourceTypesAndText(t *testing.T) {
	for _, body := range []string{`{"money":1}`, `{"money":1.0}`, `{"money":1e0}`} {
		r := httptest.NewRequest("POST", "/?money=1", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if _, err := parameters(r); err == nil {
			t.Fatal("GET text and JSON number treated as the same source type")
		}
	}
	for _, body := range []string{`{"name":"\ud800"}`, `{"name":"\udc00"}`, `{"name":"\ud800x"}`, `{"name":"one"}{"name":"two"}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if m, err := parameters(r); err == nil {
			t.Fatal("malformed JSON accepted", body, m, err)
		}
	}
	for _, value := range []string{`\ud83d\ude00`, `\\ud800`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+value+`"}`))
		r.Header.Set("Content-Type", "application/json")
		if _, err := parameters(r); err != nil {
			t.Fatal("valid JSON escape rejected", value, err)
		}
	}
	r := httptest.NewRequest("POST", "/?user=query&pass=query", strings.NewReader("user=body&pass=body"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if m, err := parameters(r, "user", "pass"); err != nil || m["user"] != "body" || m["pass"] != "body" {
		t.Fatal("POST fields overwritten by query", m, err)
	}
	for _, body := range []string{`{"user":123,"pass":"secret"}`, `{"user":"test","pass":123}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if _, err := parameters(r, "user", "pass"); err == nil {
			t.Fatal("numeric credential accepted")
		}
	}
}

func TestMultipartParameters(t *testing.T) {
	for _, query := range []string{"", "?name=商品%2Bname", "?name=conflict"} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		if err := w.WriteField("name", "商品+name"); err != nil {
			t.Fatal(err)
		}
		if err := w.WriteField("money", "12.00"); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/"+query, &body)
		r.Header.Set("Content-Type", w.FormDataContentType())
		m, err := parameters(r)
		if query == "?name=conflict" {
			if err == nil {
				t.Fatal("conflicting multipart source accepted")
			}
		} else if err != nil || m["name"] != "商品+name" || m["money"] != "12.00" {
			t.Fatalf("multipart fields lost: %v %v", m, err)
		}
	}
}

func TestPHPConfigurationPriority(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("ADMIN_USERNAME=testadmin\nADMIN_PASSWORD=\"\"\nAPP_DEBUG=false\nADMIN_LOGIN_PATH=\"\"\nDATABASE_USERNAME=false\nDATABASE_HOSTPORT=5432\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD", "stale-password")
	t.Setenv("ADMIN_LOGIN_PATH", "stale-path")
	t.Setenv("PHP_APP_DEBUG", "true")
	t.Setenv("DATABASE_USERNAME", "stale-user")
	c, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if c.AdminPassword != "" || c.AdminPath != "/ahtai" || c.ShowError || c.Username != "false" {
		t.Fatal("explicit file configuration overridden", c.AdminUser, c.AdminPath, c.ShowError, c.Username)
	}
}

func TestLegacyImageFormats(t *testing.T) {
	for _, format := range []string{"bmp", "avif", "wbmp"} {
		t.Run(format, func(t *testing.T) {
			blob, err := os.ReadFile("testdata/qr-legacy." + format)
			if err != nil {
				t.Fatal(err)
			}
			text, err := decodeQR(blob)
			if err != nil || text != "wxp://legacy-formats?a=1&b=two+words#frag" {
				t.Fatal(text, err)
			}
		})
	}
}

func TestRawQRWhitespaceAndBase64(t *testing.T) {
	content := "\u00a0wxp://unicode-edge\u3000"
	blob, err := qrPNG(content)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := decodeQR(blob); err != nil || text != content {
		t.Fatal("QR Unicode whitespace changed", text, err)
	}
	encoded := base64.StdEncoding.EncodeToString(blob)
	if text, err := decodeBase64(strings.TrimRight(encoded, "=")); err != nil || text != content {
		t.Fatal("unpadded base64 rejected", text, err)
	}
	if _, err := decodeBase64(encoded + "\u00a0"); err == nil {
		t.Fatal("Unicode whitespace accepted in base64")
	}
}

func TestAuxiliaryMailPanicIsolation(t *testing.T) {
	a := &App{Mail: func(context.Context, []string, string, string) (bool, error) { panic("private SMTP details") }}
	if sent, err := a.auxiliaryMail(context.Background(), []string{"owner@example.test"}, "subject", "body"); sent || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("auxiliary panic escaped or leaked", sent, err)
	}
}

func TestSessionFileCleanup(t *testing.T) {
	a := &App{Store: &Store{Config: Config{RuntimeDir: t.TempDir()}}}
	stale, active := strings.Repeat("a", 64), strings.Repeat("b", 64)
	dir := filepath.Dir(a.sessionPath(stale))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{stale + ".json", active + ".json", "foreign-session"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-sessionLifetime - time.Second)
	for _, name := range []string{stale + ".json", "foreign-session"} {
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.cleanupSessions(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.sessionPath(stale)); !os.IsNotExist(err) {
		t.Fatal("expired session retained", err)
	}
	for _, name := range []string{active + ".json", "foreign-session"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal("active or unrelated session removed", err)
		}
	}
}

func TestSafeCommandDiagnostics(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", userError("数据库版本高于当前程序，请使用匹配的版本"))
	if got := DiagnosticMessage(err); got != "数据库版本高于当前程序，请使用匹配的版本" {
		t.Fatal("actionable initialization error hidden", got)
	}
	if got := DiagnosticMessage(fmt.Errorf("password=private-secret SQL=private-query")); strings.Contains(got, "private") {
		t.Fatal("driver details exposed", got)
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("not a valid entry"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadConfig(path)
	if got := DiagnosticMessage(err); got != ".env 配置格式错误" {
		t.Fatal("configuration syntax error hidden", got)
	}
}
