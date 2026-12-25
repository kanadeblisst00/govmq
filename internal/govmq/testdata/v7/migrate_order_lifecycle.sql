-- 截止时间只回填一次；后续配置变更不改变已经创建的订单。
ALTER TABLE pay_order ADD COLUMN IF NOT EXISTS expires_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE pay_order ADD COLUMN IF NOT EXISTS client_ip VARCHAR(45) NOT NULL DEFAULT '';
ALTER TABLE pay_order ALTER COLUMN email TYPE VARCHAR(254);

UPDATE pay_order SET expires_at = create_date + 60 * COALESCE((
    SELECT CASE WHEN vvalue ~ '^[0-9]{1,6}$' THEN
        CASE WHEN vvalue::BIGINT BETWEEN 1 AND 525600 THEN vvalue::BIGINT ELSE 5 END
        ELSE 5 END FROM setting WHERE vkey = 'close'
), 5) WHERE expires_at = 0;
-- 老版本只保存 IPv4 整数，已经丢失的 IPv6 地址无法恢复。
UPDATE pay_order SET client_ip = host(inet '0.0.0.0' + ip)
WHERE client_ip = '' AND ip BETWEEN 0 AND 4294967295;

CREATE INDEX IF NOT EXISTS idx_pending_expiry ON pay_order (expires_at, id) WHERE state = 0;
CREATE INDEX IF NOT EXISTS idx_pending_client ON pay_order (client_ip, create_date) WHERE state = 0;
