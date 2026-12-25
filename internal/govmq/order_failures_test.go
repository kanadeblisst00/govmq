package govmq

import (
	"context"
	"fmt"
	"strconv"
	"testing"
)

// Snapshot every transactional table, including timestamps and queued retries.
// PostgreSQL sequences intentionally are not transactional and are excluded.
func orderTransactionSnapshot(t *testing.T, a *App) string {
	t.Helper()
	return scalarTest(t, a, `SELECT jsonb_build_object(
 'orders',(SELECT COALESCE(jsonb_agg(to_jsonb(o) ORDER BY id),'[]'::jsonb) FROM pay_order o),
 'jobs',(SELECT COALESCE(jsonb_agg(to_jsonb(j) ORDER BY order_pk),'[]'::jsonb) FROM notify_job j),
 'events',(SELECT COALESCE(jsonb_agg(to_jsonb(e) ORDER BY event_key),'[]'::jsonb) FROM payment_event e))::text`)
}

func injectOrderWriteFailure(t *testing.T, a *App, table, operation, predicate string) func() {
	t.Helper()
	remove := func() { sqlTest(t, a, "DROP FUNCTION IF EXISTS audit_reject_write() CASCADE") }
	t.Cleanup(remove)
	// All identifiers and predicates below are fixed test constants.
	sqlTest(t, a, fmt.Sprintf(`CREATE FUNCTION audit_reject_write() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF %s THEN RAISE EXCEPTION 'injected order transaction failure'; END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF; RETURN NEW; END $$;
 CREATE TRIGGER audit_reject_write BEFORE %s ON %s FOR EACH ROW EXECUTE FUNCTION audit_reject_write()`, predicate, operation, table))
	return remove
}

func requireTransactionUnchanged(t *testing.T, a *App, before string, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("injected database failure was hidden")
	}
	if after := orderTransactionSnapshot(t, a); after != before {
		t.Fatalf("failed transaction partially persisted\nbefore=%s\nafter=%s", before, after)
	}
}

// The original OrderService holds the same transaction across reservation
// release, state changes, event persistence and notification enqueueing.
func TestOrderTransactionFailures(t *testing.T) {
	a := integrationApp(t)
	ctx := context.Background()
	for _, state := range []int{0, -1, 2} {
		t.Run("manual_enqueue_state_"+strconv.Itoa(state), func(t *testing.T) {
			resetOrders(t, a)
			o := makeOrder(t, a, "manual-failure", "1.00")
			sqlTest(t, a, "UPDATE pay_order SET state=$2 WHERE id=$1", o.ID, state)
			if state == 2 {
				if err := enqueue(ctx, a.Store.Pool, o.ID); err != nil {
					t.Fatal(err)
				}
				sqlTest(t, a, "UPDATE notify_job SET status='failed',attempts=8,last_error='previous failure' WHERE order_pk=$1", o.ID)
			}
			before := orderTransactionSnapshot(t, a)
			operation := "INSERT"
			if state == 2 {
				operation = "UPDATE"
			}
			remove := injectOrderWriteFailure(t, a, "notify_job", operation, "true")
			requireTransactionUnchanged(t, a, before, a.Store.confirmManually(ctx, o.ID))
			remove()
			if err := a.Store.confirmManually(ctx, o.ID); err != nil {
				t.Fatal("manual confirmation could not recover", err)
			}
			if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" || scalarTest(t, a, "SELECT status||':'||attempts::text||':'||last_error FROM notify_job WHERE order_pk=$1", o.ID) != "pending:0:" {
				t.Fatal("manual retry did not confirm and enqueue exactly once")
			}
		})
	}
	t.Run("receipt_enqueue_retry", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "receipt-failure", "2.00")
		before := orderTransactionSnapshot(t, a)
		remove := injectOrderWriteFailure(t, a, "notify_job", "INSERT", "true")
		memo := strconv.FormatInt(o.ID, 10)
		_, _, err := a.Store.acceptPayment(ctx, o.ReallyPrice, memo, "receipt-event")
		requireTransactionUnchanged(t, a, before, err)
		remove()
		matched, duplicate, err := a.Store.acceptPayment(ctx, o.ReallyPrice, memo, "receipt-event")
		if err != nil || !matched || duplicate {
			t.Fatal("failed receipt could not be retried", matched, duplicate, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" || scalarTest(t, a, "SELECT count(*)::text FROM payment_event") != "1" || scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "1" {
			t.Fatal("receipt retry lost its event, confirmation or notification")
		}
		before = orderTransactionSnapshot(t, a)
		matched, duplicate, err = a.Store.acceptPayment(ctx, o.ReallyPrice, memo, "receipt-event")
		if err != nil || !matched || !duplicate || orderTransactionSnapshot(t, a) != before {
			t.Fatal("successful receipt retry changed the saved state", matched, duplicate, err)
		}
	})
	t.Run("cleanup_expiry_failure", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "expired-failure", "3.00")
		sqlTest(t, a, "UPDATE pay_order SET expires_at=1 WHERE id=$1", o.ID)
		before := orderTransactionSnapshot(t, a)
		remove := injectOrderWriteFailure(t, a, "pay_order", "UPDATE", "NEW.state=-1")
		_, err := a.Store.cleanup(ctx)
		requireTransactionUnchanged(t, a, before, err)
		remove()
		count, err := a.Store.cleanup(ctx)
		if err != nil || count != 1 || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "-1" {
			t.Fatal("cleanup did not recover expired order", count, err)
		}
	})
	t.Run("delete_cascade_failure", func(t *testing.T) {
		resetOrders(t, a)
		makeOrder(t, a, "delete-pending", "4.00")
		paid := makeOrder(t, a, "delete-paid", "5.00")
		if err := a.Store.confirmManually(ctx, paid.ID); err != nil {
			t.Fatal(err)
		}
		before := orderTransactionSnapshot(t, a)
		remove := injectOrderWriteFailure(t, a, "pay_order", "DELETE", "OLD.pay_id='delete-paid'")
		_, err := a.Store.deleteOrders(ctx, "TRUE", 200)
		requireTransactionUnchanged(t, a, before, err)
		remove()
		count, err := a.Store.deleteOrders(ctx, "TRUE", 200)
		if err != nil || count != 2 || scalarTest(t, a, "SELECT count(*)::text FROM pay_order") != "0" || scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "0" {
			t.Fatal("deletion retry left an order, reservation or notification", count, err)
		}
	})
}
