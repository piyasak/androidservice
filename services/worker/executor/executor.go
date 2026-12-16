// Package executor interprets a versioned workflow graph against one device (PRD §7).
package executor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
)

// Reporter is the control-plane side used by the executor.
type Reporter interface {
	Step(ctx context.Context, r contracts.StepReport) (contracts.StepReportResponse, error)
	StepStatus(ctx context.Context, stepID string) (contracts.StepReportResponse, error)
	Secret(ctx context.Context, name string) (string, error)
	Upload(ctx context.Context, kind, contentType string, data []byte) (string, error)
	Integration(ctx context.Context, integration, method, path, body string) (map[string]any, error)
}

// ErrCancelled is returned when the run was cancelled.
var ErrCancelled = errors.New("run cancelled")

// StepError reports the failing node.
type StepError struct {
	NodeID string
	Err    error
}

func (e *StepError) Error() string { return fmt.Sprintf("step %s: %v", e.NodeID, e.Err) }
func (e *StepError) Unwrap() error { return e.Err }

// Executor runs one graph on one device.
type Executor struct {
	RT           adapters.Runtime
	DeviceID     string
	RunDeviceID  string
	Graph        workflow.Graph
	Inputs       map[string]any
	ApprovedApps map[string]bool
	Rep          Reporter
	PollInterval time.Duration
	Sleep        func(ctx context.Context, d time.Duration) error

	seq int
}

func (e *Executor) sleep(ctx context.Context, d time.Duration) error {
	if e.Sleep != nil {
		return e.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run executes the graph. Steps are reported individually; screen text in outputs is truncated and treated as data.
func (e *Executor) Run(ctx context.Context) error {
	if e.PollInterval == 0 {
		e.PollInterval = 200 * time.Millisecond
	}
	if issues := workflow.Validate(e.Graph); len(issues) > 0 {
		return &StepError{Err: fmt.Errorf("graph invalid: %v", issues[0])}
	}
	loops := map[string]int{}
	cur := e.Graph.Successor(e.Graph.Trigger(), "next")
	for steps := 0; cur != ""; steps++ {
		if steps >= workflow.MaxStepBudget {
			return &StepError{NodeID: cur, Err: fmt.Errorf("step budget %d exhausted", workflow.MaxStepBudget)}
		}
		if ctx.Err() != nil {
			return ErrCancelled
		}
		n, _ := e.Graph.Node(cur)
		if n.Type == "loop" {
			max, _ := toInt(n.Params["max_iterations"])
			if loops[n.ID] < max {
				loops[n.ID]++
				cur = e.Graph.Successor(n.ID, "body")
			} else {
				loops[n.ID] = 0 // reset for an enclosing loop's next iteration
				cur = e.Graph.Successor(n.ID, "done")
			}
			continue
		}
		label, err := e.runNode(ctx, n)
		if err != nil {
			return err
		}
		cur = e.Graph.Successor(n.ID, label)
	}
	return nil
}

// conditionsOf turns a condition node's (validated) parameters into the change it makes.
func conditionsOf(n workflow.Node) adapters.Conditions {
	var c adapters.Conditions
	switch n.Type {
	case "set_network":
		c.Network, _ = n.Params["profile"].(string)
	case "set_battery":
		level, _ := toInt(n.Params["level"])
		charging, _ := n.Params["charging"].(bool)
		c.Battery = &adapters.BatteryCondition{Level: level, Charging: charging}
	case "set_location":
		lat, _ := workflow.AsNumber(n.Params["lat"])
		lon, _ := workflow.AsNumber(n.Params["lon"])
		c.Location = &adapters.Location{Lat: lat, Lon: lon}
	case "rotate":
		c.Orientation, _ = n.Params["orientation"].(string)
	}
	return c
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	}
	return 0, false
}

// runNode executes one node with its retry policy and returns the outgoing edge label.
func (e *Executor) runNode(ctx context.Context, n workflow.Node) (string, error) {
	e.seq++
	attempts, backoff := 1, 0
	if n.Retry != nil {
		attempts, backoff = n.Retry.MaxAttempts, n.Retry.BackoffMS
		if attempts > 1 && !workflow.IsIdempotent(n) && !n.Retry.RetrySafe {
			attempts = 1 // never retry unsafe effects without explicit opt-in
		}
	}
	var lastErr error
	for a := 1; a <= attempts; a++ {
		timeout := 60 * time.Second
		if n.TimeoutMS > 0 {
			timeout = time.Duration(n.TimeoutMS) * time.Millisecond
		}
		if n.Type == "human_approval" {
			timeout = 24 * time.Hour
			if ms, ok := toInt(n.Params["timeout_ms"]); ok && ms > 0 {
				timeout = time.Duration(ms) * time.Millisecond
			}
		}
		sctx, cancel := context.WithTimeout(ctx, timeout)
		label, out, artifact, err := e.exec(sctx, n, a)
		cancel()
		if ctx.Err() != nil {
			e.report(context.Background(), n, a, "cancelled", nil, "", "cancelled")
			return "", ErrCancelled
		}
		status, msg := "succeeded", ""
		if err != nil {
			status, msg = "failed", err.Error()
		}
		resp, rerr := e.report(ctx, n, a, status, out, artifact, msg)
		if rerr != nil {
			return "", &StepError{NodeID: n.ID, Err: fmt.Errorf("report step: %w", rerr)}
		}
		if resp.Cancel {
			return "", ErrCancelled
		}
		if err == nil {
			return label, nil
		}
		lastErr = err
		if errors.Is(err, errRejected) {
			break
		}
		if a < attempts && backoff > 0 {
			if err := e.sleep(ctx, time.Duration(backoff)*time.Millisecond); err != nil {
				return "", ErrCancelled
			}
		}
	}
	return "", &StepError{NodeID: n.ID, Err: lastErr}
}

func (e *Executor) report(ctx context.Context, n workflow.Node, attempt int, status string, out map[string]any, artifact, msg string) (contracts.StepReportResponse, error) {
	return e.Rep.Step(ctx, contracts.StepReport{RunDeviceID: e.RunDeviceID, NodeID: n.ID, NodeType: n.Type, Seq: e.seq, Attempt: attempt,
		Status: status, Output: out, Error: msg, ArtifactID: artifact})
}

var errRejected = errors.New("rejected by approver")

func (e *Executor) str(n workflow.Node, k string) string {
	s, _ := n.Params[k].(string)
	return workflow.Render(s, e.Inputs)
}

// find locates an element by selector in the accessibility tree.
func (e *Executor) find(ctx context.Context, sel workflow.Selector) (*adapters.UINode, error) {
	if sel.By == "coords" {
		return &adapters.UINode{Bounds: [4]int{sel.X, sel.Y, sel.X + 1, sel.Y + 1}}, nil
	}
	if sel.By == "image" {
		return nil, adapters.Unsupported(e.RT.Engine(), "find", "image template selectors are not implemented")
	}
	tree, err := e.RT.UITree(ctx, e.DeviceID)
	if err != nil {
		return nil, err
	}
	for _, n := range tree.Flatten() {
		n := n
		if (sel.By == "id" && n.ResourceID == sel.Value) || (sel.By == "text" && n.Text == sel.Value) || (sel.By == "desc" && n.ContentDesc == sel.Value) {
			return &n, nil
		}
	}
	return nil, nil
}

func (e *Executor) waitFor(ctx context.Context, sel workflow.Selector) (*adapters.UINode, error) {
	for {
		n, err := e.find(ctx, sel)
		if err != nil && adapters.CodeOf(err) != adapters.CodeConflict {
			return nil, err
		}
		if n != nil {
			return n, nil
		}
		if err := e.sleep(ctx, e.PollInterval); err != nil {
			return nil, fmt.Errorf("element %s=%q not found before timeout", sel.By, sel.Value)
		}
	}
}

func clip(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

func (e *Executor) exec(ctx context.Context, n workflow.Node, attempt int) (label string, out map[string]any, artifact string, err error) {
	label = "next"
	out = map[string]any{}
	switch n.Type {
	case "set_network", "set_battery", "set_location", "rotate":
		cr, ok := e.RT.(adapters.Conditioner)
		if !ok {
			return label, nil, "", adapters.Unsupported(e.RT.Engine(), n.Type, "this engine cannot change device conditions")
		}
		c := conditionsOf(n)
		return label, map[string]any{"set": c.Dimensions()}, "", cr.SetConditions(ctx, e.DeviceID, c)
	case "device_start":
		o, err := e.RT.Start(ctx, e.DeviceID)
		return label, map[string]any{"state": o.State}, "", err
	case "device_stop":
		o, err := e.RT.Stop(ctx, e.DeviceID)
		return label, map[string]any{"state": o.State}, "", err
	case "open_app":
		pkg := e.str(n, "package")
		if !e.ApprovedApps[pkg] {
			return label, nil, "", fmt.Errorf("package %s is not an approved app", pkg)
		}
		return label, map[string]any{"package": pkg}, "", e.RT.LaunchApp(ctx, e.DeviceID, pkg)
	case "stop_app":
		return label, nil, "", e.RT.StopApp(ctx, e.DeviceID, e.str(n, "package"))
	case "tap":
		sel, _ := workflow.ParseSelector(n.Params["selector"])
		node, err := e.find(ctx, sel)
		if err != nil {
			return label, nil, "", err
		}
		if node == nil {
			return label, nil, "", fmt.Errorf("element %s=%q not found", sel.By, sel.Value)
		}
		x, y := node.Center()
		return label, map[string]any{"x": x, "y": y, "matched_by": sel.By}, "", e.RT.Input(ctx, e.DeviceID, adapters.InputEvent{Type: "tap", X: x, Y: y})
	case "swipe":
		x1, _ := toInt(n.Params["x1"])
		y1, _ := toInt(n.Params["y1"])
		x2, _ := toInt(n.Params["x2"])
		y2, _ := toInt(n.Params["y2"])
		d, _ := toInt(n.Params["duration_ms"])
		return label, nil, "", e.RT.Input(ctx, e.DeviceID, adapters.InputEvent{Type: "swipe", X: x1, Y: y1, X2: x2, Y2: y2, DurationMS: d})
	case "type_text", "type_secret":
		if n.Params["selector"] != nil {
			sel, _ := workflow.ParseSelector(n.Params["selector"])
			node, err := e.waitFor(ctx, sel)
			if err != nil {
				return label, nil, "", err
			}
			x, y := node.Center()
			if err := e.RT.Input(ctx, e.DeviceID, adapters.InputEvent{Type: "tap", X: x, Y: y}); err != nil {
				return label, nil, "", err
			}
		}
		text := e.str(n, "text")
		if n.Type == "type_secret" {
			name, _ := n.Params["secret"].(string)
			text, err = e.Rep.Secret(ctx, name)
			if err != nil {
				return label, nil, "", fmt.Errorf("resolve secret: %w", err)
			}
			out["secret"] = name // the value is never reported
		} else {
			out["length"] = len(text)
		}
		err := e.RT.Input(ctx, e.DeviceID, adapters.InputEvent{Type: "text", Text: text})
		text = ""
		return label, out, "", err
	case "key":
		return label, nil, "", e.RT.Input(ctx, e.DeviceID, adapters.InputEvent{Type: "key", Key: e.str(n, "key")})
	case "wait_for":
		sel, _ := workflow.ParseSelector(n.Params["selector"])
		if ms, ok := toInt(n.Params["timeout_ms"]); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
			defer cancel()
		}
		node, err := e.waitFor(ctx, sel)
		if err != nil {
			return label, nil, "", err
		}
		return label, map[string]any{"text": clip(node.Text)}, "", nil
	case "assert", "condition":
		sel, _ := workflow.ParseSelector(n.Params["selector"])
		node, err := e.find(ctx, sel)
		if err != nil {
			return label, nil, "", err
		}
		text := ""
		if node != nil {
			text = node.Text
		}
		out["found"], out["text"] = node != nil, clip(text)
		ok := node != nil
		if eq, has := n.Params["text_equals"]; has && eq != nil {
			ok = ok && text == e.str(n, "text_equals")
		}
		if c, has := n.Params["text_contains"]; has && c != nil {
			ok = ok && strings.Contains(text, e.str(n, "text_contains"))
		}
		if ex, has := n.Params["exists"].(bool); has && !ex {
			ok = node == nil
		}
		if n.Type == "condition" {
			if ok {
				return "true", out, "", nil
			}
			return "false", out, "", nil
		}
		if !ok {
			return label, out, "", fmt.Errorf("assertion failed (found=%v, text=%q)", node != nil, clip(text))
		}
		return label, out, "", nil
	case "delay":
		ms, _ := toInt(n.Params["ms"])
		return label, nil, "", e.sleep(ctx, time.Duration(ms)*time.Millisecond)
	case "screenshot":
		f, err := e.RT.Screenshot(ctx, e.DeviceID)
		if err != nil {
			return label, nil, "", err
		}
		id, err := e.Rep.Upload(ctx, "screenshot", f.ContentType, f.Data)
		return label, map[string]any{"label": e.str(n, "label"), "bytes": len(f.Data)}, id, err
	case "http_request":
		res, err := e.Rep.Integration(ctx, e.str(n, "integration"), e.str(n, "method"), e.str(n, "path"), e.str(n, "body"))
		if err != nil {
			return label, nil, "", err
		}
		if st, _ := res["status"].(float64); st >= 400 || res["error"] != nil {
			return label, map[string]any{"status": res["status"]}, "", fmt.Errorf("integration call failed: status=%v error=%v", res["status"], res["error"])
		}
		return label, map[string]any{"status": res["status"]}, "", nil
	case "human_approval":
		resp, err := e.Rep.Step(ctx, contracts.StepReport{RunDeviceID: e.RunDeviceID, NodeID: n.ID, NodeType: n.Type, Seq: e.seq, Attempt: attempt,
			Status: "waiting_approval", Output: map[string]any{"message": e.str(n, "message")}})
		if err != nil {
			return label, nil, "", err
		}
		for {
			if resp.Cancel {
				return label, nil, "", ErrCancelled
			}
			switch resp.Decision {
			case "approved":
				return "approved", map[string]any{"decision": "approved"}, "", nil
			case "rejected":
				if e.Graph.Successor(n.ID, "rejected") != "" {
					return "rejected", map[string]any{"decision": "rejected"}, "", nil
				}
				return label, map[string]any{"decision": "rejected"}, "", errRejected
			}
			if err := e.sleep(ctx, e.PollInterval*5); err != nil {
				return label, nil, "", fmt.Errorf("approval timed out")
			}
			resp, err = e.Rep.StepStatus(ctx, resp.StepID)
			if err != nil {
				return label, nil, "", err
			}
		}
	case "report":
		return label, map[string]any{"message": clip(e.str(n, "message"))}, "", nil
	}
	return label, nil, "", adapters.Unsupported(e.RT.Engine(), n.Type, "node type not implemented by executor")
}
