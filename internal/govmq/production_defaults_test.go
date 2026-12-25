package govmq

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProductionDefaultsRequireExplicitPasswordAndSecureCookies(t *testing.T) {
	for _, key := range []string{"COOKIE_SECURE", "PHP_COOKIE_SECURE", "ADMIN_PASSWORD", "PHP_ADMIN_PASSWORD"} {
		previous, exists := os.LookupEnv(key)
		os.Unsetenv(key)
		t.Cleanup(func() {
			if exists {
				os.Setenv(key, previous)
			} else {
				os.Unsetenv(key)
			}
		})
	}
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("DATABASE_DATABASE=isolated_test\nDATABASE_USERNAME=postgres\nADMIN_USERNAME=testadmin\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(file)
	if err != nil || !cfg.CookieSecure || validateAdminPassword(cfg.AdminPassword) == nil {
		t.Fatal("unsafe production defaults", err)
	}
	for _, password := range []string{"change_me", " CHANGE_ME ", "changeme", "your_password", "password", "123456", "admin123"} {
		cfg.AdminPassword = password
		if validateAdminPassword(cfg.AdminPassword) == nil {
			t.Fatal("placeholder password accepted")
		}
	}
	cfg.AdminPassword = " unique synthetic passphrase "
	if err := validateAdminPassword(cfg.AdminPassword); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COOKIE_SECURE", "false")
	cfg, err = LoadConfig(file)
	if err != nil || cfg.CookieSecure {
		t.Fatal("explicit HTTP development override ignored", err)
	}
}
