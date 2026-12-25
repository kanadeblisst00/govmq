-- v1 与 v3 使用同名索引，IF NOT EXISTS 不会替换旧列定义。
-- 由 Bootstrap 的迁移事务和 advisory lock 保护；不改动订单或唯一约束。
DROP INDEX IF EXISTS idx_pending_expiry;
CREATE INDEX idx_pending_expiry ON pay_order (expires_at, id) WHERE state = 0;
DROP INDEX IF EXISTS idx_order_id;
DROP INDEX IF EXISTS idx_type_price;
