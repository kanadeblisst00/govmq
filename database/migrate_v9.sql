-- Additive v9 migration: MCP bearer tokens and tool execution audit log.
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
