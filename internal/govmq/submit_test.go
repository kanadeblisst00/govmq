package govmq

import (
	"net/http/httptest"
	"strings"
	"testing"
	assets "govmq"
)

func TestExactRoutes(t *testing.T) {
	a, err := NewApp(&Store{Config: Config{AdminPath: "/entry"}}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/submit.php", "/payPage/pay.php", "/qr-code/test.php", "/index.php/getState", "/GETSTATE", "/getState.html", "/getState/", "/admin/index/getsettings", "/ahtai", "/admin/login.html", "/aaa.html"} {
		if w := requestTest(a, "GET", path, nil, nil, ""); w.Code != 404 {
			t.Error(path, w.Code)
		}
	}
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/healthz", 200}, {"POST", "/healthz", 405}, {"POST", "/readyz", 405}, {"GET", "/submitBd", 405}, {"GET", "/admin/index/delOrder", 405}, {"GET", "/admin/qr/decode", 405}, {"PUT", "/enQrcode", 405}, {"GET", "/?s=getState", 502},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("_method=POST"))
		r.Header.Set("X-HTTP-Method-Override", "POST")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Error(tc.path, w.Code)
		}
	}
	for _, path := range []string{"/healthz", "/admin/index/getMain", "/api.html", "/admin", "/a/../b", "/", "/x?"} {
		if _, err := NewApp(&Store{Config: Config{AdminPath: path}}, assets.Assets); err == nil {
			t.Error("invalid login path", path)
		}
	}
}
