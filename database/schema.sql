-- Fresh installation. The caller owns the transaction and version stamp.
CREATE TABLE pay_order (
  id BIGSERIAL PRIMARY KEY,
  pid BIGINT NOT NULL,
  close_date BIGINT NOT NULL,
  create_date BIGINT NOT NULL,
  is_auto INTEGER NOT NULL,
  notify_url VARCHAR(255) NOT NULL,
  order_id VARCHAR(255) NOT NULL,
  param VARCHAR(255) NOT NULL,
  pay_date BIGINT NOT NULL,
  pay_id VARCHAR(255) NOT NULL,
  pay_url VARCHAR(255) NOT NULL,
  price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  really_price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  return_url VARCHAR(255) NOT NULL,
  sign_type VARCHAR(20) NOT NULL DEFAULT 'MD5',
  state INTEGER NOT NULL,
  type INTEGER NOT NULL,
  email VARCHAR(254),
  send_mail INTEGER NOT NULL DEFAULT 0,
  supplement_ip VARCHAR(45) NOT NULL DEFAULT '',
  expires_at BIGINT NOT NULL DEFAULT 0,
  client_ip VARCHAR(45) NOT NULL DEFAULT '',
  product_name VARCHAR(255) NOT NULL,
  CONSTRAINT ck_order_positive_amount CHECK (price >= 0.01 AND really_price >= 0.01)
);

CREATE INDEX idx_state ON pay_order (state);
CREATE INDEX idx_create_date ON pay_order (create_date);
CREATE INDEX idx_pay_id ON pay_order (pay_id);
CREATE INDEX idx_pay_match ON pay_order (really_price, state, type);

CREATE TABLE pay_qrcode (
  id BIGSERIAL PRIMARY KEY,
  pay_url VARCHAR(255) NOT NULL,
  price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  type INTEGER NOT NULL
);


CREATE TABLE setting (
  vkey VARCHAR(255) PRIMARY KEY,
  vvalue TEXT
);

INSERT INTO setting(vkey,vvalue) VALUES
 ('key',''),('pid',''),('wxpay',''),('email',''),
 ('lastheart','0'),('lastpay','0'),('jkstate','0'),('pay_voice','0'),
 ('close','5'),('time_interval','10'),('pay_num','5'),('bd_num','3'),
 ('e_host',NULL),('e_port',NULL),('e_from_name',NULL),('e_user_name',NULL),
 ('e_password',NULL),('e_from',NULL),('e_state','0'),('e_encryption','ssl');

CREATE TABLE schema_version (version INTEGER PRIMARY KEY,applied_at BIGINT NOT NULL);
CREATE UNIQUE INDEX uq_order_id ON pay_order (order_id);
CREATE UNIQUE INDEX uq_merchant_order ON pay_order (pid, pay_id);
CREATE UNIQUE INDEX uq_pending_amount ON pay_order (type, really_price) WHERE state = 0;
CREATE INDEX idx_pending_expiry ON pay_order(expires_at,id) WHERE state=0;
CREATE INDEX idx_pending_client ON pay_order(client_ip,create_date) WHERE state=0;
CREATE INDEX idx_supplement_ip ON pay_order(supplement_ip) WHERE send_mail=1 AND state=0;
CREATE UNIQUE INDEX uq_qrcode_type_price ON pay_qrcode(type,price);

CREATE TABLE payment_event (
    event_key VARCHAR(64) PRIMARY KEY,
    payload_hash VARCHAR(64) NOT NULL,
    order_id VARCHAR(255),
    received_at BIGINT NOT NULL
);
CREATE TABLE notify_job (
    order_pk BIGINT PRIMARY KEY REFERENCES pay_order(id) ON DELETE CASCADE,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt BIGINT NOT NULL DEFAULT 0,
    locked_until BIGINT NOT NULL DEFAULT 0,
    lock_token VARCHAR(64) NOT NULL DEFAULT '',
    last_error VARCHAR(255) NOT NULL DEFAULT '',
    updated_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX idx_notify_due ON notify_job (next_attempt, order_pk) WHERE status IN ('pending','sending');
CREATE TABLE admin_login_attempt (
    bucket_key VARCHAR(64) PRIMARY KEY,
    attempts INTEGER NOT NULL CHECK (attempts >= 1),
    expires_at BIGINT NOT NULL,
    reservation_token VARCHAR(32) NOT NULL
);
CREATE INDEX idx_login_attempt_expiry ON admin_login_attempt (expires_at, bucket_key);

CREATE TABLE mcp_token (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(120) NOT NULL,
    token_hash VARCHAR(64) NOT NULL,
    credentials_hash VARCHAR(64) NOT NULL,
    scopes TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    expires_at BIGINT NOT NULL DEFAULT 0,
    revoked_at BIGINT NOT NULL DEFAULT 0,
    last_used_at BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT ck_mcp_token_name CHECK (name <> ''),
    CONSTRAINT ck_mcp_token_timestamps CHECK (created_at > 0 AND expires_at >= 0 AND revoked_at >= 0 AND last_used_at >= 0)
);
CREATE UNIQUE INDEX uq_mcp_token_hash ON mcp_token (token_hash);
CREATE INDEX idx_mcp_token_active ON mcp_token (credentials_hash, id DESC) WHERE revoked_at = 0;

CREATE TABLE mcp_audit (
    id BIGSERIAL PRIMARY KEY,
    token_id BIGINT NOT NULL REFERENCES mcp_token(id) ON DELETE CASCADE,
    tool_name VARCHAR(64) NOT NULL,
    outcome VARCHAR(16) NOT NULL,
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    client_ip VARCHAR(45) NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL
);
CREATE INDEX idx_mcp_audit_token ON mcp_audit (token_id, id DESC);
CREATE INDEX idx_mcp_audit_created ON mcp_audit (created_at, id);
