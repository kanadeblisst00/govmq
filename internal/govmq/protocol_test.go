package govmq

import (
	"govmq/internal/merchant"

	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	assets "govmq"
)

func TestHealthWithInvalidConfiguration(t *testing.T) {
	s, err := NewStore(Config{Host: "127.0.0.1", Port: "invalid"}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Pool.Close()
	a, err := NewApp(s, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for p, status := range map[string]int{"/healthz": 200, "/": 502, "/readyz": 503} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != status {
			t.Fatalf("%s returned %d", p, w.Code)
		}
	}
}

func TestErrorVisibility(t *testing.T) {
	w := httptest.NewRecorder()
	apiError(w, errors.New("diagnostic_failure"))
	if strings.Contains(w.Body.String(), "diagnostic_failure") || w.Header().Get("X-Request-ID") == "" {
		t.Fatal("internal error exposed or correlation identifier missing")
	}
}

func TestPHPSignatureCompatibility(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-signatures.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Mode, Key, Sign string
		Params          map[string]string
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := merchant.Sign(c.Params, c.Key, c.Mode); got != c.Sign {
			t.Errorf("mode %s: %s != %s", c.Mode, got, c.Sign)
		}
	}
}
func TestInputBoundaries(t *testing.T) {
	for raw, want := range map[string]int64{"0.01": 1, "1": 100, "0001.1": 110, "99999999.99": 9999999999} {
		got, err := cents(raw)
		if err != nil || got != want {
			t.Errorf("money %q: %d %v", raw, got, err)
		}
	}
	for _, raw := range []string{"0", "0.001", "1.999", "1e2", "-1", "+1", "1.", "100000000", "NaN", "1\x00", " 1", "１２"} {
		if _, err := cents(raw); err == nil {
			t.Errorf("accepted money %q", raw)
		}
	}
	for _, id := range []string{"1", "9007199254740993", "9223372036854775807"} {
		if _, err := recordID(map[string]string{"id": id}); err != nil {
			t.Error(err)
		}
	}
	for _, id := range []string{"0", "01", "-1", "+1", "1junk", "1.0", "1e0", "9223372036854775808", "99999999999999999999", " 1"} {
		if _, err := recordID(map[string]string{"id": id}); err == nil {
			t.Errorf("accepted id %q", id)
		}
	}
	for _, input := range []struct{ query, body string }{{"money=1", "money=2"}, {"money%5B%5D=1", ""}, {"name=%00", ""}, {"name=%ff", ""}} {
		r := httptest.NewRequest("POST", "/?"+input.query, strings.NewReader(input.body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err := parameters(r); err == nil {
			t.Errorf("accepted malformed parameters %+v", input)
		}
	}
	r := httptest.NewRequest("POST", "/?name=a%2Bb", strings.NewReader("name=a%2Bb"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	m, err := parameters(r)
	if err != nil || m["name"] != "a+b" {
		t.Fatal(m, err)
	}
	for _, s := range []string{`{"name":true}`, `{"name":null}`, `{"name":[]}`, `{"name":{}}`, `{"name":"\u0000"}`} {
		r = httptest.NewRequest("POST", "/", strings.NewReader(s))
		r.Header.Set("Content-Type", "application/json")
		if _, err = parameters(r); err == nil {
			t.Errorf("accepted JSON %s", s)
		}
	}
	if err = assertUnambiguous(map[string]string{"name": "one&money=0.01"}); err == nil {
		t.Fatal("ambiguous fields accepted")
	}
	if err = assertUnambiguous(map[string]string{"name": "a&b=hello"}); err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{"::ffff:127.0.0.1": "127.0.0.1", "2001:4860:0:0::8888": "2001:4860::8888"} {
		got, err := canonicalIP(raw)
		if err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
}
func TestCallbackSafety(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "10.0.0.1", "172.16.0.1", "192.168.0.1", "100.64.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "::1", "::ffff:8.8.8.8", "fc00::1", "fe80::1", "2001:db8::1", "2001::1", "2002::1"} {
		if publicIP(ip) {
			t.Errorf("accepted IP %s", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888"} {
		if !publicIP(ip) {
			t.Errorf("rejected public IP %s", ip)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "http://127.0.0.1", "http://localhost", "http://svc.internal", "http://2130706433", "http://0x7f000001", "http://127.1", "http://example.com:8080", "https://user:pass@example.com", "https://example.com/#fragment", "http://example.com/\\test", "http://example.com/a b"} {
		if validURL(raw) {
			t.Errorf("accepted URL %s", raw)
		}
	}
	for _, raw := range []string{"https://merchant.example/notify?a=1", "https://8.8.8.8:80/path", "https://[2001:4860:4860::8888]/"} {
		if !validURL(raw) {
			t.Errorf("rejected URL %s", raw)
		}
	}
	calls := 0
	_, err := safeGet(context.Background(), "https://merchant.example/notify", func(context.Context, string) ([]string, error) { calls++; return []string{"8.8.8.8", "127.0.0.1"}, nil })
	if err == nil || err.Error() != "callback_address_rejected" || calls != 1 {
		t.Fatal(err, calls)
	}
}
func TestConfigurationPreservesText(t *testing.T) {
	keys := []string{"DATABASE_HOSTNAME", "DATABASE_HOSTPORT", "DATABASE_DATABASE", "DATABASE_USERNAME", "DATABASE_PASSWORD", "DATABASE_CHARSET", "DATABASE_SSLMODE", "ADMIN_USERNAME", "ADMIN_PASSWORD", "ADMIN_LOGIN_PATH", "APP_DEBUG", "APP_SHOW_ERROR", "COOKIE_SECURE", "LISTEN_ADDR", "RUNTIME_DIR"}
	for _, k := range keys {
		for _, name := range []string{k, "PHP_" + k} {
			v, exists := os.LookupEnv(name)
			_ = os.Unsetenv(name)
			t.Cleanup(func() {
				if exists {
					_ = os.Setenv(name, v)
				} else {
					_ = os.Unsetenv(name)
				}
			})
		}
	}
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("DATABASE_USERNAME=false\nDATABASE_DATABASE=true\nDATABASE_PASSWORD=\" pass  \"\nADMIN_USERNAME=true\nADMIN_PASSWORD=' secret '\nADMIN_LOGIN_PATH=off\nAPP_DEBUG=false\nAPP_SHOW_ERROR=true\nCOOKIE_SECURE=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "false" || c.Database != "true" || c.Password != " pass  " || c.AdminPassword != " secret " || c.AdminPath != "/off" || c.ShowError || !c.CookieSecure {
		t.Fatal("text/boolean config changed")
	}
	t.Setenv("ADMIN_PASSWORD", "  spaced  ")
	t.Setenv("DATABASE_HOSTPORT", `"5432"`)
	c, err = LoadConfig(file)
	if err != nil || c.AdminPassword != " secret " {
		t.Fatal("explicit file credential overridden", err)
	}
	// Without a file value, preserve the complete process credential.
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadConfig(file)
	if err != nil || c.AdminPassword != "  spaced  " || c.Port != "5432" {
		t.Fatal("process credential changed", err)
	}
	for _, password := range []string{"short", strings.Repeat("a", 73), "secret\x00", string([]byte{'a', 'b', 'c', 'd', 'e', 255})} {
		if validateAdminPassword(password) == nil {
			t.Errorf("invalid admin password accepted")
		}
	}
}
func TestQRContentAndLimits(t *testing.T) {
	for _, content := range []string{"wxp://收款?a=1&b=two+words#尾%25'", strings.Repeat("x", 1024), strings.Repeat("a", 2048), strings.Repeat("中文", 160)} {
		png, err := qrPNG(content)
		if err != nil {
			t.Fatal(err)
		}
		text, err := decodeQR(png)
		if err != nil || text != content {
			t.Fatalf("QR round trip (%d bytes): %v", len(content), err)
		}
	}
	for _, content := range []string{"", strings.Repeat("a", 2049), "a\nb", "a\x00", string([]byte{255})} {
		if _, err := qrPNG(content); err == nil {
			t.Errorf("invalid QR accepted")
		}
	}
	if _, err := decodeBase64("%%%invalid"); err == nil {
		t.Fatal("invalid base64 accepted")
	}
	if _, err := decodeBase64(strings.Repeat("a", 4*((maxImageBytes+2)/3)+1)); err == nil {
		t.Fatal("large base64 accepted")
	}
	for _, b := range [][]byte{nil, []byte("hello"), make([]byte, maxImageBytes+1), pngHeader(6001, 1), pngHeader(4000, 4000)} {
		if _, err := decodeQR(b); err == nil {
			t.Fatal("invalid/oversized image accepted")
		}
	}
	previous := debug.SetMemoryLimit(32 * 1024 * 1024)
	_, memoryErr := decodeQR(pngHeader(1000, 1000))
	debug.SetMemoryLimit(previous)
	if memoryErr == nil || memoryErr.Error() != "可用内存不足，请缩小图片后重试" {
		t.Fatal("image memory guard missing", memoryErr)
	}
	content := "wxp://poster-经营码?hello=world&amount=1"
	blob, err := qrPNG(content)
	if err != nil {
		t.Fatal(err)
	}
	qr, err := png.Decode(bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}
	poster := image.NewRGBA(image.Rect(0, 0, 2400, 3200))
	for y := 0; y < 3200; y++ {
		for x := 0; x < 2400; x++ {
			poster.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	for y := 0; y < qr.Bounds().Dy()*5; y++ {
		for x := 0; x < qr.Bounds().Dx()*5; x++ {
			poster.Set(x+650, y+650, qr.At(x/5, y/5))
		}
	}
	var b bytes.Buffer
	if err = png.Encode(&b, poster); err != nil {
		t.Fatal(err)
	}
	text, err := decodeQR(b.Bytes())
	if err != nil || text != content {
		t.Fatal("poster decode failed", err)
	}
}
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header, w)
	binary.BigEndian.PutUint32(header[4:], h)
	header[8] = 8
	header[9] = 2
	binary.Write(&b, binary.BigEndian, uint32(13))
	b.WriteString("IHDR")
	b.Write(header)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("IHDR"), header...)))
	return b.Bytes()
}
