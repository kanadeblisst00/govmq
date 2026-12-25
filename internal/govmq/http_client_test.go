package govmq

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type callbackFixture struct {
	Name, Text, Encoding, Error, Location string
	Status, Count                         int
	Chunked, Truncated                    bool
	EncodedBody                           string `json:"encoded_body"`
	AcceptEncoding                        string `json:"accept_encoding"`
	Accept                                string `json:"accept"`
	UserAgent                             string `json:"user_agent"`
	BodyLength                            int    `json:"body_length"`
	BodySHA256                            string `json:"body_sha256"`
	Acknowledged                          bool
}

func callbackFixtures(t *testing.T) []callbackFixture {
	t.Helper()
	var fixtures []callbackFixture
	for _, file := range []string{"testdata/php-callback-responses.json", "testdata/php-callback-redirects.json"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var batch []callbackFixture
		if err := json.Unmarshal(raw, &batch); err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, batch...)
	}
	return fixtures
}

type callbackRequestCapture struct {
	Host, URI, Encoding, Accept, UserAgent string
	err                                    error
}

// This is the real production transport/client. Only its validated public-IP
// socket is redirected to a loopback fixture, as in the offline PHP oracle.
func callbackHTTPFixture(t *testing.T, f callbackFixture) (*url.URL, *http.Transport, <-chan callbackRequestCapture) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cert, roots := testCertificateIPs(t, []net.IP{net.ParseIP("8.8.8.8")})
	listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	t.Cleanup(func() { listener.Close() })
	body := strings.Repeat(f.Text, f.Count)
	if f.EncodedBody != "" {
		decoded, err := base64.StdEncoding.DecodeString(f.EncodedBody)
		if err != nil {
			t.Fatal(err)
		}
		body = string(decoded)
	}
	results := make(chan callbackRequestCapture, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			results <- callbackRequestCapture{err: err}
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		r, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			results <- callbackRequestCapture{err: err}
			return
		}
		r.Body.Close()
		results <- callbackRequestCapture{r.Host, r.RequestURI, r.Header.Get("Accept-Encoding"), r.Header.Get("Accept"), r.UserAgent(), nil}
		header := fmt.Sprintf("HTTP/1.1 %d Fixture\r\nConnection: close\r\n", f.Status)
		if f.Encoding != "" {
			header += "Content-Encoding: " + f.Encoding + "\r\n"
		}
		if f.Location != "" {
			header += "Location: " + f.Location + "\r\n"
		} else if f.Status == 302 {
			header += "Location: http://127.0.0.1/forbidden\r\n"
		}
		wireBody := body
		if f.Chunked {
			header += "Transfer-Encoding: chunked\r\n"
			wireBody = fmt.Sprintf("%x\r\n%s\r\n", len(body), body)
			if !f.Truncated {
				wireBody += "0\r\n\r\n"
			}
		} else {
			length := len(body)
			if f.Truncated {
				length += 9
			}
			header += fmt.Sprintf("Content-Length: %d\r\n", length)
		}
		io.WriteString(conn, header+"\r\n"+wireBody)
	}()
	u, err := url.Parse("https://8.8.8.8/notify?case=" + f.Name)
	if err != nil || !validURL(u.String()) {
		t.Fatal("invalid synthetic callback URL", err)
	}
	tr := callbackTransport("8.8.8.8", "443")
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", listener.Addr().String())
	}
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return u, tr, results
}

// Expectations come from the original SafeHttpClient::get and real cURL in a
// network-disabled PHP container, including raw compressed bytes and failures.
func TestPHPCallbackResponseBoundaries(t *testing.T) {
	for _, f := range callbackFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			u, tr, capture := callbackHTTPFixture(t, f)
			body, err := fetchCallback(context.Background(), u, tr)
			reason := ""
			if err != nil {
				reason = err.Error()
			}
			acknowledged := err == nil && trimASCII(body) == "success"
			if reason != f.Error || len(body) != f.BodyLength || sha(body) != f.BodySHA256 || acknowledged != f.Acknowledged {
				t.Errorf("response differs from PHP: error=%q want=%q length=%d want=%d acknowledged=%v want=%v", reason, f.Error, len(body), f.BodyLength, acknowledged, f.Acknowledged)
			}
			select {
			case request := <-capture:
				if request.err != nil || request.Host != "8.8.8.8" || request.URI != "/notify?case="+f.Name || request.Encoding != f.AcceptEncoding || request.Accept != f.Accept || request.UserAgent != f.UserAgent {
					t.Errorf("request differs from PHP: %+v", request)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("callback fixture did not receive a request")
			}
		})
	}
}

func TestCallbackResponseFailurePreservesNotificationRetry(t *testing.T) {
	a := integrationApp(t)
	for _, f := range callbackFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			resetOrders(t, a)
			o := makeOrder(t, a, "callback-"+f.Name, "12.50")
			if err := a.Store.confirmManually(context.Background(), o.ID); err != nil {
				t.Fatal(err)
			}
			u, tr, _ := callbackHTTPFixture(t, f)
			n, err := a.RunDue(context.Background(), 1, func(ctx context.Context, _ *Order) (string, error) {
				return fetchCallback(ctx, u, tr)
			})
			if err != nil || n != 1 {
				t.Fatal("callback failure aborted the batch", n, err)
			}
			status, state, reason := "pending", "2", f.Error
			if f.Acknowledged {
				status, state, reason = "sent", "1", ""
			} else if reason == "" {
				reason = "callback_response_rejected"
			}
			if scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID) != status || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != state || scalarTest(t, a, "SELECT last_error FROM notify_job WHERE order_pk=$1", o.ID) != reason || scalarTest(t, a, "SELECT attempts::text FROM notify_job WHERE order_pk=$1", o.ID) != "1" {
				t.Fatal("callback response changed delivery state or retry reason")
			}
			if !f.Acknowledged && scalarTest(t, a, "SELECT (next_attempt>updated_at AND locked_until=0 AND lock_token='')::text FROM notify_job WHERE order_pk=$1", o.ID) != "true" {
				t.Fatal("failed callback was not released for retry")
			}
		})
	}
}
