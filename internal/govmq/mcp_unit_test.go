package govmq

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	assets "govmq"
)

func TestMCPConfigDefaultsAndOriginValidation(t *testing.T) {
	for _, key := range []string{"MCP_ENABLED", "MCP_ALLOWED_ORIGINS"} {
		prev, existed := os.LookupEnv(key)
		os.Unsetenv(key)
		t.Cleanup(func() {
			if existed {
				os.Setenv(key, prev)
			} else {
				os.Unsetenv(key)
			}
		})
	}
	file := filepath.Join(t.TempDir(), ".env")

	// Missing MCP_ENABLED defaults to true.
	cfg, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MCPEnabled {
		t.Fatal("MCP_ENABLED should default to true")
	}

	// Explicit false disables MCP.
	t.Setenv("MCP_ENABLED", "false")
	cfg, err = LoadConfig(file)
	if err != nil || cfg.MCPEnabled {
		t.Fatalf("MCP_ENABLED=false should disable MCP, got enabled=%v err=%v", cfg.MCPEnabled, err)
	}

	// Valid origins pass.
	cfg.Host, cfg.Port, cfg.Database, cfg.Username = "127.0.0.1", "5432", "govmq_test", "postgres"
	cfg.MCPAllowedOrigins = "https://agent.example.com, http://127.0.0.1:3000"
	origins, err := cfg.mcpAllowedOrigins()
	if err != nil || !origins["https://agent.example.com"] || !origins["http://127.0.0.1:3000"] || len(origins) != 2 {
		t.Fatalf("valid origins failed: origins=%v err=%v", origins, err)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	// Invalid origins are rejected.
	for _, bad := range []string{
		"*",
		"https://*.example.com",
		"https://example.com/",
		"https://example.com/path",
		"https://example.com?a=1",
		"https://example.com#frag",
		"https://user:pass@example.com",
		"ftp://example.com",
		"https://example.com,",
		strings.Repeat("https://a.example.com,", 33) + "https://b.example.com",
	} {
		cfg.MCPAllowedOrigins = bad
		if _, err := cfg.mcpAllowedOrigins(); err == nil {
			t.Errorf("invalid origin accepted: %q", bad)
		}
		if err := cfg.validate(); err == nil {
			t.Errorf("validate accepted invalid origin: %q", bad)
		}
	}
}

func TestMCPScopeAndInputParsing(t *testing.T) {
	scopes, err := parseMCPScopes("orders:read, stats:read, orders:read")
	if err != nil || len(scopes) != 2 || scopes[0] != "orders:read" || scopes[1] != "stats:read" {
		t.Fatalf("unexpected parsed scopes: %v %v", scopes, err)
	}
	wild, err := parseMCPScopes("*:read, *:write, *:delete")
	if err != nil || len(wild) != 3 {
		t.Fatalf("wildcard scopes rejected: %v %v", wild, err)
	}
	id := &mcpIdentity{Scopes: wild}
	if !id.allowsAll("orders:read", "orders:write", "orders:delete", "monitor:read", "settings:read") {
		t.Fatal("wildcard scopes did not grant access")
	}

	narrow := &mcpIdentity{Scopes: []string{"monitor:read"}}
	if !narrow.allowsAll("monitor:read") || narrow.allowsAll("monitor:read", "settings:read") {
		t.Fatal("multi-scope check failed")
	}

	for _, bad := range []string{"", "   ", "orders:admin", "unknown:read", "auth:write", "orders:read,"} {
		if _, err := parseMCPScopes(bad); err == nil {
			t.Errorf("invalid scope accepted: %q", bad)
		}
	}

	if _, err := parseMCPTokenName("  Codex 助手  "); err != nil {
		t.Fatalf("valid token name rejected: %v", err)
	}
	for _, bad := range []string{"", "   ", "bad\nname", strings.Repeat("a", 121)} {
		if _, err := parseMCPTokenName(bad); err == nil {
			t.Errorf("invalid token name accepted: %q", bad)
		}
	}

	for raw, want := range map[string]int64{"": 30 * 86400, "0": 0, "60": 60, "86400": 86400, "31536000": 31536000} {
		got, err := parseMCPExpiresIn(raw)
		if err != nil || got != want {
			t.Errorf("parseMCPExpiresIn(%q) = (%d, %v), want %d", raw, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "59", "31536001", "01", "abc"} {
		if _, err := parseMCPExpiresIn(bad); err == nil {
			t.Errorf("invalid expiresIn accepted: %q", bad)
		}
	}
}

func TestMCPBearerAndOriginExtraction(t *testing.T) {
	validToken := "mcp_" + strings.Repeat("a1", 32)
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+validToken)
	got, ok := extractBearerToken(req)
	if !ok || got != validToken {
		t.Fatalf("valid bearer token rejected: ok=%v got=%q", ok, got)
	}

	for _, headers := range [][]string{
		{},
		{"Basic abc"},
		{"Bearer mcp_short"},
		{"Bearer mcp_" + strings.Repeat("A", 64)},
		{"Bearer " + strings.Repeat("a", 64)},
		{"Bearer " + validToken, "Bearer " + validToken},
	} {
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		for _, h := range headers {
			r.Header.Add("Authorization", h)
		}
		if _, ok := extractBearerToken(r); ok {
			t.Errorf("invalid Authorization accepted: %v", headers)
		}
	}

	app := &App{Store: &Store{Config: Config{MCPAllowedOrigins: "https://console.example.com"}}}
	noOrigin := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	if !app.mcpOriginAllowed(noOrigin) {
		t.Fatal("native MCP client without Origin must be allowed")
	}
	okOrigin := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	okOrigin.Header.Set("Origin", "https://console.example.com")
	if !app.mcpOriginAllowed(okOrigin) {
		t.Fatal("configured Origin should be allowed")
	}
	badOrigin := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	badOrigin.Header.Set("Origin", "https://evil.example.com")
	if app.mcpOriginAllowed(badOrigin) {
		t.Fatal("unlisted Origin should be rejected")
	}
	dupOrigin := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	dupOrigin.Header.Add("Origin", "https://console.example.com")
	dupOrigin.Header.Add("Origin", "https://console.example.com")
	if app.mcpOriginAllowed(dupOrigin) {
		t.Fatal("duplicate Origin headers should be rejected")
	}
}

func TestAdminLoginPathCannotCollideWithMCP(t *testing.T) {
	s := &Store{Config: Config{AdminPath: "/mcp"}}
	if _, err := NewApp(s, assets.Assets); err == nil {
		t.Fatal("ADMIN_LOGIN_PATH=/mcp should be rejected as conflicting route")
	}
}

func TestMCPBrowserPreflight(t *testing.T) {
	const origin = "https://console.example.test"
	a, err := NewApp(&Store{Config: Config{MCPEnabled: true, MCPAllowedOrigins: origin}}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		origin, method, path string
		status               int
	}{
		{origin, "POST", "/mcp", 204},
		{"https://other.example.test", "POST", "/mcp", 403},
		{origin, "POST", "/mcp?x=1", 400},
		{origin, "PUT", "/mcp", 405},
		{"", "POST", "/mcp", 405},
	} {
		r := httptest.NewRequest(http.MethodOptions, tc.path, nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("Access-Control-Request-Method", tc.method)
		r.Header.Set("Access-Control-Request-Headers", "authorization,content-type,mcp-protocol-version")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("preflight %+v: %d", tc, w.Code)
		}
		if tc.status == 204 {
			if w.Header().Get("Access-Control-Allow-Origin") != origin || w.Header().Get("Access-Control-Allow-Methods") != "POST" || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
				t.Fatalf("missing CORS headers: %v", w.Header())
			}
		} else if tc.origin != origin && w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("unlisted origin allowed")
		}
	}
}

func TestMCPPartialSettingsAndMerchantIDs(t *testing.T) {
	patch := map[string]string{"close": " 7 ", "wxpay": ""}
	got, err := validateSettingsPatch(patch)
	if err != nil || len(got) != 2 || got["close"] != "7" {
		t.Fatalf("partial update %v: %v", got, err)
	}
	if _, err := validateSettings(patch); err == nil {
		t.Fatal("admin save must still require all fields")
	}
	for _, raw := range []any{"-1", "9223372036854775808", float64(1 << 53), 1.5, true} {
		if _, err := parseMCPMerchantID(raw); err == nil {
			t.Errorf("accepted pid %v", raw)
		}
	}
}
