package govmq

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Called under the initialization and order advisory locks in one transaction.
func (s *Store) ensureSchema(ctx context.Context, tx pgx.Tx, upgrade bool) error {
	const partial = userError("目标数据库表结构不完整，请备份并核对迁移，勿直接清空业务数据库")
	var coreCount, mcpCount int
	var versions, prices bool
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tablename=ANY($1)),
 count(*) FILTER (WHERE tablename=ANY($2)),
 count(*) FILTER(WHERE tablename='schema_version')>0,
 count(*) FILTER(WHERE tablename='tmp_price')>0
 FROM pg_catalog.pg_tables WHERE schemaname='public'`,
		[]string{"pay_order", "pay_qrcode", "setting", "admin_login_attempt", "notify_job", "payment_event"},
		[]string{"mcp_token", "mcp_audit"},
	).Scan(&coreCount, &mcpCount, &versions, &prices)
	if err != nil {
		return err
	}
	file := "database/schema.sql"
	upgradedFromLegacy := false
	if versions {
		var current int
		if err = tx.QueryRow(ctx, "SELECT coalesce(max(version),0) FROM schema_version").Scan(&current); err != nil {
			return err
		}
		if current > SchemaVersion {
			return userError("数据库版本高于当前程序，请使用匹配的版本")
		}
		if coreCount != 6 {
			return partial
		}
		switch current {
		case SchemaVersion:
			if prices || mcpCount != 2 {
				return partial
			}
			return checkCurrentSchema(ctx, tx)
		case 8:
			if prices || mcpCount != 0 {
				return partial
			}
			if err = checkV8Schema(ctx, tx); err != nil {
				return err
			}
			if err = execSQLAsset(ctx, tx, s.Assets, "database/migrate_v9.sql"); err != nil {
				return err
			}
			if err = checkCurrentSchema(ctx, tx); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO schema_version VALUES ($1,$2)", SchemaVersion, time.Now().Unix())
			return err
		case 6, 7:
			if !prices || mcpCount != 0 {
				return partial
			}
			if !upgrade {
				return userError(fmt.Sprintf("数据库版本为 %d，请备份、停止旧服务和消费者后运行 govmq init", current))
			}
			if _, err = tx.Exec(ctx, "LOCK TABLE pay_order, tmp_price, pay_qrcode, payment_event, notify_job, setting IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
			if err = checkOrderIndexes(ctx, tx); err != nil {
				return err
			}
			if err = checkUpgrade(ctx, tx); err != nil {
				return err
			}
			if current == 6 {
				if _, err = tx.Exec(ctx, `DROP INDEX IF EXISTS idx_pending_expiry;
CREATE INDEX idx_pending_expiry ON pay_order (expires_at, id) WHERE state = 0;
DROP INDEX IF EXISTS idx_order_id;
DROP INDEX IF EXISTS idx_type_price;`); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "INSERT INTO schema_version VALUES (7,$1)", time.Now().Unix()); err != nil {
					return err
				}
			}
			file = "database/migrate_v8.sql"
			upgradedFromLegacy = true
		default:
			return userError("仅支持空库安装或从版本 6/7/8 转换，请核对数据库版本")
		}
	} else if coreCount != 0 || mcpCount != 0 || prices {
		return partial
	}
	if err = execSQLAsset(ctx, tx, s.Assets, file); err != nil {
		return err
	}
	if upgradedFromLegacy {
		if _, err = tx.Exec(ctx, "INSERT INTO schema_version VALUES (8,$1)", time.Now().Unix()); err != nil {
			return err
		}
		if err = execSQLAsset(ctx, tx, s.Assets, "database/migrate_v9.sql"); err != nil {
			return err
		}
	}
	if err = checkCurrentSchema(ctx, tx); err != nil {
		return err
	}
	if err = s.initializeAdmin(ctx, tx); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO schema_version VALUES ($1,$2)", SchemaVersion, time.Now().Unix())
	return err
}

func execSQLAsset(ctx context.Context, tx pgx.Tx, assets fs.FS, file string) error {
	raw, err := fs.ReadFile(assets, file)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, string(raw)); err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			switch pe.Code {
			case "P8001":
				return userError("金额占用记录与待支付订单不一致，请核对后重试")
			case "P8002":
				return userError("订单或二维码存在缺失字段或无效金额，请人工核对后重试")
			case "P8003":
				return userError("订单状态与通知任务不一致，请人工核对后重试")
			}
		}
		return err
	}
	return nil
}

func checkV8Schema(ctx context.Context, tx pgx.Tx) error {
	if err := checkOrderIndexes(ctx, tx); err != nil {
		return err
	}
	// Check the live columns after conversion, including fields nullable in v7.
	var missing bool
	err := tx.QueryRow(ctx, `WITH required(rel, names) AS (VALUES
		('pay_order'::regclass, 'id pid close_date create_date is_auto notify_url order_id param pay_date pay_id pay_url price really_price return_url sign_type state type email send_mail supplement_ip expires_at client_ip product_name'),
		('pay_qrcode'::regclass, 'id pay_url price type'),
		('notify_job'::regclass, 'order_pk status attempts next_attempt locked_until lock_token last_error updated_at'),
		('payment_event'::regclass, 'event_key payload_hash order_id received_at'),
		('setting'::regclass, 'vkey vvalue'),
		('admin_login_attempt'::regclass, 'bucket_key attempts expires_at reservation_token')
	)
	SELECT EXISTS (
		SELECT FROM required r CROSS JOIN LATERAL unnest(string_to_array(r.names,' ')) AS col(name)
		LEFT JOIN pg_attribute a ON a.attrelid=r.rel AND a.attname=col.name AND NOT a.attisdropped
		WHERE a.attnum IS NULL OR (NOT a.attnotnull AND (r.rel,col.name) NOT IN
			(('pay_order'::regclass,'email'),('payment_event'::regclass,'order_id'),('setting'::regclass,'vvalue')))
	)`).Scan(&missing)
	if err != nil {
		return err
	}
	if missing {
		return userError("数据库缺少必要字段或非空约束，请核对迁移")
	}
	return nil
}

func checkCurrentSchema(ctx context.Context, tx pgx.Tx) error {
	if err := checkV8Schema(ctx, tx); err != nil {
		return err
	}
	var missing bool
	err := tx.QueryRow(ctx, `WITH required(rel, names) AS (VALUES
		('mcp_token'::regclass, 'id name token_hash credentials_hash scopes created_at expires_at revoked_at last_used_at'),
		('mcp_audit'::regclass, 'id token_id tool_name outcome error_code client_ip created_at')
	)
	SELECT EXISTS (
		SELECT FROM required r CROSS JOIN LATERAL unnest(string_to_array(r.names,' ')) AS col(name)
		LEFT JOIN pg_attribute a ON a.attrelid=r.rel AND a.attname=col.name AND NOT a.attisdropped
		WHERE a.attnum IS NULL OR NOT a.attnotnull
	)`).Scan(&missing)
	if err != nil {
		return err
	}
	if missing {
		return userError("数据库缺少必要字段或非空约束，请核对迁移")
	}
	var tokenIdxOK bool
	err = tx.QueryRow(ctx, `SELECT count(*)=1 FROM pg_index i
	JOIN pg_class c ON c.oid=i.indexrelid AND c.relname='uq_mcp_token_hash'
	WHERE i.indrelid='mcp_token'::regclass
	  AND i.indisvalid AND i.indisready AND i.indisunique AND i.indimmediate
	  AND pg_get_expr(i.indpred,i.indrelid) IS NULL
	  AND ARRAY(SELECT pg_get_indexdef(i.indexrelid,k,true)
	            FROM generate_series(1,i.indnkeyatts::int) k) = ARRAY['token_hash']`).Scan(&tokenIdxOK)
	if err != nil {
		return err
	}
	if !tokenIdxOK {
		return userError("MCP 令牌唯一索引缺失或异常，请检查数据库结构")
	}
	return nil
}

func checkOrderIndexes(ctx context.Context, tx pgx.Tx) error {
	var ok bool
	err := tx.QueryRow(ctx, `WITH expected(rel, name, keys, predicate) AS (VALUES
		('pay_order'::regclass, 'uq_order_id', ARRAY['order_id'], NULL::text),
		('pay_order'::regclass, 'uq_merchant_order', ARRAY['pid','pay_id'], NULL),
		('pay_order'::regclass, 'uq_pending_amount', ARRAY['type','really_price'], '(state = 0)'),
		('pay_qrcode'::regclass, 'uq_qrcode_type_price', ARRAY['type','price'], NULL)
	)
	SELECT count(*)=4 FROM expected e
	JOIN pg_index i ON i.indrelid=e.rel
	JOIN pg_class c ON c.oid=i.indexrelid AND c.relname=e.name
	WHERE i.indisvalid AND i.indisready AND i.indisunique AND i.indimmediate
	  AND pg_get_expr(i.indpred,i.indrelid) IS NOT DISTINCT FROM e.predicate
	  AND ARRAY(SELECT pg_get_indexdef(i.indexrelid,k,true)
	            FROM generate_series(1,i.indnkeyatts::int) k) = e.keys`).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return userError("订单或二维码唯一索引缺失或异常，请检查数据库结构")
	}
	return nil
}

func checkUpgrade(ctx context.Context, tx pgx.Tx) error {
	if _, err := readOrderPolicy(ctx, tx); err != nil {
		return err
	}
	cfg, err := getSettings(ctx, tx, "bd_num", "e_port", "key")
	if err != nil {
		return err
	}
	if _, err = settingInteger(cfg, "bd_num", 0, 2147483647); err != nil {
		return err
	}
	if port := textSetting(cfg, "e_port", ""); port != "" {
		if _, err = smtpPort(port); err != nil {
			return userError("请先核对邮件端口")
		}
	}
	if textSetting(cfg, "key", "") == "" {
		return userError("通讯密钥缺失，请核对原库")
	}
	rows, err := tx.Query(ctx, "SELECT DISTINCT notify_url,return_url FROM pay_order")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var notify, ret *string
		if err = rows.Scan(&notify, &ret); err != nil {
			return err
		}
		if notify == nil || ret == nil || !validURL(*notify) || !validURL(*ret) {
			return userError("现有订单含无效回调地址，请核对后再转换")
		}
	}
	return rows.Err()
}
