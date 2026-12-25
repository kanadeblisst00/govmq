package govmq

import (
	"regexp"
	"govmq/internal/merchant"

	"context"
	"errors"
	"html"
	"log"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

func notifyURL(o *Order, key, base string) string {
	name := o.ProductName
	kind := "unsupported"
	if o.Type == 1 {
		kind = "wxpay"
	}
	data := map[string]string{"pid": strconv.FormatInt(o.PID, 10), "type": kind, "out_trade_no": o.PayID, "notify_url": o.NotifyURL, "return_url": o.ReturnURL, "name": name, "money": o.Price, "trade_no": o.OrderID, "trade_status": "TRADE_SUCCESS"}
	mode := merchant.Mode(o.SignType)
	values := url.Values{}
	for k, v := range data {
		values.Set(k, v)
	}
	query := strings.ReplaceAll(values.Encode(), "~", "%7E") + "&sign=" + merchant.Sign(data, key, mode) + "&sign_type=" + url.QueryEscape(mode)
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + query
}

type Sender func(context.Context, *Order) (string, error)
type Mailer func(context.Context, []string, string, string) (bool, error)

// Both errors and panics must
// leave the saved application/completed callback and the rest of the batch intact.
func (a *App) auxiliaryMail(ctx context.Context, to []string, subject, content string) (sent bool, err error) {
	defer func() {
		if recover() != nil {
			sent = false
			err = errors.New("smtp_delivery_failed")
		}
	}()
	return a.Mail(ctx, to, subject, content)
}

func (a *App) deliverNotification(ctx context.Context, order *Order, sender Sender) (body string, err error) {
	// Keep a failed delivery in the retry queue and continue the remaining batch.
	defer func() {
		if recover() != nil {
			body = ""
			err = errors.New("callback_delivery_failed")
		}
	}()
	if sender != nil {
		return sender(ctx, order)
	}
	cfg, err := readMerchant(ctx, a.Store.Pool)
	if err != nil {
		return "", err
	}
	return safeGet(ctx, notifyURL(order, cfg.Key, order.NotifyURL), nil)
}

type jobClaim struct {
	OrderPK  int64
	Token    string
	Attempts int
}

func (s *Store) claimDue(ctx context.Context) (jobClaim, error) {
	token := randomHex(16)
	var id int64
	var attempts int
	err := s.Pool.QueryRow(ctx, `WITH task_clock AS (SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::BIGINT AS now)
   UPDATE notify_job AS j SET status='sending',locked_until=(SELECT now FROM task_clock)+60,lock_token=$1,updated_at=(SELECT now FROM task_clock)
   FROM (SELECT q.order_pk FROM notify_job q JOIN pay_order o ON o.id=q.order_pk AND o.state=2
    WHERE (q.status='pending' AND q.next_attempt<=(SELECT now FROM task_clock))
       OR (q.status='sending' AND q.locked_until<=(SELECT now FROM task_clock))
    ORDER BY q.next_attempt,q.order_pk FOR UPDATE OF q SKIP LOCKED LIMIT 1) candidate WHERE j.order_pk=candidate.order_pk RETURNING j.order_pk,j.attempts`, token).Scan(&id, &attempts)

	return jobClaim{id, token, attempts}, err
}

func (s *Store) finishNotification(ctx context.Context, job jobClaim, reason string) (bool, error) {
	id, token, attempts := job.OrderPK, job.Token, job.Attempts
	attempts++
	status := "sent"
	if reason != "" {
		status = "pending"
		if attempts >= 8 {
			status = "failed"
		}
	}
	delivered := false
	// Lock order before job, matching supplement/deletion and manual confirmation.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	err = func() error {
		defer tx.Rollback(context.Background())
		var locked int64
		err := tx.QueryRow(ctx, "SELECT id FROM pay_order WHERE id=$1 AND state=2 FOR UPDATE", id).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		delay := min(3600, 30*(1<<min(attempts-1, 7)))
		tag, err := tx.Exec(ctx, `WITH task_clock AS (SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::BIGINT AS now)
    UPDATE notify_job SET status=$1,attempts=$2,next_attempt=(SELECT now FROM task_clock)+$3::bigint,locked_until=0,lock_token='',last_error=$4,updated_at=(SELECT now FROM task_clock)
    WHERE order_pk=$5 AND lock_token=$6 AND status='sending'`, status, attempts, delay, reason, id, token)
		if err != nil {
			return err
		}
		delivered = tag.RowsAffected() > 0 && reason == ""
		if delivered {
			if _, err = tx.Exec(ctx, "UPDATE pay_order SET state=1 WHERE id=$1 AND state=2", id); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		return false, err
	}
	return delivered, nil
}

var regexpCallback = regexp.MustCompile(`^callback_[a-z0-9_]+$`)

func callbackFailure(body string, err error) string {
	reason := ""
	if err != nil {
		reason = "callback_delivery_failed"
		if regexpCallback.MatchString(err.Error()) {
			reason = err.Error()
		}
	} else if trimASCII(body) != "success" {
		reason = "callback_response_rejected"
	}
	return reason
}

func (a *App) RunDue(ctx context.Context, limit int, sender Sender) (int, error) {
	processed := 0
	for range max(1, min(limit, 100)) {
		job, err := a.Store.claimDue(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return processed, err
		}
		o, err := findOrder(ctx, a.Store.Pool, "id=$1 AND state=2", job.OrderPK)
		if err != nil {
			return processed, err
		}
		if o == nil {
			continue
		}
		reason := callbackFailure(a.deliverNotification(ctx, o, sender))
		delivered, err := a.Store.finishNotification(ctx, job, reason)
		if err != nil {
			return processed, err
		}
		if delivered && o.Email != nil && *o.Email != "" && *o.Email != "0" {
			// Auxiliary email failures, including configuration reads, cannot abort the batch.
			sent, mailErr := a.auxiliaryMail(ctx, []string{*o.Email}, "补单成功通知", "你的补单已确认，商户订单号："+html.EscapeString(o.PayID))
			if mailErr != nil || !sent {
				log.Printf("[govmq] supplement email failed order_pk=%d", job.OrderPK)
			}
		}
		if reason != "" {
			log.Printf("[govmq] notification failed order_pk=%d attempt=%d reason=%s", job.OrderPK, job.Attempts+1, reason)
		}
		processed++
	}
	return processed, nil
}
