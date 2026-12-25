package govmq

import (
	"bufio"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	TrustedProxyCIDRs                                          string
	Host, Port, Database, Username, Password, Charset, SSLMode string
	AdminUser, AdminPassword, AdminPath, Listen, RuntimeDir    string
	CookieSecure, ShowError                                    bool
	MCPEnabled                                                 bool
	MCPAllowedOrigins                                          string
}

// File values take precedence. Preserve quoted spaces in credentials.
func LoadConfig(filename string) (Config, error) {
	values := map[string]string{}
	f, err := os.Open(filename)
	if err != nil && !os.IsNotExist(err) {
		return Config{}, userError(".env 配置文件读取失败，请检查文件权限")
	}
	if f != nil {
		defer f.Close()
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 4096), 1024*1024)
		for s.Scan() {
			line := trimASCII(s.Text())
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				return Config{}, userError(".env 配置格式错误")
			}
			// Spaces around unquoted .env values are syntax; quoted password spaces are data.
			k = strings.ToUpper(trimASCII(k))
			if k == "" {
				return Config{}, userError(".env 配置项名称不能为空")
			}
			v = trimASCII(v)
			values[k] = v
		}
		if err := s.Err(); err != nil {
			return Config{}, userError(".env 配置文件读取失败，请检查文件格式、大小与权限")
		}
	}
	get := func(k, fallback string, trim bool) string {
		v, ok := values[k]
		if !ok {
			v, ok = os.LookupEnv(k)
		}
		if !ok {
			return fallback
		}
		if trim {
			v = trimASCII(v)
		}
		if len(v) >= 2 && ((v[0] == '\'' && v[len(v)-1] == '\'') || (v[0] == '"' && v[len(v)-1] == '"')) {
			v = v[1 : len(v)-1]
		}
		return v
	}
	c := Config{Host: get("DATABASE_HOSTNAME", "127.0.0.1", true), Port: get("DATABASE_HOSTPORT", "5432", true),
		Database: get("DATABASE_DATABASE", "", true), Username: get("DATABASE_USERNAME", "", true), Password: get("DATABASE_PASSWORD", "", false),
		Charset: get("DATABASE_CHARSET", "utf8", true), SSLMode: get("DATABASE_SSLMODE", "prefer", true),
		AdminUser: get("ADMIN_USERNAME", "", true), AdminPassword: get("ADMIN_PASSWORD", "", false), AdminPath: get("ADMIN_LOGIN_PATH", "/ahtai", true),
		Listen: get("LISTEN_ADDR", "0.0.0.0:28019", true), RuntimeDir: get("RUNTIME_DIR", "runtime", true), CookieSecure: envBool(get("COOKIE_SECURE", "true", true)),
		MCPEnabled: envBool(get("MCP_ENABLED", "true", true)), MCPAllowedOrigins: get("MCP_ALLOWED_ORIGINS", "", true)}
	c.TrustedProxyCIDRs = get("TRUSTED_PROXY_CIDRS", "", true)
	if c.AdminPath == "" {
		c.AdminPath = "/ahtai"
	}
	if c.Charset == "" {
		c.Charset = "utf8"
	}
	c.AdminPath = "/" + strings.Trim(c.AdminPath, "/")
	c.ShowError = envBool(get("APP_DEBUG", "false", true))
	return c, nil
}

func envBool(v string) bool {
	switch strings.ToLower(strings.Trim(v, " \t\r\n\v")) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}
func (c Config) databaseURL(database string) string {
	port := c.Port
	if value, err := databasePort(port); err == nil {
		port = strconv.FormatUint(value, 10)
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(c.Username, c.Password), Host: c.Host + ":" + port, Path: "/" + database}
	if strings.Contains(c.Host, ":") {
		u.Host = "[" + strings.Trim(c.Host, "[]") + "]:" + port
	}
	q := url.Values{"sslmode": {c.SSLMode}, "connect_timeout": {"5"}}
	u.RawQuery = q.Encode()
	return u.String()
}
func (c Config) validate() error {
	if _, err := c.trustedProxies(); err != nil {
		return err
	}
	if _, err := c.mcpAllowedOrigins(); err != nil {
		return err
	}
	if c.Host == "" || c.Database == "" || c.Username == "" || c.Port == "" {
		return userError("请先复制 .env.example 为 .env，并配置 DATABASE_* 连接信息")
	}
	if _, err := databasePort(c.Port); err != nil {
		return userError("数据库端口格式错误")
	}
	return nil
}

func (c Config) mcpAllowedOrigins() (map[string]bool, error) {
	if strings.TrimSpace(c.MCPAllowedOrigins) == "" {
		return nil, nil
	}
	items := strings.Split(c.MCPAllowedOrigins, ",")
	if len(items) > 32 {
		return nil, userError("MCP_ALLOWED_ORIGINS 最多配置 32 个来源")
	}
	origins := make(map[string]bool, len(items))
	for _, item := range items {
		origin := strings.TrimSpace(item)
		if origin == "" {
			return nil, userError("MCP_ALLOWED_ORIGINS 包含空来源，请移除多余逗号")
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || origin != u.Scheme+"://"+u.Host || strings.Contains(origin, "*") {
			return nil, userError("MCP_ALLOWED_ORIGINS 必须为不含路径和通配符的完整 http/https 来源")
		}
		origins[origin] = true
	}
	return origins, nil
}

func validateAdminUser(user string) error {
	if !usernamePattern.MatchString(user) {
		return userError("管理员账号只能包含字母和数字，长度 3 至 32 位")
	}
	return nil
}

func validateAdminPassword(password string) error {
	if len(password) < 6 || len(password) > 72 || !validText(password) {
		return userError("管理员密码必须为 6 至 72 字节的有效 UTF-8 文本，且不含空字节")
	}
	switch strings.ToLower(trimASCII(password)) {
	case "change_me", "changeme", "change-me", "your_password", "your-password", "password", "123456", "admin123":
		return userError("管理员密码不能使用示例占位值或常见默认密码，请配置独立的强密码")
	}
	return nil
}

// PDO/libpq accepts a decimal port with leading zeros, an optional plus and
// surrounding ASCII whitespace. Preserve the configuration text; normalize
// only its connection URL. Admin integer fields retain their stricter syntax.
func databasePort(raw string) (uint64, error) {
	text := strings.Trim(raw, " \t\r\n\v\f")
	text = strings.TrimPrefix(text, "+")
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, errors.New("invalid_database_port")
		}
	}
	port, err := strconv.ParseUint(text, 10, 16)
	if err != nil || port == 0 {
		return 0, errors.New("invalid_database_port")
	}
	return port, nil
}

func boundedInt(s string, min, max int64) (int64, error) {
	if !integerPattern.MatchString(s) {
		return 0, errors.New("invalid_integer")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < min || n > max {
		return 0, errors.New("invalid_integer")
	}
	return n, nil
}
