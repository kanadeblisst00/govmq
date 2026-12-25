-- PostgreSQL schema for govmq (v7 fixture)
BEGIN;

CREATE TABLE pay_order (
  id BIGSERIAL PRIMARY KEY,
  pid BIGINT NOT NULL,
  close_date BIGINT NOT NULL,
  create_date BIGINT NOT NULL,
  is_auto INTEGER NOT NULL,
  notify_url VARCHAR(255) DEFAULT NULL,
  order_id VARCHAR(255) DEFAULT NULL,
  param VARCHAR(255) DEFAULT NULL,
  pay_date BIGINT NOT NULL,
  pay_id VARCHAR(255) DEFAULT NULL,
  pay_url VARCHAR(255) DEFAULT NULL,
  price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  really_price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  return_url VARCHAR(255) DEFAULT NULL,
  sign_type VARCHAR(20) NOT NULL DEFAULT 'MD5',
  state INTEGER NOT NULL,
  type INTEGER NOT NULL,
  email VARCHAR(50) DEFAULT NULL,
  send_mail INTEGER NOT NULL DEFAULT 0,
  ip BIGINT NOT NULL
);

CREATE INDEX idx_state ON pay_order (state);
CREATE INDEX idx_create_date ON pay_order (create_date);
CREATE INDEX idx_pay_id ON pay_order (pay_id);
CREATE INDEX idx_order_id ON pay_order (order_id);
CREATE INDEX idx_ip_state ON pay_order (ip, state);
CREATE INDEX idx_pay_match ON pay_order (really_price, state, type);

CREATE TABLE pay_qrcode (
  id BIGSERIAL PRIMARY KEY,
  pay_url VARCHAR(255) DEFAULT NULL,
  price NUMERIC(10,2) NOT NULL DEFAULT 0.00,
  type INTEGER NOT NULL
);

CREATE INDEX idx_type_price ON pay_qrcode (type, price);

CREATE TABLE setting (
  vkey VARCHAR(255) PRIMARY KEY,
  vvalue TEXT
);

INSERT INTO setting (vkey, vvalue) VALUES
('notifyUrl', ''),
('returnUrl', ''),
('key', ''),
('lastheart', '0'),
('lastpay', '0'),
('jkstate', '0'),
('close', '5'),
('wxpay', ''),
('zfbpay', ''),
('pid', ''),
('email', ''),
('alipay_id', ''),
('time_interval', '10'),
('pay_num', '5'),
('bd_num', '3'),
('ali_cookie', ''),
('ali_cookie_state', '0'),
('passageway', '2'),
('ali_cookie_time', '0'),
('qq_cookie_state', '0'),
('qq_cookie_time', NULL),
('qq_cookie', NULL),
('qqpay', ''),
('qq_running_time', NULL),
('ali_running_time', NULL),
('e_host', NULL),
('e_port', NULL),
('e_from_name', NULL),
('e_user_name', NULL),
('e_password', NULL),
('e_from', NULL),
('e_state', '0'),
('transfer', '1'),
('confirm', '0'),
('ali_home', NULL),
('qq_home', NULL),
('ali_frequency', '10'),
('pay_voice', '0'),
('qq_frequency', '5');

CREATE TABLE tmp_price (
  price VARCHAR(255) PRIMARY KEY,
  oid VARCHAR(255) NOT NULL
);

CREATE INDEX idx_oid ON tmp_price (oid);

COMMIT;
