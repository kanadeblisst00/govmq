package govmq

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// $1 is a single cutoff shared by the count, page, statistics or cleanup query.
const expiredCondition = "(state=-1 OR (state=0 AND expires_at<=$1))"

type orderRow struct {
	NotifyStatus string  `json:"notify_status,omitempty"`
	ID           string  `json:"id"`
	OrderID      string  `json:"order_id"`
	PayID        string  `json:"pay_id"`
	Price        string  `json:"price"`
	ReallyPrice  string  `json:"really_price"`
	Created      int64   `json:"create_date"`
	State        int     `json:"state"`
	Email        *string `json:"email"`
	SendMail     int     `json:"send_mail"`
	Param        string  `json:"param"`
	Paid         int64   `json:"pay_date"`
	Closed       int64   `json:"close_date"`
}
type qrRow struct {
	ID     string `json:"id"`
	PayURL string `json:"pay_url"`
	Price  string `json:"price"`
	Type   int    `json:"type"`
}

func (a *App) list(ctx context.Context, m map[string]string, orders bool) (any, error) {
	page, size := int64(1), int64(10)
	for _, f := range []struct {
		name string
		max  int64
		dest *int64
	}{{"page", 2147483647, &page}, {"limit", 100, &size}} {
		if v, ok := m[f.name]; ok {
			n, err := boundedInt(v, 1, f.max)
			if err != nil {
				return nil, userError(fmt.Sprintf("%s 必须为 1 至 %d 的整数", f.name, f.max))
			}
			*f.dest = n
		}
	}
	table := "pay_qrcode"
	where := "type=1"
	sort := "price asc"
	args := []any{}
	if orders {
		table = `(SELECT id,order_id,pay_id,price,really_price,create_date,email,send_mail,param,pay_date,close_date,
			CASE WHEN ` + expiredCondition + ` THEN -1 ELSE state END AS state FROM pay_order)`
		args = append(args, time.Now().Unix())
		where = "TRUE"
		sort = "o.id desc"
		state := m["state"]
		if state != "" && state != "-1" && state != "0" && state != "1" && state != "2" {
			return nil, userError("订单状态格式错误")
		}
		if state != "" {
			n, _ := strconv.Atoi(state)
			args = append(args, n)
			where = "state=$2"
		}
		keyword := m["orderId"]
		if len([]rune(keyword)) > 255 || !cleanText(keyword) {
			return nil, userError("搜索内容最多 255 个字符且不能包含控制字符")
		}
		keyword = trimASCII(keyword)
		if keyword != "" {
			idx := len(args) + 1
			args = append(args, keyword)
			where += fmt.Sprintf(" AND (order_id=$%d OR pay_id=$%d OR strpos(param,$%d)>0)", idx, idx, idx)
		}
	} else {
		kind, ok := m["type"]
		if ok && kind != "1" {
			return nil, userError("当前仅支持微信二维码")
		}
		direction := "asc"
		if v, ok := m["sort"]; ok {
			direction = strings.ToLower(v)
		}
		if direction != "asc" && direction != "desc" {
			return nil, userError("排序必须为 asc 或 desc")
		}
		sort = "o.price " + direction
	}
	var count int64
	if err := a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" o WHERE "+where, args...).Scan(&count); err != nil {
		return nil, err
	}
	columns := "id::text,pay_url,price::text,type"
	if orders {
		columns = "id::text,order_id,pay_id,price::text,really_price::text,create_date,state,email,send_mail,param,pay_date,close_date," +
			"CASE WHEN state=2 THEN COALESCE((SELECT status FROM notify_job WHERE order_pk=o.id),'') ELSE '' END"
	}
	limitIdx := len(args) + 1
	args = append(args, size, (page-1)*size)
	rows, err := a.Store.Pool.Query(ctx, fmt.Sprintf("SELECT %s FROM %s o WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d", columns, table, where, sort, limitIdx, limitIdx+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []any{}
	for rows.Next() {
		if orders {
			var row orderRow
			if err := rows.Scan(&row.ID, &row.OrderID, &row.PayID, &row.Price, &row.ReallyPrice, &row.Created, &row.State, &row.Email, &row.SendMail, &row.Param, &row.Paid, &row.Closed, &row.NotifyStatus); err != nil {
				return nil, err
			}
			result = append(result, row)
		} else {
			var row qrRow
			if err := rows.Scan(&row.ID, &row.PayURL, &row.Price, &row.Type); err != nil {
				return nil, err
			}
			result = append(result, row)
		}
	}
	return map[string]any{"code": 0, "msg": "获取成功", "data": result, "count": count}, rows.Err()
}
