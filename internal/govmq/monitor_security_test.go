package govmq

import (
	"encoding/json"

	"govmq/internal/merchant"

	"maps"
	"strconv"
	"testing"
	"time"
)

func TestMonitorV2BindsFieldsAndRoute(t *testing.T) {
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	first := map[string]string{"sign_version": "2", "sign_type": "HMAC-SHA256", "type": "1", "price": "10.01", "t": stamp, "transMemo": "123", "event_id": "receipt-123"}
	other := maps.Clone(first)
	other["t"], other["transMemo"] = stamp+"123", ""
	a, err := monitorSignature(first, "/appPush")
	if err != nil {
		t.Fatal(err)
	}
	b, err := monitorSignature(other, "/appPush")
	if err != nil || equal(merchant.SignPayload(a, "test-key", monitorMode), merchant.SignPayload(b, "test-key", monitorMode)) {
		t.Fatal("v2 did not bind timestamp and memo boundaries", err)
	}
	heart, err := monitorSignature(first, "/appHeart")
	if err != nil {
		t.Fatal(err)
	}
	state, err := monitorSignature(first, "/getState")
	if err != nil || heart == state || heart == a {
		t.Fatal("v2 did not bind the route", err)
	}
	for key, value := range map[string]string{"event_id": "", "sign_type": "MD5", "sign_version": "3", "t": "1000000000"} {
		invalid := maps.Clone(first)
		invalid[key] = value
		if _, err := monitorSignature(invalid, "/appPush"); err == nil {
			t.Fatal("accepted invalid v2 field", key)
		}
	}
}

func signedMonitor(t *testing.T, route string, m map[string]string) map[string]string {
	t.Helper()
	if m == nil {
		m = map[string]string{}
	}
	if m["t"] == "" {
		m["t"] = strconv.FormatInt(time.Now().Unix(), 10)
	}
	m["sign_type"] = "HMAC-SHA256"
	m["sign_version"] = "2"
	// Build the client payload independently from the server parser.
	parts := []string{"govmq-monitor", "2", route, m["t"]}
	if route == "/appPush" {
		parts = append(parts, m["type"], m["price"], m["transMemo"], m["event_id"])
	}
	b, err := json.Marshal(parts)
	if err != nil {
		t.Fatal(err)
	}
	m["sign"] = merchant.SignPayload(string(b), "test-key", "HMAC-SHA256")
	return m
}

func TestUnmatchedReceiptRemainsUnmatched(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	m := signedMonitor(t, "/appPush", map[string]string{"type": "1", "price": "10", "event_id": "unmatched"})
	wantCode(t, requestTest(a, "POST", "/appPush", m, nil, ""), -1)
	o := makeOrder(t, a, "later", "10.00")
	m["price"] = "10.00"
	m["t"] = strconv.FormatInt(time.Now().UnixMilli(), 10)
	wantCode(t, requestTest(a, "POST", "/appPush", signedMonitor(t, "/appPush", m), nil, ""), -1)
	if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "0" || scalarTest(t, a, "SELECT count(*)::text FROM payment_event WHERE order_id IS NULL") != "1" || scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "0" {
		t.Fatal("replay matched a later order")
	}
}
