package govmq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/jackc/pgx/v5/pgconn"
)

var sqlStatePattern = regexp.MustCompile(`^[0-9A-Z]{5}$`)

func ensureRequestID(w http.ResponseWriter) string {
	id := w.Header().Get("X-Request-ID")
	if id == "" {
		id = randomHex(12)
		w.Header().Set("X-Request-ID", id)
	}
	return id
}

// Classify failures without serializing Error(): driver details, filesystem
// paths and request values may contain secrets or merchant information.
func logDiagnostic(id, route, stage string, err error, includeStack bool) {
	entry := map[string]any{"event": stage, "route": route, "error_kind": "internal", "error_type": fmt.Sprintf("%T", err)}
	if id != "" {
		entry["request_id"] = id
	}
	var pg *pgconn.PgError
	var file *fs.PathError
	var network *net.OpError
	switch {
	case errors.As(err, &pg):
		entry["error_kind"] = "database"
		if sqlStatePattern.MatchString(pg.Code) {
			entry["sqlstate"] = pg.Code
		}
	case errors.Is(err, context.DeadlineExceeded):
		entry["error_kind"] = "timeout"
	case errors.Is(err, context.Canceled):
		entry["error_kind"] = "canceled"
	case errors.As(err, &file):
		entry["error_kind"] = "filesystem"
		if errors.Is(err, fs.ErrPermission) {
			entry["error_kind"] = "filesystem_permission"
		}
	case errors.As(err, &network):
		entry["error_kind"] = "network"
	}
	if includeStack {
		pcs := make([]uintptr, 16)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
		stack := []map[string]any{}
		for {
			frame, more := frames.Next()
			stack = append(stack, map[string]any{"function": frame.Function, "file": filepath.Base(frame.File), "line": frame.Line})
			if !more {
				break
			}
		}
		entry["stack"] = stack
	}
	raw, _ := json.Marshal(entry)
	log.Printf("[govmq] %s", raw)
}

// LogDiagnostic is for fixed operation names from CLI/worker code.
func LogDiagnostic(operation string, err error) {
	logDiagnostic("", "worker", operation, err, false)
}
