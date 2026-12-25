package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScalarParameters(t *testing.T) {
	for _, tc := range []struct {
		query, body string
		valid       bool
	}{
		{"", "{\"money\":19.90}", true}, {"?money=19.90", "{\"money\":\"19.90\"}", true},
		{"?money=19.90", "{\"money\":19.90}", false},
		{"?money=19.90&money=19.90", "{}", false}, {"?money%5B%5D=a", "{}", false}, {"?a=%gg", "{}", false},
		{"", "{\"money\":1,\"\\u006doney\":2}", false}, {"", "{\"x\":null}", false}, {"", "{\"x\":[]}", false}, {"", "{}{}", false}, {"", "{\"x\":1,", false},
	} {
		r := httptest.NewRequest("POST", "/"+tc.query, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		m, err := Parameters(r)
		if (err == nil) != tc.valid || (tc.valid && m["money"] != "19.90") {
			t.Errorf("%+v: %v %v", tc, m, err)
		}
	}
}
