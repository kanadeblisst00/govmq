package govmq

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestCallbackTransportUsesAddressFallback(t *testing.T) {
	server := httptest.NewServer(nil)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	tr := callbackTransport("::1", port, "127.0.0.1")
	defer tr.CloseIdleConnections()
	conn, err := tr.DialContext(context.Background(), "tcp", "merchant.example:443")
	if err != nil {
		t.Fatal("production transport did not try the second pinned IP", err)
	}
	defer conn.Close()
	if conn.RemoteAddr().String() != server.Listener.Addr().String() {
		t.Fatal("dialed an unvalidated hostname", conn.RemoteAddr())
	}
}

func TestCallbackDialFallsBackToValidatedAddresses(t *testing.T) {
	want := []string{"[2606:4700:4700::1111]:443", "8.8.8.8:443"}
	var calls []string
	client, server := net.Pipe()
	defer server.Close()
	conn, err := dialCallback(context.Background(), []string{"2606:4700:4700::1111", "8.8.8.8", "1.1.1.1"}, "443", func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			t.Fatal(network)
		}
		calls = append(calls, address)
		if len(calls) == 1 {
			return nil, errors.New("IPv6 unavailable")
		}
		return client, nil
	})
	if err != nil || conn != client || !reflect.DeepEqual(calls, want) {
		t.Fatalf("fallback conn=%v err=%v calls=%v", conn, err, calls)
	}
	conn.Close()
}

func TestCallbackDialRespectsCancellationAndFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := dialCallback(ctx, []string{"8.8.8.8", "1.1.1.1"}, "443", func(context.Context, string, string) (net.Conn, error) {
		calls++
		cancel()
		return nil, errors.New("first address failed")
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("canceled callback tried another address", calls, err)
	}
	last := errors.New("last address failed")
	calls = 0
	_, err = dialCallback(context.Background(), []string{"8.8.8.8", "1.1.1.1"}, "443", func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, last
	})
	if !errors.Is(err, last) || calls != 2 {
		t.Fatal(calls, err)
	}
}

func TestCallbackRejectsUnsafeAlternativeBeforeDial(t *testing.T) {
	_, err := safeGet(context.Background(), "https://merchant.example/notify", func(context.Context, string) ([]string, error) {
		return []string{"8.8.8.8", "127.0.0.1"}, nil
	})
	if err == nil || err.Error() != "callback_address_rejected" {
		t.Fatal("unsafe DNS alternative was not rejected before any connection", err)
	}
}

func TestCallbackDeadlineIncludesDNS(t *testing.T) {
	_, err := safeGet(context.Background(), "https://merchant.example/notify", func(ctx context.Context, _ string) ([]string, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 10*time.Second {
			t.Error("resolver has no delivery deadline")
		}
		return nil, context.DeadlineExceeded
	})
	if err == nil || err.Error() != "callback_dns_failed" {
		t.Fatal(err)
	}
}
