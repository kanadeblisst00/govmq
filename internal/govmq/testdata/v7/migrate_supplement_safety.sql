-- 记录实际提交者的地址，不复用商户服务器下单时的 IP。
ALTER TABLE pay_order ADD COLUMN IF NOT EXISTS supplement_ip VARCHAR(45) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_supplement_ip ON pay_order (supplement_ip) WHERE send_mail=1 AND state=0;
