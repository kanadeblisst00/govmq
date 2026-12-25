package govmq

import (
	"path/filepath"
	"testing"
)

func TestEnvironmentSourceBoundaries(t *testing.T) {
	t.Setenv("PHP_APP_DEBUG", "true")
	t.Setenv("APP_SHOW_ERROR", "true")
	t.Setenv("ADMIN_PASSWORD", " secret with spaces ")
	for raw, want := range map[string]bool{"": false, "false": false, "0": false, "1": true, "on": true, "yes": true, "true": true} {
		t.Setenv("APP_DEBUG", raw)
		t.Setenv("COOKIE_SECURE", raw)
		c, err := LoadConfig(filepath.Join(t.TempDir(), ".env"))
		if err != nil || c.ShowError != want || c.CookieSecure != want || c.AdminPassword != " secret with spaces " {
			t.Error(raw, err)
		}
	}
}
