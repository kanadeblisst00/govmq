// This proxy keeps the browser on the original signed merchant URL while the
// isolated merchant is reached through a loopback SSH tunnel.
package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	host := os.Getenv("MERCHANT_HOST")
	upstream, err := url.Parse(os.Getenv("MERCHANT_UPSTREAM"))
	if err != nil || host == "" || upstream == nil || upstream.Scheme != "http" || upstream.Host == "" {
		log.Fatal("MERCHANT_HOST and an http MERCHANT_UPSTREAM are required")
	}
	server := &http.Server{
		Addr: ":8080", ReadHeaderTimeout: 5 * time.Second,
		Handler: merchantHandler(host, upstream),
	}
	log.Fatal(server.ListenAndServe())
}

func merchantHandler(host string, upstream *url.URL) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.Transport = &http.Transport{Proxy: nil, ResponseHeaderTimeout: 10 * time.Second}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host && r.Host != host+":80" {
			http.Error(w, "unexpected merchant host", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodGet || (r.URL.Path != "/health" && !strings.HasPrefix(r.URL.Path, "/return/")) {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
