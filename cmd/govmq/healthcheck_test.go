package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestHealthcheckAddress(t *testing.T) {
	for _, test := range []struct{ listen, want string }{
		{":39001", "127.0.0.1:39001"},
		{"0.0.0.0:39002", "127.0.0.1:39002"},
		{"[::]:39003", "[::1]:39003"},
		{"127.0.0.2:39004", "127.0.0.2:39004"},
		{"[::1]:39005", "[::1]:39005"},
	} {
		t.Run(test.listen, func(t *testing.T) {
			got, err := healthcheckAddress(test.listen)
			if err != nil || got != test.want {
				t.Fatalf("address=%q err=%v, want %q", got, err, test.want)
			}
		})
	}
	if _, err := healthcheckAddress("invalid"); err == nil {
		t.Fatal("invalid explicit listener must not silently use the default port")
	}
}

func TestHealthcheckUsesConfiguredListener(t *testing.T) {
	t.Chdir(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("unexpected probe path %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	t.Setenv("HEALTHCHECK_ADDR", "")
	t.Setenv("LISTEN_ADDR", address)
	t.Setenv("PHP_LISTEN_ADDR", address)
	if err := healthcheck(); err != nil {
		t.Fatal("probe did not follow LISTEN_ADDR", err)
	}
	// The same .env precedence as serving applies without requiring database or
	// administrator configuration for liveness.
	t.Setenv("PHP_LISTEN_ADDR", "127.0.0.1:1")
	if err := os.WriteFile(".env", []byte("LISTEN_ADDR="+address+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(); err != nil {
		t.Fatal("probe ignored the file listener", err)
	}
	t.Setenv("HEALTHCHECK_ADDR", address)
	if err := os.WriteFile(".env", []byte("malformed config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(); err != nil {
		t.Fatal("explicit HEALTHCHECK_ADDR must remain independent of .env", err)
	}
}

func TestHealthcheckRejectsUnhealthyResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	t.Setenv("HEALTHCHECK_ADDR", strings.TrimPrefix(server.URL, "http://"))
	if err := healthcheck(); err == nil {
		t.Fatal("unhealthy HTTP status was accepted")
	}
}
