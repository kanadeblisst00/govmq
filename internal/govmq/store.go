package govmq

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const SchemaVersion = 9

type queryer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}
type Store struct {
	Pool        *pgxpool.Pool
	Config      Config
	Assets      fs.FS
	mu          sync.Mutex
	readyUntil  time.Time
	readyConfig Config
	configError error
}

func NewStore(c Config, assets fs.FS) (*Store, error) {
	pc, err := pgxpool.ParseConfig(c.databaseURL(c.Database))
	var configError error
	if err != nil {
		configError = userError("数据库连接配置格式错误")
		pc, err = pgxpool.ParseConfig("postgres://127.0.0.1:5432/postgres?connect_timeout=5")
		if err != nil {
			return nil, err
		}
	}
	pc.ConnConfig.RuntimeParams["client_encoding"] = c.Charset
	pc.ConnConfig.RuntimeParams["timezone"] = "Asia/Shanghai"
	pc.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(context.Background(), pc)
	if err != nil {
		return nil, err
	}
	return &Store{Pool: pool, Config: c, Assets: assets, configError: configError}, nil
}

// Initialize permits the one-time conversion after operators have stopped v7 writers.
func (s *Store) Initialize(ctx context.Context) error { return s.bootstrap(ctx, true, true) }
func (s *Store) Bootstrap(ctx context.Context, force bool) error {
	return s.bootstrap(ctx, force, false)
}
func (s *Store) bootstrap(ctx context.Context, force, upgrade bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Config.validate(); err != nil {
		s.readyUntil = time.Time{}
		return err
	}
	if s.configError != nil {
		s.readyUntil = time.Time{}
		return s.configError
	}
	if !force && s.readyConfig == s.Config && time.Now().Before(s.readyUntil) {
		return nil
	}
	// A forced/changed-configuration failure must invalidate a prior success.
	s.readyUntil = time.Time{}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := s.ensureDatabase(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// One transaction serializes empty-schema initialization across instances. Closing
	// or rolling back releases locks without a second cleanup error hiding the first.
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1885433441,3); SELECT pg_advisory_xact_lock(1885433441,2); SELECT pg_advisory_xact_lock(1885433441,1)"); err != nil {
		return err
	}
	if err = s.ensureSchema(ctx, tx, upgrade); err != nil {
		return err
	}
	if _, err = initializeSetting(ctx, tx, "key", randomHex(32)); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.readyUntil = time.Now().Add(300 * time.Second)
	s.readyConfig = s.Config
	return nil
}
func getSettings(ctx context.Context, q queryer, keys ...string) (map[string]*string, error) {
	result := map[string]*string{}
	for _, k := range keys {
		result[k] = nil
	}
	rows, err := q.Query(ctx, "SELECT vkey,vvalue FROM setting WHERE vkey=ANY($1)", keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v *string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		result[k] = v
	}
	return result, rows.Err()
}
func textSetting(m map[string]*string, k, fallback string) string {
	if v := m[k]; v != nil {
		return *v
	}
	return fallback
}
func setSettings(ctx context.Context, q queryer, m map[string]string) error {
	if len(m) == 0 {
		return nil
	}
	args := []any{}
	sql := "INSERT INTO setting (vkey,vvalue) VALUES "
	for k, v := range m {
		if len(args) > 0 {
			sql += ","
		}
		sql += fmt.Sprintf("($%d,$%d)", len(args)+1, len(args)+2)
		args = append(args, k, v)
	}
	_, err := q.Exec(ctx, sql+" ON CONFLICT (vkey) DO UPDATE SET vvalue=EXCLUDED.vvalue WHERE setting.vvalue IS DISTINCT FROM EXCLUDED.vvalue", args...)
	return err
}
func initializeSetting(ctx context.Context, q queryer, key, value string) (string, error) {
	var stored string
	err := q.QueryRow(ctx, "INSERT INTO setting AS stored (vkey,vvalue) VALUES ($1,$2) ON CONFLICT (vkey) DO UPDATE SET vvalue=CASE WHEN stored.vvalue IS NULL OR stored.vvalue='' THEN EXCLUDED.vvalue ELSE stored.vvalue END RETURNING vvalue", key, value).Scan(&stored)
	return stored, err
}
func (s *Store) orderTx(ctx context.Context, work func(pgx.Tx) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1885433441,1)"); err != nil {
		return err
	}
	if err = work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ensureDatabase(ctx context.Context) (*pgxpool.Conn, error) {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "3D000" {
			return nil, err
		}
		admin, err := pgx.Connect(ctx, s.Config.databaseURL("postgres"))
		if err != nil {
			return nil, err
		}
		_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{s.Config.Database}.Sanitize())
		_ = admin.Close(ctx)
		if err != nil && (!errors.As(err, &pe) || pe.Code != "42P04") {
			return nil, err
		}
		conn, err = s.Pool.Acquire(ctx)
		if err != nil {
			return nil, err
		}
	}
	return conn, nil
}

// Called only while installing the schema or converting a legacy database.
// Never reconstruct a partial account from deployment credentials.
func (s *Store) initializeAdmin(ctx context.Context, tx pgx.Tx) error {
	var count, populated int
	if err := tx.QueryRow(ctx, "SELECT count(*),count(NULLIF(vvalue,'')) FROM setting WHERE vkey IN ('user','pass')").Scan(&count, &populated); err != nil {
		return err
	}
	if populated == 2 {
		return nil
	}
	if count != 0 {
		return userError("管理员凭据不完整，请核对原库后再初始化")
	}
	if err := validateAdminUser(s.Config.AdminUser); err != nil {
		return err
	}
	if err := validateAdminPassword(s.Config.AdminPassword); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(s.Config.AdminPassword), adminPasswordCost)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO setting (vkey,vvalue) VALUES ('user',$1),('pass',$2)", s.Config.AdminUser, string(hash))
	return err
}
