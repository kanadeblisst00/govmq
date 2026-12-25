package govmq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const adminPasswordCost = 12

type loginThrottleError struct{ Retry int64 }

func (e loginThrottleError) Error() string {
	return fmt.Sprintf("登录尝试过于频繁，请在 %d 秒后重试", e.Retry)
}

func handleLoginLimit(w http.ResponseWriter, err error) error {
	var throttle loginThrottleError
	if !errors.As(err, &throttle) {
		return err
	}
	w.Header().Set("Retry-After", fmt.Sprint(throttle.Retry))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusTooManyRequests, response(-1, throttle.Error(), nil))
	return nil
}

type reservation struct{ Key, Token string }

func (s *Store) reserveLogin(ctx context.Context, user, ip string) (reservation, error) {
	ip, err := canonicalIP(ip)
	if err != nil {
		return reservation{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return reservation{}, err
	}
	defer tx.Rollback(context.Background())
	var now int64
	if err = tx.QueryRow(ctx, "SELECT floor(extract(epoch from clock_timestamp()))::bigint").Scan(&now); err != nil {
		return reservation{}, err
	}
	buckets := []struct {
		key   string
		limit int
	}{{sha("address\x00" + ip), 30}, {sha("pair\x00" + ip + "\x00" + user), 5}}
	token := randomHex(16)
	var saved reservation
	for _, bucket := range buckets {
		var key string
		err = tx.QueryRow(ctx, `INSERT INTO admin_login_attempt (bucket_key,attempts,expires_at,reservation_token) VALUES ($1,1,$2,$3)
   ON CONFLICT (bucket_key) DO UPDATE SET attempts=CASE WHEN admin_login_attempt.expires_at<=$4 THEN 1 ELSE admin_login_attempt.attempts+1 END,
   expires_at=CASE WHEN admin_login_attempt.expires_at<=$4 THEN EXCLUDED.expires_at ELSE admin_login_attempt.expires_at END,reservation_token=EXCLUDED.reservation_token
   WHERE admin_login_attempt.expires_at<=$4 OR admin_login_attempt.attempts<$5 RETURNING bucket_key`, bucket.key, now+300, token, now, bucket.limit).Scan(&key)
		if errors.Is(err, pgx.ErrNoRows) {
			var expires int64
			if e := tx.QueryRow(ctx, "SELECT expires_at FROM admin_login_attempt WHERE bucket_key=$1", bucket.key).Scan(&expires); e != nil {
				return saved, e
			}
			return saved, loginThrottleError{max(1, expires-now)}
		}
		if err != nil {
			return saved, err
		}
		saved = reservation{key, token}
	}
	return saved, tx.Commit(ctx)
}
func loginSucceeded(ctx context.Context, q queryer, r reservation) error {
	_, err := q.Exec(ctx, "DELETE FROM admin_login_attempt WHERE bucket_key=$1 AND reservation_token=$2", r.Key, r.Token)
	return err
}
func (s *Store) cleanupLogin(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM admin_login_attempt WHERE bucket_key IN
 (SELECT bucket_key FROM admin_login_attempt WHERE expires_at<=floor(extract(epoch from clock_timestamp()))::bigint ORDER BY expires_at,bucket_key LIMIT 200 FOR UPDATE SKIP LOCKED)`)
	return err
}

type session struct {
	User, Credentials, CSRF string
	Since                   int64
}

func (s *session) matches(user, hash string) bool {
	return s.User == user && hash != "" && equal(sha(user+"\x00"+hash), s.Credentials)
}

var sessionPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

const sessionLifetime = 1440 * time.Second

func (a *App) ensureSessionStorage() error {
	dir := filepath.Join(a.Store.Config.RuntimeDir, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Probe with a private empty file so read-only mounts and filesystem errors
	// are detected even before an anonymous administrator submits a login.
	file, err := os.CreateTemp(dir, ".session-check-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	return file.Close()
}

func (a *App) sessionPath(id string) string {
	return filepath.Join(a.Store.Config.RuntimeDir, "sessions", id+".json")
}
func (a *App) clearSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("PHPSESSID"); err == nil && sessionPattern.MatchString(c.Value) {
		a.sessionMu.Lock()
		_ = os.Remove(a.sessionPath(c.Value))
		a.sessionMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "", Path: "/", HttpOnly: true, Secure: a.Store.Config.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}
func (a *App) sessionCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: id, Path: "/", HttpOnly: true, Secure: a.Store.Config.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionLifetime / time.Second), Expires: time.Now().Add(sessionLifetime)})
}

func (a *App) validSession(ctx context.Context, w http.ResponseWriter, r *http.Request) (*session, error) {
	c, err := r.Cookie("PHPSESSID")
	if err != nil || !sessionPattern.MatchString(c.Value) {
		return nil, nil
	}
	// PHP clears invalid authentication permanently. Serialize validation with
	// logout and CSRF recovery so neither can restore a revoked session file.
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	path := a.sessionPath(c.Value)
	stat, err := os.Stat(path)
	if err != nil {
		return nil, nil
	}
	invalidate := func() (*session, error) {
		_ = os.Remove(path)
		return nil, nil
	}
	if time.Since(stat.ModTime()) >= sessionLifetime {
		return invalidate()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var s session
	now := time.Now()
	// Compare timestamps directly: subtracting a corrupt minimum int64 login
	// time from now would overflow and accidentally pass the maximum-age check.
	if json.Unmarshal(raw, &s) != nil || s.User == "" || s.Since > now.Unix() || s.Since <= now.Unix()-28800 {
		return invalidate()
	}
	cfg, err := getSettings(ctx, a.Store.Pool, "user", "pass")
	if err != nil {
		return nil, err
	}
	user := textSetting(cfg, "user", "")
	password := textSetting(cfg, "pass", "")
	if !s.matches(user, password) {
		return invalidate()
	}
	_ = os.Chtimes(path, time.Now(), time.Now())
	a.sessionCookie(w, c.Value)
	return &s, nil
}

func validCSRF(expected, supplied string) bool {
	return expected != "" && equal(expected, supplied)
}

// Like CsrfService::token(), rendering an authenticated panel repairs a
// missing token. Re-read under the session lock so concurrent refreshes reuse
// the same token and logout cannot be undone by writing an old session back.
func (a *App) sessionCSRF(r *http.Request, s *session) (string, error) {
	if s.CSRF != "" {
		return s.CSRF, nil
	}
	c, err := r.Cookie("PHPSESSID")
	if err != nil || !sessionPattern.MatchString(c.Value) {
		return "", errors.New("session cookie missing")
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	path := a.sessionPath(c.Value)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var latest session
	if err := json.Unmarshal(raw, &latest); err != nil {
		return "", err
	}
	if latest.User != s.User || latest.Credentials != s.Credentials || latest.Since != s.Since {
		return "", errors.New("session changed")
	}
	if latest.CSRF == "" {
		latest.CSRF = randomHex(32)
		raw, err = json.Marshal(latest)
		if err != nil {
			return "", err
		}
		file, err := os.CreateTemp(filepath.Dir(path), ".session-csrf-")
		if err != nil {
			return "", err
		}
		defer os.Remove(file.Name())
		_, writeErr := file.Write(raw)
		closeErr := file.Close()
		if writeErr != nil {
			return "", writeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if err := os.Rename(file.Name(), path); err != nil {
			return "", err
		}
	}
	s.CSRF = latest.CSRF
	return s.CSRF, nil
}

// The old file-session driver collected idle sessions. Sweep only our own
// files, at most every five minutes, without loading a whole directory at once.
func (a *App) cleanupSessions() error {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if time.Now().Before(a.sessionCleanupAt) {
		return nil
	}
	a.sessionCleanupAt = time.Now().Add(5 * time.Minute)
	dir, err := os.Open(filepath.Join(a.Store.Config.RuntimeDir, "sessions"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	removed := 0
	for removed < 200 {
		entries, readErr := dir.ReadDir(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") || !sessionPattern.MatchString(strings.TrimSuffix(name, ".json")) || !entry.Type().IsRegular() {
				continue
			}
			info, err := entry.Info()
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if time.Since(info.ModTime()) >= sessionLifetime {
				if err := os.Remove(filepath.Join(a.Store.Config.RuntimeDir, "sessions", name)); err != nil && !os.IsNotExist(err) {
					return err
				}
				removed++
				if removed == 200 {
					break
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
	return nil
}
func (a *App) newSession(w http.ResponseWriter, r *http.Request, user, password string) error {
	dir := filepath.Join(a.Store.Config.RuntimeDir, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Rotation invalidates a supplied or previous session identifier.
	id := randomHex(32)
	s := session{user, sha(user + "\x00" + password), randomHex(32), time.Now().Unix()}
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(a.sessionPath(id), raw, 0600); err != nil {
		return err
	}
	a.clearSession(w, r)
	a.sessionCookie(w, id)
	return nil
}

// The admin dispatcher has already checked the session, POST method and CSRF token.
func (a *App) changeCredentials(w http.ResponseWriter, r *http.Request, sess *session) error {
	m, err := parameters(r, "user", "currentPassword", "newPassword", "confirmPassword")
	if err != nil {
		return userError("管理员凭据参数格式错误")
	}
	user, current, next := m["user"], m["currentPassword"], m["newPassword"]
	if err := validateAdminUser(user); err != nil {
		return err
	}
	if current == "" || len(current) > 72 || !validText(current) {
		return userError("请输入有效的当前密码")
	}
	if next != m["confirmPassword"] {
		return userError("两次输入的新密码不一致")
	}
	if next != "" {
		if err := validateAdminPassword(next); err != nil {
			return err
		}
	} else {
		next = current
	}
	if user == sess.User && next == current {
		return userError("请修改管理员账号或设置不同的新密码")
	}

	ctx := r.Context()
	saved, err := a.Store.reserveLogin(ctx, sess.User, a.clientIP(r))
	if err != nil {
		return handleLoginLimit(w, err)
	}
	err = pgx.BeginFunc(ctx, a.Store.Pool, func(tx pgx.Tx) error {
		// Recheck after locking so two requests authenticated with the same
		// old session cannot overwrite one another, even across instances.
		var storedUser, hash string
		err := tx.QueryRow(ctx, `SELECT u.vvalue,p.vvalue FROM setting u CROSS JOIN setting p
			WHERE u.vkey='user' AND p.vkey='pass' FOR UPDATE`).Scan(&storedUser, &hash)
		if err != nil {
			return err
		}
		if !sess.matches(storedUser, hash) {
			return userError("管理员凭据已变更，请重新登录")
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(current)) != nil {
			return userError("当前密码错误")
		}
		// Rotate the hash even on rename so reverting the name cannot revive old sessions.
		updated, err := bcrypt.GenerateFromPassword([]byte(next), adminPasswordCost)
		if err != nil {
			return err
		}
		if err := setSettings(ctx, tx, map[string]string{"user": user, "pass": string(updated)}); err != nil {
			return err
		}
		return loginSucceeded(ctx, tx, saved)
	})
	if err != nil {
		return err
	}
	// Replace the renewal emitted by validSession with the deletion cookie.
	w.Header().Del("Set-Cookie")
	a.clearSession(w, r)
	writeJSON(w, http.StatusOK, response(1, "管理员凭据已更新，请重新登录", nil))
	return nil
}

func (a *App) login(w http.ResponseWriter, r *http.Request) error {
	if requestIsAjax(r) {
		if r.Method != "POST" {
			writeJSON(w, 405, response(-1, "登录仅支持 POST", nil))
			return nil
		}
		m, err := parameters(r, "user", "pass")
		if err != nil {
			return userError("登录参数格式错误")
		}
		user, password := m["user"], m["pass"]
		if _, ok := m["user"]; !ok {
			return userError("登录参数格式错误")
		}
		if _, ok := m["pass"]; !ok {
			return userError("登录参数格式错误")
		}
		if len(user) > 32 || len(password) > 72 || !validText(password) {
			return userError("登录参数格式错误")
		}
		if user == "" || user == "0" {
			return userError("账号不能为空")
		}
		if password == "" || password == "0" {
			return userError("密码不能为空")
		}
		if !regexp.MustCompile(`^[A-Za-z0-9]+$`).MatchString(user) {
			return userError("账号格式错误")
		}
		saved, err := a.Store.reserveLogin(r.Context(), user, a.clientIP(r))
		if err != nil {
			return handleLoginLimit(w, err)
		}
		cfg, err := getSettings(r.Context(), a.Store.Pool, "user", "pass")
		if err != nil {
			return err
		}
		if cfg["user"] == nil || cfg["pass"] == nil {
			return userError("后台管理员凭据缺失，请联系部署人员检查数据库")
		}
		storedUser, storedPass := textSetting(cfg, "user", ""), textSetting(cfg, "pass", "")
		matches := bcrypt.CompareHashAndPassword([]byte(storedPass), []byte(password)) == nil
		if !equal(storedUser, user) || !matches {
			return userError("账号或密码错误")
		}
		if err = loginSucceeded(r.Context(), a.Store.Pool, saved); err != nil {
			return err
		}
		if err = a.newSession(w, r, user, storedPass); err != nil {
			return err
		}
		writeJSON(w, 200, ok())
		return nil
	}
	params, err := parameters(r)
	if err != nil {
		return err
	}
	if params["logout"] == "1" {
		a.clearSession(w, r)
	} else {
		sess, err := a.validSession(r.Context(), w, r)
		if err != nil {
			return err
		}
		if sess != nil {
			http.Redirect(w, r, a.Store.Config.AdminPath+"/panel", 302)
			return nil
		}
	}
	return a.adminPage(w, r, "public/admin/login.html", nil)
}
