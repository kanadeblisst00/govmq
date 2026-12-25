package govmq

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLogout(t *testing.T) {
	a := integrationApp(t)
	for _, query := range []string{"logout=1", "logout=0"} {
		t.Run(query, func(t *testing.T) {
			cookie, _ := sessionBoundaryLogin(t, a)
			r := httptest.NewRequest("GET", "/ahtai?"+query, nil)
			r.AddCookie(cookie)
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if query == "logout=1" {
				if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "登录") {
					t.Fatalf("logout did not return login page: status=%d", w.Code)
				}
				if _, err := os.Stat(a.sessionPath(cookie.Value)); !os.IsNotExist(err) {
					t.Fatalf("logout retained session file: %v", err)
				}
				if next := requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, ""); next.Code != 401 {
					t.Fatalf("old cookie still authenticated: status=%d", next.Code)
				}
			} else {
				if w.Code != 302 || w.Header().Get("Location") != "/ahtai/panel" {
					t.Fatalf("false logout lost session: status=%d", w.Code)
				}
				wantCode(t, requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, ""), 1)
				a.clearSession(httptest.NewRecorder(), r)
			}
		})
	}
}
