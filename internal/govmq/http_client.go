package govmq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func publicIP(s string) bool {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Is4In6() {
		return false
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	if a.Is4() {
		for _, n := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4"} {
			if netip.MustParsePrefix(n).Contains(a) {
				return false
			}
		}
		return true
	}
	return netip.MustParsePrefix("2000::/3").Contains(a) && !netip.MustParsePrefix("2001::/23").Contains(a) && !netip.MustParsePrefix("2001:db8::/32").Contains(a) && !netip.MustParsePrefix("2002::/16").Contains(a)
}
func validURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "\\#") {
		return false
	}
	for _, r := range raw {
		if r <= 32 || r >= 127 {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || strings.HasSuffix(u.Host, ":") || len(u.Port()) > 5 {
		return false
	}
	if _, err = url.QueryUnescape(u.RawQuery); err != nil {
		return false
	}
	if u.User != nil || u.Host == "" || u.Fragment != "" || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return publicIP(host)
	}
	if len(host) > 253 || !hostPattern.MatchString(host) {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	last := host[strings.LastIndex(host, ".")+1:]
	return len(last) <= 63 && !strings.HasSuffix(last, "-") && last != "local" && last != "internal" && last != "localhost"
}

type resolver func(context.Context, string) ([]string, error)

func safeGet(ctx context.Context, raw string, resolve resolver) (string, error) {
	// DNS, address fallback and response reads must share the delivery budget.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !validURL(raw) {
		return "", errors.New("callback_url_rejected")
	}
	u, _ := url.Parse(raw)
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	} else {
		n, _ := strconv.ParseUint(port, 10, 16)
		port = strconv.FormatUint(n, 10)
	}
	addresses := []string{host}
	if net.ParseIP(host) == nil {
		if resolve == nil {
			resolve = net.DefaultResolver.LookupHost
		}
		var err error
		addresses, err = resolve(ctx, host)
		if err != nil || len(addresses) == 0 {
			return "", errors.New("callback_dns_failed")
		}
	}
	for _, a := range addresses {
		if !publicIP(a) {
			return "", errors.New("callback_address_rejected")
		}
	}
	return fetchCallback(ctx, u, callbackTransport(addresses[0], port, addresses[1:]...))
}

// Pin the validated address but retain the URL hostname for Host and TLS checks.
func callbackTransport(address, port string, alternatives ...string) *http.Transport {
	addresses := append([]string{address}, alternatives...)
	return &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialCallback(ctx, addresses, port, (&net.Dialer{Timeout: 3 * time.Second}).DialContext)
	}, TLSHandshakeTimeout: 3 * time.Second, DisableKeepAlives: true, DisableCompression: true}
}

// Try only the already validated literal addresses. Never resolve the hostname
// again; all attempts share safeGet's total deadline and TLS hostname.
func dialCallback(ctx context.Context, addresses []string, port string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	var lastErr error
	for _, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := dial(ctx, "tcp", net.JoinHostPort(address, port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// cURL removes literal dot segments when sending, but keeps encoded dots,
// repeated slashes and query bytes. Work on a copy: the stored URL and the
// callback fields used to calculate the signature must retain their raw text.
func callbackRequestURL(u *url.URL) (*url.URL, string) {
	requestURL := *u
	path := callbackPath(u.EscapedPath())
	requestURL.Path, _ = url.PathUnescape(path)
	requestURL.RawPath = path
	host := strings.TrimSuffix(u.Host, ":")
	if port := u.Port(); port != "" {
		n, _ := strconv.Atoi(port)
		host = strings.TrimSuffix(u.Host, ":"+port)
		if !(u.Scheme == "http" && n == 80 || u.Scheme == "https" && n == 443) {
			host += ":" + strconv.Itoa(n)
		}
	}
	return &requestURL, host
}

// RFC 3986 section 5.2.4. path.Clean would also collapse repeated slashes,
// which changes cURL's request target and may select a different merchant route.
func callbackPath(input string) string {
	output := ""
	for input != "" {
		switch {
		case strings.HasPrefix(input, "../"):
			input = input[3:]
		case strings.HasPrefix(input, "./"):
			input = input[2:]
		case strings.HasPrefix(input, "/./"):
			input = input[2:]
		case input == "/.":
			input = "/"
		case strings.HasPrefix(input, "/../") || input == "/..":
			input = "/" + strings.TrimPrefix(input[3:], "/")
			if slash := strings.LastIndexByte(output, '/'); slash >= 0 {
				output = output[:slash]
			} else {
				output = ""
			}
		case input == "." || input == "..":
			input = ""
		default:
			end := len(input)
			start := 0
			if input[0] == '/' {
				start = 1
			}
			if slash := strings.IndexByte(input[start:], '/'); slash >= 0 {
				end = start + slash
			}
			output += input[:end]
			input = input[end:]
		}
	}
	return output
}

func fetchCallback(ctx context.Context, u *url.URL, tr *http.Transport) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://placeholder.invalid", nil)
	if err != nil {
		return "", errors.New("callback_url_rejected")
	}
	req.URL, req.Host = callbackRequestURL(u)
	defer tr.CloseIdleConnections()
	// The former cURL client sent Accept: */* without User-Agent or compression
	// negotiation. Compare and limit the raw response, never decoded gzip data.
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "")
	// RoundTrip never parses Location or follows a redirect. http.Client.Do
	// can fail on malformed Location before CheckRedirect or reading the body,
	// which changes PHP's transport-error-before-status validation order.
	res, err := tr.RoundTrip(req)
	if err != nil {
		return "", errors.New("callback_delivery_failed")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	// PHP's write callback enforces this bound before HTTP status validation.
	if len(b) > 65536 {
		return "", errors.New("callback_transport_23")
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "", errors.New("callback_transport_18")
	}
	if err != nil {
		return "", errors.New("callback_delivery_failed")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("callback_http_%d", res.StatusCode)
	}
	return string(b), nil
}
