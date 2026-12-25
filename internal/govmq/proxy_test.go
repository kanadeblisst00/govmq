package govmq

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForwardedClientIPTrustBoundary(t *testing.T) {
	trusted, err := (Config{TrustedProxyCIDRs: "127.0.0.1/32,::1/128,10.0.0.0/24"}).trustedProxies()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ peer, forwarded, expected string }{
		{"198.51.100.20:12", "203.0.113.10", "198.51.100.20"},
		{"127.0.0.1:12", "203.0.113.10", "203.0.113.10"},
		{"127.0.0.1:12", "198.51.100.1, 203.0.113.10", "203.0.113.10"},
		{"127.0.0.1:12", "spoofed, 203.0.113.10, 10.0.0.2", "203.0.113.10"},
		{"[::1]:12", "::ffff:203.0.113.10", "203.0.113.10"},
		{"127.0.0.1:12", "invalid", "127.0.0.1"},
		{"127.0.0.1:12", "", "127.0.0.1"},
	} {
		r := httptest.NewRequest("GET", "/ahtai", nil)
		r.RemoteAddr = tc.peer
		r.Header.Set("X-Forwarded-For", tc.forwarded)
		if got := forwardedClientIP(r, trusted); got != tc.expected {
			t.Fatal(tc, got)
		}
		if forwardedClientIP(r, nil) != remoteIP(r) {
			t.Fatal("unconfigured proxy trusted a header")
		}
	}
	for _, raw := range []string{"0.0.0.0/0", "::/0", "127.0.0.1", "invalid/32", "127.0.0.1/32,"} {
		if _, err := (Config{TrustedProxyCIDRs: raw}).trustedProxies(); err == nil {
			t.Fatal("accepted unsafe or malformed proxy configuration", raw)
		}
	}
}

func TestProxyLoginFailuresDoNotLockAnotherClient(t *testing.T) {
	a := integrationApp(t)
	a.Store.Config.TrustedProxyCIDRs = "127.0.0.1/32"
	if err := a.Store.Bootstrap(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := a.Store.reserveLogin(t.Context(), "testadmin", "203.0.113.10"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		client string
		status int
	}{{"203.0.113.10", 429}, {"203.0.113.11", 200}} {
		r := httptest.NewRequest("POST", "/ahtai", strings.NewReader("user=testadmin&pass=+test-password+"))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("X-Forwarded-For", tc.client)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal("proxy clients shared login limit", tc.client, w.Code)
		}
	}
}
