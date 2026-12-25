package govmq

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

var localTimezone = time.FixedZone("Asia/Shanghai", 8*60*60)

type Order struct {
	ID           int64
	PID          int64
	CloseDate    int64
	CreateDate   int64
	ExpiresAt    int64
	IsAuto       int
	NotifyURL    string
	OrderID      string
	Param        string
	ProductName  string
	PayDate      int64
	PayID        string
	PayURL       string
	Price        string
	ReallyPrice  string
	ReturnURL    string
	SignType     string
	State        int
	Type         int
	Email        *string
	SendMail     int
	ClientIP     string
	SupplementIP string
}

const orderColumns = `id,pid,create_date,expires_at,close_date,pay_date,is_auto,notify_url,order_id,param,product_name,pay_id,pay_url,price::text,really_price::text,return_url,sign_type,state,type,email,send_mail,client_ip,supplement_ip`

func findOrder(ctx context.Context, q queryer, where string, args ...any) (*Order, error) {
	var o Order

	err := q.QueryRow(ctx, "SELECT "+orderColumns+" FROM pay_order WHERE "+where, args...).Scan(
		&o.ID, &o.PID, &o.CreateDate, &o.ExpiresAt, &o.CloseDate, &o.PayDate, &o.IsAuto, &o.NotifyURL, &o.OrderID, &o.Param, &o.ProductName, &o.PayID, &o.PayURL, &o.Price, &o.ReallyPrice, &o.ReturnURL, &o.SignType, &o.State, &o.Type, &o.Email, &o.SendMail, &o.ClientIP, &o.SupplementIP)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

const (
	orderExpired  = -1
	orderPending  = 0
	orderNotified = 1
	orderPaid     = 2
)

func (o *Order) effectiveState(now int64) int {
	if o.State == orderPending && o.ExpiresAt <= now {
		return orderExpired
	}
	return o.State
}
func (o *Order) expired(now int64) bool { return o.effectiveState(now) == orderExpired }
func (o *Order) data(full bool) map[string]any {
	state := o.State
	if full {
		state = o.effectiveState(time.Now().Unix())
	}
	payURL := o.PayURL
	data := map[string]any{"payId": o.PayID, "orderId": o.OrderID, "payType": o.Type, "price": o.Price, "reallyPrice": o.ReallyPrice, "payUrl": payURL, "qrCode": payURL, "isAuto": o.IsAuto, "state": state, "timeOut": strconv.FormatInt(max(0, o.ExpiresAt-o.CreateDate)/60, 10), "date": o.CreateDate}
	if full {
		data["id"] = o.ID
		data["param"] = o.Param
	}
	return data
}

// Preserve the signed spelling for the initial response and allocate in cents.
type orderAmount struct {
	raw   string
	minor int64
}

func parseOrderAmount(raw string) (orderAmount, error) {
	n, err := cents(raw)
	if err != nil {
		return orderAmount{}, err
	}
	return orderAmount{raw: raw, minor: n}, nil
}

type OrderInput struct {
	PID                                                                 int64
	Price                                                               orderAmount
	PayID, Param, ProductName, NotifyURL, ReturnURL, SignType, ClientIP string
}

func (s *Store) createOrder(ctx context.Context, input OrderInput, defaultURL string, limits bool) (*Order, error) {
	base := input.Price.minor
	if base <= 0 {
		return nil, userError("订单金额无效")
	}
	o := Order{PID: input.PID, PayID: input.PayID, Price: input.Price.raw, Type: 1, Param: input.Param, ProductName: input.ProductName, NotifyURL: input.NotifyURL, ReturnURL: input.ReturnURL, SignType: input.SignType, ClientIP: input.ClientIP}

	var result *Order
	err := s.orderTx(ctx, func(tx pgx.Tx) error {
		now := time.Now().Unix()
		existing, err := findOrder(ctx, tx, "pid=$1 AND pay_id=$2 FOR UPDATE", o.PID, o.PayID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.Type != o.Type || existing.Param != o.Param || existing.NotifyURL != o.NotifyURL || existing.ReturnURL != o.ReturnURL || existing.SignType != o.SignType || existing.ProductName != o.ProductName {
				return userError("同一商户订单号的参数不能修改")
			}
			before, beforeErr := cents(existing.Price)
			if beforeErr != nil || before != base {
				return userError("同一商户订单号的金额不能修改")
			}
			if existing.expired(now) {
				return userError("订单已过期，请使用新的商户订单号")
			}
			result = existing
			return nil
		}
		if defaultURL == "" {
			return userError("请您先进入后台配置程序")
		}
		var errIP error
		o.ClientIP, errIP = canonicalIP(o.ClientIP)
		if errIP != nil {
			return errIP
		}
		policy, err := readOrderPolicy(ctx, tx)
		if err != nil {
			return err
		}
		if limits {
			var count int64
			err = tx.QueryRow(ctx, "SELECT count(*) FROM pay_order WHERE client_ip=$1 AND state=0 AND expires_at>$2", o.ClientIP, now).Scan(&count)
			if err != nil {
				return err
			}
			cap := policy.MaxPending
			if cap > 0 && count >= cap {
				return userError(fmt.Sprintf("待支付订单不能超过%d个", cap))
			}
			seconds := policy.Interval * max(1, count)
			if seconds > 0 {
				var recent bool
				err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pay_order WHERE client_ip=$1 AND state=0 AND expires_at>$2 AND create_date>=$3)", o.ClientIP, now, now-seconds).Scan(&recent)
				if err != nil {
					return err
				}
				if recent {
					return userError(fmt.Sprintf("请在%d秒后再发起支付", seconds))
				}
			}
		}
		// Two independent 9 digit random values preserve the opaque legacy ID format.
		n1, _ := strconv.ParseUint(randomHex(4), 16, 32)
		n2, _ := strconv.ParseUint(randomHex(4), 16, 32)
		o.OrderID = time.Now().In(localTimezone).Format("20060102150405") + fmt.Sprintf("%09d%09d", 100000000+n1%900000000, 100000000+n2%900000000)
		actual, err := allocateAmount(ctx, tx, base, now)
		if err != nil {
			return err
		}
		o.ReallyPrice = money(actual)
		o.PayURL = defaultURL
		o.IsAuto = 1
		var fixed string
		err = tx.QueryRow(ctx, "SELECT pay_url FROM pay_qrcode WHERE type=1 AND price=$1", o.ReallyPrice).Scan(&fixed)
		if err == nil {
			o.PayURL = fixed
			o.IsAuto = 0
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		o.CreateDate = now
		o.ExpiresAt = now + policy.Minutes*60
		o.State = orderPending
		err = tx.QueryRow(ctx, `INSERT INTO pay_order (pid,pay_id,type,price,really_price,param,product_name,notify_url,return_url,sign_type,client_ip,order_id,pay_url,is_auto,create_date,expires_at,pay_date,close_date,state)
    VALUES ($1,$2,1,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,0,0,0) RETURNING id`, o.PID, o.PayID, o.Price, o.ReallyPrice, o.Param, o.ProductName, o.NotifyURL, o.ReturnURL, o.SignType, o.ClientIP, o.OrderID, o.PayURL, o.IsAuto, now, o.ExpiresAt).Scan(&o.ID)
		if err != nil {
			return err
		}
		result = &o
		return nil
	})
	return result, err
}

// Under orderTx, release expired occupants before probing the partial unique index.
// Separate statements make the updates visible even with a large cleanup backlog.
func allocateAmount(ctx context.Context, tx pgx.Tx, base, now int64) (int64, error) {
	low := max(int64(1), base-49)
	if _, err := tx.Exec(ctx, `UPDATE pay_order SET state=-1,close_date=$3
 WHERE type=1 AND state=0 AND expires_at<=$3
 AND really_price BETWEEN $2::bigint/100::numeric AND $1::bigint/100::numeric`, base, low, now); err != nil {
		return 0, err
	}
	var amount int64
	err := tx.QueryRow(ctx, `SELECT candidate.amount
 FROM generate_series($1::bigint,$2::bigint,-1::bigint) AS candidate(amount)
 WHERE NOT EXISTS (SELECT 1 FROM pay_order WHERE type=1 AND state=0
                   AND really_price=candidate.amount/100::numeric)
 ORDER BY candidate.amount DESC LIMIT 1`, base, low).Scan(&amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, userError("可用支付金额不足，请稍后重试")
	}
	return amount, err
}

func enqueue(ctx context.Context, q queryer, id int64) error {
	_, err := q.Exec(ctx, `INSERT INTO notify_job (order_pk,updated_at) VALUES ($1,FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::BIGINT)
 ON CONFLICT (order_pk) DO UPDATE SET status='pending',attempts=0,next_attempt=0,last_error='',updated_at=EXCLUDED.updated_at WHERE notify_job.status='failed'`, id)
	return err
}
func confirm(ctx context.Context, tx pgx.Tx, o *Order) error {
	switch o.State {
	case orderNotified:
		// A completed order can predate the job queue. Never recreate its job.
		return nil
	case orderPending, orderExpired:
		if _, err := tx.Exec(ctx, "UPDATE pay_order SET state=2,pay_date=$2,close_date=$2 WHERE id=$1", o.ID, time.Now().Unix()); err != nil {
			return err
		}
	case orderPaid:
		// Retry only a missing or failed job. Never replace an active lease.
	default:
		return userError("订单状态异常，请核对收款记录")
	}
	return enqueue(ctx, tx, o.ID)
}
func (s *Store) confirmManually(ctx context.Context, id int64) error {
	return s.orderTx(ctx, func(tx pgx.Tx) error {
		o, err := findOrder(ctx, tx, "id=$1 FOR UPDATE", id)
		if err != nil {
			return err
		}
		if o == nil {
			return userError("订单不存在")
		}
		return confirm(ctx, tx, o)
	})
}
func (s *Store) cleanup(ctx context.Context) (int64, error) {
	var count int64
	err := s.orderTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE pay_order SET state=-1,close_date=$1 WHERE id IN
 (SELECT id FROM pay_order WHERE state=0 AND expires_at<=$1 ORDER BY expires_at,id LIMIT 200 FOR UPDATE)`, time.Now().Unix())
		count = tag.RowsAffected()
		return err
	})
	return count, err
}
func (s *Store) deleteOrders(ctx context.Context, where string, limit int, args ...any) (int64, error) {
	var count int64
	err := s.orderTx(ctx, func(tx pgx.Tx) error {
		sql := fmt.Sprintf(`DELETE FROM pay_order WHERE id IN (SELECT id FROM pay_order WHERE %s ORDER BY id LIMIT %d FOR UPDATE)`, where, limit)
		tag, err := tx.Exec(ctx, sql, args...)
		count = tag.RowsAffected()
		return err
	})
	return count, err
}
func (s *Store) supplement(ctx context.Context, id, email, ip string) (*Order, bool, error) {
	if id == "" || len(id) > 255 || !cleanText(id) {
		return nil, false, userError("请从支付页面提交补单")
	}
	if !cleanText(email) {
		return nil, false, userError("邮箱格式错误")
	}
	email = trimASCII(email)
	if email == "0" {
		email = ""
	}
	if email != "" && !validEmail(email) {
		return nil, false, userError("邮箱格式错误")
	}
	ip, err := canonicalIP(ip)
	if err != nil {
		return nil, false, err
	}
	var result *Order
	created := false
	err = s.orderTx(ctx, func(tx pgx.Tx) error {
		o, err := findOrder(ctx, tx, "order_id=$1 FOR UPDATE", id)
		if err != nil {
			return err
		}
		if o == nil {
			return userError("订单不存在")
		}
		now := time.Now().Unix()
		if o.State != 0 || o.expired(now) {
			return userError("仅有效期内未确认收款的订单可申请补单")
		}
		result = o
		if o.SendMail == 1 {
			return nil
		}
		if o.CreateDate > now-60 {
			return userError("请等一分钟后提交补单")
		}
		cfg, err := getSettings(ctx, tx, "bd_num")
		if err != nil {
			return err
		}
		cap, err := settingInteger(cfg, "bd_num", 0, 2147483647)
		if err != nil {
			return err
		}
		if cap > 0 {
			var count int64
			err = tx.QueryRow(ctx, "SELECT count(*) FROM pay_order WHERE supplement_ip=$1 AND state=0 AND expires_at>$2 AND send_mail=1", ip, now).Scan(&count)
			if err != nil {
				return err
			}
			if count >= cap {
				return userError("待处理补单申请已达到上限")
			}
		}
		_, err = tx.Exec(ctx, "UPDATE pay_order SET send_mail=1,email=$2,supplement_ip=$3 WHERE id=$1", o.ID, email, ip)
		created = err == nil
		return err
	})
	return result, created, err
}
