-- 由 SchemaService 在事务和 PostgreSQL advisory lock 中执行；重复执行安全。
-- 不自动合并/删除历史重复订单，唯一索引创建失败时需要人工核对账目。
CREATE UNIQUE INDEX IF NOT EXISTS uq_order_id ON pay_order (order_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_merchant_order ON pay_order (pid, pay_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_pending_amount ON pay_order (type, really_price) WHERE state = 0;
CREATE INDEX IF NOT EXISTS idx_pending_expiry ON pay_order (create_date, id) WHERE state = 0;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pay_order WHERE state=0 AND (price<0.01 OR really_price<0.01)) THEN
        RAISE EXCEPTION '存在非正金额的待支付订单，请人工核对后关闭，再执行 app:init';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='ck_order_positive_amount' AND conrelid='pay_order'::regclass) THEN
        ALTER TABLE pay_order ADD CONSTRAINT ck_order_positive_amount CHECK (price >= 0.01 AND really_price >= 0.01) NOT VALID;
    END IF;
END $$;
CREATE TABLE IF NOT EXISTS payment_event (
    event_key VARCHAR(64) PRIMARY KEY,
    payload_hash VARCHAR(64) NOT NULL,
    order_id VARCHAR(255),
    received_at BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS notify_job (
    order_pk BIGINT PRIMARY KEY REFERENCES pay_order(id) ON DELETE CASCADE,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt BIGINT NOT NULL DEFAULT 0,
    locked_until BIGINT NOT NULL DEFAULT 0,
    lock_token VARCHAR(64) NOT NULL DEFAULT '',
    last_error VARCHAR(255) NOT NULL DEFAULT '',
    updated_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_notify_due ON notify_job (next_attempt, order_pk) WHERE status IN ('pending','sending');
INSERT INTO notify_job (order_pk) SELECT id FROM pay_order WHERE state=2 ON CONFLICT (order_pk) DO NOTHING;

-- 修复升级前遗留的临时占用，仅以实际待支付订单为准。
DELETE FROM tmp_price;
INSERT INTO tmp_price (price,oid) SELECT (really_price*100)::bigint::text || '-' || type::text, order_id FROM pay_order WHERE state=0;
