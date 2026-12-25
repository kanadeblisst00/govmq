-- 所有应用实例共享登录尝试窗口；仅保存摘要，不保存账号、地址或密码原文。
CREATE TABLE IF NOT EXISTS admin_login_attempt (
    bucket_key VARCHAR(64) PRIMARY KEY,
    attempts INTEGER NOT NULL CHECK (attempts >= 1),
    expires_at BIGINT NOT NULL,
    reservation_token VARCHAR(32) NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_login_attempt_expiry ON admin_login_attempt (expires_at, bucket_key);
