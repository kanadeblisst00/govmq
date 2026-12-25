package govmq

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNotificationRequiresPaidOrder(t *testing.T) {
	a := integrationApp(t)
	ctx := t.Context()
	resetOrders(t, a)
	notified := makeOrder(t, a, "already-sent", "9.00")
	sqlTest(t, a, "UPDATE pay_order SET state=1 WHERE id=$1", notified.ID)
	// Completed orders from before the queue was introduced need no job.
	if err := a.Store.confirmManually(ctx, notified.ID); err != nil {
		t.Fatal(err)
	}
	if scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "0" {
		t.Error("manual confirmation requeued a completed order")
	}
	for name, state := range map[string]int{"expired": -1, "pending": 0, "notified": 1} {
		o := makeOrder(t, a, "stale-"+name, "8.00")
		sqlTest(t, a, "UPDATE pay_order SET state=$1 WHERE id=$2", state, o.ID)
		sqlTest(t, a, "INSERT INTO notify_job(order_pk) VALUES($1)", o.ID)
	}
	paid := makeOrder(t, a, "confirmed", "7.00")
	if err := a.Store.confirmManually(ctx, paid.ID); err != nil {
		t.Fatal(err)
	}
	n, err := a.RunDue(ctx, 10, func(_ context.Context, o *Order) (string, error) {
		if o.ID != paid.ID {
			t.Errorf("dispatched order with state %d", o.State)
		}
		return "success", nil
	})
	if err != nil || n != 1 || scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", paid.ID) != "sent" {
		t.Fatal("expected only the paid order", n, err)
	}
}

func TestChangedOrderInvalidatesClaim(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	ctx := t.Context()
	o := makeOrder(t, a, "changed", "2.00")
	if err := a.Store.confirmManually(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	job, err := a.Store.claimDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sqlTest(t, a, "UPDATE pay_order SET state=1 WHERE id=$1", o.ID)
	if sent, err := a.Store.finishNotification(ctx, job, ""); err != nil || sent {
		t.Fatal("completed an obsolete claim", sent, err)
	}
}

func TestCheckOrderRequiresValidPayment(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	o := makeOrder(t, a, "payment-check", "1.00")
	check := func() {
		t.Helper()
		wantCode(t, requestTest(a, "GET", "/checkOrder", map[string]string{"orderId": o.OrderID}, nil, ""), -1)
	}
	sqlTest(t, a, "UPDATE pay_order SET state=3")
	check()
	sqlTest(t, a, "UPDATE pay_order SET state=2")
	sqlTest(t, a, "UPDATE setting SET vvalue=NULL WHERE vkey='key'")
	check()
	if _, err := a.deliverNotification(t.Context(), o, nil); err == nil || !strings.Contains(err.Error(), "通讯密钥") {
		t.Fatal("notification did not stop on missing key", err)
	}
}

func TestAdminExpiryBeforeCleanup(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	ctx := t.Context()
	cookie, sess := sessionBoundaryLogin(t, a)
	overdue := makeOrder(t, a, "expiry-today", "1.00")
	active := makeOrder(t, a, "expiry-active", "2.00")
	old := makeOrder(t, a, "expiry-old", "3.00")
	paid := makeOrder(t, a, "expiry-paid", "4.00")
	if err := a.Store.confirmManually(ctx, paid.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	sqlTest(t, a, "UPDATE pay_order SET expires_at=$1 WHERE id<>$2", now, active.ID)
	sqlTest(t, a, "UPDATE pay_order SET create_date=$1 WHERE id IN ($2,$3)", now-8*86400, old.ID, paid.ID)
	for state, want := range map[string]int{"": 4, "-1": 2, "0": 1, "2": 1} {
		result, err := a.list(ctx, map[string]string{"state": state, "orderId": "商品"}, true)
		if err != nil {
			t.Fatal(err)
		}
		page := result.(map[string]any)
		rows := page["data"].([]any)
		if page["count"] != int64(want) || len(rows) != want {
			t.Errorf("state %q: count %v, rows %d, want %d", state, page["count"], len(rows), want)
		}
		for _, entry := range rows {
			row := entry.(orderRow)
			if row.OrderID == paid.OrderID && row.NotifyStatus != "pending" {
				t.Error("paid order not shown as awaiting notification")
			}
			if row.OrderID == overdue.OrderID && row.State != orderExpired {
				t.Error("pending order past its deadline")
			}
		}
	}
	stats, err := a.stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.(map[string]any)["data"].(map[string]any)["todayCloseOrder"] != int64(1) {
		t.Error("overdue order missing from daily count")
	}
	for _, action := range []string{"delLastOrder", "delGqOrder"} {
		wantCode(t, requestTest(a, "POST", "/admin/index/"+action, nil, cookie, sess.CSRF), 1)
		if action == "delLastOrder" && scalarTest(t, a, "SELECT count(*)::text FROM pay_order WHERE id=$1", old.ID) != "0" {
			t.Error("old expired order not deleted")
		}
	}
	if scalarTest(t, a, "SELECT string_agg(pay_id,',' ORDER BY id) FROM pay_order") != "expiry-active,expiry-paid" {
		t.Error("cleanup did not preserve exactly the live and awaiting notification orders")
	}
}
