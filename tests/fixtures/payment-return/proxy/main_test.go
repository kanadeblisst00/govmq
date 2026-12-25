package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPreserveSignedMerchantReturn(t *testing.T) {
	const host = "govmq-return-1012.127.0.0.1.nip.io"
	const query = "name=%E6%B5%8B%E8%AF%95%E5%95%86%E5%93%81_A%2BB+%26+%E4%B8%AD%E6%96%87%7E&trade_status=TRADE_SUCCESS&sign=synthetic&sign_type=HMAC-SHA256"
	merchant := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host+"\n"+r.URL.RequestURI())
	}))
	defer merchant.Close()
	upstream, _ := url.Parse(merchant.URL)
	proxy := httptest.NewServer(merchantHandler(host, upstream))
	defer proxy.Close()
	req, err := http.NewRequest(http.MethodGet, proxy.URL+"/return/retry?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := host + "\n/return/retry?" + query
	if resp.StatusCode != http.StatusOK || string(body) != want {
		t.Fatalf("merchant request changed: status=%d body=%q, want=%q", resp.StatusCode, body, want)
	}
}
