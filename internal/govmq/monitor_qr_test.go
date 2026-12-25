package govmq

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMonitorBindingQRRequiresSessionAndCSRF(t *testing.T) {
	a := integrationApp(t)
	cookie, sess := sessionBoundaryLogin(t, a)
	for _, tc := range []struct {
		method string
		cookie *http.Cookie
		csrf   string
		status int
	}{{"GET", cookie, sess.CSRF, 405}, {"POST", nil, "", 401}, {"POST", cookie, "", 403}, {"POST", cookie, sess.CSRF, 200}} {
		r := httptest.NewRequest(tc.method, "https://binding.example:18443/admin/index/getmonitorqrcode", strings.NewReader(""))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", tc.csrf)
		if tc.cookie != nil {
			r.AddCookie(tc.cookie)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal("binding QR authorization", w.Code, tc.status)
		}
		if tc.status == 200 {
			text, err := decodeQR(w.Body.Bytes())
			key := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'")
			if err != nil || text != "binding.example:18443/"+key || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "image/png" {
				t.Fatal("binding QR content or cache policy", err)
			}
		}
	}
}

func TestMonitorBindingQRPreservesExternalPortBehindProxy(t *testing.T) {
	a := integrationApp(t)
	cookie, sess := sessionBoundaryLogin(t, a)
	for _, host := range []string{"public.example:18443", "[2001:db8::1]:18443", "bad.example/path", "user@bad.example", "bad.example:0", "bad.example:65536"} {
		w := requestTest(a, "POST", "/admin/index/getmonitorqrcode", map[string]string{"host": host}, cookie, sess.CSRF)
		if host == "public.example:18443" || host == "[2001:db8::1]:18443" {
			text, err := decodeQR(w.Body.Bytes())
			key := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'")
			if err != nil || text != host+"/"+key {
				t.Fatal("external binding host/port changed behind proxy", err)
			}
		} else {
			wantCode(t, w, -1)
		}
	}
}
