package govmq

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"
)

// These results execute the original AdminAuthService with a fixed clock and
// synthetic Session/Setting facades. Its clear() revokes all four auth fields.
func TestPHPSessionValidationAndPermanentRevocation(t *testing.T) {
	a := integrationApp(t)
	_, originalSession := sessionBoundaryLogin(t, a)
	ctx := context.Background()
	settings, err := getSettings(ctx, a.Store.Pool, "user", "pass")
	if err != nil {
		t.Fatal(err)
	}
	original := map[string]string{"user": *settings["user"], "pass": *settings["pass"]}
	raw, err := os.ReadFile("testdata/php-session-validity.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Change           string
		Since                  json.RawMessage
		User, Credentials      json.RawMessage
		Valid, Cleared, Throws bool
		RestoredValid          bool `json:"restored_valid"`
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for i, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			if err := setSettings(ctx, a.Store.Pool, original); err != nil {
				t.Fatal(err)
			}
			id := fmt.Sprintf("%064x", i+1)
			cookie := &http.Cookie{Name: "PHPSESSID", Value: id}
			row := map[string]any{"User": originalSession.User, "Credentials": originalSession.Credentials, "CSRF": "synthetic-csrf"}
			if len(f.Since) != 0 {
				since := f.Since
				// Shift only ordinary clock values; keep extreme and malformed
				// persisted values unchanged instead of overflowing in the test.
				if value, err := strconv.ParseInt(string(since), 10, 64); err == nil && value > 1799900000 && value < 1800100000 {
					since = json.RawMessage(strconv.FormatInt(time.Now().Unix()+value-1800000000, 10))
				}
				row["Since"] = since
			}
			if len(f.User) != 0 {
				row["User"] = f.User
			}
			if len(f.Credentials) != 0 {
				row["Credentials"] = f.Credentials
			}
			stored, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(a.sessionPath(id), stored, 0600); err != nil {
				t.Fatal(err)
			}
			if f.Change != "" {
				if err := setSettings(ctx, a.Store.Pool, map[string]string{f.Change: "synthetic-changed"}); err != nil {
					t.Fatal(err)
				}
			}
			if f.Throws {
				failed, cancel := context.WithCancel(ctx)
				cancel()
				r := httptest.NewRequest("GET", "/admin/index/getSettings", nil).WithContext(failed)
				r.AddCookie(cookie)
				s, err := a.validSession(failed, httptest.NewRecorder(), r)
				if err == nil || s != nil {
					t.Fatal("database failure did not fail authentication", err)
				}
			} else {
				w := requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, "")
				want := http.StatusUnauthorized
				if f.Valid {
					want = http.StatusOK
				}
				if w.Code != want {
					t.Fatalf("session validation differs from PHP: status=%d want=%d", w.Code, want)
				}
			}
			remaining, err := os.ReadFile(a.sessionPath(id))
			if f.Cleared {
				if !os.IsNotExist(err) {
					t.Fatal("rejected session retained authentication", err)
				}
			} else if err != nil || string(remaining) != string(stored) {
				t.Fatal("valid session or database failure changed authentication", err)
			}
			if err := setSettings(ctx, a.Store.Pool, original); err != nil {
				t.Fatal(err)
			}
			w := requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, "")
			want := http.StatusUnauthorized
			if f.RestoredValid {
				want = http.StatusOK
			}
			if w.Code != want {
				t.Fatal("restoring credentials revived a revoked session", w.Code, want)
			}
		})
	}
}

func TestIdleExpiredSessionCannotBeRevived(t *testing.T) {
	a := integrationApp(t)
	cookie, before := sessionBoundaryLogin(t, a)
	path := a.sessionPath(cookie.Value)
	old := time.Now().Add(-sessionLifetime - time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if w := requestTest(a, "GET", "/admin/index/getSettings", nil, cookie, ""); w.Code != http.StatusUnauthorized {
		t.Fatal("idle session was accepted", w.Code)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("expired session retained authentication", err)
	}
	before.CSRF = ""
	r := httptest.NewRequest("GET", "/ahtai/panel", nil)
	r.AddCookie(cookie)
	if token, err := a.sessionCSRF(r, &before); err == nil || token != "" {
		t.Fatal("CSRF recovery revived an expired session", err)
	}
}
