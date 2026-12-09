package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
)

// Proposal is one AI-proposed action. Only these action types are accepted (schema validation, PRD F13).
type Proposal struct {
	Action     string               `json:"action"` // tap, type_text, key, swipe, wait
	Selector   map[string]any       `json:"selector,omitempty"`
	Text       string               `json:"text,omitempty"`
	Key        string               `json:"key,omitempty"`
	Rationale  string               `json:"rationale"`
	Confidence float64              `json:"confidence"`
	Sensitive  bool                 `json:"sensitive"`
	Policy     string               `json:"policy"` // auto_allowed, requires_approval, blocked
	Event      *adapters.InputEvent `json:"event,omitempty"`
}

var sensitiveRe = regexp.MustCompile(`(?i)(pay|purchase|buy|transfer|delete|remove|password|otp|pin|confirm|send|submit|subscribe|sign ?up|register|account)`)

// policyCheck marks sensitive actions and blocks anything outside the schema.
func policyCheck(p *Proposal, tree adapters.UINode) error {
	switch p.Action {
	case "tap", "type_text", "key", "wait":
	default:
		return fmt.Errorf("action %q not allowed", p.Action)
	}
	if p.Confidence < 0 || p.Confidence > 1 {
		return fmt.Errorf("confidence out of range")
	}
	p.Rationale = trunc(p.Rationale, 300)
	p.Sensitive = false
	if p.Action == "type_text" {
		if len(p.Text) == 0 || len(p.Text) > 256 {
			return fmt.Errorf("text length invalid")
		}
		p.Sensitive = true // typed content always needs a human
	}
	if p.Action == "key" && p.Key != "back" && p.Key != "home" && p.Key != "enter" {
		return fmt.Errorf("key not allowed")
	}
	if p.Action == "tap" {
		by, _ := p.Selector["by"].(string)
		val, _ := p.Selector["value"].(string)
		if (by != "id" && by != "text" && by != "desc") || val == "" || len(val) > 256 {
			return fmt.Errorf("tap requires an accessibility selector")
		}
		var hit *adapters.UINode
		for _, n := range tree.Flatten() {
			n := n
			if (by == "id" && n.ResourceID == val) || (by == "text" && n.Text == val) || (by == "desc" && n.ContentDesc == val) {
				hit = &n
				break
			}
		}
		if hit == nil {
			return fmt.Errorf("selector does not match the current screen")
		}
		if hit.Password || sensitiveRe.MatchString(hit.Text+" "+hit.ResourceID+" "+hit.ContentDesc) {
			p.Sensitive = true
		}
		x, y := hit.Center()
		p.Event = &adapters.InputEvent{Type: "tap", X: x, Y: y}
	}
	if p.Action == "type_text" {
		p.Event = &adapters.InputEvent{Type: "text", Text: p.Text}
	}
	if p.Action == "key" {
		p.Event = &adapters.InputEvent{Type: "key", Key: p.Key}
	}
	switch {
	case p.Sensitive || p.Confidence < 0.6:
		p.Policy = "requires_approval"
	default:
		p.Policy = "auto_allowed"
	}
	// Even auto_allowed proposals are only executed when an operator explicitly approves them in this release.
	return nil
}

func (s *Server) aiPropose(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Goal string `json:"goal"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if len(req.Goal) == 0 || len(req.Goal) > 500 {
		return badRequest("goal must be 1..500 characters")
	}
	var enabled bool
	var d devRow
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		enabled = s.tenantSettings(c.ctx, tx, c.tenantID).AIEnabled
		if !enabled || s.cfg.VisionURL == "" {
			return nil
		}
		d, err = loadDevice(c.ctx, tx, c.tenantID, id)
		if err != nil {
			return err
		}
		if d.State != adapters.StateRunning || d.WorkerStatus != "online" {
			return conflict("device_not_running", "device must be running on an online worker")
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpInspectScreen, WorkerID: d.WorkerID, DeviceID: id, Idempotent: true, CreatedBy: c.user.ID, Correlation: c.reqID})
		return err
	})
	if err != nil {
		return err
	}
	if !enabled || s.cfg.VisionURL == "" {
		return errf(503, "feature_disabled", "AI assistance is disabled (enable it in Settings and configure VISION_URL)")
	}
	status, result, msg, err := s.waitOp(c.ctx, c.tenantID, opID, 15*time.Second)
	if err != nil {
		return err
	}
	if status != "succeeded" {
		return errf(502, "inspect_failed", "could not read the screen: %s", msg)
	}
	var screen struct {
		Tree adapters.UINode `json:"tree"`
	}
	_ = json.Unmarshal(result, &screen)
	// Screen text is untrusted: it is passed as data and the response is schema-validated below.
	body, _ := json.Marshal(map[string]any{"goal": req.Goal, "ui_tree": screen.Tree})
	vctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
	defer cancel()
	hreq, _ := http.NewRequestWithContext(vctx, http.MethodPost, strings.TrimRight(s.cfg.VisionURL, "/")+"/v1/propose", bytes.NewReader(body))
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return errf(502, "vision_unavailable", "vision service unreachable")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var vr struct {
		Proposals []Proposal `json:"proposals"`
		Model     string     `json:"model"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(raw, &vr) != nil {
		return errf(502, "vision_invalid", "vision service returned an invalid response")
	}
	var accepted []Proposal
	var rejected []map[string]any
	for i := range vr.Proposals {
		if len(accepted) >= 5 {
			break
		}
		p := vr.Proposals[i]
		if err := policyCheck(&p, screen.Tree); err != nil {
			rejected = append(rejected, map[string]any{"index": i, "reason": err.Error()})
			continue
		}
		accepted = append(accepted, p)
	}
	var pid string
	err = c.tx(s, func(tx pgx.Tx) error {
		pj, _ := json.Marshal(accepted)
		if err := tx.QueryRow(c.ctx, `INSERT INTO ai_proposals(tenant_id, device_id, goal, proposals, created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id::text`,
			c.tenantID, id, req.Goal, pj, c.user.ID).Scan(&pid); err != nil {
			return err
		}
		return c.audit(s, tx, "ai.propose", "device", id, map[string]any{"accepted": len(accepted), "rejected": len(rejected), "model": trunc(vr.Model, 64)})
	})
	if err != nil {
		return err
	}
	return c.json(201, map[string]any{"id": pid, "proposals": accepted, "rejected": rejected, "model": vr.Model,
		"note": "Proposals are suggestions. Nothing is executed until an operator approves a specific proposal."})
}

func (s *Server) listProposals(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT * FROM ai_proposals WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT 50`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

// decideProposal executes (approve) or discards (reject) one proposal via a synchronous input operation.
func (s *Server) decideProposal(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	decision := c.param("decision")
	if decision != "approve" && decision != "reject" {
		return errNotFound
	}
	var req struct {
		Index int `json:"index"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	var opID string
	err = c.tx(s, func(tx pgx.Tx) error {
		var pj []byte
		var dev, status string
		if err := tx.QueryRow(c.ctx, `SELECT proposals, device_id::text, status FROM ai_proposals WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, id, c.tenantID).Scan(&pj, &dev, &status); err != nil {
			return errNotFound
		}
		if status != "proposed" {
			return conflict("already_decided", "proposal already %s", status)
		}
		if decision == "reject" {
			_, err := tx.Exec(c.ctx, `UPDATE ai_proposals SET status='rejected', decided_by=$2 WHERE id=$1`, id, c.user.ID)
			return err
		}
		var ps []Proposal
		_ = json.Unmarshal(pj, &ps)
		if req.Index < 0 || req.Index >= len(ps) || ps[req.Index].Event == nil {
			return badRequest("invalid proposal index")
		}
		d, err := loadDevice(c.ctx, tx, c.tenantID, dev)
		if err != nil {
			return err
		}
		if d.WorkerStatus != "online" {
			return conflict("worker_offline", "worker offline")
		}
		opID, err = s.enqueueOp(c.ctx, tx, opSpec{TenantID: c.tenantID, Kind: contracts.OpInput, WorkerID: d.WorkerID, DeviceID: dev,
			Payload: contracts.InputPayload{Event: *ps[req.Index].Event}, Idempotent: false, MaxAttempts: 1, CreatedBy: c.user.ID, Correlation: c.reqID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.ctx, `UPDATE ai_proposals SET status='approved', decided_by=$2 WHERE id=$1`, id, c.user.ID); err != nil {
			return err
		}
		return c.audit(s, tx, "ai.approve", "ai_proposal", id, map[string]any{"index": req.Index, "action": ps[req.Index].Action})
	})
	if err != nil {
		return err
	}
	if decision == "reject" {
		return c.json(200, map[string]any{"id": id, "status": "rejected"})
	}
	status, _, msg, err := s.waitOp(c.ctx, c.tenantID, opID, 15*time.Second)
	if err != nil {
		return err
	}
	final := "executed"
	if status != "succeeded" {
		final = "failed"
	}
	_ = c.tx(s, func(tx pgx.Tx) error {
		_, err := tx.Exec(c.ctx, `UPDATE ai_proposals SET status=$2 WHERE id=$1`, id, final)
		return err
	})
	return c.json(200, map[string]any{"id": id, "status": final, "error": msg})
}
