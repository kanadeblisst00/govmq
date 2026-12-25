package govmq

import (
	"context"
	"errors"
	"testing"
)

func TestNotificationAbortedCompletionAndDeletion(t *testing.T) {
	a := integrationApp(t)
	t.Run("cancelled_completion_recovers_expired_lease", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "cancelled-callback", "8.50")
		if err := a.Store.confirmManually(context.Background(), o.ID); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		claimed := ""
		n, err := a.RunDue(ctx, 1, func(context.Context, *Order) (string, error) {
			claimed = orderTransactionSnapshot(t, a)
			cancel()
			return "success", nil
		})
		if !errors.Is(err, context.Canceled) || n != 0 || claimed == "" || orderTransactionSnapshot(t, a) != claimed {
			t.Fatal("cancelled completion changed the claimed transaction state", n, err)
		}
		if scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "2" || scalarTest(t, a, "SELECT (status='sending' AND attempts=0 AND locked_until>floor(extract(epoch from clock_timestamp()))::bigint AND lock_token<>'')::text FROM notify_job WHERE order_pk=$1", o.ID) != "true" {
			t.Fatal("cancelled completion lost its payment or recoverable lease")
		}
		n, err = a.RunDue(context.Background(), 1, func(context.Context, *Order) (string, error) {
			t.Fatal("unexpired lease delivered twice")
			return "", nil
		})
		if err != nil || n != 0 || orderTransactionSnapshot(t, a) != claimed {
			t.Fatal("unexpired lease was changed after cancellation", n, err)
		}
		// Expire the lease with the database clock; do not wait or change Go time.
		sqlTest(t, a, "UPDATE notify_job SET locked_until=floor(extract(epoch from clock_timestamp()))::bigint-1 WHERE order_pk=$1", o.ID)
		n, err = a.RunDue(context.Background(), 1, func(context.Context, *Order) (string, error) { return "success", nil })
		if err != nil || n != 1 || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", o.ID) != "1" || scalarTest(t, a, "SELECT (status='sent' AND attempts=1 AND locked_until=0 AND lock_token='' AND last_error='')::text FROM notify_job WHERE order_pk=$1", o.ID) != "true" {
			t.Fatal("cancelled completion did not recover once the lease expired", n, err)
		}
	})
	t.Run("order_deleted_while_callback_is_in_flight", func(t *testing.T) {
		resetOrders(t, a)
		o := makeOrder(t, a, "deleted-callback", "9.50")
		sqlTest(t, a, "UPDATE pay_order SET email='synthetic@example.test' WHERE id=$1", o.ID)
		if err := a.Store.confirmManually(context.Background(), o.ID); err != nil {
			t.Fatal(err)
		}
		mailCalls := 0
		a.Mail = func(context.Context, []string, string, string) (bool, error) {
			mailCalls++
			return true, nil
		}
		n, err := a.RunDue(context.Background(), 1, func(ctx context.Context, current *Order) (string, error) {
			if current.ID != o.ID || scalarTest(t, a, "SELECT status FROM notify_job WHERE order_pk=$1", o.ID) != "sending" {
				t.Fatal("callback did not hold an in-flight claim")
			}
			count, err := a.Store.deleteOrders(ctx, "id=$1", 1, o.ID)
			if err != nil || count != 1 {
				t.Fatal("deletion blocked or failed during callback", count, err)
			}
			return "success", nil
		})
		if err != nil || n != 1 || mailCalls != 0 || scalarTest(t, a, "SELECT count(*)::text FROM pay_order") != "0" || scalarTest(t, a, "SELECT count(*)::text FROM notify_job") != "0" {
			t.Fatal("callback completion revived deleted data or sent auxiliary mail", n, err, mailCalls)
		}
		n, err = a.RunDue(context.Background(), 1, func(context.Context, *Order) (string, error) {
			t.Fatal("deleted notification was delivered again")
			return "", nil
		})
		if err != nil || n != 0 {
			t.Fatal("deleted notification remained in the queue", n, err)
		}
	})
}
