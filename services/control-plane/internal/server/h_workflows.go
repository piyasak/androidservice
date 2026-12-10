package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
)

func (s *Server) nodeTypes(c *rc) error {
	return c.json(200, map[string]any{"items": workflow.NodeSpecs(), "limits": map[string]int{
		"max_nodes": workflow.MaxNodes, "max_loop_iterations": workflow.MaxLoopIterations, "max_delay_ms": workflow.MaxDelayMS,
		"max_retry_attempts": workflow.MaxRetryAttempts, "max_step_budget": workflow.MaxStepBudget}})
}

func (s *Server) listWorkflows(c *rc) error {
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := allJSON(c.ctx, tx, `SELECT w.id, w.name, w.description, w.created_at, w.updated_at,
			(SELECT max(version) FROM workflow_versions v WHERE v.workflow_id=w.id) AS latest_version,
			(SELECT max(version) FROM workflow_versions v WHERE v.workflow_id=w.id AND v.status='published') AS published_version,
			(SELECT count(*) FROM runs r WHERE r.workflow_id=w.id) AS run_count
			FROM workflows w WHERE w.tenant_id=$1 AND w.archived_at IS NULL ORDER BY w.name`, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, map[string]any{"items": js})
	})
}

func defaultGraph() workflow.Graph {
	return workflow.Graph{SchemaVersion: 1, Nodes: []workflow.Node{{ID: "start", Type: "trigger_manual", Position: &workflow.Position{}}}, Edges: []workflow.Edge{}}
}

func (s *Server) createWorkflow(c *rc) error {
	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Graph       json.RawMessage `json:"graph"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	g := defaultGraph()
	if len(req.Graph) > 0 {
		var err error
		if g, err = workflow.Parse(req.Graph); err != nil {
			return badRequest("%v", err)
		}
	}
	return c.tx(s, func(tx pgx.Tx) error {
		id, err := s.insertWorkflow(c.ctx, tx, c.tenantID, c.user.ID, req.Name, trunc(req.Description, 1000), g)
		if err != nil {
			return err
		}
		_ = c.audit(s, tx, "workflow.create", "workflow", id, map[string]any{"name": req.Name})
		return c.json(201, map[string]any{"id": id, "version": 1, "issues": workflow.Validate(g)})
	})
}

func (s *Server) insertWorkflow(ctx context.Context, tx pgx.Tx, tenantID, userID, name, desc string, g workflow.Graph) (string, error) {
	var id string
	var uid any
	if isUUID(userID) {
		uid = userID
	}
	if err := tx.QueryRow(ctx, `INSERT INTO workflows(tenant_id,name,description,created_by) VALUES ($1,$2,$3,$4) RETURNING id::text`, tenantID, name, desc, uid).Scan(&id); err != nil {
		return "", err
	}
	gj, _ := json.Marshal(g)
	_, err := tx.Exec(ctx, `INSERT INTO workflow_versions(tenant_id, workflow_id, version, graph, checksum, created_by) VALUES ($1,$2,1,$3,$4,$5)`,
		tenantID, id, gj, workflow.Checksum(g), uid)
	return id, err
}

func (s *Server) getWorkflow(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT w.id, w.name, w.description, w.created_at, w.updated_at,
			(SELECT max(version) FROM workflow_versions v WHERE v.workflow_id=w.id) AS latest_version,
			(SELECT max(version) FROM workflow_versions v WHERE v.workflow_id=w.id AND v.status='published') AS published_version,
			(SELECT coalesce(json_agg(json_build_object('id',v.id,'version',v.version,'status',v.status,'checksum',v.checksum,'created_at',v.created_at,'published_at',v.published_at) ORDER BY v.version DESC), '[]')
				FROM workflow_versions v WHERE v.workflow_id=w.id) AS versions,
			(SELECT row_to_json(x) FROM (SELECT v.version, v.status, v.graph FROM workflow_versions v WHERE v.workflow_id=w.id ORDER BY v.version DESC LIMIT 1) x) AS latest
			FROM workflows w WHERE w.id=$1 AND w.tenant_id=$2 AND w.archived_at IS NULL`, id, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

func (s *Server) getWorkflowVersion(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	v, err := strconv.Atoi(c.param("version"))
	if err != nil {
		return errNotFound
	}
	return c.tx(s, func(tx pgx.Tx) error {
		js, err := oneJSON(c.ctx, tx, `SELECT id, workflow_id, version, status, graph, checksum, created_at, published_at FROM workflow_versions WHERE workflow_id=$1 AND version=$2 AND tenant_id=$3`, id, v, c.tenantID)
		if err != nil {
			return err
		}
		return c.json(200, js)
	})
}

func (s *Server) validateWorkflow(c *rc) error {
	var req struct {
		Graph json.RawMessage `json:"graph"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	g, err := workflow.Parse(req.Graph)
	if err != nil {
		return c.json(200, map[string]any{"valid": false, "issues": []workflow.Issue{{Message: err.Error()}}})
	}
	var issues []workflow.Issue
	err = c.tx(s, func(tx pgx.Tx) error {
		issues = append(workflow.Validate(g), s.tenantGraphIssues(c.ctx, tx, c.tenantID, g)...)
		return nil
	})
	if err != nil {
		return err
	}
	return c.json(200, map[string]any{"valid": len(issues) == 0, "issues": issues})
}

// tenantGraphIssues checks references to tenant resources: approved apps, secrets, integrations.
func (s *Server) tenantGraphIssues(ctx context.Context, tx pgx.Tx, tenantID string, g workflow.Graph) []workflow.Issue {
	var out []workflow.Issue
	for _, n := range g.Nodes {
		switch n.Type {
		case "open_app", "stop_app":
			pkg, _ := n.Params["package"].(string)
			var ok bool
			_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM apps WHERE tenant_id=$1 AND package_name=$2 AND approved)`, tenantID, pkg).Scan(&ok)
			if !ok {
				out = append(out, workflow.Issue{NodeID: n.ID, Field: "package", Message: "no approved app with this package name"})
			}
		case "type_secret":
			name, _ := n.Params["secret"].(string)
			var ok bool
			_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM secret_refs WHERE tenant_id=$1 AND name=$2)`, tenantID, name).Scan(&ok)
			if !ok {
				out = append(out, workflow.Issue{NodeID: n.ID, Field: "secret", Message: "secret reference does not exist"})
			}
		case "http_request":
			name, _ := n.Params["integration"].(string)
			var ok bool
			_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM http_integrations WHERE tenant_id=$1 AND name=$2)`, tenantID, name).Scan(&ok)
			if !ok {
				out = append(out, workflow.Issue{NodeID: n.ID, Field: "integration", Message: "approved integration does not exist"})
			}
		case "tap", "wait_for", "assert", "condition":
			if sel, err := workflow.ParseSelector(n.Params["selector"]); err == nil && sel.By == "image" {
				out = append(out, workflow.Issue{NodeID: n.ID, Field: "selector", Message: "image selectors are not supported by any enabled engine yet"})
			}
		}
	}
	return out
}

func (s *Server) saveDraft(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	var req struct {
		Graph json.RawMessage `json:"graph"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	g, err := workflow.Parse(req.Graph)
	if err != nil {
		return badRequest("%v", err)
	}
	gj, _ := json.Marshal(g)
	return c.tx(s, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM workflows WHERE id=$1 AND tenant_id=$2 AND archived_at IS NULL)`, id, c.tenantID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errNotFound
		}
		var ver int
		var status string
		if err := tx.QueryRow(c.ctx, `SELECT version, status FROM workflow_versions WHERE workflow_id=$1 ORDER BY version DESC LIMIT 1 FOR UPDATE`, id).Scan(&ver, &status); err != nil {
			return err
		}
		if status == "published" {
			ver++
			if _, err := tx.Exec(c.ctx, `INSERT INTO workflow_versions(tenant_id, workflow_id, version, graph, checksum, created_by) VALUES ($1,$2,$3,$4,$5,$6)`,
				c.tenantID, id, ver, gj, workflow.Checksum(g), c.user.ID); err != nil {
				return err
			}
		} else if _, err := tx.Exec(c.ctx, `UPDATE workflow_versions SET graph=$3, checksum=$4 WHERE workflow_id=$1 AND version=$2`, id, ver, gj, workflow.Checksum(g)); err != nil {
			return err
		}
		_, _ = tx.Exec(c.ctx, `UPDATE workflows SET updated_at=now() WHERE id=$1`, id)
		issues := append(workflow.Validate(g), s.tenantGraphIssues(c.ctx, tx, c.tenantID, g)...)
		_ = c.audit(s, tx, "workflow.draft", "workflow", id, map[string]any{"version": ver})
		return c.json(200, map[string]any{"version": ver, "status": "draft", "valid": len(issues) == 0, "issues": issues})
	})
}

func (s *Server) publishVersion(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	v, err := strconv.Atoi(c.param("version"))
	if err != nil {
		return errNotFound
	}
	return c.tx(s, func(tx pgx.Tx) error {
		var gj []byte
		var status string
		if err := tx.QueryRow(c.ctx, `SELECT graph, status FROM workflow_versions WHERE workflow_id=$1 AND version=$2 AND tenant_id=$3 FOR UPDATE`, id, v, c.tenantID).Scan(&gj, &status); err != nil {
			return errNotFound
		}
		if status == "published" {
			return c.json(200, map[string]any{"version": v, "status": "published", "note": "already published"})
		}
		g, err := workflow.Parse(gj)
		if err != nil {
			return err
		}
		issues := append(workflow.Validate(g), s.tenantGraphIssues(c.ctx, tx, c.tenantID, g)...)
		if len(issues) > 0 {
			return unprocessable("invalid_workflow", "workflow version does not validate", issues)
		}
		if _, err := tx.Exec(c.ctx, `UPDATE workflow_versions SET status='published', published_at=now() WHERE workflow_id=$1 AND version=$2`, id, v); err != nil {
			return err
		}
		_ = c.audit(s, tx, "workflow.publish", "workflow", id, map[string]any{"version": v})
		return c.json(200, map[string]any{"version": v, "status": "published"})
	})
}

func (s *Server) archiveWorkflow(c *rc) error {
	id, err := c.uuidParam("id")
	if err != nil {
		return err
	}
	return c.tx(s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(c.ctx, `UPDATE workflows SET archived_at=now(), name=name||' (archived '||to_char(now(),'YYYYMMDDHH24MISS')||')' WHERE id=$1 AND tenant_id=$2 AND archived_at IS NULL`, id, c.tenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		_, _ = tx.Exec(c.ctx, `UPDATE schedules SET enabled=false WHERE workflow_id=$1`, id)
		_ = c.audit(s, tx, "workflow.archive", "workflow", id, nil)
		c.w.WriteHeader(204)
		return nil
	})
}

// workflowFromRecording converts recorded steps (already redacted by the worker) into a draft workflow.
func (s *Server) workflowFromRecording(c *rc) error {
	var req struct {
		Name    string                   `json:"name"`
		Package string                   `json:"package"`
		Steps   []contracts.RecordedStep `json:"steps"`
	}
	if err := decode(c.r, &req); err != nil {
		return err
	}
	if err := validName(req.Name); err != nil {
		return err
	}
	if len(req.Steps) == 0 || len(req.Steps) > workflow.MaxNodes-5 {
		return badRequest("1..%d recorded steps required", workflow.MaxNodes-5)
	}
	g := workflow.Graph{SchemaVersion: 1}
	add := func(id, typ string, params map[string]any) {
		y := float64(len(g.Nodes) * 90)
		g.Nodes = append(g.Nodes, workflow.Node{ID: id, Type: typ, Params: params, Position: &workflow.Position{X: 0, Y: y}})
		if len(g.Nodes) > 1 {
			g.Edges = append(g.Edges, workflow.Edge{From: g.Nodes[len(g.Nodes)-2].ID, To: id})
		}
	}
	add("start", "trigger_manual", nil)
	add("boot", "device_start", nil)
	if req.Package != "" {
		add("open", "open_app", map[string]any{"package": req.Package})
	}
	secretPlaceholders := 0
	for i, st := range req.Steps {
		id := fmt.Sprintf("rec_%d", i+1)
		switch st.Type {
		case "tap", "swipe", "key":
			add(id, st.Type, st.Params)
		case "type_text":
			txt, _ := st.Params["text"].(string)
			add(id, "type_text", map[string]any{"text": txt})
		case "type_secret":
			// Recordings never carry secret values; a named reference must be assigned before publishing.
			secretPlaceholders++
			add(id, "type_secret", map[string]any{"secret": fmt.Sprintf("assign-secret-%d", secretPlaceholders)})
		default:
			return badRequest("unsupported recorded step type %q", st.Type)
		}
	}
	add("shot", "screenshot", map[string]any{"label": "end-of-recording"})
	issues := workflow.Validate(g)
	return c.tx(s, func(tx pgx.Tx) error {
		id, err := s.insertWorkflow(c.ctx, tx, c.tenantID, c.user.ID, req.Name, "Created from a recording", g)
		if err != nil {
			return err
		}
		issues = append(issues, s.tenantGraphIssues(c.ctx, tx, c.tenantID, g)...)
		_ = c.audit(s, tx, "workflow.from_recording", "workflow", id, map[string]any{"steps": len(req.Steps), "secret_placeholders": secretPlaceholders})
		return c.json(201, map[string]any{"id": id, "version": 1, "issues": issues, "secret_placeholders": secretPlaceholders})
	})
}
