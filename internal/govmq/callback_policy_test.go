package govmq

import (
	"govmq/internal/merchant"

	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestHTTPSCallbackAllPorts(t *testing.T) {
	for port := 1; port <= 65535; port++ {
		raw := "https://merchant.example:" + strconv.Itoa(port) + "/notify"
		if !validURL(raw) {
			t.Fatalf("legal HTTPS port rejected: %d", port)
		}
	}
	for _, raw := range []string{
		"https://shop.example:18443/pay/yipay/notify_url",
		"https://shop.example:18443/pay/yipay/return_url?order_id=synthetic",
		"HTTPS://merchant.example:18443/notify",
		"https://[2001:4860:4860::8888]:65535/notify",
	} {
		if !validURL(raw) {
			t.Fatalf("custom HTTPS callback rejected: %s", raw)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // No network request can be sent by this validation probe.
		called := 0
		_, err := safeGet(ctx, raw, func(context.Context, string) ([]string, error) {
			called++
			return []string{"8.8.8.8"}, nil
		})
		wantCalls := 1
		if strings.Contains(raw, "[2001:") {
			wantCalls = 0
		}
		if err == nil || err.Error() != "callback_delivery_failed" || called != wantCalls {
			t.Fatalf("HTTPS callback rejected before delivery: %s err=%v resolver=%d", raw, err, called)
		}
	}
	for _, raw := range []string{
		"http://merchant.example/notify", "http://merchant.example:443/notify",
		"http://merchant.example:18443/notify", "ftp://merchant.example:18443/notify",
		"https://merchant.example:0/notify", "https://merchant.example:65536/notify",
		"https://127.0.0.1:18443/notify", "https://10.0.0.1:18443/notify",
		"https://merchant.local:18443/notify", "https://user:pass@merchant.example:18443/notify",
		"https://merchant.example:18443/notify#fragment",
	} {
		called := false
		_, err := safeGet(context.Background(), raw, func(context.Context, string) ([]string, error) {
			called = true
			return []string{"8.8.8.8"}, nil
		})
		if validURL(raw) || err == nil || err.Error() != "callback_url_rejected" || called {
			t.Fatalf("invalid callback reached DNS or delivery: %s err=%v", raw, err)
		}
	}
	_, err := safeGet(context.Background(), "https://merchant.example:18443/notify", func(context.Context, string) ([]string, error) {
		return []string{"8.8.8.8", "127.0.0.1"}, nil
	})
	if err == nil || err.Error() != "callback_address_rejected" {
		t.Fatal("custom port bypassed DNS public-address checks", err)
	}
}

func TestHTTPSCallbackOrderAndReturn(t *testing.T) {
	a := integrationApp(t)
	request := func(method string, fields map[string]string) *httptest.ResponseRecorder {
		return requestTest(a, method, "/createOrder", fields, nil, "")
	}
	for _, endpoint := range []string{"GET", "POST"} {
		resetOrders(t, a)
		m := signedCreate("https-port-" + url.PathEscape(endpoint))
		delete(m, "sign")
		delete(m, "sign_type")
		m["notify_url"] = "https://merchant.example:18443/notify"
		m["return_url"] = "https://merchant.example:65535/return?existing=1"
		m["sign"] = merchant.Sign(m, "test-key", "MD5")
		m["sign_type"] = "MD5"
		w := request(endpoint, m)
		wantCode(t, w, 1)
		id := scalarTest(t, a, "SELECT order_id FROM pay_order WHERE pay_id=$1", m["out_trade_no"])
		if scalarTest(t, a, "SELECT notify_url||'|'||return_url FROM pay_order WHERE order_id=$1", id) != m["notify_url"]+"|"+m["return_url"] {
			t.Fatal("custom ports changed stored or signed callback URLs")
		}
		sqlTest(t, a, "UPDATE pay_order SET state=2 WHERE order_id=$1", id)
		w = requestTest(a, "GET", "/checkOrder", map[string]string{"orderId": id}, nil, "")
		wantCode(t, w, 1)
		redirect, err := url.Parse(decodeResponse(t, w)["data"].(string))
		if err != nil || redirect.Scheme != "https" || redirect.Host != "merchant.example:65535" || redirect.Query().Get("existing") != "1" || redirect.Query().Get("notify_url") != m["notify_url"] {
			t.Fatal("custom HTTPS callback changed payment return", redirect, err)
		}
		sqlTest(t, a, "UPDATE pay_order SET return_url=$1 WHERE order_id=$2", "http://merchant.example:18443/return", id)
		wantCode(t, requestTest(a, "GET", "/checkOrder", map[string]string{"orderId": id}, nil, ""), -1)
		for _, field := range []string{"notify_url", "return_url"} {
			bad := signedCreate(fmt.Sprintf("https-only-%s-%s", endpoint, field))
			delete(bad, "sign")
			delete(bad, "sign_type")
			bad[field] = "http://merchant.example:18443/callback"
			bad["sign"] = merchant.Sign(bad, "test-key", "MD5")
			bad["sign_type"] = "MD5"
			before := scalarTest(t, a, "SELECT count(*)::text FROM pay_order")
			wantCode(t, request(endpoint, bad), -1)
			if scalarTest(t, a, "SELECT count(*)::text FROM pay_order") != before {
				t.Fatal("HTTP callback created a payment order")
			}
		}
	}
}
