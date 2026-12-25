package govmq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	maxActiveMCPTokens  = 20
	maxMCPTokenLifetime = 365 * 86400
	mcpAuthFailLimit    = 30
	mcpAuthFailWindow   = 300
)

var (
	mcpTokenFormatPattern = regexp.MustCompile(`^mcp_[a-f0-9]{64}$`)
	errMCPUnauthorized    = errors.New("mcp_unauthorized")
)

type mcpScopeGroup struct {
	Resource string   `json:"resource"`
	Label    string   `json:"label"`
	Actions  []string `json:"actions"`
}

var mcpScopeCatalog = []mcpScopeGroup{
	{Resource: "stats", Label: "数据总览与健康", Actions: []string{"read"}},
	{Resource: "orders", Label: "交易订单", Actions: []string{"read", "write", "delete"}},
	{Resource: "qrcodes", Label: "微信二维码", Actions: []string{"read", "write", "delete"}},
	{Resource: "settings", Label: "系统与商户设置", Actions: []string{"read", "write"}},
	{Resource: "email", Label: "邮箱 SMTP", Actions: []string{"read", "write"}},
	{Resource: "monitor", Label: "监控端与收款事件", Actions: []string{"read", "write"}},
	{Resource: "notifications", Label: "通知队列与维护", Actions: []string{"read", "write"}},
}

var validMCPScopes = func() map[string]bool {
	out := map[string]bool{
		"*:read":   true,
		"*:write":  true,
		"*:delete": true,
	}
	for _, group := range mcpScopeCatalog {
		for _, action := range group.Actions {
			out[group.Resource+":"+action] = true
		}
	}
	return out
}()

type mcpIdentity struct {
	TokenID   int64
	Name      string
	Scopes    []string
	ExpiresAt int64
}

func (p *mcpIdentity) allows(resource, action string) bool {
	if p == nil {
		return false
	}
	want := resource + ":" + action
	wildcard := "*:" + action
	for _, scope := range p.Scopes {
		if scope == want || scope == wildcard {
			return true
		}
	}
	return false
}

func (p *mcpIdentity) allowsAll(required ...string) bool {
	for _, item := range required {
		resource, action, ok := strings.Cut(item, ":")
		if !ok || !p.allows(resource, action) {
			return false
		}
	}
	return true
}

type mcpTokenView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
	CreatedAt  int64    `json:"created_at"`
	ExpiresAt  int64    `json:"expires_at"`
	RevokedAt  int64    `json:"revoked_at"`
	LastUsedAt int64    `json:"last_used_at"`
	Active     bool     `json:"active"`
	Status     string   `json:"status"`
}

type mcpCreatedToken struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Token     string   `json:"token"`
	Scopes    []string `json:"scopes"`
	CreatedAt int64    `json:"created_at"`
	ExpiresAt int64    `json:"expires_at"`
	Endpoint  string   `json:"endpoint"`
}

type mcpAuditView struct {
	ID        string `json:"id"`
	TokenID   string `json:"token_id"`
	TokenName string `json:"token_name"`
	ToolName  string `json:"tool_name"`
	Outcome   string `json:"outcome"`
	ErrorCode string `json:"error_code"`
	ClientIP  string `json:"client_ip"`
	CreatedAt int64  `json:"created_at"`
}

func credentialsHash(user, passHash string) string {
	return sha(user + "\x00" + passHash)
}

func parseMCPScopes(raw string) ([]string, error) {
	raw = trimASCII(raw)
	if raw == "" {
		return nil, userError("请至少选择一项 MCP 权限范围")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 64 {
		return nil, userError("MCP 权限数量过多")
	}
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		scope := trimASCII(part)
		if !validMCPScopes[scope] {
			return nil, userError("存在无效的 MCP 权限范围：" + scope)
		}
		seen[scope] = true
	}
	scopes := make([]string, 0, len(seen))
	for scope := range seen {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	return scopes, nil
}

func parseMCPTokenName(raw string) (string, error) {
	name := trimASCII(raw)
	if name == "" || utf8.RuneCountInString(name) > 120 || !cleanText(name) {
		return "", userError("MCP 令牌名称必须为 1 至 120 个不含控制字符的有效文本")
	}
	return name, nil
}

func parseMCPExpiresIn(raw string) (int64, error) {
	raw = trimASCII(raw)
	if raw == "" {
		return 30 * 86400, nil
	}
	seconds, err := boundedInt(raw, 0, maxMCPTokenLifetime)
	if err != nil || (seconds > 0 && seconds < 60) {
		return 0, userError("MCP 令牌有效期必须为 0（永久）或 60 秒至 365 天")
	}
	return seconds, nil
}

func extractBearerToken(r *http.Request) (string, bool) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return "", false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(headers[0], prefix) {
		return "", false
	}
	token := headers[0][len(prefix):]
	if !mcpTokenFormatPattern.MatchString(token) {
		return "", false
	}
	return token, true
}

func (s *Store) currentCredentialsHash(ctx context.Context, q queryer) (string, error) {
	cfg, err := getSettings(ctx, q, "user", "pass")
	if err != nil {
		return "", err
	}
	user := textSetting(cfg, "user", "")
	pass := textSetting(cfg, "pass", "")
	if user == "" || pass == "" {
		return "", errMCPUnauthorized
	}
	return credentialsHash(user, pass), nil
}

func (s *Store) createMCPToken(ctx context.Context, sess *session, name string, scopes []string, expiresIn int64) (mcpCreatedToken, error) {
	name, err := parseMCPTokenName(name)
	if err != nil {
		return mcpCreatedToken{}, err
	}
	if len(scopes) == 0 {
		return mcpCreatedToken{}, userError("请至少选择一项 MCP 权限范围")
	}
	rawScopes, err := json.Marshal(scopes)
	if err != nil {
		return mcpCreatedToken{}, err
	}
	token := "mcp_" + randomHex(32)
	tokenHash := sha(token)
	var created mcpCreatedToken
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var storedUser, storedPass string
		if err := tx.QueryRow(ctx, `SELECT u.vvalue,p.vvalue FROM setting u CROSS JOIN setting p
			WHERE u.vkey='user' AND p.vkey='pass' FOR UPDATE`).Scan(&storedUser, &storedPass); err != nil {
			return err
		}
		if sess != nil && !sess.matches(storedUser, storedPass) {
			return userError("管理员凭据已变更，请重新登录")
		}
		credHash := credentialsHash(storedUser, storedPass)
		var now int64
		if err := tx.QueryRow(ctx, "SELECT floor(extract(epoch from clock_timestamp()))::bigint").Scan(&now); err != nil {
			return err
		}
		var activeCount int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_token
			WHERE credentials_hash=$1 AND revoked_at=0 AND (expires_at=0 OR expires_at>$2)`,
			credHash, now).Scan(&activeCount); err != nil {
			return err
		}
		if activeCount >= maxActiveMCPTokens {
			return userError(fmt.Sprintf("有效 MCP 令牌最多 %d 个，请先撤销不再使用的令牌", maxActiveMCPTokens))
		}
		var expiresAt int64
		if expiresIn > 0 {
			expiresAt = now + expiresIn
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO mcp_token(name,token_hash,credentials_hash,scopes,created_at,expires_at)
			VALUES($1,$2,$3,$4,$5,$6) RETURNING id`,
			name, tokenHash, credHash, string(rawScopes), now, expiresAt).Scan(&id); err != nil {
			return err
		}
		created = mcpCreatedToken{
			ID:        strconv.FormatInt(id, 10),
			Name:      name,
			Token:     token,
			Scopes:    scopes,
			CreatedAt: now,
			ExpiresAt: expiresAt,
			Endpoint:  "/mcp",
		}
		return nil
	})
	return created, err
}

func (s *Store) listMCPTokens(ctx context.Context, page, limit int64) ([]mcpTokenView, int64, int64, error) {
	credHash, err := s.currentCredentialsHash(ctx, s.Pool)
	if err != nil && !errors.Is(err, errMCPUnauthorized) {
		return nil, 0, 0, err
	}
	var now int64
	if err := s.Pool.QueryRow(ctx, "SELECT floor(extract(epoch from clock_timestamp()))::bigint").Scan(&now); err != nil {
		return nil, 0, 0, err
	}
	const active = `(credentials_hash=$1 AND revoked_at=0 AND (expires_at=0 OR expires_at>$2))`
	var total, activeCount int64
	if err := s.Pool.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE "+active+") FROM mcp_token", credHash, now).Scan(&total, &activeCount); err != nil {
		return nil, 0, 0, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT id,name,credentials_hash,scopes,created_at,expires_at,revoked_at,last_used_at
		FROM mcp_token ORDER BY `+active+` DESC, id DESC LIMIT $3 OFFSET $4`, credHash, now, limit, (page-1)*limit)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	items := []mcpTokenView{}
	for rows.Next() {
		var id int64
		var item mcpTokenView
		var storedCred, rawScopes string
		if err := rows.Scan(&id, &item.Name, &storedCred, &rawScopes, &item.CreatedAt, &item.ExpiresAt, &item.RevokedAt, &item.LastUsedAt); err != nil {
			return nil, 0, 0, err
		}
		item.ID = strconv.FormatInt(id, 10)
		_ = json.Unmarshal([]byte(rawScopes), &item.Scopes)
		if item.Scopes == nil {
			item.Scopes = []string{}
		}
		switch {
		case item.RevokedAt > 0:
			item.Status = "revoked"
		case credHash == "" || !equal(storedCred, credHash):
			item.Status = "invalidated"
		case item.ExpiresAt > 0 && item.ExpiresAt <= now:
			item.Status = "expired"
		default:
			item.Status = "active"
			item.Active = true
		}
		items = append(items, item)
	}
	return items, total, activeCount, rows.Err()
}

func (s *Store) revokeMCPToken(ctx context.Context, id int64) error {
	var existing int64
	err := s.Pool.QueryRow(ctx, "SELECT id FROM mcp_token WHERE id=$1", id).Scan(&existing)
	if errors.Is(err, pgx.ErrNoRows) {
		return userError("MCP 令牌不存在")
	}
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE mcp_token
		SET revoked_at=CASE WHEN revoked_at=0 THEN floor(extract(epoch from clock_timestamp()))::bigint ELSE revoked_at END
		WHERE id=$1`, id)
	return err
}

func (s *Store) deleteMCPToken(ctx context.Context, id int64) error {
	credHash, err := s.currentCredentialsHash(ctx, s.Pool)
	if err != nil && !errors.Is(err, errMCPUnauthorized) {
		return err
	}
	var now, expiresAt, revokedAt int64
	var storedCred string
	err = s.Pool.QueryRow(ctx, `SELECT credentials_hash,expires_at,revoked_at,floor(extract(epoch from clock_timestamp()))::bigint
		FROM mcp_token WHERE id=$1`, id).Scan(&storedCred, &expiresAt, &revokedAt, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return userError("MCP 令牌不存在")
	}
	if err != nil {
		return err
	}
	active := revokedAt == 0 && credHash != "" && equal(storedCred, credHash) && (expiresAt == 0 || expiresAt > now)
	if active {
		return userError("请先撤销该有效令牌，再执行删除")
	}
	_, err = s.Pool.Exec(ctx, "DELETE FROM mcp_token WHERE id=$1", id)
	return err
}

func (s *Store) loadMCPIdentity(ctx context.Context, id int64, tokenHash string) (*mcpIdentity, error) {
	if id <= 0 && tokenHash == "" {
		return nil, errMCPUnauthorized
	}
	credHash, err := s.currentCredentialsHash(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	var tokenID, expiresAt, revokedAt, now int64
	var name, storedCred, rawScopes string
	var query string
	var arg any
	if id > 0 {
		query = `SELECT id,name,credentials_hash,scopes,expires_at,revoked_at,floor(extract(epoch from clock_timestamp()))::bigint
			FROM mcp_token WHERE id=$1`
		arg = id
	} else {
		query = `SELECT id,name,credentials_hash,scopes,expires_at,revoked_at,floor(extract(epoch from clock_timestamp()))::bigint
			FROM mcp_token WHERE token_hash=$1`
		arg = tokenHash
	}
	err = s.Pool.QueryRow(ctx, query, arg).Scan(&tokenID, &name, &storedCred, &rawScopes, &expiresAt, &revokedAt, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errMCPUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if revokedAt > 0 || (expiresAt > 0 && expiresAt <= now) || !equal(storedCred, credHash) {
		return nil, errMCPUnauthorized
	}
	var scopes []string
	if err := json.Unmarshal([]byte(rawScopes), &scopes); err != nil || len(scopes) == 0 {
		return nil, errMCPUnauthorized
	}
	return &mcpIdentity{
		TokenID:   tokenID,
		Name:      name,
		Scopes:    scopes,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Store) touchMCPToken(ctx context.Context, tokenID int64) {
	now := time.Now().Unix()
	_, _ = s.Pool.Exec(ctx, "UPDATE mcp_token SET last_used_at=$2 WHERE id=$1 AND last_used_at<$3", tokenID, now, now-60)
}

func (s *Store) checkMCPAuthLimit(ctx context.Context, ip string) (reservation, error) {
	ip, err := canonicalIP(ip)
	if err != nil {
		return reservation{}, err
	}
	prev := reservation{Key: sha("mcp-fail\x00" + ip)}
	var attempts int
	var expiresAt, now int64
	err = s.Pool.QueryRow(ctx, `SELECT attempts,expires_at,reservation_token,floor(extract(epoch from clock_timestamp()))::bigint
		FROM admin_login_attempt WHERE bucket_key=$1`, prev.Key).Scan(&attempts, &expiresAt, &prev.Token, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return reservation{}, nil
	}
	if err != nil {
		return reservation{}, err
	}
	if expiresAt > now && attempts >= mcpAuthFailLimit {
		return reservation{}, loginThrottleError{max(1, expiresAt-now)}
	}
	return prev, nil
}

func (s *Store) recordMCPAuthFailure(ctx context.Context, ip string) error {
	ip, err := canonicalIP(ip)
	if err != nil {
		return err
	}
	var now int64
	if err := s.Pool.QueryRow(ctx, "SELECT floor(extract(epoch from clock_timestamp()))::bigint").Scan(&now); err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO admin_login_attempt (bucket_key,attempts,expires_at,reservation_token)
		VALUES ($1,1,$2,$3)
		ON CONFLICT (bucket_key) DO UPDATE SET
			attempts=CASE WHEN admin_login_attempt.expires_at<=$4 THEN 1 ELSE LEAST(admin_login_attempt.attempts+1,$5) END,
			expires_at=CASE WHEN admin_login_attempt.expires_at<=$4 THEN EXCLUDED.expires_at ELSE admin_login_attempt.expires_at END,
			reservation_token=EXCLUDED.reservation_token`,
		sha("mcp-fail\x00"+ip), now+mcpAuthFailWindow, randomHex(16), now, mcpAuthFailLimit)
	return err
}

func (s *Store) beginMCPAudit(ctx context.Context, tokenID int64, toolName, clientIP string) (int64, error) {
	ip, err := canonicalIP(clientIP)
	if err != nil {
		ip = ""
	}
	if len(toolName) > 64 {
		toolName = toolName[:64]
	}
	var id int64
	err = s.Pool.QueryRow(ctx, `INSERT INTO mcp_audit(token_id,tool_name,outcome,error_code,client_ip,created_at)
		VALUES($1,$2,'pending','',$3,floor(extract(epoch from clock_timestamp()))::bigint) RETURNING id`,
		tokenID, toolName, ip).Scan(&id)
	return id, err
}

func (s *Store) finishMCPAudit(ctx context.Context, auditID int64, outcome, errorCode string) error {
	if auditID <= 0 {
		return nil
	}
	if len(outcome) > 16 {
		outcome = outcome[:16]
	}
	if len(errorCode) > 64 {
		errorCode = errorCode[:64]
	}
	_, err := s.Pool.Exec(ctx, "UPDATE mcp_audit SET outcome=$1,error_code=$2 WHERE id=$3", outcome, errorCode, auditID)
	return err
}

func (s *Store) listMCPAudit(ctx context.Context, tokenID int64, page, limit int64) ([]mcpAuditView, int64, error) {
	where := "TRUE"
	args := []any{}
	if tokenID > 0 {
		where = "a.token_id=$1"
		args = append(args, tokenID)
	}
	var total int64
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM mcp_audit a WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limitIdx := len(args) + 1
	args = append(args, limit, (page-1)*limit)
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`SELECT a.id,a.token_id,t.name,a.tool_name,a.outcome,a.error_code,a.client_ip,a.created_at
		FROM mcp_audit a JOIN mcp_token t ON t.id=a.token_id
		WHERE %s ORDER BY a.id DESC LIMIT $%d OFFSET $%d`, where, limitIdx, limitIdx+1), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []mcpAuditView{}
	for rows.Next() {
		var id, tid int64
		var item mcpAuditView
		if err := rows.Scan(&id, &tid, &item.TokenName, &item.ToolName, &item.Outcome, &item.ErrorCode, &item.ClientIP, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		item.ID = strconv.FormatInt(id, 10)
		item.TokenID = strconv.FormatInt(tid, 10)
		items = append(items, item)
	}
	return items, total, rows.Err()
}
