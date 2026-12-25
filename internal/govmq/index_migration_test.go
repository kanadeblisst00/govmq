package govmq

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Compare live schema, including types, nullability, constraints and index predicates.
func schemaSnapshot(t *testing.T, a *App) string {
	t.Helper()
	return scalarTest(t, a, `SELECT jsonb_build_array(
 (SELECT jsonb_agg(jsonb_build_array(table_name,column_name,data_type,character_maximum_length,numeric_precision,numeric_scale,is_nullable) ORDER BY table_name,column_name)
 FROM information_schema.columns WHERE table_schema='public'),
 (SELECT jsonb_agg(indexdef ORDER BY indexname) FROM pg_indexes WHERE schemaname='public'),
 (SELECT jsonb_agg(pg_get_constraintdef(oid) ORDER BY conname) FROM pg_constraint WHERE connamespace='public'::regnamespace)
 )::text`)
}

func TestUpgradeFromSevenAndRollback(t *testing.T) {
	a := integrationApp(t)
	ctx := t.Context()
	if scalarTest(t, a, "SELECT count(*)::text FROM pg_namespace WHERE nspname IN ('govmq_v7_archive','govmq_v7_before_rollback')") != "0" {
		t.Fatal("test archive already exists")
	}
	t.Cleanup(func() {
		sqlTest(t, a, "DROP SCHEMA IF EXISTS govmq_v7_archive CASCADE; DROP SCHEMA IF EXISTS govmq_v7_before_rollback CASCADE")
	})
	fresh := schemaSnapshot(t, a)
	originalHash := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'")
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	sqlTest(t, a, "DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	sqlTest(t, a, read("testdata/v7/pay.sql"))
	sqlTest(t, a, "CREATE TABLE schema_version(version INTEGER PRIMARY KEY,applied_at BIGINT NOT NULL)")
	for i, name := range []string{"payment_safety", "supplement_safety", "order_lifecycle", "qrcode_uniqueness", "login_throttle", "order_metadata", "expiry_index"} {
		sqlTest(t, a, read("testdata/v7/migrate_"+name+".sql"))
		sqlTest(t, a, "INSERT INTO schema_version VALUES($1,1)", i+1)
	}
	sqlTest(t, a, `UPDATE setting SET vvalue='test-key' WHERE vkey='key';
 INSERT INTO pay_order(pid,close_date,create_date,is_auto,pay_date,order_id,pay_id,price,really_price,state,type,ip,client_ip,expires_at,pay_url,notify_url,return_url,param,product_name)
 VALUES(1000,0,1000,1,0,'10001','existing',10,10,0,1,2130706433,'127.0.0.1',4102444800,'wxp://existing','https://merchant.example/notify','https://merchant.example/return','shop_item_x','item_x');
 INSERT INTO pay_qrcode(type,price,pay_url) VALUES(1,10,'wxp://fixed');
 INSERT INTO payment_event(event_key,payload_hash,order_id,received_at) VALUES('saved','hash',NULL,123)`)
	// A v7 event with a stable ID must not pay a new order that reuses the amount.
	sqlTest(t, a, "INSERT INTO payment_event(event_key,payload_hash,order_id,received_at) VALUES($1,$2,NULL,123)",
		sha("event:1:prior-v7-event"), sha(`["1","10.00",""]`))
	if err := a.Store.Bootstrap(ctx, true); err == nil {
		t.Fatal("service automatically upgraded a v7 database")
	}
	fail := func(contains string) {
		t.Helper()
		err := a.Store.Initialize(ctx)
		if err == nil || !strings.Contains(err.Error(), contains) {
			t.Fatalf("expected %s, got %v", contains, err)
		}
		if scalarTest(t, a, "SELECT max(version)::text FROM schema_version") != "7" || scalarTest(t, a, "SELECT (to_regclass('tmp_price') IS NOT NULL)::text") != "true" {
			t.Fatal("failed conversion not rolled back")
		}
	}
	fail("金额占用")
	sqlTest(t, a, "INSERT INTO tmp_price VALUES('1000-1','10001'); UPDATE pay_order SET product_name=NULL")
	fail("缺失字段")
	sqlTest(t, a, "UPDATE pay_order SET product_name='item_x',notify_url='https://merchant.example:80abc/notify'")
	fail("回调地址")
	sqlTest(t, a, "UPDATE pay_order SET notify_url='https://merchant.example/notify'; UPDATE setting SET vvalue='invalid' WHERE vkey='pay_num'")
	fail("pay_num")
	sqlTest(t, a, "UPDATE setting SET vvalue='5' WHERE vkey='pay_num'")
	sqlTest(t, a, "UPDATE pay_qrcode SET price=0")
	fail("无效金额")
	sqlTest(t, a, "UPDATE pay_qrcode SET price=10; INSERT INTO notify_job(order_pk) VALUES(1)")
	fail("通知任务")
	sqlTest(t, a, "DELETE FROM notify_job")
	sqlTest(t, a, "INSERT INTO setting VALUES ('user','legacyadmin')")
	fail("管理员凭据不完整")
	sqlTest(t, a, "INSERT INTO setting VALUES ('pass',$1)", originalHash)
	a.Store.Config.AdminUser, a.Store.Config.AdminPassword = "", ""
	before := orderTransactionSnapshot(t, a)
	if err := a.Store.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='user'") != "legacyadmin" || scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'") != originalHash {
		t.Fatal("conversion replaced the existing administrator")
	}
	if got := schemaSnapshot(t, a); got != fresh {
		for i := range min(len(got), len(fresh)) {
			if got[i] != fresh[i] {
				t.Fatalf("schema differs at %d: %s / %s", i, got[i:min(len(got), i+100)], fresh[i:min(len(fresh), i+100)])
			}
		}
		t.Fatal("schema lengths differ")
	}
	if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'") != "test-key" || scalarTest(t, a, "SELECT count(*)::text FROM govmq_v7_archive.tmp_price") != "1" {
		t.Fatal("key or archive lost")
	}
	order, err := findOrder(ctx, a.Store.Pool, "id=1")
	if err != nil || order == nil || order.ProductName != "item_x" || order.ClientIP != "127.0.0.1" || order.ExpiresAt != 4102444800 {
		t.Fatal("migration changed order", err)
	}
	if err := a.Store.confirmManually(ctx, 1); err != nil {
		t.Fatal(err)
	}
	next := makeOrder(t, a, "after-cutover", "10.00")
	if next.ReallyPrice != "10.00" || next.PayURL != "wxp://fixed" {
		t.Fatal("amount or QR not reusable")
	}
	matched, duplicate, err := a.Store.acceptPayment(ctx, "10", "", "prior-v7-event")
	if err != nil || matched || !duplicate || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", next.ID) != "0" {
		t.Fatal("unmatched v7 receipt applied to a new order", matched, duplicate, err)
	}
	after := orderTransactionSnapshot(t, a)
	if before == after {
		t.Fatal("no transaction tested")
	}
	sqlTest(t, a, read("../../docs/sql/rollback-v8.sql"))
	if scalarTest(t, a, "SELECT oid FROM tmp_price WHERE price='1000-1'") != next.OrderID || scalarTest(t, a, "SELECT ip::text FROM pay_order WHERE id=1") != "2130706433" {
		t.Fatal("rollback rebuilt stale occupancy")
	}
	if err := a.Store.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if orderTransactionSnapshot(t, a) != after {
		t.Fatal("round trip changed orders, events or outstanding jobs")
	}
	sqlTest(t, a, "INSERT INTO schema_version VALUES(10,1)")
	if err := a.Store.Initialize(ctx); err == nil {
		t.Fatal("future schema accepted")
	}
	sqlTest(t, a, "DELETE FROM schema_version WHERE version=10; DROP INDEX uq_pending_amount")
	if err := a.Store.Initialize(ctx); err == nil {
		t.Fatal("missing unique index accepted")
	}
}

func TestUpgradeFromSixToEight(t *testing.T) {
	a := integrationApp(t)
	ctx := t.Context()
	if scalarTest(t, a, "SELECT count(*)::text FROM pg_namespace WHERE nspname IN ('govmq_v7_archive','govmq_v7_before_rollback')") != "0" {
		t.Fatal("test archive already exists")
	}
	t.Cleanup(func() {
		sqlTest(t, a, "DROP SCHEMA IF EXISTS govmq_v7_archive CASCADE; DROP SCHEMA IF EXISTS govmq_v7_before_rollback CASCADE")
	})
	fresh := schemaSnapshot(t, a)
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	sqlTest(t, a, "DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	sqlTest(t, a, read("testdata/v7/pay.sql"))
	sqlTest(t, a, "CREATE TABLE schema_version(version INTEGER PRIMARY KEY,applied_at BIGINT NOT NULL)")
	for i, name := range []string{"payment_safety", "supplement_safety", "order_lifecycle", "qrcode_uniqueness", "login_throttle", "order_metadata"} {
		sqlTest(t, a, read("testdata/v7/migrate_"+name+".sql"))
		sqlTest(t, a, "INSERT INTO schema_version VALUES($1,1)", i+1)
	}
	sqlTest(t, a, `UPDATE setting SET vvalue='test-key-v6' WHERE vkey='key';
 INSERT INTO pay_order(pid,close_date,create_date,is_auto,pay_date,order_id,pay_id,price,really_price,state,type,ip,client_ip,expires_at,pay_url,notify_url,return_url,param,product_name)
 VALUES(1000,0,1000,1,0,'10006','existing-v6',10,10,0,1,2130706433,'127.0.0.1',4102444800,'wxp://existing-v6','https://merchant.example/notify','https://merchant.example/return','shop_item_v6','item_v6');
 INSERT INTO pay_qrcode(type,price,pay_url) VALUES(1,10,'wxp://fixed-v6');`)
	if err := a.Store.Bootstrap(ctx, true); err == nil || !strings.Contains(err.Error(), "数据库版本为 6") {
		t.Fatalf("expected v6 manual upgrade prompt, got %v", err)
	}
	// Missing tmp_price must fail and roll back both v7 index update and v8 conversion.
	if err := a.Store.Initialize(ctx); err == nil || !strings.Contains(err.Error(), "金额占用") {
		t.Fatalf("expected tmp_price mismatch error, got %v", err)
	}
	if scalarTest(t, a, "SELECT max(version)::text FROM schema_version") != "6" ||
		scalarTest(t, a, "SELECT count(*)::text FROM pg_indexes WHERE schemaname='public' AND indexname='idx_order_id'") != "1" {
		t.Fatal("failed v6 upgrade was not rolled back cleanly")
	}
	sqlTest(t, a, "INSERT INTO tmp_price VALUES('1000-1','10006')")
	if err := a.Store.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if got := schemaSnapshot(t, a); got != fresh {
		for i := range min(len(got), len(fresh)) {
			if got[i] != fresh[i] {
				t.Fatalf("v6->v8 schema differs at %d: %s / %s", i, got[i:min(len(got), i+100)], fresh[i:min(len(fresh), i+100)])
			}
		}
		t.Fatal("v6->v8 schema lengths differ")
	}
	if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'") != "test-key-v6" ||
		scalarTest(t, a, "SELECT count(*)::text FROM govmq_v7_archive.tmp_price") != "1" ||
		scalarTest(t, a, "SELECT count(*)::text FROM schema_version WHERE version IN (7,8,9)") != "3" {
		t.Fatal("v6->v9 migration lost key, archive, or version markers")
	}
}

func TestUpgradeFromEightToNine(t *testing.T) {
	a := integrationApp(t)
	ctx := t.Context()
	fresh := schemaSnapshot(t, a)
	originalUser := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='user'")
	originalPass := scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'")
	sqlTest(t, a, "UPDATE setting SET vvalue='v8-key' WHERE vkey='key'")
	makeOrder(t, a, "v8-order", "12.34")
	// Simulate an existing v8 database (prior to mcp_token/mcp_audit).
	sqlTest(t, a, "DROP TABLE mcp_audit, mcp_token; DELETE FROM schema_version WHERE version=9; INSERT INTO schema_version VALUES(8,1) ON CONFLICT DO NOTHING")
	if err := a.Store.Bootstrap(ctx, true); err != nil {
		t.Fatalf("v8->v9 automatic upgrade failed: %v", err)
	}
	if scalarTest(t, a, "SELECT max(version)::text FROM schema_version") != "9" {
		t.Fatal("expected schema version 9 after upgrade")
	}
	if got := schemaSnapshot(t, a); got != fresh {
		for i := range min(len(got), len(fresh)) {
			if got[i] != fresh[i] {
				t.Fatalf("v8->v9 schema differs at %d: %s / %s", i, got[i:min(len(got), i+100)], fresh[i:min(len(fresh), i+100)])
			}
		}
		t.Fatal("v8->v9 schema lengths differ")
	}
	if scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='user'") != originalUser ||
		scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='pass'") != originalPass ||
		scalarTest(t, a, "SELECT vvalue FROM setting WHERE vkey='key'") != "v8-key" ||
		scalarTest(t, a, "SELECT count(*)::text FROM pay_order WHERE pay_id='v8-order'") != "1" {
		t.Fatal("v8->v9 upgrade altered existing data or credentials")
	}
}

func TestAmountAllocationWithExpiredBacklog(t *testing.T) {
	a := integrationApp(t)
	resetOrders(t, a)
	ctx := t.Context()
	for i := range 201 {
		makeOrder(t, a, fmt.Sprintf("old-%d", i), fmt.Sprint(i+100))
	}
	old := makeOrder(t, a, "target", "1.00")
	sqlTest(t, a, "UPDATE pay_order SET expires_at=id")
	remove := injectOrderWriteFailure(t, a, "pay_order", "UPDATE", "NEW.pay_id='target'")
	before := orderTransactionSnapshot(t, a)
	_, err := a.Store.createOrder(ctx, testOrder("blocked", "1.00", "127.0.0.1"), "wxp://default", false)
	requireTransactionUnchanged(t, a, before, err)
	remove()
	next := makeOrder(t, a, "new-target", "1.00")
	if next.ReallyPrice != "1.00" || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", old.ID) != "-1" {
		t.Fatal("backlog blocked amount")
	}
	if err := a.Store.confirmManually(ctx, old.ID); err != nil {
		t.Fatal(err)
	}
	other := makeOrder(t, a, "other", "1.00")
	if other.ReallyPrice != "0.99" || scalarTest(t, a, "SELECT state::text FROM pay_order WHERE id=$1", next.ID) != "0" {
		t.Fatal("manual confirmation released a different order")
	}
	if n, err := a.Store.cleanup(ctx); err != nil || n != 200 {
		t.Fatal("cleanup batch changed", n, err)
	}
}

func TestSchemaDetectsInvalidOrderStructure(t *testing.T) {
	a := integrationApp(t)
	for _, change := range []struct{ damage, restore string }{
		{"DROP INDEX uq_merchant_order;CREATE UNIQUE INDEX uq_merchant_order ON pay_order(id)", "DROP INDEX uq_merchant_order;CREATE UNIQUE INDEX uq_merchant_order ON pay_order(pid,pay_id)"},
		{"DROP INDEX uq_qrcode_type_price;CREATE UNIQUE INDEX uq_qrcode_type_price ON pay_qrcode(type,price) WHERE type=1", "DROP INDEX uq_qrcode_type_price;CREATE UNIQUE INDEX uq_qrcode_type_price ON pay_qrcode(type,price)"},
		{"ALTER TABLE pay_order ALTER COLUMN product_name DROP NOT NULL", "ALTER TABLE pay_order ALTER COLUMN product_name SET NOT NULL"},
		{"ALTER TABLE notify_job RENAME COLUMN lock_token TO lost", "ALTER TABLE notify_job RENAME COLUMN lost TO lock_token"},
		{"DROP INDEX uq_mcp_token_hash;CREATE INDEX uq_mcp_token_hash ON mcp_token(token_hash)", "DROP INDEX uq_mcp_token_hash;CREATE UNIQUE INDEX uq_mcp_token_hash ON mcp_token(token_hash)"},
		{"ALTER TABLE mcp_audit ALTER COLUMN tool_name DROP NOT NULL", "ALTER TABLE mcp_audit ALTER COLUMN tool_name SET NOT NULL"},
	} {
		sqlTest(t, a, change.damage)
		if err := a.Store.Bootstrap(t.Context(), true); err == nil {
			t.Errorf("accepted %s", change.damage)
		}
		sqlTest(t, a, change.restore)
		if err := a.Store.Bootstrap(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
}
