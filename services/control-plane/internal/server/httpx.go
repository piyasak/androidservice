package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
)

// APIError is the structured error returned to clients.
type APIError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

func errf(status int, code, format string, a ...any) *APIError {
	return &APIError{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

var (
	errNotFound     = errf(http.StatusNotFound, "not_found", "resource not found")
	errUnauthorized = errf(http.StatusUnauthorized, "unauthenticated", "authentication required")
)

func badRequest(format string, a ...any) *APIError {
	return errf(http.StatusBadRequest, "invalid_request", format, a...)
}

func forbidden(msg string) *APIError { return errf(http.StatusForbidden, "forbidden", "%s", msg) }

func conflict(code, format string, a ...any) *APIError {
	return errf(http.StatusConflict, code, format, a...)
}

func unprocessable(code, msg string, details any) *APIError {
	return &APIError{Status: http.StatusUnprocessableEntity, Code: code, Message: msg, Details: details}
}

// mapErr converts arbitrary errors to API errors without leaking internals.
func mapErr(err error) *APIError {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case dbx.NoRows(err):
		return errNotFound
	case dbx.IsUniqueViolation(err):
		return conflict("already_exists", "a resource with these unique fields already exists")
	case dbx.IsForeignKeyViolation(err):
		return badRequest("referenced resource does not exist")
	case dbx.IsCheckViolation(err):
		return badRequest("value violates a constraint")
	case errors.Is(err, adapters.ErrUnsupported):
		return unprocessable("unsupported_operation", err.Error(), nil)
	case errors.Is(err, context.DeadlineExceeded):
		return errf(http.StatusGatewayTimeout, "timeout", "operation timed out")
	}
	return errf(http.StatusInternalServerError, "internal", "internal error")
}

type ctxKey int

const (
	keyRequestID ctxKey = iota
)

func requestID(ctx context.Context) string {
	v, _ := ctx.Value(keyRequestID).(string)
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if raw, ok := v.(json.RawMessage); ok {
		_, _ = w.Write(raw)
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	ae := mapErr(err)
	if ae.Status >= 500 {
		slog.Error("request failed", "request_id", requestID(r.Context()), "path", r.URL.Path, "err", err)
	}
	writeJSON(w, ae.Status, map[string]any{"error": map[string]any{
		"code": ae.Code, "message": ae.Message, "details": ae.Details, "request_id": requestID(r.Context()),
	}})
}

// decode reads a JSON body strictly with a size limit.
func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return badRequest("request body required")
		}
		return badRequest("invalid JSON body: %v", err)
	}
	return nil
}

// page is cursor pagination input.
type page struct {
	Limit int
	TS    time.Time
	ID    string
	Has   bool
}

func parsePage(r *http.Request) (page, error) {
	p := page{Limit: 50}
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 500 {
			return p, badRequest("limit must be 1..500")
		}
		p.Limit = n
	}
	if c := r.URL.Query().Get("cursor"); c != "" {
		b, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil {
			return p, badRequest("invalid cursor")
		}
		ts, id, ok := strings.Cut(string(b), "|")
		n, err := strconv.ParseInt(ts, 10, 64)
		if !ok || err != nil {
			return p, badRequest("invalid cursor")
		}
		p.TS, p.ID, p.Has = time.Unix(0, n).UTC(), id, true
	}
	return p, nil
}

// listJSON runs base (which must expose id and created_at) with keyset pagination and returns
// {"items": [...], "next_cursor": "..."}.
func listJSON(ctx context.Context, tx pgx.Tx, p page, base string, args ...any) (map[string]any, error) {
	q := "SELECT id::text, created_at, row_to_json(q)::text FROM (" + base + ") q"
	if p.Has {
		args = append(args, p.TS, p.ID)
		q += fmt.Sprintf(" WHERE (q.created_at, q.id::text) < ($%d, $%d)", len(args)-1, len(args))
	}
	q += fmt.Sprintf(" ORDER BY q.created_at DESC, q.id::text DESC LIMIT %d", p.Limit+1)
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	var lastID string
	var lastTS time.Time
	more := false
	for rows.Next() {
		var id, js string
		var ts time.Time
		if err := rows.Scan(&id, &ts, &js); err != nil {
			return nil, err
		}
		if len(items) == p.Limit {
			more = true
			break
		}
		items = append(items, json.RawMessage(js))
		lastID, lastTS = id, ts
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]any{"items": items, "next_cursor": nil}
	if more {
		out["next_cursor"] = base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s", lastTS.UnixNano(), lastID)))
	}
	return out, nil
}

// oneJSON returns a single row as JSON.
func oneJSON(ctx context.Context, tx pgx.Tx, base string, args ...any) (json.RawMessage, error) {
	var js string
	if err := tx.QueryRow(ctx, "SELECT row_to_json(q)::text FROM ("+base+") q", args...).Scan(&js); err != nil {
		return nil, err
	}
	return json.RawMessage(js), nil
}

// allJSON returns every row of base as a JSON array.
func allJSON(ctx context.Context, tx pgx.Tx, base string, args ...any) (json.RawMessage, error) {
	var js string
	if err := tx.QueryRow(ctx, "SELECT coalesce(json_agg(q), '[]'::json)::text FROM ("+base+") q", args...).Scan(&js); err != nil {
		return nil, err
	}
	return json.RawMessage(js), nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

func limitBody(w http.ResponseWriter, r *http.Request, n int64) io.ReadCloser {
	return http.MaxBytesReader(w, r.Body, n)
}
