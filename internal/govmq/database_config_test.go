package govmq

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type databasePortFixture struct {
	Raw, Normalized string
	Connected       bool
}

func databasePortFixtures(t *testing.T) []databasePortFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/php-database-ports.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []databasePortFixture
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

// Original InstallService and real PDO/libpq produced these outcomes against
// an isolated PostgreSQL instance. Configured port text is not an admin integer.
func TestPHPDatabasePortConfiguration(t *testing.T) {
	for i, f := range databasePortFixtures(t) {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			c := Config{Host: "127.0.0.1", Port: f.Raw, Database: "isolated_test", Username: "postgres", AdminUser: "testadmin", AdminPassword: " synthetic-password "}
			if err := c.validate(); (err == nil) != f.Connected {
				t.Fatalf("port %q: Go error=%v PHP connected=%v", f.Raw, err, f.Connected)
			}
		})
	}
}

func TestLegacyDatabasePortInitialization(t *testing.T) {
	a := integrationApp(t)
	for i, f := range databasePortFixtures(t) {
		if !f.Connected {
			continue
		}
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			c := a.Store.Config
			c.Port = strings.ReplaceAll(f.Raw, "5432", a.Store.Config.Port)
			s, err := NewStore(c, a.Store.Assets)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Pool.Close()
			if err := s.Bootstrap(context.Background(), true); err != nil {
				t.Fatal("legacy PostgreSQL port could not initialize", c.Port, err)
			}
			var name string
			if err := s.Pool.QueryRow(context.Background(), "SELECT current_database()").Scan(&name); err != nil || name != c.Database {
				t.Fatal("port normalization selected a different database", name, err)
			}
			if s.Config.Port != c.Port || s.Config.Password != c.Password || s.Config.AdminPassword != c.AdminPassword {
				t.Fatal("connection serialization modified stored configuration or passwords")
			}
		})
	}
}

func TestQuotedProcessDatabasePort(t *testing.T) {
	for _, value := range []string{`" +005432 "`, `' 05432 '`, "\"\f5432\f\""} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DATABASE_HOSTPORT", value)
			t.Setenv("DATABASE_HOSTNAME", "127.0.0.1")
			t.Setenv("DATABASE_DATABASE", "isolated_test")
			t.Setenv("DATABASE_USERNAME", "postgres")
			t.Setenv("ADMIN_USERNAME", "testadmin")
			t.Setenv("ADMIN_PASSWORD", " synthetic-password ")
			c, err := LoadConfig(filepath.Join(t.TempDir(), ".env"))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.validate(); err != nil || c.AdminPassword != " synthetic-password " {
				t.Fatal("quoted process port or password changed", err)
			}
		})
	}
}
