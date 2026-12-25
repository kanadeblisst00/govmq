package govmq

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// These request targets and Host values were captured from the original PHP
// SafeHttpClient, using real cURL and a local HTTP/TLS server without networking.
func TestPHPCallbackTargetBoundaries(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-callback-targets.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct{ URL, Host, URI, Error, Body string }
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, port := range []string{"1", "80", "81", "8443", "18443", "65535"} {
		fixtures = append(fixtures, struct{ URL, Host, URI, Error, Body string }{
			URL:  "https://merchant.example:" + port + "/a/../notify?x=%00",
			Host: "merchant.example:" + port, URI: "/notify?x=%00", Body: "success",
		}, struct{ URL, Host, URI, Error, Body string }{
			URL:  "https://merchant.example:" + port + "//%2F/notify?x=%00",
			Host: "merchant.example:" + port, URI: "//%2F/notify?x=%00", Body: "success",
		})
	}
	cert, roots := testCertificate(t)
	for _, f := range fixtures {
		t.Run(f.URL, func(t *testing.T) {
			// Keep the historical transport oracle, including HTTP serialization;
			// callback admission now deliberately requires HTTPS.
			if strings.Contains(f.URL, "%zz") || strings.Contains(f.URL, "/%/") {
				if validURL(f.URL) {
					t.Fatal("bad escape accepted")
				}
				return
			}
			if validURL(f.URL) != strings.HasPrefix(f.URL, "https://") {
				t.Fatal("callback HTTPS policy changed")
			}
			u, err := url.Parse(f.URL)
			if err != nil {
				t.Fatal(err)
			}
			original := *u
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			if u.Scheme == "https" {
				listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			}
			t.Cleanup(func() { listener.Close() })
			capture := make(chan callbackRequestCapture, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					capture <- callbackRequestCapture{err: err}
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				reader := bufio.NewReader(conn)
				line, err := reader.ReadString('\n')
				request := callbackRequestCapture{err: err}
				if fields := strings.Fields(line); len(fields) == 3 {
					request.URI = fields[1]
				}
				for err == nil {
					line, err = reader.ReadString('\n')
					if line == "\r\n" {
						break
					}
					if strings.HasPrefix(line, "Host: ") {
						request.Host = strings.TrimSuffix(strings.TrimPrefix(line, "Host: "), "\r\n")
					}
				}
				request.err = err
				capture <- request
				io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\nConnection: close\r\n\r\nsuccess")
			}()
			tr := callbackTransport("8.8.8.8", "80")
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", listener.Addr().String())
			}
			// Only the fixture trust/name is replaced; certificate verification stays on.
			tr.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12}
			body, err := fetchCallback(context.Background(), u, tr)
			if err != nil || body != f.Body {
				t.Fatalf("PHP body=%q error=%q; Go body=%q error=%v", f.Body, f.Error, body, err)
			}
			select {
			case got := <-capture:
				if got.err != nil || got.Host != f.Host || got.URI != f.URI {
					t.Fatalf("Go=%+v; PHP Host=%q URI=%q", got, f.Host, f.URI)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("fixture did not receive a request")
			}
			if *u != original {
				t.Fatal("callback serialization modified the original signed URL")
			}
		})
	}
}

func TestCallbackTargetKeepsIPv6Host(t *testing.T) {
	for _, raw := range []string{"http://[2001:4860:4860::8888]:80/", "https://[2001:4860:4860::8888]:00443/", "http://[2001:4860:4860::8888]:443/"} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		_, host := callbackRequestURL(u)
		want := "[2001:4860:4860::8888]"
		if u.Scheme == "http" && u.Port() == "443" {
			want += ":443"
		}
		if host != want {
			t.Fatal("IPv6 Host changed", raw, host)
		}
	}
}

func TestCallbackRetainsTLSVerification(t *testing.T) {
	cert, roots := testCertificate(t)
	for _, name := range []string{"untrusted_chain", "wrong_hostname"} {
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			handshake := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					handshake <- err
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				handshake <- tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}}).Handshake()
			}()
			tr := callbackTransport("8.8.8.8", "443")
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", listener.Addr().String())
			}
			if name == "wrong_hostname" {
				tr.TLSClientConfig = &tls.Config{RootCAs: roots}
			}
			u, err := url.Parse("https://merchant.example:00443//%2F/notify")
			if err != nil {
				t.Fatal(err)
			}
			body, err := fetchCallback(context.Background(), u, tr)
			if err == nil || err.Error() != "callback_delivery_failed" || body != "" {
				t.Fatal("invalid TLS certificate accepted or exposed", body, err)
			}
			if err := <-handshake; err == nil {
				t.Fatal("HTTP was allowed past failed certificate verification")
			}
		})
	}
}
