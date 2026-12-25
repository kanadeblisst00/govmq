package govmq

import (
	"context"
	"testing"
	"time"
)

func TestHeartbeatCutoff(t *testing.T) {
	const now = 1800000000
	for last, want := range map[string]string{"1799999940": "1", "1799999939": "0", "1800000000": "1", "bad": "0", "0": "0"} {
		state := "1"
		got := monitorState(map[string]*string{"lastheart": &last, "jkstate": &state}, now)
		if got == nil || *got != want || state != "1" {
			t.Error(last, got)
		}
	}
	if monitorState(nil, now) != nil {
		t.Fatal("missing binding changed")
	}
}
func TestHeartbeatFailureAndMissingState(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	sqlTest(t, a, "UPDATE setting SET vvalue='0' WHERE vkey='lastheart'")
	for _, missing := range []bool{false, true} {
		if missing {
			sqlTest(t, a, "DELETE FROM setting WHERE vkey='jkstate'")
		} else {
			sqlTest(t, a, "UPDATE setting SET vvalue=NULL WHERE vkey='jkstate'")
		}
		before := scalarTest(t, a, "SELECT coalesce(jsonb_object_agg(vkey,vvalue)::text,'{}') FROM setting")
		if _, err := a.settings(t.Context()); err != nil {
			t.Fatal(err)
		}
		if scalarTest(t, a, "SELECT coalesce(jsonb_object_agg(vkey,vvalue)::text,'{}') FROM setting") != before {
			t.Fatal("heartbeat cleanup inserted or replaced a missing/NULL monitor state")
		}
	}
	o := makeOrder(t, a, "heartbeat-canceled", "14.00")
	sqlTest(t, a, "UPDATE pay_order SET expires_at=$2 WHERE id=$1", o.ID, time.Now().Unix()-1)
	sqlTest(t, a, "INSERT INTO setting (vkey,vvalue) VALUES ('jkstate','1')")
	before := orderTransactionSnapshot(t, a)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.Store.cleanup(ctx); err == nil {
		t.Fatal("database cancellation was hidden")
	}
	if orderTransactionSnapshot(t, a) != before || scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='jkstate'") != "1" {
		t.Fatal("failed heartbeat read changed monitor state or orders")
	}
}
