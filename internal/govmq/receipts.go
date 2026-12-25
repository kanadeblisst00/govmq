package govmq

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"strconv"
	"time"
)

func (s *Store) acceptPayment(ctx context.Context, price, memo, eventID string) (matched, duplicate bool, err error) {
	amount, err := cents(price)
	if err != nil {
		return false, false, err
	}
	if !eventPattern.MatchString(eventID) || memo != "" && !monitorMemoPattern.MatchString(memo) {
		return false, false, userError("收款事件格式错误")
	}
	facts, _ := json.Marshal([]string{"1", money(amount), memo})
	fingerprint := sha(string(facts))
	eventKey := sha("event:1:" + eventID)
	err = s.orderTx(ctx, func(tx pgx.Tx) error {
		var oid *string
		var saved string
		err := tx.QueryRow(ctx, "SELECT payload_hash,order_id FROM payment_event WHERE event_key=$1", eventKey).Scan(&saved, &oid)
		if err == nil {
			if !equal(saved, fingerprint) {
				return userError("收款事件编号与原始数据不一致")
			}
			matched, duplicate = oid != nil, true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		now := time.Now().Unix()
		where := "really_price=$1 AND state=0 AND type=1 AND expires_at>$2"
		args := []any{money(amount), now}
		if memo != "" {
			where += " AND id=$3"
			id, _ := strconv.ParseInt(memo, 10, 64)
			args = append(args, id)
		}
		o, err := findOrder(ctx, tx, where+" FOR UPDATE", args...)
		if err != nil {
			return err
		}
		if o != nil {
			oid = &o.OrderID
		}
		if _, err = tx.Exec(ctx, "INSERT INTO payment_event(event_key,payload_hash,order_id,received_at) VALUES($1,$2,$3,$4)", eventKey, fingerprint, oid, now); err != nil {
			return err
		}
		if o == nil {
			return nil
		}
		matched = true
		return confirm(ctx, tx, o)
	})
	return
}
