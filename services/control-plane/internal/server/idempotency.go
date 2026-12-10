package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// recorder captures the response so it can be replayed for a repeated Idempotency-Key.
type recorder struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (r *recorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = 200
	}
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}

// withIdempotency implements Idempotency-Key semantics for JSON mutations (PRD §9):
// same key + same body => stored response is replayed; same key + different body => 422.
func (s *Server) withIdempotency(c *rc, fn handler) error {
	key := c.r.Header.Get("Idempotency-Key")
	m := c.r.Method
	if key == "" || c.tenantID == "" || (m != http.MethodPost && m != http.MethodPut && m != http.MethodPatch && m != http.MethodDelete) ||
		strings.HasPrefix(c.r.Header.Get("Content-Type"), "multipart/") {
		return fn(c)
	}
	if len(key) > 128 {
		return badRequest("Idempotency-Key too long")
	}
	body, err := io.ReadAll(io.LimitReader(c.r.Body, 2<<20))
	if err != nil {
		return badRequest("could not read body")
	}
	c.r.Body = io.NopCloser(bytes.NewReader(body))
	h := hashBody(append([]byte(m+" "+c.r.URL.Path+"\n"), body...))
	var inserted bool
	var prevHash string
	var prevStatus int
	var prevResp []byte
	err = c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `INSERT INTO idempotency_keys(tenant_id, key, user_id, method, path, request_hash, status_code, response)
			VALUES ($1,$2,$3,$4,$5,$6,0,'null') ON CONFLICT DO NOTHING`, c.tenantID, key, c.user.ID, m, c.r.URL.Path, h)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			inserted = true
			return nil
		}
		return tx.QueryRow(c.ctx, `SELECT request_hash, status_code, response::text FROM idempotency_keys WHERE tenant_id=$1 AND key=$2`,
			c.tenantID, key).Scan(&prevHash, &prevStatus, &prevResp)
	})
	if err != nil {
		return err
	}
	if !inserted {
		if prevHash != h {
			return unprocessable("idempotency_key_reused", "Idempotency-Key was used with a different request", nil)
		}
		if prevStatus == 0 {
			return conflict("request_in_progress", "a request with this Idempotency-Key is still in progress")
		}
		c.w.Header().Set("Idempotent-Replayed", "true")
		writeJSON(c.w, prevStatus, json.RawMessage(prevResp))
		return nil
	}
	rec := &recorder{ResponseWriter: c.w}
	c.w = rec
	herr := fn(c)
	if herr != nil {
		// Errors are not cached: the client may retry with the same key after fixing transient issues.
		_ = c.tx(s, func(tx pgx.Tx) error {
			_, err := tx.Exec(c.ctx, `DELETE FROM idempotency_keys WHERE tenant_id=$1 AND key=$2`, c.tenantID, key)
			return err
		})
		c.w = rec.ResponseWriter
		return herr
	}
	resp := rec.buf.Bytes()
	if !json.Valid(resp) {
		resp = []byte("null")
	}
	_ = c.tx(s, func(tx pgx.Tx) error {
		_, err := tx.Exec(c.ctx, `UPDATE idempotency_keys SET status_code=$3, response=$4 WHERE tenant_id=$1 AND key=$2`,
			c.tenantID, key, rec.status, resp)
		return err
	})
	return nil
}
