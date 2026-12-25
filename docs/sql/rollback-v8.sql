-- Run with psql -v ON_ERROR_STOP=1, after stopping all writers. Upgraded v7 databases only.
BEGIN;
SELECT pg_advisory_xact_lock(1885433441,3);
SELECT pg_advisory_xact_lock(1885433441,2);
SELECT pg_advisory_xact_lock(1885433441,1);
LOCK TABLE pay_order, pay_qrcode, payment_event, notify_job IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF (SELECT max(version) FROM schema_version) NOT IN (8, 9)
       OR NOT EXISTS (SELECT 1 FROM schema_version WHERE version=7)
       OR to_regclass('govmq_v7_archive.tmp_price') IS NULL THEN
        RAISE EXCEPTION 'rollback requires an upgraded v7 database';
    END IF;
END $$;
DROP TABLE IF EXISTS mcp_audit, mcp_token;
ALTER TABLE pay_order
    ADD COLUMN ip BIGINT NOT NULL DEFAULT 0,
    ALTER COLUMN order_id DROP NOT NULL,
    ALTER COLUMN pay_id DROP NOT NULL,
    ALTER COLUMN product_name DROP NOT NULL,
    ALTER COLUMN param DROP NOT NULL,
    ALTER COLUMN notify_url DROP NOT NULL,
    ALTER COLUMN return_url DROP NOT NULL,
    ALTER COLUMN pay_url DROP NOT NULL;
UPDATE pay_order SET ip=(client_ip::inet - inet '0.0.0.0') WHERE client_ip ~ '^[0-9.]+$';
UPDATE pay_order o SET ip=a.ip FROM govmq_v7_archive.order_ip a WHERE o.id=a.id AND o.order_id=a.order_id;
ALTER TABLE pay_order ALTER COLUMN ip DROP DEFAULT;
CREATE INDEX idx_ip_state ON pay_order(ip,state);
ALTER TABLE pay_qrcode ALTER COLUMN pay_url DROP NOT NULL;
CREATE TABLE tmp_price(price VARCHAR(255) PRIMARY KEY,oid VARCHAR(255) NOT NULL);
CREATE INDEX idx_oid ON tmp_price(oid);
INSERT INTO tmp_price(price,oid)
 SELECT (really_price*100)::bigint::text || '-' || type::text,order_id FROM pay_order WHERE state=0;
ALTER SCHEMA govmq_v7_archive RENAME TO govmq_v7_before_rollback;
DELETE FROM schema_version WHERE version IN (8, 9);
COMMIT;
