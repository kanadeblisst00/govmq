-- 不自动选择或删除历史重复收款码；冲突时回滚迁移，管理员核对后重试。
CREATE UNIQUE INDEX IF NOT EXISTS uq_qrcode_type_price ON pay_qrcode (type, price);
