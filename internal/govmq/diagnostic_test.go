package govmq

import (
	"bytes"
	"errors"
	"io/fs"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	assets "govmq"
)

func TestDiagnosticLogsExcludeDriverAndFilesystemSecrets(t *testing.T) {
	var output bytes.Buffer
	before := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(before) })
	logDiagnostic("test-request-id", "/appPush", "request_failed", &pgconn.PgError{Code: "23505", Message: "password=private-secret", Detail: "merchant-private-order"}, true)
	logDiagnostic("test-request-id", "admin_page", "request_failed", &fs.PathError{Op: "open", Path: "private-path", Err: fs.ErrPermission}, false)
	got := output.String()
	for _, secret := range []string{"private-secret", "merchant-private-order", "private-path"} {
		if strings.Contains(got, secret) {
			t.Fatal("diagnostic leaked sensitive values")
		}
	}
	for _, field := range []string{"23505", "test-request-id", "filesystem_permission", "stack"} {
		if !strings.Contains(got, field) {
			t.Fatal("diagnostic omitted safe context", field)
		}
	}
	w := httptest.NewRecorder()
	apiError(w, errors.New("private-secret"))
	if strings.Contains(w.Body.String(), "private-secret") || !strings.Contains(w.Body.String(), w.Header().Get("X-Request-ID")) {
		t.Fatal("public failure did not redact or correlate")
	}
}

func TestPublicDebugFailureKeepsSecretsPrivate(t *testing.T) {
	a, err := NewApp(&Store{Config: Config{ShowError: true, AdminPath: "/ahtai"}}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/healthz", strings.NewReader("_method[]=bad"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Request-ID", "attacker-controlled-id")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 405 || strings.Contains(w.Body.String(), "_method") || w.Header().Get("X-Request-ID") == "attacker-controlled-id" {
		t.Fatal("debug response leaked or trusted client identifier", w.Code)
	}
}
