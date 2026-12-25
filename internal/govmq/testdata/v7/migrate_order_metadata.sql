-- 旧组合描述无法无歧义恢复原始商品名；保留 NULL，使历史通知沿用原行为。
ALTER TABLE pay_order ADD COLUMN IF NOT EXISTS product_name VARCHAR(255) DEFAULT NULL;
